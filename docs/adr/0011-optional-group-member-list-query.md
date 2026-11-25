# ADR 0011：群成员列表查询作为可选 SDK 扩展

- 状态：已采纳（2026-11-16，M4 B3 前置）
- 相关代码：`Otonashi/pkg/plugin/sdk/query.go`（`GroupMemberLister`、`GroupMemberInfo`）、`Otonashi/pkg/plugin/sdk/stability.go`（稳定性登记）、`Otonashi/internal/plugin/manager.go`（`scopedQuerier.GetGroupMemberList`、切片复制）、`Otonashi/internal/adapter/onebotv11/query.go`（`GetGroupMemberList`、`groupMemberListParams`）
- 相关测试：`Otonashi/internal/adapter/onebotv11/query_test.go`、`query_list_test.go`、`Otonashi/internal/plugin/querier_test.go`、`Otonashi/pkg/plugin/sdk/stability_test.go`
- 关系：扩展 ADR 0009 的只读查询契约；不改变 `Querier` 的既有三个方法，不涉及 ADR 0008 的发送/撤回语义

## 背景

下一项业务插件“今日老婆”需要从当前群成员中随机选择，排除请求者与机器人。现有 `sdk.Querier` 只有 `GetLoginInfo`、`GetMessage`、`GetGroupMemberInfo` 三个方法，无法枚举群成员。

`Querier` 已在 ADR 0009 登记为稳定接口。直接给它加 `GetGroupMemberList` 会让所有既有实现者（适配器 fake、插件侧自建 fake、外部实现）编译失败；ADR 0004 已把“给稳定接口新增方法”列为不兼容变更，必须 ADR + 同步实现。另一方面，群成员列表不是所有查询后端都能提供（例如只读消息归档后端），调用方需要区分“后端没有这个能力”和“查询失败”。

## 决定

### 1. 新增可选接口，不动 `Querier`

```go
type GroupMemberLister interface {
    GetGroupMemberList(context.Context, int64) ([]GroupMemberInfo, error)
}
```

- `Querier` 保持三个方法不变；只实现原三方法的 fake 继续满足 `sdk.Querier`（测试保留 `fakeQuerier` 作为兼容证明）。
- 插件通过公开 SDK 类型断言使用：`lister, ok := c.Query.(sdk.GroupMemberLister)`。断言成功只代表门面支持该扩展，不代表后端已实现。
- `GroupMemberLister` 在稳定性表登记为 `stable`；`GroupMemberInfo` 复用 ADR 0009 的既有类型，不新增第二套成员结构。

### 2. 查询门面始终实现扩展，按既有顺序门控

`scopedQuerier` 增加 `GetGroupMemberList`，门控顺序与既有查询一致：

1. 运行代次：插件停止/卸载/管理器关闭后返回 `sdk.ErrNotRunning`；
2. `messages` 能力：插件未声明时返回 `sdk.ErrCapabilityRequired`；
3. 后端注入：核心未注入查询后端时返回 `sdk.ErrQueryUnavailable`；
4. 本地参数校验：非正群号直接拒绝，不发线上请求；
5. 可选能力：后端类型断言 `sdk.GroupMemberLister` 失败时返回 `sdk.ErrQueryUnavailable`，而不是让插件的断言失败或 panic。

`Context.Query` 与 `TaskContext.Query` 都是同一个门面，二者行为一致。

### 3. OneBot v11 适配

- 复用 `Client.call` 的 echo 配对、请求超时清理与 `*APIError` 分类，动作名 `get_group_member_list`，参数 `{"group_id": N}`。
- 非正群号在本地拒绝；合法空数组 `[]` 返回非 nil 空切片 + nil 错误。
- 明确区分响应形状：缺失 `data`、`null`、字符串/对象等非数组、元素字段类型错误分别给出诊断；错误信息只保留 JSON 形状、字节偏移或 Go 字段名，不回显昵称/名片等成员内容。
- 数组元素 `user_id` 非正（包括 `null` 元素）视为损坏响应并拒绝，避免把占位零值当成真实成员。
- 返回切片在门面层复制；插件改写元素或重排不会污染后端快照或下一次调用。`GroupMemberInfo` 只含标量与字符串，浅拷贝即可。

## 后果

- 旧实现者零改动：只实现三个方法的 `Querier` 仍可编译、可注入；调用可选列表时得到 `ErrQueryUnavailable`，与“后端不支持”的既有语义一致。
- 插件必须做一次类型断言才能拿到列表；这比给稳定接口加方法多一行代码，但把兼容成本从所有实现者转移到了单个调用点。
- `GetGroupMemberList` 一次返回整群成员，OneBot 侧没有分页参数；大群会产生一次性内存峰值，当前不做分页或缓存。若后续需要，另加可选接口而不是改这个方法。
- 该能力与 `messages` 能力绑定：只读查询仍要求插件声明消息能力，保持 ADR 0009 的门控口径。
- 证据边界：适配器与门面只有离线 fake WS 往返；真实账号/真实协议端的 `get_group_member_list` 往返仍未验证，不能把 fake 结果当作真实群成员数据证明。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 直接给 `sdk.Querier` 加方法 | 破坏所有既有实现者（含仓内 fake 与外部插件），违反 ADR 0004 的稳定接口变更规则。 |
| 新增独立的 `GroupQuerier` 并替换 `Context.Query` | 插件要同时持有两个门面；现有三个查询的调用点全部要改，兼容成本更大。 |
| 用 `QueryAction(action string, params any)` 泛化 | 失去类型检查，响应形状与错误分类落到每个插件；与 ADR 0009 的“类型化只读查询”方向相反。 |
| 把适配器 `*Client` 直接暴露给插件 | 插件耦合 `internal/adapter`，违反 ADR 0004 的内部包隔离。 |
| 后端不支持时返回空列表 + nil | 会把“没有能力”伪装成“群里没有成员”，业务侧会写出错误的成功记录。 |

## 如果重来一次

会把只读查询从第一天就设计成“核心三方法 + 可选能力接口”的组合，而不是先固定一个封闭接口再补扩展。对业务插件而言，“后端可能没有这个能力”本来就是常态；把可选性写进契约，比事后靠类型断言补洞更早暴露兼容问题。
