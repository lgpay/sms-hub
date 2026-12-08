# sms-hub

极简、安全、自托管的**多设备双卡短信汇总与远程收发系统**。

- **App 端（Android）**：装在任意多台双卡手机上（`minSdk 26 / targetSdk 35`，兼容 Android 14–16 双卡），通过主动 `wss://` 长连接接入云服务器，只负责双卡收发短信、状态上报与断网防丢队列。
- **Web 端（云服务器，单 Docker 容器）**：Go 后端内嵌 React 单页控制台与 SQLite WAL 数据库，提供多设备筛选、时间线/会话视图、验证码一键复制、远程选卡发短信、企业微信/飞书自建应用/通用 Webhook 转发，以及对外 REST API（`/api/v1/*`）。

详细需求与架构设计见 [`REQUIREMENTS.md`](REQUIREMENTS.md)。

---

## 快速部署（云端 Docker）

### 1. 使用 Docker Compose 启动

```bash
git clone https://github.com/lgpay/sms-hub.git
cd sms-hub

# 编辑 deploy/docker-compose.yml 修改 ADMIN_PASSWORD
docker compose -f deploy/docker-compose.yml up -d --build
```

默认环境变量（可在 `deploy/docker-compose.yml` 中配置）：

| 变量名 | 默认值 | 说明 |
|---|---|---|
| `PORT` | `8787` | 服务监听端口 |
| `DATA_DIR` | `/data` | SQLite 数据库目录（`sms-hub.db`） |
| `ADMIN_USER` | `admin` | 初始管理员用户名（仅首次库为空时生效） |
| `ADMIN_PASSWORD` | 空（自动生成随机密码并打印日志） | 初始管理员密码 |

### 2. 配置 HTTPS 与 `wss://` 反向代理

Android 长连接端点为 `wss://<your-domain>/ws/device`，请将服务置于 HTTPS 反代之后：

- **Nginx**：参考 [`deploy/nginx.conf.example`](deploy/nginx.conf.example)（已显式配置 `proxy_read_timeout 300s`、`Upgrade/Connection` 头与 SSE 关闭缓冲）。
- **Caddy**：参考 [`deploy/Caddyfile.example`](deploy/Caddyfile.example)（自动签发 HTTPS 证书并原生支持 `wss://`）。

---

## Android 手机端接入步骤

1. 从 GitHub Releases 或 GitHub Actions (`sms-hub-android-debug`) 下载并安装 APK（或本地用 Android Studio / Gradle 构建 `android/`）。
2. 登录 Web 控制台 → **设备管理** → **新增设备**，复制一次性生成的 `Device Token`（形如 `dev_...`）。
3. 打开手机端 **sms-hub App**（默认 **纯收信极省电模式**：无常驻后台与心跳，仅在收到短信时通过 HTTPS `POST /api/device/sms` 单次推送，断网时由系统 `JobScheduler` 恢复网络后自动补推）：
   - 点击 **一键授予短信与双卡权限**（接收短信、读取短信、读取电话状态）；
   - 填写服务器地址（如 `https://sms.example.com`，内网联调支持 `http://...`）；
   - 填入 `Device Token`；
   - 点击 **保存配置并测试连接**，确认返回设备名称且识别出 `SIM1` / `SIM2`。
4. 如需从网页远程选卡发短信，可在 App 内按需打开 **开启远程发短信常驻服务**（开启 `wss://` 长连接）；若仅接收转发短信则无需开启，也无需后台保活白名单。

---

## 对外 REST API（`/api/v1/*`）

在控制台 **API 与设置** 页面创建 `API Key` 后，在请求头携带 `Authorization: Bearer <API_KEY>`：

- `GET /api/v1/devices`：查询所有设备状态、电量与双卡信息
- `GET /api/v1/messages?device_id=&slot=&direction=&address=&q=&limit=50&offset=0`：查询汇总短信
- `POST /api/v1/messages/send`：`{"device_id":"...","slot":1,"to":"10086","text":"CXLL"}`（等待回执默认 15s）
- `POST /api/v1/devices/{id}/sync`：触发在线设备同步历史短信
- `GET /api/v1/channels`：查看转发通道（密钥已脱敏）
- `POST /api/v1/channels/{id}/test`：触发指定通道发送测试消息

---

## 本地开发

```bash
# 1. 构建前端并嵌入 Go
cd web && npm install && npm run build:embed

# 2. 运行 Go 测试与服务端
cd ../server
go test -v ./...
ADMIN_PASSWORD=devpass123 go run ./cmd/sms-hub
```
