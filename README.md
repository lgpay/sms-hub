# 来信（sms-hub）

极简、省电、安全自托管的**多设备双卡短信汇总与自动转发系统**。

- **Android 客户端（来信）**：兼容 Android 8.0–16 双卡设备，收到短信时通过单次 HTTPS 请求主动推送到服务端，无常驻后台进程、不进行心跳保活；断网时自动入队，网络恢复后由系统 `JobScheduler` 自动补推。支持扫描 Web 控制台二维码一键完成配对，并使用固定 Release 签名支持直接覆盖升级。
- **Web 控制台（单 Docker 容器）**：Go 后端内嵌 React 单页应用与 SQLite WAL 数据库，提供实时消息流（SSE）、按设备/卡槽/关键词筛选、验证码一键提取、单条与批量删除、二维码与 iOS 快捷指令配对引导、企业微信 / 飞书 / Webhook 通道转发（支持仅验证码、关键词与发件人过滤）、可配置短信保留上限（默认最新 100 条），以及对外 REST API（`/api/v1/*`）。

---

## 快速部署（Docker Compose）

```bash
git clone https://github.com/lgpay/sms-hub.git
cd sms-hub

# 修改 deploy/docker-compose.yml 中的 ADMIN_PASSWORD 后启动
docker compose -f deploy/docker-compose.yml up -d --build
```

常用环境变量：

| 变量名 | 默认值 | 说明 |
|---|---|---|
| `PORT` | `8787` | 服务监听端口 |
| `DATA_DIR` | `/data` | SQLite 数据目录（`sms-hub.db`） |
| `ADMIN_USER` | `admin` | 初始管理员用户名（仅首次库为空时生效） |
| `ADMIN_PASSWORD` | 空（自动生成随机密码并打印日志） | 初始管理员密码 |

推荐通过 Nginx（[`deploy/nginx.conf.example`](deploy/nginx.conf.example)）或 Caddy（[`deploy/Caddyfile.example`](deploy/Caddyfile.example)）配置 HTTPS 反向代理。

---

## Android 设备接入

1. 从 GitHub Releases 下载并安装 **来信**正式签名 APK（支持后续版本直接覆盖升级并保留本地配置）。
2. 登录 Web 控制台 → **设备管理** → **添加设备**，页面会自动弹出设备配对二维码。
3. 打开手机端 **来信** App：
   - 按提示授予短信与设备卡槽权限（授权完成后提示自动收起）；
   - 点击 **扫码配对服务器** 扫描网页二维码，自动保存服务器地址、设备凭证并验证连通性；
   - 如需将装机前或历史短信同步到控制台，可点击 **同步最近 50 条本机短信**。

---

## iOS 设备接入（快捷指令）

受 iOS 系统沙盒限制，可通过自带 **快捷指令（iOS 17+ 支持免确认「立即运行」）** 推送到 `POST /api/device/sms`：

1. 在 Web 控制台 **设备管理** 添加设备并切换到 **「iOS 快捷指令」** 选项卡，复制推送 URL 与 `Authorization` 请求头。
2. 在 iPhone **快捷指令 → 自动化 → + → 信息** 中设置触发关键词（如包含 `验证码`、`【` 等，可建多条），选择 **立即运行**。
3. 添加 **获取 URL 内容** 动作（`POST`，请求头填入 `Authorization`，JSON 请求体均选「文本」类型传入 `address`（发件人）/ `body`（信息内容）/ `recipient`（收件人，可选））。iOS 没有卡槽信息，服务端会按 `recipient` 收件号码自动归入对应卡槽，可在设备「设置」中为其设置别名。同一条短信若同时触发多条关键词规则，服务端会在 30 秒内自动去重。

---

## 对外 REST API（`/api/v1/*`）

在控制台 **系统设置** 页面创建 `API Key` 后，在请求头携带 `Authorization: Bearer <API_KEY>`：

- `GET /api/v1/devices`：查询已接入设备及卡槽信息
- `GET /api/v1/messages?device_id=&slot=&address=&q=&limit=50&offset=0`：查询汇总短信
- `GET /api/v1/channels`：查看转发通道列表（密钥已脱敏）
- `POST /api/v1/channels/{id}/test`：触发指定通道连通性测试

---

## 本地开发与测试

```bash
# 1. 构建前端并嵌入 Go 服务端
cd web && npm install && npm run build:embed

# 2. 运行服务端测试与本地启动
cd ../server
go test -v ./...
ADMIN_PASSWORD=devpass123 go run ./cmd/sms-hub
```
