# ADR 0009：插件只读查询走独立 `Querier` 契约，HTML 统一走安全模板绑定

- 状态：已采纳（2026-11-15，阶段七插件迁移底座 Batch 3）
- 相关代码：`Otonashi/pkg/plugin/sdk`（`query.go`、`template.go`、`Context.Query`、`TaskContext.Query`、`stability.go`）、`Otonashi/internal/adapter/onebotv11`（`query.go`：`get_login_info`/`get_msg`/`get_group_member_info`）、`Otonashi/internal/plugin`（`scopedQuerier`、`querierFor`）、`Otonashi/plugins/builtin/debug_plugin.go`
- 关联决策：ADR 0004（SDK 稳定性分级）、ADR 0008（不要继续往 `Sender` 加方法的教训）

## 背景

插件从 Node 版迁移到 Go 时，除了"发消息"，还需要三类只读信息：

1. 机器人自身账号（`get_login_info`）：欢迎语、自报家门、按账号隔离的缓存键；
2. 按 `message_id` 取回被引用消息（`get_msg`）：引用回复、消息审查、上下文补全；
3. 群成员名片与角色（`get_group_member_info`）：按群名片称呼、角色判断、成员列表。

现状是这三类动作在核心运行时都没有封装；插件若自己拼 `call`，既拿不到适配器的 echo/超时/`*APIError` 分类，也无法被能力门控与插件代次约束。

ADR 0008 已经留下明确教训：**继续往 `sdk.Sender` 加方法会破坏所有实现者**。`Sender` 是 stable 契约，仓内实现者（适配器、测试替身）可以同步改，但第三方替身或未来外部实现会编译失败。查询是只读能力，与"发送"是两类权限，不应该绑在同一个接口上。

另一个独立问题是渲染：`plugins/builtin/debug.go`（后于 2026-11-29 迁入纯 SDK 的 `debug_plugin.go`）的 `#render` 直接拼接裸 HTML 字符串，`docs/compatibility-matrix-2026-11-15.md` 明确记录"请求直接给 HTML"的注入风险。插件迁移会大量生成页面，如果没有标准的安全绑定入口，每个插件都会自己决定怎么转义，迟早出现 XSS/HTML 注入。

## 决定

### 1. 新增独立只读接口 `sdk.Querier`，`sdk.Sender` 一个方法都不加

```go
type Querier interface {
    GetLoginInfo(context.Context) (LoginInfo, error)
    GetMessage(context.Context, int64) (MessageRecord, error)
    GetGroupMemberInfo(context.Context, int64, int64) (GroupMemberInfo, error)
}
```

- `LoginInfo{UserID, Nickname}`、`MessageRecord{MessageID, MessageType, UserID, GroupID, Sender, Message []Segment, Time}`、`GroupMemberInfo{GroupID, UserID, Nickname, Card, Role}` 与 OneBot v11 字段一一对应；
- `Sender` 保持 `SendMessage` + `DeleteMessage` 原样，既有实现者零改动；
- `Context`/`TaskContext` 新增 `Query Querier` 字段。按 keyed literal 构造的插件不受影响；只有位置字面量会受影响，而 SDK 文档一直要求 keyed literal。

### 2. 适配器直接实现 `Querier`，复用 `call` 的请求生命周期

`onebotv11.Client` 新增三个动作，全部走既有 `call(ctx, action, params)`：

- `get_login_info` → `sdk.LoginInfo`；
- `get_msg` → 校验 `messageID != 0`（SnowLuma 负数 ID 是有效只读引用），解码 `MessageID`/`MessageType`/`UserID`/`GroupID`/`Sender`/`Message []Segment`/`Time`；
- `get_group_member_info` → 校验 `groupID > 0 && userID > 0`，解码 `GroupID`/`UserID`/`Nickname`/`Card`/`Role`。

零 ID 在本地直接拒绝、不发线上请求；只读 `get_msg` 接受协议端实际使用的负数 ID，`delete_msg` 仍坚持正数安全门控，二者不再强行共用同一口径。用编译期断言 `var _ sdk.Querier = (*Client)(nil)` 锁住接口实现。适配器返回的 `Message` 段是本次响应新解码的 map，不缓存、不复用。

### 3. `scopedQuerier` 绑代次、能力与后端可用性

`internal/plugin` 为每次插件代次构造 `scopedQuerier`，判据顺序固定：

1. `run == nil || run.ctx.Err() != nil` → `sdk.ErrNotRunning`（插件停止/卸载/管理器关闭后，闭包里的查询器立即失效）；
2. 插件描述符未声明 `sdk.CapabilityMessages` → `sdk.ErrCapabilityRequired`（查询能读到别人的消息内容，按"读消息"能力门控，不新增能力常量）；
3. 核心未注入查询后端（`Options.Querier == nil`） → 新增哨兵 `sdk.ErrQueryUnavailable`，与"插件代次已停"区分，便于插件决定是降级还是重试。

`GetMessage` 在返回前对 `MessageRecord.Message` 做深拷贝（复用 `cloneData` 的递归 map/slice 复制）：插件改自己拿到的 `Data` 不会污染适配器响应，也不会影响同一插件下一次查询。参数校验（`messageID != 0`、群号/用户号 > 0）在 `scopedQuerier` 与适配器两处都做，前者让插件尽早拿到明确错误，后者防止绕过 SDK 直接调用适配器。

### 4. 模板绑定统一走 `html/template`

新增 `sdk.RenderHTMLTemplate(name, tmplText string, data any) (string, error)`：

- 强制 `html/template`，利用上下文自动转义（文本、属性、URL、JS）；不使用 `text/template`，也不做"先拼接再转义"；
- 空模板名、空模板内容直接拒绝；`Option("missingkey=error")` 让缺字段报错，而不是渲染 `<no value>`；
- 模板本身视为可信代码，只有数据被转义；插件若确实要输出可信 HTML，必须显式构造 `template.HTML`，这是有意识的逃逸口，不是默认路径；
- `plugins/builtin/debug_plugin.go` 的 `#render` 改为模板 + 数据绑定，作为纯 SDK 业务插件范例；单测用 `<script>alert(1)</script>` 与属性注入串断言输出为 `&lt;script&gt;...`。

### 5. 稳定性登记

按 `stability_test.go` 的规则登记为 `stable`：`Querier`、`LoginInfo`、`MessageRecord`、`GroupMemberInfo`、`ErrQueryUnavailable`、`RenderHTMLTemplate`。`Context.Query`/`TaskContext.Query` 是字段，不进入顶层符号表，但语义写入 README 与本 ADR。

## 后果

- 既有 `sdk.Sender` 实现者（含第三方测试替身）无需改一行代码；查询能力按需接入。
- 插件要查询必须先声明 `messages` 能力；未注入后端的环境得到 `ErrQueryUnavailable`，可以降级为纯文本回复而不是 panic。
- 查询是同步 WS 往返，没有缓存；高频 `get_msg` 会占用请求超时预算，插件应避免在每条消息上无条件查询。
- `MessageRecord` 只覆盖迁移所需字段；`raw_message`、`font`、合并转发内容等未建模，需要时通过新增字段演进（stable 类型加字段对 keyed literal 兼容，但仍是契约变更，需 ADR）。
- 模板辅助只解决"数据绑定时的转义"，不解决模板来源可信性、CSP、渲染服务出站隔离；这些仍由渲染链路与部署策略负责。
- 已知边界：三个查询动作只做了离线 WS 往返测试，没有真实账号端到端验证；不同协议端对 `get_msg` 返回的 `message` 数组/字符串形态可能不同，当前只接受数组（与事件解码一致）。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 往 `sdk.Sender` 加三个查询方法 | 直接破坏所有 `Sender` 实现者，违背 ADR 0008 的教训；发送与只读查询是两类权限。 |
| 用 `Sender` 的类型断言暴露可选查询接口 | 失败推迟到运行时，插件要写两条路径，契约无法在编译期固定。 |
| 给查询单独新增 `CapabilityQuery` | 查询的本质是读消息内容，复用 `messages` 能力语义更准确；新增能力会让现有能力白名单部署多一个必配项。 |
| 查询后端缺失时返回 `ErrNotRunning` | 无法区分"部署没接查询"与"插件代次已停"，插件无法决定是否降级。 |
| 模板辅助用 `text/template` + 手工 `html.EscapeString` | 手工转义无法覆盖属性/URL/JS 上下文，正是 XSS 的常见来源。 |
| 只在文档里要求插件用 `html/template`，不提供 SDK 函数 | 没有统一入口就没有统一测试；范例插件也无法证明模式可行。 |

## 如果重来一次

会在 `Sender` 定型时就把"写动作"与"读动作"分成两组接口，并在 `Context` 里同时预留 `Sender` 与 `Query` 两个字段；这样查询契约不必等到迁移阶段才补。当前选择仍然正确：独立接口让既有实现者零改动，代价只是多一个字段与一组适配器方法；真正需要提前的是把"哪些能力属于读、哪些属于写"写成表，而不是每次加动作时重新讨论。
