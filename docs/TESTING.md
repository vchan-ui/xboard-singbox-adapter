# Windows / Linux 平台部署验收测试

本文用于验证 v0.5.0 原生安装包和安装流程。CI 编译及打包成功不等于目标操作系统真实运行验收通过；仍需在 Windows / Linux 目标机器上完成安装、节点连接、流量入账和重启恢复测试。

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

## 4. 验收记录表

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

## 5. 在线 IP 同步（开发分支）

该功能依赖本分支打包的定制 sing-box 核心，不能用上游 sing-box v1.12.0 二进制替换。Adapter 每个 push 周期会：

1. 通过本机 V2Ray Stats gRPC 的 `QueryOnlineIPs` 查询当前连接快照。
2. 将 sing-box 用户 UUID 映射为 Xboard 数字用户 ID。
3. 调用 `POST /api/v1/server/UniProxy/alive`，上报每个用户当前 IP；已知但无活动连接的用户以空数组上报，清理该节点的旧设备记录。
4. 通过 Xboard 的 `alivelist` / 用户设备信息核对在线 IP 与设备数量。

验收时至少覆盖：同一用户多连接同 IP 去重、同一用户多 IP、IPv4 / IPv6、连接断开后清理、Adapter 重启后重新上报，以及多个用户互不串号。不要仅凭 gRPC 查询成功就认定面板已正确更新。

## 6. 用户管理控制设计\n\n用户限速和设备限制的正确性约束、跨节点准入要求及实现顺序见 [`USER_CONTROL_DESIGN.md`](USER_CONTROL_DESIGN.md)。特别注意：`alivelist` 目前只返回在线设备数量，不返回已登记 IP，不能仅凭数量拒绝连接，否则会错误阻止已登记设备重连。在线 IP `/alive` 上报目前只负责同步状态，不等于设备限制已经生效。\n\n## 7. 已知限制

- Windows / Linux 安装脚本只负责部署与启动，不会自动创建面板节点、配置 DNS / 云防火墙或签发 TLS 证书。
- Web UI 默认仅监听 loopback。远程访问应使用 SSH 隧道；不要直接暴露 9090。
- SOCKS5 节点当前不支持 inbound TLS；Shadowsocks plugin、部分 VMess 传输、设备数量限制和用户级限速仍不在完整支持范围。在线 IP `/alive` 已接入开发分支，尚待真实面板验收。
- 真实协议握手和 Cedar/Xboard 流量入账必须在目标系统分别验收。
