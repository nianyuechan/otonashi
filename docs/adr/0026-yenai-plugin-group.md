# ADR 0026：椰奶（yenai）插件组 V1——行为参考、纯 Go 重写与 NSFW 双重门禁

- 状态：已采纳（2026-12-10，V1 首版；2026-12-12，主帮助卡与共享玻璃规范统一；2026-12-13，帮助卡背景接入共享插画源）
- 相关代码：`Otonashi/plugins/yenai/`（`config.go`、`common.go`、`plugin.go`、`patterns.go`、`store.go`、`events.go`、`members.go`、`state.go`、`help_card.go`、`net.go`、`nsfw.go`、`nsfw_api.go`、`assets/state.html`、`assets/help.html`）、`Otonashi/cmd/Otonashi/main.go`（仅装配入口）
- 相关测试：`Otonashi/plugins/yenai/yenai_test.go`、`Otonashi/plugins/yenai/help_test.go`、`Otonashi/plugins/yenai/help_capture_test.go`、`Otonashi/plugins/import_boundary_test.go`
- 相关文档：`docs/plugin-development.md` §1/§3/§5/§6/§7/§9/§10/§12/§13、`docs/README-Otonashi.md`、`docs/INDEX.md`
- 上游参考（只读，不进入仓库）：`mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/yenai-plugin/`，`package.json` 记录 `name: yenai-plguin`、`version: 1.4.0`、`author: yeyang`、`license: GPL-3.0`、仓库 `https://gitee.com/yeyang52/yenai-plugin.git`
- 取代关系：不取代 ADR 0004（SDK 稳定性）、ADR 0010（渲染契约）、ADR 0011（群成员可选查询）、ADR 0012（反向 WS/合并转发/戳一戳）、ADR 0025（控制面）。本 ADR 只新增插件组边界。

## 背景

TRSS-Yunzai 的 yenai-plugin（下称“上游”）提供事件通知、助手发送、申请/邀请登记、群成员查询、状态卡、帮助以及 P 站/哔咔/瑟图等能力。音无已经有足够的 OneBot v11 动作与 SDK 面承载其中一部分：`send_msg`、`send_forward_msg`、`send_poke`、`delete_msg`、`get_login_info`、`get_msg`、`get_group_member_info`、`get_group_member_list`。但 `set_friend_add_request`、`set_group_add_request`、`set_group_ban`、`set_group_kick`、`set_group_admin`、`set_group_card`、`get_friend_list`、`get_group_list`、`send_like` 等动作尚未实现，因此 V1 必须明确裁剪，不能用“先注册再降级”掩盖能力缺失。

上游是 **GPL-3.0**。本项目只参考功能、命令语义、配置项含义与交互流程，**没有复制上游任何源码、图片、字体、HTML/CSS/SCSS 模板或其它资源**。状态卡是重新编写的 HTML/CSS；没有引用 `http(s)`、`file:` 或远程字体，字体只用系统字体。仓库内新增文件均为本轮原创实现，上游目录保持只读，未移动、删除、改名或拷入仓库。

上游 `README.md` 的事实性声明需要原样保留，供后续许可证决策使用：

> 「功能仅限内部交流与小范围使用，请勿将 Yunzai-Bot 及 Yenai-Plugin 用于任何以盈利为目的的场景」
>
> 「图片与其他素材均来自于网络，仅供交流学习使用」

音无仓库自身目前**没有 `LICENSE`**。本轮不在代码或许可证层面替项目做选择；公开前必须补项目 LICENSE，并复核第三方归属与上游声明（见 `AGENTS.md` §7）。这是本 ADR 的未决项，不是已经解决的事项。

> **勘误（2026-12-14）**：项目已于仓库根目录新增 MIT `LICENSE`（`Copyright (c) 2026 Otonashi contributors`），上方“没有 `LICENSE` / 公开前必须补”的未决状态已解决；纯 Go 重写边界与第三方归属见仓库根 `README.md`「第三方与许可证」段落。原上游 GPL-3.0 的合规注意与本 ADR 的“不复制上游源码/资源”边界继续保留，`AGENTS.md` §7 已同步为保留第三方行为参考与归属核查要求。

## 决定

### 1. 独立领域插件组，三个可独立启停的切片

新增 `Otonashi/plugins/yenai/`，目录名与 Descriptor 前缀统一为 `yenai`：

- `yenai.assistant`：事件通知、主动发送、合并转发、戳一戳、撤回、申请/邀请登记、群成员只读查询、帮助入口。
- `yenai.state`：独立的图片状态卡。
- `yenai.nsfw`：默认关闭的 P 站/哔咔/瑟图子组。

三个切片都只 import `pkg/plugin/sdk` 与标准库，不 import `Otonashi/internal/*`，不修改 `pkg/plugin/sdk/*`、`internal/adapter/onebotv11/*`、`internal/plugin/*` 或任何既有插件包路径、Descriptor ID、KV 前缀、YAML 键。

**装配边界（与“零 Go 后端”的差异，必须显式记录）**：V1 的业务实现没有改 Go 后端，但新插件必须被生产二进制装配，否则只存在于源码。初始版本只改 `Otonashi/cmd/Otonashi/main.go` 的 `app.Options.ExtraPlugins`：

```go
ExtraPlugins: []sdk.Plugin{
    yenai.NewAssistant(),
    yenai.NewState(),
    yenai.NewNSFW(),
},
```

2026-12-13 起，帮助卡要使用与 logier / rconsole 相同的共享插画源，而该 provider 只在 `internal/app` 的内置插件分支（`!DisableBuiltinPlugins`）里创建，`ExtraPlugins` 在下游无法取得。为此 `internal/app` 新增一个**与具体插件无关**的通用注入点：

```go
type ExtraPluginDeps struct {
    Illustration logier.IllustrationProvider
}
type Options struct {
    // …
    ExtraPluginsWithDeps func(ExtraPluginDeps) []sdk.Plugin
}
```

语义：内置插件装配完成后调用一次（`ExtraPlugins` 之后），把应用已持有的共享服务交给调用方；`DisableBuiltinPlugins` 为 true 时 `Illustration` 为 nil，调用方必须能处理。`cmd` 用该回调构造 `yenai.NewAssistantWithOptions`，因此 `cmd` 额外 import `plugins/logier`——这是组合根接线，允许；`plugins/yenai` 包本身仍不 import `plugins/logier`。没有改 `internal/app` 的默认插件表、既有字段语义或 `registerPlugin` 顺序，`internal/app` 内也没有任何 `yenai` 专用分支或调用序列；“不得在 `internal/app` 写插件专用分支”这条仍然成立。`Otonashi-bench`（`DisableBuiltinPlugins: true`）与既有测试的装配结果不变。选择通用注入点而不是把插件写进 `internal/app`，仍是为了把改动限制在入口装配，避免把领域插件耦合进核心组合根。

### 2. V1 命令与能力边界

`yenai.assistant` 声明 `messages`、`storage`、`render`，优先级 4900（先于 logier 的普通切片，低于核心路由）：

- `#椰奶` / `#椰奶帮助` / `#椰奶 help`
- `#椰奶发送群 <群号> <文本>`
- `#椰奶发送好友 <QQ> <文本>`
- `#椰奶转发 <群|好友> <目标> <文本>`
- `#椰奶戳 [群] <目标> [QQ]`
- `#撤回` / `撤回`（引用式；仅非主人，见 §3 的分级规则）
- `#椰奶申请 [页码]`
- `#椰奶成员 <群号> [页码]`
- `#椰奶成员信息 <群号> <QQ>`
- `#椰奶名单`
- `#椰奶许可 <用户|群> <ID>`
- `#椰奶移除 <用户|群> <ID>`

`yenai.state` 声明 `messages`、`storage`、`render`，优先级 4900，提供 `#椰奶状态`。

`yenai.nsfw` 声明 `messages`，优先级 4910，默认关闭；只有显式配置 `enabled: true` 且命中白名单（或主人/所有者）时命令才可达：

- `#椰奶setu [张数] [tag]`
- `#椰奶p站 <pid>`
- `#椰奶p站榜 [日|周|月] [页码]`
- `#椰奶p站tag <tag> [页码]`
- `#椰奶p站uid <uid> [页码]`
- `#椰奶p站热门`
- `#椰奶p站相关 <pid>`
- `#椰奶bika搜索 <关键词>`
- `#椰奶bika看 <id> [页码]`
- `#椰奶帮助 nsfw`

**明确不做**：同意/拒绝好友申请或群邀请、禁言/解禁、踢人、设/撤管理、改群名片/头衔/公告/匿名、改头像/昵称/签名、删好友、退群、好友/群全量列表、赞我、龙王、QQ 空间、搜图、随机唱鸭/coser/支付宝到账语音。它们需要新的 OneBot 动作或独立通道，必须另写 ADR，不能在本轮用静默降级绕过。

### 3. 事件通知与申请登记

- 订阅 `notice.group_recall`、`notice.friend_recall`、`notice.group_increase`、`notice.group_decrease`、`notice.group_ban`，以及 `request.friend`、`request.group`（含 `invite` 子类型）。
- 撤回事件走独立的“暂存 + 转发给主人”路径，默认关闭：
  - 暂存规则 `yenai.recall.stash` 使用 `message` 事件与空 pattern，自己的薄包装只校验 `accountID > 0` 与 `PostType == "message"`，不经过命令仲裁；它永远返回 `sdk.Next`，不回复、不 `sdk.Stop`。`recall_forward_group` / `recall_forward_private` 开启、且有效收件人非空时，把非机器人、非主人的群/私聊消息以 `[]sdk.Segment` 的 JSON 写入 `recall:msg:<account>:<message_id>`；TTL 为 `recall_store_seconds`（默认 600，范围 60–86400），序列化后超过 64 KiB 不写。有效收件人由 `recallRecipients` 统一解析（去非正、去重、去掉当前账号），为空时不写 KV。单键 `Set`，不做 CAS；不做网络、渲染或 sleep，不写日志。
  - 撤回事件只用 `Event.MessageID` 读取暂存，不使用 `TargetID`；被撤回人是机器人、操作者是机器人、被撤回人是主人时跳过；没有暂存直接跳过。有暂存时，向有效收件人逐一私聊发送一条通知文本和一条合并转发；合并转发不可用或返回错误时降级为“消息段类型 + 截断文本摘要”的文本（摘要按顺序拼接所有 `text` 段、`TrimSpace` 后截断到 80 runes，没有 `text` 段则不输出摘要行），不静默。
  - **返回值语义**：未准备通知的路径（开关关闭、没有有效收件人、被撤回人/操作者异常、无暂存）一律返回 `sdk.Next`；只有真正构造出通知并进入发送循环后才返回 `sdk.Stop`。原因是调度器（`internal/plugin/dispatch.go`）把每个 `sdk.Stop` 记为该规则“已触发”，否则一次什么都没发的撤回也会给 `yenai.notice` 加一次触发计数。
  - 撤回事件不使用 `notify_group`，不回落原群或原私聊；有效收件人为空时什么都不发。通知文本、合并转发与截断摘要只发给收件人私聊，不进入日志、回复、`/status`、控制面或任何只读端点。
  - `recall_forward_group` / `recall_forward_private` 默认 `false`，由核心已有的账号 + 群分层 `ConfigView` 承载；`notify_enabled` 继续只约束申请、进退群、禁言等原有通知，不控制撤回转发。
- **引用 `#撤回` 分级（`yenai.recall.quoted`，2026-12-13）**：不仲裁的薄包装注册 `^#?撤回$`，只做 `c != nil && accountID(c) > 0 && PostType == "message"` 门控（`builtin.system.recall` 已占用该文本，走 `commandAllowed` 必然让路）。
  - **主人硬排除**：`handleQuotedRecall` 第一行 `if c.Permissions.IsMaster { return sdk.Next }`；主人始终由更高优先级的 `builtin.system.recall` 双删（目标 + 指令），yenai 不重复撤回、不回复。
  - **开关**：`quoted_recall`（默认 `true`，总开关）与 `quoted_recall_member_bot`（默认 `true`，是否允许群友撤机器人消息），按账号/群分层，可在控制面按群单独关闭。
  - **目标核验**：`sdk.ReplyTargetID`（仅正 ID）；无引用静默；`c.Query` 不可用或 `GetMessage` 报错静默（不回报错）；群聊要求 `msg.MessageType` 为空或 `group` 且 `msg.GroupID == 0 || == 当前群`，私聊要求为空或 `private` 且 `msg.GroupID == 0`，其他类型静默——防止跨群塞入他群消息 ID。
  - **分级**：私聊只允许撤机器人自己的消息（且 `quoted_recall_member_bot` 开启）；群聊中机器人自己的消息按 `quoted_recall_member_bot || IsAdmin || IsOwner`；他人消息仅 `IsAdmin || IsOwner`。普通成员越级一律静默，不在群里刷“权限不足”。
  - **失败与删指令归属**：目标撤回失败时不删指令，回固定提示（群：`撤回失败：需要群管理员权限，或消息已超出可撤回时限。`；私聊：`撤回失败：仅支持撤回两分钟内机器人发送的消息。`），返回 `sdk.Stop`；成功时非主人且群聊尽力撤回触发指令（二级失败忽略，不掩盖主目标成功），私聊不撤对方指令，返回 `sdk.Stop`。**不设 5 秒定时自撤 goroutine**：生命周期红线要求任何定时器先由 SDK 层统一设计。
- **时区注入（2026-12-13）**：`AssistantOptions.Location *time.Location`（`nil` 保持 `time.Local`）；撤回通知的时间行与申请台账 `At` 统一走 `p.location()` / `p.now()`。`contractreplay` 的 `b1.yenai` 固定 `Location: time.UTC` 与固定时钟，因此通知正文可以写成与时区无关的确定性期望；生产不注入，现网仍按本机时区显示。
- **好友撤回普通展示段直发（2026-12-13）**：`friend_recall` 先发一条纯文本通知头（元数据不随媒体失败丢失）；若暂存段全部是常规展示段（`text`/`image`/`face`/`at`/`reply`），直接私聊发出还原内容（`reply` 段先洗成 `[引用消息] ` 文本前缀，避免在主人私聊引用不存在的消息），不再套合并转发卡片；含 `record`/`video`/`forward`/`xml`/`json`/`file` 等特殊段才走 `SendForwardMessage`，不可用或失败时降级。群撤回保持“通知头 + 合并转发（失败降级）”。
- **降级摘要扩至 300 runes 并带混排线索（2026-12-13）**：`recallTextSummary` 上限 80 → 300；按顺序拼接 `text` 原文、`at` → `@全体成员`/`@<qq>`，并在有可读内容时把中间的非文本段内联标注为 `[图片]`/`[语音]`/`[视频]`/`[表情]`/`[文件]`/`[合并转发]`/`[引用]`/`[<type>]`；纯媒体或全空文本不输出空的 `文本：` 行，只保留 `消息段：...`。摘要与原段仍只进收件人私聊。
- 非撤回通知目标优先 `notify_group`；未配置时使用事件所在群，私聊事件回到发起用户。
- **非撤回通知与申请的返回值（2026-12-13）**：`announce` 返回 `(sent, err)`，调用方只在 `sent == true` 时返回 `sdk.Stop`；`notify_enabled` / `on_member_change` / `on_ban` / `on_request` 关闭、`notifyTarget` 拿不到有效目标、或发送尝试失败时一律 `sdk.Next`。这样“什么都没发”不会给 `yenai.notice` / `yenai.request` 加虚假触发（ADR 0014 §2 的补充）。发送失败沿用现状：错误仍然吞掉、不新增日志面（方案 A）。台账写入（`appendRequest`）、开关判定与消息文本都在这条规则之外，语义不变。
- 申请/邀请只登记，**不提供同意/拒绝**。记录 `kind`、`sub_type`、`flag`、`comment`、`user_id`、`group_id`、`at`；`flag` 只用于去重，不进入任何回复、日志或只读端点。
- KV 键固定带账号维度：`requests:<account>`、`allow:<account>`、`recall:msg:<account>:<message_id>`。申请队列最多 200 条、按 `request_retention_days`（默认 30 天）设置 TTL；白名单最多 200 项；撤回暂存按 `recall_store_seconds` 过期。跨请求读改写一律 `CompareAndSwap` 循环，冲突是正常竞争而不是故障；撤回暂存是单键 `Set`，不需要 CAS。
- 助手白名单由主人维护；非主人只能使用 `#椰奶申请` / `#椰奶成员` / `#椰奶成员信息` 等只读入口，且仍受账号级白名单约束。群内普通成员的 `#椰奶申请` 只看到本群记录，主人可看全部。
- 所有消息入口先检查 `accountID > 0`，非法账号不查询、不渲染、不发送；所有目标 ID 在查询或发送前校验正数。命令冲突统一走 `sdk.CommandArbiter` 的 `ClaimsText`、`ClaimsLiteral`、`ClaimsHigherPriority` 三问，任一命中即 `sdk.Next`。

**破坏性配置语义变更**：`yenai.assistant` 删除 `on_recall` 的 schema 字段、结构体字段、读取与运行时判断。旧 YAML 中保留的 `on_recall` 不报错但不再生效；升级后撤回转发默认关闭，必须显式开启 `recall_forward_group` / `recall_forward_private` 才可能发送，`recall_store_seconds` 可沿用默认 600。收件人自 2026-12-13 起为可选覆写：`recall_forward_masters` 留空时回落核心 `plugins.masters`（ADR 0029），填写后只发给列出的 QQ。

**SDK 边界（2026-12-13 起）**：主人列表已有只读出口 `Permissions.Masters`（ADR 0029，本事件账号、升序去重、空切片、按插件克隆），`recall_forward_masters` 因此是可选覆写、留空回落核心 `plugins.masters`，跨账号不共享。仍未实现：负 `message_id` 不能走 `Context.Recall` / `sdk.ReplyTargetID`；群文件删除与通用“发送后 N 秒自动撤回”也尚未实现。

上游 `apps/events/recall.js` 只用于核对暂存、开关、跳过条件、通知要素与合并转发流程。上游为 GPL-3.0，本轮没有复制任何源码、图片、字体、模板或其他资源，仓库内实现为原创 Go。

- **阶段一修复（2026-12-13）**：
  1. **SnowLuma 负数 `message_id`**：协议端消息 ID 是有符号哈希，约一半为负。被动暂存/撤回只把它当 KV 键的一部分、从不调用 `delete_msg`，因此 `handleRecallStash` / `handleRecallNotice` 的门槛由 `MessageID <= 0` 改为 `MessageID == 0`；主动引用撤回仍走 `sdk.ReplyTargetID`（只接受正数），`DeleteMessage` 契约不动。
  2. **好友撤回不再无效查群成员**：`recallMemberName` 只在 `groupID > 0 && c.Query != nil` 时才调用 `GetGroupMemberInfo`，好友场景只用事件自带 sender 快照或 QQ 号。
  3. **投递失败可观测**：`sendRecallToMaster` 返回 `delivered`；`handleRecallNotice` 统计 `sentAny`，只有至少一个收件人真正收到通知才返回 `sdk.Stop`，全部失败返回 `sdk.Next` 并带脱敏 `error`（只含 plugin/stage/account 与错误原因，绝不含正文、摘要、群号或 QQ 号明细），既不虚增 `yenai.notice` 触发计数，也让失败出现在 `err.log`。
  4. **权限越权纠正**：`isOwner` 更名为 `isMaster` 且只认 `c.Permissions.IsMaster`；任意 QQ 群主不再能管理全局白名单、跨群代发、查看跨群申请/成员、读状态卡或绕过 NSFW 门禁。§5 同步为“或 `IsMaster` 主人”。
  5. **群通知 `UserID` 与禁言时长**：`group_increase` / `group_decrease` / `group_ban` 的成员取 `noticeSubjectID`（优先 `UserID`，`UserID <= 0 && TargetID > 0` 才回落旧桩），不再恒为 `成员：0`；禁言时长优先读事件顶层 `Duration`（`sdk.Event.Duration`，ADR 0004），为 0 时才回落 `status.duration`；解禁判定为 `SubType == "lift_ban" || (SubType != "ban" && duration == 0)`，协议端返回 `ban + duration 0` 时不再误报“解除禁言”。
  6. **哔咔真实 ID 与标题匹配**：`#椰奶bika看` 接受字母数字 ID（ObjectID 等），规则模式抽成单一常量复用；详情标题先在结果里找精确 `ID` 命中，找不到才用首个非空标题，避免被无关首项提前 `break`。`#椰奶申请` 的时间格式统一走 `p.location()`，与撤回通知同一时区契约。
- **阶段二：状态卡（2026-12-13）**：见 §4。
- **阶段一补遗：`CompareAndSwap` 参数序与台账可观测（2026-12-13 晚）**：`yenai/store.go` 的 `updateAllow` / `appendRequest` 把 SDK 契约的 `CompareAndSwap(ctx, key, expectedOld, newValue, ttl)` 写成了 `(encoded, old)`，`fakeStore` 又把两个形参的名字与语义一起写反，于是单测全绿而真实 SQLite/Redis 上从**第一次**写入起 100% 冲突失败（`#椰奶许可`、`#椰奶移除`、好友/加群申请台账全部落不了盘）。现统一为 `CompareAndSwap(ctx, key, old, encoded, …)`：`Get` 返回 `sdk.ErrKeyNotFound` 时显式置 `old = nil`（“要求键不存在”，避免非标准桩返回空切片被当成“已存在空值”），其余成功读取一律用原始字节当 `expectedOld`；`appendRequest` 对 `retentionDays <= 0` 回落默认 30 天，杜绝负 TTL。`fakeStore` 的形参与语义同步纠正并加 `var _ sdk.KVStore = (*fakeStore)(nil)` 编译期断言；由于接口无法区分两个相邻 `[]byte` 参数，另以真实 `storage.SQLite` 端到端用例兜底。台账写入失败不再被 `_ =` 吞掉：`handleRequest` 记 `slog.Warn("yenai request ledger write failed", plugin/stage/account)`，错误文本经 `sanitizedLedgerErr` 归一为受控分类（上下文取消/超时、存储不可用/已关闭、命令失败、TTL 非法或固定“写入失败”），**绝不含申请人的 QQ 号、群号、附言或 flag**；通知开关与 `sdk.Next`/`sdk.Stop` 语义保持不变。
- **可靠性治理第一批：白名单/申请台账损坏不覆盖与申请回执如实（2026-12-15）**：
  - **四态解码与损坏拒覆（P1-05）**：`yenai/store.go` 的写路径（`updateAllow` 与 `appendRequest`）以共享解码 helper 区分四类状态：① 键不存在（`sdk.ErrKeyNotFound`，`old = nil`，走 `SetNX/CompareAndSwap(nil, …)` 的缺失语义）；② 合法白名单对象 `{"users":[...],"groups":[...]}` 或合法台账数组 `[...]`；③ 空白、`null`、非法 JSON 或与目标类型不符的 JSON 形状；④ 其他任意损坏文本。后两类一律判定为记录损坏：`updateAllow` 返回固定脱敏错误 `errAllowRecordCorrupt = errors.New("白名单存储记录损坏，已拒绝覆盖")`（经 `handleAllowAdd`/`handleAllowRemove` 的 `"白名单更新失败：" + err.Error()` 自然衔接），`appendRequest` 返回固定脱敏错误 `errRequestLedgerCorrupt = errors.New("request ledger record corrupt")`；`sanitizedLedgerErr` 对 `errRequestLedgerCorrupt` 直接透传，不再归一为泛化 `errLedgerWriteFailed`。损坏状态下绝不调用 `CompareAndSwap`，KV 中原有损坏字节逐字节保持原样；错误与日志文案均不含申请人的 QQ 号、群号、附言、flag 或原始损坏串。只读展示入口 `readAllow` / `readRequests` 维持原有容错不崩溃行为（`null` 也安全返回空值）。
  - **申请通知三态如实回执（P2-09）**：`handleRequest` 以 `requestLedgerStatus` 记录台账实际结果——`ledgerStored`（`c.Store != nil` 且 `appendRequest` 成功）通知末尾为 `"\n已登记，可在 #椰奶申请 查看；本插件不提供同意/拒绝。"`；`ledgerWriteFailed`（`c.Store != nil` 且 `appendRequest` 返回任意错误，含损坏拒覆与 CAS 冲突耗尽）仍发送申请通知以免主人漏看，但末尾改为 `"\n登记失败（记录未保存，#椰奶申请 暂不可查）；本插件不提供同意/拒绝。"`；`ledgerUnavailable`（`c.Store == nil`）末尾为 `"\n未启用记录存储（#椰奶申请 暂不可查）；本插件不提供同意/拒绝。"`。三种状态均不误报「已登记」，通知正文绝不回显底层存储错误、`flag`、申请人 QQ 号或附言原文之外的内容；`cfg.NotifyEnabled && cfg.OnRequest` 开关与 `sdk.Next` / `sdk.Stop` 返回值契约保持不变。
- **撤回通知升级：群名 + 头像 + 管理撤回语义 + 发信人快照 + 好友去重（2026-12-15）**：
  - **群名查询与纯内存有界缓存**：`handleRecallNotice` 的群撤回新增群名称解析——仅当 `c.Query` 实现 `sdk.GroupInfoQuerier`（ADR 0031）时以 `1.5s` 超时调用 `GetGroupInfo`，结果经 `sanitizeRecallName`（控制字符丢弃、空白折叠、≤32 runes，与昵称清洗一致）清洗；`assistantPlugin` 内维护有界 FIFO 内存缓存（键 `"<account>:<groupID>"`，上限 256 条，正向 TTL 6h、负向 TTL 60s，时钟走 `p.now()`，`Stop()` 清空），**不写任何 KV 键、不增加 `StoreRecorder` 读写**；未实现扩展接口的查询面直接返回空且不污染负缓存；查询失败/超时/空名回落只显示群号，绝不阻塞撤回投递。好友撤回保持不调用 `GetGroupInfo` / `GetGroupMemberInfo` 的红线。
  - **撤回头像注入与强降级**：`AssistantOptions.RecallAvatar func(context.Context, RecallAvatarRequest) RecallAvatarImage`（`RecallAvatarRequest{AccountID, GroupID, UserID, Store}`；`GroupID > 0` 取群头像，否则取好友头像）是唯一头像接缝；零参 `NewAssistant()` 的该字段为 `nil`，保持单测与 `contractreplay` 100% 离线零外呼。新增 `yenai.assistant` 配置 `recall_avatar`（默认 `true`，紧跟 `recall_forward_masters` 之后）：为 `false` 时不回调。组合根 `cmd/Otonashi/main.go` 直接使用 `pluginkit.NewGroupAvatarFetcher` / `NewAvatarFetcher`（不依赖 `logier.illustration` 的 `avatar_enabled`，也不耦合 `plugins/logier`），把 `Timeout` 设为 `1.5s` 以规避 fetcher 默认 5s×2 次请求的 10s 阻塞，并复用其 512 项热缓存、24h 插件 KV 持久化、`avatar:group:v1:`/`avatar:qq:v1:` 命名空间隔离与 640→100px 降级。头像在收件人循环外**只解析一次**，仅接受非空且 ≤2 MiB 的 `image/jpeg`（`sdk.ImageJPEG`）或 `image/png`（`sdk.ImagePNG`）；通知头先尝试发送 `[头像图片, 元数据文本]`，若报错**立即重发纯文本 `[元数据文本]`**，只有纯文本也失败才算该收件人未送达，保证撤回通知绝不因头像失败而丢失。
  - **新版文案**：群撤回按 `operator > 0 && operator != victim` 区分——管理/他人撤回标题为 `【椰奶】群聊管理撤回`，字段 `撤回管理：<identity>` + `被撤回人：<identity>`；本人撤回为 `【椰奶】群聊撤回` + `撤回人：<identity>`；两者群字段统一为 `群聊：<群名>（<群号>）`，无群名时为 `群聊：<群号>`。好友撤回去掉重复的 `撤回人：` 行，只保留一行 `好友：<identity>`（罕见 `operator > 0 && operator != victim` 时追加 `操作者：<operator>`）；`群/好友` 其余字段（`账号：`、`时间：`）顺序不变。合并转发节点 `Name` 采用同一解析后的 `name`。
  - **发信人快照与暂存格式向后兼容**：`yenai.recall.stash` 改为写结构化 JSON `{"sender_name":"...","segments":[...]}`（`recallStashRecord`）：仅当 `Event.Sender.UserID == 0 || Event.Sender.UserID == Event.UserID` 时取 `Card > Nickname` 快照并经 `sanitizeRecallName`（≤32 runes）；带 `sender_name` 序列化超过 `maxRecallBytes`（64 KiB）而仅 `segments` 不超限时回退清空 `sender_name` 再写，仍超限不写。`readRecallStash` 按 `bytes.TrimSpace` 首字节分支：`'{'` 解 `recallStashRecord` 且必须 `Segments != nil`，`'['` 兼容旧版 `[]sdk.Segment` 数组（升级前后平滑过渡，既有契约用例的数组 seed 无需改写），其他或损坏返回未命中。名字解析顺序：群成员 `GetGroupMemberInfo(Card > Nickname)`（1.5s 超时）→ `stashedName` → 事件 `Sender`（仅 `Sender.UserID == target` 时 `Card > Nickname`）→ QQ 号；好友 `Sender`（同身份约束）→ `stashedName` → QQ 号。全部经 `sanitizeRecallName` 清洗。
  - **非目标**：`group_increase`、`group_decrease`、`group_ban`、`group_admin`、`friend_add`、`private_poke` 等非撤回通知文案本轮不改；不修改 `sdk.Querier` 与 `internal/app/app.go`。

### 4. 状态卡

- **入口与零冲突（2026-12-13）**：`yenai.state` 的规则正则改为 `(?i)^#(?:椰奶状态(?:\s*(pro))?|状态\s*(pro))\s*$`，覆盖 `#椰奶状态`、`#椰奶状态pro`、`#椰奶状态 pro`、`#状态pro`（大小写不敏感），**绝不匹配 `#状态` 或 `#统计`**，`builtin.system.status`（Priority 20）完全不受影响；仍要求 `accountID > 0`、`commandAllowed` 与 `isMaster(c) || isAssistantAllowed(ctx, c)`。
- **零 `internal/*` 导入的注入面**：保留零参 `NewState()`（宿主/运行态为空时优雅降级，只显示自身已知的 Go 运行时指标），新增 `NewStateWithOptions(StateOptions)`：`RuntimeStatus func(context.Context) StateRuntimeStatus`、`BackgroundImageWithOrigin`、`Now`、`Location`。`StateRuntimeStatus` 只含脱敏数值：运行时长、OneBot 连接与断连计数、运行插件数；CPU 型号/逻辑核/活跃核/占用率/每核占用/负载；内存总量/已用/空闲/RSS；Go 版本、OS/Arch、HeapAlloc/HeapSys/Goroutines/NumGC；分发 Delivered/Dropped/QueueDepth/Messages、渲染请求/失败/兜底、触发总数与失败总数、Top 5 插件触发分布（按插件 ID 打破并列）。**不含 hostname、路径、命令行、IP、token 或 PID。**
- **共享宿主采集（零重复）**：宿主采集器从 `internal/control` 下沉到 `internal/observability`（`HostSnapshot`/`HostSampler`/`NewHostSampler`/`Prime`/`Snapshot`），`internal/control` 用类型别名与 `Options.Host` 复用同一实例，`/api/host`、`/api/overview` 的 JSON 与单测不变。`internal/app` 在 `NewWith` 中创建一个采样器并同步 `Prime()`（**无常驻 goroutine**，与 `Control.Enabled` 无关），通过插件无关的 `ExtraPluginDeps.Status`（`observability.StatusSnapshot`）与 `ExtraPluginDeps.Host`（`observability.HostSnapshot`）注入；`internal/app` 不出现任何插件名或专用分支。
- **视觉（音无原创，零上游资源）**：`assets/state.html` 由 `//go:embed` 打入、`sync.OnceValue` 解析；纯内联 `<style>`、系统字体、无远程图片/脚本/字体、无内联 `style` 属性；数据全部经 `html/template` 转义，动态比例只走离散档位类名或受控整数 `%`，不把用户字符串塞进 `template.CSS`。支持 `HeroURI` + `{{.BackgroundCSS}}`，并由 `class="stage{{if .HeroURI}} has-hero{{end}}"` 区分两种底态（2026-12-14 起）：
  - **有插画（`.stage.has-hero`）走真正通透的音无雾白毛玻璃**：`.veil` 160° 白雾遮罩降到 `rgba(242,248,255,.20) → .10 → .22`，`.card` 为 `rgba(255,255,255,.44) → .32` 白玻璃并叠加 `backdrop-filter: blur(10px) saturate(1.18)`，内层 `.who`/`.cell`/`.kv div`/`.member`/`.empty`/`.core.c0` 统一降到 `rgba(255,255,255,.46..54)` 并以 `rgba(105,138,204,.24)` 冷蓝描边分层；`.core.c1..c5` 保持 `.72..88` 的蓝调渐层，`.core.c6..c10` 维持饱满深蓝紫底 + 白字。目标是插画的人物轮廓、发色与背景氛围在卡片中部清晰透出，而**不是**被多层白底漂白。
  - **无插画**：`.stage` 用柔和雾蓝渐变 `rgba(235,243,255,.98) → rgba(222,234,251,.96) → rgba(210,225,247,.98)`，`.card` 约 `.64/.52`、内格约 `.60/.66`，保持雾白通透且不偏暗发灰；`.hero` 与 `.veil` 在无图时因 `BackgroundCSS() == none` 不可见。
  - **通透化后的可读性守卫（与透明度同批落地）**：主标题与主数字加深为 `#101b36.. #14203d`；次级标签/说明/页脚由 `#5c6b8c`/`#64739a`/`#66759a` 统一加深到 `#344468.. #435478`（小标签 `font-weight: 500/600`）；直接铺在通透 `.card` 上的 `.title`/`.meta`/`.section > h2`/`.top-row`/`.foot` 加 `text-shadow: 0 1px 2px rgba(255,255,255,.65)`，防止插画深色发丝或衣褶穿过字下方时糊字。仍保持零内联 `style`、零外部 `url()`、进度与热力继续走 `lvN`/`cN` 离散类。
- **Pro 版信息分层（2026-12-14）**：`Go 运行时` 固定 6 格（2 列 × 3 行）：第 5 格在有 POSIX loadavg 时仍是 `负载`，**Windows 等无 loadavg 平台改显示 `进程常驻`（`ProcessRSSBytes`）**，不再出现无意义的 `负载 —`；`分发与渲染` 的第 4 格改为 `事件构成：消息 X · 其他 Y`（`其他 = Delivered - Messages`，`Delivered < Messages` 时取 0），**不再重复**顶部第 4 格已展示的 `断连 X · 连接 Y`（顶部该字段是标准版契约，保持不变）。CPU 型号先经 `formatCPUModel` 去掉 `(R)`/`(TM)`/`(C)` 与尾部 ` Processor`、压缩空白，再以 36 runes 截断，避免 `i9-13980HX` 这类关键尾号被切。
  - **标准版（`#椰奶状态`）**：登录号/昵称/在线状态与运行时长 + 4 格总览（CPU 占用与核数、内存已用/总量与 RSS、分发/消息计数、运行插件与 OneBot 断连计数）+ 当前会话与群前 8 成员快照（若有）。
  - **Pro 版（`#椰奶状态pro` / `#状态pro`）**：`PRO` 徽章 + ① 每逻辑核热力矩阵（无 per-core 数据则隐藏矩阵保留总占用）② 内存进度与 Go 运行时明细（6 格对称，Windows 用 `进程常驻` 取代空 loadavg）③ 分发/渲染/触发链路 + `事件构成：消息 X · 其他 Y` ④ Top 5 插件触发占比条 ⑤ 会话与群前 8 成员快照。
- **几何与兜底**：宽度 760、`DeviceScaleFactor: 2`、`WaitUntil: sdk.WaitDocumentStable`、`WaitSelector: "#ready"`；高度按真实 Chromium 760 px 实测推算：成员按 2 列网格排布，标准版 `428 + 36 × ⌈成员/2⌉`（无成员固定 469），Pro 版在此基础上加 271 基线、`47 × per-core 网格行数 + 31` 与 `24 × Top 插件行数 + 40`，统一加 12 px 余量并夹在 320–1500。模板缺失/解析失败/渲染失败/超时/超限/空图时，回发一条包含对应版本全部核心数值的纯文本，绝不发半张图。
- 成员快照最多展示 8 人，先按 QQ 升序；无群或查询失败时仍渲染账号/会话/时间。状态卡要求 `accountID > 0` 且主人或白名单可见，避免把群成员昵称暴露给任意用户。

### 4bis. 阶段三：原图回执、实用工具与通知细分（2026-12-14）

- **`#查看原图` 回执闭环**：`BackgroundImage` 增加 `Original []byte` / `OriginalMIME string`；组合根用 `picture.OriginalImage()` + `logier.IllustrationOriginalBytes` 归一化后同时注入卡片 URI 与原图。帮助卡与状态卡在 `c.Reply` 成功后调用 `pluginkit.StoreCardOrigin(ctx, c, <AssistantID|StateID>, messageID, original, mime, hero.URI != "")`，**无插画时也写空回执**（`Empty=true`），因此引用后得到 `OriginEmptyText`（“该卡片当时未加载背景插画”）而不是“记录已过期”。回执按插件命名空间隔离，帮助卡与状态卡互不覆盖。
- **共享链自 2026-12-14 起兼容省略 `#`**：`pluginkit.OriginPattern` 放宽为 `^\s*#?查看原图\s*$`，引用卡片后发 `查看原图` / `@机器人 查看原图` 也能取回原图；无引用或链尾未命中时对省略形式静默，避免误插嘴（ADR 0004 §3）。帮助卡与状态卡里展示的命令字样仍是 `#查看原图`，`#椰奶帮助` 的高度与行数不变。
- **同优先级禁用仲裁**：`yenai.assistant` 与 `yenai.state` 都是 Priority 4900，而 logier（37）、deer（36）、memes（38）、rconsole/miao（4500）已占用同一字面量，因此 `yenai.help.origin` / `yenai.state.origin` **不套 `p.claim`**，只用 `c != nil && accountID(c) > 0` 的薄包装调用 `pluginkit.HandleCardOriginCommand`；`enabled` 判据为“注入了 `BackgroundImageWithOrigin` 且本切片 `enabled`”，未注入 provider 的零参构造永远不回答。共享链负责让行、最后由链尾兜底一次，因此不会双回复。
- **`#取直链`**（`yenai.tool.image_link`）：只从当前或引用消息的 `image`/`file`/`video`/`record` 段取 `data["url"]`，或仅当 `data["file"]` 以 `http(s)://` 开头时采纳；`url.Parse` 后只允许 `http`/`https`、`Host` 非空、**无 `user:pass@` 凭据**、无控制字符/空格、长度 ≤ 16384，去重后最多 10 条。本地路径（`C:\…`、`/tmp/…`）与 `base64://` 一律丢弃且不回显。1 条直发文本，≥2 条优先合并转发、`ForwardSender` 不可用时降级为一条文本。
- **`#取face`**（`yenai.tool.face`）：从当前或引用消息提取 `face` 段，`id` 兼容 string/int/int64/float64/json.Number，拒绝负数与非数字，按 id 去重、最多 10 个；单个回 `[Text, Face, Text(ID)]`，多个优先合并转发、否则一条组合消息。
- **`#看头像` / `#取头像` / `#看群头像` / `#取群头像`**（`yenai.tool.avatar`，正则 `^#?(?:查?看|取)(群)?头像(?:\s*(\d+))?\s*$`）：`群` 模式取群号或当前群，私聊无群号时回固定提示；个人模式按“命令尾部 ID → `@` 段（`@全体成员` 明确拒绝）→ 引用消息发送者 → 当前用户”解析；`取` 只回 `https://q1.qlogo.cn/g?b=qq&nk=<id>&s=640` 或 `https://p.qlogo.cn/gh/<g>/<g>/640`；`看` 依次尝试 640 与 100，单次 5s、响应 ≤2 MiB、`image.DecodeConfig` 只接受 jpeg/png 且边长 16–4096，成功才用 `sdk.ImageJPEG`/`sdk.ImagePNG` 发送校验后的字节，失败回“头像获取失败，请稍后重试。”。下载走 `AssistantOptions.HTTPClient`（测试注入）或共享 `pluginkit.HTTPClient()`（已带 5 跳与跨域去凭据）。
- **通知细分**：新增 `on_admin_change`、`on_friend_change`、`on_private_poke`（均默认 true，受 `notify_enabled` 总开关约束）；`group_increase`/`group_decrease`/`group_ban` 区分 Bot 自身（`selfID > 0 && subject == selfID`）与普通成员；新增 `group_admin`（`set`/`unset`）、`friend_add`、以及 `notify + sub_type == "poke" && GroupID <= 0` 的好友私聊戳一戳（群戳一戳不播报，避免与 `logier.poke` 重复）。
- **归属路由修复**：Bot 自身变动与好友事件走 `announceOwnerOrNotifyGroup(..., forbidCurrentGroup=true)`：配置了 `notify_group` 且它不等于产生事件的那个群时发往该群，否则逐一私聊 `recallRecipients`（`recall_forward_masters` 或回落 `plugins.masters`）；至少 1 位成功才算 `sent`。全部失败时记脱敏告警（plugin/stage/account）并返回 `false`，外层返回 `sdk.Next`，绝不把“机器人被踢出群”发回那个群、也不把台账发给刚加的陌生好友。普通成员通知继续走既有 `announce`。

### 5. NSFW 默认关闭、双重门禁与网络策略

这是硬边界，不是建议：

1. **默认关闭**：`enabled` 默认 `false`；未显式开启时，所有 NSFW 规则返回 `sdk.Stop`，不回复、不发请求、不落到其它 NSFW 提供方。配置缺字段按关闭处理，没有“默认开”兜底。
2. **双重门禁**：必须同时满足 `enabled: true` 与（`allow_users` 命中用户、`allow_groups` 命中群，或 `IsMaster` 主人）。`IsOwner` 只是“当前 QQ 群的群主”，**不是** Bot 主人，不得作为 NSFW 或任何全局能力的放行依据（2026-12-13 修正）。没有 `Rule.Permission` 的宽口径兜底。
3. **只允许显式命令**：没有事件播报、定时任务、后台预取或自动推送路径；NSFW 插件不注册 Accept，也不注册 Task。
4. **凭据只写不读**：`api_token`、`pixiv_token`、`bika_username`、`bika_password` 全部 `Secret: true`；运行时只用于出站请求头，不写日志、不进回复、不进 `/status`、不进任何只读端点。控制面按既有 Schema 规则只显示掩码。
5. **网络策略**：`Proxy=nil`；自行解析域名并只拨号已校验的公网 IP；重定向最多 4 跳且逐跳 `validatePublicURL`；默认拒绝回环、私网、link-local、组播、未指定地址、CGNAT、文档/保留网段；每次响应通过 `httptrace.GotConn` 复核实际对端地址，任一跳不是公网地址即关闭响应并返回策略错误。
6. **响应上限**：JSON 2 MiB；图片 8 MiB、单边 4096、总像素 8 MiB、GIF 最多 120 帧；只接受 `image/jpeg|png|gif`，必须完整解码；非 2xx、HTML、截断图片、超限一律降级为文本提示。
7. **日志口径**：只记录 host 与原因，不记录完整 URL、路径、查询串或凭据。

上游 API 事实仅作为行为参考：Setu 使用 `POST https://api.lolicon.app/setu/v2`（`r18`/`num`/`tag`/`size`，响应 `data[].urls.original|regular`）；P 站与哔咔默认走 HibiAPI `https://hibiapi.dengfenglai.icu` 的 `/api/pixiv/*`、`/api/bika/*`，哔咔通过 `x-image-quality` 传画质。默认地址可由配置覆盖；真实公网响应结构与可用性尚未在本轮用 production 凭据验证。

### 6. 帮助与可发现性

- `#椰奶`、`#椰奶帮助`、`#椰奶 help` 共用 `yenai.help` 入口（正则允许 `#椰奶` 与 `帮助`/`help` 之间的空白，因此带空格的 `#椰奶 help` 可达；`#椰奶帮助 nsfw` 与 `#椰奶状态` 不会命中），只列本组命令，不复用 `logier.help` 或 `builtin.system`。`claim()` 的账号门槛与 `sdk.CommandArbiter` 三问保持不变；帮助只改变呈现，不改变其他命令、权限、配置键或 KV 键。
- 主帮助使用 `assets/help.html` + `help_card.go`：模板经 `//go:embed` 打入、`sync.OnceValue` 解析一次，读取/解析失败以 `slog.Error` 记录资产名与错误并保留文本兜底；所有动态文本由 `html/template` 自动转义；视觉直接使用公开 `pluginkit.PosterGlassCSS`，只补椰奶自己的行距与无图标布局，不复制 `logier.help` 私有模板、数据结构、缓存或任何上游 GPL 资源。
- 背景与 logier / rconsole 帮助卡**逐字同源**：`.backdrop` 是共享 160° 淡渐变 + `{{.BackgroundCSS}}`，插画来自 `cmd` 注入的共享 `logier.illustration` provider（`kind` 为 `yenai.assistant`）；`BackgroundCSS()` 在无 URI 时返回 `none`。因此无图时与其它帮助卡一样是**半透明渐变**，不再有椰奶专用的不透明深靛实底或自加径向光晕。`helpHero` 按 `account + group` 缓存 hero（30 分钟时间槽、最多 4 项、无新增常驻 goroutine），provider 为 nil / 返回空 URI / 出错时卡片照常渲染 `none`，插件自身不发任何网络请求。纯文本兜底仍由同一数据模型生成，与有无插画无关。
- 数据模型自 2026-12-14 起为“主动动作”“只读与成员”“白名单与状态”“实用工具”“扩展能力”五组、十五行（新增 `#取直链`、`#取face`、`#看头像 / #取群头像` 三行）；标题、副标题、三个真实统计（分组数、命令行数、当前场景）、使用说明、页脚和 `#ready` 锚点与文本兜底共用同一份模型。宽度 700 CSS px、DPR 2、`document_stable` + `#ready`、`OmitBackground`；高度按 `389 + 44 × 分组数 + 52 × 行数` 推导，当前为 1389 px（5 组 / 15 行，真实 Chromium 700×1389 单页无折行溢出）。`Usage` 第 2 条为“引用消息发 #撤回 可分级撤回；引用卡片发 #查看原图 取背景原图。”；帮助里不单列 `#撤回` 命令行，避免与 `builtin.system.recall` 的归属歧义。
- 成功时严格发送一条 inline PNG/JPEG 图片消息。`c.Render == nil`、模板缺失/解析/绑定失败、渲染失败/超时或空图时，严格发送一条由同一模型生成的完整纯文本；不追加 renderer 的 `Text`、错误、URL、本机路径或堆栈，不发图片后再补文本，也不发空回复。
- `#椰奶帮助 nsfw` 仍由 NSFW 切片单独注册，帮助规则不得匹配；默认关闭时该命令仍不可达，这是有意的“未开启即不可见”。`#椰奶状态` 仍由 `yenai.state` 与 `state.html` 独立处理，帮助规则不得抢占。
- 控制面插件目录通过 Descriptor 的 `ID`/`Description`/`Capabilities` 自动展示三个切片；`yenai.assistant` 新增 `render` 能力会显示在既有能力清单中，不需要改 `/api/system` 或前端。

## 后果

- 正向：椰奶的高频只读/通知能力进入音无，同时保持“零上游资源、零 SDK 破坏、零核心后端改动（入口装配除外）”；NSFW 默认不可达，网络与图片校验复用项目既有严格口径。
- **可读性实测（2026-12-13）**：真实无头 Chromium 输出 1400×2482 PNG（700 CSS px、DPR 2），分别以 alpha 合成到纯白 `#FFFFFF` 与浅灰 `#EDEDED`。背景取值方法：同一模板再渲染一次，仅把所有文字设为 `color:transparent`、去掉 `text-shadow`，在正常图文字字形像素的同一坐标读取背景，再按 WCAG 相对亮度计算；文字颜色取模板声明值。无图变体：标题 26px `#F6F7FF` 4.05 / 4.48，13px 命令 `#F3E9FF` 2.96 / 3.33，12px 说明 `#DCE1F5` 2.36 / 2.65，11px 计数 `#BFCAF2` 1.45 / 1.65。rconsole 无图帮助卡同项为标题 4.03 / 4.48、说明 2.43 / 2.73，数值基本一致，说明这是共享 `PosterGlassCSS` 半透明叠层在白底上的既有特性，不是椰奶新增的不透明底被移除后才出现的问题。有图变体：整体中位数更高（12px 说明 4.68，13px 命令 6.26），但插画亮部（本次夹具的白色横带与浅色圆形）局部最低约 1.0–1.7。
- **结论与建议**：以 4.5:1 为目标，两种变体都不能保证全部元素达标；按用户要求**没有**为此加回椰奶专用不透明深靛底（那会重新分叉）。若要统一改善，应在共享组件层另立 ADR 0004 范围的变更：提高行/说明 scrim 不透明度、统一加深文字阴影，或给插画加固定压暗层；不在单卡模板里做局部补救。
- **渲染耗时（2026-12-13）**：同一已运行 go-render 进程、预热后各 3 次 HTTP 往返，`#椰奶帮助` 700×1241（当时的十三行几何；2026-12-13 下线 `#椰奶撤回` 后为 1189）、DPR 2、`document_stable`，无图中位 0.954s，有图中位 0.687s。上一版交接记录约 2.8s；本轮口径是已运行服务的单卡 HTTP 渲染，不含进程冷启动，因此只能说明当前绝对耗时低于 1s，不能直接当作同一口径的降幅。
- 撤回默认零行为：未显式开启 `recall_forward_group` / `recall_forward_private` 时，消息暂存零写入、撤回通知零发送；旧 `on_recall` 不再生效，属于破坏性配置语义变更。
- 撤回隐私边界：暂存内容只进入插件 KV 与有效收件人的私聊，不写日志、不写回复、不进入 `/status` 或控制面；撤回事件不回落原群/原私聊。降级文本为“消息段类型 + 最多 300 runes 的截断摘要”（含 `[图片]`/`@` 等混排线索），摘要同样只发收件人私聊。
- **引用撤回分级（2026-12-13）**：非主人也能用引用式 `#撤回`：群管/群主可撤他人消息，群友可撤机器人消息（可用 `quoted_recall_member_bot` 关掉），私聊只能撤机器人自己的消息；主人路径完全不变（仍由 `builtin.system.recall` 双删）。发送人与群作用域一律经 `GetMessage` 核验，查询不可用时静默——这也是 `b1/yenai/recall/ordinary-member-silent` 在没有查询桩时仍保持 `silent` 的原因。
- **好友撤回形态改变（2026-12-13）**：普通展示段改为直发还原内容，只有特殊段走合并转发，与上游 `apps/events/recall.js` 的实际用法一致；代价是主人私聊会多一条消息，图片失效时仍要靠摘要降级兜底。
- **已下线：`#椰奶撤回 <消息ID> [群号]`（2026-12-13）**。下线原因：
  1. 上游 `apps/assistant.js` 只有引用式 `^#?撤回$`（按被引用消息的发送者分级），**不存在**手输消息 ID 的撤回命令，本命令属于无上游依据的自造入口。
  2. 第二个参数（群号）被正则捕获却从未使用，帮助文本也照抄了 `[群号]`，帮助与实现不一致。
  3. 没有作用域校验：`delete_msg` 只带 `message_id`，A 群可以撤回 B 群的消息。
  4. 权限过粗：`isAllowed` 对白名单群整体放行，等于把任意消息 ID 的撤回权发给该群所有人。
  5. 失败静默且零测试覆盖（`fakeSender.deleted` 从未被断言，没有用例调用 `handleRecall`）。

  下线后**不新增手输命令**：引用式 `#撤回` 改由两条正交路径承担——主人走 `builtin.system.recall`（仅主人、先删目标再删指令），非主人走 `yenai.recall.quoted`（2026-12-13 起分级，见 §3）；两者按 `Permissions.IsMaster` 分工，yenai 第一行排除主人，绝不双删。帮助卡删掉该行后为四组十二行、高度 1189 px，`Usage` 改为“引用消息发 #撤回 可分级撤回”。
- 负向/边界：V1 不具备真正的申请审批与群管写操作；申请登记依赖插件事件先到达，Bot 离线期间的申请不会补录；`#椰奶申请` 不展示 `flag`，因此不能作为审批凭据；状态卡成员快照只取前 8 人；NSFW 依赖第三方聚合 API，真实可用性受上游服务与凭据影响。
- 许可证：上游 GPL-3.0 与“仅供内部交流/非盈利、素材来自网络”的声明仍然约束上游；本轮撤回行为只做只读参考与原创 Go 实现，没有复制任何上游代码或资源，但音无自身许可证未决，公开前必须处理。**勘误（2026-12-14）**：仓库根已新增 MIT `LICENSE`，“音无自身许可证未决”不再成立；上游 GPL-3.0 与上游声明仍继续约束上游，纯 Go 重写不复制上游代码/资源的边界与第三方归属核查见 `README.md`「第三方与许可证」。
- 命名：分组名 `yenai` 是规格建议值，尚未经用户最终确认；若改名，必须同步 Descriptor 前缀、配置键、文档与测试，不能只改目录。
- 测试：包内测试使用 fake ConfigView/KVStore/Sender/Querier/Renderer/Arbiter/Router，不触网；`-race` 覆盖 CAS 与并发路径。帮助卡另有独立契约测试：Descriptor 含 `render`、`#椰奶`/`#椰奶帮助`/`#椰奶 help` 同一入口、成功恰好一条 inline 图片、无 renderer/模板失败/空图/失败文本时恰好一条完整文本且不泄露内部错误、动态文本转义、四组十二行与 1189 px、账号与仲裁门禁、NSFW 帮助与状态卡不被抢占；共享背景接入后新增：模板必须包含共享 160° 渐变与 `{{.BackgroundCSS}}` 且不含 `#181d38`/`#202747`/`#292143`/`radial-gradient`，`BackgroundCSS()` 在空 URI 时为 `none`、有图时为 `url("data:…")`，provider 为 nil / 返回空时照常出卡，provider 入参携带正确的 `AccountID`/`GroupID`/`UserID`/`Store`，同 `account + group` 的第二次命中不再调用 provider；`internal/app` 另有注入点单测覆盖内置装配（provider 非 nil）与 `DisableBuiltinPlugins`（nil，不 panic）。`help_capture_test.go` 仅在显式环境变量下导出真实 handler 的渲染请求，并可通过 `YENAI_HELP_CAPTURE_HERO_FILE` 额外导出一张有插图变体。全量 `plugins/memes` 测试若受现网 18080 服务干扰，应单独隔离后复跑，不能把环境干扰记成代码失败。

## 备选方案

1. **直接移植上游 JS/资源**：拒绝。GPL-3.0 与“零上游资源”硬约束冲突，且会把 Node 运行时带回 Go 核心。
2. **把功能塞进 `plugins/logier`**：拒绝。logier 是既有表情/运势/帮助域，混入椰奶会破坏领域边界与既有命令字面量。
3. **改 `internal/app` 默认插件表**：拒绝。那会把领域插件耦合进核心组合根，违背 ADR 0010 的“内置业务插件默认装配”边界；改用 `cmd` 的 `ExtraPlugins` / 通用 `ExtraPluginsWithDeps` 是最小装配面（后者只提供共享服务，不含任何插件专用逻辑）。
4. **NSFW 默认开启或只做配置开关**：拒绝。规格要求默认关闭 + 双重门禁，任何“缺字段按开启”都会造成不可接受的暴露。
5. **用 `Rule.Permission` 替代显式白名单**：拒绝。`Rule.Permission` 是调度层粗粒度权限，无法表达“这个群允许、那个用户不允许”的 NSFW 粒度；本实现用显式 `allow_users`/`allow_groups` 并保留主人/所有者兜底。
