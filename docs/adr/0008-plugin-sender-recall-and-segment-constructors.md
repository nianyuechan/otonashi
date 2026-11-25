# ADR 0008：SDK 发送器直接获得撤回能力，破坏性动作按能力门控

- 状态：已采纳（2026-11-15，M7 批次 3）
- 相关代码：`Otonashi/pkg/plugin/sdk`（`Sender`、`Context.Recall`、`segment.go`、`stability.go`）、`Otonashi/internal/message`（段构造器与 `Sender` 接口）、`Otonashi/internal/adapter/onebotv11`（`SendMessage`/`DeleteMessage`/`call`）、`Otonashi/internal/plugin`（`scopedSender`）、`docs/compatibility-matrix-2026-11-15.md` §1
- 编号说明：任务初稿建议"必要时 ADR 0007"，但 0007 已被 Batch 2 的开环调度与 schema v2 占用，本记录顺延为 0008。

## 背景

插件从 Node 版迁移时，第一批卡住的能力是消息表达：`@某人`、`@全体`、引用回复、系统表情，以及撤回自己刚发的消息。仓库此前只有 `Text` 与 `ImagePNG` 两个段构造器和一个 `send_msg` 出站动作，插件要发这些段只能手工拼 `map[string]any`，而 OneBot v11 array 段把 `qq`、`id` 都编成**字符串**——拼成数字时协议端行为不一致，且没有任何测试能提前发现。

同时有三条约束：

1. `sdk.Sender` 在 ADR 0004 里是 **stable** 契约，插件只消费、不实现；仓内实现者只有适配器与测试替身。
2. 插件停止/卸载后，闭包或后台 goroutine 仍可能持有 `Context`/`Sender`；此时继续发消息是"已失效代次在操作账号"。
3. 撤回是破坏性动作：它能删除别人可见的消息，理应比发送有更强的显式声明。

## 决定

### 1. 段构造器在内部包与 SDK 各一份，用测试互锁

`internal/message` 与 `pkg/plugin/sdk` 对称提供 `At(userID int64)`、`AtAll()`、`Reply(messageID int64)`、`Face(id int)`：

- `at` → `{"qq":"<id>"}`，`at_all` → `{"qq":"all"}`，`reply` → `{"id":"<id>"}`，`face` → `{"id":"<id>"}`，全部字符串编码；
- 每次调用新建 `Data` map，插件改一个段不会污染另一个；
- 两份实现不是复制粘贴完就算：`TestSegmentConstructorsMatchCoreEncoding` 用 `reflect.DeepEqual` 锁死 SDK 与内部包的 `Type`/`Data`，任何一边改字段名或编码方式都会失败；
- 不让 SDK 引用 `internal/message`（公开契约反向依赖内部实现），也不让内部包引用 SDK（层次反转），因此接受两份 4 行构造器的重复。

### 2. `sdk.Sender` 直接新增 `DeleteMessage(context.Context, int64) error`

没有采用"新增可选接口 + 运行时 type assertion"：

- 插件消费 `Sender` 时不应为了撤回先断言能力，失败会推迟到运行时；
- 直接加方法让适配器与测试替身在编译期对齐；
- 代价是接口方法新增对**实现者**不兼容（消费端无感）。按 ADR 0004 的变更规则，这属于需要 ADR 与迁移说明的变更，因此有本记录；仓内四个 fake 已同步。

### 3. 两个出站动作共用一条请求生命周期

`client.go` 把 echo 配对、超时清理与 `*APIError` 分类收敛到 `call(ctx, action, params)`：

- `SendMessage` 只保留目标校验与 `message_id` 解码；
- `DeleteMessage` 校验 `message_id > 0`，非正值在本地直接拒绝、不发请求；
- 错误串保留动作名（`encode send_msg` / `write delete_msg`），排障时能区分是哪个动作失败；
- echo 仍为 `m1-<n>`，既有测试 `TestSendMessageDecodesEchoResponseAndRetcode` 继续断言线上格式。

### 4. 发送器绑定插件运行代次

`internal/plugin` 用 `scopedSender`（替换原 `senderAdapter`）承载 `run *pluginRun`、`pluginID` 与 `messages bool`：

- `checkAlive()` 的判据是 `run == nil || run.ctx.Err() != nil`，与 Handler/Task 的代次校验同源；
- 停止、卸载、管理器关闭后，`SendMessage` 与 `DeleteMessage` 都返回 `sdk.ErrNotRunning`；
- 任务上下文（`TaskContext`）与事件上下文（`Context`）使用同一构造入口，不出现"任务里能发、事件里不能发"的分叉。

这是一次行为收紧：旧实现在插件停止后仍允许发送。仓内全量单测已验证没有依赖该行为的用例。

### 5. 撤回要求 `CapabilityMessages`；发送不做逐调用门控

- `DeleteMessage` 在 `scopedSender` 里检查插件描述符是否声明 `sdk.CapabilityMessages`，未声明返回 `fmt.Errorf("%w: ...", sdk.ErrCapabilityRequired)`；
- `SendMessage` **保持历史行为**：注册时的能力白名单仍是第一道门（`Policy.AllowedCapabilities`），但不做逐调用检查。理由：既有插件与测试大量依赖"未声明 messages 也能回复"，把发送一并收紧是另一个破坏性变更，应单独 ADR + 迁移说明；
- 因此文档必须如实写成"撤回有门控、发送没有"，不能表述成"已有 messages 门控"。这个不对称是取舍，不是遗漏。

### 6. 稳定性登记

按 `stability_test.go` 的规则（扫描导出**顶层**符号）：

- 新增 `At`、`AtAll`、`Reply`、`Face` 与 `ErrCapabilityRequired` 全部登记为 `stable`；
- `Context.Recall`、`Sender.DeleteMessage` 是方法，不进入 `stabilityIndex`（该表只覆盖顶层符号），但语义已写进 README 与本 ADR。

## 后果

- 插件作者可以用类型安全的构造器发 `at`/`reply`/`face`，不必再猜字段名与类型；SDK 与核心编码被测试锁死，不会再漂移。
- 撤回进入统一请求生命周期：echo 配对、超时清理、错误分类只有一份实现；非正 ID 不会产生线上请求。
- 失效代次的发送器不能再操作账号（行为收紧）；未声明 `messages` 的插件只能发、不能撤。
- 外部若有人自己实现 `sdk.Sender`（例如第三方测试替身），编译会失败，需要补一个方法——这是接口扩展的既定代价。
- 已知边界：不校验 `message_id` 是否属于当前机器人或会话（由协议端负责）；`at`/`reply` 在 NapCat/Lagrange 等不同实现上的兼容性未做真机往返；`SendMessage` 的逐调用门控仍是待收紧项。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 新增可选接口 `MessageDeleter`，`Context.Recall` 里 type assertion | 不支持时只能在运行时暴露；插件要写两条路径；契约无法在编译期固定。 |
| 只加包级 `DeleteMessage(sender, id)` 函数 | 绕过插件代次与能力门控，与 `Context` 持有 `Sender` 的模型不一致。 |
| 把 `SendMessage` 也改成必须声明 `messages` | 破坏既有插件与大量测试，超出本轮"补齐基础能力"的范围；应单独 ADR + 迁移说明。 |
| 撤回不设能力门控 | 与"破坏性动作需要显式声明"的方向相反；撤回能删除别人可见的内容，门控成本很低。 |
| 段构造器只放在 SDK，内部包引用 SDK | 内部实现依赖公开契约会造成层次反转；两份小构造器 + 互锁测试更便宜。 |

## 如果重来一次

会在 `Sender` 第一次定型时就把方法集合设计成"发送 + 撤回"，并预留可选动作接口，避免现在这次接口扩展。当前选择直接加方法仍然是对的：消费端零成本，代价只是仓内 fake 的一次性更新；真正需要提前的是把"哪些动作需要能力门控"写成表，而不是等到加动作时逐次讨论。
