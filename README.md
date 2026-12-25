# Xboard UniProxy + sing-box Adapter

> Cedar2025 / Xboard 2025 初始适配实现。每台 VPS 部署一个 Adapter + sing-box 实例；适合将 VLESS、Trojan、Hysteria2、SOCKS5、Shadowsocks、VMess、TUIC、AnyTLS 分别部署在不同 VPS 的场景。

**当前状态：实验 / 联调阶段，不是生产认证版本。** 首次使用必须先用测试节点验证面板配置映射、协议握手、流量增量入账和重启恢复。当前版本尚未实现 Xboard 设备数限制、用户限速及节点状态上报。

## 功能概览

- 从 Xboard UniProxy API 拉取指定节点配置和可用用户。
- 生成 sing-box VLESS、Trojan、Hysteria2、SOCKS5、Shadowsocks、VMess、TUIC 或 AnyTLS inbound 配置（新增协议仍需真实节点联调）。
- 使用 `sing-box check` 校验候选配置后再替换当前配置。
- 配置变化时重启 sing-box 子进程。
- 读取 sing-box V2Ray API 用户级统计，将 UUID 对应回 Xboard 用户 ID。
- 以流量增量形式调用 Xboard `/push`，并保存快照，减少重启后的重复入账。
- 不改动面板域名、Nginx 或现有 `/s/` 订阅入口。

## 架构

```text
Xboard / Cedar 面板
  ├─ UniProxy config/user API
  └─ UniProxy push API
          ▲
          │ HTTPS
          ▼
Adapter（每台 VPS 一个） ── sing-box V2Ray Stats API（仅本机 127.0.0.1）
          │
          └─ 生成 / 校验 sing-box 配置并管理进程
                         │
                         ▼
                  sing-box inbound
```

## 节点部署规划

| VPS | Xboard 节点协议 | `XBOARD_NODE_TYPE` | 说明 |
|---|---|---|---|
| VPS 01 | VLESS | `vless` | 按节点配置使用 TLS 或 Reality |
| VPS 02 | Hysteria2 | `hysteria` | Xboard 内部类型使用 `hysteria`，协议版本设为 2 |
| VPS 03 | Trojan | `trojan` | 配置域名、端口及有效 TLS 证书 |
| VPS 04 | SOCKS5 | `socks` | 使用 Cedar 用户 UUID 作为用户名和密码 |
| VPS 05 | Shadowsocks | `shadowsocks` | 按 Cedar cipher 与 server_key 派生用户密码 |
| VPS 06 | VMess | `vmess` | 按 Cedar TLS 与 network 设置生成 inbound |
| VPS 07 | TUIC | `tuic` | 使用 UUID/密码认证及 TLS |
| VPS 08 | AnyTLS | `anytls` | 使用 UUID 密码认证及 TLS |

每台 VPS 使用自己对应的 Node ID、监听端口和证书。不要把三个节点配置混用。

## 前置条件

- Debian 12/13 或 Ubuntu 22.04/24.04（其他系统需自行验证）。
- 已安装 Docker Engine 和 Docker Compose Plugin（`docker compose version` 可正常执行）。
- VPS 能通过 HTTPS 访问 Xboard API。
- 已在 Xboard 创建对应节点，并记录该节点 ID。
- TLS 类节点已准备好匹配节点域名的证书和私钥。
- 已确认节点协议、端口、传输层及 TLS/Reality 参数。

> 本项目不负责申请证书、开放云厂商安全组端口或修改系统防火墙。请只开放节点实际需要的端口；统计 API 默认绑定 `127.0.0.1:10085`，不得暴露到公网。

## 一键安装

### 1. 安装 Docker

如果 VPS 尚未安装 Docker，请先按照 Docker 官方文档安装 Docker Engine 和 Compose Plugin：

- https://docs.docker.com/engine/install/
- https://docs.docker.com/compose/install/linux/

确认：

```bash
docker --version
docker compose version
```

### 2. 执行一键部署脚本

在每台 VPS 分别执行一次。把下面命令中的仓库地址替换成你自己的仓库地址（如果 Fork 到其他账号）：

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install.sh -o install.sh
sudo bash install.sh
```

脚本会交互式询问：

1. Xboard 面板基础地址，例如 `https://panel.example.com`（不要在末尾追加 `/api/v1/server/UniProxy`）。
2. `server_token`（输入时不回显）。
3. 当前 VPS 对应的 Xboard Node ID。
4. 节点类型：`vless`、`trojan` 或 `hysteria`。

随后下载项目、生成权限为 `600` 的 `.env`、构建镜像并启动服务。首次构建需要下载依赖，耗时取决于 VPS 网络和 CPU。

**安全提醒：** 不要把 `.env`、`server_token`、TLS 私钥或 Reality 私钥提交到 GitHub。请勿在聊天中发送这些机密。

### 3. 放置 TLS 证书

Trojan、Hysteria2 及使用 TLS 的 VLESS 需要证书。默认路径：

```text
/opt/xboard-singbox-adapter/certs/fullchain.pem
/opt/xboard-singbox-adapter/certs/privkey.pem
```

将证书放入对应 VPS 的 `certs/` 目录，并限制私钥权限。默认 `.env` 中的容器内路径为：

```dotenv
TLS_CERT_FILE=/etc/xboard/certs/fullchain.pem
TLS_KEY_FILE=/etc/xboard/certs/privkey.pem
```

如果使用 VLESS Reality，按当前 Xboard fork 返回的 Reality 字段配置；不要把 TLS 证书路径和 Reality 私钥混为一谈。

### 4. 检查运行状态

```bash
cd /opt/xboard-singbox-adapter
docker compose ps
docker compose logs -f --tail=200
```

查看 Adapter 日志中是否成功拉取 config/user、生成配置并启动 sing-box。再使用测试账号进行一次小流量测试，确认 Xboard 流量统计有增量。

## 手动配置 / 修改节点

安装后配置文件位于：

```text
/opt/xboard-singbox-adapter/.env
```

主要字段：

| 变量 | 用途 |
|---|---|
| `XBOARD_BASE_URL` | 面板基础 URL，不带 UniProxy API 路径 |
| `XBOARD_SERVER_TOKEN` | Xboard 服务端 Token，必须保密 |
| `XBOARD_NODE_ID` | 当前 VPS 对应节点 ID |
| `XBOARD_NODE_TYPE` | `vless` / `trojan` / `hysteria` |
| `POLL_SECONDS` | 配置与用户轮询间隔，默认 60 秒 |
| `TLS_CERT_FILE` | 容器内证书路径 |
| `TLS_KEY_FILE` | 容器内私钥路径 |
| `SINGBOX_STATS_ADDR` | 本机统计 API 地址，默认 `127.0.0.1:10085` |

修改 `.env` 后执行：

```bash
cd /opt/xboard-singbox-adapter
docker compose up -d --build
```

## 更新、重启与卸载

```bash
# 查看日志
docker compose logs -f --tail=200

# 重启
docker compose restart

# 停止并删除容器（保留本地 .env、证书和 state 文件）
docker compose down
```

更新代码时先备份 `.env`、`state/` 和 `certs/`，再下载新版本覆盖程序文件并重新构建。不要删除 `state/`，否则可能丢失流量计数快照，造成重复入账风险。

彻底卸载前先停止容器；确认不再需要本地配置、证书和流量快照后，再手动删除 `/opt/xboard-singbox-adapter`。

## Xboard 节点创建提示

1. 在 Cedar/Xboard 后台创建所需协议节点；当前适配器支持 VLESS、Hysteria2、Trojan、SOCKS5、Shadowsocks、VMess、TUIC、AnyTLS。
2. 为每个节点指定独立端口、用户组和协议参数。
3. Hysteria2 节点在面板内部类型选 Hysteria，并将协议版本设置为 `2`。
4. 记录每个节点的 Node ID。
5. 在对应 VPS 执行安装脚本，填写该 VPS 对应的 Node ID 和类型。
6. 先只绑定测试用户组，完成握手与流量入账测试后再扩大范围。

## 新增协议的当前兼容边界

- **SOCKS5**：使用 Cedar 用户 UUID 作为 username/password；若节点启用了 TLS，适配器会明确报错，因为 sing-box SOCKS inbound 没有 TLS 配置字段。
- **Shadowsocks**：支持按 Cedar cipher 生成用户列表；2022 cipher 依赖 UniProxy 返回的 `server_key`。当前 Cedar 的 `buildNodeConfig()` 对 `2022-blake3-chacha20-poly1305` 没有填充 `server_key`，因此该组合会被拒绝。Cedar 配置了服务端 plugin 时也会拒绝启动，因为 sing-box inbound 不提供对应的 plugin 字段。
- **VMess**：TCP（无 HTTP header 混淆）、WebSocket、gRPC、HTTPUpgrade 进入适配器映射范围；Cedar TCP header、H2、XHTTP 等配置当前不支持，会返回错误而不是静默忽略。
- **TUIC / AnyTLS**：按 Cedar 用户 UUID 生成认证信息，并使用节点 TLS 证书；必须提供有效的 `tls_settings.server_name`。
- **统计**：配置生成测试不等于已验证真实协议的 V2Ray API 用户级流量归属。每种协议仍需用测试账号验证流量能否按 UUID 归属并正确调用 `/push`。

## 当前实现边界

1. **用户限速未实现：** Xboard API 返回 `speed_limit`，但当前 Adapter 没有对 sing-box 做 per-user 带宽整形。不要假定面板限速已生效。
2. **设备数限制未实现：** 设备限制依赖在线 IP 数据；当前版本没有实现 `/alive` 与 `/alivelist` 的完整上报/同步，不会伪造在线 IP。
3. **节点状态上报未实现：** 当前版本尚未实现 `/status` 负载上报。
4. **传输层需核对：** 初版支持 TCP（默认）、WebSocket、gRPC、HTTPUpgrade。不同 Cedar/Xboard fork 的 `networkSettings` 结构可能不同，启用非 TCP 前必须对照实际 API 返回值。
5. **TLS / Reality 需联调：** 不同版本的 `tls_settings` 字段可能不同，必须在测试节点上检查生成的配置和 `sing-box check` 结果。
6. **版本固定：** Dockerfile 当前固定使用 sing-box `v1.12.0` 作为测试基线，不代表最新版本；升级前必须回归测试。
7. **构建验证状态：** 新增协议的代码与自动化配置测试处于开发分支验证阶段；CI 构建成功不等于真实协议握手、用户级流量统计和重启恢复已通过。首次部署必须先用测试节点联调，不要直接用于正式用户。

## Xboard UniProxy API 使用

- `GET /api/v1/server/UniProxy/config`
- `GET /api/v1/server/UniProxy/user`
- `POST /api/v1/server/UniProxy/push`

`push` 请求体为用户流量增量 map，值为 `[upload_bytes, download_bytes]`。认证字段通过 query 传递，避免破坏 Xboard 对 POST body 的流量 map 解析。

## 故障排查

### 容器反复重启

```bash
docker compose logs --tail=300
```

检查面板地址、Node ID、节点类型、Token 是否正确；不要把 Token 粘贴到公开 Issue。

### sing-box 配置校验失败

查看日志中生成配置及 `sing-box check` 错误。优先核对节点协议类型、端口、TLS/Reality 字段、证书路径和非 TCP `networkSettings`。

### 节点无法连接

核对 VPS 防火墙与云安全组是否放行节点端口、DNS 是否指向该 VPS、证书域名是否匹配，以及面板节点参数是否与服务端一致。

### 流量没有入账

确认 sing-box V2Ray API 只监听本机 `127.0.0.1:10085`、用户 UUID 与面板用户一致，并检查 `/push` 请求错误。不要手动重置 `state/state.json`，除非已理解可能发生重复入账的后果。

## 反馈问题时请提供

- Cedar/Xboard 的准确版本 / commit；
- 脱敏后的节点配置页面截图；
- `docker compose logs --tail=200`（先删除 Token、UUID、域名私钥等敏感内容）；
- sing-box 配置校验错误文本。

**不要提交 `.env`、证书私钥、Reality 私钥、用户真实 UUID 或 `server_token`。**
