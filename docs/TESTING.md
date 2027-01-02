# Windows / Linux 平台部署验收测试

本文用于验证 v0.5.0 原生安装包和安装流程。CI 编译及打包成功不等于目标操作系统真实运行验收通过；仍需在 Windows / Linux 目标机器上完成安装、节点连接、流量入账和重启恢复测试。

## 0. 当前自动化验收记录

截至 2026-12-31，Adapter 开发分支 `feature/unified-xboard-completion` 的 [GitHub Actions Run #314](https://github.com/vchan-ui/xboard-singbox-adapter/actions/runs/52886183694) 已完成且结论为成功。5 个 Jobs 全部成功：

| CI Job | 结果 | 覆盖范围 |
|---|---|---|
| Validate Windows installer script | 通过 | Windows 安装脚本语法/静态校验 |
| Docker Compose build and runtime smoke test | 通过 | Compose 配置、镜像构建、容器启动、Web UI 健康接口、权限与状态持久化冒烟检查 |
| Build linux-amd64 | 通过 | Adapter/Core 构建、Linux 部署脚本语法及 Web UI 部署助手集成测试、打包 |
| Build linux-arm64 | 通过 | 同上，arm64 目标 |
| Build windows-amd64 | 通过 | Adapter/Core 构建、安装脚本校验及打包 |

**CI 能证明的范围：**指定 commit 在 GitHub Actions 环境中可构建，且上述自动化检查通过。

**CI 不能证明的范围：**真实 VPS 安装与公网 HTTPS、真实 Cedar/Xboard API 兼容、各节点协议握手、真实流量入账、限速实测速率、多节点设备限制、跨节点竞态处理、断线恢复及生产长期稳定性。这些项目仍必须按本文后续步骤实测并记录证据。

当前没有发布新的正式 Release：Run #314 的 Release job 为 skipped；没有新 Tag，也没有合并主分支。不要把 v0.5.0 已发布安装包当作包含当前开发分支新增功能的发行包。



## 1. 测试前提

- 使用独立 Cedar/Xboard 测试节点和测试账号。
- 每次只测一种协议、一个节点；先从 VLESS TCP 开始。
- 准备节点端口、防火墙规则、域名解析和 TLS 证书（如适用）。
- 不要把 Token、UUID、私钥或完整 .env 上传到 Issue。

## 2. Windows 10 / 11 x64

1. 解压 Release ZIP，确认包含 `xboard-adapter.exe`、`sing-box.exe`、`.env.example`、README 和部署脚本。
2. 执行 PowerShell 安装脚本，完成交互式配置。
3. 确认 `.env` ACL 仅允许当前用户和 SYSTEM 读取。
4. 启动后打开 `http://127.0.0.1:9090`。
5. 检查 Adapter 版本、Node ID、节点类型、CPU / 内存 / Swap / 磁盘指标和日志。
6. 检查日志中 config / user 拉取、配置校验和 sing-box 启动结果。
7. 用测试客户端连接节点，产生少量上下行流量，核对面板用户流量。
8. 分别重启 Adapter 和 Windows，检查状态快照、启动行为及流量增量。

PowerShell 快速检查：

```powershell
Get-Process xboard-adapter, sing-box -ErrorAction SilentlyContinue
Test-NetConnection 127.0.0.1 -Port 9090
Invoke-RestMethod http://127.0.0.1:9090/api/status
```

## 3. Linux amd64 / arm64

1. 确认 `uname -m` 与安装包架构匹配。
2. 运行 `install-linux.sh`，检查 systemd 服务已启用。
3. 执行 `systemctl status xboard-singbox-adapter`。
4. 执行 `journalctl -u xboard-singbox-adapter -n 200 --no-pager`。
5. 通过 SSH 隧道打开 Web UI：`ssh -L 9090:127.0.0.1:9090 user@SERVER`。
6. 重复节点配置拉取、连接、流量入账和重启测试。

## 4. Windows / Linux 实机验收记录表

| 项目 | 预期结果 | 结果 |
|---|---|---|
| 安装包完整性 | 两个可执行文件和说明文档存在 | 待测 |
| Adapter 启动 | 进程持续运行，无立即退出 | 待测 |
| Web UI | 本机 9090 可访问 | 待测 |
| 资源监控 | CPU / 内存 / Swap / 磁盘显示有效值 | 待测 |
| 面板 API | config / user 拉取成功 | 待测 |
| sing-box | 配置检查通过且进程正常 | 待测 |
| 协议握手 | 测试客户端成功连接 | 待测 |
| 流量回传 | 测试用户流量增量正确 | 待测 |
| 重启恢复 | Adapter / sing-box 重启后恢复 | 待测 |
| 安全 | Web UI 仅本机监听，凭据未泄露 | 待测 |

## 4A. VPS Web UI HTTPS 与域名部署验收

以下项目需要在真实 VPS 上执行；CI 的 mock 测试不能替代本节：

| 项目 | 预期结果 | 结果 |
|---|---|---|
| DNS | 管理域名 A/AAAA 指向正确 VPS | 待测 |
| 证书 | 证书域名匹配，证书与私钥匹配 | 待测 |
| 内部监听 | Adapter Web UI 仅监听 `127.0.0.1:<自定义端口>` | 待测 |
| 公网入口 | Nginx 通过 HTTPS 443 代理到本机上游，URL 不暴露内部端口 | 待测 |
| 认证 | Web UI 登录凭据有效，未配置弱口令 | 待测 |
| 端口暴露 | Adapter 上游端口及 Stats API 不可从公网访问 | 待测 |
| 域名切换 | 重新运行助手后新域名生效，旧配置被替换 | 待测 |
| 证书续期 | Certbot deploy hook 通过 `nginx -t` 后 reload Nginx | 待测 |
| 回滚/故障处理 | 配置失败时确认 .env、Nginx 配置及服务状态 | 待测 |

## 5. 在线 IP 同步（开发分支）

该功能依赖本分支打包的定制 sing-box 核心，不能用上游 sing-box v1.12.0 二进制替换。Adapter 每个 push 周期会：

1. 通过本机 V2Ray Stats gRPC 的 `QueryOnlineIPs` 查询当前连接快照。
2. 将 sing-box 用户 UUID 映射为 Xboard 数字用户 ID。
3. 调用 `POST /api/v1/server/UniProxy/alive`，上报每个用户当前 IP；已知但无活动连接的用户以空数组上报，清理该节点的旧设备记录。
4. 通过 Xboard 用户设备页面核对在线 IP；`alivelist` 只返回设备数量，不返回 IP 集合，不能单独用它判断某个 IP 是否已登记。

验收时至少覆盖：同一用户多连接同 IP 去重、同一用户多 IP、IPv4 / IPv6、连接断开后清理、Adapter 重启后重新上报，以及多个用户互不串号。不要仅凭 gRPC 查询成功就认定面板已正确更新。

## 6. 用户管理控制设计

实现状态、数据同步链路和一致性边界见 [`USER_CONTROL_DESIGN.md`](USER_CONTROL_DESIGN.md)。当前开发分支已将用户级双向限速和基于 WebSocket 全局 IP 快照的设备准入接入 Core；这不等于已经完成真实面板或多 VPS 生产验收。`alivelist` 只返回设备数量，不返回 IP 集合；Core 的设备识别依赖 NodeWorker WebSocket 的 `sync.devices` 全局 IP 快照，而不是单凭 `alivelist` 数量作拒绝判断。

## 11. 已知限制

- Windows / Linux 安装脚本只负责部署与启动，不会自动创建面板节点、配置 DNS / 云防火墙或签发 TLS 证书。
- Web UI 默认仅监听 loopback。远程访问应使用 SSH 隧道；不要直接暴露 9090。
- SOCKS5 节点当前不支持 inbound TLS；Shadowsocks plugin、部分 VMess 传输仍不在完整支持范围。跨节点设备数量限制已接入开发分支，必须配置 Xboard WebSocket，且仍需真实多节点验收。用户级双向限速已接入 Core，Xboard `speed_limit` 以 Mbps 为单位、0 表示不限速；Adapter 通过独立 gRPC `SyncUserSpeedLimits` 同步，覆盖 TCP、UDP 和 TUN Flow。在线 IP `/alive` 作为 WebSocket 断线期间的设备状态回退路径。
- 真实协议握手和 Cedar/Xboard 流量入账必须在目标系统分别验收。


## 7. 跨节点设备限制（需 Xboard WebSocket）

1. 在测试面板确认 NodeWorker WebSocket 实际监听地址和端口。
2. 在 Adapter 的 `.env` 配置 `XBOARD_WS_URL` 和独立的 `XBOARD_WS_TOKEN`，重启服务。
3. 检查日志出现 WebSocket authenticated，且没有 token / node ID 错误。
4. 同一用户先从节点 A 建立连接，确认 Xboard 的设备列表出现来源 IP。
5. 保持节点 A 连接，再从节点 B 使用同一来源 IP 连接，应允许（按 IP 去重）。
6. 在节点 B 使用另一个新来源 IP 连接；达到 `device_limit` 后应拒绝新 IP。
7. 断开一个来源 IP 的所有会话，等待面板设备状态更新，再确认新的 IP 可接入。
8. 停止或阻断 Adapter 的 WebSocket 端口：Adapter 应立即调用 Core `InvalidateDeviceState` RPC，使旧的全局设备快照失效并 fail-open；同时通过 HTTP `/alive` 维护面板侧本节点设备状态。若 Core RPC 不可达，Core 最迟在快照超过 90 秒后自动 fail-open。
9. 恢复 WebSocket：确认自动重连、重新认证、重新上报本节点设备，并收到新的 `sync.devices` 快照；只有收到新快照后，Core 才恢复设备限制判定。
10. 检查 IPv4、IPv6、带端口 IP 的规范化，以及同 IP 多连接去重。

**一致性说明：** 本实现使用 Xboard 的全局设备快照和节点内 reservation。不同节点同时接入同一用户的新 IP 时仍可能出现短暂竞态；若业务要求跨节点严格硬限制，必须在 Xboard 增加 Redis 原子 check-and-reserve 接口，并让节点在转发前调用该接口。当前版本不得标注为跨节点强一致限额。


## 9. 用户级双向限速验收

代码层测试覆盖 Mbps 换算、策略 RPC 解析、动态更新、取消限速和用户移除。取得 VPS 后，还必须在真实节点执行：

1. 为测试用户设置 `speed_limit=8`，确认面板定义为 8 Mbps；分别测 TCP、UDP、TUN 的上传与下载。
2. 同一用户同时建立多条连接，确认它们共享同一个节点内上传 / 下载预算，而不是每条连接各自获得 8 Mbps。
3. 保持连接时将限速从 8 调整为 16，再调整为 0；确认策略更新，不需要重启 sing-box。
4. 删除或禁用测试用户后，确认 limiter 状态清理，旧连接不会继续受旧限速状态影响。
5. 在多个节点分别测试：当前限速器是每个 Core 进程本地的共享预算，不是跨节点的全局总带宽预算。

实测前不要将限速标记为生产验收通过。

## 10. 用户禁用、删除与设备限制变更

1. 确认测试用户出现在 Xboard 的有效 `/user` 响应中。
2. 仅修改该用户的 `device_limit`，等待 Adapter 完成一次用户轮询；确认 Core 收到 `SyncDeviceLimits`，且全局设备快照时间没有因此刷新。
3. 在面板禁用或删除用户，并确认该用户从有效 `/user` 响应中消失。若面板仍返回该用户，先核对该 fork 的过滤行为，不能假定 Adapter 能识别未提供的状态字段。
4. 确认 Adapter 更新 inbound 配置（如配置有变化则重启 sing-box），并发送不包含该 UUID 的设备限制和限速策略；Core 应清理该用户的设备 IP、reservation 和 limiter。
5. 确认空用户列表会发送空设备限制和限速策略快照；Shadowsocks 空用户配置不得保留上一位用户的凭据。
6. 确认 WebSocket 重新认证后，Core 只有收到新的 `sync.devices` 才恢复设备准入检查；元数据更新不得使旧快照重新变为有效。

