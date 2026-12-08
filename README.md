# sms-hub

极简、安全、自托管的**多设备双卡短信被动接收与转发汇总系统**。

- **App 端（Android）**：装在任意多台双卡手机上（`minSdk 26 / targetSdk 35`，兼容 Android 14–16 双卡），采用**收到短信即单次 HTTPS 主动推送（无心跳、无常驻后台、无状态监控）**，支持扫描 Web 端配对二维码一键配置服务器与 Token，断网时由系统 `JobScheduler` 在恢复网络后自动补推。
- **Web 端（云服务器，单 Docker 容器）**：Go 后端内嵌 React 单页控制台与 SQLite WAL 数据库，提供多设备筛选、时间线/会话视图、验证码一键复制、设备新增/重置二维码配对、企业微信/飞书自建应用/通用 Webhook 转发，以及对外只读/配置 REST API（`/api/v1/*`）。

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

### 2. 配置 HTTPS 反向代理

推荐将服务置于 HTTPS 反向代理之后：

- **Nginx**：参考 [`deploy/nginx.conf.example`](deploy/nginx.conf.example)（已为 `/api/admin/events` SSE 禁用缓冲）。
- **Caddy**：参考 [`deploy/Caddyfile.example`](deploy/Caddyfile.example)（自动签发 HTTPS 证书）。

---

## Android 手机端接入步骤

1. 从 GitHub Releases 或 GitHub Actions (`sms-hub-android-debug`) 下载并安装 APK（或本地用 Android Studio / Gradle 构建 `android/`）。
2. 登录 Web 控制台 → **设备管理** → **新增设备**，系统会生成一次性 `Device Token` 并自动弹出 **设备配对二维码**（含服务器地址与 Token）。
3. 打开手机端 **sms-hub App**（仅在收到新短信时触发单次 HTTPS `POST /api/device/sms` 推送，不运行后台常驻进程、不心跳保活）：
   - 点击 **一键授予短信与双卡权限**（接收短信、读取短信、读取电话状态）；
   - 点击 **扫码配置（扫描 Web 端二维码）**，直接扫描网页展示的二维码即可自动填入服务器地址与 `Device Token` 并测试连通性（也可手动粘贴后点击 **保存配置并测试连接**）；
   - 如需将装机前或离线期间收到的短信补入服务器，可点击 **手动同步最近 50 条短信**。

---

## 对外 REST API（`/api/v1/*`）

在控制台 **API 与设置** 页面创建 `API Key` 后，在请求头携带 `Authorization: Bearer <API_KEY>`：

- `GET /api/v1/devices`：查询所有设备名称、最近活跃时间与双卡信息
- `GET /api/v1/messages?device_id=&slot=&address=&q=&limit=50&offset=0`：查询汇总短信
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
