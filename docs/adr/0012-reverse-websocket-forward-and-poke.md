# ADR 0012：反向 WebSocket、合并转发与主动戳一戳

- 状态：已采纳（2026-11-25，开源 1.0 框架收口）
- 相关代码：`Otonashi/internal/config/config.go`（`OneBot.ReverseWS`）、`Otonashi/internal/adapter/onebotv11/reverse.go`（反向 WS 服务端）、`Otonashi/internal/adapter/onebotv11/client.go`（`RunConn`、`SendForwardMessage`、`SendPoke`）、`Otonashi/internal/app/app.go`（反向连接接入）、`Otonashi/internal/app/account_router.go`（动态账号注册与路由）、`Otonashi/pkg/plugin/sdk/sdk.go`（`ForwardSender`、`PokeSender`、`Context.SendForward`、`Context.SendPoke`）、`Otonashi/pkg/plugin/sdk/segment.go`（`Forward` 节点构造）、`Otonashi/internal/plugin/manager.go`（`scopedSender`）
- 相关测试：`Otonashi/internal/adapter/onebotv11/reverse_test.go`、`client_test.go`、`Otonashi/internal/app/reverse_ws_test.go`、`Otonashi/internal/plugin/sender_forward_test.go`、`Otonashi/pkg/plugin/sdk/forward_test.go`、`Otonashi/internal/config/reverse_ws_test.go`
- 关系：扩展 ADR 0008 的发送面；不改变既有 `Sender` 和 `Client.Run` 的正向连接语义

## 背景

开源 1.0 框架需要同时支持两种 OneBot v11 接入方式：既有正向 WebSocket（Otonashi 主动拨号）和协议端主动连入的反向 WebSocket。反向连接必须和正向连接共享同一套账号路由、事件解码、请求超时、插件生命周期与停机顺序，不能形成第二套旁路。

同时，业务插件需要合并转发（`send_forward_msg`）和主动戳一戳（`send_poke`）。`sdk.Sender` 与 `message.Sender` 已经在 ADR 0004 / 0008 登记为稳定接口；直接给它们加方法会让所有既有 fake 和外部插件实现编译失败。

## 决定

### 1. 反向服务端只负责接入，连接仍由同一个 `Client` 承担

- 新增 `onebotv11.ReverseServer`，监听 `onebot.reverse_ws.listen`，路径默认 `/onebot/v11/ws`。
- 握手要求 `Authorization: Bearer <token>` 和正整数 `X-Self-ID`；token 为空时回退 `onebot.access_token`，两者都为空则配置校验失败。路径、token 或 `X-Self-ID` 不合法时在升级前返回 401/400/404。
- 接受连接后由 App 构造 `NewAcceptedClient`，复用 `Client` 的 `serve`、`readLoop`、`call`、`pending` 清理和 `OnConnectionState`。正向与反向连接的动作路径完全一致。
- 每个反向连接以一个动态账号注册进 `accountRouter`：`SelfID` 固定为握手头，重复连接在旧连接离线时替换，仍在线时拒绝冲突。连接结束后保留已知但离线的路由，显式发送得到 `ErrAccountOffline`。
- 反向监听、所有已接受连接的关闭以及 Accept 回调都挂在 `accountRouter.Run` 的同一个 `ctx` 上；`ReverseServer.Run` 取消时先关闭监听与全部 websocket，再等待回调退出，保证进入插件停机前不再有反向事件流入。
- **反向连接断开后的累计统计归档（2026-12-15 补遗）**：`accountRouter` 在 `r.mu` 保护下新增归档计数 `archived onebotv11.Stats`（只累计 `ConnectTotal`、`DisconnectTotal`、`MalformedEventsTotal` 三个单调字段，绝不继承 `Connected`）。`removeClientLocked` 仅当确实从 `r.clients` 切片中找到并移出该客户端（`removed == true`）时读取其 `Stats()` 原子计数并一次性累加到归档；未在活跃列表中的重复清理（例如 `addReverseClient` 先清理离线前任后，外层 `defer accounts.removeClient(oldClient)` 再次调用）不归档，保证精确归档一次、不重复计算。`Stats()` 在同一 `RLock` 内拷贝活跃客户端切片与归档值，以归档三项计数初始化聚合值（`Connected=false`）后再叠加活跃客户端的实时 `Connected` 与三项计数；反向连接断开移出活跃列表后累计连接/断开/损坏事件统计单调不回退，多轮断连重连逐轮累加且无中间跌落或双倍计数。
- **接入 runner 提前退出即致命错误（2026-12-15 补遗）**：核实真实实现后，正向 `Client.Run(ctx)` 在普通断线、协议端未启动或拨号失败时只在内部退避重连，只有 ctx 取消才返回 `nil`（不会因网络错误提前返回非 nil）；反向 `ReverseServer.Run(ctx)` 在监听绑定失败（如端口占用）或 HTTP Serve 异常退出时立即返回非 nil 错误，ctx 取消时返回 `nil`。`accountRouter.Run` 为所有 runner 派生共享子 context：任一 runner 在父 ctx 尚未取消时返回（非 nil 错误、`safeRun` 捕获的 panic，或意外提前返回 nil），即视为接入层致命故障——取消共享子 context 让其余连接停止接收（不再无限等待仍在重连的正向客户端），`accountRouter.Run` 汇总返回 `errors.Join` 错误；`App.Run` 收到该错误后照常走完整停机链（断接入 → drain → `plugins.Stop` → final flush）并向上返回错误。父 ctx 正常取消时各 runner 返回 `nil`，不计为错误；多账号下单个正向连接断线重连不会走该路径，保持各账号独立。

### 2. 发送能力用可选接口扩展，不改稳定 `Sender`

```go
type ForwardSender interface {
    SendForwardMessage(context.Context, Outgoing) (SendResult, error)
}
type PokeSender interface {
    SendPoke(context.Context, Poke) error
}
```

- `Sender` 保持 `SendMessage` + `DeleteMessage` 两方法不变；`ForwardNode`、`Poke`、`ForwardSender`、`PokeSender` 在稳定性表登记为 `stable`。
- `Context.SendForward` 要求事件会话目标，发送 `Forward(nodes...)` 生成的 `forward` 段；`Context.SendPoke` 以事件群号为目标（私聊留空）。
- `scopedSender` 实现两个可选方法，沿用代次检查与账号选择：`Outgoing.AccountID` / `Poke.AccountID` 非零时优先，否则使用事件绑定的 `accountID`。
- `message.AccountForwardSender` / `message.AccountPokeSender` 是多账号路由的内部扩展；未实现它们的旧适配器仍可只实现 `message.Sender`。

### 3. 线格式

- `send_forward_msg` 参数为 `message_type`、`user_id`/`group_id`、`messages`；`messages` 必须是 `type: "node"` 的数组。SDK 的 `Forward` 段携带 `content` 节点列表，适配器提取后发送。
- `send_poke` 参数为 `user_id`，群聊额外带 `group_id`。非正 `user_id` 在本地拒绝，不产生线上请求。
- 合并转发节点使用小写 `type`/`data` 键，避免 SDK 结构体直接序列化产生大写字段。

## 后果

- 正向单账号、多账号配置保持原行为；反向模式只是可选的第二接入面，未启用时不会监听端口。
- 反向账号是运行时动态路由，`#状态` 的账号面板会在连接建立后出现，断开后该行动态移除；`default_account` 仍决定无账号上下文的主动发送。
- 反向连接没有重连拨号：协议端负责重连。Otonashi 只负责接受、鉴权、路由和关闭。
- 证据边界：当前只有本地 fake websocket 往返；真实 NapCat/Lagrange/SnowLuma 的反向握手、token 头和 `send_poke` 兼容性仍需真机验证。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 直接给 `sdk.Sender` 加 `SendForwardMessage` / `SendPoke` | 破坏所有既有实现者，违反 ADR 0004 的稳定接口变更规则。 |
| 反向连接单独实现一套动作/事件循环 | 会分裂超时、pending、身份校验和错误分类，且难以保证停机顺序。 |
| 把反向账号当成静态配置 | 协议端连接是运行时事件，无法在启动时固定 `SelfID`；动态路由更符合实际生命周期。 |
| 反向服务端直接暴露给插件 | 插件会耦合 `internal/adapter`，违反 ADR 0004 的内部包隔离。 |
| `send_forward_msg` 只传 forward 段的 `id` | 该动作需要节点内容；只传 id 依赖具体协议端私有扩展，不能作为框架契约。 |

## 如果重来一次

会把“接入方式（正向/反向）”与“账号路由（SelfID -> Client）”从第一天分成两个维度：接入层只生产已经完成身份校验的 `Client`，路由层只消费 `Client`。这样新增反向、未来的 HTTP 上报或其它传输时，不需要再改账号表和发送面。
