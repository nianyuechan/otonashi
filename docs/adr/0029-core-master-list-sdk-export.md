# ADR 0029：核心主人列表的只读 SDK 出口（`Permissions.Masters`）

- 状态：已采纳（2026-12-13）
- 相关代码：`Otonashi/pkg/plugin/sdk/permissions.go`、`Otonashi/internal/plugin/permissions.go`、`Otonashi/internal/plugin/dispatch.go`、`Otonashi/plugins/yenai/events.go`、`Otonashi/plugins/yenai/config.go`
- 相关测试：`Otonashi/internal/plugin/permissions_test.go`、`Otonashi/plugins/yenai/yenai_test.go`、`Otonashi/pkg/plugin/sdk/stability_test.go`、`Otonashi/plugins/import_boundary_test.go`
- 相关文档：`docs/adr/0004-plugin-sdk-stability.md` §1、`docs/adr/0026-yenai-plugin-group.md` §3、`AGENTS.md` §5、`docs/INDEX.md`
- 取代关系：不取代 ADR 0004 的稳定性规则或 ADR 0008 的接口扩展规则；只新增一个只读字段，不改任何既有语义

## 背景

### 1. 隐形配置陷阱

`yenai.assistant` 的被动撤回转发只认插件自己的 `recall_forward_masters`（`plugins.settings["yenai.assistant"]`）。核心的 `plugins.masters` 是另一份配置，两者互不相通；`sdk.Permissions` 只暴露 `IsMaster` 布尔。

于是出现一个没有报错、没有日志的静默陷阱：运维按常规把主人 QQ 写进 `plugins.masters`，在椰奶里打开 `recall_forward_group`，却忘了重复填写 `recall_forward_masters` —— 插件一条通知也不发，因为“有效收件人为空”。`IsMaster` 能回答“当前发言人是不是主人”，回答不了“主人列表是谁”，插件无法自愈。

上游 `apps/events/recall.js` 把通知直接发给全局 `Config.masterQQ`，只有一份名单，因此上游不存在这个陷阱；音无把它拆成两份配置才是问题来源。

### 2. 现有出口都不合适

- `sdk.Permissions{IsMaster, IsOwner, IsAdmin}`：只有角色布尔，没有名单。
- `sdk.Policy.Masters map[int64][]int64`：存在，但 `sdk.Context` 上没有 `Policy`。把整份 `Policy` 塞进上下文会顺带暴露用户/群黑名单、能力白名单与冷却策略——这些与“收件人是谁”无关，属于扩大暴露面而不是补一个出口。
- `sdk.Querier`：3 个方法都绑定协议端的消息/成员查询且要求 `messages` 能力；主人列表是核心配置，不是协议查询。

## 决定

### 1. 新增只读字段

`Otonashi/pkg/plugin/sdk/permissions.go`：

```go
type Permissions struct {
	IsMaster bool
	IsOwner  bool
	IsAdmin  bool
	// Masters is the current event account's core master list (ADR 0029).
	Masters []int64
}
```

语义写死如下：

| 项 | 约定 |
| --- | --- |
| 来源 | 核心 `plugins.masters[Event.SelfID]`，即**本事件账号**的配置 |
| 顺序 | 升序 |
| 去重 | 无重复 |
| 过滤 | 不含 0 与负数 |
| 空值 | 无主人或 `SelfID <= 0` 时是**空切片**（非 nil，插件可直接用 `len()`） |
| 用途 | 只用于插件自身的收件人解析；不得写入日志、回复、`/status`、控制面或任何只读端点；不得跨账号使用 |

字段新增属于 ADR 0004 §3“新增 SDK 类型/字段/方法（不改已有语义）→ 兼容”，已在 ADR 0004 §1 表格登记；`Permissions` 本身早已登记为 `stable`，因此不需要新的顶层符号登记。

### 2. 核心填充

`internal/plugin/permissions.go` 的 `policyState.permissions(evt)` 从 `p.masters[evt.SelfID]` 导出：过滤非正 → 升序排序。集合本身由 `toIntSet` 去重，天然无重复。

### 3. 按插件深拷贝

`internal/plugin/dispatch.go` 每事件只计算一次 `permissions`，`withPlugin` 把同一个值交给该事件里的每个插件。切片是引用类型，只要一个插件就地改写 `c.Permissions.Masters[0]`，就会污染其他插件与同一插件的后续规则，因此 `withPlugin` 必须按插件重新分配底层数组再放进 `pluginCtx`（空列表也返回非 nil 的空切片）。

### 4. 不改 `sdk.Querier`，也不新增可选接口

给稳定**接口**加方法对实现者不兼容（ADR 0004 §3 要求 ADR 0008 式的迁移说明与 fake 同步），而主人列表既不属于查询后端也不受 `messages` 能力门控；`Permissions` 本来就随事件下发，沿着它扩展是零实现者成本。因此本轮不新增 `MasterLister` 之类的可选接口。

### 5. 椰奶的用法

`plugins/yenai` 的 `recallRecipients(c, cfg)`：

1. `recall_forward_masters` 的有效项非空 → 使用配置（**显式覆写**，允许只发给部分主人）；
2. 否则 → 使用 `c.Permissions.Masters`（**回落核心主人**）；
3. 两种来源都去掉非正、重复项与**当前账号**（机器人不能给自己发私聊）。

暂存前置检查与撤回通知共用这一个函数，`handleRecallNotice` / `handleRecallStash` 的签名与调用点不变，只是函数内部多了一条回落分支。

配置面：`recall_forward_masters` 的标题改为“撤回转发主人（可选覆写）”，描述写明“留空回落核心 `plugins.masters`”；默认值仍是空列表，因此**不配置**时行为从“什么都不发”变成“发给核心主人”，这是本轮唯一的行为变更，已在 ADR 0026 §3 记录。

## 后果

- 正向：消灭“配了全局主人、开了开关却一条不发”的静默陷阱；插件不必复制核心配置，也不必自己猜账号主人；覆写仍然可用，部署者可以只把撤回通知发给部分主人。
- 兼容：`Permissions` 是结构体，新增字段对既有插件完全向后兼容（零值 `nil` 与空切片在 `len()` 下等价）；核心侧排序/去重/过滤后插件看到的顺序稳定，便于断言。
- 隐私：`Masters` 只是 QQ 号列表，但仍属配置数据；本轮明确禁止写入日志、回复、`/status` 与控制面，椰奶的截断摘要也只进主人私聊（ADR 0026）。
- 性能：每事件一次排序（主人通常个位数）＋每插件一次切片拷贝，可忽略；热路径没有新增 I/O。
- 边界：`Masters` 反映的是**事件账号**的主人，不是“所有账号主人”的并集；`per_account` 配置下不同账号看到不同列表，跨账号复用会被 `accountID` 检查与收件人过滤再挡一次。
- 测试锚点：
  - `internal/plugin/permissions_test.go`：升序、去重、无主人为空（非 nil）、多账号不串、`SelfID <= 0` 为空。
  - `internal/plugin/manager_test.go`：两个插件拿到的 `Masters` 底层数组不同，改写互不影响。
  - `plugins/yenai/yenai_test.go`：配置非空优先、配置空回落核心、两者都空不发也不暂存、等于当前账号的项被过滤。
  - `pkg/plugin/sdk/stability_test.go` 与 `plugins/import_boundary_test.go` 保持不变并通过。

## 备选方案

1. **给 `sdk.Querier` 加 `GetMasters` 方法**：拒绝。稳定接口加方法对实现者不兼容，需要 ADR 0008 式迁移；而且主人列表是配置而非协议查询，放进查询接口会误导“必须声明 `messages` 能力才能读”。
2. **把 `sdk.Policy` 挂到 `Context`**：拒绝。会一次性暴露黑名单、能力白名单与冷却等无关策略面，违反最小暴露原则。
3. **核心在事件往返里直接注入“默认收件人”**：拒绝。收件人是插件业务语义（撤回、告警、日报各不相同），核心无法替所有插件决定，还会把业务策略写进 `internal/plugin`。
4. **继续只读插件配置，靠文档提醒运维填两份名单**：拒绝。这正是当前陷阱；文档无法阻止静默失败。
5. **新增可选接口 `MasterLister`**：本轮不做。`Permissions` 已经随事件下发，可选接口会多一套能力门控与 fake 实现，收益为零；若将来出现“与事件无关的主人查询”需求再单独立 ADR。
