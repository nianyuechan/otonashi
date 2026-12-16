# ADR 0004：插件 SDK 是稳定契约，内部包不是

- 状态：已采纳（边界已落地）；`pkg/plugin/sdk` 与 `pkg/plugin/pluginkit` 稳定性分级已落地；插件 import AST 门禁已落地；版本号机制仍未引入
- 相关代码：`Otonashi/pkg/plugin/sdk`（公开契约）、`Otonashi/pkg/plugin/pluginkit`（官方公开伴生工具包）、`Otonashi/plugins/import_boundary_test.go`（插件 import 门禁）、`Otonashi/internal/plugin`（Manager/分发/生命周期，内部实现）、`Otonashi/internal/{config,storage,adapter,render}`（内部实现）

## 背景

插件是这套 Go 核心的扩展面：外部作者要能只读 SDK 和文档就把插件写出来，核心内部怎么重构都不该让他们改代码。现状是：

- SDK 已经有一组公开类型（`Plugin`、`Descriptor`、`Router`、`Context`、`Session`、`Task`…），但没有明确的"哪些稳定、哪些会变"的声明；
- 内部包（`internal/plugin.Manager`、`internal/config`）与 SDK 都在同一个仓库，很容易被插件作者直接引用；
- 没有 SDK 版本号或兼容策略，后续改字段时无法判断会不会破坏已有插件。

## 决定

### 1. 稳定契约清单（`pkg/plugin/sdk`，插件只能依赖这些）

| 类别 | 类型/符号 | 稳定性 |
|---|---|---|
| 插件身份 | `Descriptor`（ID/Version/Priority/Events/Capabilities） | 稳定 |
| 生命周期 | `Plugin`（Descriptor/Register/Start/Stop） | 稳定 |
| 注册面 | `Router`（Rule/Accept/Task） | 稳定 |
| 规则 | `Rule`、`Result`（Stop/Next）、`HandlerFunc`、`RegexEngine`（当前只有 RE2） | 稳定 |
| 上下文 | `Context`（Event/Sender/Runtime/Session/Permissions/Store/Config）、`TaskContext` | 稳定 |
| 会话 | `Session`（Set/Clear，一次性、按账号/用户/消息类型/群隔离） | 稳定 |
| 任务 | `Task`、`TaskFunc`（串行、必须响应 ctx 取消） | 稳定 |
| 事件模型 | `Event`、`Segment`、`SenderInfo`、`RuntimeContext`（含进程内 `DispatchID`，用于零协议消息 ID 时的事件内协调）；`Event.Duration` 为 OneBot v11 notice 顶层 `duration` 的原始秒数（`group_ban` 使用，0 表示未提供），属新增字段 | 稳定 |
| 引用解析 | `ReplyTargetID`（正数 ID，撤回等破坏性操作）、`ReplyTargetMessageID`（非零有符号 ID，只读查询） | 稳定 |
| 发送 | `Sender`（含 `DeleteMessage`）、`Outgoing`、`SendResult`、`(*Context).Reply`、`(*Context).Recall` | 稳定 |
| 只读查询 | `Querier`（3 方法）、`GroupMemberLister`（可选群成员列表，ADR 0011）、`LoginInfo`/`MessageRecord`/`GroupMemberInfo` | 稳定 |
| 策略 | `Policy`、`Capability`（messages/render/storage） | 稳定 |
| 权限 | `Permission` 及角色常量 | 稳定 |
| 权限快照 | `Permissions`（`IsMaster`/`IsOwner`/`IsAdmin` + 只读 `Masters []int64` 本账号核心主人列表，ADR 0029） | 稳定 |
| 存储 | `KVStore`、`ConfigView`、六个哨兵错误 | 稳定 |
| 时间 | `Clock` | **保留**（接口占位，未启用；不得依赖） |

### 1.1 官方公开伴生工具包（`pkg/plugin/pluginkit`，2026-11-28 迁入）

`Otonashi/pkg/plugin/pluginkit` 是 `pkg/plugin/sdk` 的官方公开伴生工具包，供业务插件直接 `import`。它只依赖标准库、`golang.org/x/image/webp` 与 `pkg/plugin/sdk`，不得回引任何 `Otonashi/internal/*`。包内所有导出顶层符号均已由 `stability.go` 登记，并由同目录 `stability_test.go` 的 AST 测试锁定：

| 文件 | 导出符号 | 稳定性 |
|---|---|---|
| `avatar.go` | `QQAvatarPrimarySize`、`QQAvatarFallbackSize`、`QQAvatarOutputSize`、`QQAvatarCacheTTL`、`QQAvatarEndpoint`、`AvatarFetcher`、`NewAvatarFetcher`、`FetchQQAvatarDataURI`、`FetchQQAvatarDataURIWithStore` | `stable` |
| `card.go` | `MaxCardBytes`、`DefaultCardWidth`、`PosterGlassWidth`、`DefaultCardHeight`、`CardOptions`、`CardRenderer`、`CardResult`、`NewCardRenderer`、`NewCardRendererFromTemplate`、`CompressCard`、`CompressCardTo`、`DecodeCardBytes` | `stable` |
| `httpclient.go` | `DefaultMaxRedirects`、`DefaultHTTPTimeout`、`HTTPClient`、`NewHTTPClient`、`RedirectPolicy` | `stable` |
| `image.go` | `DefaultCoverMaxWidth`、`MaxCoverInputBytes`、`MaxCoverOutputBytes`、`CoverDataURI`、`ImageDataURI` | `stable` |
| `loader.go` | `Loader`、`NewLoader` | `stable` |
| `theme.go` | `CardTheme`、`ThemeMediaLight`、`ThemeWarmLight`、`ThemeMysticDark`、`ThemeFreshLight`、`CardThemeClass`、`CardDesignCSS`、`CardBaseCSS`、`CardComponentsCSS`、`BrandWatermarkCSS`、`CoverScrimCSS`、`BrandWatermarkHTML`、`JournalCornersHTML` | `stable` |
| `avatar.go` | `GroupAvatarEndpoint`、`NewGroupAvatarFetcher`、`FetchGroupAvatarDataURI`、`FetchGroupAvatarDataURIWithStore`（`AvatarFetcher.KeyPrefix` 字段） | `stable` |
| `poster.go` | `PosterGlassCSS` | `stable` |
| `poster.go` | `PosterBackgroundCSS`、`PosterCommandHelpHTML`、`GlassHelpHTML`（2026-12-17 新增） | `experimental` |
| `origin.go` | `OriginCommandText`、`OriginPattern`、`OriginNoReplyText`、`OriginEmptyText`、`OriginMissingText`、`OriginMessageTTL`、`OriginImageTTL`、`OriginMessageRecord`、`OriginLookupState`、`OriginMissing`、`OriginFound`、`OriginEmpty`、`OriginMessageKey`、`OriginImageKey`、`StoreCardOrigin`、`LoadOrigin`、`HandleCardOriginCommand` | `stable` |
| `stability.go` | `Stability`（`sdk.Stability` 的别名）、`StabilityOf` | `stable` |
| `command.go` | `CommandText`、`ReplyText`（2026-12-15 新增） | `experimental` |
| `slot_cache.go` | `SlotCache`、`NewSlotCache`（2026-12-17 新增） | `experimental` |

`CommandText(event *sdk.Event) string` 只拼接 `text` 消息段的文本并 `TrimSpace`，绝不复用或解析 CQ 码；`event == nil` 返回空串。`ReplyText(ctx, c, text)` 补全当前规则并返回 `sdk.Stop`；`c == nil` 返回 `pluginkit: nil context` 错误而不是 panic。两者在 `stability.go` 登记为 `experimental`，待多包长期验证后再评估是否升为 `stable`；nil 安全属于其当前契约，测试锚点为 `pkg/plugin/pluginkit/command_test.go`。

`SlotCache[T]` 与 `NewSlotCache` 是进程内有界时间槽单飞缓存（默认 `30 * time.Minute`、4 条；`now == nil` 用 `time.Now`）；`Get` 按 `(key, slot)` 合并并发加载并响应等待者 `ctx.Done()`，失败或 panic 时撤销条目并唤醒等待者，`Clear` 清空全部条目。两者在 `stability.go` 登记为 `experimental`，测试锚点为 `pkg/plugin/pluginkit/slot_cache_test.go`。

`Stability` 直接复用 `sdk.Stability` 的三个等级，不另造一套枚举；`StabilityOf(name)` 返回该工具包的声明等级与是否存在。新增导出符号必须先登记，删除符号必须同步清表，否则 `stability_test.go` 失败。迁入时旧 `Otonashi/internal/pluginkit` 已整体移除，不保留转发别名。

### 2. 内部实现（插件不得直接引用）

- `internal/plugin`：Manager、规则分发、生命周期与 panic 隔离的实现细节；
- `internal/config`、`internal/storage`、`internal/adapter`、`internal/render`；
- `internal/observability`（pprof 端点）。
- `internal/pluginkit` 已不再存在：共享头像、卡片、HTTP、图片、缓存与主题工具统一位于公开的 `pkg/plugin/pluginkit`，旧路径不得恢复或保留转发别名。

插件通过 SDK 拿到的是"已经脱敏、已经按账号/群隔离"的对象（`RuntimeContext`、`KVStore`、`Session`），而不是核心的内部结构；`Manager.withPlugin` 等实现细节不出现在 SDK 里。

### 3. 变更规则

| 变更类型 | 处理 |
|---|---|
| 新增 SDK 类型/字段/方法（不改已有语义） | 兼容，直接加；在本文表格登记 |
| 给稳定**接口**新增方法 | 对实现者不兼容（插件通常只消费不实现）：必须 ADR + 同步仓内实现与 fake，见 ADR 0008 |
| 删除、改名、类型变化 | 不兼容：必须写 ADR + 迁移说明，并给出至少一个版本的过渡期 |
| 语义变化（如 `Session` 消费顺序、`Stop` 的作用范围） | 视为不兼容，必须有契约测试 + ADR |
| `Clock` 这类"保留接口" | 未启用前不视为契约；启用时单独 ADR |
| `OriginPattern` 放宽为 `^\s*#?查看原图\s*$`（2026-12-14） | 视为语义变化：`stable` 符号的匹配集合扩大，但 `#查看原图` 行为逐字不变。共享链对**省略 `#`** 的调用启用“引用两层契约”：无引用静默、链尾未命中静默，只有引用命中回执时才回答；静态文本常量 `OriginCommandText` 与三句提示文案保持原值，帮助卡展示字样仍为 `#查看原图` |

### 4. 本轮不做版本号机制

理由：当前是单仓库单发行，SDK 与核心同版本发布，没有独立分发渠道，也没有第三方插件仓库需要解析版本。Q3 的稳定性分级已按 §5 落地（不使用 `internal` 等级）；语义化版本号仍未引入。

### 5. 稳定性分级（Q3 已落地，2026-11-15；pluginkit 迁入时补齐，2026-11-28）

`Otonashi/pkg/plugin/sdk/stability.go` 与 `Otonashi/pkg/plugin/pluginkit/stability.go` 各用一张表声明本包每个导出顶层符号的等级，`StabilityOf(name)` 供文档、工具与测试查询；`pluginkit.Stability` 是 `sdk.Stability` 的别名，避免两套等级漂移。

| 等级 | 含义 | 当前适用 |
|---|---|---|
| `stable` | 契约：删除、改名、改类型、改语义都算不兼容，必须 ADR + 迁移说明 | `sdk` 与 `pluginkit` 里绝大多数符号 |
| `experimental` | 可以变、可以消失，插件不得当成定稿 | `pluginkit.{CommandText,ReplyText}`、`pluginkit.{SlotCache,NewSlotCache}`、`pluginkit.{PosterBackgroundCSS,PosterCommandHelpHTML,GlassHelpHTML}` |
| `reserved` | 占位，不得依赖，没有行为保证 | `Clock` |

**没有 `internal` 等级**：两个公开包里导出的东西按定义就是插件能碰到的，标成 `internal` 是一句编译器无法兑现的承诺；实现细节放在 `internal/*` 包，由 Go 的编译期规则挡住。

分级不是"写在注释里就算"：两个包各自的 `stability_test.go` 用 `go/ast` 扫描本包所有非测试文件，要求**每个导出顶层符号都被登记**，同时**登记表里不能有已经不存在的符号**。新增一个导出类型却忘了分级，测试直接失败——这样表不会和代码漂移。

`experimental` 目前包含 2026-12-15 新增的 `pluginkit.{CommandText,ReplyText}`（Yunzai 首批扩展插件共用的纯文本命令 helpers，nil 安全契约见 §1.1）与 2026-12-17 新增的 `pluginkit.{SlotCache,NewSlotCache}`（通用时间槽单飞缓存）、`pluginkit.{PosterBackgroundCSS,PosterCommandHelpHTML,GlassHelpHTML}`（统一玻璃帮助模板与内联背景白名单，契约见 §1.1）；其余导出符号都已稳定，等级本身保留，等真正需要试错的接口再用。

## 6. 插件 import 边界门禁（2026-11-28）

`Otonashi/plugins/import_boundary_test.go` 用 `go/parser` 的 `parser.ImportsOnly` 模式遍历 `Otonashi/plugins` 下全部非 `*_test.go` 的 `.go` 文件，不依赖外部命令：

- 任何生产插件文件 import `github.com/nianyuechan/otonashi/Otonashi/internal/` 前缀的包都失败，并输出违规文件与完整 import 路径；
- `pluginInternalImportExemptions` 为空 map：2026-11-29 起所有生产插件文件零 `internal/*` 豁免，`builtin/debug.go` 已删除，`builtin/debug_plugin.go` 已改为纯 `pkg/plugin/sdk` 实现；
- `pkg/plugin/pluginkit` 自身另有一条同样的零 `internal/*` 断言，防止公开工具包重新耦合内部实现；
- 测试用 `builtin/debug.go`、`builtin/debug_plugin.go` 与其他插件路径的反向用例证明一旦引入 `internal/*` 就会被门禁拒绝，确保门禁不是空壳。

豁免已清零且不允许重新引入。新增插件、`system/`、`deer/`、`logier/`、`rconsole/` 或未来任何目录一旦引入 `internal/*`，门禁立即失败；要新增豁免必须先改 ADR 并给出回收条件。

## 后果

- 插件作者可以只读 `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与 `docs/README-Otonashi.md`；核心重构只要不改这些公开包就不影响插件。
- `plugins/import_boundary_test.go` 把“生产插件不得引用内部实现”从评审约定升级为 AST 门禁，历史 debug 双文件豁免已全部清零，所有生产插件文件零 `internal/*` 导入。
- 插件回调的 panic 被隔离（`internal/plugin/dispatch.go`）、生命周期失败会回滚，这些行为对插件是稳定的可观测语义。
- 没有版本号带来的代价：`sdk` 与 `pluginkit` 的不兼容变更只能靠 ADR 与提交信息追溯，外部作者无法用版本号判断"我的插件还能不能跑"。这是 Q3 要补的。
- 插件不能拿到 `Manager`、不能读写别的插件的命名空间、不能拿到 core 凭据（`ConfigView` 明确排除核心凭据）。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 直接导出 `internal/plugin` 让插件用 Manager | 插件会耦合分发/生命周期实现，核心每重构一次就要改插件；也破坏隔离（能直接操作别的插件）。 |
| 现在就给 SDK 加语义化版本号 | 没有消费者：单发行、无第三方插件源。加了只会变成"文档里的新字段"，维护成本先到、收益后到。 |
| 用 `any`/反射做通用扩展点 | 失去类型检查，插件错误在运行时才暴露；也让契约无法用测试固定。 |
| 把 `Clock` 直接标成稳定并启用 | 现在没有确定性时间注入的实现与测试；标成稳定等于承诺一个不存在的契约。保留为占位、明确"不得依赖"更诚实。 |
| 用 build tag 隔离内部包（`internal` 之外再分层） | Go 的 `internal` 已经提供了编译器级隔离；再加一层只是命名游戏。 |

## 如果重来一次

仍然会把稳定契约集中在 `pkg/plugin` 下、把实现留在 `internal`：`sdk` 是精简的协议契约面，`pluginkit` 是显式公开的共享工具包。唯一会提前的是：在第一批 SDK 落地时就写下这张稳定性表——因为"没有声明"本身会被读成"都可以依赖"，而修正这种预期比一开始声明要贵得多。
