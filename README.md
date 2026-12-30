# Xboard UniProxy + sing-box Adapter

Cedar 2025 / Xboard 2025 的多协议节点适配器。每台 VPS 部署一个 Adapter 和一个 sing-box 实例，通过 Xboard UniProxy API 拉取节点配置与用户，并将 sing-box 用户级流量统计增量回传面板。

> **当前版本：v0.5.0（含 Web UI、节点资源状态上报及 Windows / Linux 原生安装包；实验 / 联调版本）**  
> 当前开发分支已接入用户级双向限速和设备准入代码，并通过自动化构建/单元测试后方可视为代码验证；真实 Cedar/Xboard 节点互通、多节点设备限制、限速实测速率及长期运行恢复仍需测试环境验收。请先使用独立测试节点和测试账号，不要直接承载正式付费用户。

- v0.4.0 保留 CLI 启动方式，提供嵌入式 Web 管理界面与跨平台系统资源监控。
- 支持节点类型：VLESS、Trojan、Hysteria2、SOCKS5、Shadowsocks、VMess、TUIC、AnyTLS。
- 不修改 Cedar/Xboard 面板、Nginx 配置或现有订阅入口（例如 `/s/`）。
- v0.3.0 增加嵌入式 Web 管理界面；CLI 启动方式保持不变，页面与 API 由同一个可执行文件提供。

## 1. 功能范围

当前实现包括：

- 调用 Xboard UniProxy `config` 和 `user` API，读取当前节点配置及用户。
- 根据节点类型生成 sing-box inbound 配置。
- 先运行 `sing-box check` 校验候选配置，再替换配置并启动 / 重启 sing-box。
- 启用 sing-box V2Ray API 用户级统计，并将 UUID 对应到 Xboard 用户 ID。
- 可选连接 Xboard NodeWorker WebSocket：独立配置 WS URL / 面板 `server_token`，完成节点认证、`ping`/`pong`、全局 `sync.devices` 快照接收、`request.devices` 请求及本节点 `report.devices` 上报；断线自动重连；检测到已认证会话断开时，Adapter 会立即通知 Core 将设备快照标记为过期，Core 在收到新快照前 fail-open。
- 按统计增量调用 UniProxy `push` API；本地保存统计快照，降低进程重启后重复入账的风险。
- 每台 VPS 使用独立的 Node ID、节点类型、端口和证书配置。

**当前尚未实现或尚未验证：**

- Xboard 用户级双向限速已接入 sing-box Core：按用户 UUID 共享上传 / 下载令牌桶，覆盖 TCP、UDP 与 TUN Flow；`speed_limit` 单位为 Mbps，0 表示不限速。策略由独立 gRPC `SyncUserSpeedLimits` 同步，不依赖 WebSocket 设备快照；预算在每个 Core 节点本地共享，不是跨节点的全局总带宽预算。
- 本节点在线 IP 已通过 UniProxy `/alive` 上报；开发分支新增 Xboard WebSocket 跨节点设备快照同步客户端。sing-box Core 已接入快照准入检查：对 TCP / UDP 路由按用户 UUID 与来源 IP 去重，使用本机 reservation 防止同节点并发连接绕过限制；快照超过 90 秒会 fail-open。由于 Xboard 当前接口不是原子预留，多节点同时出现新 IP 时仍可能短暂超限，不能宣称强一致。
- 已实现 Cedar/Xboard UniProxy `/status` 节点资源上报（CPU、内存、Swap、磁盘）；设备数量限制与用户级双向限速已接入开发分支，但仍需真实面板 / 多节点 / 实测速率验收。
- 各协议真实握手及各协议下 V2Ray API 用户流量归属仍需逐一联调。
- 本项目不提供用户管理面板、订阅转换服务或证书签发服务。

## 2. 架构

```text
Cedar / Xboard
  ├─ GET  /api/v1/server/UniProxy/config
  ├─ GET  /api/v1/server/UniProxy/user
  └─ POST /api/v1/server/UniProxy/push
                 ▲
                 │ HTTPS
                 ▼
        Adapter（每台 VPS 一个）
                 │
                 ├─ 生成并校验 sing-box 配置
                 ├─ 拉取用户 / 推送流量增量
                 ├─ 本机 V2Ray Stats API（流量统计）
                 ├─ 定制 QueryOnlineIPs RPC（本机在线 IP 快照）
                 └─ Xboard NodeWorker WebSocket（跨节点设备快照同步）
                              │
                              ▼
                       sing-box inbound
```

## 3. 协议支持与兼容边界

| Xboard 节点类型 | `XBOARD_NODE_TYPE` | 当前配置生成范围 / 注意事项 |
|---|---|---|
| VLESS | `vless` | TCP；WebSocket、gRPC、HTTPUpgrade；TLS / Reality 按面板返回配置生成 |
| Trojan | `trojan` | TCP 及已实现的传输层；使用节点 TLS 证书 |
| Hysteria2 | `hysteria` | Xboard 内部类型为 `hysteria`，且 `version` 必须为 `2` |
| SOCKS5 | `socks` | 用户 UUID 同时作为 username 和 password；不支持 SOCKS inbound TLS |
| Shadowsocks | `shadowsocks` | 按 Cedar cipher 生成用户密码；2022 cipher 需要 `server_key` |
| VMess | `vmess` | TCP（无 header 混淆）、WebSocket、gRPC、HTTPUpgrade；TLS 参数需核对 |
| TUIC | `tuic` | UUID / password 用户认证；要求有效的 TLS server name |
| AnyTLS | `anytls` | UUID 密码认证；要求有效的 TLS server name |

### Xboard WebSocket 设备同步与限制

启用跨节点设备限制时，需要在 `.env` 中额外配置：

- `XBOARD_WS_URL`：Xboard `NodeWorker` 实际监听的 WebSocket 地址，必须带端口，例如 `wss://panel.example.com:PORT`；不要猜端口，应使用面板部署时配置的监听端口。
- `XBOARD_WS_TOKEN`：面板后台 `server_token`，用于 `NodeWorker` WebSocket 节点认证。它与 UniProxy HTTP Token 分开配置；若两者确实相同，也请显式填写。

Adapter 在初次拉取用户后启动 WebSocket，认证成功后请求全局设备快照，并持续上报本节点 IP，并在每次上报后请求最新全局快照，避免依赖面板只向当前上报节点推送更新。sing-box Core 接收快照与每个用户的 `device_limit`，在已认证连接进入 TCP / UDP 路由前检查新来源 IP。设备按 IP 去重，与 Xboard `DeviceStateService` 的计数方式一致。WebSocket 断开时 Adapter 会立即调用 Core 的 `InvalidateDeviceState` RPC，使旧的跨节点设备快照立即失效并 fail-open；同时继续通过 HTTP `/alive` 维护本节点在面板侧的设备状态。WebSocket 重新认证后，Core 仍保持 fail-open，直到收到新的 `sync.devices` 快照。若 RPC 暂时不可达，Core 的 90 秒快照超时仍是最后一道 fail-open 保护。未配置 WebSocket 时设备限制不启用。

**一致性边界：** Core 在每个节点内做并发 reservation，但 Xboard `sync.devices` 是最终一致快照，不是跨节点原子预留。因此两个不同节点同时接入同一用户的新 IP，仍存在短暂竞态。快照超过 90 秒时为避免错误拒绝，Core 会 fail-open。严格全局硬限制需要 Xboard 提供原子 check-and-reserve 接口。

### 传输层

当前适配器实现的非 TCP transport 映射为：

- WebSocket（`ws`）
- gRPC（`grpc`）
- HTTPUpgrade（`httpupgrade`）

TCP 是默认传输。Cedar TCP header 混淆、H2、XHTTP 等当前不在支持范围内；遇到不支持的设置时，适配器应返回错误，不应假装配置成功。不同 Cedar/Xboard 分支的 `networkSettings` 字段结构可能不同，部署前应以实际 UniProxy config API 返回值为准。

### 协议专项限制

- **SOCKS5**：使用用户 UUID 作为用户名和密码。sing-box SOCKS inbound 没有本适配器可用的 TLS 配置项；若 Cedar 节点启用了 TLS，适配器会拒绝该配置，请在测试节点关闭 TLS。
- **Shadowsocks**：普通 cipher 使用用户 UUID 作为用户密码。Shadowsocks 2022 cipher 需要 Cedar API 返回 `server_key`；若字段缺失会拒绝启动。Cedar 配置服务端 plugin 时当前会拒绝启动，因为当前 sing-box inbound 映射没有实现该 plugin 配置。
- **VMess**：支持范围如上表。TCP header 混淆、H2、XHTTP 等配置不支持；不要将其误认为完整兼容所有 VMess 传输方式。
- **TUIC / AnyTLS**：必须提供可用的 TLS server name，并在 VPS 上放置与节点域名匹配的证书和私钥。
- **VLESS Reality**：Reality 私钥及 handshake 等参数必须与 Cedar 返回字段一致。Reality 私钥不是 TLS 证书私钥，不能混用。

## 4. 部署前准备

### 系统要求

- Debian 12 / 13 或 Ubuntu 22.04 / 24.04（其他发行版需自行验证）。
- Docker Engine 与 Docker Compose Plugin。
- VPS 能通过 HTTPS 访问 Cedar / Xboard UniProxy API。
- 已在面板创建节点，并准备好该节点的 Node ID、节点类型、监听端口及传输层配置。
- TLS 节点已准备匹配域名的证书和私钥。

检查 Docker：

```bash
docker --version
docker compose version
```

### 节点规划示例

每个协议节点可以放在独立 VPS。以下仅为部署规划示例，不要求一次创建全部节点。

| 示例 VPS | 面板节点 | `XBOARD_NODE_TYPE` |
|---|---|---|
| VPS 01 | VLESS | `vless` |
| VPS 02 | Hysteria2 | `hysteria` |
| VPS 03 | Trojan | `trojan` |
| VPS 04 | SOCKS5 | `socks` |
| VPS 05 | Shadowsocks | `shadowsocks` |
| VPS 06 | VMess | `vmess` |
| VPS 07 | TUIC | `tuic` |
| VPS 08 | AnyTLS | `anytls` |

每台 VPS 只填写自己对应的 Node ID 和节点类型，不要把不同节点的配置混用。首次测试建议只绑定测试用户组。

## 5. 一键安装

### 第一步：安装 Docker

如果系统尚未安装 Docker，请按 Docker 官方文档安装：

- Docker Engine: https://docs.docker.com/engine/install/
- Docker Compose Plugin: https://docs.docker.com/compose/install/linux/

### 第二步：下载并运行安装脚本

在每台 VPS 分别执行：

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install.sh -o install.sh
sudo bash install.sh
```

脚本会交互式询问：

1. **Xboard 面板基础地址**：例如 `https://panel.example.com`，只填写面板基础 URL，不要附加 `/api/v1/server/UniProxy`。
2. **server_token**：输入时不回显。
3. **Node ID**：填写当前 VPS 对应的 Cedar/Xboard 节点 ID。
4. **节点类型**：从 `vless`、`trojan`、`hysteria`、`socks`、`shadowsocks`、`vmess`、`tuic`、`anytls` 中选择。

脚本会下载 main 分支代码、创建 `/opt/xboard-singbox-adapter`、生成权限为 `600` 的 `.env`，并执行 Docker Compose 构建和启动。若目录中已有 `.env`，脚本不会覆盖它。

> 安装脚本要求先安装 Docker 和 Docker Compose Plugin。首次构建需要下载依赖，耗时取决于 VPS 网络和 CPU。

### 第三步：放置证书（TLS 节点）

默认宿主机证书目录：

```text
/opt/xboard-singbox-adapter/certs/fullchain.pem
/opt/xboard-singbox-adapter/certs/privkey.pem
```

默认容器内路径：

```dotenv
TLS_CERT_FILE=/etc/xboard/certs/fullchain.pem
TLS_KEY_FILE=/etc/xboard/certs/privkey.pem
```

将匹配节点域名的证书和私钥放入对应目录，并限制私钥文件权限。VLESS Reality 使用的是 Reality 参数，不要把 Reality 私钥当作 TLS 证书私钥。

### 第四步：检查服务

```bash
cd /opt/xboard-singbox-adapter
docker compose ps
docker compose logs -f --tail=200
```

检查 Adapter 是否成功获取 config / user、生成配置、通过 `sing-box check` 并启动 sing-box。再使用测试账号进行真实连接和小流量测试，确认面板有正确的流量增量。

## 6. 环境变量

安装目录：`/opt/xboard-singbox-adapter`。示例配置见 [`.env.example`](.env.example)。

| 变量 | 说明 |
|---|---|
| `XBOARD_BASE_URL` | 面板基础 URL，不带 UniProxy API 路径 |
| `XBOARD_SERVER_TOKEN` | Xboard 服务端 Token，必须保密 |
| `XBOARD_NODE_ID` | 当前 VPS 对应节点 ID |
| `XBOARD_NODE_TYPE` | `vless` / `trojan` / `hysteria` / `socks` / `shadowsocks` / `vmess` / `tuic` / `anytls` |
| `POLL_SECONDS` | Adapter 配置与用户轮询间隔，默认 60 秒，最小接受值为 10 秒 |
| `SINGBOX_BIN` | sing-box 可执行文件路径 |
| `SINGBOX_CONFIG_PATH` | sing-box 配置文件路径 |
| `SINGBOX_STATS_ADDR` | V2Ray Stats API 地址，默认 `127.0.0.1:10085` |
| `STATE_PATH` | 本地流量统计快照路径 |
| `WEB_ADDR` | Web UI 监听地址，默认 `127.0.0.1:9090` |
| `WEB_USERNAME` | Web UI Basic Auth 用户名；远程监听时必填 |
| `WEB_PASSWORD` | Web UI Basic Auth 密码；远程监听时必填，建议使用长随机密码 |
| `TLS_CERT_FILE` | 容器内 TLS 证书路径 |
| `TLS_KEY_FILE` | 容器内 TLS 私钥路径 |

修改 `.env` 后重建：

```bash
cd /opt/xboard-singbox-adapter
docker compose up -d --build
```

## 7. Web UI 管理界面（v0.5.0）

启动 Adapter 后，浏览器管理界面默认地址为 `http://127.0.0.1:9090`。在 Docker Compose 的 `network_mode: host` 模式下，页面由宿主机网络直接提供。远程管理建议通过 SSH 隧道访问：

```bash
ssh -L 9090:127.0.0.1:9090 user@YOUR_VPS
```

然后在本地浏览器打开 `http://127.0.0.1:9090`。

如确需监听远程网卡，必须设置用户名和强密码，例如：

```dotenv
WEB_ADDR=0.0.0.0:9090
WEB_USERNAME=admin
WEB_PASSWORD=请替换为足够长的随机密码
```

同时应使用防火墙限制来源 IP，并优先通过 HTTPS 反向代理访问。不要将未加密的管理端口直接暴露到公网。Web UI 当前提供 Adapter / sing-box 状态、节点信息、CPU / 内存 / Swap / 磁盘使用率、最近一次成功状态上报时间、流量趋势、最近日志、手动配置同步及 sing-box 启停 / 重启。资源指标由 gopsutil 在 Windows / Linux 采集，并按面板 `push_interval`（最低 60 秒）向 UniProxy `/status` 上报。若采集或上报失败，页面会显示错误和最近成功上报时间，不会用虚构的 0 值代替。该界面不替代 Xboard 面板；在线 IP 同步、设备准入和用户级双向限速已在开发分支接入，但尚未完成真实面板及多节点验收。

## 8. 更新、重启与卸载

查看日志：

```bash
cd /opt/xboard-singbox-adapter
docker compose logs -f --tail=200
```

重启：

```bash
docker compose restart
```

停止容器（保留本地配置、证书和状态文件）：

```bash
docker compose down
```

更新前先备份 `.env`、`state/` 和 `certs/`。不要随意删除 `state/`，否则可能丢失流量计数快照并增加重复入账风险。安装脚本检测到已有 `.env` 时不会覆盖，因此升级后应自行核对新增或变化的环境变量。

彻底卸载前先停止容器；确认不再需要本地配置、证书和流量快照后，再手动删除 `/opt/xboard-singbox-adapter`。

## 9. 建议的联调验收顺序

建议一次只验证一种协议、一台 VPS：

1. 在 Cedar/Xboard 创建独立测试节点，确认协议类型、端口、用户组及传输层设置。
2. 记录 Node ID，在对应 VPS 安装 Adapter。
3. 检查日志中的 API 拉取、配置生成、`sing-box check` 和进程启动结果。
4. 用测试账号导入 / 连接节点，验证真实协议握手。
5. 产生少量上传和下载流量，核对 Xboard 对应用户的流量增量。
6. 重启 Adapter / sing-box，再次产生流量，检查是否重复入账或漏记。
7. 对 TLS、传输层、多个用户和多协议分别重复测试。
8. 只有在验收通过后，才考虑扩大到真实用户。

**CI 构建成功仅代表代码可构建及自动化测试通过，不代表上述联调步骤已经完成。**

## 10. UniProxy API

当前 Adapter 使用以下接口：

- `GET /api/v1/server/UniProxy/config`
- `GET /api/v1/server/UniProxy/user`
- `POST /api/v1/server/UniProxy/push`
- `POST /api/v1/server/UniProxy/alive`（用户 ID → 当前 IP 列表；无连接用户发送空列表以清理该节点旧设备记录）
- `POST /api/v1/server/UniProxy/status`（`cpu` 百分比；`mem`、`swap`、`disk` 的 `total` / `used` 均为字节）

`push` 使用用户 ID 对应的流量增量 map，流量值为 `[upload_bytes, download_bytes]`。请求认证参数包含 `token`、`node_id` 和 `node_type`。具体字段应以正在使用的 Cedar/Xboard fork 的 API 实际响应为准。

## 11. 故障排查

### 容器反复重启

```bash
cd /opt/xboard-singbox-adapter
docker compose logs --tail=300
```

核对面板基础地址、Node ID、节点类型和 Token。不要把 Token 粘贴到公开 Issue 或聊天记录。

### sing-box 配置校验失败

检查日志中的错误信息，重点核对：

- 节点类型与 `XBOARD_NODE_TYPE` 是否一致；
- 端口、TLS / Reality 参数和证书路径是否正确；
- 非 TCP transport 的 Cedar `networkSettings` 是否符合当前映射；
- SOCKS5 是否错误开启 TLS；
- Shadowsocks 2022 是否缺少 `server_key`，或启用了暂不支持的 plugin。

### 节点无法连接

检查 DNS 是否指向当前 VPS、云安全组和系统防火墙是否放行节点端口、证书域名是否匹配，以及客户端配置与面板节点参数是否一致。

### 流量没有入账

确认 定制 sing-box V2Ray API 仅监听本机 `127.0.0.1:10085`；不要用上游未包含 `QueryOnlineIPs` 扩展的 sing-box 二进制替代发行包，检查用户 UUID 与 Xboard 用户是否匹配，并查看 Adapter 日志中的 `push` 请求错误。不要在不了解后果时手动重置 `state/state.json`。

## 12. 安全注意事项

- 不要将 `.env`、`server_token`、TLS 私钥、Reality 私钥或真实用户 UUID 提交到 GitHub。
- 不要将 sing-box Stats API（默认 `127.0.0.1:10085`）暴露到公网。
- 只开放节点实际需要的端口；本项目不会自动配置云厂商安全组或系统防火墙。
- 不要在公开 Issue 上传未脱敏日志、完整配置或包含用户凭据的截图。
- 首次部署使用测试节点和测试账号，确认真实连接及流量入账后再扩大使用范围。

## 13. 反馈问题时请提供

- Cedar/Xboard 的准确版本或 commit；
- 脱敏后的节点配置截图；
- `docker compose logs --tail=200`（删除 Token、UUID、私钥等敏感信息）；
- sing-box 配置校验错误文本；
- 出问题的协议类型、transport 类型及复现步骤。

---

**免责声明：** 本项目是 Cedar/Xboard 与 sing-box 的实验性集成适配代码。不同 Xboard fork 的 UniProxy 响应字段可能存在差异，部署者必须在自己的测试环境完成兼容性、安全性和流量统计验证。


## 14. Windows / Linux 原生一键部署（v0.5.0 起）

除现有 Docker Compose 方案外，v0.5.0 提供原生部署路径：Windows x64 使用 PowerShell 安装脚本；Linux amd64 / arm64 使用 systemd 安装脚本。原生方式不需要目标机器安装 Go 或 Docker。v0.5.0 Release 已将对应平台安装脚本和文档打入发行包。

### Windows 10 / 11 x64

在 PowerShell 执行：

```powershell
Set-ExecutionPolicy -Scope Process Bypass
$script = "$env:TEMP\install-xboard-adapter.ps1"
Invoke-WebRequest "https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install-windows.ps1" -OutFile $script
& $script
```

默认安装到 `%LOCALAPPDATA%\XboardSingboxAdapter`，交互填写面板基础地址、Token、Node ID 和节点类型。脚本生成受当前用户与 SYSTEM ACL 保护的 `.env`，创建 `start.bat` / `stop.bat` 并启动 Adapter。管理界面为 `http://127.0.0.1:9090`。

### Linux Debian / Ubuntu amd64 / arm64

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install-linux.sh -o install-linux.sh
sudo bash install-linux.sh
```

脚本识别 CPU 架构、下载对应 Release 压缩包、交互生成权限为 0600 的 `.env`，并注册 systemd 服务。常用命令：

```bash
systemctl status xboard-singbox-adapter
journalctl -u xboard-singbox-adapter -f
systemctl restart xboard-singbox-adapter
systemctl stop xboard-singbox-adapter
```

Web UI 默认只监听本机。远程查看请使用 SSH 隧道，不要直接公开 9090 端口。

### 测试与验收

- 安装教程：[`docs/INSTALL.md`](docs/INSTALL.md)
- Windows / Linux 验收清单：[`docs/TESTING.md`](docs/TESTING.md)
- Release 包提供 `SHA256SUMS`，下载后可校验文件完整性。
- 原生部署与 Docker 部署互不覆盖；现有 `install.sh` 仍保留 Docker Compose 安装方式。

注意：安装脚本不会自动创建 Xboard 节点、配置 DNS / 云防火墙或签发证书。真实协议握手、流量入账和重启恢复必须在目标 Windows / Linux 系统分别完成测试。


The adapter also sends a metadata-only `SyncDeviceLimits` update on every successful user poll. This updates plan/device-limit changes and removes deleted users' device policy without refreshing the WebSocket global-IP snapshot age; only `sync.devices` refreshes that snapshot. Empty user snapshots clear all device-limit policies. A user removed from the active `/user` response is removed from the generated inbound config (which restarts sing-box and closes existing sessions) as well as the Core policy maps.

