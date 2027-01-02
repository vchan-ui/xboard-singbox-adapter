# 用户管理控制实现与验收边界

本文记录当前 Cedar/Xboard + Adapter + 定制 sing-box 开发分支的实现状态、限制和真实环境验收要求。CI 通过不等于生产可用。

## 1. 面板数据与同步链路

- Adapter 每次成功拉取 `GET /api/v1/server/UniProxy/user` 后，校验 `uuid`、`speed_limit` 和 `device_limit`。
- 用户列表会用于生成 sing-box inbound 配置；配置变化时 Adapter 校验并重启 sing-box。
- 用户列表同时通过两个独立 RPC 同步到 Core：`SyncUserSpeedLimits` 与 `SyncDeviceLimits`。
- Xboard NodeWorker WebSocket 的 `sync.devices` 是全局设备 IP 快照来源；Adapter 收到快照后通过 `SyncDeviceState` 替换 Core 快照。
- WebSocket 已认证会话断开时，Adapter 调用 `InvalidateDeviceState` 使 Core 立即 fail-open；若 RPC 失败，Core 的 90 秒快照过期机制仍是兜底。重连后必须收到新的 `sync.devices` 才恢复设备准入检查。

## 2. 用户级双向限速

- Cedar/Xboard 的 `speed_limit` 单位为 Mbps，0 表示不限速。
- Core 使用每用户共享的上传、下载令牌桶，动态策略更新可作用于已有连接。
- 数据路径覆盖 TCP `net.Conn`、UDP `PacketConn` 和 TUN Flow tracker。
- Adapter 使用独立 `SyncUserSpeedLimits` RPC 同步策略，不依赖 WebSocket 设备快照。
- 用户从有效 `/user` 响应中消失时，空缺策略会从 Core 清理；空用户列表会清空所有限速策略。
- 限速预算是每个 Core 进程本地共享，不是跨 VPS 的全局总带宽预算。跨节点全局限速需要额外共享令牌桶服务。

## 3. 设备数量限制

- Core 在已认证 TCP / UDP 路由阶段按用户 UUID 和规范化来源 IP 检查设备名额；同一 IP 的多条连接只占一个名额。
- Core 使用 WebSocket 全局 IP 快照识别已登记 IP，并用节点内 reservation 防止同一节点并发新 IP 绕过本地限制。
- `SyncDeviceLimits` 只更新每用户的设备上限和清理已删除用户的 IP / reservation 状态，不会刷新全局 IP 快照时间。只有 `SyncDeviceState` 能刷新快照有效期。
- 用户从有效 `/user` 响应中消失时，Adapter 同步空缺的设备策略；若 inbound 配置随之变化，sing-box 重启并关闭该进程中的旧会话。
- WebSocket 快照超过 90 秒或被主动失效时，Core fail-open，避免使用过期 / 不完整的跨节点状态误拒绝用户。
- **一致性边界：** 多节点同时准入同一用户的不同新 IP 时，节点本地 reservation 无法提供跨节点原子性，仍可能短暂超限。严格跨节点硬限制需要 Xboard 服务端增加 Redis 原子 check-and-reserve API；当前实现不得标注为强一致。

## 4. 用户状态生命周期

| 面板返回状态 | Adapter / Core 行为 | 需要验证的结果 |
|---|---|---|
| 用户有效 | 生成用户配置并同步设备 / 限速策略 | 用户可认证、策略生效 |
| 套餐设备上限变化 | `SyncDeviceLimits` 更新限制，不刷新 IP 快照 | 下一轮用户同步后新限制生效 |
| 套餐限速变化 | `SyncUserSpeedLimits` 更新共享 limiter | 已有连接也看到新速率 |
| 用户从有效列表消失 | inbound 配置按需更新；同步空缺策略并清理 Core 状态 | 旧会话随配置重启关闭，策略不残留 |
| 空用户列表 | 清空设备限制和限速策略；各协议仍须能生成有效空用户配置 | 不保留旧用户凭据或旧策略 |
| WebSocket 断线 / 重连 | 断线时快照失效并 fail-open；收到新快照后恢复检查 | 不使用旧快照继续硬拒绝 |

这里的“用户从有效列表消失”指 Xboard 的 `/user` 响应确实不再包含该用户。若具体面板 fork 仍返回已禁用或已过期用户，Adapter 无法仅凭未提供的状态字段推断其应被禁用；必须先核实该 fork 的 API 过滤行为。

## 5. 已完成的自动化验证

- Adapter 用户限速 / 设备限制字段校验和请求构造测试。
- Core Mbps 换算、动态限速更新、用户移除和 TCP / UDP / TUN limiter 测试。
- Core 设备快照、设备准入、失效后 fail-open、收到新快照后恢复检查测试。
- `SyncDeviceLimits` RPC 解析与缺少 updater 时的错误测试。
- Adapter WebSocket 断线只触发一次 `InvalidateDeviceState` RPC 的 mock gRPC 测试。
- CI 已完成 Windows AMD64、Linux AMD64、Linux ARM64 的 Adapter 编译、Core 指定提交的测试与构建、安装脚本语法检查及安装包打包。

## 6. 尚未完成的生产验收

- 在真实 Cedar/Xboard fork 上验证 `/user` 是否过滤禁用 / 过期用户，以及 WebSocket `sync.devices` 的实际 payload 和重连行为。
- 在 VPS 上验证八种协议的真实握手、流量归属与流量入账。
- 对 TCP、UDP、TUN 分别进行上下行实测速率、多连接共享预算和动态改速测试。
- 对跨节点设备限制进行并发压力测试；即使测试通过，也不能消除当前架构的跨节点非原子竞态。
- 验证 IPv4 / IPv6、NAT 出口共享 IP、移动网络 IP 变化、WebSocket 中断、Core / Adapter 重启和面板 Redis TTL 清理。
- 验证 Windows 真实运行时权限、服务重启及 Linux systemd 部署行为。

**结论：** 当前代码和 CI 构建阶段已完成；真实面板 / VPS 联调和生产验收仍未完成。不要把当前开发分支直接作为正式付费服务的已验收版本。
