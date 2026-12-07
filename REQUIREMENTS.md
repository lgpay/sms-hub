# sms-hub 需求与架构设计文档（V1）

> **一句话定位**：极简、安全、自托管的**多设备双卡短信汇总与远程收发系统**。  
> 由**多台 Android 手机 App 端**通过主动 `wss://` 长连接接入部署在**云服务器上的统一 Web 汇总中心**，提供 Web 界面收发、企业微信/飞书自建应用转发，以及预留标准 REST API 与 Webhook 扩展接口。

---

## 1. 设计原则与边界

### 1.1 核心目标
- **只有两端，职责极简**：
  - **App 端**：装在任意多台 Android 手机上，只负责底层双卡短信监听/发送、设备状态上报、断网本地缓冲与 `wss://` 长连接；不含复杂规则引擎、不含转发通道逻辑、零多余功能。
  - **Web 端（汇总中心）**：部署在个人云服务器的单 Docker 容器，负责多设备统一管理、短信持久化汇总、自建 Web 界面收发、多通道转发（企业微信应用、飞书应用、预留 Webhook）及对外预留 REST API。
- **不依赖手机公网 IP**：App 主动向外建立 `wss://` 长连接，手机在家庭 Wi-Fi 或 4G/5G 移动网络下均可双向收发。
- **零第三方中转**：手机 ↔ 自建云服务器直接加密通信；仅当启用企微/飞书自建应用通道时，由云端向对应官方 API 推送。

### 1.2 V1 明确不做（防功能膨胀）
- 不做通话录音、GPS 定位追踪、相册/文件管理、其他 App 通知监听、定时任务、脚本化规则引擎。

---

## 2. 技术选型与仓库结构

```text
sms-hub/
├── .github/workflows/
│   └── ci.yml                 # 自动编译 Android APK + Go 服务端测试与多架构 Docker 镜像
├── REQUIREMENTS.md            # 本需求与设计文档
├── README.md                  # 项目说明、云端部署与 App 接入指南
├── server/                    # Go 后端（HTTP + WebSocket + SQLite WAL + 转发引擎 + embed 前端）
├── web/                       # 自建前端 Web 控制台（轻量现代响应式单页，构建后内嵌到 server）
├── android/                   # Android 极简客户端（Kotlin + AndroidX + OkHttp WebSocket，minSdk 26 / targetSdk 35）
└── deploy/
    ├── Dockerfile             # 多阶段构建（amd64 / arm64），单容器运行
    ├── docker-compose.yml     # 云服务器一键部署模板
    ├── nginx.conf.example     # Nginx HTTPS + WSS 反代配置示例
    └── Caddyfile.example      # Caddy 自动 HTTPS + WSS 反代配置示例
```

- **服务端**：Go 1.23+、纯 Go SQLite 驱动（如 `modernc.org/sqlite`，零 CGO 交叉编译方便）、`gorilla/websocket` 或 `nhooyr.io/websocket`、`golang.org/x/crypto/bcrypt`。目标运行内存 ~20 MB。
- **前端**：轻量现代单页（TypeScript + Vite + React/Vue 或极简零臃肿方案），编译为静态资源由 Go `embed` 直接托管，最终部署只需**一个容器、一个端口**。
- **Android 端**：Kotlin，仅依赖 `androidx.core:core-ktx`、`androidx.appcompat:appcompat`、`com.squareup.okhttp3:okhttp`（用于稳定的 `wss://` 长连接与心跳），其余全用 Android SDK 原生 API。

---

## 3. 核心通信协议（App ↔ Web 端）

### 3.1 连接与鉴权
- **端点**：`wss://<your-domain>/ws/device`（内网调试允许 `ws://`）
- **鉴权头**：`Authorization: Bearer <device_token>`（禁止将 Token 放在 URL query 中，避免反代访问日志泄漏）
- **心跳保活**：每 **25 秒** 发送 WebSocket `ping/pong`（兼容 Nginx 默认 60s 超时与运营商 NAT 保活）
- **断线重连**：指数退避（`2s → 5s → 10s → 30s`），同时监听 Android `ConnectivityManager.NetworkCallback`，Wi-Fi ↔ 4G/5G 切换时立即触发重连。

### 3.2 消息信封格式（JSON）
所有双向消息统一结构：
```json
{
  "type": "<event_or_command>",
  "id": "<uuid_for_ack_or_request>",
  "ts": 1796605600000,
  "payload": {}
}
```

### 3.3 上行消息（App → Web 端）
1. **`hello`**（建连首包）：上报设备元信息与双卡列表
   ```json
   {
     "model": "Xiaomi MI 9",
     "android_version": "16",
     "app_version": "0.1.0",
     "battery_level": 85,
     "is_charging": true,
     "sims": [
       {"slot": 1, "sub_id": 1, "carrier": "中国电信", "number": ""},
       {"slot": 2, "sub_id": 2, "carrier": "中国移动", "number": ""}
     ]
   }
   ```
2. **`heartbeat`**（每 60 秒上报）：`battery_level`、`is_charging`、`sims`（检测插拔卡变化）
3. **`sms_received`**（实时来信上报，或断网重连补传）：
   ```json
   {
     "client_msg_id": "sha256_or_uuid",
     "slot": 1,
     "sub_id": 1,
     "carrier": "中国电信",
     "address": "10001",
     "body": "【中国电信】您的验证码是 123456...",
     "received_at": 1796605600000
   }
   ```
   - 服务端入库成功后回复 `{"type": "ack", "id": "<msg_id>", "payload": {"ok": true}}`；App 收到 `ack` 后才从本地离线队列移除该条目。
   - 服务端通过 `(device_id, client_msg_id)` 唯一索引保证**幂等去重**（重传不重复入库、不重复转发）。
4. **`send_sms_result`**（响应服务端 `send_sms` 指令）：
   ```json
   {
     "task_id": "<task_id>",
     "status": "sent",
     "error": "",
     "sent_at": 1796605605000
   }
   ```
5. **`sync_sms_result`**（响应服务端 `sync_sms` 指令）：批量返回历史双卡短信数组（带 `client_msg_id` 去重，入库但不触发实时通道转发）。

### 3.4 下行指令（Web 端 → App）
1. **`send_sms`**：
   ```json
   {
     "task_id": "<uuid>",
     "slot": 1,
     "to": "10086",
     "text": "CXLL"
   }
   ```
2. **`sync_sms`**：
   ```json
   {
     "limit": 100,
     "box": "all"
   }
   ```

---

## 4. 数据库设计（SQLite WAL）

单文件持久化（如 `/data/sms-hub.db`）：

1. **`admin_users`**：`id`、`username`、`password_hash`（bcrypt）、`created_at`
2. **`devices`**：`id`、`name`（自定义设备名）、`token_hash`（设备接入令牌哈希）、`enabled`、`model`、`android_version`、`app_version`、`battery_level`、`is_charging`、`sims_json`（SIM1/SIM2 运营商及自定义别名）、`online`、`last_seen_at`、`created_at`
3. **`messages`**：`id`、`device_id`、`client_msg_id`、`direction`（`in` / `out`）、`slot`（`1` / `2` / `0` 未知）、`carrier`、`address`（对方号码）、`body`、`status`（`received` / `pending` / `sent` / `failed`）、`error_msg`、`msg_time`、`created_at`
   - 唯一索引：`UNIQUE(device_id, client_msg_id)`（非空时）
   - 索引：`(device_id, msg_time DESC)`、`(address, msg_time DESC)`
4. **`channels`**：`id`、`name`、`type`（`wecom_app` / `feishu_app` / `webhook`）、`enabled`、`device_scope`（`all` 或 JSON 设备 ID 数组）、`config_json`（通道参数）、`created_at`、`updated_at`
5. **`forward_logs`**：`id`、`message_id`、`channel_id`、`status`（`success` / `failed`）、`response`、`created_at`
6. **`api_keys`**：`id`、`name`、`key_prefix`、`key_hash`、`enabled`、`last_used_at`、`created_at`

---

## 5. 转发通道设计（统一 `Channel` 接口）

所有通道实现统一 Go 接口：
```go
type Notifier interface {
    Type() string
    Send(ctx context.Context, msg ForwardMessage) error
}
```
统一消息渲染内容包含：**设备名、卡槽（SIM1/SIM2 + 别名/运营商）、发件号码、接收时间、短信正文**。

### 5.1 企业微信自建应用（`wecom_app`）
- **配置字段**：`corp_id`、`corp_secret`、`agent_id`、`to_user`（默认 `@all` 或指定成员 ID，多个用 `|` 分隔）、`msg_type`（`text` 或 `markdown`，默认 `text` 以兼顾微信插件端可读性）
- **实现细节**：
  - 调用 `GET https://qyapi.weixin.qq.com/cgi-bin/gettoken` 获取 `access_token`，内存缓存并提前 5 分钟刷新；若推送遇到 token 失效错误码（`40014`/`42001`）自动刷新重试一次；
  - 调用 `POST https://qyapi.weixin.qq.com/cgi-bin/message/send?access_token=...` 推送消息。

### 5.2 飞书自建应用（`feishu_app`）
- **配置字段**：`app_id`、`app_secret`、`receive_id_type`（`open_id` / `user_id` / `chat_id`）、`receive_id`
- **实现细节**：
  - 调用 `POST https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal` 获取并缓存 `tenant_access_token`（提前 5 分钟刷新）；
  - 调用 `POST https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=...` 推送结构化卡片（`interactive`）或富文本（`post`）消息。

### 5.3 预留通用 Webhook（`webhook`）
- **配置字段**：`url`、`secret`（可选，用于 `X-SmsHub-Signature: sha256=<hmac>`）、`headers`（可选自定义 Header）
- **请求体**：标准 JSON（含 `event: "sms.received"`、`device`、`message`），方便后续对接 n8n、AI Agent、其他自建系统。

### 5.4 转发调度特性
- 异步并发投递，不阻塞短信入库；
- 失败自动重试（如 2 次短间隔退避）；
- 每次转发写入 `forward_logs`，Web 端可查看状态并支持「一键测试通道」。

---

## 6. 预留对外 REST API（`/api/v1/*`）

鉴权：`Authorization: Bearer <api_key>`（独立于管理员会话与设备 Token）。

| 方法与路径 | 说明 |
|---|---|
| `GET /api/v1/devices` | 获取所有设备列表、在线状态、电量、双卡信息 |
| `GET /api/v1/messages` | 查询汇总短信，支持 `device_id`、`slot`、`direction`、`address`、`q`、`limit`、`offset` |
| `POST /api/v1/messages/send` | 发送短信：`{"device_id": "...", "slot": 1, "to": "10086", "text": "..."}`，等待设备回执（默认超时 15s）并返回任务状态 |
| `POST /api/v1/devices/{id}/sync` | 触发指定在线设备同步历史短信 |
| `GET /api/v1/channels` | 查看已配置的转发通道（密钥字段脱敏） |
| `POST /api/v1/channels/{id}/test` | 触发指定通道发送一条测试消息 |

---

## 7. Web 控制台界面规划

清爽简洁的响应式单页（桌面端 + 手机浏览器均良好适配）：

1. **登录页**：用户名 + 密码登录（失败限流）。
2. **短信收发主页**（核心高频页）：
   - 顶部/左侧：设备筛选栏（全部设备 / 单台设备 + 在线绿点 + 电量 + SIM1/SIM2 标签）、关键词搜索、收/发方向筛选；
   - 中间主区：支持「**时间线列表**」与「**按号码会话视图**」切换；每条短信清晰展示 `[设备名 · SIM1/SIM2]`、号码、时间、正文，自动识别 4–8 位验证码并提供**一键复制**；
   - 发送抽屉/底部栏：选择在线设备 → 选择 SIM1/SIM2 → 输入收件人号码与正文 → 发送并实时显示「发送中 / 已发送 / 失败原因」。
3. **设备管理页**：
   - 新增设备（创建时一次性展示完整 `Device Token` 及一键复制）、编辑设备名与 SIM1/SIM2 自定义别名；
   - 查看每台设备实时状态、触发「同步历史短信」、重置 Token、禁用/删除。
4. **转发通道页**：
   - 新增/编辑/启停 **企业微信自建应用**、**飞书自建应用**、**通用 Webhook**；
   - 配置通道生效设备范围（全部设备 / 勾选指定设备）；
   - 「一键测试推送」按钮 + 最近转发日志（成功/失败原因）。
5. **API Key 与系统设置页**：
   - 创建/禁用/吊销对外 `API Key`（仅创建时展示明文）；
   - 修改管理员密码；
   - 内置简洁的 API 调用示例（`curl`）。

---

## 8. Android App 端规格（`android/`）

- **目标环境**：`minSdk = 26`、`targetSdk = 35`（完全兼容 crDroid 16 / Android 16，双卡原生）。
- **权限清单**：`RECEIVE_SMS`、`READ_SMS`、`SEND_SMS`、`READ_PHONE_STATE`、`INTERNET`、`ACCESS_NETWORK_STATE`、`RECEIVE_BOOT_COMPLETED`、`FOREGROUND_SERVICE`、`FOREGROUND_SERVICE_SPECIAL_USE`、`POST_NOTIFICATIONS`。
- **界面极简（单 Activity）**：
  - 服务器地址输入框（`https://sms.example.com`）
  - Device Token 输入框
  - 开机自启开关 + 启动/停止服务按钮
  - 当前状态卡片（连接状态、双卡识别结果、待补推离线队列条数、权限一键授权按钮）
  - 最近 30 条本地运行日志（方便排障）
- **关键 Android 14–16 适配点**：
  - `GatewayService` 声明 `foregroundServiceType="specialUse"` 及对应 `PROPERTY_SPECIAL_USE_FGS_SUBTYPE`；
  - 动态注册短信发送回执 `BroadcastReceiver` 必须使用 `ContextCompat.RECEIVER_NOT_EXPORTED`；
  - `SmsReceiver` 合并同一广播内多条 PDU 为完整长短信；
  - 发送短信通过 `SmsManager.createForSubscriptionId(subId)` + `divideMessage` / `sendMultipartTextMessage` 原生支持双卡与中文长短信；
  - 本地离线队列持久化到应用私有目录 JSON/SQLite，App 被杀或重启后不丢失未 ACK 短信。

---

## 9. 安全与云端部署要求

- **三权隔离**：管理员密码（`bcrypt` + `HttpOnly / SameSite=Strict` Cookie）、`Device Token`（SHA-256 哈希入库）、`API Key`（SHA-256 哈希入库）互不混用；
- **防公网爆破**：登录接口按 IP 限流（例如每分钟最多 10 次失败）；
- **密钥脱敏**：通道列表/详情接口对 `corp_secret`、`app_secret`、`webhook.secret` 返回脱敏占位符，编辑时留空表示保持原值不变；
- **云端部署**：
  - `docker-compose.yml` 通过环境变量配置 `ADMIN_USER`、`ADMIN_PASSWORD`、`DATA_DIR=/data`、`PORT=8787`；
  - 挂载宿主机目录保存 SQLite 数据库；
  - 提供 Nginx / Caddy HTTPS + `wss://` 反代配置模板（显式设置 `proxy_read_timeout 300s` 与 `Upgrade/Connection` 头）。

---

## 10. 开发里程碑与验收标准

1. **Phase 1 — 服务端核心与协议**：Go 工程、SQLite Schema、管理员登录鉴权、设备管理、`wss://` Hub（心跳/指令分发/幂等入库）、对外 `/api/v1/*` API，编写单元测试并跑通。
2. **Phase 2 — 转发通道引擎**：实现企业微信自建应用、飞书自建应用、通用 Webhook 通道（含 Token 缓存、重试、测试接口、转发日志），验证通道单元测试。
3. **Phase 3 — Web 控制台前端**：完成登录、多设备筛选、短信汇总/会话视图、验证码一键复制、远程发短信、设备/通道/API Key 管理界面，内嵌到 Go 二进制并构建 Docker 镜像验证。
4. **Phase 4 — Android 极简 App 与实机联调**：完成 Kotlin App 工程与 GitHub Actions 自动构建 APK；编译后安装到已连接的小米 9（`cepheus`，crDroid 16 双卡），端到端验证双卡收信上报、企微/飞书转发、Web 远程选卡发短信、断网补推。
