# Xboard UniProxy + sing-box Adapter

Cedar 2025 / Xboard 2025 的多协议节点适配器。每台 VPS 部署一个 Adapter 和一个 sing-box 实例，通过 Xboard UniProxy API 拉取节点配置与用户，并将 sing-box 用户级流量统计增量回传面板。

> **开发分支验收记录（2026-12-31）**：Adapter 分支 `feature/unified-xboard-completion` 的 GitHub Actions Run [#314](https://github.com/vchan-ui/xboard-singbox-adapter/actions/runs/52886183694) 已通过（5 个 Jobs：Windows installer 校验、Docker Compose 构建与运行冒烟测试、Linux amd64、Linux arm64、Windows amd64）。该结果证明对应 CI 环境中的构建和自动化测试通过，不代表已完成 VPS 实机、真实 Xboard 节点互通或生产验收。Release job 按当前决策跳过；未发布新 Release、未打新 Tag、未合并主分支。

> **当前版本：v0.5.0（含 Web UI、节点资源状态上报及 Windows / Linux 原生安装包；实验 / 联调版本）**  
> 当前开发分支已接入用户级双向限速和设备准入代码，并通过自动化构建/单元测试后方可视为代码验证；真实 Cedar/Xboard 节点互通、多节点设备限制、限速实测速率及长期运行恢复仍需测试环境验收。请先使用独立测试节点和测试账号，不要直接承载正式付费用户。

- v0.4.0 保留 CLI 启动方式，提供嵌入式 Web 管理界面与跨平台系统资源监控。
- 支持节点类型：VLESS、Trojan、Hysteria2、SOCKS5、Shadowsocks、VMess、TUIC、AnyTLS。
- 不修改 Cedar/Xboard 面板、Nginx 配置或现有订阅入口（例如 `/s/`）。
- v0.3.0 增加嵌入式 Web 管理界面；CLI 启动方式保持不变，页面与 API 由同一个可执行文件提供。

## 1. 功能范围

当前实现包括：

- 调用 Xboard UniProxy `config` 和 `user` API，读取当前节点配置及用户（仅 `XBOARD_ENABLED=true` 时）。
- **独立 WebUI 模式**：设置 `XBOARD_ENABLED=false` 后无需 Xboard 地址、Token 或 Node ID；只启动 WebUI，不执行面板同步。
- **独立管理台能力与配置**：页面首次打开自动读取已保存节点；协议和传输选项由 `/api/local/capabilities` 提供，只显示独立配置生成器已实现的 VLESS、VMess、Trojan、SOCKS 及其支持组合。
- **独立用户管理生效机制**：新增、删除、凭据轮换及名称/启用状态变更会标记配置待应用，由后台 worker 安全更新本面板管理的 Core；配额、到期、限速和设备限制继续通过后台策略流程处理。用户页打开时定期刷新流量和在线 IP。
- 根据节点类型生成 sing-box inbound 配置。
- **独立模式 Core 进程恢复（开发分支）**：后台 worker 检测 Adapter 自己管理的 sing-box 子进程意外退出，在节点仍启用且未被手动停止时自动重启；连续启动失败采用 10 秒起步、最高 5 分钟的指数退避。不会接管或重启外部 systemd 管理的 Core。
- **恢复回归测试**：CI 使用固定版本的真实 sing-box Core 验证意外退出后自动恢复、通过 Web API 手动停止后不自动拉起，以及节点禁用时不启动 Core；配置应用失败和回滚失败时也验证旧进程恢复。上述测试通过前仅视为开发实现，VPS 长期运行仍待实测。
- 先运行 `sing-box check` 校验候选配置，再替换配置并启动 / 重启 sing-box。
- 启用 sing-box V2Ray API 用户级统计，并将 UUID 对应到 Xboard 用户 ID。
- 可选连接 Xboard NodeWorker WebSocket：独立配置 WS URL / 面板 `server_token`，完成节点认证、`ping`/`pong`、全局 `sync.devices` 快照接收、`request.devices` 请求及本节点 `report.devices` 上报；断线自动重连；检测到已认证会话断开时，Adapter 会立即通知 Core 将设备快照标记为过期，Core 在收到新快照前 fail-open。
- 按统计增量调用 UniProxy `push` API；本地保存统计快照，降低进程重启后重复入账的风险。
- 每台 VPS 使用独立的 Node ID、节点类型、端口和证书配置。

**已接入开发分支、但仍需真实环境验收：**

- **用户级双向限速（代码已接入）**：按用户 UUID 共享上传 / 下载令牌桶，覆盖 TCP、UDP 与 TUN Flow；`speed_limit` 单位为 Mbps，0 表示不限速。策略由独立 gRPC `SyncUserSpeedLimits` 同步，不依赖 WebSocket 设备快照；预算在每个 Core 节点本地共享，不是跨节点的全局总带宽预算。CI 通过不等于真实链路实测速率已验收。
- **在线 IP 与设备准入（代码已接入）**：本节点在线 IP 通过 UniProxy `/alive` 上报；WebSocket 客户端接收全局设备快照。Core 对 TCP / UDP 路由按用户 UUID 与来源 IP 去重，并用节点内 reservation 防止同节点并发绕过限制；快照超过 90 秒会 fail-open。Xboard 当前接口不是跨节点原子预留，多节点同时出现新 IP 时仍可能短暂超限，不能宣称强一致。
- **节点资源状态上报**：已实现 Cedar/Xboard UniProxy `/status`（CPU、内存、Swap、磁盘）。上述资源上报、设备准入及限速仍需在真实面板和 VPS 上完成端到端验收。
- 各协议真实握手、各协议下 V2Ray API 用户流量归属、真实限速速率、设备上限边界、断线重连和长期运行恢复仍需逐一联调。
- 本项目不替代 Cedar/Xboard 面板后台；独立模式提供本地节点与用户管理，不提供订阅转换服务或证书签发服务。

## 开发分支验收边界

| 验收项 | 当前状态 |
|---|---|
| Windows amd64 构建 | **CI 通过** |
| Linux amd64 / arm64 构建 | **CI 通过** |
| Docker Compose 构建与运行冒烟测试 | **CI 通过** |
| Windows 安装脚本语法校验 | **CI 通过** |
| Web UI 部署助手模拟集成测试 | **CI 通过** |
| VPS 实际安装、HTTPS 域名访问 | **待实测** |
| 真实 Cedar/Xboard 节点连接及流量入账 | **待实测** |
| 多 VPS 设备限制、TCP/UDP/TUN 实测速率 | **待实测** |
| 独立模式 Core 意外退出自动恢复 | **代码已接入；CI 验证中，VPS 长期运行待实测** |
| 长期运行、断线恢复及生产稳定性 | **待实测** |

Run #314：[#52886183694](https://github.com/vchan-ui/xboard-singbox-adapter/actions/runs/52886183694)。本次仅记录 CI 自动化验收，不代表发布版本。请勿将 v0.5.0 Release 与当前开发分支功能混为一谈。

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

## 5. 一键安装（Windows / Linux / Docker）

当前已发布的原生安装包版本为 **v0.5.0**，支持 Windows 10/11 x64、Debian/Ubuntu Linux amd64 和 arm64。原生安装不需要在目标机器安装 Go 或 Docker；Linux 原生方式使用 systemd。若要使用本开发分支新增的用户限速、设备策略等功能，请注意这些改动尚未进入 v0.5.0 Release，不能通过下面的 Release 安装命令获得。

**安装前准备：**先在 Cedar/Xboard 创建节点，准备面板基础地址、UniProxy `server_token`、Node ID、节点类型。建议先用独立测试节点和测试账号。安装脚本不会创建面板节点、申请 TLS 证书、配置 DNS 或开放云防火墙端口。

### 方式 A：Linux 原生一键安装（推荐 VPS）

适用于 Debian 12/13、Ubuntu 22.04/24.04，支持 amd64 / arm64，要求 systemd：

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install-linux.sh | sudo bash
```

安装程序会自动识别 CPU 架构、下载 GitHub Latest Release 对应安装包，交互填写面板地址、Token、Node ID 和节点类型，并创建 systemd 服务。默认安装目录为 `/opt/xboard-singbox-adapter`。

安装后管理命令：

```bash
sudo systemctl status xboard-singbox-adapter
sudo journalctl -u xboard-singbox-adapter -f
sudo systemctl restart xboard-singbox-adapter
sudo systemctl stop xboard-singbox-adapter
```

固定安装 v0.5.0（而不是 Latest Release）：

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/v0.5.0/install-linux.sh | sudo VERSION=v0.5.0 bash
```

### 方式 B：Windows 原生一键安装

适用于 Windows 10 / 11 x64，在 PowerShell 中执行：

```powershell
Set-ExecutionPolicy -Scope Process Bypass
$installer = Join-Path $env:TEMP "install-xboard-adapter.ps1"
Invoke-WebRequest "https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install-windows.ps1" -OutFile $installer
& $installer
```

安装程序会下载 Windows AMD64 Release 包，交互填写面板地址、Token、Node ID 和节点类型。默认目录为 `%LOCALAPPDATA%\\XboardSingboxAdapter`，无需安装 Go 或 Docker。

安装后在该目录使用：
- 启动：`start.bat`
- 停止：`stop.bat`
- 管理界面默认仅本机访问：`http://127.0.0.1:9090`（远程请配置 HTTPS 域名与端口）

固定安装 v0.5.0 时，将上面脚本 URL 中的 `/main/` 改为 `/v0.5.0/`。

### 方式 C：Linux Docker Compose 安装

适用于已安装 Docker Engine 和 Docker Compose Plugin 的 Linux VPS。先按 [Docker 官方文档](https://docs.docker.com/engine/install/) 安装 Docker，再执行：

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install.sh -o install.sh
sudo bash install.sh
```

该方式从仓库 main 分支下载源码并在本机 Docker 构建，默认目录为 `/opt/xboard-singbox-adapter`。首次构建需要下载 Go 依赖及 sing-box 源码，耗时取决于网络和 VPS 性能。该脚本与 Windows / Linux 原生安装脚本是不同部署方式，不要在同一目录混合安装。

脚本会交互写入 `.env`，并自动执行 `docker compose up -d --build`。如果需要手动管理容器：

```bash
cd /opt/xboard-singbox-adapter

# 查看 Compose 配置并检查变量
docker compose config

# 构建并后台启动
docker compose up -d --build

# 查看容器状态和实时日志
docker compose ps
docker compose logs -f --tail=200

# 重启 / 停止
docker compose restart
docker compose down
```

也可以不运行安装脚本，手动下载源码后配置 `.env` 再执行 Compose；至少需要设置 `XBOARD_BASE_URL`、`XBOARD_SERVER_TOKEN`、`XBOARD_NODE_ID`、`XBOARD_NODE_TYPE`。可从仓库复制 `.env.example` 后编辑。不要把真实 Token 提交到 Git。

**注意：**上面的自动安装脚本固定从 `main` 分支取源码。当前开发分支尚未发布为正式安装版本；若要测试开发分支功能，需要先明确切换源码分支并核对其 Compose 文件与 Core 版本，不要把 main/Release 安装结果当成开发分支版本。


### TLS 证书配置

TLS 节点需要自行准备与节点域名匹配的证书和私钥：
- Linux / Docker：安装目录下的 `certs/fullchain.pem` 和 `certs/privkey.pem`。
- Windows：安装目录下的 `certs\\fullchain.pem` 和 `certs\\privkey.pem`。

VLESS Reality 使用 Reality 参数，不要将 Reality 私钥当作普通 TLS 证书私钥。安装脚本不会自动签发证书。

### Web UI HTTPS、自定义域名与隐藏端口

Web UI 在 VPS 上仅监听 `127.0.0.1`，本机上游端口可自定义（例如 `9090`），不会作为公网入口展示。推荐通过 VPS Nginx 终止 HTTPS：将你自己的管理子域名（例如 `my.cloudaddy.top`）解析到 VPS，准备与该域名匹配的 TLS 证书，然后运行：

```bash
sudo bash deploy/configure-webui.sh
```

脚本会询问域名、本机上游端口、证书/私钥路径和 Web UI 登录凭据，生成 Nginx HTTPS 反向代理。公网访问使用 `https://my.cloudaddy.top`（标准 443 端口不需要写在 URL 中）；Adapter 的本机端口不对公网开放。以后更换域名时重新运行脚本并提供新域名对应的证书即可。DNS A/AAAA 记录必须指向该 VPS，且公网 80/443 端口可达。该脚本管理自己的 Nginx 配置文件，不会自动申请证书；可先使用 Certbot 等工具签发证书。详细步骤见 [Windows / Linux 安装指南](docs/INSTALL.md)。

## 6. 环境变量

安装目录：`/opt/xboard-singbox-adapter`。示例配置见 [`.env.example`](.env.example)。

| 变量 | 说明 |
|---|---|
| `XBOARD_ENABLED` | 是否启用 Xboard 联动，默认 `true`；独立 WebUI 模式设为 `false` |
| `XBOARD_BASE_URL` | 面板基础 URL，不带 UniProxy API 路径；独立模式留空 |
| `XBOARD_SERVER_TOKEN` | Xboard 服务端 Token，必须保密 |
| `XBOARD_NODE_ID` | 当前 VPS 对应节点 ID |
| `XBOARD_NODE_TYPE` | `vless` / `trojan` / `hysteria` / `socks` / `shadowsocks` / `vmess` / `tuic` / `anytls` |
| `POLL_SECONDS` | Adapter 配置与用户轮询间隔，默认 60 秒，最小接受值为 10 秒 |
| `SINGBOX_BIN` | sing-box 可执行文件路径 |
| `SINGBOX_CONFIG_PATH` | sing-box 配置文件路径 |
| `SINGBOX_STATS_ADDR` | V2Ray Stats API 地址，默认 `127.0.0.1:10085` |
| `STATE_PATH` | 本地流量统计快照路径 |
| `TLS_CERT_FILE` | 节点协议使用的 TLS 证书路径 |
| `TLS_KEY_FILE` | 节点协议使用的 TLS 私钥路径 |
| `WEB_ADDR` | Web UI 本地监听 IP:端口，默认 `127.0.0.1:9090`；不是公网域名 |
| `WEB_USERNAME` / `WEB_PASSWORD` | Web UI Basic Auth；通过 Nginx 公开访问时必须配置强密码 |

修改 `.env` 后重建：

```bash
cd /opt/xboard-singbox-adapter
docker compose up -d --build
```

## 7. Web UI 管理界面（VPS 域名 + HTTPS）

Web UI 由 Adapter 在 VPS 本机提供 HTTP 上游服务，默认只绑定 `127.0.0.1:9090`。公网 HTTPS 由 VPS 上的 Nginx 负责，浏览器只访问域名，例如：

```text
https://my.cloudaddy.top
```

**端口分为两层：**
- 公网入口：Nginx 的 HTTPS 443 端口（标准端口，URL 不显示端口）。
- 内部上游：Adapter 的 `WEB_ADDR` 端口，例如 `127.0.0.1:9090`。可以自定义，但只在 VPS 本机监听，不会出现在浏览器 URL，也不应开放公网访问。

### 首次配置或更换域名

1. 将管理子域名的 DNS A 记录指向这台 VPS；若配置 AAAA，也必须指向可用的 IPv6 地址。
2. 为这个子域名签发 HTTPS 证书。默认使用 Certbot 路径 `/etc/letsencrypt/live/域名/fullchain.pem` 和 `privkey.pem`；也可在脚本中填写已有证书的实际路径。
3. 在 VPS 上运行配置助手：

```bash
cd /opt/xboard-singbox-adapter
sudo bash deploy/configure-webui.sh
```

脚本会询问域名、Adapter 本机端口、证书路径和 Web UI 登录账号密码；随后更新 `.env`、生成独立 Nginx 虚拟主机、检查 Nginx 配置、重启 Adapter 并 reload Nginx。它不会修改 Xboard 主站的 Nginx 配置文件。

以后更换域名时，先解析新域名到同一台 VPS、为新域名准备证书，再次运行该脚本输入新域名即可。脚本使用独立的 `xboard-adapter-webui.conf`，会替换这份 Web UI 站点配置，不需要修改程序代码或重新编译。

配置助手会优先识别 aaPanel 的 `/www/server/panel/vhost/nginx/` 站点目录；普通 Debian/Ubuntu Nginx 则使用 `sites-available` 或 `conf.d`。

### 安全要求

- Adapter 必须绑定 loopback；程序会拒绝 `0.0.0.0` 等公网监听地址。
- 通过域名公开访问时必须设置强 `WEB_USERNAME` / `WEB_PASSWORD`。
- 公网只开放 Nginx 的 80/443（80 用于跳转 HTTPS 或证书验证）；Adapter 内部端口和 Stats API 不得对公网开放。
- 管理域名应使用独立子域名，例如 `my.cloudaddy.top`，不要与 Xboard 主站使用同一个主机名。
- 如果 VPS 的 80 端口受端口转发限制，证书申请需要使用可用的 DNS-01 验证或你现有的证书签发方式；配置助手不会擅自更改云厂商端口映射。
- Windows 本机运行仍可使用 loopback HTTP；本配置助手面向 Linux VPS + Nginx + systemd 部署。

页面、状态 API 和日志不会展示 Adapter 内部 Web UI 监听地址。Web UI 提供 Adapter / sing-box 状态、节点信息、系统资源、流量趋势、最近日志和服务控制；它不替代 Cedar/Xboard 面板。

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


## 14. Windows / Linux 原生一键部署

Windows x64 与 Linux amd64 / arm64 的原生安装命令已集中在 [第 5 节：一键安装](#5-一键安装windows--linux--docker)，避免 README 出现两套可能不一致的命令。安装包内容、参数、Web UI 和设备同步配置详见 [安装指南](docs/INSTALL.md) 与 [测试指南](docs/TESTING.md)。

Adapter 在每次成功拉取用户后，都会通过独立的 `SyncDeviceLimits` RPC 同步设备数量策略。套餐 / 设备上限变更和用户删除会及时更新 Core 策略，但不会刷新 WebSocket 全局 IP 快照的有效期；只有新的 `sync.devices` 才会刷新快照。空用户列表会清空设备限制策略。若用户已从有效 `/user` 响应中移除，其 inbound 配置也会更新并重启 sing-box，关闭该进程上的现有会话，同时清除 Core 中该用户的设备策略。
