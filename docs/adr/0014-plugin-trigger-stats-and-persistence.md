# ADR 0014：插件与指令触发次数统计（中心采集 + 跨重启持久化 + 只读观测）

- 状态：已采纳（2026-11-29，`stats` 批次 1）
- 相关代码：`Otonashi/internal/plugin/dispatch.go`、`Otonashi/internal/plugin/trigger_stats.go`、`Otonashi/internal/plugin/manager.go`、`Otonashi/internal/observability/status.go`、`Otonashi/internal/app/app.go`、`Otonashi/plugins/stats/`
- 相关测试：`Otonashi/internal/plugin/trigger_stats_test.go`、`Otonashi/internal/observability/status_test.go`、`Otonashi/internal/app/trigger_stats_e2e_test.go`、`Otonashi/internal/app/status_test.go`、`Otonashi/plugins/stats/stats_test.go`
- 相关文档：`docs/plugin-development.md`、`docs/README-Otonashi.md`、`docs/compatibility-matrix-2026-11-15.md`
- 取代关系：不取代 ADR 0003（存储错误分类）与 ADR 0008（Sender/Recall）；统计采集复用既有 `sdk.KVStore` 原子原语，不新增 SDK 方法

## 背景

用户需要「插件与指令触发次数统计」：本群可用 `#指令排行`，主人可用 `#全局指令统计`，并希望重启后历史计数仍在。

这件事无法由单个业务插件自己完成：

1. `plugins/` 之间是沙盒隔离的，插件只能看见自己的 `Rule` 是否被执行，看不见别的插件是否命中、是否被权限拒绝或被冷却拦截，也看不见 `Accept` 阶段是否接管了事件。
2. 只有 `internal/plugin.Manager.HandleEvent` 同时持有 `Session` / `Accept` / `Rule` 三个阶段的真实返回值、拦截原因与插件元数据，且这些信息不经过 `sdk` 公开（避免把内部调度细节固化成新契约）。
3. 纯内存计数会在进程重启后归零；而把落盘放进插件 `Stop` 钩子会踩到生命周期陷阱：`internal/plugin/lifecycle.go` 的 `quiesce(pr)` 先 `pr.cancel()` 再调用 `plugin.Stop(ctx)`，此刻插件的 `runtimeStore` 已经返回 `sdk.ErrNotRunning`。

因此统计子系统归属于核心层：采集在中心分发链，持久化在核心作用域的 `KVStore` 上，`/status` 只读摘要零 IO，展示插件只是一个纯 SDK 消费者。

## 决定

### 1. 采集点在中心分发链

`Manager.HandleEvent` 在每个入口结束时向可选的 `TriggerStats` 记录一条观测。`Options.TriggerStats` 为 nil 时完全不采集（`Otonashi-bench` 的 `DisableBuiltinPlugins` 装配就是这种情况），热路径只多一次 nil 判断。

记录字段严格限定为：`account_id`、`group_id`（仅用于分群桶键名）、`plugin_id`、`rule_id`/阶段标识、`outcome` 与整型计数。**绝不记录**消息正文、命令原文、URL、昵称、群名、账号 token。

### 2. 「触发一次」的精确口径

有效触发（`Triggered`）必须同时满足 `err == nil` 与框架语义上的「已处理」，不拿正则命中或 `sdk.Next` 凑数。`sdk.Stop` 是插件声明「已处理并终止事件」的唯一信号，因此静默终止（不发消息）同样计入：框架无法区分「有意静默处理」与「漏发消息」，而漏发属于插件 bug，不应由统计层猜测。

**补充（2026-12-13，不改写上面的口径）**：既然框架按 `sdk.Stop` 计数，「不发消息却返回 `sdk.Stop`」只应表达意识到的静默处理，而不该出现在「开关关闭 / 没有有效目标 / 发送失败」这类根本没有产生动作的路径上。义务在插件侧：`plugins/yenai` 的 notice 与 request 两条链路只在 `announce` 真正发出消息（`sent == true`）时返回 `sdk.Stop`，其余一律 `sdk.Next`（ADR 0026 §3）。框架侧的判定与采集不变，`/status.trigger_stats` 的字段与含义也不变。

| 阶段 | 计入 `Triggered` 的条件 | 归入的条目 |
| --- | --- | --- |
| `Session` | 续接 handler 实际执行，且 `err == nil && result == sdk.Stop` | `(pluginID, pluginID + ".session")` |
| `Accept` | `err == nil && decision == sdk.AcceptReturn` | `(pluginID, pluginID + ".accept")` |
| `Rule` | handler 返回 `err == nil && result == sdk.Stop` | `(pluginID, rule.ID)` |

诊断计数与主成功次数分开：

- `Failed`：任一阶段返回 `err != nil`（含 `callHandler`/`callAccept` 的 panic recover 结果）；
- `Denied`：`Rule` 阶段被 `permissionDenial` 拒绝并已回复；
- `Cooldown`：`Rule` 阶段被 `!m.takeCooldown(...)` 限流跳过。

`sdk.Next` 与 `sdk.AcceptNextPlugin`（且 `err == nil`）表示未命中、配置关闭、去重或让行给更高优先级插件，**一律不计入有效触发**，也不产生诊断计数。

诊断计数只存在于进程内，不落盘、不按群拆分：它们是运维指标，不是业务排行。

### 3. 分群桶与全局桶

- 所有运行中的插件一视同仁采集，包括 `builtin.system`、`rconsole`、`webpage.*`、`logier.*`、`deer.core` 与本 ADR 引入的 `stats` 自身。
- 群聊事件（`GroupID > 0`）同时累加到「该账号该群」的独立桶与全局总桶；私聊事件（`GroupID == 0`）只进全局总桶，不写任何群桶。
- 群桶键包含账号维度（`group:<accountID>:<groupID>:...`），不同账号或不同群之间不共享计数。
- 查询边界：`#指令排行`（别名 `#触发排行`/`#功能排行`，可带 `今日`/`本月`/`累计` 窗口前缀或参数）只读当前账号当前群；`#全局指令统计` 限主人、只读全局桶，可带窗口参数但只切换榜单窗口；窗口选择与别名都只影响展示，不改变采集与桶布局；`/status` 只吐全局脱敏汇总，绝不输出任何 `group_id`、`user_id`、群名或消息文本。

### 4. 存储布局与 TTL

命名空间固定 `stats`（`stores.Scope("stats")`，键前缀 `yzgo:stats:v1`）：

| 桶 | 键 | TTL |
| --- | --- | --- |
| 全局累计 | `global:total` | `0`（永久） |
| 全局月 | `global:month:<YYYY-MM>` | `0` |
| 全局日 | `global:day:<YYYY-MM-DD>` | `90 * 24h` |
| 群累计 | `group:<accountID>:<groupID>:total` | `0` |
| 群月 | `group:<accountID>:<groupID>:month:<YYYY-MM>` | `0` |
| 群日 | `group:<accountID>:<groupID>:day:<YYYY-MM-DD>` | `90 * 24h` |

桶值是一个带版本字段的小 JSON：`{"version":1,"entries":{"<pluginID>|<ruleOrStage>":<count>}}`。日期边界用注入时钟的本地日历，`YYYY-MM-DD` 与 `YYYY-MM` 与 `logier.sign`/`deer.core` 口径一致。

单桶条目数有硬上限（默认 256）：超限时保留既有条目并丢弃新条目，计入 `overflow` 诊断计数，避免异常动态键把桶撑大。未刷盘桶数同样有上限（默认 4096），超限丢弃并计入 `dropped_buckets`，保证内存有界。

### 5. 内存聚合 + 原子合并刷盘

- 热路径只在内存聚合 `pending` 增量，不做任何磁盘 IO。
- `Flush(ctx)` 摘取待刷盘 delta，对每个脏桶执行 `Get` + 合并 + `CompareAndSwap`（键不存在时先 `SetNX`），冲突重试上限 8 次。
- 任一步失败（后端不可用、`ctx` 取消、冲突耗尽、桶内容损坏）都把该桶的 delta 归还 `pending`，绝不静默丢数；`Flush` 返回聚合错误供日志与测试断言。
- 损坏 JSON 不会被空值覆盖：该桶的 delta 保持 pending 并计入 `corrupt` 计数，等待人工处理，避免一次读失败抹掉历史。
- 成功合并后更新本地 `persisted` 读缓存，查询路径返回 `persisted + pending` 的实时切片，所以刚触发一条命令立刻查榜就能看到 +1。

**补遗（2026-12-15 第二批）：冷读保留基线、失败回滚联合有界**

- **冷读撞上 `flushing` 进行中（P2-01）**：`bucketCounts` 未命中 `persisted[key]` 而在 KV `Get` 前记录 `persistEpoch`，读回并重新加锁后分三分支：① `persisted[key]` 已存在（flushBucket 已发布或同桶其他读已缓存）→ 返回实时合并视图 `liveCountsLocked(key)`，绝不用旧 KV 快照覆写缓存；② `persistEpoch` 已变化（其它桶完成刷盘或本桶刚刷完又被 FIFO 淘汰，且本桶缓存仍缺）→ 不把潜在旧快照写入 `persisted`，但必须把刚读到的 KV 基线与 `flushing[key]`、`pending[key]` 合并返回，绝不丢弃基线只返回 `flushing` 增量；③ `persistEpoch` 未变且缓存仍空（说明本桶尚未提交新值）→ 安全缓存该基线并返回实时合并视图。因此从 `pending` → `flushing` → `persisted` 的任意并发读都单调不回退、不重复计数、不污染更新鲜的缓存。
- **失败回滚与记录期联合容量守卫（P2-02）**：`dirtyBucketCountLocked()` 统计 `pending` 键与 `flushing` 中不在 `pending` 的键之并集（稳态 `flushing` 为空时 O(1) 返回 `len(pending)`）。`incrementLocked` 仅在目标键既不在 `pending` 也不在 `flushing` 且并集已满 `maxPending` 时丢弃新桶并计 `droppedBuckets`（同键已在 `flushing` 时新 delta 合并进 `pending` 不增加联合桶数）；`flushLeftovers` 先从 `flushing` 删除再调用 `mergePendingLocked`，避免双边重复占位；`mergePendingLocked` 忽略空 delta，新建 `pending` 桶前同样检查并集 `maxPending`（超限计 `droppedBuckets` 并返回，仅当至少存在一条非零 count 才建桶），按有序 key 列表累加条目，跳过 `count == 0`，若新条目会使 `len(bucket) >= maxEntries` 则计 `overflow` 并跳过，绝不突破单桶上限。不变式：任意时刻 `len(pending)`、`len(pending ∪ flushing)` 均 `<= maxPending` 且每个 `pending` 桶条目数 `<= maxEntries`。

**补遗（2026-12-15）：刷盘期单调性与读缓存有界**

- `Flush` 摘取 `pending` 为 `batch` 的同一把 `s.mu` 锁内，把本批 delta 登记到 `flushing` 影子表（浅拷贝表，不与被循环使用的 `batch` 共用同一 map）；`bucketCounts` 读取时合并 `persisted[key] + flushing[key] + pending[key]`，因此从「待刷盘」经「刷盘中」到「已落盘」的摘取窗口内查询结果**单调不回退**，也不会重复计数。
- `flushBucket` 每次从 KV 读到基线后，若 `persisted[key]` 尚无条目，先在锁内缓存该基线；写成功（`SetNX`/`CompareAndSwap` 成功）后在同一把锁内写 `persisted[key] = merged` 并删除 `flushing[key]`；失败、取消或 `requeue` 归还 `pending` 时也在同一把锁内删除 `flushing[key]`；`Flush` 结束的 `defer` 把任何残留 `flushing` 归还 `pending` 并清空。
- 防旧快照倒灌：每次写入 `persisted[key]` 都递增受 `s.mu` 保护的 `persistEpoch`。首次冷读（`!cachedOK`）在发起 KV `Get` 前记录 epoch；读回并重新上锁后，若 `persistEpoch` 已变化、`persisted[key]` 已有条目或 `flushing[key]` 仍活跃，**禁止用旧快照覆盖 `persisted[key]`**，改为返回实时合并视图（或仅返回快照而不入缓存）。
- `persisted` 读缓存有界：`TriggerStatsOptions.MaxPersistedBuckets`（默认 1024；`<=0` 回落默认）限制条目数，按插入顺序 FIFO 淘汰（`global:total` 固定保留）。**淘汰只删除内存缓存条目，绝不删除 KV 存储**；被淘汰的键再次查询时从 KV 按需重载并重新受上限约束。KV 键布局、TTL 与存储语义（§4）不变。

### 6. 停机最终落盘时机

`App.Run` 在 `dispatcher.WaitContext` 与 `plugins.Stop` 都成功返回后、以及在 `App.Close` 的 `quiesced == true` 分支里、`store.Close()` 之前，各执行一次最终 `Flush`：

- 位置与 `illustrationStop` 同段：插件已排空、共享依赖尚未关闭；
- 只在两个屏障都成功时执行，屏障超时（`quiesced == false`）时宁可保留 pending 也不在活跃执行下关闭存储；
- 单独的超时预算，不消耗 drain/stop 的额度；
- 周期刷盘（默认 30s，可由测试注入间隔）覆盖运行期，最终 `Flush` 只处理最后一段增量。

### 7. 只读观测面

- `/status` 新增 `trigger_stats`：`triggered_total`、`failed_total`、`denied_total`、`cooldown_total` 与 `plugins`（`plugin_id -> 累计有效触发`）。全部来自内存原子计数，**零 SQLite/网络 IO**，符合 `observability.StatusProvider` 不得阻塞的契约；`plugins` 以确定性顺序输出。
- 进程启动时读一次 `global:total` 作为基线，使 `triggered_total` 与卡片上的累计口径一致；读取失败按 0 处理并记录受控日志，不影响启动。
- `plugins/stats` 通过构造函数注入的只读 `Provider` 查询，不持有 `runtimeStore`，因此不需要 `CapabilityStorage`；展示名优先用调度器实时元数据，缺失时由插件做兜底中文映射。

## 后果

- 统计是纯增量能力：`TriggerStats` 为 nil 时零开销，bench 与既有测试的装配路径不变。
- 计数写入与业务写共享同一个 `KVStore` 命名空间分区，天然兼容 SQLite WAL 与 Redis，不需要新后端。
- 进程崩溃最多丢失最近一个刷盘周期的增量；正常停机不丢数。
- 群桶随「活跃群数 × 3」增长，日桶由 90 天 TTL 自动回收；单桶条目与未刷盘桶都有硬上限，内存不会无界增长。
- 诊断计数（失败/拒绝/冷却）不跨重启保留，也不按群拆分：它们只用于运维观察，不是排行数据。

## 备选方案

1. **每个业务插件自己统计**：需要在每个 `Rule` 里写一遍，且拿不到 `Accept` 接管、权限拒绝与冷却拦截；插件沙盒也无法跨插件汇总。否决。
2. **在插件 `Stop` 钩子里落盘**：`quiesce` 已先取消插件代次，`runtimeStore` 返回 `sdk.ErrNotRunning`，只能吞错或杀进程，违背 §3.2 停机链。否决。
3. **每次触发同步写一次数据库**：简单但把 IO 放进热路径，且 `CompareAndSwap` 冲突在群活跃时会明显放大延迟。否决。
4. **新增 `sdk.KVStore` 原子自增原语**：更精确，但要改稳定 SDK 与两个后端实现（SQLite 单语句 + Redis Lua），超出本次范围；`Get`+`CompareAndSwap` 已满足正确性，冲突代价可接受。记录为后续可选优化。
5. **把统计塞进 `plugins/logier`**：违反「新增独立领域包」规约，且 `logier` 已是历史大杂烩目录。否决。
