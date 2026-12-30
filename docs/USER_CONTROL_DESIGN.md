# 用户管理控制实现设计

本文定义 Cedar/Xboard + Adapter + 定制 sing-box 的用户管理控制边界。此文档是实现约束，不代表相关功能已经完成。

## 1. 面板现有契约

- `GET /api/v1/server/UniProxy/user` 返回用户 `id`、`uuid`、`speed_limit`、`device_limit`。
- `POST /api/v1/server/UniProxy/alive` 接收 `{用户数字ID: [IP, ...]}`，按节点写入 Redis 在线设备状态。
- `GET /api/v1/server/UniProxy/alivelist` 返回 `{alive: {用户数字ID: 在线设备数}}`。
- 面板按用户维度跨节点合并设备 IP，并对不同 IP 去重；设备状态有约 300 秒 TTL。

## 2. 设备限制：必须满足的正确性条件

不能用连接数作为设备数。同一客户端 IP 的多个并发连接只应占一个设备名额。

当前 `alivelist` 只返回数量，不返回已登记 IP 集合。因此，单凭数量无法区分：
- 已登记设备重新连接（应允许）；
- 新 IP 连接且名额已满（应拒绝）。

若 Core 在 `alive >= device_limit` 时直接拒绝所有新连接，会错误阻止已登记设备重连。此行为不可接受，不应作为正式实现。

正式实现需要一个可信的全局设备身份判定接口，至少能让认证路径判断“该用户的这个来源 IP 是否已登记”以及“新增后是否超限”。优先方案是为面板增加原子化的设备准入接口（按用户、节点、规范化 IP 做 Redis 原子判断与登记）；若暂时不能改面板，则应明确设备限制只能做监控提示，不能宣称强制执行。

跨节点并发准入必须在面板/共享 Redis 侧原子化，不能依赖每个节点各自的内存计数。

## 3. 用户限速：必须满足的正确性条件

- 已核对当前 Cedar/Xboard 源码：`User` / `Plan` 模型注释及迁移注释均定义 `speed_limit` 为 Mbps，`0` 表示不限速。Adapter 将其校验为非负 32 位无符号范围后再同步。
- 限速挂载在认证用户的数据传输路径，上传 / 下载分别使用令牌桶；TCP `net.Conn`、UDP `PacketConn` 与 TUN `FlowTracker` 均接入共享用户 limiter。
- 多连接共享每用户上传 / 下载预算，不为每条连接单独分配完整额度。当前预算由每个 sing-box Core 进程本地维护；多个节点之间不会合并成一个全局总带宽预算。若需要跨节点全局限速，必须另建 Redis 等共享令牌桶。
- 独立 gRPC `SyncUserSpeedLimits` 接收 `speed>>>{uuid}` 策略；动态更新会替换共享 limiter 的速率，0 表示不限速，用户从同步列表消失时清除 limiter。
- TCP 流、UDP PacketConn 与 tun Flow 等数据路径都要覆盖或明确列出不支持范围。

## 4. 推荐实施顺序

1. Adapter 解析并校验 `speed_limit` / `device_limit`，加入单元测试，拒绝负数和溢出值。
2. 已完成限速单位确认及 Core 用户级共享双向 limiter 代码；自动化测试覆盖 Mbps 换算、策略更新、取消限速和 RPC 解析，仍需 CI 结果与实测速率验收。
3. 为设备准入增加面板原子 API 契约（返回 allow / already_registered / limit_reached），再接入 Core 认证路径。
4. 补齐禁用、过期、套餐变更、节点离线、TTL 清理和多节点并发测试。
5. 在 Debian 13 VPS 对真实 Xboard 测试节点验收后，才标记为可用。

## 5. 当前状态

- 用户字段已从面板拉取。
- 在线 IP 的 Core 查询 RPC 与 Adapter `/alive` 上报已在开发分支实现。
- `/alivelist` 尚未接入 Adapter。
- 设备准入已在 Core TCP / UDP 路由路径接入，使用 WebSocket 全局 IP 快照及节点内 reservation。已增加 `InvalidateDeviceState` RPC：已认证 WebSocket 会话断开时立即将 Core 快照标记为过期并 fail-open；重连后收到新 `sync.devices` 快照才恢复限制判定。若失效 RPC 暂时不可达，90 秒快照超时仍提供兜底。仍需真实多节点验收。
- 用户级双向限速已接入 TCP、UDP 和 TUN Flow 数据路径；尚未完成真实节点实测速率与压力验收。
- 尚未完成真实面板互通验收；不同节点同时接入同一用户的新 IP 仍可能发生最终一致性竞态，强一致准入仍需 Xboard Redis 原子 check-and-reserve API。


## Device-limit metadata lifecycle

The adapter sends `SyncDeviceLimits` after each successful `/user` poll. This RPC replaces only the per-user limit map and intentionally does not update the global device snapshot timestamp. A removed user has its device IP cache and local reservations removed; a still-active user's in-flight reservations are retained. The WebSocket `SyncDeviceState` remains the sole source that refreshes the global IP snapshot and its freshness window. This avoids accidentally making a stale WebSocket snapshot appear fresh merely because a plan limit changed.
