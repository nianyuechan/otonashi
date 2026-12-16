# Node → Go 功能兼容矩阵（Q8）

- 生成日期：2026-11-15
- 仓库 HEAD：初扫基线 `cbe21c4`，并在 Q5（存储分层与内存 fake）、Q6（配置 schema 与三态测试）落地后复核校准行号。
- 覆盖模块：`Otonashi`、`go-render`、`bench`
- 对比口径：以既有蓝图/计划文档描述的 Node 原版（TRSS-Yunzai）能力为基准，逐项核对 Go 侧落地情况。Node 核心整体未在本仓库完成源码级差分；仓内 `logier-plugin` 的 `Jrys.js`、`Sign.js`、`marry.js`、`SuanGua.js`、`Tarot.js`、`EmojiHub.js` 与相关数据已于 2026-11-16 找到并只读逐项对照，见 `docs/logier-source-comparison-2026-11-16.md`。命令一致不代表完整行为对等；剩余 app 清单见 `docs/logier-migration-inventory-2026-11-16.md`。

## 状态取值定义

| 状态 | 含义 |
|---|---|
| 已实现 | 代码存在于仓库；不代表已有自动化测试验证 |
| 已测试 | 存在对应自动化测试（`*_test.go`）；代码位置与测试位置均给出 |
| 未实现 | 在 Go 侧未找到对应实现 |
| 不适用 | 该概念属于 Node 原版特有形态，Go 架构下无对应物，或为纯文档/样例 |

> 说明：「已实现」不等于「已验证」。凡标「已测试」的项，测试位置给出测试文件与函数所在行；查不到测试证据的，测试位置写「未验证/未找到证据」。
> 行号定位以 Q5/Q6 收口后的代码快照为准；后续迭代若引起行号漂移，定位以「文件 + 符号名」为准。

---

## 1. 命令

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| 规则注册（`Router.Rule`） | 已测试 | `Otonashi/internal/plugin/manager.go:305`（`pluginRouter.Rule`） | `Otonashi/internal/plugin/manager_test.go:68` `TestManagerDispatchesByPriorityAndRuleResult` | 进程内 Go 插件规则注册 |
| 正则文本匹配（仅拼接 text 段） | 已测试 | `Otonashi/internal/plugin/manager.go:347-361`（`matchesPattern`） | `Otonashi/internal/plugin/manager_test.go:68` | 非 text 段不参与正则匹配 |
| 规则事件限定（`post_type` / `post_type.message_type`） | 已测试 | `Otonashi/internal/plugin/manager.go:337-345`（`matchesEvent`） | `Otonashi/internal/plugin/manager_test.go:68` | 支持 `notice_type`/`request_type`/`meta_event_type` 粒度订阅（见 §2），尚无真实账号的端到端事件往返 |
| 规则优先级稳定排序（数值小先执行，同优先级按注册顺序） | 已测试 | `Otonashi/internal/plugin/manager.go:170`（`sortPlugins`） | `Otonashi/internal/plugin/manager_test.go:68` | 与蓝图 §4.2-1 对齐 |
| 规则返回 `Stop`/`Next` 短路语义 | 已测试 | `Otonashi/internal/plugin/dispatch.go:127-129` | `Otonashi/internal/plugin/manager_test.go:68` | `Next` 仅对应 JS `return false`；普通规则 `Stop` 只停止当前插件剩余规则，与旧 JS 全事件短路的差异待兼容阶段处理（`docs/plan.md:119`） |
| 内置 `#note` 记事命令（set/get/delete） | 已测试 | `Otonashi/plugins/builtin/note.go:15-74` | `Otonashi/internal/app/storage_test.go:210` `TestNoteSurvivesApplicationRestartThroughOneBot`；`:235` `TestNoteStorageFailureRepliesUnavailable` | 按账号/会话/用户作用域 |
| 内置 `#render` 渲染命令（主人权限） | 已测试 | `Otonashi/plugins/builtin/debug_plugin.go`（`handleRender`，纯 SDK + `sdk.RenderHTMLTemplate`）；适配器往返夹具 `Otonashi/internal/adapter/onebotv11/debug_handler_test.go` | `Otonashi/plugins/builtin/debug_plugin_test.go` `TestDebugPluginRenderUsesEscapedTemplateAndStableWait`、`TestDebugPluginRenderFailureUsesFallbackText`；`Otonashi/internal/adapter/onebotv11/client_test.go` `TestOfflineRenderImageRoundTrip` | 720×480 `document_stable`，模板数据经 `html/template` 自动转义；仅纯 SDK 能力门控 |
| 内置 `#session` 一次性会话命令（30 秒） | 已测试 | `Otonashi/plugins/builtin/debug_plugin.go`（`handleSession`） | `Otonashi/plugins/builtin/debug_plugin_test.go` `TestDebugPluginSessionContinuation`；`Otonashi/internal/app/app_test.go:88` `TestSessionConversationAndShutdownThroughOneBot` | 超时硬编码 30s |
| 内置 catch-all 固定文本回复 | 已测试 | `Otonashi/plugins/builtin/debug_plugin.go`（`handleMessage`） | `Otonashi/plugins/builtin/debug_plugin_test.go` `TestDebugPluginDescriptorAndFixedReply`；`Otonashi/internal/adapter/onebotv11/client_test.go` `TestOfflineMessageRoundTrip` | 调试插件默认关闭（`config.example.yaml:22-25`）；生产插件零 `internal/*` import |
| bench 基准规则集（`#ping`/`#help`/`#bench n` + 28 条扫描规则） | 已测试 | `Otonashi/plugins/bench/bench.go:52-86` | `Otonashi/plugins/bench/bench_test.go:39` `TestRegisterMatchesOldPluginRuleSet`；`:82` `TestEchoHandlerRepliesWithSequence` | 规则集与 `bench/old-plugin/index.js` 逐条对齐 |
| OneBot 出站 `send_msg` 动作（私聊/群聊） | 已测试 | `Otonashi/internal/adapter/onebotv11/client.go:309-343`（`SendMessage`）；统一请求生命周期见 `:355-403`（`call`：echo 配对、超时清理、`*APIError` 分类） | `Otonashi/internal/adapter/onebotv11/client_test.go:276` `TestOfflineMessageRoundTrip`；`:390` `TestSendMessageDecodesEchoResponseAndRetcode` | 适配器封装的两个出站动作之一（另一个是 `delete_msg`） |
| OneBot 撤回动作 `delete_msg` | 已测试 | `client.go:305-307`（`deleteMessageParams`）、`:345-353`（`DeleteMessage`） | `client_test.go:425` `TestDeleteMessageDecodesEchoAndRetcode`（成功 + 非零 retcode 分类 + 非正 id 本地拒绝）；`:460` `TestDeleteMessageTimeoutCleansPendingEcho` | 非正 `message_id` 不发请求；复用 `call` 的 echo/retcode/超时清理 |
| PNG 图片消息段（`base64://` 内联） | 已测试 | `Otonashi/internal/message/message.go:43-50`（`ImagePNG`）；发送上限 `Otonashi/pkg/plugin/sdk/render.go`（`MaxRenderImageBytes`）与 `Otonashi/internal/plugin` 的 `scopedRenderer` | `Otonashi/internal/message/message_test.go:9` `TestImagePNGUsesOneBotBase64File`；`Otonashi/internal/adapter/onebotv11/client_test.go` `TestOfflineRenderImageRoundTrip`；`Otonashi/internal/plugin/render_test.go` `TestScopedRendererRejectsOversizedImages` | 8 MiB 发送上限由 SDK 与核心门面共同执行 |
| 文本消息段构造器 | 已实现 | `Otonashi/internal/message/message.go:16-18`（`Text`） | 未找到独立文本段构造测试（文本段在 `client_test.go` 回复断言中间接覆盖） | — |
| 专用动作 `send_private_msg` / `send_group_msg` | 未实现 | 未找到；适配器仅封装 `send_msg`（`client.go:309`） | 不适用 | `cmd/handshake/main.go:141` 直接调用 `send_private_msg` 属离线诊断工具，非核心运行时动作 API |
| 只读查询动作（`get_login_info`/`get_msg`/`get_group_member_info`）与可选群成员列表（`get_group_member_list`） | 已测试 | `Otonashi/internal/adapter/onebotv11/query.go`（`GetLoginInfo`/`GetMessage`/`GetGroupMemberInfo`/`GetGroupMemberList`，全部复用 `call`）；SDK 契约 `Otonashi/pkg/plugin/sdk/query.go`（`Querier` + 可选 `GroupMemberLister`）；代次/能力门控 `Otonashi/internal/plugin/manager.go`（`scopedQuerier`） | `Otonashi/internal/adapter/onebotv11/query_test.go`（四动作解码 + 非正 ID 本地拒绝）；`query_list_test.go`（空数组/null/缺失/非数组/字段类型/协议错误/取消）；`Otonashi/internal/plugin/querier_test.go`（能力/后端/代次门控 + 消息段深拷贝 + 可选列表兼容/切片隔离/TaskContext）；`Otonashi/pkg/plugin/sdk/stability_test.go` | 非正 ID 不发线上请求；查询要求 `messages` 能力；未注入后端或后端不支持可选列表时返回 `sdk.ErrQueryUnavailable`；只实现原三方法的 fake 仍兼容；空数组合法；仅离线 fake 往返，无真实账号端到端 |
| 其他未列出的 OneBot 动作 | 未实现 | 核心运行时未封装；`send_private_msg` 仅见诊断工具 `cmd/handshake/main.go:141` | 不适用 | — |
| 群聊 CD / 文本去重 | 未实现 | 代码未找到 | 不适用 | `docs/plan.md:58`：旧版群路径有 groupCD/文本去重，Go 版未实现 |
| 命令别名 / 帮助菜单体系（Node 原版插件命令注册框架） | 未实现 | 未找到 | 不适用 | Go 侧仅进程内正则规则，无命令元数据/别名/菜单框架 |
| 磁盘插件命令发现 / JS 命令兼容 | 未实现 | 未找到 | 不适用 | 见 §5 |
| 常用消息段构造器（at / at_all / reply / face） | 已测试 | `Otonashi/internal/message/message.go:22-40`（`At`/`AtAll`/`Reply`/`Face`）；SDK 对称副本 `Otonashi/pkg/plugin/sdk/segment.go:7-25` | `Otonashi/internal/message/message_test.go:35` `TestSegmentConstructorsEncodeOneBotV11`；`Otonashi/pkg/plugin/sdk/segment_test.go:12` `TestSegmentConstructorsMatchCoreEncoding` | `qq`/`id` 均编成字符串；`record`/`video`/`forward` 等段仍由插件手工拼 `Data` |

---

## 2. 事件

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| 事件解码（`post_type` 必需；message 数组段校验） | 已测试 | `Otonashi/internal/adapter/onebotv11/event.go:33-76`（`DecodeEvent`） | `Otonashi/internal/adapter/onebotv11/event_test.go:5` `TestDecodeEventCategories`；`:47` `TestDecodeEventRejectsNonArrayMessage`；`:54` `TestDecodeEventRejectsEmptyArrayMessage`；`:65` `TestDecodeEventRequiresPostType` | — |
| 私聊/群聊消息与 sender 字段解码 | 已测试 | `Otonashi/internal/adapter/onebotv11/event.go:42-61`；`Otonashi/internal/event/event.go:35-42` | `event_test.go:73` `TestDecodeEventSenderFields` | sender 字段带 snake_case 标签 |
| notice 事件字段解码（`notice_type`/`target_id`/`operator_id`） | 已测试 | `Otonashi/internal/adapter/onebotv11/event.go:22,52-53,55-56` | `event_test.go:11,30-33`（notice 子断言，`TestDecodeEventCategories` 内） | `operator_id` 已断言；规则订阅见下 |
| request 事件字段解码（`request_type`/`flag`/`comment`） | 已测试 | `Otonashi/internal/adapter/onebotv11/event.go:23,57-58` | `event_test.go:12,34-37`（request 子断言） | `flag`/`comment` 已断言；规则订阅见下 |
| meta/心跳事件解码（`meta_event_type`/`interval`/`status`） | 已测试 | `Otonashi/internal/adapter/onebotv11/event.go:24,54,59-60` | `event_test.go:13,38-41`（heartbeat 子断言） | — |
| 未知协议字段保留（扩展字段透传） | 未实现 | `Otonashi/internal/adapter/onebotv11/event.go:11-31`（`wireEvent` 仅声明已知字段；无原始扩展 map，仅 `Status` 开放） | `event_test.go:10`（断言 `unknown_field` 被忽略） | 未声明的字段解码后丢弃，不保留 |
| notice/request/meta 事件向插件规则/accept 分发订阅 | 已测试 | `Otonashi/internal/plugin/manager.go:337-374`（`matchesEvent`/`eventSubKind`：按 `notice_type`/`request_type`/`meta_event_type` 匹配 `<post_type>.<sub_kind>`，可选第三段 `sub_type`）；`manager.go:376-396`（`matchesPattern` 仅对 message 生效）；`internal/plugin/dispatch.go:59`（会话阶段仍只处理 message） | `internal/plugin/event_route_test.go` `TestManagerRoutesNonMessageEventsBySubKind`、`TestDescriptorAndAcceptHonorNonMessageEvents`、`TestPatternRulesDoNotMatchNonMessageEvents`、`TestSessionIsNotConsumedByNonMessageEvents` | 描述符 `Events` 同步按子类型过滤；无真实账号端到端往返 |
| 心跳 ping 循环 | 已实现 | `Otonashi/internal/adapter/onebotv11/client.go:203-220`（`pingLoop`） | 未验证/未找到独立 ping 循环测试 | 断线重连测试中间接覆盖连接存活 |
| 断线检测与指数退避重连（封顶） | 已测试 | `Otonashi/internal/adapter/onebotv11/client.go:107-161`（`Run`/`nextBackoff`） | `client_test.go:444` `TestAbruptDisconnectCleansPendingAndReconnects`；`:509` `TestNextBackoffIsExponentialAndCapped` | — |
| Bearer 握手鉴权 | 已测试 | `Otonashi/internal/adapter/onebotv11/client.go:126-129` | `client_test.go:494` `TestHandshakeRejectsWrongBearer`；`snowluma_integration_test.go:31` `TestSnowLumaHandshake` | 真实 SnowLuma 握手有联调记录 |
| echo/retcode/`message_id` 配对与 pending 清理 | 已测试 | `Otonashi/internal/adapter/onebotv11/client.go:251-263`（`handleFrame`）、`:280-303`（`completeResponse`）、`:355-403`（`call` 统一请求生命周期，`send_msg`/`delete_msg` 共用） | `client_test.go:390` `TestSendMessageDecodesEchoResponseAndRetcode`；`:425` `TestDeleteMessageDecodesEchoAndRetcode`；`:478` `TestRequestTimeoutCleansPendingEcho`；`:586` `TestDisconnectDoesNotCancelInFlightEvent` | — |
| 事件并发分发（分区保序 + 全局上限） | 已测试 | `Otonashi/internal/dispatch/dispatcher.go:35`（`orderKeyFor`）、`:122`（`NewWithOptions`）、`:148`（`Dispatch`）、`:217-267`（`worker`/`release`：固定上限 worker 池，同一分区独占串行） | `Otonashi/internal/dispatch/dispatcher_test.go:23` `TestDispatchBoundsConcurrency`；`:253` `TestDispatchEnforcesQueueQuotaAcrossPartitions`（200 个不同分区不绕过 `queue_size`，goroutine 增量有界）；`:316` `TestDispatchCanceledWaitingEventReleasesQueueQuota` | 上限取自 `dispatch.max_concurrent`（1–4096，默认 256），同时约束 worker goroutine 总数；worker 在调度队列为空时退出，不常驻 |
| 同会话保序 / 分区队列 | 已测试 | `dispatcher.go:24-52`（`orderKey` 按 `(SelfID, group/user/system, id/PostType)` 划分）、`:70-81`（`partition` 三态：就绪/执行中/空闲）、`:217-267`（同分区 FIFO、不同分区并行、排空后删除分区） | `dispatcher_test.go:64` `TestDispatchPreservesOrderWithinPartition`；`:99` `TestDispatchRunsDifferentPartitionsInParallel` | 同群/同私聊用户严格按投递顺序执行；不同分区互不阻塞 |
| 过载队列 / 明确丢弃策略与过载指标 | 已测试 | `dispatcher.go:148-195`（`Dispatch` 队列满立即拒绝、`reserveQueueSlot` 严格配额、`DroppedCount`/`DeliveredCount`/`QueueDepth`、每秒最多一条结构化告警且不含正文） | `dispatcher_test.go:132` `TestDispatchRejectsOverloadWithoutBlocking`；`:185` `TestDispatchRecoversHandlerPanicAndKeepsPartitionAlive`；`:210` `TestWaitContextBoundsDrain` | 队列容量 `dispatch.queue_size`（1–1048576，默认 1024）；`QueueDepth` 精确等于"已入队但尚未取得执行槽位"的事件数，任何分区数量都不越过该上限；关闭时 `Wait`/`WaitContext` 有界排空 |
| 多账号事件路由与账号管理 | 未实现 | 单 `conn` 字段（`client.go:44`），无账号表 | 不适用 | `docs/plan.md:39,46` |

---

## 3. 权限

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| 规则级 `all`/`master`/`owner`/`admin` | 已测试 | `Otonashi/pkg/plugin/sdk/permissions.go:8-13`；判断逻辑 `internal/plugin/permissions.go:8`（`policyState.permissions`）、`:22`（`permissionDenial`） | `Otonashi/internal/plugin/permissions_test.go:12` `TestRulePermissionsFollowLegacyRolesAndStopOnDenial` | 角色来自事件 sender，不可由消息文本伪造 |
| master 绕过规则权限；主人按机器人账号隔离 | 已测试 | `internal/plugin/permissions.go:10-11,23-25` | `permissions_test.go:87` `TestRoleContextDoesNotTrustPrivateOrMismatchedSender`；`manager_test.go:237` `TestManagerPolicyFiltersSubjectsAndProvidesRuntime` | — |
| 群主同时视为管理员；未知角色不提升 | 已测试 | `internal/plugin/permissions.go:13-15` | `permissions_test.go:12`；`:87` | — |
| 私聊 `owner`/`admin` 不套用群角色限制 | 已测试 | `internal/plugin/permissions.go:29-30` | `permissions_test.go:12` | 沿用旧核心私聊行为（`docs/plan.md:112`） |
| 拒绝文案 + 拒绝后结束事件 | 已测试 | `Otonashi/internal/plugin/dispatch.go:112-117,133-135` | `permissions_test.go:12` | 拒绝后当前事件不再继续 |
| 主体黑白名单（用户/群） | 已测试 | `Otonashi/pkg/plugin/sdk/sdk.go:25-34`（`Policy`）；执行于 `internal/plugin/manager.go` 策略快照 | `manager_test.go:237` `TestManagerPolicyFiltersSubjectsAndProvidesRuntime` | 空名单=不限制；deny 优先 |
| 能力白名单（`messages`/`render`/`storage`） | 已测试 | `Otonashi/pkg/plugin/sdk/sdk.go:15-21` | `manager_test.go:223` `TestManagerPolicyRejectsUndeclaredCapability`；`:317` `TestManagerGatesStoreOnStorageCapability` | — |
| 全局/规则级冷却，按插件/规则/用户/群隔离 | 已测试 | `Otonashi/internal/plugin/manager.go:254`（`takeCooldown`） | `manager_test.go:273` `TestManagerCooldownIsPerSubject`；`:349` `TestManagerCooldownSweepsExpiredEntries` | 规则级冷却覆盖全局 |
| 上下文权限不可被前序插件篡改 | 已测试 | `Otonashi/internal/plugin/dispatch.go:46,162`（每次事件重建 `Permissions`） | `permissions_test.go:115` `TestPermissionChecksCannotBeChangedByEarlierPluginContext` | — |
| 运行时策略快照不可变 | 已测试 | `Otonashi/internal/plugin/manager.go:107-133`（`Register`/`prepare` 构造策略快照） | `permissions_test.go:100` `TestInvalidPermissionRejectedAndPolicyCannotBeMutatedAfterCreation` | — |
| 出站动作二次鉴权 / 危险操作显式确认 | 未实现 | 未找到 | 不适用 | 蓝图 §2 LLM 工具调用的显式确认未落地 |
| 渲染服务 HTTP 鉴权 | 已测试 | `go-render/internal/httpapi/auth.go:17-52`（`authorized`/`requireAuth`，常量时间比较）；`cmd/renderer/config.go`（`-auth-token`/`OTONASHI_RENDER_AUTH_TOKEN`） | `go-render/internal/httpapi/auth_test.go:19` `TestAuthorizedBearerToken`、`:59` `TestRenderRequiresBearerToken`、`:96` `TestHealthzStaysPublicWhenAuthEnabled` | 默认空 token 不鉴权；`/healthz`、`/metrics` 免鉴权 |

---

## 4. 会话

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| 一次性 continuation 注册（`Session.Set`/`Clear`） | 已测试 | `Otonashi/pkg/plugin/sdk/sdk.go:124-127`；实现 `Otonashi/internal/plugin/session.go:48`（`Set`）、`:75`（`Clear`） | `Otonashi/internal/plugin/session_test.go:18` `TestSessionContinuationRunsOnceBeforeRules` | — |
| 会话键隔离（插件/账号/用户/群/消息类型） | 已测试 | `Otonashi/internal/plugin/session.go:11-17,41-46` | `session_test.go:56` `TestSessionScopesDoNotConsumeOtherConversations` | — |
| 一次消费 / 替换 / 清除 / 到期回收 | 已测试 | `Otonashi/internal/plugin/session.go`（`set`/`Clear`/定时器回收） | `session_test.go:82` `TestSessionReplaceClearAndExpire`；`:125` `TestSessionTimerReclaimsIdleEntries` | — |
| 会话先于 accept/规则执行；`Stop` 仅跳过本插件 | 已测试 | `Otonashi/internal/plugin/dispatch.go:59-73` | `Otonashi/internal/plugin/accept_test.go:128` `TestSessionsRunBeforeAcceptsAndSkipOnlyTheirOwnPlugin` | 其他插件仍收到事件 |
| 并发消息同一键仅消费一次 | 已测试 | `Otonashi/internal/plugin/session.go`（单次 take） | `session_test.go:151` `TestSessionConcurrentMessagesConsumeOnlyOnce` | — |
| 会话持久化（重启后保留） | 未实现 | `Otonashi/internal/plugin/session.go:25-30`（`sessionStore` 纯内存） | 不适用 | `docs/plan.md:119`：当前会话仅保存在内存 |
| 全局会话默认超时（蓝图 120s）与超时文案配置 | 未实现 | 超时由插件 `Set` 时传入（`debug_plugin.go` 的 `handleSession` 硬编码 30s）；无全局默认/配置项 | 不适用 | 蓝图 §4.2-6：默认 120 秒及超时文案按各插件现状配置，尚未落地 |
| 跨插件会话共享 / 全局会话 | 未实现 | 会话键含 `pluginID`（`session.go:11-17`） | 不适用 | 架构上按插件隔离 |

---

## 5. 插件

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| 生命周期接口（`Descriptor`/`Register`/`Start`/`Stop`） | 已测试 | `Otonashi/pkg/plugin/sdk/sdk.go:46-51` | `Otonashi/internal/plugin/lifecycle_test.go:212` `TestFailedStartDoesNotLaunchTasks`；`manager_test.go:146` `TestManagerStartRollsBackOnFailure` | — |
| 注册、优先级排序、启动回滚、逆序停止 | 已测试 | `Otonashi/internal/plugin/manager.go:107,170`；`lifecycle.go:49,193` | `manager_test.go:146`；`lifecycle_test.go:235` `TestConcurrentStopRunsHooksOnce` | — |
| 插件错误隔离（单个插件失败/panic 不影响其他插件） | 已测试 | `Otonashi/internal/plugin/dispatch.go:184-191`（`callHandler` recover） | `manager_test.go:110` `TestManagerPluginFailureDoesNotStopOtherPlugins`；`lifecycle_test.go:342` `TestHandlerPanicDoesNotStopLaterPlugins` | — |
| Accept 三态决策（NextPlugin/Break/Return） | 已测试 | `Otonashi/pkg/plugin/sdk/permissions.go:24-30`；分发 `dispatch.go:74-95` | `Otonashi/internal/plugin/accept_test.go:17` `TestAcceptDecisionsRunBeforeRulesInPriorityOrder`；`:61` `TestAcceptFailureIsIsolated` | — |
| QQ JSON 分享卡片 URL 提取与网页切片仲裁 | 已测试 | `Otonashi/pkg/plugin/pluginkit/card_url.go`（`ExtractJSONCardURLs`/`ExtractCardURLsFromData`）；`Otonashi/plugins/rconsole/parse.go`、`xiaohongshu.go`；`Otonashi/plugins/webpage/github.go`、`auto.go`（`Accept`） | `pkg/plugin/pluginkit/card_url_test.go`；`plugins/webpage/github_test.go` `TestGitHubAcceptJSONCard*`；`plugins/webpage/auto_test.go` `TestAutoAcceptJSONCard*`；`internal/plugin/webpage_arbitration_test.go` `TestJSONCardArbitrationChain` | 有界提取（64 KiB/深度 16/节点 1024/URL 2048 B/最多 32）；`qqdocurl > jumpUrl > url > 兜底`，键字段必须纯 HTTP(S)；两道 `ClaimsHigherPriority`（text 与候选 URL），仅成功回复才 `AcceptReturn`；平台卡片归 rconsole，GitHub 归 webpage.github，普通卡片归 webpage.auto；原始 JSON 不落日志 |
| 指令触发统计采集与 `/status.trigger_stats` | 已测试 | `Otonashi/internal/plugin/trigger_stats.go`（`Record`/`Flush`/`Seed`/`Bucket`）；`internal/plugin/dispatch.go` 三阶段埋点；`internal/observability/status.go`（`TriggerStatsStatus`）；`internal/app/app.go`（周期刷盘、`store.Close()` 之前最终 Flush） | `internal/plugin/trigger_stats_test.go`（12 例）；`internal/app/trigger_stats_e2e_test.go`（真实 SQLite 跨重启基线）；`internal/observability/status_test.go` `TestStatusTriggerStatsIsGlobalAndCountOnly`；`internal/plugin/stats_plugin_integration_test.go` | 只计数不含正文；群事件写全局 + 本群桶，私聊只写全局；日桶 TTL 90 天，月/累计桶 0；`sdk.Next`、配置关闭、去重与策略拒绝不计触发；权限拒绝/调度冷却进诊断计数；停机在 `store.Close()` 前 Flush |
| `plugins/stats` 指令排行（`stats.rank`/`stats.global`/`stats.inspect`） | 已测试（真实浏览器卡片见 README） | `Otonashi/plugins/stats/plugin.go`、`card.go`、`provider.go`、`stats_card.html`；`Otonashi/internal/app/stats_bridge.go` | `plugins/stats/plugin_test.go`；`internal/plugin/stats_plugin_integration_test.go`；`internal/app/stats_bridge_test.go` | 只读 `Provider`，零 `storage` 能力、零 `internal/*` 导入；`Priority=38`，落在显式指令区间（早于 `bench` 50 与 `webpage.auto` 5100）；`stats.rank` 接受 `#今日指令排行`/`#本月指令排行`/`#触发排行`/`#功能排行` 别名，`stats.global` 可带窗口参数；进程内节流命中静默 `sdk.Next`；卡片 700px、flex 纸张页脚贴底、高度按真实渲染校准，全 0 回纯文本，渲染失败回文本榜单 |
| `scripts/start-otonashi.ps1` 后台常驻/日志/状态地址 | 已实现（脚本语法与本机实启） | `scripts/start-otonashi.ps1`（`-Background`/`-LogDirectory`/`-KeepLogFiles`/`-StatusAddr`/`-Config`/`-RenderAddr`/`-GoRenderBin`/`-OtonashiBin`/`-SkipBuild`/`-NoRender`）；`scripts/start-otonashi.bat` 保持无参前台 | `[System.Management.Automation.Language.Parser]::ParseFile` 零语法错误；本机 `-Background` 拉起与 `/healthz`/`/readyz`/`/status` 实测 | 时间戳四文件、默认保留 20 份、启动前同路径进程/端口冲突报 PID、不打印代理/token；`-WebpageTimeout` 为兼容参数，go-render 当前无对应 flag |
| 后台任务（启动一次 / 固定间隔，不重叠，失败与 panic 隔离） | 已测试 | `Otonashi/internal/plugin/lifecycle.go`（任务调度与 `callTask`） | `lifecycle_test.go:27` `TestBackgroundTaskCancelsAndRestarts`；`:70` `TestPeriodicTaskSurvivesFailureAndPanicWithoutOverlap` | — |
| 动态加载/卸载已构造的进程内实例 | 已测试 | `Otonashi/internal/plugin/lifecycle.go:107`（`Load`）；`:155`（`Unload`） | `Otonashi/internal/plugin/dynamic_test.go:37` `TestDynamicLoadUsesPriorityAndManagerLifetime`；`:86` `TestUnloadCancelsHandlerWorkerAndOldSessionBeforeReload` | 仅进程内 Go 实例，非磁盘加载 |
| 卸载排空 / 超时 ID 占用 / 旧事件快照失效 | 已测试 | `lifecycle.go:155-192`；`dispatch.go:24-37`（代次校验） | `dynamic_test.go:154` `TestUnloadTimeoutReservesIDUntilCleanupFinishes`；`:209` `TestFailedDynamicLoadRollsBackWithoutLaunchingTasks`；`:223` `TestUnloadInvalidatesSnapshotsTakenByEarlierEvents`；`:261` `TestConcurrentUnloadAndStopRunHookOnce`；`:289` `TestReloadDoesNotInheritCooldown`；`:314` `TestLoadingPluginIsInvisibleAndDoesNotBlockExistingEvents` | — |
| 注册回调 panic 隔离 | 已测试 | `Otonashi/internal/plugin/manager.go:129-131`（`prepare` recover） | `dynamic_test.go:363` `TestRegistrationPanicsDoNotPoisonRunningManager` | — |
| 存储能力门控（未声明 `storage` 则 `Store` 为 nil） | 已测试 | `Otonashi/internal/plugin/dispatch.go:166-168`；`internal/plugin/storage.go:21-27` | `manager_test.go:317` `TestManagerGatesStoreOnStorageCapability`；`dependencies_test.go:186` `TestRuntimeStoreCancelsOperationAndReportsAbsentBackend` | — |
| 任务拿到作用域 Store 与新配置快照 | 已测试 | `Otonashi/internal/plugin/lifecycle.go`（任务上下文装配） | `dependencies_test.go:107` `TestTasksReceiveScopedStoreAndFreshConfig` | 使用内存 fake，不依赖磁盘 SQLite |
| 配置修订号跨事件阶段稳定 | 已测试 | `Otonashi/internal/pluginconfig/config.go:144`（`Revision`） | `dependencies_test.go:59` `TestConfigRevisionStableAcrossEventPhases` | — |
| SDK 符号稳定性索引（stable/experimental/reserved） | 已测试 | `Otonashi/pkg/plugin/sdk/stability.go:43-120`（`stabilityIndex`） | `Otonashi/pkg/plugin/sdk/stability_test.go:17` `TestStabilityIndexCoversExportedSymbols`；`:42` `TestStabilityOfKnownAndUnknownNames`；`:59` `TestStabilityString` | 编译期 AST 契约测试；无 SDK 版本/兼容协商策略（review P2-5） |
| `notice` 事件回复目标推断与引用段解析 | 已测试 | `Otonashi/pkg/plugin/sdk/sdk.go:160`（`Context.Reply`）；`reply.go:17`（`ReplyTargetID`） | `Otonashi/pkg/plugin/sdk/reply_test.go` `TestReplyInfersTargetForNoticeEvents`、`TestReplyTargetIDFormats` | `MessageType==""` 时按群号优先、用户号其次推断；`ReplyTargetID` 兼容 string/int/int64/float64/json.Number，异常返回 `(0,false)` |
| `get_msg` 非数组消息诊断 | 已测试 | `Otonashi/internal/adapter/onebotv11/query.go:84` | `Otonashi/internal/adapter/onebotv11/query_test.go` `TestGetMessageRejectsNonArrayMessage` | 错误只描述 `string`/`null`/`object`/`missing field` 形状，不回显正文 |
| 开环门禁文本覆盖与 CLI 退出码 | 已测试 | `bench/internal/gate/gate.go:192`（`missing_text_replies`）；`bench/cmd/bench-gate/main.go:24`（`run`） | `bench/internal/gate/gate_test.go:63`；`bench/cmd/bench-gate/main_test.go` `TestRunPassesWithDefaultThresholds`、`TestRunFailsOnMissingTextReplies`、`TestRunReturnsTwoForUsageAndInputErrors` | 退出码 0/1/2；`-max-missing` 同时约束两类缺失；归档 v2 证据仍 PASS |
| `builtin.system` 主人撤回 | 已测试 | `Otonashi/plugins/system/system.go:115`（`handleRecall`） | `Otonashi/plugins/system/system_test.go` `TestRecallIsSilentForNonMastersAndWithoutQuotedTarget`、`TestRecallByMasterDeletesQuotedAndCommandMessages`、`TestRecallAttemptsBothDeletesWhenTheAPIReportsAnError` | 规则不声明 `PermissionMaster`；非主人静默；无引用目标不删除；目标与命令各一次 `delete_msg` |
| `builtin.system` 状态/统计 | 已测试 | `Otonashi/plugins/system/system.go:141`（`handleStatus`）；`internal/app/app.go:270`（`systemStatus`） | `Otonashi/plugins/system/system_test.go` `TestStatusPanelForMasterExposesOnlyExpectedFields`、`TestStatusReceiptForOthersHidesInternalMetrics`；`system_e2e_test.go` | 主人面板含时长/Go/堆/OneBot/Dispatcher/插件数；非主人仅会话回执，无架构/内存/全局指标；不扫存储 |
| `logier.poke` 戳一戳切片 | 已测试（默认占位 + 可选图库） | `Otonashi/plugins/logier/poke.go:107`（`handlePoke`）、`:163`（`readSettings`）；可选 `EmojiLibrary` 同一只读快照；普通 app 配置 `plugins.emoji_library_root` | `poke_test.go`（目标过滤、表情/文本分支、双回退、热更新、非内联/远程/`file://`/坏 base64/仅 PNG 头均回退）；`poke_e2e_test.go`（群/私聊目标过滤）；`emoji_library_e2e_test.go`（普通 YAML + fake OneBot：库 `default` 图字节、戳他人静默、帮助文案） | 仅 `TargetID==SelfID`；`enabled`/`emoji_rate`/`category` 热更新；默认仍为离线 PNG 占位；配置库缺少 `default` 时回退文本，绝不发占位图冒充；GPT/在线图源未接线；图库为共享只读快照；配置 `plugins.emoji_library_roots` 后按 `SelfID` 选择账号快照，显式空账号得到权威无素材文本，未映射账号才回落默认根 |
| `logier.jrys` 今日运势与悔签 | 已测试 | `Otonashi/plugins/logier/jrys.go`（`handle`/`apply` 按键互斥状态机）；模板 `jrys_card.go` | `Otonashi/plugins/logier/jrys_test.go`（同日幂等、悔签一次、跨日重置、昵称转义、渲染/存储降级、配置热更新）；`jrys_concurrency_test.go`（跨群首签/悔签、群私聊并发、账号隔离、锁回收）；`jrys_e2e_test.go` | `KVStore` 按账号+用户隔离；11 条内置签文、纯内联 CSS；原版源码已对照，但首次悔签额度、回复流程、旧键/迁移等不同，见 `docs/logier-source-comparison-2026-11-16.md` |
| `logier.sign` 每日签到与群排行 | 已测试 | `Otonashi/plugins/logier/sign.go`（`handle`/`apply`/`rankOf`）；模板 `sign_card.go`（原版 800 px 白底圆角、浅蓝渐变头栏、80 px 圆形首字头像、蓝色问候/昵称、居中日期、760×428 本地插画、灰色斜体寄语、浅灰底栏；短昵称 720 px/长昵称 780 px） | `Otonashi/plugins/logier/sign_test.go`（首签/重复/跨日、同分排序、私聊、寄语/渲染/存储降级、并发）；`sign_failover_test.go`（群榜读/写失败与恢复幂等、个人失败）；`sign_e2e_test.go`；`sign_style_render_test.go` 导出 4 例真实请求 | 个人键 `sign:user:*`，群榜 `sign:group:*`；内置离线寄语；原版同分共享名次，Go 按用户 ID 破同分；群榜读写失败均降级，旧键未迁移；新版式为离线复刻，插画不是参考图“和服少女”，头像默认首字占位，2026-11-19 起可显式启用经校验的内联 QQ 头像，详见源码对照文档 |
| `logier.marry` 今日老婆 | 已测试 | `Otonashi/plugins/logier/marry.go`（`handle`/`apply`/`pickCandidate` 按键互斥状态机）；模板 `marry_card.go`；默认装配 `internal/app/app.go` | `Otonashi/plugins/logier/marry_test.go`（首次/同日复用/跨日重抽、账号+群+请求者隔离、私聊、无候选、查询失败、存储读/写失败、损坏状态修复、渲染降级、8 并发只查一次）；`marry_lock_test.go`（锁释放与回收）；`marry_e2e_test.go`（fake OneBot WS + 真实渲染 HTTP 客户端 + 超 8 MiB 文本降级） | 键 `marry:<account>:<group>:<user>`；同日复用不查群成员（相对原版改善）；过滤无效 ID/请求者/机器人并按 ID 去重；不引入原版硬编码排除账号；无互斥配对/唯一性；真实账号未验证 |
| `logier.tarot` 离线塔罗（单牌/三牌/彩虹） | 已测试（离线切片） | `Otonashi/plugins/logier/tarot.go`（三条原版规则、78/22 抽取、三次部分 Fisher-Yates 无放回、独立正逆位、60 rune 问题摘要、三模式页数据、整段回退）；模板 `tarot_card.go`（640 px、内联 CSS、彩虹 HSL、`#ready`、普通用户文案）；数据 `assets/tarot.json`（98,786 B，SHA-256 本机工作副本 `71116763...B0320BD`，`//go:embed`）；默认装配 `internal/app/app.go` | `tarot_internal_test.go`（78 张加载/11 类损坏拒绝、MinInt/负数取模、单牌独立随机、三牌无放回与 6 次调用、78×2 朝向逐字段、单牌/三牌高度不触顶、三模式页眉分页、三牌全文）；`tarot_test.go`（三条命令合法/非法、单牌群私聊、三牌三页与仅首页 At、任意页失败整段文本、彩虹 HSL、无 renderer 文本、enabled 分层/重载、问题转义/60 rune/压平、自然化文案）；`tarot_e2e_test.go`（fake OneBot + fake `/v1/render`：单牌 At+图、三牌私聊三图且 ID 不重复、彩虹 At+图、>8 MiB 文本降级、默认帮助私聊/群聊三标题）；`tarot-render-requests-batch9.json` 24 例中的 11 张塔罗（含混合正逆位/彩虹 0）+ Edge PNG；`browser_tarot_geometry_test.go` 真实 DOM 几何 11/11 | 只声明 `messages`/`render`，无 storage；原版 Gitee 牌面/Puppeteer/远程字体/GPT 全部未迁移；formations 只留在源码对照/报告，用户卡片不再显示；Go `$` 不匹配末尾换行；真实 QQ 未验证 |
| `logier.suangua` 算卦与悔卦 | 已测试 | `Otonashi/plugins/logier/suangua.go`（`apply` 按键互斥状态机、四前缀剥离、120 字符截断、文本降级）；模板 `suangua_card.go`；数据 `assets/suangua.json`（`//go:embed`，34966 字节，SHA-256 与源一致）；默认装配 `internal/app/app.go` | `suangua_test.go`（命中/近似误匹配/中文/换行/长输入、首次/同日复用/悔卦一次/额度耗尽/跨日跨月跨年/损坏记录/存储失败/渲染降级）；`suangua_internal_test.go`（8 路并发只抽一次、锁回收、能力门控）；`suangua_e2e_test.go`（fake OneBot WS + 真实可解码超 8 MiB PNG 降级） | 键 `suangua:<account>:<user>`；只存 `date`/`index`/`re_drawn`，不存问题正文；无历史首次悔卦 Go 抽 1 次、原版抽 2 次但最终契约等价；完整卦文卡片 vs 原版只截装饰图；JS `$` 匹配末尾换行、Go 不匹配；真实账号未验证 |
| `logier.emojihub` 表情包仓库 | 已测试（默认无素材 + 可选本地图库） | `Otonashi/plugins/logier/emojihub.go`（23 条有序规则、21 类索引、黑名单/概率/三条路径、provider 内联图片校验）；`emoji_library.go`（固定 manifest、根约束、预算、完整解码、不可变快照、可选分类清单）；数据 `assets/emoji_index.json`（130296 字节，SHA-256 与源一致）；复用 `poke.go` 的 `EmojiProvider`；默认装配 `internal/app/app.go`；可选配置 `plugins.emoji_library_root` | `emojihub_test.go`（23 条别名/大小写/误匹配、黑名单群私聊优先级、空覆盖、全禁、概率 0/1/0.25、自定义空、配置异常、开关重载、provider 失败/取消、有效 PNG/JPEG/动画 GIF 输出、URL/路径/非法 base64/截断图片拒绝、附加字段不透传、稀疏库通用仓库与缺分类文本）；`emoji_library_internal_test.go`（成功/严格 manifest/路径/预算/无效图片/只读/源变化/句柄释放/并发/取消；符号链接越界 SKIP）；`emoji_library_e2e_test.go`（普通 YAML + fake OneBot：指定分类、仅一类仓库、动画 GIF 原字节、缺分类/黑名单、poke 字节）；`emojihub_e2e_test.go` | 只声明 `messages`；默认构建无离线图片，回复“素材暂不可用”；配置库后缺分类回复“该表情分类暂无本地素材。”；`custom_rate` 对应 `CustomerRate`，`blacklist[].categories` 对应 `Emojiindexs`；旧 `CustomeEmoji`/`EmojiPath`/`SendPicRandom` 未迁移；成功加载不等于真实 21 类图库迁移；配置 `emoji_library_roots` 后分类列表、候选池与取图都只来自当前账号快照，同一事件不跨账号拼图 |
| `logier.cpmaker` 今日CP | 已测试（离线卡片） | `Otonashi/plugins/logier/cpmaker.go`（原版 4 别名规则、群成员抽取、`cpmaker:<account>:<group>:<user>` 状态、按键锁、名称白名单、卡片/文本降级）；模板 `cp_card.go`；默认装配 `internal/app/app.go` | `cp_test.go`（首抽/同日复用不重查/跨日重抽、跨群成员过滤、无候选、查询失败、读/写失败、发送失败后重试复用、损坏与旧版本修复、私聊、关闭/畸形开关/群层、8 并发只查一次、渲染失败文本、At+卡片）；`cp_internal_test.go`（能力声明、名称白名单/截断/回退、名片优先、记录校验、随机负数/大数边界、跨群/去重/排序）；`cp_e2e_test.go`（fake OneBot WS + 真实 HTTP 渲染：图片发送、同日不重查、>8 MiB 可解码 PNG 文本降级）；`logier-render-requests-20261116-batch7.json` + Edge `cp-first`/`cp-repeat`/`cp-long-name` | 只声明 `messages`/`storage`/`render`；原版远程 `api.xingzhige.com` 图片接口未调用，改为 480×640 离线卡片；同日先读记录属 Go 改进；不携带原版硬编码排除账号；真实 QQ 未验证 |
| `logier.hello` 离线问候 | 已测试（Go 原创离线语料） | `Otonashi/plugins/logier/hello.go`（原版 10 短语规则、五时段语料选择、四时段提示、分层开关、At/纯文本）；数据 `assets/hello.json`（五时段各 4 条，Go 原创）；默认装配 `internal/app/app.go` | `hello_test.go`（10 短语逐条、群聊 At 目标、私聊无 At、23:30/10:00/02:00 时段提示与 noon 双向接受、关闭、畸形开关默认开、群层关闭私聊仍开、非精确/前后空格/图片混入/自身/缺群号忽略）；`hello_internal_test.go`（五时段非空且无链接、短语全覆盖、period 边界、越界随机回退、纯文本段精确匹配）；默认装配与帮助 17 条断言 | 只声明 `messages`；原版依赖 GPT、无离线语料，Go 语料与文案为原创替代，不能宣称与原版文本对等；未迁移 GPTKey、模型与在线失败策略；真实 QQ 未验证 |
| `logier.help` 离线帮助菜单 | 已测试（默认只列运行且启用的 Go 切片；图库文案为启动事实；“#图片指令”另需可服务命令） | `Otonashi/plugins/logier/help.go`（原版别名规则、静态能力目录、过滤/截断/文本降级、原版三列模板（825 px、6 组/12 行/1500 px 上限、`//go:embed` 角色图/底纹/icon sprite）、旧默认/账号图库/账号无素材三态文案（`EmojiLibrary` 布尔保留旧部署，选择器答案权威）与底部说明、表情包组的 `#图片指令` 条目）；`Otonashi/internal/app/help_catalog.go`（`RunningPluginIDs` + 分层 `ConfigView` 只读快照 + `CustomAPIHelpVisible` 窄判定）；默认装配 `internal/app/app.go` | `help_test.go`（60 种合法别名、6 类反例、禁用/分层开关/设置重载、空目录、文本降级、图片段、渲染参数、分层 group 开关、默认目录私聊隐藏鹿榜/CP/进退群且三塔罗条目可见、24 条上限分页与每页多图发送）；`help_internal_test.go`（主人/群聊过滤、6 组/12 行/1500 px 上限、组名/标题/说明截断、分页边界与 24 条覆盖一次、默认 5 组/17 条/7 行/1278 px、`#图片指令` 可见时 2 页且每页仍守上限、模板转义、图库文案变体隔离）；`help_account_test.go`（旧默认/旧图库/账号无素材三态、选择器覆盖 `EmojiLibrary:true`、空菜单、并发分类、自定义 Catalog 双状态）；`account_library_e2e_test.go`（普通装配真实 `send_msg` 目标与逐页 notice、账号 12 render 500 仍单条 At+text、旧单根与零配置回归）；`help_render_smoke_test.go` + 真实 `go-render` Edge 12 张 PNG（正常/图库/空/长/上限两页/图库指令/账号 5 场景，均 < 8 MiB） | 只声明 `messages`、`render`；菜单不出现天气/定时图/保存表情包；塔罗三条已迁移并群私聊可见；`#图片指令` 仅在该切片运行、当前层启用且确有可服务命令/素材时出现，无图库默认构建仍为 1 页 1278 px；条目可见时按既有行/组/高度上限分页为 2 页；配置 `emoji_library_roots` 后 notice、两条表情说明与 `#图片指令` 可见性都按事件 `SelfID` 的素材状态选择：有图库为图库文案，显式空项使用账号级无素材说明（“当前账号没有可用素材；命令只返回文字说明”等），不显示该条目、不回落默认根/占位图，也不会把账号无素材误写成整个构建无素材；选择器为 nil 的旧单根/零配置仍按 `EmojiLibrary` 布尔显示旧默认或图库文案；主题/DIY 未迁移；空目录不猜测能力；动态卸载与设置重载下一事件生效；有图库时不再声称“永远没有素材”，但仍不展示路径/图片；浏览器只证明离线模板布局，不是真实账号证据；页脚白字在浅色区域对比度仍偏弱 |
| `logier.welcome` 入群欢迎 | 已测试（默认离线文本） | `Otonashi/plugins/logier/welcome.go`（真实 `notice.group_increase`、身份一致昵称/查询回退 ID、126 条内嵌欢迎语、注入随机源、账号+群 30s KVStore 冷却、引用计数锁）；`assets/welcome.json`（8444 字节，SHA-256 与源一致）；默认装配 `internal/app/app.go` | `notice_test.go`（事件/自身/私聊过滤、身份名称、查询成功/失败/错身份、30s TTL 29/30 边界、账号/群隔离、8 并发一条、读/写/发送失败、分层开关）；`notice_internal_test.go`（126 条 SHA/首尾空格、随机 0/末条/越界、锁回收）；`notice_e2e_test.go`（标准最小 notice → `get_group_member_info` → At+文本，冷却命中不查不发，不同群可发） | 只声明 `messages`/`storage`；无 QQ 头像/图片/公网；先写冷却再发送，发送失败仍消耗；仅单进程锁；真实 QQ 未验证 |
| `logier.exit` 退群通知 | 已测试（默认离线文本） | `Otonashi/plugins/logier/exit.go`（真实 `notice.group_decrease`、身份一致的 `card_old`/`nickname`/`card` 或数字 ID、无查询/无冷却）；默认装配 `internal/app/app.go` | `notice_test.go`（`card_old` 优先级、身份不匹配回退 ID、最小载荷、未知 subtype 同文案、自身/私聊/无关 notice 过滤、无冷却、开关）；`notice_e2e_test.go`（可选 `member` 扩展 → 纯文本退群通知，无 At/图片且不查询已退成员） | 只声明 `messages`；无 QQ 头像/图片/公网；标准最小 notice 无名称时用数字 ID；真实 QQ 未验证 |
| `logier.customapi` 有界自定义图片命令 | 已测试（字面命令 + 本地图库分类 + 内置命令冲突保留） | `Otonashi/plugins/logier/customapi.go`（`commands` 预算/字段校验/保留命令/整份失效、单次 `Config` 读取、完整文字精确匹配、单次 provider 取图、最小内联 `base64://` 重建、`#图片指令` 有界目录、共享 `CustomAPIMaterial` 与 `classifyCustomAPICommands` 统一判定、`CustomAPIReservedFunc` 静默让行）；`Otonashi/internal/plugin/message_reservation.go`（`Manager.MessagePatternClaims`，只认已注册非空 `message` Pattern，catch-all/notice 不保留，读锁外匹配，动态 Load/Unload 生效）；复用 `emoji_library.go` 快照与 `emojiImageVerifySegment`；普通装配 `internal/app/app.go`（注入 `plugins.MessagePatternClaims`）、帮助可见性 `internal/app/help_catalog.go`（`customAPIReserved` 透传） | `customapi_internal_test.go`（priority 5000/仅 messages、13 类配置边界、精确匹配、分层整字段替换、非法配置不调 provider、字节保真、非内联拒绝、丢弃 provider 附加字段、缺分类/失败文本、取消不发、发送错误返回、每条只读一次快照、目录只列可服务命令/有界有序/与 handler+help 三方一致/返回拷贝、保留命令静默且目录/help 隐藏、仅冲突/缺素材/混合/目录自身保留/前缀规则过滤、真实 `NewHello`+`NewCustomAPI` 单回复）；`message_reservation_test.go`（12 例表驱动 + 动态 Load/Unload）；`dispatch_scope_test.go`（`sdk.Stop` 只停当前插件）；`customapi_e2e_test.go`（`config.Load`→`app.New`→fake OneBot + fake render 逐字节 PNG/JPEG/动画 GIF、`11:100` 覆盖、`[]` 清空、`enabled:false`、未命中静默、私聊仅 base 层、近失配、删/换源文件仍发原字节、poke/emojihub 共享快照、目录四场景）；`customapi_reserved_e2e_test.go`（普通装配下 8 组场景：默认层/普通组/账号:组/私聊、仅冲突/混合/清空/禁用/缺分类，冲突字面只有一条内置问候且无图片，帮助 HTML 仅冲突时隐藏）；`help_catalog_test.go`（真实落盘图库夹具下六种场景的可见性 + 保留项隐藏/混合层可见）；`product_plugin_test.go`（默认装配含该切片、bench 不注册） | 只声明 `messages`；旧 `FunctionName` 正则与 `imageUrls` 远程图源未迁移；`enabled` 仅 JSON boolean 生效、畸形保持默认 true、`null` 为 false；priority 5000 与注册顺序只排序，**不防冲突**（`sdk.Stop` 是插件局部语义）；`#图片指令` 是保留命令，目录只列当前层可服务命令且不泄露路径/分类名/文件名；帮助条目仅在既未保留又有可服务命令时出现；保留判定覆盖当前进程内已注册规则，不承诺预测第三方未来动态 handler；配置 `emoji_library_roots` 后，目录/帮助按当前账号 provider 计算，显式空账号不列任何命令；真实 QQ 未验证 |
| 内置业务插件默认装配与 bench 纯净 | 已测试 | `Otonashi/internal/app/app.go`（`NewWith`/`Options.DisableBuiltinPlugins`/可选 `plugins.emoji_library_root`）；`cmd/Otonashi-bench/main.go:40` | `Otonashi/internal/app/product_plugin_test.go` `TestBuiltinProductPluginsAreDefaultAndCanBeDisabled`、`TestDefaultFortunePluginDeclaresStorageAndRender`、`TestCustomAPIStaysOutOfTheBenchAssembly`；`config_test.go` 字段/相对/空白/UNC/example 段；`emoji_library_e2e_test.go` 无效库启动前报错与 bench 跳过 | 普通 app 默认挂载 `builtin.system`+`logier.poke`+`logier.jrys`+`logier.sign`+`logier.marry`+`logier.suangua`+`logier.tarot`+`logier.emojihub`+`logier.hello`+`logier.cpmaker`+`logier.customapi`+`logier.help`+`logier.welcome`+`logier.exit`；`emoji_library_root` 或 `emoji_library_roots` 非空且内置插件启用时，启动期构造账号表并把同一批快照注入 poke/emojihub/customapi（同根共享、聚合 64 MiB）；`DisableBuiltinPlugins=true` 不打开任何图库，`Otonashi-bench` 显式禁用全部并断言运行列表为空；能力白名单缺 `storage`/`render` 时注册失败并报插件 ID |
| Cron 定时任务（cron 表达式、重启补偿、时区） | 未实现 | `Otonashi/pkg/plugin/sdk/sdk.go:63-66`（`Task` 仅 `Every` 间隔） | 不适用 | `docs/plan.md:119`：固定间隔任务不提供 cron 或重启后补偿 |
| 磁盘插件发现/加载（原生库文件） | 未实现 | `lifecycle.go:107` 接收已构造的 `sdk.Plugin` 实例，无文件扫描 | 不适用 | `docs/plan.md:40,114`（`:114` 描述的是进程内实例 Load/Unload，非磁盘加载） |
| JS 插件宿主 / 兼容层 | 未实现 | 未找到 | 不适用 | `docs/plan.md:301`；阶段七待开展 |
| CPU 密集型与 IO 等待型工作独立并发调度 | 未实现 | `dispatcher.go:20,43-63` 单一信号量 | 不适用 | `docs/plan.md:12,262` 待补 |
| 跨插件导入 / 共享领域库机制 | 未实现 | 未找到跨插件引用契约 | 不适用 | — |
| 独立服务插件 RPC（protobuf、能力协商、幂等键、崩溃故障域） | 未实现 | 未找到 | 不适用 | 蓝图 §4.3 为目标设计，未落地 |
| `Clock`/`Random` 确定性注入 | 未实现 | `Otonashi/pkg/plugin/sdk/sdk.go:220-221`（`Clock` 为 `StabilityReserved` 占位） | 不适用 | `stability.go:112` 标注 reserved，无行为保证 |

---

## 6. 渲染

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| HTTP 渲染客户端（请求构造、PNG 解码校验、响应大小上限） | 已测试 | `Otonashi/internal/render/client.go:141-272`（`Render`/`doAttempt`） | `Otonashi/internal/render/client_test.go:21` `TestRenderSuccess`；`:164` `TestRenderRejectsInvalidPNG`；`:181` `TestRenderServiceNotStartedIsUnavailable` | 响应上限默认 32 MiB：`client.go:115-117,260-266` |
| 渲染错误分类（timeout/unavailable/invalid_argument/invalid_image） | 已测试 | `Otonashi/internal/render/client.go:18-25,274-300` | `client_test.go:121` `TestRenderPersistent5xxIsUnavailable`；`:137` `TestRenderGatewayTimeoutIsTimeout`；`:148` `TestRenderInvalidArgumentIsNotRetried`；`:164` | — |
| 超时/不可用重试；调用方取消不续试；无效参数不重试 | 已测试 | `client.go:157-171,298-300`（`retryable`） | `client_test.go:70` `TestRenderContextCancellationStopsRetries`；`:98` `TestRenderRetriesServerError`；`:148` | — |
| 客户端并发上限（信号量） | 已测试 | `client.go:112-113,150-155` | `client_test.go:200` `TestRenderLimitsConcurrency` | — |
| 降级文本（`RenderWithFallback`） | 已测试 | `client.go:176-194` | `client_test.go:247` `TestRenderWithFallbackReturnsReadableText`；`Otonashi/plugins/builtin/debug_plugin_test.go` `TestDebugPluginRenderFailureUsesFallbackText` | 降级为可读文本，非备用渲染引擎 |
| go-render HTTP API（`/v1/render`、`/healthz`、`/metrics`、body 上限、未知字段拒绝） | 已测试 | `go-render/internal/httpapi/handler.go:39-96` | `go-render/internal/httpapi/handler_test.go:36` `TestRenderReturnsPNGAndAppliesDefaults`；`:61` `TestRenderRejectsInvalidJSONAndOptions`；`:98` `TestRenderMapsServiceErrors` | — |
| 请求参数校验（视口/缩放/超时/等待条件/选择器长度） | 已测试 | `go-render/pkg/render/api/types.go:54-99`（`Request.Validate`） | `go-render/pkg/render/api/types_test.go:8` `TestRequestValidateAppliesDefaults`；`:27` `TestRequestValidateRejectsInvalidOptions`；`:50` `TestRequestValidateAcceptsWaitConditions` | — |
| 页面池并发复用 + 请求队列 | 已测试 | `go-render/internal/renderer/service.go:74-99,133-172` | `go-render/internal/renderer/service_test.go:76` `TestServiceLimitsConcurrencyAndReusesBrowserPages`；`:149` `TestServiceRejectsRequestWhenQueueIsFull`；`:196` `TestServiceQueueWaitUsesRequestDeadline` | 队列满即时 429 |
| 页面崩溃重建（不重启浏览器） | 已测试 | `service.go:214-218` | `service_test.go:233` `TestServiceRecreatesCrashedPageWithoutRestartingBrowser` | — |
| 浏览器崩溃重建 | 已测试 | `service.go:208-213` | `service_test.go:262` `TestServiceRebuildsCrashedBrowser` | — |
| 优雅关闭（等待活跃渲染 / 超时拒绝新工作 / 超期 worker 自行回收） | 已测试 | `service.go:240-272`（`Close`/`WaitWorkers`） | `service_test.go:292` `TestServiceCloseWaitsForActiveRenderAndRejectsNewWork`；`:379` `TestServiceCloseReturnsWhenWorkerExceedsDeadline`；`:504` `TestServiceCloseOverdueWorkerReclaimsPageOnExit`；`:552` `TestServiceRecoversPageRenderPanicAsPageCrash` | Close 超期契约已写明：底层浏览器立即关闭，滞留 worker 退出时由其 defer 关闭所持 Page |
| 浏览器启动超时 / 启动失败可重试 | 已测试 | `service.go:101-131` | `service_test.go:331` `TestServiceAppliesBrowserStartTimeout`；`:351` `TestServiceStartFailureCanBeRetried` | — |
| Provider 注册表（注册/查找/列表/重名与非法拒绝） | 已测试 | `go-render/internal/renderer/registry.go:54`（`RegisterProvider`）；`:69`（`LookupProvider`）；`:85`（`ProviderNames`） | `go-render/internal/renderer/registry_test.go:11` `TestRegistryRegistersAndResolvesProviders`；`:32` `TestRegistryRejectsInvalidAndDuplicateProviders`；`:56` `TestRegistryUnknownProviderListsAvailableNames`；`:66` `TestProviderNamesAreSortedAndCopied` | — |
| Chromedp provider 注册（当前唯一生产实现） | 已测试 | `go-render/internal/renderer/provider_chromedp.go:12-28` | `registry_test.go:80` `TestChromedpProviderIsRegisteredAndRequiresAPath` | — |
| 渲染指标（活跃/队列/耗时/结果/浏览器启动） | 已测试 | `go-render/internal/renderer/metrics.go:14-39` | `go-render/internal/renderer/metrics_test.go:12` `TestMetricsObserveUsesAPIErrorCode` | Prometheus 指标 |
| 跨模块 HTTP 渲染协议契约守卫 | 已测试 | `Otonashi/internal/render/client.go:27-39,274-281` ↔ `go-render/pkg/render/api/types.go:9-52` | `Otonashi/internal/render/wire_contract_test.go:129` `TestRenderWireContractMatchesGoRenderAPI` | `go/ast` 双向锁死双端结构体字段、JSON tag 与 `Wait*` 常量 |
| 真实 Chromium 冒烟测试 | 已测试 | `go-render/internal/renderer/browser.go`（被测浏览器装配） | `go-render/internal/renderer/browser_smoke_test.go:16` `TestChromedpSmoke` | 依赖本机浏览器可执行文件；环境受限时可能跳过 |
| 模板 ID / 资产版本 / 数据绑定的模板化渲染 | 未实现 | `Otonashi/internal/render/client.go:27-39`、`go-render/pkg/render/api/types.go:27-30`（请求直接给 HTML） | 不适用 | 蓝图 §4.2-9：请求须带模板与资产版本；当前为裸 HTML 注入。插件侧已有 `sdk.RenderHTMLTemplate` 安全绑定（见下一行），但渲染协议本身仍收 HTML |
| 插件 HTML 模板安全绑定（`html/template` 上下文自动转义） | 已测试 | `Otonashi/pkg/plugin/sdk/template.go`（`RenderHTMLTemplate`）；纯 SDK 范例 `Otonashi/plugins/builtin/debug_plugin.go`（`#render`）、`plugins/logier/jrys_card.go`、`sign_card.go` | `Otonashi/pkg/plugin/sdk/template_test.go` `TestRenderHTMLTemplateEscapesScriptInTextContext`、`TestRenderHTMLTemplateEscapesAttributeContext`；`Otonashi/plugins/builtin/debug_plugin_test.go`；`plugins/logier/jrys_test.go` `TestFortuneEscapesSenderNameInCard` | 空模板名/内容拒绝；`missingkey=error`；模板本身是可信代码，仅数据转义；`<script>alert(1)</script>` 被输出为 `&lt;script&gt;...`；生产插件零 `internal/*` import |
| 插件渲染契约（`sdk.Renderer` 三层门控 + 超限降级） | 已测试 | `Otonashi/pkg/plugin/sdk/render.go:12,30,64,90`；`Otonashi/internal/plugin/render.go:27,34,49,73`（`scopedRenderer`）；`Otonashi/internal/app/render_bridge.go`（`pluginRenderer`） | `Otonashi/internal/plugin/render_test.go` `TestScopedRendererEnforcesCapabilityAvailabilityAndGeneration`、`TestScopedRendererReturnsIsolatedImageCopies`、`TestScopedRendererRejectsOversizedImages`、`TestScopedRendererFallbackTextHandling`、`TestTaskContextRenderIsScopedAndAvailable`；`plugins/logier/jrys_e2e_test.go`、`sign_e2e_test.go` 有效超 8 MiB PNG 全链路用例 | 代次→能力→后端三层门控；`MaxRenderImageBytes = 8 MiB`；`Data` 为副本；降级文案沿用渲染客户端分类，门控失败由 SDK 合成；有效 PNG 经真实 HTTP 客户端完整解码后由 fake WS 验证文本回复，不是纯字节数组替代；插件零 `internal/*` 依赖（ADR 0010） |
| 多 provider 故障转移（主 provider 失败自动切备用） | 未实现 | 注册表支持多 provider（`registry.go:54`），但仅 chromedp 注册（`provider_chromedp.go:13`）；服务内无备用切换逻辑（`service.go:189-221`） | 不适用 | 见 §10 已知差异第 3 条 |
| 渲染器 CLI 启动配置解析与校验（flag/env/默认值/逐项校验） | 已测试 | `go-render/cmd/renderer/config.go:40`（`Defaults`）、`:96`（`ParseFlags`）、`:113`（`Validate`）；装配见 `cmd/renderer/main.go:46,63` | `go-render/cmd/renderer/config_test.go:76` `TestParseFlagsAppliesDefaults`；`:114` `TestValidateRejectsEachInvalidField`；`:235` `TestConfigMatchesREADME` | 代码与 README 参数表单一事实源守卫；新增 `-auth-token`、`-allow-network` |
| 渲染器 pprof / goroutine 快照通道（默认关闭，仅回环） | 已测试 | `go-render/internal/observability/pprof.go:32`（`StartPprof`）；CLI 绑定 `-pprof-addr` / `OTONASHI_RENDER_PPROF_ADDR`（`cmd/renderer/config.go:65`） | `go-render/internal/observability/pprof_test.go:11` `TestStartPprofDisabledWhenEmpty`；`:21` `TestStartPprofRejectsInvalidAndNonLoopbackAddresses`；`:38` `TestStartPprofServesGoroutineAndHeapSnapshots` | 已闭合 review P2-1 |
| 渲染服务 Bearer 鉴权（服务端 401 + 客户端透传） | 已测试 | `go-render/internal/httpapi/auth.go:17`（`authorized`）、`:31`（`requireAuth`）；`go-render/pkg/render/api/types.go:11`（`CodeUnauthorized`）；`Otonashi/internal/render/client.go:250-252`（附加 Bearer）、`:295-311`（401 映射） | `go-render/internal/httpapi/auth_test.go`；`Otonashi/internal/render/auth_test.go` `TestClientSendsConfiguredBearerToken`、`TestRenderUnauthorizedIsNotRetried`、`TestNewClientRejectsMultiLineAuthToken` | 401 不重试；token 不写入日志；默认空 token 兼容零配置 |
| 页面出站网络隔离（默认阻止，含 WebSocket 与 Worker） | 已测试（离线策略 + 真实 Edge 专项计数回归） | `go-render/internal/renderer/egress.go:12-38`（`EgressPolicy.Allows`）；`egress_sinkhole.go`（进程级 sinkhole 代理）；`browser.go:44`（统一启动路径与代理参数）、`:112`（`Network.setBlockedURLs`）、`:134`（`deniedNetworkURLPatterns`）、`:118`（`Fetch` 全量拦截）、`:274`（异步 continue/fail）；CLI `-allow-network`/`OTONASHI_RENDER_ALLOW_NETWORK` | `go-render/internal/renderer/egress_test.go:5` `TestEgressPolicyBlocksNetworkByDefault`、`:32` `TestEgressPolicyAllowNetworkKeepsLocalSchemesSafe`；`egress_sinkhole_test.go`；`browser_egress_smoke_test.go` `TestChromedpEgressRealBrowser`（拒绝 0/0，允许 HTTP 1 + WS 2）与 `TestChromedpInlineCardStillRenders`（data/blob 仍渲染） | 默认仅放行 `data:`/`about:`/`blob:`；`-allow-network` 只放行 `http(s)`/`ws(s)`，`file:` 仍阻止；真实 Edge `157.0.4341.46` 已验证页面与 dedicated worker 的 WS 握手均在请求前被挡；WebRTC/Direct Sockets/QUIC 等非代理通道未验证，不能表述为全协议隔离 |

---

## 7. 存储

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| SDK `KVStore` 接口（Get/Set/Delete，插件作用域命名空间） | 已测试 | `Otonashi/pkg/plugin/sdk/storage.go:25-29` | `Otonashi/internal/plugin/dependencies_test.go:186` `TestRuntimeStoreCancelsOperationAndReportsAbsentBackend` | 插件不能选其他插件命名空间 |
| SQLite 后端（持久化、命名空间、值归属） | 已测试 | `Otonashi/internal/storage/sqlite.go:53`（`Open`）、`:176`（`Scope`）；四层结构见 `:79` `resolveOpenPath`、`:122` `openConnection`、`:135` `migrate` | `Otonashi/internal/storage/sqlite_test.go:31` `TestSQLitePersistenceNamespacesAndValueOwnership`；`contract_test.go:187` `TestSQLiteKVContract`；`sqlite_layers_test.go:23` `TestResolveOpenPathRejectsEphemeralAndBlank` | 命名空间列 `yzgo:<plugin>:v1` |
| SQLite TTL 替换 / 重启后过期 | 已测试 | `sqlite.go:236-242`（`Get` 惰性过期删除） | `sqlite_test.go:83` `TestSQLiteTTLReplacementAndExpiryAfterRestart` | 并发替换不被旧代次误删（`sqlite.go:237` 注释） |
| SQLite 失败不伪装成缺失 | 已测试 | `sqlite.go:211-220`（`failure`） | `sqlite_test.go:132` `TestSQLiteFailuresDoNotMasqueradeAsMissing` | — |
| SQLite 并发写入 | 已测试 | `sqlite.go:127-128`（单连接池 `MaxOpenConns(1)`） | `sqlite_test.go:176` `TestSQLiteConcurrentWrites` | — |
| WAL+NORMAL 实验开关（默认 FULL） | 已测试 | `sqlite.go:162-172`（`experimentPragmas`） | `sqlite_test.go:199` `TestExperimentWALNormalPragmaSwitch`；`sqlite_layers_test.go:41` `TestBuildDSNPragmasDefaultKeepsFULL`；`:68` `TestBuildDSNPragmasWALExperimentIsOptIn` | 由 `YZGO_STORAGE_EXPERIMENT=wal-normal` 显式开启；默认保持 FULL |
| 内存后端（仅测试注入用，不持久化） | 已测试 | `Otonashi/internal/storage/memory.go:37`（`NewMemory`）、`:45`（`Scope`） | `contract_test.go:200` `TestMemoryKVContract`；上层注入见 `dependencies_test.go:15,107` | `internal/` 可见，专供测试注入；Close/进程结束后数据不保留 |
| Redis 后端（命名空间/TTL/不可用取消/关闭类型化错误） | 已测试 | `Otonashi/internal/storage/redis.go:38`（`OpenRedis`）、`:66`（`Scope`）、`:98`（`failure`） | `Otonashi/internal/storage/redis_test.go:28` `TestRedisPersistenceNamespaceAndTTL`；`:71` `TestRedisUnavailableCancellationAndCloseAreTyped`；`:94` `TestRedisExpiredContextPassesDeadlineExceeded`；`:106` `TestOpenRedisFailureDoesNotExposeConnectionDetails` | — |
| 旧 Redis 键兼容 adapter（原样 JSON/TTL、只读 Inspect、管道批操作） | 已测试 | `Otonashi/internal/storage/legacy_redis.go:17-214`（`Legacy`/`Batch`/`Inspect`） | `Otonashi/internal/storage/legacy_redis_test.go:16` `TestLegacyPreservesRawKeyJSONAndTTL`；`:44` `TestLegacyInspectIsReadOnlyAndRedactsValues`；`:74` `TestLegacyPipelineExposesPartialCommandFailure`；`:105` `TestLegacyJSONGoRoundTrip` | adapter 层已测；运行时尚未接线调用 `Redis.Legacy()`（代码内仅测试引用） |
| 存储能力门控与运行时生命周期取消 | 已测试 | `Otonashi/internal/plugin/storage.go:29-45`（`operation`） | `dependencies_test.go:186` | 插件停止后句柄撤销，已持久化数据保留 |
| 插件设置经 `ConfigView` 接入存储命令（`note_max_bytes`） | 已测试 | `Otonashi/plugins/builtin/note.go:49-55` | `Otonashi/internal/app/storage_test.go:246` `TestReloadPluginSettingsAndFailedReloadRetainsView` | — |
| LevelDB / 旧 SQLite 生产库迁移 | 未实现 | `sqlite.go:1-2` 注释：不打开或迁移旧生产库 | 不适用 | `docs/plan.md:41,281` |
| 媒体下载 / 缓存 / 清理 worker | 未实现 | 未找到 | 不适用 | `docs/plan.md:283` |
| Redis 断连后台重连 / 降级状态机 | 未实现 | `redis.go:28-30`：命令级观察调用方上下文，无后台重连状态机 | 不适用 | `docs/plan.md:289`：存储短暂不可用时的核心行为可预测性待明确 |
| 旧数据迁移与回滚方案 | 未实现 | 未找到 | 不适用 | `docs/plan.md:285` |

---

## 8. 配置

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| YAML 加载 + 默认值 + 未知字段拒绝 | 已测试 | `Otonashi/internal/config/config.go:127-143`（`Load`，`KnownFields(true)`） | `config_test.go:11` `TestLoadExample`；`:132` `TestLoadRejectsUnknownTopLevelField`；`:151` `TestLoadRejectsUnknownNestedField`；`:170` `TestDecodeKeepsDefaultsWhenOmitted`；`:201,238,270` 三态语义测试 | 覆盖缺省/空值/显式 false 或 0 三态 |
| OneBot URL / token / 超时 / 重连校验 | 已测试 | `config.go:168-186` | `config_test.go:88` `TestValidateRejectsMissingToken`；`:95` `TestValidateDispatchConcurrency`；`:112` `TestValidateRejectsCredentialURL`；`:302` `TestValidateRejectsQueryToken` | URL 内嵌凭据/查询 token 拒绝 |
| Redis 存储配置校验 | 已测试 | `config.go:155-161` | `config_test.go:39` `TestValidateRedisStorage` | — |
| 插件策略配置（masters/能力/黑白名单/冷却）校验 | 已测试 | `config.go:211-238` | `config_test.go:60` `TestLoadPluginPolicyAndValidateSubjects` | — |
| 渲染客户端配置校验 | 已实现 | `config.go:195-210` | 未验证/未找到独立渲染配置校验测试（客户端选项校验见 `render/client_test.go`） | — |
| 插件分层设置（default/user/group 浅覆盖、原子替换、修订号） | 已测试 | `Otonashi/internal/pluginconfig/config.go:49-131` | `Otonashi/internal/pluginconfig/config_test.go:19` `TestShallowMergeLegacyGroupOrderAndIsolation`；`:58` `TestReplacementIsAtomicAndInvalidUpdateKeepsRevision` | 覆盖顺序：default → 账号:default → 群 → 账号:群 |
| 插件设置热更新（仅 settings；失败保留旧视图） | 已测试 | `Otonashi/internal/app/app.go:159-165`（`ReloadPluginSettings`） | `app/storage_test.go:246` | — |
| 连接 / 策略 / 数据库设置运行时热更新 | 未实现 | `app.go:156-158` 注释：连接、策略、数据库设置需重启 | 不适用 | — |
| 配置文件示例 | 不适用 | `Otonashi/config.example.yaml:1-56` | 不适用（样例文件，无自动化测试） | — |
| 配置文件 schema 版本 / 外部 schema 契约校验 | 未实现 | `internal/config` 未找到 schema 版本字段；bench 结果 JSON 另有 schema（`bench/schema/result-v1.schema.json`），与配置无关 | 不适用 | — |
| 环境变量注入 token / 密钥 | 已实现 | pprof 走 `YZGO_PPROF_ADDR`（`internal/observability/pprof.go:19-25`）；只读状态端点走 `OTONASHI_STATUS_ADDR`（`internal/app/app.go`、`internal/observability/status.go`） | `Otonashi/internal/observability/status_test.go`（地址校验） | OneBot token / render token 仍仅来自 YAML；环境变量只覆盖监听地址，不承载凭据 |

---

## 9. 错误语义

| 功能项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注/已知差异 |
|---|---|---|---|---|
| 存储类型化错误（NotFound/Unavailable/CommandFailed/Closed/InvalidKey/InvalidTTL/NotRunning） | 已测试 | `Otonashi/pkg/plugin/sdk/storage.go:11-16`；`sdk.go:10`（`ErrNotRunning`） | `sqlite_test.go:132`；`redis_test.go:71`；`dependencies_test.go:186` | ADR 0003 错误分类 |
| 渲染类型化错误（Kind+Code+Status+Attempts，可 Unwrap） | 已测试 | `Otonashi/internal/render/client.go:59-74,274-312` | `client_test.go:121`；`:137`；`:148`；`:339` `TestErrorIncludesSafeSummary` | — |
| go-render API 错误码 → HTTP 状态映射 | 已测试 | `go-render/internal/httpapi/handler.go:98-118`（`writeError`） | `handler_test.go:98` `TestRenderMapsServiceErrors` | — |
| OneBot `APIError`（status/retcode/message/wording） | 已测试 | `Otonashi/internal/adapter/onebotv11/client.go:64-73` | `client_test.go:389` | — |
| 错误不泄露连接细节 / 敏感值 | 已测试 | `redis.go:105-108`；`client.go:383-392`（`redactURL`）；`config.go:242-250` | `redis_test.go:106` `TestOpenRedisFailureDoesNotExposeConnectionDetails`；`client_test.go:579` `TestRedactURLRemovesCredentials`；`config_test.go:112` `TestValidateRejectsCredentialURL`；`:302` `TestValidateRejectsQueryToken` | — |
| 插件错误记录后隔离，不终止事件 | 已测试 | `Otonashi/internal/plugin/dispatch.go:49-57`（`record`） | `manager_test.go:110`；`lifecycle_test.go:342` | — |
| 上下文取消/超时透传，不伪装为 Unavailable | 已测试 | `redis.go:98-101`；`sqlite.go:147-149,199-201`；`client.go:302-312` | `redis_test.go:71`；`:94` `TestRedisExpiredContextPassesDeadlineExceeded`；`client_test.go:70` | — |
| 存储缺失与故障区分（空数据不等于成功） | 已测试 | `sqlite.go:229-234`；`redis.go:116-121`；ADR 0003 | `sqlite_test.go:132` | — |
| 跨后端统一错误目录（存储/渲染/适配器错误码归一） | 未实现 | 三套错误各自定义：`sdk/storage.go:11-16`、`render/client.go:18-25`、`onebot/client.go:64-69`；未找到统一错误分类层 | 不适用 | 横向一致性待补，见 §10 |
| 降级行为一致性（失败必返回可读文本或明确错误，不返回隐式 `false`/`""`） | 已测试 | 渲染降级 `client.go:176-194`；存储/适配器路径返回类型化 error | `client_test.go:247`；`Otonashi/plugins/builtin/debug_plugin_test.go` `TestDebugPluginRenderFailureUsesFallbackText` | 其余路径（动作发送、事件解码）的降级一致性未逐一取证 |
| 日志脱敏（token/cookie/消息敏感内容） | 已测试 | `client.go:383-392`（`redactURL`）；`legacy_redis.go:214,229-231`（Inspect 仅回字节数/SHA256，不回原始值） | `client_test.go:579` `TestRedactURLRemovesCredentials`；`legacy_redis_test.go:44` `TestLegacyInspectIsReadOnlyAndRedactsValues` | 仅覆盖 URL 凭据与旧 Redis Inspect；全链路日志脱敏口径未验证；`docs/plan.md:343,350` 为目标要求 |
| 插件回调 panic → 类型化 error 转换 | 已测试 | `dispatch.go:184-203`；`lifecycle.go:359-367,401-409` | `lifecycle_test.go:311` `TestLifecyclePanicStillCleansUpOtherPlugins`；`:342` `TestHandlerPanicDoesNotStopLaterPlugins` | 仅插件回调边界内 recover，见 §10 第 2 条 |

### 9.1 横向主题：错误语义跨后端一致性

| 子项 | 状态 | 代码位置(file:line) | 测试位置(file:line) | 备注 |
|---|---|---|---|---|
| 存储/渲染/适配器错误码互通映射 | 未实现 | 未找到跨模块错误码对照表或统一 `Error` 类型 | 不适用 | 各模块私有错误集合，插件需分别判断 |
| 过载/降级计数与可观测指标（核心消息链路） | 已测试 | `Otonashi/internal/dispatch/dispatcher.go:302-319`（`DeliveredCount`/`DroppedCount`/`QueueDepth`）；`internal/adapter/onebotv11/client.go`（连接/断线/解码忽略计数）；`internal/render/client.go`（请求/失败/降级计数）；`internal/observability/status.go`（只读 `/healthz`、`/status`，默认关闭、仅回环） | `Otonashi/internal/observability/status_test.go`；`Otonashi/internal/app/status_test.go`；`Otonashi/internal/adapter/onebotv11/stats_test.go`；`Otonashi/internal/render/stats_test.go` | 端点只暴露计数与布尔态，不含 token、URL、数据库路径或消息正文；go-render 侧另有 `render_*` 指标（`metrics.go:17-37`） |

---

## 10. 已知差异与风险定级

> 风险等级取值：高 / 中 / 低。定级基于扫描时工作区快照（提交基线 `63a3ace`，复核 HEAD `cbe21c4`）只读代码核对；不确定处明确标注。

### 10.1 入站 WebSocket 消息长度上限（原 32 KiB 缺口，已闭合）

| 项 | 内容 |
|---|---|
| 当前状态 / 残留风险 | **已修复（低）** |
| 判定理由 | 已为 `onebotv11.Client` 与 `config.OneBot` 增加可配置 `read_limit`（默认 `16 MiB`，允许 `1 B` 至 `64 MiB`），每次会话在 `serve` 中显式调用 `conn.SetReadLimit`，消除了 `coder/websocket` 默认 32 KiB 下大图或长消息段数组导致的断连。残留边界仅为超过 `64 MiB` 的超大单帧仍会被按上限主动拒绝并重连（防止本机 OOM）。 |
| 代码与测试证据 | `Otonashi/internal/adapter/onebotv11/client.go:20-23,106-114,207`；`Otonashi/internal/config/config.go:18-19,79,112,193`；测试：`client_test.go:604` `TestLargeInboundEventExceeding32KiBSucceeds`、`:641` `TestInboundEventExceedingConfiguredReadLimitReconnects`、`config_test.go:319` `TestValidateOneBotReadLimit` |
| 文档证据 | `docs/engineering-quality-review-2026-11-15.md:26`（P2-3 已闭合）；`docs/README-Otonashi.md` |

### 10.2 核心链路与顶层 panic 恢复（原 P2-4 缺口，已闭合）

| 项 | 内容 |
|---|---|
| 当前状态 / 残留风险 | **已修复（低）** |
| 判定理由 | 除插件回调/生命周期原有的 5 处 `recover` 外，已在 `Dispatcher.Dispatch` 工作 goroutine、OneBot 单帧处理 `handleFrame` 与 `pingLoop`、`App.Run`、入口 `cmd/Otonashi` 与 `cmd/Otonashi-bench` 顶层以及 `go-render` 的 `renderOnPage` 补齐 `recover()` 隔离与安全错误转换，保证非插件路径异常不会直接打崩进程、不会泄漏并发槽位或跳过资源关闭。 |
| 代码与测试证据 | `dispatch/dispatcher.go:58-79`（`TestDispatchRecoversHandlerPanicWithoutLeakingSlots`）；`onebotv11/client.go:211-269`（`TestReadLoopSurvivesDispatcherPanicWithoutDroppingConnection`）；`internal/app/app.go:137-160`（`TestSafeRunConvertsPanicToTypedError`）；`cmd/Otonashi/main.go:20-35`（`TestRunSafeRecoversTopLevelPanic`）；`go-render/internal/renderer/service.go:227-234`（`TestServiceRecoversPageRenderPanicAsPageCrash`） |
| 文档证据 | `docs/engineering-quality-review-2026-11-15.md:27`（P2-4 已闭合） |

### 10.3 渲染降级（主 provider 失败后的路径）

| 项 | 内容 |
|---|---|
| 风险等级 | **低** |
| 判定理由 | 降级链路本身已实现并有测试：客户端失败返回可读降级文本；服务端页面/浏览器崩溃后在下次请求自动重建。残留缺口是没有第二渲染 provider 做故障转移，主 provider 整体不可用时只能降级为文本，不能切换备用引擎。 |
| 代码证据 | 客户端降级：`Otonashi/internal/render/client.go:176-194`（`RenderWithFallback`）。服务端崩溃恢复：`go-render/internal/renderer/service.go:208-218`（页崩溃重建 / 浏览器崩溃失效重建）。无备用 provider 切换：`service.go:189-221` 单浏览器工厂；`provider_chromedp.go:12-28` 仅注册 chromedp。 |
| 测试证据 | `render/client_test.go:247` `TestRenderWithFallbackReturnsReadableText`；`service_test.go:233` `TestServiceRecreatesCrashedPageWithoutRestartingBrowser`；`:262` `TestServiceRebuildsCrashedBrowser`；`Otonashi/plugins/builtin/debug_plugin_test.go` `TestDebugPluginRenderFailureUsesFallbackText` |
| 文档证据 | `docs/engineering-quality-review-2026-11-15.md:29`（P2-6 provider 选择）；ADR 0002、0005 |
| 未验证点 | 多 provider 共存时的选举/健康检查策略属于未设计项，无法评估其行为。 |
| 影响场景 | Chromium 整体不可用或渲染服务宕机：插件收到降级文本而非图片；无备用渲染通道。 |

### 10.4 出站隔离（M7 项，已闭合 2026-11-15）

| 项 | 内容 |
|---|---|
| 风险等级 | **低**（默认配置）；显式开启 `-allow-network` 后回升为 **中** |
| 判定理由 | `POST /v1/render` 现在支持可选 Bearer 鉴权（常量时间比较，401 不重试）；页面在创建时启用 CDP `Fetch` 全量请求拦截，默认只放行 `data:`/`about:`/`blob:`，`http(s)`/`ws(s)`/`file`/`ftp` 及未知 scheme 一律 `BlockedByClient`。残留风险只剩两类：显式开启 `-allow-network` 后页面仍可访问本机/内网；以及 Chromium 进程自身的后台流量不受页面拦截覆盖。 |
| 代码证据 | 鉴权：`go-render/internal/httpapi/auth.go:17-52`；401 映射：`httpapi/handler.go`（`CodeUnauthorized`）。出站：`go-render/internal/renderer/egress.go:12-38`；`browser.go:78`（`Fetch.enable`）、`:174-224`（事件分发与异步 `resolveRequest`）；`cmd/renderer/config.go`（`-auth-token`、`-allow-network`）；客户端：`Otonashi/internal/render/client.go:250-252,295-311`。 |
| 测试证据 | `go-render/internal/httpapi/auth_test.go`；`go-render/internal/renderer/egress_test.go`；`Otonashi/internal/render/auth_test.go`；`go-render/cmd/renderer/config_test.go`。 |
| 文档证据 | ADR `docs/adr/0006-render-auth-and-egress-isolation.md`；`docs/README-go-render.md` §参数表/§出站网络隔离；`docs/README-Otonashi.md` §go-render 接入 |
| 未验证点 | 2026-11-16 已用本机 Edge `157.0.4341.46` 跑通 `TestChromedpEgressRealBrowser`（拒绝 HTTP 0/WS 0，允许 HTTP 1/WS 2）与 `TestChromedpInlineCardStillRenders`；但计数只证明 HTTP/WS 握手到达，不等于完整 WS 会话，WebRTC/Direct Sockets/QUIC/WebTransport 等非代理通道仍未验证，不能表述为全协议隔离。 |
| 影响场景 | 不可信模板默认无法抓取外网、探测本机/内网或读本地文件；若部署者显式开启 `-allow-network`，页面可访问任意 `http(s)` 目标，应只授予可信模板，并辅以网络层隔离。 |

### 10.5 其他已记录的未闭合项（非四条主差异，供排期参考）

| 项 | 状态 | 证据 |
|---|---|---|
| 事件同会话保序与分区队列 | 已测试 | `dispatcher.go:24-52,70-81,217-267`；`dispatcher_test.go:64,99` |
| 过载队列/拒绝策略与过载指标 | 已测试 | `dispatcher.go:148-195`；`dispatcher_test.go:132`；`dispatch.queue_size` 配置 |
| 多分区突发流量不越过 `queue_size`、worker goroutine 有界 | 已测试 | `dispatcher.go:148-182`（入队与执行解耦，取得槽位才释放配额）、`:217-255`（worker 池上限）；`dispatcher_test.go:253`、`:316` |
| 多账号运行管理 | 未实现 | `client.go:44` 单连接；`docs/plan.md:39,46` |
| 消息段构造器（at/at_all/reply/face）与 `delete_msg` 撤回 | 已测试 | 构造器 `internal/message/message.go:22-40`、`pkg/plugin/sdk/segment.go:7-25`；撤回 `internal/adapter/onebotv11/client.go:345-353`、`pkg/plugin/sdk` 的 `Sender.DeleteMessage`/`Context.Recall`；插件作用域与能力门控 `internal/plugin/manager.go`（`scopedSender`） |
| 撤回能力门控与插件代次校验 | 已测试 | `internal/plugin/manager.go`（`scopedSender.checkAlive`/`DeleteMessage`：未声明 `messages` → `ErrCapabilityRequired`，停止后 → `ErrNotRunning`）；`internal/plugin/manager_test.go:230,254,280` |
| 渲染器 pprof / goroutine 快照 | 已测试 | `go-render/internal/observability/pprof.go` + `pprof_test.go`（默认关闭，仅回环） |
| 顶层控制面 / 管理 API | 部分实现（只读） | `Otonashi` 无可写的管理 API；新增默认关闭、仅回环的只读 `/healthz` 与 `/status`（`internal/observability/status.go`，由 `internal/app/app.go` 的 `Run` 启停）；另有可选回环 pprof（`pprof.go:29-76`）；`docs/plan.md:39,46` |

### 10.6 `logier.jrys` / `logier.sign` / `logier.marry` / `logier.suangua` / `logier.tarot` / `logier.emojihub` / `logier.hello` / `logier.cpmaker` / `logier.customapi` / `logier.help` / `logier.welcome` / `logier.exit` 原版业务源码差异（2026-11-16 补充）

| 项 | 当前状态 | 兼容判定 |
|---|---|---|
| 命令正则 | 各插件与指定原版文件逐项一致；算卦与塔罗登记 JS/Go 末尾换行差异 | 只证明命令一致，不宣称完整行为对等 |
| 旧 Redis 键与数据 | 原版 `Yunzai:logier-plugin:*` 与 Go SDK 命名空间、JSON 字段、账号维度不同；当前无迁移 | 迁移与账号映射方案未决；本轮未读取或迁移真实旧数据 |
| 无历史首次悔签 | 原版立即消耗当日额度；Go 首签不消耗 | 未决兼容差异，本轮不改 |
| 签到同分排名 | 原版共享名次；Go 按用户 ID 破同分并排不同名次 | Go 确定性规则是既有明确规范，不静默撤销 |
| 今日老婆同日检查顺序 | 原版先查群成员再判断同日；Go 先读同日记录并直接复用，群成员后端不可用也不影响复用 | Go 版明确改善；原版查询失败或候选为空时无友好分支 |
| 今日老婆成员排除 | 原版排除机器人、请求者与历史硬编码 `2854196310`；Go 排除机器人、请求者，不引入该硬编码，并按用户 ID 去重 | 生产默认不携带历史专属规则；如需复刻需另行决策 |
| 今日老婆卡片 | 原版远程 QQ 头像/HarmonyOS 字体 + Puppeteer；Go 安全模板、纯内联 CSS、离线寄语，展示成员名、QQ、日期与状态 | Go 安全与离线规范；渲染失败原版只记录日志不发回复，Go 发完整文本 |
| Go 新增/明确行为 | 累计天数、账号隔离、私聊跳过群榜、离线寄语、安全模板、文本降级、并发保护与群榜故障降级 | 保留既有规范；逐项证据见 `docs/logier-source-comparison-2026-11-16.md` |
| 算卦无历史首次悔卦 | 原版先抽占位再重抽（2 次随机）并消耗额度；Go 只抽 1 次，直接写 `re_drawn=true` | 最终“新卦+已消耗额度”等价；随机调用次数不同，不伪称逐调用一致 |
| 算卦同日写回 | 原版同日普通算卦仍重写同值；Go 仅状态变化时写 | 最终状态契约一致，写入次数不同 |
| 算卦问题文本 | 原版只剥 `算一卦/算卦`，悔卦文本会漏进“心中所念”；Go 剥四种前缀并做 120 字符截断 | 修复原版漏剥；截断为 Go 展示策略 |
| 算卦卡片 | 原版 HTML 有卦文，但截图目标只有随机装饰图 `.tu img`；Go 560×900 完整卦文卡片 | 有意修复原版截图错误；原版预备消息/10 秒撤回未复刻 |
| 算卦正则边界 | JS `$` 允许末尾换行命中；Go RE2 `$` 不命中 `算卦\n` | 已测试登记，不用改写正则掩盖 |
| 塔罗命令与优先级 | 原版 `Tarot.js` 三条 `^#?(塔罗牌\|塔罗)(.*)$`、`^#?(占卜)(.*)$`、`^#?(彩虹塔罗牌)(.*)$`，priority 5000；Go 逐字移植为三个规则 ID | 命令/优先级一致；群私聊都可用，无原版私聊限制 |
| 塔罗数据 | 原版 `data/tarot.json` 98,786 B、1.2 版、78 张；Go 逐字节内嵌并校验版本/键完整/0..21 大阿尔卡那/22..77 四花色/十类必填字段 | 数据内容一致；Go 在加载时拒绝损坏表，原版直接使用 |
| 塔罗抽牌 | 原版单牌 `Math.random()*78`、彩虹 `*22`、三牌 `do…while` 重抽到三张对象不重复；Go 单牌/彩虹一次选牌、三牌部分 Fisher-Yates 无放回，每张独立正逆位 | **有意替换**三牌重抽循环：结果同样无重复，但随机调用次数与顺序不同；不伪称逐调用一致 |
| 塔罗问题与输出 | 原版把问题交给 GPT；Go 剥四条前缀、压平单行、60 rune 摘要，只用于展示；离线卡片 640 px，单牌/三牌/彩虹三种页眉，三牌逐页 `1/3` 并附“本次抽取三张不同的牌，每张分别解读”普通用户文案，问题卡注记“仅作展示，不据此生成个性化解读。” | 不迁移 GPT/个性化解读；formations、变量名与迁移说明只留在源码对照/报告，不进入用户卡片 |
| 塔罗素材与远程依赖 | 原版 Gitee 远程牌面、Puppeteer、远程 HarmonyOS 字体、可选 GPT；Go 纯内联 CSS/系统字体，无图片/脚本/字体/公网 | **明确离线差异**；原版 22 张 webp 未核验、未使用，不宣称牌面对等 |
| 塔罗正则边界 | JS `$` 允许末尾换行命中；Go RE2 `$` 不命中 `塔罗\n`/`塔罗牌\n`/`占卜\n`/`彩虹塔罗牌\n` | 已测试登记，不用第二条正则掩盖 |
| 塔罗交付与降级 | 原版单牌/三牌先发“正在为您抽牌…”预备消息（`recallMsg: 10`），三牌用 `common.makeForwardMsg` 合并转发；Go 不发预备消息、不撤回、不合并转发，群聊仅第一页 At、三牌三图、所有页先渲染成功再发送，任一页失败/无 renderer/>8 MiB 整段文本回退 | 交付形态有意不同；不发送半套图；fake WS + 真实 Edge 证据，无真实 QQ |
| 表情包规则与索引 | 原版 23 条规则、21 类索引；Go 有序表 + 内嵌索引，顺序/大小写/别名一致 | 规则集合一致；实现避免 Go map 随机 |
| 表情包素材 | 原版本地 resources + 远程 `BASE_URL`；Go 默认无素材、无公网、无占位图；`plugins.emoji_library_root` 是默认根，`plugins.emoji_library_roots` 可把机器人账号映射到独立只读快照 | **默认只发“素材暂不可用”**；显式配置后才用本地素材，缺分类有专门文本，不回退占位图；显式空账号得到“当前账号没有可用的表情素材”，不借其他账号；真实 21 类图库未随附、未迁移 |
| 本地图库加载契约 | 原版按旧 `EmojiPath`/实例目录读文件并可远程拼 URL，无显式预算模型；Go 只打开绝对根下固定 `manifest.json` 与所列规范相对路径，`os.OpenRoot` 防越界；version 1、manifest ≤1 MiB、≤256 唯一文件、单图完整解码 ≤8 MiB/4096/8Mi/64 帧；所有实际加载快照聚合原始图片 ≤64 MiB，同 `filepath.Clean` 根共享只读一次；严格 JSON 拒绝未知字段/重复键/尾随内容；任一无效整份失败并定位配置项/账号；加载后不读盘，更新需重启；无 watcher/下载/写回；账号表只在 `app.New` 建立 | 默认离线；fixture 只证明快照与发送链路，不证明真实图库迁移；根外 junction 已用真实 Windows junction 实测被拒，根内绝对 junction 也被 `os.Root` 拒绝（属允许限制，不放宽）；符号链接越界测试因 Windows 权限 SKIP，不能报告为已验证通过 |
| 表情包输出边界 | 原版直接把 provider/网络返回值交给协议端；Go 只接受 `base64://` 内联 PNG/JPEG/GIF（解码 ≤ 8 MiB、边长 ≤ 4096、≤ 8 Mi 像素、GIF ≤ 64 帧且帧像素总和 ≤ 8 Mi 像素），完整解码后才重建仅含 `file` 的图片段 | 拒绝 URL、`file://`、磁盘路径、其他 scheme、非法 base64、损坏/截断图片；失败只发固定文本，不泄露来源或内部错误；旧版“文件头即成功”的缺口已修复 |
| 表情包自定义与黑名单 | 原版 custom 概率路径可绕过黑名单；Go 自定义先查黑名单 | 有意修复原版绕过；旧 `Emojiindexs` 不读取，只映射 `categories` |
| CP 命令与优先级 | 原版 `^#?(今日cp\|今日CP\|cp生成\|CP生成)$`、priority 5000；Go 逐字移植 | 命令一致；私聊在 Go 中明确提示只能群聊，原版依赖 `e.group` 实际不可用 |
| CP 抽取 | 原版先 `getMemberMap`，排除机器人、请求者与硬编码 `2854196310`，`Math.random()` 选一人 | Go `GroupMemberLister`，排除机器人/请求者、明确其他群成员、按 ID 去重排序，不携带硬编码排除账号，随机后可注入并归一化负数/大数 | 抽取池与 Go 的既有老婆规范一致；不声称与原版候选集合完全一致 |
| CP 状态 | 原版 Redis `Yunzai:logier-plugin:g<group>:<user>_cp`，JSON `marry/time/isRe`；先查成员再判日期 | Go `cpmaker:<account>:<group>:<user>`，`version/date/partner_id/partner_name`；先读同日记录，有效即复用且不查成员；只保存展示快照，对象退群/改名不自动替换；发送失败重试复用 | 键与字段不兼容旧数据；同日复用、快照与重试语义是 Go 明确行为；账号隔离为 Go 新增 |
| CP 日期 | `new Date().toLocaleDateString('zh-CN')`（如 `2026/11/16`） | 本地 `YYYY-MM-DD` | 表达不同但同为本地日历日；跨日重抽已测试 |
| CP 输出 | 原版把清洗后的两个名字拼到 `api.xingzhige.com/API/cp_generate_2/` 并只发远程图片 | Go 480×640 纯内联 CSS 卡片，无远程图片/头像/字体，渲染失败或超 8 MiB 转完整文本 | **明确离线差异**；原版接口未调用，不能宣称图片效果对等 |
| CP 名称清洗 | 原版白名单 ASCII/CJK/CJK 标点/全角，空值 `七娃`，截 6 字符 | 同白名单、同回退、同 6 字符上限；空白也回退，群名片优先 | 语义一致；按 rune 截断与空白回退是 Go 明确细节 |
| CP 失败与并发 | 原版 catch 后 `return false`，无并发保护；损坏 JSON 抛错后静默 | 无候选/查询失败/存储失败分别固定提示；损坏/未知版本记录按无记录修复；按键锁覆盖读—判—抽—写，渲染在锁外；保存成功后发送失败不重抽；仅单进程锁 | Go 新增可诊断失败、修复、重试与并发；旧 Redis/真实 QQ 未验证 |
| Hello 命令与短语 | 原版 `^(早上好\|晚上好\|早安\|晚安\|早\|睡觉了\|中午好\|午安\|上午好\|下午好)$`、priority 4999；Go 逐字移植 | 命令一致；处理器额外要求整条消息只含 text 段并整串命中，避免图片/At 借拼接文本进入 |
| Hello 问候内容 | 原版调用 GPT，`GPTKey` 未配置直接 `return false`，源码无离线语料 | Go 五时段各 4 条原创中文语料，**不是原版文本**；不声称文案或上下文对等，GPT 配置/模型/在线失败策略未迁移 |
| Hello 时段 | 原版 `getTimeOfDay()` 四桶：0–5 凌晨、6–11 上午、12–17 下午、18–23 晚上 | 沿用四桶；`noon` 因原版无中午桶而同时接受上午/下午；错位时追加“现在是<period>”提示，属 Go 明示差异 |
| Hello 回复形态 | 原版文本回复（依赖 GPT）；Go 群聊 `At+文本`、私聊纯文本，无图片/头像/网络 | 离线规范；真实 QQ 未验证 |
| 自定义图片命令的触发 | 原版由 `CustomApi.CustomApi[].FunctionName` 拼成正则，handler 用 `^keyword$` | Go 不读 `FunctionName`、不拼正则：`commands[].command` 是完整文字，成对精确比较，`a.b`/`A+B` 当字面 | 有意收窄：命令里的正则元字符不再有特殊含义，避免“配置即代码”的注入面 |
| 自定义图片命令的素材 | 原版配置里的 `imageUrls` 经 `getRandomUrl` 随机取远程图 | Go 只用 `category` 指向本地图库快照分类，随机取一张并复用 `emojiImageVerifySegment` 重建最小内联 image | **明确离线差异**；远程图源/下载器未迁移；临时夹具不能报告为真实图库迁移完成 |
| 自定义图片命令的配置边界 | 原版无预算与字段校验，配置随插件读入 | Go `commands` 原始 JSON ≤32 KiB、≤32 条、command/category 各 1..64 rune；拒绝首尾空白/控制字符/空字段/错误类型/重复命令/未知或重复字段/保留命令 `#图片指令`/trailing JSON；`[]` 明确清空；畸形整份失效且不回复 | 有意加固：畸形配置不会半套生效，也不会吞掉非目标消息 |
| 自定义图片命令的层级与开关 | 原版实例级配置 | Go `plugins.settings.logier.customapi` defaults/user/groups 浅覆盖，`commands` 整字段替换；`enabled` 仅 JSON boolean 生效，畸形保持默认 true，`null` 因 Go bool 零值为 false | 分层语义与其它切片一致；`null` 语义已注释+测试，不静默改成 true |
| 自定义图片命令的目录与帮助 | 原版无 | Go 保留 `#图片指令`，回复只列当前层可服务字面命令（≤32 行）+“共 N 条”，四种空态按原因分开（无配置/无素材/全部重名/重名+缺素材混合）；帮助菜单同名条目与目录/handler 共用同一可用判定（`classifyCustomAPICommands`），既未保留又有可服务命令时才出现 | Go 新增；条目可见时帮助菜单仍为单页 1278 px，默认无图库构建 5 组 17 项 1 页 1278 px；`priority` 不是冲突防护，装配层注入 `MessagePatternClaims` 才是 |
| 帮助命令别名 | 原版 `^#?(logier\|鸢尾花\|yuanweihua\|iris\|鸢尾\|yuanwei)(帮助\|help\|指令\|菜单\|命令)$`；Go 逐字移植 | 60 种合法组合与大小写/空格/双 `#`/尾随文本反例均测试；命令一致不等于完整行为对等 |
| 帮助菜单内容 | 原版静态 20 条，与实际运行插件无关；Go 由 app 注入运行+分层 enabled 快照，只列真实 Go 切片 | 未迁移的天气/定时图/保存表情包不出现；塔罗三条已迁移且群私聊可见；`#图片指令` 条目仅在该切片运行、当前层启用且确有可服务命令/素材时出现（app 侧对 `logier.customapi` 用 `CustomAPIHelpVisible` 窄判定，未命中时不会提前判定为可见）；动态卸载立即消失、设置重载下一事件生效；未加载图库且无账号选择器时写“默认构建无真实素材”；有图库写本地图库文案；按账号选择器判定当前账号无素材时写账号级“当前账号没有可用表情素材，相关表情命令只返回文字说明”，不沿用旧默认/占位图，也不再硬编码“永远没有素材” |
| 帮助主题与配置 | 原版 `Help/Helptheme.js`、`resources/help` 背景/icon、DIY/实例 `helpCfg`/`helpList`；Go 已复刻 `resources/help` 默认主题版式与本地素材，仍只迁移 `enabled` 开关 | 默认主题的角色图/底纹/icon sprite/三列/金色分组已 `//go:embed` 为 data URI；`HelpTheme.js` 的 DIY/实例主题切换未迁移；Go 新增空态、长条目截断、主人/群聊场景过滤 |
| 帮助卡片 | 实际处理器导出 7 例帮助 + 5 例账号（`style-20261117/help-render-requests.json`、`help-account-render-requests.json`）；真实 go-render + Edge 157 `-allow-network=false` 渲染 12 张 PNG，全部 200 且 < 8 MiB：正常/图库/图库指令/账号 10/11/12/13 为 825×1278，空/长 825×620，长目录两页 825×1288 + 825×704；默认 5 组/17 条/7 行；页脚 1/1 或 1/2、2/2 | 原版 825 px 三列、`help-main.png` 角色图、`help-bg.jpg` 底纹、`rgba(6,21,31,.5)`+blur(3px) 面板、`#ceb78b` 分组/命令、40 px icon sprite、6 组/12 行/1500 px 有界分页替换旧 640/1433 固定 106 px 版式；`#图片指令` 可见仍单页 1278 px；真实 DOM 断言的 `TestHelpCardGeometry` 已适配 `#ready`/`.container`/`.cont-box`/`.copyright`，本轮用 7 例新请求在真实 Edge 下 7/7 PASS（2.39s，`help-geometry-current.json`），分组不重叠、末组早于说明、说明早于页脚、内容/页脚在卡片内、无横向越界；属真实浏览器证据，不是真实账号证据。旧 batch10 的 640×1433 八图是历史版式，不能用于证明本轮版式 |
| 通知 sender 身份归属 | OneBot notice 的根 `sender` 不保证带 `user_id`；部分实现另附 `member` | Go 仅当根 sender 自带 `user_id` 时信任其昵称/名片；缺失时丢弃，再仅用 `user_id` 一致的 `member` 重建；一致根 sender 名称优先、member 只补空字段 | 未绑定昵称不再被 member 身份“背书”；新增解码回归与 fake WS 欢迎/退群文本断言；仍无真实 QQ 证据 |
| 退群通知身份名称 | 原版 `card_old || nickname || card`；标准 OneBot notice 不保证 `member`，部分实现附扩展对象 | Go 仅接受 `member.user_id` 与事件 `user_id` 一致的 `card_old`/`nickname`/`card`；最小载荷直接数字 ID；错身份名称不透传 | 名称优先级保留，身份边界更严格；不查询已退成员 |
| 进退群头像 | 原版两项均回复 `q1.qlogo.cn` QQ 头像；welcome 还带 At | Go welcome `At+文本`、exit 纯文本，均无头像/图片/文件/公网 | **明确离线差异**；不制造“头像已迁移”或真实 QQ 截图结论 |
| 进退群开关与账号隔离 | 原版无 `enabled`；welcome 冷却键 `Yz:newcomers:<group>` 无账号维度；exit 无冷却 | `plugins.settings` 分层 enabled 默认 true；welcome 键 `welcome:<account>:<group>` TTL 30s，读写判加引用计数锁，发送在锁外；exit 无冷却 | Go 新增开关、账号隔离与单进程并发保护；不声称跨进程原子 |
| 进退群失败与测试 | 原版 Redis get/set 异常直接抛出；无自动化 | 存储不可用/读/写失败不发送并返回可诊断错误；先写冷却再发送，发送失败仍消耗；fake WS 覆盖标准最小 notice、查询回退 ID、TTL 边界、并发、隔离、无图片、退群不查询 | Go 验证闭环；旧 Redis/真实 QQ 未验证 |

| 真实业务卡片（2026-11-16） | 实际插件 HTML 经 `TestChromedpSmoke` + Edge 生成十张 PNG；收口输出 `[workspace]\音无\verification-logs\logier-cards-20261116-171218`；运势/签到/老婆 CSS 480×700/480×620/480×640，2x PNG 960×1400/960×1240/960×1280；算卦 560×900，2x PNG 1120×1800 | 已逐张目视检查中文、卦爻换行、重复提示、底部与溢出；长昵称/长问题与印章重叠已用 84px 右内边距修复，最长坤卦描述页脚完整。七张既有卡片与基线逐字节相同；三张算卦 885486/907954/991194 字节，均 < 8 MiB。属于真实浏览器证据，不是真实账号证据 |
| 有效超 8 MiB PNG | `jrys_e2e_test.go`/`sign_e2e_test.go`/`marry_e2e_test.go` 使用可解码 2048×2048 PNG，经真实 HTTP 客户端、应用桥接、SDK 门面与插件回复 | fake OneBot WS 收到完整文本和“渲染图片超过 8 MiB”提示；不能用 fake WS 代替真实 QQ |
| 回复与失败处理 | 原版预备回复/撤回、远程资源及异常路径与 Go 单卡片/文本降级不同 | 文案与流程兼容是否继续收口未决；真实 QQ 不在该静态对照证据内 |

### 10.7 `deer.core` 原版 `yunzai-plugin-deer-pipe` 差异（2026-11-16 补充）

| 项 | 当前状态 | 兼容判定 |
|---|---|---|
| 命令正则 | 个人四命令 `^(🦌\|鹿)$`、`^补(🦌\|鹿)[0-9]+$`、`^戒(🦌\|鹿)[0-9]*$`、`^看(🦌\|鹿)$` 与 `apps/core.js:12-33` 一致；榜单 `^(🦌\|鹿\|戒🦌\|戒鹿)榜$` 与 `apps/leaderboard.js:13-18` 一致；`^帮(🦌\|鹿)` 与 `core.js:29-32` 一致；好友三条与 `apps/friends.js:14-27` 一致 | 命令与源码一致；Go 另有统一目标解析与精确 ID 校验 |
| 状态模型与账号隔离 | 原版单键 `Yz:deer_pipe:core:sign`、无账号维度；Go 为 `deer:month:<accountID>:<YYYY-MM>` 单键月记录，同账号跨群/私聊共享。好友原版全局 `Yz:deer_pipe:core:friends`；Go 为 `deer:friends:<accountID>:<ownerID>` | Go 有意改变存储结构与隔离维度；旧数据未迁移 |
| 月份与跨年 | 原版只存 `lastSignMonth`（1–12），跨年同月可能不重置；Go 用 `YYYY-MM` | **修复**原版跨年缺陷 |
| 补签已有多次 | 原版 `core.js:88-90` 无条件覆盖为 1；Go 已有正次数保持不变 | **有意修复**，不减少用户已有次数 |
| 非法日期 | 原版 `core.js:129-133`、`:162-166` 静默 `return`；Go 明确提示且不写状态 | **修复**，避免无反馈 |
| 撤销语义 | 原版当天减一最低 0、过去清零（`core.js:94-102`、`:170`）；Go 同 | 主路径一致；Go 对 0/未来/解析失败给出提示 |
| 查看 At 成员 | 原版 `getMemberMap()` 找不到成员后解构 `undefined`；Go 区分“不在本群”“信息查询失败”“后端不可用” | **修复**原版异常路径 |
| 同一用户同日累计 | 原版非补签非撤销每次 `+1`；Go 同 | 一致 |
| 排行榜参与集合 | 原版按 `lastSignMonth` + 当前群成员过滤，零记录用户也可入榜；Go 按当前账号/月/群成员 + 月记录存在过滤，零合计可入榜，完全无记录不创建 | 数据模型不同但语义对齐 |
| 排序与同分 | 原版只按 `sum` 升/降序，未显式破同分；Go 总数后按用户 ID 升序，名次不同 | **Go 确定性规则**；既有 logier 同分规范延续 |
| 榜单长度 | 原版 `leaderboard()` 把完整列表交给 HTML；Go 完整排序后取前 20，注明总人数与区间 | **Go 行为差异**；卡片与文本都不称完整榜 |
| 成员昵称 | 原版 `card \|\| nickname`；Go 名片优先、昵称兜底、最后用户 ID 文本 | 展示更稳健，语义一致 |
| 损坏月记录 | 原版无校验，损坏形状可能继续写；Go 18 类损坏样本均拒绝并保持原字节 | **修复**，防止清掉其他用户数据 |
| 并发 | 原版读—改—写无锁；Go 月份键引用计数锁覆盖同月所有用户，渲染/查询/发送锁外，快照隔离；好友键锁保护 owner 列表 | Go 规范；仅承诺单进程同步 |
| 计数边界 | 原版 JS 数字可继续增长；Go 单日/月合计在赋值前检查 `MaxInt64`，拒绝不写；`>99` 仅展示 `x99+` | Go 边界与展示策略 |
| At 精确解析 | 原版直接使用 `e.at`；Go 覆盖 string/int/uint/float/json.Number，拒绝小数、NaN/Inf、≥2^53 float、溢出、非正数与未知类型 | **修复**静默截断风险 |
| 好友授权 | 原版 `friends.js:93-105` 用全局对象 `owner -> trusted[]`，A 添加 B 表示 B 帮 A；`helpLu` `core.js:233` 用 `String(...).includes(actor)`，存在子串误授权 | Go 每 owner 独立键、精确 `int64` 集合；**修复误授权** |
| 好友列表 | 原版按群成员过滤，0 人回复“暂时没有🦌友”，私聊依赖群上下文；Go 明确本群/总授权，查询失败不等于没有，私聊展示全部 ID，超过 20 人取前 20 并注明范围/总数 | Go 增强；同名用 ID 区分，完整授权不删除 |
| 帮鹿 | 原版 `helpLu` 授权后直接 `sign(target, day)`，无群成员校验、无每日额度；Go 精确授权，群聊校验目标成员，私聊不查成员；每条有效命令 +1，未授权不建月记录/不渲染 | 主路径迁移；**修复子串授权**；无额度是源码事实 |
| 帮鹿并发 | 原版无锁；Go 唯一双锁顺序“好友键锁 → 月份键锁”，授权读取到月份保存期间持好友锁；绝交只持好友锁，无反向路径 | 单进程顺序；撤销等待/撤销后拒绝/撤销前已保存成功的语义已测 |
| 渲染与素材 | 原版 Puppeteer + `check@96x100.png`（3,175 B）+ `deerpipe@100x82.png`（13,987 B）+ MiSans（8,073,152 B）；Go 纯内联 CSS/SVG、系统字体、700 CSS 宽、`#ready` | 未复制任何原版素材；字体 8,073,152 B **小于 8 MiB**，但体积仍大，继续不引入；离线无公网 |
| 真实业务卡片 | 12 例真实处理器 HTML 经真实 `go-render` + Edge `157.0.4341.46` 生成 PNG，输出 `[workspace]\音无\verification-logs\deer-cards-20261116-batch3`；deer 12/12 + logier 10/10，22/22 子测试 PASS，无 skipped；纯 deer 18.68s、整体 18.793s | 真实浏览器证据，不是真实账号证据 |
| 好友与帮鹿迁移 | 原版 `apps/friends.js`（物理 189 行）提供添加/绝交/我的鹿友，`core.js:209-251` 提供 `帮鹿`；Go 已实现并测试 | **已迁移**；旧 Redis 迁移仍是待办 |
| 旧 Redis | 原版 `Yz:deer_pipe:core:sign`、`Yz:deer_pipe:core:friends`；Go 键与 JSON 不同且无迁移 | 本轮未读取或迁移真实旧数据 |
| 能力与装配 | `deer.core` 声明 `messages`/`storage`/`render`，普通 app 默认装配；`DisableBuiltinPlugins` 继续隔离全部业务插件 | 缺能力仍注册失败并报插件 ID |

---

## 11. 本矩阵的验证状态

### 11.1 读代码得出（本批次直接 Read/Grep/Glob 核对）

- 适配器：事件解码、WS 连接/重连/心跳、echo 配对、出站 `send_msg`/`delete_msg`、错误类型——`internal/adapter/onebotv11/`、`internal/event/`、`internal/message/`。
- 插件运行时：规则/accept/会话/任务/动态启停/权限/冷却/能力门控/稳定性索引/插件作用域发送器——`internal/plugin/`、`pkg/plugin/sdk/`。
- 渲染：客户端重试/分类/降级、服务端池/队列/崩溃恢复、provider 注册表、指标、HTTP 校验与错误映射——`internal/render/`、`go-render/internal/`、`go-render/pkg/render/api/`。
- 存储：SQLite/Redis/legacy adapter 错误分类与作用域——`internal/storage/`、`internal/plugin/storage.go`。
- 配置：加载/校验/分层设置/热更新——`internal/config/`、`internal/pluginconfig/`、`internal/app/app.go`。
- 四条已知差异的代码路径与 recover 分布（全仓 `recover()` 计数）。
- 测试映射：通过对各 `*_test.go` 的函数名与行号扫描建立；标「已测试」的项均能指到对应测试函数。
- 真实浏览器：2026-11-16 使用指定本机 Edge 运行 `TestChromedpSmoke`，基础冒烟 PNG 为 640×400；Batch 8 先分两轮跑 logier 20/20、help 5/5 + deer 12/12，后于 2026-11-17 同批复跑 37/37（`batch8-final-20261117`）。2026-11-17 Batch 9 用最终处理器请求一次渲染 24 logier + 12 deer + 6 help = 42/42 PASS（测试 35.47s），日志 `verification-logs/batch9-20261117/browser-smoke-batch3-final.log`，输出 `cards-batch3-final/`：30 张既有卡（13 非塔罗 logier、12 deer、5 旧 help）与 `batch8-final-20261117` **逐字节相同**；7 张旧塔罗因自然化文案/高度变化、4 张新塔罗（混合正逆位三页、彩虹 0）与 1 张图库帮助卡新增，全部 < 8 MiB。塔罗几何 `TestTarotCardGeometry` 11/11 PASS（6.64s，`tarot-geometry-batch3-final.json`），帮助几何 `TestHelpCardGeometry` 6/6 PASS（3.53s，`help-geometry-batch3-final.json`）；两者都把说明/页脚重叠界线从说明顶部收紧到说明底部（0.5 px 容差），实际间距塔罗 8.00 px、帮助 6.00 px。新图逐张目视；旧图沿用逐字节复用结论。同批 `TestChromedpEgressRealBrowser` 拒绝时 HTTP 0/WS 0、允许时 HTTP 1/WS 2，`TestChromedpInlineCardStillRenders` 通过。中文字体、分页、底部和溢出已人工目视检查。
- 2026-11-17 Batch 10 只改动帮助目录（新增 `#图片指令`），因此只重导出帮助请求：`verification-logs/batch10-20261117/help-render-requests-batch10.json`（8 例），真实 Edge `TestChromedpSmoke` help 8/8 PASS（7.91s，输出 `cards-batch3/`），`TestHelpCardGeometry` 8/8 PASS（4.42s，`help-geometry-batch10.json`）：`help-normal`/`help-library-normal`/`help-empty`/`help-long`/`help-max-1`/`help-max-2` 六张与 batch9 `cards-batch3-final` **逐字节相同**；新增 `help-customapi-1`（640×1376 CSS、1280×2752 PNG、477023 B）与 `help-customapi-2`（640×560、1280×1120、305326 B）已逐张目视，页脚 `v0.1.0 · 1/2`、`2/2` 正确，无裁切/溢出。logier/deer 请求本轮未重跑，仍以 batch9 的 24+12 证据为准。
- 2026-11-17 Batch 11 增加“内置命令冲突保留”与门禁产物隔离，不改变任何帮助卡片布局：重新导出 `verification-logs/batch11-20261117/help-render-requests-batch11.json`（8 例，46,898 B），与 batch10 文件 **SHA-256 相同**（`25B9D169AFF7E6EA00BE28746DA68DD1C0D4FD54BDFAD5D56078E07988D8E5CC`），因此没有重跑 42 张图、继续引用 batch10 的 PNG 与几何 JSON。“仅冲突时隐藏、混合层重新可见”由普通 app + fake render 的真实 HTML 断言证明（`customapi_reserved_e2e_test.go`），不是浏览器截图证据。
- 2026-11-17 Batch 12 增加按机器人账号图库：帮助 8 例请求重新导出为 `verification-logs/batch12-20261117/help-render-requests-batch12.json`（46,898 B），SHA-256 仍与 batch11 **相同**；另导出账号代表请求 `help-account-render-requests-batch12.json`（10/11 覆盖、12 显式空、13 默认回落）。10/11 的第 1 页与 batch10 `help-customapi-1` 逐字节相同，13 因无默认根回落图库也相同，12 与 `help-normal` 逐字节相同——后者正是 Batch 13 修正前的错误语义，不能作为修复通过依据，故未新渲 PNG/几何，继续引用 batch10 的 `cards-batch3/` 与 `help-geometry-batch10.json`。该机本轮无 Edge，报告不声称重跑浏览器；双账号真实 `send_msg` 由普通装配 `account_library_e2e_test.go` 证明（fake OneBot，不是真实 QQ）。
- 2026-11-17 Batch 13 账号帮助三态：`help.go` 增加“账号无素材”第三态与不可变目录，选择器答案覆盖旧 `EmojiLibrary` 布尔、不回落默认根/占位图；普通装配逐页断言 notice、真实 `send_msg` 目标与单段 text。请求重导出：旧 8 例仍 46,898 B/SHA `25B9D169…E5CC` 且逐例 HTML 相同；账号 7 场景（10/11 有图库两页、12 显式空、13 无默认未映射、12 空菜单）为 `help-account-render-requests-batch13.json`（41,357 B），10/11 两页与 batch10 customapi 两页逐字节相同，12/13 无素材页 4,715 字符/SHA 前缀 `1172A044B171B044`，不再等于 `help-normal`。本机六处 Edge/Chrome 路径全部缺失，未重跑浏览器，账号无素材卡的视觉/几何未验证；不得把旧 `help-normal` 图冒充修复后证据。
- 2026-11-17 Batch 14 签到/帮助原版样式还原：`sign_card.go`/`sign.go` 改为原版 800 px 白底圆角、浅蓝渐变头栏、80 px 圆形头像、蓝色问候/昵称、居中日期、760×428 本地插画、灰色斜体寄语、浅灰底栏；短昵称 720 px、长昵称 780 px。`help.go` 改为 825 px 三列、原版 `main.webp`（alpha 渐隐为 `help-main.png`）与 `bg.jpg` 顶裁、50 px 标题、深色半透明分组、`#ceb78b` 金色命令/分组、40 px `icon.png` sprite、6 组/12 行/1500 px 分页、页脚 `Otonashi · 音无`。素材全部 `//go:embed` 为 `data:` URI，无 `http(s)`/`file:`/`../`；帮助请求体约 3.11 MB，低于 go-render 默认 4 MiB。真实 `go-render` + Edge 157 逐例 `POST /v1/render` 200：签到 4 张（`sign-normal`/`sign-repeat`/`sign-private`/`sign-long-nickname`，800×720/780 CSS）、帮助 7 张、账号 5 张；输出 `verification-logs/style-20261117/cards`，已逐张目视头栏、日期、插画、寄语、面板、三列、页脚与裁切。缺项：参考签到插画“和服少女红伞樱花”不在本地 `resources/gallery`，使用原版默认 `114388636.webp`；真实 QQ 头像未请求，用昵称首字；HYWH-65W/NZBZ 商业字体未内嵌；帮助角色图渐隐/页脚对比度与原版仍有差异；主题/DIY 仍未迁移。浏览器证据不是真实 QQ 展示证据；本轮未向 QQ 发送新版卡片。
- 2026-11-17 M0 契约回放第一切片：`Otonashi/internal/contractreplay` 新增版本化 manifest（`SchemaVersion=1`）、严格加载与 `*SchemaError`、全字段规范事件、精确数字比较、真实 decoder/插件管理器/调度器/内存存储/真实 OneBot 客户端执行器，以及本地 `httptest`+`coder/websocket` 假 OneBot wire。三份清单共 37 例（decoder 6、core 16、B1 插件 15），`RunManifest` 每例 45s，只有 `PASS` 计成功，`NOT_RUN`/`ERROR` 均非零。`cmd/contract-replay` 支持可重复 `-manifest`、确定性 JSON（无时间戳/随机数）、stderr 摘要与 `-json` 0600，退出码 0/1/2；`internal/contractreplay/product_test.go` 仅做 `config.Load → app.NewWith(DisableBuiltinPlugins + system) → 假 OneBot` 的薄装配。边界：只启用 `synthetic + static-spec + synthetic-complete`，无历史日志脱敏 manifest、Node 黄金差分、真实 QQ、真实图库或完整 built-in 装配；除 `send_msg`/`delete_msg` 外动作未覆盖。详见 `docs/contract-replay-m0.md`。
- 2026-11-17 M0 门禁补修与 CLI 自动回归：`profiles.go` 闭合 profile/transport/trace 注册表；`synthetic-complete`+`missing_fields`、decoder 静默/空断言、非 silent 空断言在加载期报 schema 错误；`unresolved` 差异固定 `NOT_RUN`（exit 1，理由含 `unresolved differences`）；Dispatcher 汇总错误去重、独立错误记 `Stage:"dispatcher"`、panic 用稳定哨兵映射 `handler.panic`；harness 以 cancel、客户端退出信号与 5s 有界 join 关闭，清理超时计 `ERROR`。`cmd/contract-replay/main_test.go` 在临时目录构建一次真实二进制，覆盖 37 例两次稳定、改错 expected→exit 1 含 `case_id`/差异路径、缺文件/坏 JSON→exit 2、四类元数据变异永不 PASS；`product_test.go` 复用 `b1/system/recall/master-wire` 的事件/策略/`expected.actions`，以 `App.Run` 的 dispatcher drain 为完成屏障并共享 `CompareObservation`。37 例 stdout 仍为 SHA-256 `4CC78E68…6A26`（28,394 B）；边界不变，无新依赖、无 SDK 行为或 bench payload 变化。
- 原版业务源码：2026-11-16 只读逐行核对 `Jrys.js`（223 行）、`Sign.js`（192 行）、`marry.js`、`SuanGua.js`（237 行）、`Tarot.js`（275 行）、`EmojiHub.js`（37 行）及 `utils/getdate.js` 的 `getemoji`/`getRandomUrl`，并核对四份 data 文件（含 `tarot.json` 98,786 B/SHA-256）的字节与哈希；完整对照见 `docs/logier-source-comparison-2026-11-16.md`。
- 原版 deer 源码：2026-11-16 只读核对 `apps/core.js`（物理 251 行，规则 `12-33`、`sign()` `56-110`、`makeupLu` `125-149`、`withdrawalLu` `151-173`、`viewLu` `175-207`、`helpLu` `209-251`）、`apps/leaderboard.js`（物理 79 行，规则 `13-18`、`getRankData()` `22-42`）、`apps/friends.js`（物理 189 行，规则 `14-27`、`add` `74-119`、`del` `121-166`、`my` `168-188`）、`utils/core.js`（139 行，`IMG_W=700`/`BOX_H=100`/`IMG_H=BOX_H*(cal.length+1)`）、`utils/redis-util.js`（127 行）、`utils/common.js`（5 行，仅 `isNumeric`）、`constants/core.js`（15 行，状态键 `12`、好友键 `15`）、`model/leaderboard.js`（18 行）与 `leaderboard.html`；素材 `check@96x100.png` 3,175 B、`deerpipe@100x82.png` 13,987 B、`MiSans-Regular.ttf` 8,073,152 B（< 8 MiB）。旧文档的 233/181/70 是非空行，已修正为物理 251/189/79。完整对照见 `docs/deer-source-comparison-2026-11-16.md`。
- deer 真实浏览器：2026-11-16 从实际处理器导出 12 个请求（`deer-render-requests-20261116-batch3.json`，74,555 B），经真实 `go-render` + Edge `157.0.4341.46` 渲染到 `deer-cards-20261116-batch3`，deer 12/12 + logier 10/10、22/22 子测试 PASS、无 skipped（纯 deer 18.68s、整体 18.793s，日志 `browser-smoke-20261116-batch3.log`）；既有 8 张 deer 与上一轮逐字节一致，4 张新卡逐张目视检查。
- Batch 3 最终浏览器：真实 Edge + 真实 `go-render` 同批渲染 logier 10 + deer 12 + help 3，25/25 PASS、20.885s（测试 20.77s；日志 `browser-smoke-20261116-batch3-final.log`），输出 `final-browser-20261116-batch3`；22 张既有卡片与上一轮逐字节相同；帮助正常卡 1280×1612/390680 B、空 1280×840/259673 B、长 1280×1120/327921 B，均 < 8 MiB，目视确认新增通知分组与页脚。进退群仅文本，不生成通知截图。

### 11.2 抄自既有文档（未在本批次复核代码，文档自身可能过时）

- Node 原版能力基线、未实现缺口清单：`docs/plan.md` §2、§5–§7；`docs/audit-completed-work-2026-11-14.md`；`docs/next-agent-prompt.md`。后两者对应更早 HEAD（`87ba8cb` 及之前），口径可能落后于当前 `cbe21c4`。
- 风险定级参考：`docs/engineering-quality-review-2026-11-15.md` §3（P2-1～P2-7）；`docs/fix-plan-2026-11-15.md` Batch D；`docs/engineering-quality-plan-2026-11-15.md` §10（最新事实源：Q1–Q8 均已落地，Batch D 已于 2026-11-15 闭合，见 §10 与 10.1/10.2）。
- 契约语义基线：`docs/adr/0001`～`0009`；蓝图 `docs/TRSS-Yunzai-Go-native-rewrite-blueprint.md` §4.1/4.2/4.3。
- 32 KiB 具体数值：引自 review P2-3，未从库源码复核（见 10.1 未验证点）。

### 11.3 未验证 / 无法取证

- **Node 原版对照边界**：Node 核心及其他插件尚未完成源码级逐条差分，Go 侧多数「未实现」仍是相对文档描述的原版能力判断；`bench/old-plugin/index.js` 仅为基准规则集，不代表完整原版功能。`Jrys.js`/`Sign.js`/`marry.js`/`SuanGua.js`/`Tarot.js`/`EmojiHub.js`/`CustomApi.js`/`help.js`/`welcome.js`/`exit.js` 已完成静态源码对照，但未运行 Node 版做黄金差分，且当前无旧数据迁移。剩余 12 个 logier app 的源码、规则/任务、依赖、观测证据与建议见 `docs/logier-migration-inventory-2026-11-16.md`；未命中日志不能作为退役依据。
- **deer 原版对照边界**：`apps/core.js`/`apps/leaderboard.js`/`apps/friends.js` 已完成静态源码只读对照，但未运行 Node 版做黄金差分；好友与帮鹿已迁移，旧 Redis 键未迁移，真实账号、真实协议端展示与账号侧字体均无证据。fake WS 使用合成账号；真实 Edge 只证明 HTML/CSS/字体渲染，不证明真实 QQ 收到卡片。29 次脱敏聚合（lu 28、leaderboard 1）只用于排序，不证明启用状态或真实业务成功。
- **测试断言深度**：矩阵建立时按函数名与归属映射，收口阶段已通过统一门禁 `scripts/Test-Go.ps1 -Level Full` 执行全量单元测试验证；但个别项的边界条件仍以测试函数实际断言范围为准。
- **真实入站往返**：仅离线 fake OneBot 闭环与一次握手/出站动作有记录；真实 SnowLuma 入站事件往返未验证（`docs/plan.md:38,84`）。四个只读查询动作（含可选 `get_group_member_list`）同样只有离线 fake 往返。
- **notice/request/meta 订阅**：三类事件字段解码与插件规则/描述符路由已有离线单测（`event_test.go:11-13,30-41`、`internal/plugin/event_route_test.go`），但尚无真实账号下的端到端事件往返；accept/规则路由本身已由离线事件对象验证。
- **32 KiB 库默认常量**：未直接从 `coder/websocket` 库源码复核默认上限数值。
- **后续行号漂移**：本矩阵行号已在 Q5/Q6 收口后复核对齐；后续修改对应目录后行号可能漂移，定位应以文件 + 符号名为准。
