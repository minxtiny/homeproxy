# HomeProxy — 多出口 VPN 网关

HomeProxy 是一套面向单台服务器的多出口 VPN/代理网关系统：在同一台服务器上监听多个独立入站端口，将不同端口的流量一对一隔离路由至不同的上游代理出口（如 IPRoyal 等 HTTP/SOCKS5 住宅代理池）。

## 核心架构

- **数据面（`sing-box` 1.14+）**：基于多 `inbound` → `route` → `outbound` 规则实现端口级出口隔离；内置 `dns` TCP 解析与 `hijack-dns`、以及可选 `udp/443`（QUIC）阻断降级，兼容仅支持 TCP 的住宅代理池。
- **控制面（Go + SQLite）**：提供 Token/Cookie 鉴权 REST API、代理池批量文本解析、出口 IP 与延迟健康探测、`sing-box check` 原子配置生成与子进程热重载。
- **Web 管理面板（React + Vite + TypeScript）**：支持上游代理池批量导入与测速、端口映射管理、服务状态/日志查看及一键导出客户端分享链接与 TUN 全局模式配置。

## Docker Compose 一键部署

### 1. 配置环境变量

```bash
cp .env.example .env
# 编辑 .env，务必修改 HOMEPROXY_ADMIN_TOKEN 为强口令
```

### 2. 构建并启动服务

```bash
docker compose up -d --build
```

启动后访问 `http://<服务器IP>:8080`，使用 `.env` 中设置的 `HOMEPROXY_ADMIN_TOKEN` 登录管理面板。

### 环境变量说明

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `HOMEPROXY_ADMIN_TOKEN` | 必填 | 管理面板登录口令（Bearer Token / HttpOnly Cookie 鉴权） |
| `HOMEPROXY_LISTEN` | `:8080` | Web 面板与 REST API 监听地址 |
| `HOMEPROXY_SERVER_HOST` | 空 | 导出客户端配置与分享链接时使用的公网 IP 或域名（留空则自动使用请求 `Host`） |
| `HOMEPROXY_PROBE_URL` | `https://api.ipify.org?format=json` | 上游代理出口 IP 健康检查地址 |
| `HOMEPROXY_DB_PATH` | `/data/homeproxy.db` | SQLite 数据库文件路径 |
| `HOMEPROXY_SINGBOX_CONFIG` | `/data/singbox.json` | 生成的 `sing-box` 配置文件路径 |
| `HOMEPROXY_SINGBOX_BIN` | `/usr/local/bin/sing-box` | `sing-box` 可执行文件路径 |
| `HOMEPROXY_STATIC_DIR` | `/app/static` | 前端静态构建产物目录（支持 SPA 回退） |

### 防火墙与网络说明

- `docker-compose.yml` 默认使用 `network_mode: host`，使面板中动态新增的监听端口无需重启容器即可生效。
- 请在服务器防火墙（`ufw` / `iptables` / 云安全组）放行控制面板端口（默认 `8080/tcp`）以及你在面板中配置的各入站映射端口（例如 `10001-10050/tcp`）。

## 使用流程（IPRoyal 代理池 + 客户端 TUN 全局模式）

1. **导入上游代理（可选）**：若需经由代理池出网，进入「上游代理池」→「批量导入」，粘贴代理列表（支持 `host:port:user:pass`、`host:port`、`http://`、`socks5://`），点击「测速」确认出口 IP 与延迟；若仅使用服务器本机出口，可跳过此步。
2. **创建端口映射**：进入「端口出口映射」→「新建端口映射」，设置监听端口、入站协议（Shadowsocks 或 VLESS，支持自动生成随机强密码 / UUID / SS2022 密钥）、选择绑定上游节点或 **本机直连 (`direct`)**，建议保持开启「阻断 QUIC」。
3. **客户端接入**：点击映射行的「导出配置」：
   - **移动端 / 桌面代理客户端**（Shadowrocket、v2rayN、Clash Verge / Mihomo）：复制 `ss://` 或 `vless://` 分享链接导入，并开启客户端的 **TUN 全局模式**。
   - **sing-box 客户端**：下载导出的 `homeproxy-<port>.json`（已内置 `tun` 入站、防回环 DNS 与局域网直连规则），直接导入启动即可获得完整 VPN 体验。

## 本地开发与测试

### 后端构建与单元测试（含真实 sing-box 多出口端到端测试）

若宿主机未安装 Go，可通过 Docker `golang:1.22-alpine` 挂载 `/usr/bin/sing-box` 运行：

```bash
docker run --rm -u $(id -u):$(id -g) -e HOME=/tmp -e GOPATH=/tmp/go -e GOCACHE=/tmp/gocache \
  -v "$(pwd)/backend:/src" -v "/usr/bin/sing-box:/usr/bin/sing-box:ro" \
  -w /src golang:1.22-alpine sh -c "go build ./... && go test -v ./..."
```

### 前端开发与构建

```bash
cd frontend
npm ci
npm run build
```

### 验证 Docker Compose 配置与构建

```bash
HOMEPROXY_ADMIN_TOKEN=dev-token docker compose config
docker compose build
```
