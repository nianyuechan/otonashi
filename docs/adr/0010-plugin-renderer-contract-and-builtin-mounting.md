# ADR 0010：插件渲染契约与内置业务插件的默认装配

- 状态：已采纳（2026-11-16，M4 B2 前置批次）
- 相关代码：`Otonashi/pkg/plugin/sdk`（`render.go`、`segment.go`、`Context.Render`、`TaskContext.Render`、`stability.go`）、`Otonashi/internal/plugin`（`render.go` 的 `scopedRenderer`、`manager.go`、`dispatch.go`、`lifecycle.go`）、`Otonashi/internal/app`（`render_bridge.go`、`app.go`）、`Otonashi/internal/render/client.go`
- 关联决策：ADR 0004（SDK 稳定性分级）、ADR 0008（插件动作与段构造器）、ADR 0009（`Querier` 与安全模板绑定）

## 背景

M4 B2 要迁移的两个 logier 业务插件（今日运势、每日签到）都是"状态 + 图像"业务：读 `KVStore` 维护跨日状态，再把一张卡片渲染成 PNG 发到群里。迁移前有两条互相牵制的硬约束：

1. **插件不该依赖 `internal/*`。** 业务插件位于 `Otonashi/plugins/`，可以直接 import `internal/render`，但那样插件就把 HTTP 请求体、Bearer token、错误分类、重试策略一起绑进了自己的编译单元。`internal/render` 是核心实现，随时可以内部重构（ADR 0002/0005/0006 已经改过三轮）。ADR 0009 的结论同样适用：把"能力"放进 SDK、把"实现"留在内部。
2. **`go-render` 在 M7 默认阻止一切非 `data:`/`about:`/`blob:` 子请求。** 任何引用外网字体/图片的 HTML 卡片在默认部署下都会渲染失败或被拦截，插件的卡片必须是纯内联的；这条约束属于模板作者，但契约本身应把"渲染可能整体失败"当作正常路径。

同时还有一个装配问题：`builtin.system` 与 `logier.poke` 已经由 `app.NewWith` 默认注册，`Otonashi-bench` 用 `Options.DisableBuiltinPlugins` 把它们排除，以保持基准规则集与阶段零完全一致。新增两个默认业务插件必须沿用同一开关，否则压测规则集会被悄悄改变，历史结果将不可比。

## 决定

### 1. 公开 `sdk.Renderer`，把 HTTP 细节留在 compositon root

```go
type Renderer interface {
    Render(context.Context, RenderRequest) (RenderImage, error)
    RenderWithFallback(context.Context, RenderRequest) RenderOutcome
}
```

- `RenderRequest{HTML, Options}`、`RenderOptions{Width, Height, DeviceScaleFactor, Timeout, WaitUntil, WaitSelector, OmitBackground}`、`RenderImage{Data, Width, Height}` 只描述"要渲染什么、拿到了什么"，不含 URL、鉴权、重试或 `code`/`status` 字段；
- `OmitBackground` 是默认关闭的增量选项；开启时对应线格式 `omit_background: true`，go-render 将 Chromium 默认背景设为透明并继续输出无损 PNG，供圆角卡片保留外圈 alpha。`pluginkit.CardOptions.OmitBackground` 原样透传到同一 SDK 字段；未开启的既有卡片仍使用原默认背景，行为不变。
- `Render` 返回成功图片或已分类的后端错误；`RenderWithFallback` 保证"要么图片、要么可读中文文案"，把错误分类文案的重复劳动从每个插件收回核心；
- 新增 `ErrRenderUnavailable`（核心未注入后端）与 `ErrRenderImageTooLarge`（超过单次发送上限），与既有的 `ErrNotRunning`、`ErrCapabilityRequired` 组成四个可区分状态；
- `MaxRenderImageBytes = 8 << 20`：8 MiB 的 PNG 经 `base64://` 后约 11 MiB，是"一张卡片不独占一次发送预算"的经验上限。超限不截断、不压缩，直接降级为文本。

`internal/app` 新增 `pluginRenderer` 适配器，把 `renderclient.Client` 桥接成 `sdk.Renderer`；`internal/plugin` 只持有 `sdk.Renderer`，不 import `internal/render`。SDK 侧因此保持"零 `internal/*` 依赖"，插件作者也不需要理解 `/v1/render`。

### 2. `Context.Render` / `TaskContext.Render` 是三层门控的非 nil 门面

`internal/plugin.scopedRenderer` 按固定顺序判断，与 `scopedQuerier`（ADR 0009）逐条对齐：

1. `run == nil || run.ctx.Err() != nil` → `sdk.ErrNotRunning`（插件停止/卸载/管理器关闭后，闭包里的渲染器立即失效）；
2. 描述符未声明 `sdk.CapabilityRender` → 包装 `sdk.ErrCapabilityRequired`（渲染是资源型能力，与只读查询同属"需要显式声明"的一类）；
3. `Options.Render == nil` → `sdk.ErrRenderUnavailable`（部署没接渲染服务，插件应降级而不是 panic）。

成功路径额外做两件事：**字节拷贝**（`Data` 是副本，插件改写不会污染后端或下一次调用）与**上限判定**（超过 `MaxRenderImageBytes` 返回 `ErrRenderImageTooLarge`）。`RenderWithFallback` 在门控失败时自己合成文案，在门控通过时沿用后端文案；后端返回"既无图片也无错误"这种违约结果时，也给出可读文案并把 `Err` 置为内部哨兵，插件永远不会拿到空卡片。

### 3. 段构造器补齐 `Text` / `ImagePNG`

`sdk.Text(string)` 与 `sdk.ImagePNG([]byte)` 与 `internal/message.Text` / `ImagePNG` 逐字段一致，`TestSegmentConstructorsMatchCoreEncoding` 增加两条互锁用例，`Data` map 每次新建。动机很直接：迁移插件时若继续手写 `map[string]any{"text": ...}` 和 `"base64://" + base64.StdEncoding...`，每个插件都会复制一份编码细节，任一处写错都只能在线上暴露。现有 `plugins/system`、`plugins/logier`（含占位表情源）与核心权限拒绝回复已改用构造器。

### 4. 默认装配沿用 `DisableBuiltinPlugins`

`app.NewWith` 在 `!opts.DisableBuiltinPlugins` 分支内注册内置业务插件（本轮起包括 `logier.jrys` 与 `logier.sign`）；`cmd/Otonashi-bench` 固定传 `DisableBuiltinPlugins: true`。渲染后端与插件的注入是两件独立的事：无论是否禁用业务插件，`Options.Render` 都注入，`#render` 调试命令与自定义 `ExtraPlugins` 仍然可用。

### 5. 内置扩展插件 10 个、动态帮助聚合与个人提醒可靠性（2026-12-15 补遗）

Yunzai 首批移植整改后保留 10 个扩展插件（`gomoku`、`texttools`、`reminder`、`idiom`、`minigames`、`rhythmsign`、`anime`、`notecard`、`bakery`，以及新增的 `party`），全部通过 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 经 `app.Options.ExtraPluginsWithDeps` 装配（`extensionPlugins()` 保留零依赖 10 插件清单供测试与离线调用），不进入 `internal/app` 默认内置集、不进 `DisableBuiltinPlugins` 的 bench 规则集：

- **声明与开关**：10 个插件都实现可选 `sdk.ConfigSchemaProvider`，至少声明 `enabled`（`ConfigFieldBool`、默认 `true`、Title“启用”）；每个消息 handler（含 `minigames` 的 Session 延续与 `reminder.deliver` 任务）入口第一时间读取 `Context.Config`，缺省或 JSON 解析失败按 `true`，`enabled: false` 返回 `sdk.Next, nil`（任务返回 `nil`）。这与 `internal/app/help_catalog.go` 的 `helpAvailability` 读取同一 `pluginconfig` 快照，因此控制面按账号/群关闭后，指令立即静默且帮助即时消失。
- **优先级带**：10 个插件的 `Descriptor().Priority` 落在显式扩展指令带 `40–49`（`party` 固定 `49`，正好填满该带），位于 `logier.help(37)`、`memes.core(38)`、`stats(38)`、`miao.profile(39)` 之后、`bench(50)` 与 `rconsole(4500)`/`yenai(4900)` 之前；核心命令都带 `#`/`/` 前缀并在处理前检查 `c.Commands.ClaimsHigherPriority`，高优先级规则始终优先（`*.origin` 原图规则除外，由 `pluginkit.HandleCardOriginCommand` 自行沿优先级链让行）。
- **能力清单**（`allowed_capabilities` 约束）：`gomoku` 需要 `messages`、`storage`、`render`；`texttools` 只需要 `messages`；`minigames` 需要 `messages`、`render`、`storage`（`#猜拳`/`#练习记忆力` 仍走 `Session` 无需 `Store`；`#21点` 与 `#给我点颜色看看` 按账号/会话键在 `KVStore` 走 CAS+TTL 持久化，找色差闲置结算经唯一受控任务 `minigames.timers`，玻璃卡片与 `#查看原图` 回执；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）；`rhythmsign` 需要 `messages`、`render`、`storage`（`render` 用于 760 px 清亮冰晶玻璃签卡，`storage` 仅用于 `pluginkit.StoreCardOrigin`/`LoadOrigin` 持久化 `#查看原图` 回执，不存储每日签名记录；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）；`anime` 需要 `messages`、`render`、`storage`（`render` 用于渲染 760 px 番剧清单卡片，`storage` 用于 `pluginkit.StoreCardOrigin`/`LoadOrigin` 持久化 `#查看原图` 回执；部署端显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）；`party` 需要 `messages`、`render`、`storage`（清亮毛玻璃卡片、`#查看原图` 回执与群对局状态）；`reminder`、`idiom` 需要 `messages`、`storage`；`bakery` 需要 `messages`、`render`、`storage`（`render` 用于面包帮助/记录/排行玻璃卡，`storage` 保存背包、`board` 群榜与 `#查看原图` 回执；高频 `#买面包`/`#啃面包` 仍为纯文本快回；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）；`notecard` 需要 `messages`、`render`。`anime` 只请求编译期固定单端点 `https://api.bgm.tv/calendar`，保留 `pluginkit.RedirectPolicy(0)`（禁止一切 HTTP 重定向），不存在用户输入 URL 注入的 SSRF 风险；因此改用 `http.ProxyFromEnvironment`（与 `memes` / `rconsole` 对齐），兼容依赖本机代理及 TUN/Fake-IP（`198.18.0.0/15`）的部署环境，同时采用合理的出站超时上限（整体 8s、TLS 握手 5s、响应头 6s，仍小于 `HandlerTimeout` 30s）与失败分类脱敏日志（`plugin=anime`、`stage=fetch`、`err_kind` 与必要时 `status`，不记录代理地址/凭据、底层主机错误或会话信息），详见 `docs/README-Otonashi.md`。
- **`anime` 装配与离线契约（2026-12-15 补遗）**：保留零参 `anime.New()` 兼容离线/测试装配，并新增 `anime.NewWithOptions(Options)`；`cmd/Otonashi/main.go` 经 `app.Options.ExtraPluginsWithDeps` 的既有 `deps.Illustration` 传入 `BackgroundImageWithOrigin`（不修改 `internal/app` 的 `ExtraPluginDeps` 结构）。`anime` 只消费现有 `https://api.bgm.tv/calendar` 单次 JSON（不额外下载番剧封面或缩略图）；30 分钟单日正缓存与 30 秒失败负缓存只缓存结构化 `calendarData`（不缓存最终 HTML 或背景图），使控制面 `use_picture` 热开关与每次请求的共享随机插画立即生效；渲染、压缩或存储不可用时自动退回同内容纯文本，不阻断回复。
- **`party` 单包四玩法与控制面契约（2026-12-15 补遗）**：新增独立包 `Otonashi/plugins/party`（`PluginID = "party"`、`Priority = 49`、能力 `{messages, render, storage}`），聚合“大话骰、你说我猜、一站到底、故事接龙”四款 100% 离线群聊派对玩法（全部指令带 `#`/`/` 前缀，不搬原版低俗词库、随机禁言、外链抓取或失效涂鸦白布）。控制面提供总开关 `enabled`、`use_picture` 与四个分玩法开关 `dice_enabled` / `guess_enabled` / `trivia_enabled` / `story_enabled`（均默认 `true`，下一次消息即时生效）。`party` 保留零参 `party.New()` 全离线装配（晴夜琉璃靛渐变卡），并新增 `party.NewWithOptions(Options)` 在 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 中接收可选共享 `deps.Illustration`（不修改 `ExtraPluginDeps`）。所有对局状态按 `account:group` 存于插件 `KVStore`（每次读改写走 `CompareAndSwap` + TTL 闲置回收），由单一受控 `router.Task`（`party.timers`，每 5s 一轮、最多 16 条到期局：**状态阶段**沿用 4s 预算处理 CAS 结算与索引/定时器写入，**通知阶段**从父插件上下文派生独立 `notifyTimeout=10s` 发送预算；索引键 `party:timers` 上限 128，带 `RoundID`/`Epoch` 校验）处理“你说我猜”90s 与“一站到底”20s 回合超时，绝不启动游离 goroutine 或 `time.AfterFunc`。通知阶段卡片渲染或发送失败时改用新的独立发送预算降级等价纯文本；通知阶段全部失败时不吞局：回滚到同一 `Epoch` 并恢复原定时器条目，由下一轮 `party.timers` 重试同一 `Epoch`（2026-12-15 门禁收口补遗）。私聊发牌/发词失败不废局，提供私聊 `#看骰子` / `#看题目` 主动查询兜底；群聊收到这两个指令时提示改为私聊。卡片统一 760 px / DPR 2 / `document_stable` + `#ready` / `CaptureSelector: .card` / `OmitBackground`，经 `CompressCardTo`（256 KiB）发送并写 `StoreCardOrigin` 回执，`use_picture:false`、无 renderer、模板/渲染/压缩失败全部 100% 退回等意纯文本；故事接龙长文使用校准过的 `wrapCount` 断行高度模型（含底边安全余量）。
- **`rhythmsign` 与 `bakery` 玻璃卡升级（2026-12-15 Batch 1 补遗）**：两个插件均保留原 `Priority`（`rhythmsign=45`、`bakery=48`）并升级能力为 `{messages, render, storage}`，新增控制面布尔开关 `use_picture`（默认 `true`、Title“图片卡片”；关闭或渲染不可用时下一次消息即退回等价纯文本）。两者均保留零参 `New()` 全离线晴夜琉璃靛渐变卡兼容，并新增 `NewWithOptions(Options)` 经 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 注入可选共享 `deps.Illustration`（不修改 `internal/app.ExtraPluginDeps`）。`rhythmsign` 的 `rhythmsign.daily` 改用注入时钟/时区的本地自然日，输出 760 px/DPR 2 清亮冰晶签卡（`RHYTHM FORTUNE`/`节奏练习签`/日期胶囊、大号分数与评级、纯 CSS 离散 `lv0`–`lv10` 进度条、宜/忌双格与尾注、零内联 `style`/外链），经 `pluginkit.StoreCardOrigin` 写 `#查看原图` 回执。`bakery` 保持 `#买面包`/`#啃面包`/`#吃面包` 纯文本快回与 `board:<account>:<group>` 为 `map[int64]int` 的既有存储兼容；写入 `inventory` 时顺带记录 `Name`（`json:"name,omitempty"`，取 `Sender.Card` 回落 `Sender.Nickname`，净化控制/双向字符并限 16 runes，零额外群查询）；仅 `#面包帮助`/`#面包商店`、`#面包记录`、`#面包排行` 渲染 760 px 玻璃卡（帮助 4 行；记录含持有/吃掉/排名/冷却；排行最多 10 名并附当前用户，旧记录缺昵称时脱敏显示，不调 OneBot 查询 API）。两插件均新增 `*.origin` 规则（`pluginkit.OriginPattern`，不经过 `ClaimsHigherPriority`）并复用 `HandleCardOriginCommand`。
- **`minigames` 扩编：`#21点`、`#给我点颜色看看` 与玻璃卡片（2026-12-15 Batch 2 补遗）**：保留 `PluginID="minigames"`、`Priority=44` 以及 `#猜拳`/`#练习记忆力`/`#记忆提问`/`#我猜`/`#结束小游戏` 既有 Session 逻辑与文案；`Options{Now, Location, BackgroundImageWithOrigin, Rand}` 与 `NewWithOptions` 支持时钟/时区/随机源/共享插画注入，`New()` 仍为零依赖离线装配，插件结构保留 `now func() time.Time` 字段与 `continueGame(g game)` 兼容。控制面扩展为 6 个 bool 开关（全部默认 `true`）：`enabled`（启用）、`use_picture`（图片卡片）、`rps_enabled`（猜拳开关）、`memory_enabled`（记忆练习开关）、`blackjack_enabled`（21点开关）、`seecolor_enabled`（找色差开关）；处理入口检查总开关、对应玩法开关与 `ClaimsHigherPriority`（`minigames.origin` 使用 `OriginPattern` 并跳过仲裁）。`#21点` 为 Player vs Bot 庄家单人局（52 张四花色 `♠♥♣♦`，智能 A 计点、黑杰克/五小龙判定、庄家 `<17` 补牌，`#叫牌`/`#停牌`/`#结束21点`/`#21点战绩`），对局键 `minigames:bj:game:<account>:<scope>:<user>`（群 `scope=g:<group>`、私聊 `p:<user>`，TTL 10m/结束 1s 墓碑），战绩键 `minigames:bj:stats:<account>:<user>`（TTL 0，仅结算时 CAS 更新，放弃不记）。群聊另提供同桌多人模式：`#多人21点`/`#开桌21点`/`#加入21点`/`#开始21点`/`#结束多人21点`，2–6 人全明牌同战庄家 Bot，共享 `#叫牌`/`#停牌` 与 `#21点战绩`，受 `blackjack_enabled` 与 `use_picture` 控制；牌桌键 `minigames:bj:table:<account>:<group>`（大厅/对局 TTL 10m、结束 1s），起手天然 21 点（含庄家天然 21 点、全员天然）立即统一结算，玩家状态 `playing`/`stood`/`bust`/`five_dragon`/`blackjack` 与结算 `Result` 复用既有口径并逐人写 `recordBlackjackStats`；`#叫牌`/`#停牌` 在群内优先路由到本人所在的进行中牌桌，未参桌群友仍可随时打单人 `#21点`。`minigames:timers` 索引通过可选 `Kind`（空串兼容旧 `"seecolor"`，新增 `"bj_table"`）区分同群并行的找色差与多人 21 点定时注册（`upsertTimer`/`removeTimerIfEpoch` 按归一化 `Kind+Account+Scope` 匹配），`tickTimers` 按 `Kind` 分发；多人桌 45 秒回合超时自动替当前玩家停牌（记录 `TimeoutNote`）并推进下一位或直接庄家开牌结算；`#结束找色`（群聊）与 `#结束多人21点` 仅允许发起者或群主/管理员/核心主人执行，私聊找色差仍由本人操作。`#给我点颜色看看` 提供 `2×2` 至 **`16×16`（256 块）**渐进色差闯关（`side=clamp(level+1,2,16)`，第 15 关 16×16 答对得 256 分；`side<=8` 闲置 45 秒、`side>=9` 放宽为 60 秒 `seeColorIdleSeconds`），难度采用平滑递减曲线 `seeColorDelta`（1–10 关 46..19 每关 -3、11 关起 18..13、下限 12 保底）与亮度感知多通道偏移 `generateColors`（G 通道每次必差完整 delta、至少两通道同向、最大单通道差=delta、RGB 欧氏距离 `≥√2·delta`，基色 70–185 且 `base!=diff` 防退化）。规则 `minigames.seecolor` 正则保持不变，新增 `router.Accept(p.accept)` + 有界内存 `activeSC`（`account:scope -> deadlineUnix`，上限 2048、满时淘汰过期/最早条目、`Stop` 清空、nil 安全）为活跃对局提供裸数字（`1..256`）直答：仅 `post_type=="message"` 且严格纯 ASCII 正整数才继续，经 `ready(c,"seecolor")` 与 `ClaimsHigherPriority` 校验；无活跃/已过期提示、越界数字或更高优先级命中时静默返回 `AcceptNextPlugin` 且零 KV 查询；命中提示后带 `silentMiss=true` 走 `guessSeeColor`，无对局/损坏/越界静默并清理提示，`1..total` 按既有逻辑晋级或答错回复，返回 `AcceptReturn` 且不占规则优先级与冷却；`#块 N` 与裸数字答错不结束，答对按 `side²` 计分并生成新 `RoundID`/`Epoch`，**渲染/压缩成功后再计算 `Deadline=now+seeColorIdleSeconds(side)`** 写入 KV 与定时器，群聊可群友接力、私聊按个人隔离；开局在 `!use_picture` 或渲染服务不可用时明确拒绝且不写入未出图对局；模板禁用内联 `style`，网格由静态 `.grid-2`–`.grid-16` 类控制（9–16 格 498/525/545/571/581/598/626/636 px，高格数徽标收小至 11/10 px），两色由整型 `uint8` 生成的 `GridCSS()` 注入；网格外包一层不透明中性深灰纯色托盘 `.color-stage`（`#1E222E`、12 px 内边距、1 px 边框、18 px 圆角，左右占 26 px），保留 `.card`/`.hero-bg`/`.glass` 与 `#查看原图`，卡高模型为 `226 + 26 + gridHeight`（2×2 500 px、5×5 654 px、8×8 708 px、16×16 888 px）；卡面 Summary 与帮助卡同步提示直接发编号或 `#块 N`。对局键 `minigames:sc:game:<account>:<scope>`（TTL 5m），群色榜 `minigames:sc:board:<account>:<group>`（上限 512、最高分/累计分/脱敏昵称快照、30d、CAS），个人最佳 `minigames:sc:best:<account>:<user>`；唯一受控任务 `minigames.timers`（`Every: 5s`、最多 16 条、索引 `minigames:timers` 上限 128，字段 `{Kind, Account, Scope, UserID, Epoch, Deadline}`、索引读取/扫描保留 4s 短预算、损坏索引自动清理；超时先 CAS 校验 epoch 并写榜，再从父插件上下文为当前通知派生独立 `scNotifyTimeout=10s` 发送预算并发送结算卡/文本与 `StoreCardOrigin`；发图失败且父上下文未取消时保留 `sc-timeout-notify` 脱敏 warn 并立即以独立发送预算降级纯文本 `seeColorResultText`，仅文本也失败才结束；多人牌桌超时路径与找色差同构：状态阶段（CAS 校验 `Epoch`、清理/更新定时器、写战绩）使用从父上下文派生的 4s 短预算，通知阶段（`sendTableTaskCard` 的发图、发送与 `StoreCardOrigin`）从父上下文派生独立 `scNotifyTimeout=10s` 预算；卡渲染或发送失败且父上下文未取消时保留 `bj-table-timeout-notify` 脱敏 warn 并以新的独立发送预算回退等意纯文本，仅纯文本也失败才结束；`startSeeColor`/`guessSeeColor`/`endSeeColor`/`expireSeeColor`/损坏与禁用开关清理同步维护 `activeSC`，裸数字提示除开局 / 晋级刷新外，另由 `minigames.timers` 按索引自愈重建（`total=0`，仅对索引中 `Deadline > now` 的 `seecolor` 项且对应提示缺失时补建，玩法禁用时不重建，静默越界同时清理提示），不新增键空间、不在消息路径查库；日志仅 `plugin`/`stage`/`kind`），无游离 goroutine/`time.AfterFunc`。`#小游戏帮助` 升级为 760 px/DPR 2 四行玻璃帮助卡（468 px），`#游艺帮助` 仅将 `minigames` 行文案更新为包含 `#21点` 与 `#给我点颜色看看`，仍保持 6 行 `745 px` 与 `#音无帮助` 11 行 `1027 px`；`cmd/Otonashi/main.go` 经 `extensionPluginsWith(deps)` 注入共享插画 `minigamesCardBackground`（不改 `ExtraPluginDeps`，不进入默认内置集），`extensionPlugins()` 保持 10 插件离线清单。
- **聚合帮助目录**：`help.go` 的 `helpDirectEntries` 恢复为既有 6 个非分组扩展插件；10 个扩展条目归入 `helpFeatures` 的两个标准分组“群聊游艺”与“实用扩展”，由新增的两个二级作用域展示：`helpScopeGames`（`#游艺帮助`，注册规则 `logier.help.games`：`^#?(?:游艺|娱乐|游戏)帮助$`）与 `helpScopeTools`（`#工具帮助`，`logier.help.tools`：`^#?(?:工具|扩展)帮助$`）。它们遵守零跨包 `import` 约定（纯字符串 `PluginID` + 实时 `helpAvailability.Active`），继承 `GroupOnly`/`MasterOnly`/积分层 `enabled`/自定义封面 `plugin_covers`/700 px 分页与纯文本降级。`#游艺帮助` 在“群聊游艺”组追加 `party` 一行后为 6 行 `745 px`（仍远低于 `1500 px` 上限）；`#音无帮助` 主目录保持 11 行 `1027 px` 不变（`party` 自带 `#派对帮助` 玻璃卡说明规则）。
- **个人提醒可靠性约定**：`plugins/reminder` 不再使用全局单键数组。每条提醒正文独立存于 `item:<account>:<group>:<user>`（TTL 25h，仅本人写入），调度索引 `pending:index` 只存轻量元数据 `{Key, Owner, Due, LockedUntil, Attempts, NextRetry}`（上限 128，不含正文）。`deliver` 每轮 4 秒预算、最多 8 条：先 CAS 抢占 30 秒租约 `LockedUntil`（不删除记录）再投递；成功则 CAS 摘除索引并删除正文键；失败且 `Attempts < 3` 且未超 5 分钟窗口时 CAS 记录 `Attempts+1`、`NextRetry = now+15s`、`LockedUntil = 0` 留待重试，超限或过期才移除；单条失败绝不让出整轮 `return`，同轮其他到期条目继续投递。并发 `deliver` 由租约与 CAS 保证只投递一次；取消提醒从索引摘除并尽力删除正文键。
- **超时通知回滚加固、总预算与断言精度（2026-12-16 补遗）**：`minigames` 多人牌桌超时对齐 `party` 的「通知全失败回滚」语义，并统一收口两类插件的定时器任务：①**调度语义**：`internal/plugin/lifecycle.go` 的 `runTask` 对同一 Task 在单 goroutine 内同步调用 `invoke`（ticker 缓冲 1，不重叠，调用慢于周期时最多合并一次待处理 tick），`callTask` 直接使用插件 `run.ctx`、不设每轮超时；②**全量状态等价守卫**：`sameGuessState` / `sameTriviaState` / `sameBlackjackTableState` 逐字段比较（含 `Players` 各字段、`Deck`/`Dealer` 切片、`DeckPos`、`Round`/`QuestionPos`、`Swapped`、`TimeoutNote` 等）；逐路径核对结论：猜词/一站到底/多人牌桌的所有生产写入路径（答对、换词、跳过、加入、开始、结束、超时 CAS 等）都会自增 `Epoch` 且改写守卫覆盖字段，`#看题目`/`#21点战绩` 只读，开关/损坏清理只移除定时器不改对局，TTL 过期使守卫 `!exists` 跳过；守卫仍升级为全量等价以防未来只改玩家数据；③**有界重试（方案 A）**：既有 `party:timers` / `minigames:timers` 条目新增可选 `failures` 小整数（不新增 KV 键空间，`validTimerItem` 限制 `0 <= failures < 3`），同一 `Epoch` 连续通知失败第 1/2 次回滚并把 `failures+1` 存回原定时器条目，第 3 次（`maxRollbackFailures=3`）不再回滚、按原语义推进/结算并记脱敏 warn `stage=<kind>-timeout-rollback-exhausted`；通知成功写入下一轮新条目或移除定时器即清零，失败计数随旧 `Epoch` 条目替换/移除回收；④**单条总预算（方案 b）**：`tickTimers` 为每条到期项从父插件 ctx 派生 `timeoutItemBudget=20s` 的 per-item ctx，状态阶段 4s（`timerBudget`）；通知阶段主预算 `notifyTimeout=10s`、纯文本兜底独立短预算 `fallbackTimeout=4s`、回滚预留 `rollbackReserve=4s`：卡片/主通知截止时间钳制在 `itemDeadline - rollbackReserve - fallbackTimeout`，纯文本兜底钳制在 `itemDeadline - rollbackReserve`，保证前序阶段吃不尽文本预算、失败后仍有回滚预算；通知与在线预算的 deadline 由注入时钟（`party` 的 `now`、`minigames` 的 `currentNow`、`rconsole` 的 `p.now`，生产均为 `time.Now`）计算；单条最坏耗时 ≤20s（party finished：状态 4 + 群通知 ≤8 + 卡片 0 + 文本 4 + 回滚 4；party advanced：4+10+2+4；minigames 牌桌：4+8+4+4；找色差同样受 per-item ctx 约束，4+4+10+≥2）；不得新增 goroutine；⑤**牌桌战绩一致性（方案 a）**：`expireBlackjackTable` 的 `recordTableStats` 移到通知成功（或重试耗尽确认提交）之后执行，回滚路径不写战绩；成功/耗尽后以 `itemCtx` 剩余预算写战绩；超时路径写入的 `finished` 记录改用 `timeoutFinishedTTL=itemBudget+5s=25s`（常规结束仍 1s 墓碑）以覆盖慢通知/回滚窗口；`minigames` 的耗尽/回滚 warn stage 沿用既有 `bj-table-*` 命名（`bj-table-timeout-rollback`、`bj-table-timeout-rollback-exhausted`，`kind` 仍为 `bj_table`），`party` 为 `<guess|trivia>-timeout-rollback-exhausted`；⑥**断言精度**：离线预算断言改用注入时钟 `deadline - injectedNow ≈ 常量`（party/minigames 10s 主预算与 4s 兜底预算、rconsole 在线 800ms 预算，fake sender/transport 记录并证明预算触发），`internal/dispatch` 过载用例保留 30s 死锁看门狗并以 `DroppedCount`/`QueueDepth`/`completed` 同步证据证明未阻塞，不使用墙钟阈值。
- **超时完场记录保留 25s 的可观察含义（2026-12-16 补遗）**：超时路径写入的 `finished` 记录（`timeoutFinishedTTL=timeoutItemBudget+5s=25s`，常规结束仍 1s 墓碑）只在内部作为慢通知回滚与战绩提交的对账窗口；对玩家而言对局自超时结算起即已结束——你说我猜 `#看题目` 回复“你当前没有参与进行中的你说我猜对局。”，猜词/一站到底的加入、开始、作答/猜、换词、跳过、结束均按“当前没有进行中的对局”拒绝且不改写记录，多人牌桌 `#加入21点`/`#开始21点`/`#结束多人21点` 按“当前没有多人21点大厅/进行中的多人21点牌桌”拒绝，`#叫牌`/`#停牌` 退回单人入口提示“当前没有进行中的21点对局”，`#21点战绩` 只读独立的 TTL 0 战绩键不受牌桌记录保留期影响；重新发起会直接覆盖墓碑为全新大厅（你说我猜/一站到底新 `RoundID` 且 `Epoch=1`，牌桌取旧 `Epoch+1`），25s 窗口内与记录过期后的只读回复和重开行为一致，重放/陈旧定时器不会重复结算、重复通知或重复写战绩。

## 后果

- 业务插件只依赖 `pkg/plugin/sdk`，`internal/render` 的内部重构（provider 注册表、鉴权、出站隔离）不再波及插件；
- 插件必须声明 `render` 能力；未声明时连"渲染一次试试"都拿不到，避免能力白名单部署被静默绕过；
- 渲染失败是**正常路径**：`RenderWithFallback` 永远给出可读文本，插件只需判断 `outcome.Image != nil`；
- `MaxRenderImageBytes` 是建议上限而非协议限制：插件若绕过 SDK 直接构造图片段仍可发送更大图片，但默认链路会在超限时降级；
- 渲染是同步 HTTP 往返，一次卡片渲染会占用事件处理的时间预算；高频命令应在插件侧做冷却或改为任务异步生成（本轮两个插件都只在用户主动触发时渲染）；
- `scopedRenderer` 每次调用都做一次 `run.ctx` 检查与一次字节拷贝，开销与 `scopedQuerier` 同量级，可忽略；
- 验证边界更新（2026-11-16）：四份实际插件 HTML 已经真实 `go-render` + Edge 渲染并逐张目视检查，CSS 与 2x PNG 尺寸、中文字体、换行及底部显示均已记录；有效超 8 MiB PNG 也已经真实 HTTP 客户端解码、SDK 门面和插件文本降级链路。上述分别属于真实浏览器与 fake WS 证据，真实 QQ 展示仍未验证。`RenderOptions` 未暴露 `provider` 选择，因为 M7 只有 chromedp 一个生产实现（ADR 0005）。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 让插件直接 import `internal/render` | 插件编译单元绑死核心 HTTP 实现；ADR 0002/0006 已多次调整该包，插件会被动跟着改；SDK 的"零 internal 依赖"承诺也破掉。 |
| 把 `render.Request`/`render.Image` 原样搬进 SDK | 会把 URL、鉴权 token、服务端 `code`/`status` 暴露给插件，错误分类也留在插件侧，等于把内部协议升格为公开契约。 |
| 只在 `Context` 上加 `Render *render.Client` | 类型是具体实现，无法注入 fake；`internal/*` 出现在公开字段类型上，第三方插件无法构造。 |
| 不做 `RenderWithFallback`，让插件自己写降级文案 | 每个插件都会重复一遍 timeout/unavailable/invalid_image 的中文措辞，且很容易把内部错误直接发给用户。 |
| 超限时自动压缩或裁剪图片 | 压缩需要图像库与质量取舍，会引入新依赖；裁剪会破坏卡片布局。降级文本更可控。 |
| 新增 `CapabilityRenderImage` 之类的细分能力 | 现有 `CapabilityRender` 已经表达"可以使用渲染资源"，细分只会让能力白名单多一个必配项。 |
| 新插件不受 `DisableBuiltinPlugins` 控制 | `Otonashi-bench` 的规则集会变化，历史基准结果失去可比性；这是硬约束。 |

## 如果重来一次

会在 ADR 0008 阶段就把"发送/撤回/查询/渲染"四类动作一次性列成能力矩阵，并同步定义 SDK 侧的窄接口与门控顺序，而不是每轮迁移补一个字段。当前选择仍然成立：渲染与查询都是"资源型能力"，门控三层（代次/能力/后端）完全同构，后续新增能力可以直接复用这一模式；真正需要提前的是把"哪些动作属于破坏性、哪些属于资源型、哪些属于只读"写成表，而不是每次加动作时重新讨论。
