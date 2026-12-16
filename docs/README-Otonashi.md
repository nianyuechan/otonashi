# Otonashi M1

> 归档说明：原路径为 `go-yunzai/README.md`。2026-11-17 主模块目录更名为 `Otonashi/`、module path 改为 `github.com/nianyuechan/otonashi/Otonashi`；以下“现行”源码路径相对于 `Otonashi/`，历史命令与输出保留当时的 `go-yunzai/...` 原文。

TRSS-Yunzai 原生 Go 重写的 M1 骨架。当前实现 **OneBot v11 正向 WS 离线闭环**、**go-render HTTP 客户端**和**插件运行时基础能力**：连接、鉴权、事件分发、echo/retcode、心跳、重连、PNG 图片发送，以及插件规则、权限、accept、会话、任务、动态启停、只读查询与安全 HTML 模板绑定。

- Module：`github.com/nianyuechan/otonashi/Otonashi`
- Go：实测 `go1.27.4 windows/amd64`
- 协议端目标：SnowLuma v1.14.17，`ws://127.0.0.1:3001/`，`array` / Universal
- 状态：**OneBot 离线 mock、go-render 真实联调、SnowLuma 真实 WebSocket 握手、真实出站和部分真实入站/回复已确认（2026-11-17：观察到私聊签到、私聊帮助、群早上好、群帮助两次；原计划六项中私聊早上好、私聊重复签到、群签到三项未观察到，不能记为全部通过；客户端实际展示尚未逐条确认）。旧受限实例的 render 指向死端口，只验证了文字降级；当前签到/帮助卡片已在离线环境用 Edge 157 与 Tabbit 真实渲染。`cmd/liveprobe` 已严格校验预检与回执，`cmd/livescope` 同时限制授权私聊与授权群；受限实例验证后已停止，临时配置、SQLite 与诊断工具已清理。**

蓝图的目录约定实际位于 §3.1，§7 是里程碑判据。本项目按 §3.1 建立 M1 所需目录，没有预建后续里程碑的空目录。

## 结构

```text
cmd/Otonashi/                 启动参数、信号与退出
internal/app/               组合根；先注册处理器，再接收流量
internal/config/            YAML 配置、默认值与校验
internal/adapter/onebotv11/ 事件解码、WS 客户端、echo/retcode、心跳与重连
internal/event/             canonical event 与处理器接口
internal/message/           array Segment、text/image/at/reply/face 段构造器、发送/撤回接口
internal/dispatch/          分区保序事件分发、有界队列与过载计数
internal/observability/     slog 日志
internal/render/            go-render HTTP 客户端、重试、并发限制、PNG 校验与降级
internal/plugin/            插件注册、规则、策略、会话、任务与生命周期
pkg/plugin/sdk/             公开插件契约、上下文、回复与任务接口
plugins/builtin/            私聊/群固定回复、#render 和 #session 调试命令
plugins/webpage/            显式网页命令、GitHub 预览与裸链接自动解析三切片（共享 SSRF/抓取核心）
plugins/yenai/              椰奶 V1：事件通知、助手发送/申请登记、成员只读、玻璃帮助卡、状态卡与默认关闭的 NSFW 子组
plugins/speech/             水群统计：发言次数/字数日周月年与总榜、个人跨群报告、群/全局统计、19 个内置与群自定义成就、清亮冰晶玻璃数据卡
config.example.yaml         仅含占位 token 的示例配置
```

## 配置与将来运行

```powershell
Copy-Item config.example.yaml config.yaml
# 编辑本地 config.yaml，替换 onebot.access_token；不要把真实 token 写入命令、日志或提交物。
& "[workspace]\音无\tools\go\bin\go.exe" run ./cmd/Otonashi -config config.yaml
```

只有获得真实联机授权并自行启动 SnowLuma 后才应执行上述运行命令。联调期间使用了临时配置文件，验证结束后已删除；项目不会提交真实 token。

本机联调可用 `scripts/start-otonashi.ps1`：默认前台启动并兼容原有 `start-otonashi.bat` 无参调用；`-Background` 让 go-render 与 Otonashi 脱离终端常驻，启动完成后打印两个 PID 以及时间戳日志路径，并轮询 `/healthz`、`/readyz`（状态端口已知时再轮询 `/status`）后才退出。日志默认写入 `<repoRoot>\logs`，stdout/stderr 分会话文件，默认保留最近 20 份；`-LogDirectory` 可改目录。`-StatusAddr 127.0.0.1:6061` 会校验回环后仅通过 `OTONASHI_STATUS_ADDR` 传给 Otonashi；未传时保持配置与既有环境变量不变。`-Config`、`-RenderAddr`、`-GoRenderBin`、`-OtonashiBin`、`-SkipBuild`、`-NoRender` 与原有网页开关均保留；启动前只检测本仓二进制同路径实例与 go-render 端口，报 PID 后退出，不静默强杀任何无关进程，也不打印代理/token。2026-12-11 起 go-render / Otonashi 的每个参数由 `ConvertTo-ProcessArgument` 按 Windows 命令行规则独立引用后再拼成单条命令行，Chrome/Edge/Tabbit 与自定义 `CHROMIUM_PATH` 的含空格路径不再依赖 `Start-Process -ArgumentList string[]` 的隐式 join；`argdump` 与 `-Background` 冷启动双重验证见 ADR 0028。脚本在成功与失败路径都会把 `exit_code`、`otonashi_pid`、`go_render_pid`、`status_url` 与时间戳写入 `<LogDirectory>\start-result.json`（失败路径同样落盘并以非 0 退出；外层取不到脚本退出码时以此文件与进程/端口/HTTP 探针为准；离线自测见 `scripts/Test-StartResult.ps1`）。

配置项包括 WS 地址、token、日志级别、请求超时、WS ping 间隔、入站单帧读取上限（`onebot.read_limit`，默认 `16777216` 即 16 MiB，允许 1 B 至 64 MiB，避免库默认 32 KiB 下大图/合并转发断连）、重连初始/最大退避、调试开关（`debug.enabled`，默认 `false`）与回复文本，以及 `dispatch.max_concurrent`（默认 256，允许 1–4096）；`observability.status_addr` 控制只读状态端点（默认空串关闭，见下文）。反向 WebSocket 客户端断开并从 `accountRouter` 活跃列表移出时，其累计 `ConnectTotal`/`DisconnectTotal`/`MalformedEventsTotal` 仅在首次实际移出时一次性归档到路由器累计值（`Connected` 仅由活跃连接决定），重复清理不双计，多轮断连重连统计单调不回退（2026-12-15）。默认请求超时为 30 秒（QQ 图片上传受外部 Highway 网络影响，10 秒会误报超时）；默认 ping 间隔 20 秒，重连退避为 500ms 至 30s。多群部署时并发上限可按压测结果调高。

`plugins` 配置包含 `masters`（机器人账号 ID → 主人用户 ID 列表）、`allowed_capabilities`、`allow_users/deny_users`、`allow_groups/deny_groups`、`cooldown` 与可选的 `emoji_library_root`/`emoji_library_roots`。默认为空列表、零冷却与空图库；空白名单表示不限制，黑名单优先。配置中账号与用户/群 ID 必须为正数，冷却不能为负数。能力包括 `messages`、`render`、`storage`、`webpage`；`sdk.Context.Store` 只有在插件声明 `storage` 时才注入，未声明时为 `nil`。限制能力时，内置插件必须逐项允许其声明的能力，缺少任一个会导致注册失败并报出插件 ID 与缺失能力：`builtin.system`、`logier.poke`、`logier.emojihub`、`logier.customapi`、`logier.exit`、`logier.hello` 需要 `messages`，`logier.cpmaker` 需要 `messages`、`storage`、`render`，`logier.welcome` 需要 `messages`、`storage`，`logier.jrys`/`logier.sign`/`logier.marry`/`logier.suangua`/`deer.core` 需要 `messages`、`storage`、`render`，`logier.tarot`/`logier.help` 需要 `messages`、`render`，`webpage` 与 `webpage.auto` 需要 `messages`、`webpage`，`webpage.github` 只需要 `messages`，`stats` 需要 `messages`、`render`（不声明 `storage`，只读消费中心采集的计数），`yenai.assistant` 需要 `messages`、`storage`、`render`，`yenai.state` 需要 `messages`、`storage`、`render`，`yenai.nsfw` 只需要 `messages`，`speech` 需要 `messages`、`render`、`storage`，`builtin.debug` 需要三者全部；Yunzai 扩展插件 11 个（经 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` / `ExtraPluginsWithDeps` 挂载，`extensionPlugins()` 保留零依赖 11 插件清单，优先级带 `40–49`）同样逐项声明能力：`gomoku` 需要 `messages`、`storage`、`render`，`texttools`、`p520` 只需要 `messages`；`minigames` 需要 `messages`、`render`、`storage`（`#猜拳`/`#练习记忆力` 仍走 `Session` 无需 `Store`；`#21点` 与 `#给我点颜色看看` 按账号/会话键在 `KVStore` 上走 CAS+TTL，找色差闲置结算由唯一受控任务 `minigames.timers` 推进，玻璃卡片与 `#查看原图` 回执；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）；`rhythmsign` 需要 `messages`、`render`、`storage`（760 px 玻璃签卡与 `#查看原图` 回执；`storage` 仅用于 `StoreCardOrigin`/`LoadOrigin`，不存储每日签名记录；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）；`anime` 需要 `messages`、`render`、`storage`（清单卡片与 `#查看原图` 回执；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`），`reminder`、`idiom` 需要 `messages`、`storage`；`bakery` 需要 `messages`、`render`、`storage`（面包帮助/记录/排行玻璃卡、背包/群榜与 `#查看原图` 回执；`#买面包`/`#啃面包` 仍纯文本快回；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）；`notecard` 需要 `messages`、`render`，`party` 需要 `messages`、`render`、`storage`（毛玻璃卡片与 `#查看原图` 回执；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`）。`emoji_library_root` 是默认根，`emoji_library_roots` 把机器人账号 `SelfID` 映射到独立图库根（最多 16 条，键为规范正十进制 int64，值为 YAML 字符串绝对本地目录，唯一空串表示该账号明确无素材）；非空根只接受绝对本地目录（拒绝 UNC/设备路径与前后空格），只在启动且内置插件启用时读取一次，详见 `logier.emojihub` 小节。配置目前在启动时加载，不提供热更新。

### 水群统计（`plugins/speech`）

`plugins/speech` 是独立领域插件（`PluginID = "speech"`、`Priority = 29`），行为参照上游 MIT 项目 `Speech-statistics-plugin`（QingYing & AI），纯 Go 重写、零上游 HTML/CSS/JS/字体/图片拷贝，决策见 ADR 0030。它只 import `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与标准库。声明 `messages`、`render`、`storage` 三个能力；缺少任一能力会在启动时报出插件 ID 与缺失能力。

- 统计口径：唯一入口是 `Accept` 钩子，只统计群聊消息；`enable_word_count` 开启时 text 段按 rune 计数、非 text 段每段记 1 单位，`only_text_messages` 可只统计纯文本，`count_bot_messages` 决定是否计入机器人自身。`Accept` **永远返回 `AcceptNextPlugin`**，因此不会吞掉 memes/logier/yenai，也不虚增触发统计。
- 不落正文：KV 只存聚合数字与昵称快照（≤32 rune、去控制字符）；聊天正文从不进入 KV、日志或只读端点。日志只带 `plugin`、`stage`、`account` 与错误分类。
- KV 键族（全部 `TTL = 0`，命名空间由 SDK 统一加 `yzgo:speech:v1` 前缀）：`u:<account>:<group>:<user>`（日 400 天/ISO 周 60/月 24/年 10 与累计）、`g:<account>:<group>`（成员索引，≤5000）、`idx:<account>`（群索引，≤1000 + `EarliestUnix`）、`ach:<account>:<group>:<user>`（成就档案）、`cfg:<account>`（**账号级**运行时覆盖）。
- 时间语义：`Options.Location` 决定日/周/月/年桶、活跃天数、`daily_streak` 与深夜/清晨成就；`nil` 回落 `time.Local`。Unix 秒戳与时区无关。
- 并发：有界 LRU（用户 4096、成就档案 4096）+ 缓存"成功写入后的原始字节"直接 `CompareAndSwap`，冲突/损坏时重读并重新叠加增量（最多 8 次），损坏 JSON 绝不覆盖。索引写入另有"已确认落盘"的内存集合去重，命中后热路径**不再读取** `g:`/`idx:`。冷读回填由 256 条带 FNV-1a epoch 防护（`putUserIfFresh`/`putProfileIfFresh`/`markMembersIfFresh`/`markGroupIfFresh`）：提交、删键与 `clear()` 推进对应条带 epoch，慢读不得用旧快照覆盖更新缓存或复活已清键。
- 命令面：`#水群排行[日|周|月|年|总]`、`#水群总榜`、`#水群查询[@成员|QQ号]`、`#水群查询群列表`、`#水群群统计`、`#水群全局统计`、`#水群成就`、`#水群成就详情`、`#水群专属成就[详情]`、`#水群信息`、`#水群设置`、`#水群帮助` 与共享 `#查看原图`。主人可用 `#水群设置 <显示人数|字数|成就|通知|仅稀有通知|榜单转发|图片> <值>`（写入 `cfg:<account>`，作用于该账号全部群，单群定制走控制面分群覆写）、`#水群设置重置` 与 `#水群清除统计` + 30 秒内 `#确认清除统计`。成就系列的四个命令限群聊使用。
- 卡片：760 px、DPR 2、`document_stable` + `#ready` + `OmitBackground` + `CaptureSelector: .card`，零内联 `style`、零 `<script>`、零外网 URL、动态比例只走离散 `lvN` 类；渲染不可用或 `use_picture: false` 时回退完整纯文本（`use_forward` 时走合并转发）。图像命令 3 秒冷却。
- 视觉：整卡全幅铺底插画 + **清亮冰晶玻璃**（独立实现，不共享 `PosterGlassCSS`）。`.card` 24 px 内边距 / 28 px 圆角，`.hero-bg` 铺满整卡；有图时 `.card.has-hero` 根底 `transparent`，`.hero-veil` 只留极薄氛围微光 `rgba(22,28,64,.10) → 0 → rgba(22,28,64,.08)`；`.glass` 为 `rgba(255,255,255,.07) → rgba(28,36,78,.06) → rgba(26,34,72,.09)` + `rgba(236,238,255,.48)` 冰白描边 + 顶面/内反光阴影 + **`backdrop-filter: blur(2px) saturate(1.18) brightness(1.06)`**（低模糊，严格限制 2–3 px，不回到乳白糊图）；行/格/群行/成就块为 `.10–.14` 轻盈半透玻璃（`.cell` 用微樱紫高光 `rgba(255,240,252,.09) → rgba(28,36,78,.11)`）+ 冰白细描边 + `blur(3px) saturate(1.14) brightness(1.04)`，`.row.self` 为 `rgba(102,114,226,.24)`，`.ach.locked` 为 `.76`。文字为白色主字 / `#E4EAFF`·`#EEF2FF` 次字，大字号用三层深靛字影 + `.45px` 描边、小字号只用三层小半径字影（不加描边防粘连）；有图时根元素加 `has-hero` 类（由 `cardBase.HasHero()` 复用 `validDataURI` 判定），无图时是通透晴夜琉璃靛渐层（`#242e64 → #2f3c7d → #3b4b96`），子块为 `rgba(255,255,255,.07–.10)` 高光玻璃。2026-12-14 第二轮撤掉了第一轮 `.hero-veil .40/.26/.34` + `.glass .30/.22/.26` + 子块 `.26` 的三层灰罩（叠乘约 57%–69%，亮色插画严重发灰）；亮调样本实测外露背景 / `.glass` / `.cell` / `.group` 平均相对亮度提升到 `56.5% / 75.5% / 64.3% / 46.3%`。近白插画下的对比度上限见 ADR 0030 §6：奶白压力图上白字理论比值约 `1.3–1.4:1`，要靠字影而非实底，不声称 4.5:1。模板数据一律以指针传入 `renderCard`（`cardModel.basePtr()`），值拷贝在类型层面无法通过编译，避免“改的是副本、模板读到空背景”的静默丢图。高度模型按真实 Chromium 实测校准（DPR 2），由 `plugins/speech/card_test.go` 的固定期望值守住。
- 群名称与群头像（ADR 0031）：查询类命令会解析**最终展示**的群元信息——`gmeta:<account>:<group>` 24 小时 KV + 内存 6 小时（负缓存 ≤60 秒），并发度 ≤4、总预算 3 秒，`WaitGroup` 收齐后返回；消息计数热路径不调用 `get_group_info`。群行左侧 26×26 圆角群头像（缺图用群名首字占位）+ 群名单行省略 + 脱敏小字；`#水群群统计`/`#水群排行`/`#水群成就` 头部显示 44×44 当前群头像。群名经 `sanitizeGroupName`（折叠空白、去控制符、≤32 runes），完整群号与群名都不进日志；协议端不提供 `get_group_info` 时自动回落 `群 10******59`。
- `#水群全局统计`（2026-12-15 升级为有界跨群聚合，ADR 0030 §4/§6）：`统计群聊`/`覆盖成员` 仍取自 `idx:` 与 `g:` 的精确索引基数；各群 `Messages`/`Words` 由 `statsStore.globalSummary` 在**所有群共享的单次 3s 读预算**与 `globalScanLimit = 20000` 次成员键 KV 读取上限内聚合 `u:`（先命中用户 LRU 不耗 IO、未命中才 `Get`；仅当账号总成员数 ≤4096 时写回 LRU），**零热路径额外写入**（`Accept` 仍只对 `u:` 做一次 CAS，不新增群汇总键，历史数据立即可算）。达到上限（`CapReached`）、共享读预算到期（`BudgetExpired`）或存储读取失败/损坏（`HasError`）时任一成立均设 `Truncated=true` 且不写入 30s 缓存；已扫完的群保持 `Partial=false`，未扫完/失败的群标 `Partial=true`，顶部基数仍准确，副标题按 `HasError` / `BudgetExpired && !CapReached` / `CapReached` 分别提示“部分统计读取失败，结果可能不完整”/“读取超时，仅统计已扫描部分”/“成员超限，部分群仅按索引计数”，未扫全的群行回落为 `N 位成员（未扫全）`；`idx:` 失败时卡片显示“统计读取失败 / 请稍后再试”。纯文本降级即便只列前 5 群也在头部输出全局 `说明：`，不隐藏不完整提示。完整的聚合结果进 30s 账号级短缓存（返回副本、不完整结果不缓存），并在 `record()`、`clearGroup()`（开始与结束/中途失败退出各失效一次）与 `Stop()`/`clear()` 时立即按账号失效；排序为完整群优先 → `Messages` 降序 → `Words` 降序 → `Members` 降序 → `GroupID` 升序。卡片顶部 4 格概览（统计群聊/覆盖成员/累计发言/累计字数，`globalCardHeight == reportCardHeight` 高度模型不变），群行右侧两段式 `X 条 · Y 人`（`.group .n` 加 `flex: none; white-space: nowrap;`），`.cell .v` 收为 20px + `white-space: nowrap` 使 4 等分格内 `99,999,999 字` 不折行不溢出（`.cell` 的 92px 高度与 padding 不变）；纯文本兜底同步输出累计发言/累计字数并按新排序给出 `M 条 · W 字 · N 位成员`，保留“统计群聊：X 个”“覆盖成员：Y 人”字样。`#水群查询群列表` 保持仅索引读取，不做重扫描。
- 可靠性治理（2026-12-15 第三批，ADR 0030 §4/§5/§6/§8 补遗）：单群排行/群统计扫描上限 `boardScanLimit = 5000` 与 `groupMemberLimit` 对齐（测试可注入较小的 `boardScanMax`），超过 `userCacheLimit = 4096` 的大群全量入榜但不回写 LRU 以免洗掉热缓存；`#水群排行`/`#水群总榜`/`#水群群统计` 在 `g:`/`u:` 读取失败、读超时、扫描截断或 5000 人索引满限时，在卡片副标题与纯文本显式标注覆盖范围与异常；`#水群查询` 跨群个人报告默认最多扫描 200 个群（`reportGroupMax`，测试可注入），在读取失败/截断/1000 群索引满限时标注，读取失败且零覆盖时提示读取失败而非“还没有统计数据”；`#水群全局统计` 状态分类与纯文本顶部说明见上一段；`#水群清除统计` 与确认回执如实标注 5,000 人索引上限及达上限时未入索引个体记录不在清除范围。成就评估条件与进度累计完全移入 `mutateProfileFrom` CAS 回调，每次冲突重试重置 `newlyUnlocked` 并基于最新档案重算进度/解锁，仅当 CAS 真实写入且本次有新解锁时才按 `only_notify_rare` 过滤发送一条合并通知；无变化时不写盘。
- 明确裁剪：不做上游 39999 端口背景服务器、`sharp` 裁切与 `#水群设置背景` 系列；不做僵尸群清理与自动删库；不迁移上游 `data/`（该目录含真实群号与 QQ 号，本项目从未读取）。
- `#水群帮助` 是 760 px 的清亮冰晶玻璃帮助卡（共享 `pluginkit.PosterGlassCSS`，与 `#椰奶帮助`、`#音无帮助` 同源），无图时回落纯渐变背板，渲染不可用时回落同一数据模型生成的完整纯文本；它与其它图像命令一样有 3 秒冷却，并支持引用后 `#查看原图`。`#音无帮助` 主目录通过 `plugins/logier` 的 `helpDirectEntries` 收录本插件（纯字符串 ID + 实时可用性探针，零包间 import）。

### Yunzai 扩展插件（11 个，含 2026-12-16 新增 p520）与聚合帮助目录（ADR 0010 §5）

Yunzai 扩展插件保留 11 个（`gomoku`、`texttools`、`reminder`、`idiom`、`minigames`、`rhythmsign`、`anime`、`notecard`、`bakery`、`party`、`p520`），原先在途的 `plugins/echo`（`#复读`，30 秒 Session 会截胡群友正常发言）、`plugins/atlas`、`plugins/recruit` 及 `cmd/Otonashi/catalogues*.go` 已整体移除，不再占帮助卡位。11 个包只依赖 `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与标准库（零 `internal/*` 导入），都实现 `ConfigSchema()` 声明 `enabled`（默认 `true`；`party` 额外声明 `use_picture` 与四个分玩法开关，`rhythmsign`/`bakery` 额外声明 `use_picture`，`minigames` 额外声明 `use_picture` 与四个玩法开关，全部默认 `true`），handler 入口读取 `Context.Config`：缺省或非法值按启用处理，`enabled: false` 时立刻返回 `sdk.Next, nil`（`reminder.deliver` 任务则跳过本轮），控制面按账号/群关闭后指令即时静默、帮助目录即时消失。核心命令均经 `Commands.ClaimsHigherPriority` 让路；`p520` 兼容上游裸口令（`咱俩试试？` / `520卡池`）并可带 `#`/`/` 前缀，其余核心命令带 `#`/`/` 前缀。

- `gomoku`（`#五子棋` / `#落子 H8` / `#棋盘` / `#弃子`，群聊，`messages+storage+render`）：15×15 双人棋局，黑方发起者、白方首个合法落子入席，3 分钟闲置 TTL，按 `room:<account>:<group>` 单键 CAS，结束后留 1 秒墓碑防误删新局；`#落子` 必须带前缀。卡片 700 px、DPR 2、`document_stable` + `#ready`，高度按真实 Chromium 实测 `.paper` 高度加底部安全留白校准，渲染失败回退纯文本棋盘。
- `texttools`（`#文字工具` / `#进制转换 FF 16 10` / `#URL编码` / `#URL解码` / `#Unicode编码/解码` / `#ASCII编码/解码` / `#HEX编码/解码` / `#去空格`，`messages`）：限长纯离线计算，校验 UTF-8 与代理对，大整数不丢精度，不触网。
- `reminder`（`#N后提醒 正文` / `#我的提醒` / `#取消提醒` / `#提醒帮助`，`messages+storage`）：5 秒至 24 小时、正文 120 字，每个会话每人一条。正文独立存 `item:<account>:<group>:<user>`（TTL 25h），调度索引 `pending:index` 只存轻量元数据（上限 128，不含正文）；`deliver` 每轮 4 秒预算最多 8 条，先 CAS 抢占 30 秒租约（`LockedUntil`）再投递，成功才移除索引并删除正文键；失败在 `Attempts < 3` 且未超 5 分钟窗口时记录 `NextRetry = now+15s` 等待补发，绝不因单条失败中断同轮其他用户；租约 + CAS 防止并发重复投递；超限或超时 5 分钟清理。
- `idiom`（`#猜成语` / `#表情猜成语` / `#猜成语 四字答案` / `#成语答案`，群聊，`messages+storage`）：32 道纯自编表情题库（无重复答案），每轮 2 分钟单群 TTL，CAS 控制唯一胜者，只响应显式指令。
- `minigames`（`#小游戏帮助` / `#猜拳` / `#练习记忆力` / `#记忆提问` / `#我猜 123` / `#结束小游戏` / `#21点` / `#多人21点` / `#加入21点` / `#开始21点` / `#结束多人21点` / `#给我点颜色看看`，`messages+render+storage`，`Priority 44`）：保留原 `#猜拳`/`#练习记忆力` 的 Session 逻辑与文案（`c.Session == nil` 安全返回，不再保留歧义别名 `#打我`）；记忆练习 10 秒后无论直接 `#我猜` 还是先 `#记忆提问` 都进入正误结算。控制面 6 个 bool 开关全部默认 `true`：`enabled`、`use_picture`、`rps_enabled`、`memory_enabled`、`blackjack_enabled`、`seecolor_enabled`，入口检查总开关、对应玩法开关与 `ClaimsHigherPriority`（`minigames.origin` 不经过仲裁，直接复用 `HandleCardOriginCommand`）；`New()` 保持零依赖离线渐变卡，`NewWithOptions(Options{Now, Location, BackgroundImageWithOrigin, Rand})` 经 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 注入共享 `deps.Illustration`（不修改 `ExtraPluginDeps`）。
  - `#21点`（`blackjack.go`，单人 Player vs Bot 庄家，群聊/私聊均可）：标准 52 张四花色 `♠♥♣♦` 洗牌（修正原版缺方块与重复黑桃缺陷），`#21点`/`#发起21点` 开局发 2+2 张（庄家首张明牌、暗牌以 `?` 隐藏），A 智能计点（先 11 后按需降 1 并标记软手），`#叫牌` 追加 1 张（爆牌立即结算庄家胜；5 张未爆为五小龙立胜；恰好 21 点自动开牌结算），起手两张 21 点立即核对庄家是否天然 21（胜/平），`#停牌` 庄家按 `<17` 补牌、`>=17` 停牌后比较结算，`#结束21点` 放弃不计战绩，`#21点战绩` 显示胜/败/平、黑杰克/五小龙次数、当前/最高连胜；对局键 `minigames:bj:game:<account>:<scope>:<user>`（群 `g:<group>`、私聊 `p:<user>`，TTL 10m/结束 1s 墓碑，`#叫牌`/`#停牌`/`#结束` 均走 CAS），战绩键 `minigames:bj:stats:<account>:<user>`（TTL 0，仅结算时 CAS 更新）。760 px/DPR 2 玻璃扑克局卡（`assets/blackjack.html`）展示庄家/玩家牌面、总点数、状态与操作提示（方块/红心玫瑰红、黑桃/梅花深炭靛在亮牌面，牌背 `?` 金标），动态按手牌行数（每行 9 张）计算高度；关闭图片或渲染/压缩失败退回等价文本牌面（如 `庄家：♠A + [暗牌] | 你：♥10 + ♦7 = 17点`）。
  - 多人同桌 21 点（`blackjack_table.go`，仅群聊，与单人局共享 `#叫牌`/`#停牌`/`#21点战绩` 与 `blackjack_enabled`/`use_picture`）：`#多人21点`（别名 `#开桌21点`）建 2–6 人大厅并占 1 号位（大厅 10m TTL），`#加入21点` 拒绝重复/局中插队/满员，`#开始21点` 由已入座玩家或房主发起（至少 2 人）；牌桌键 `minigames:bj:table:<account>:<group>`（大厅/对局 10m、结束 1s 墓碑，`Epoch` 防陈旧），洗完整 52 张四花色后依次给每人 2 张明牌、庄家 2 张（1 明 1 暗），昵称 `sanitizeName` ≤16 runes 快照；起手天然 21 点标 `blackjack` 并跳过，庄家天然 21 立即翻牌统一结算（同为天然 `push`，其余 `dealer_win`），全员天然而庄家非天然同样立即结算（`Result="blackjack"`）；进行中按座位顺序轮转，`#叫牌` 支持原地更新手牌并重置 45 秒（未到 21 点且不足 5 张）、爆牌 `bust`（`dealer_win`）、5 张未爆 `five_dragon`、恰好 21 或 `#停牌` 标 `stood` 并推进下一位或结算；全员无 `stood` 时庄家只翻牌不补牌，有 `stood` 才按 `<17` 补牌 `>=17` 停牌，逐人判定 `player_win`/`dealer_win`/`push`（天然黑杰克对非天然庄家为 `blackjack`，五小龙立胜）并逐人调用 `recordBlackjackStats` 计入个人战绩；`#结束多人21点` 仅发起者或群主/管理员/核心主人可中止且不计战绩。`#叫牌`/`#停牌` 在群内优先路由到本人所在的进行中牌桌，未参桌群友仍可继续单人 `#21点`；开桌/加入会拒绝已有进行中单人局的玩家，牌桌大厅/对局中的成员发送 `#21点` 会提示优先完成牌桌；私聊仅支持单人并提示去群里发起多人桌。45 秒回合超时由 `minigames.timers` 按 `Kind="bj_table"` 分发到 `expireBlackjackTable`：CAS 校验 `State=="playing"` 与 `Epoch`，强制当前玩家 `stood` 并记录 `TimeoutNote`（“X 操作超时已自动停牌”），有下一位则重置 45 秒、更新定时器并发送群通知/桌面卡并 `@下一位`，最后一位则直接庄家开牌、清定时器、发送结算卡（`StoreCardOrigin`、失败文本降级），并在通知成功或重试耗尽确认提交后写全员战绩；同群可并行存在找色差与多人桌的定时器（`minigames:timers` 记录可选 `Kind`，空串兼容旧 `seecolor`，新 `bj_table`；`upsertTimer`/`removeTimerIfEpoch` 按 `timerKind(existing.Kind)+Account+Scope` 匹配，索引上限 128、最多 16 条；每条到期项从父插件 ctx 派生 `timeoutItemBudget=20s` per-item ctx：状态阶段 4s 预算，通知阶段主预算 `scNotifyTimeout=10s`、纯文本兜底独立短预算 `tableFallbackTimeout=4s`、回滚/战绩预留 4s，主通知截止时间钳制为 `itemDeadline-回滚预留-兜底预留`、纯文本兜底钳制为 `itemDeadline-回滚预留`；找色差同样受 per-item ctx 约束）。多人牌桌超时与 `party` 同构：通知（桌面卡/纯文本兜底）全部失败时回滚到同一 `Epoch` 并恢复原定时器条目（全量状态守卫 `sameBlackjackTableState` 比较牌堆/庄家/玩家等全部字段），由下一轮 `minigames.timers` 重试；定时器条目带可选 `failures` 计数（同一 `Epoch` 连续失败第 1/2 次回滚并 `+1`，第 3 次不再回滚、按原语义推进/结算并记脱敏 `bj-table-timeout-rollback-exhausted`，成功写入新条目或移除定时器即清零）；战绩采用后置方案：`recordTableStats` 仅在通知成功或重试耗尽确认提交后执行，回滚路径不写战绩；超时路径写入的 `finished` 记录保留 `timeoutFinishedTTL=25s`（常规结束仍 1s 墓碑）以覆盖慢通知/回滚窗口，其可观察含义是该 25s 仅是内部回滚/对账窗口——期间 `#加入21点`/`#开始21点`/`#结束多人21点` 按无牌桌拒绝、`#叫牌`/`#停牌` 退回单人入口提示无进行中对局、`#21点战绩` 只读独立 TTL 0 战绩键不受影响，`#多人21点` 直接覆盖为新大厅（`Epoch=旧+1`），窗口过后记录过期后的回复与开新桌行为一致且陈旧/重复定时器不重复结算或重复写战绩；卡渲染或发送失败仍以 4s 保留预算降级等价纯文本。多人牌桌玻璃卡（`assets/bj_table.html`）沿用 760 px/DPR 2、`#ready`、`OmitBackground`、`.card` 捕获，Header `BLACKJACK TABLE`/`多人21点`/阶段胶囊（`第 X 位回合` 或 `全桌结算`），庄家手牌框（暗牌 `?`），2–6 行玩家列表（顺位、昵称、紧凑牌面胶囊横向换行固定行高 68 px（5 张/行）、点数、状态/胜负胶囊、当前回合高亮、胜利行金色强调），底栏两行操作提示/超时说明与固定页脚 `OTONASHI · 音无` / `21点多人桌 · 回复卡片 #查看原图`，高度按庄家手牌行数与每位玩家手牌行数精确计算（4 人 2 牌 758 px、6 人满桌结算 910 px），零内联 `style`/外链，压缩 ≤256 KiB；纯文本 `blackjackTableText` 清晰列出庄家与每位玩家手牌/点数/状态及提示。
  - `#给我点颜色看看`（`seecolor.go`，单人闯关 + 群聊可群友接力）：`#给我点颜色看看`（别名 `#给我点颜色`、`#找色差`）开局（`!use_picture` 或渲染不可用时明确回复“需要开启图片卡片且渲染服务可用”且不写入未出图对局），首关 `2×2` 起逐关递增到 **`16×16`（256 块）**（`side=clamp(level+1,2,16)`，第 15 关 16×16 答对得 256 分；`side<=8` 闲置 45 秒、`side>=9` 放宽为 60 秒）；色差采用平滑递减曲线（1–10 关 `46..19` 每关 -3，11 关起 `18..13`，下限 `12` 保底）与亮度感知多通道偏移（G 通道每次必差完整 delta、至少两通道同向偏移、最大单通道差等于 delta、RGB 欧氏距离 `≥√2·delta`，基色保持 70–185 安全区且 `base!=diff` 防退化），显著提升抗 JPEG 4:2:0 与二次压缩能力。支持活跃对局内**裸数字直答**（`1..256` 免写 `#块`）：规则 `minigames.seecolor` 正则不变，新增 `router.Accept(p.accept)` + 有界 `activeSC` 内存提示（`account:scope -> deadlineUnix`，容量 2048 满时淘汰过期/最早条目，`Stop` 清空，nil 安全），非纯数字/未开局/已结束/已超时/越界数字/更高优先级规则命中均静默返回 `AcceptNextPlugin` 且零 KV 读取；命中活跃提示后 `guessSeeColor(..., silentMiss=true)`，库无对局或损坏/越界静默且清理提示，1..total 按原逻辑答对晋级（返回 `AcceptReturn`）或答错回复“没猜中…”（不占规则优先级与冷却）；`startSeeColor`/`guessSeeColor`/显式 `#块` 落盘后刷新提示，`endSeeColor`/`expireSeeColor`/损坏对局/禁用开关清理定时器时同步清理；裸数字提示除开局 / 晋级刷新外，另由 `minigames.timers` 按索引自愈重建（`total=0`，仅对索引中 `Deadline > now` 的 `seecolor` 项且对应提示缺失时补建，玩法禁用时不重建；进程重启后仍进行中的对局可直接裸数字作答，命中/错答后由 `rememberSeeColor` 刷新为真实 `total`；静默越界/无对局/损坏时清理提示），不新增键空间、不在消息路径查库。`#块 <编号>` 与裸数字答错保持当前关与截止；答对按 `side²` 计分（群聊按作答者分别计分与昵称快照）、生成新 `RoundID`/`Epoch`，**渲染/压缩成功后再计算 `Deadline = now + seeColorIdleSeconds(side)`** 并刷新定时器，避免渲染耗时侵蚀答题窗口。`#结束找色`（群聊仅允许该局 `OwnerID` 发起者或群主/管理员/核心主人执行，普通群友被拒；私聊作用域本人不变）或闲置超时（唯一受控任务 `minigames.timers`：5s 周期、16 条批处理、索引 `minigames:timers` 上限 128，字段 `{Kind, Account, Scope, UserID, Epoch, Deadline}`，`Kind` 缺省空串兼容 `seecolor` 并可与 `bj_table` 同群并行、按 `timerKind` 分发且受各自玩法开关控制、校验 `Epoch`、损坏索引自动清理、日志仅 `plugin`/`stage`/`kind`；索引读取与扫描保留 4s 短预算，同一条超时通知从父插件上下文派生独立 `scNotifyTimeout=10s` 发送预算，先 CAS 结算并写群色榜/个人最佳，再发送本局结算卡或文本并记录 `StoreCardOrigin`；发图失败且父上下文未取消时保留脱敏 warn 并立即以独立发送预算降级纯文本 `seeColorResultText`，仅纯文本也失败才结束；`sendTableTaskCard` 同样在发图失败后回退纯文本）先 CAS 结算并写群色榜/个人最佳。对局键 `minigames:sc:game:<account>:<scope>`（群 `g:<group>` 共用抢答、私聊 `p:<user>` 隔离，TTL 5m/结束 1s 墓碑）；群色榜 `minigames:sc:board:<account>:<group>`（上限 512 条最高分/累计分/脱敏昵称快照，30d，CAS），个人最佳 `minigames:sc:best:<account>:<user>`；`#色榜` 群聊渲染玻璃色榜卡（按最高分降序、同分累计分降序、再按 userID 升序，前 10 + 不在榜内本人行高亮，空榜 340 px 空态），私聊回复本人最高分/累计分文本。HTML 零内联 `style`：网格仅用静态 `.grid-2`–`.grid-16` 类（9–16 格按 498/525/545/571/581/598/626/636 px 居中排布，方块等宽等高；高格数 `.tile` 圆角 7/6 px、`.tile-num` 徽标收小至 11/10 px 并保证 `1..256` 三位数不溢出不粘连），双色由整型 `uint8` 生成的 `GridCSS()` 注入；网格外新增不透明中性深灰纯色棋盘托盘 `.color-stage`（`#1E222E`、12 px 内边距、1 px 边框、18 px 圆角、`fit-content` 居中，左右占用 `2*(12+1)=26 px`），彻底隔绝网格缝隙与后方插画/JPEG 噪点，同时保留 `.card`/`.hero-bg`/`.glass` 毛玻璃与 `#查看原图`；卡高 `226 + 26 + gridHeight` 精确对应（2×2 500 px、5×5 654 px、8×8 708 px、16×16 888 px，DPR 2 为 1520×1776）；卡面 Summary 提示“回复编号或 #块 <编号>”，帮助卡找色差行说明“进行中直接发编号或 #块 N，45–60 秒闲置结算”。
  - `#小游戏帮助` 渲染 760 px/DPR 2 四行玻璃帮助卡（468 px，覆盖猜拳/记忆练习/单人与多人 21 点/找色差与原图、开关提示）并支持 `#查看原图` 与纯文本降级；`#小游戏帮助` 的“21点”行补充 `#多人21点 / #加入21点 / #开始21点` 说明；`#游艺帮助` 的 `minigames` 行保持 `#小游戏帮助 / #猜拳 / #21点 / #给我点颜色看看`，描述更新为“猜拳、记忆训练、单/多人 21 点与色差找不同”，当时保持 6 行 `745 px`（2026-12-16 追加 `p520` 后为 7 行 `797 px`）与 `#音无帮助` 11 行 `1027 px`。样卡证据见本机 `verification-logs/minigames-arcade-20261215/cards/`、`verification-logs/minigames-multiplayer-bj-20261215/cards/` 与 `verification-logs/seecolor-256-difficulty-20261215/cards/`（11 类样卡含 seecolor-16x16-pale 及压缩 JPEG）。
- `rhythmsign`（`#pgr今日人品` / `/phi jrrp`，`messages+render+storage`，`Priority 45`）：按本地自然日 + 账号 + 用户稳定生成 0–100 分与一宜一忌（`daily()` 纯文本格式与既有测试保持兼容），无定时任务；`now`/`Location` 可注入。控制面新增 `use_picture`（默认 `true`、Title“图片卡片”）：`rhythmsign.daily` 渲染 760 px/DPR 2 清亮冰晶玻璃签卡（`RHYTHM FORTUNE` / `节奏练习签` / 右上日期胶囊、大号分数与评级标签、纯 CSS 离散 `lv0`–`lv10` 进度条、宜/忌双格与尾注、`OTONASHI · 音无` / `RHYTHMSIGN · 每日节奏签`，固定 520 px，零内联 `style`/外链）；`rhythmsign.origin`（`pluginkit.OriginPattern`，不经过 `ClaimsHigherPriority`）响应 `#查看原图`/`查看原图`，卡片经 `CompressCardTo`（≤256 KiB）发送成功后写 `StoreCardOrigin` 回执，`storage` 仅用于该回执。`New()` 保持零依赖全离线渐变卡，`NewWithOptions(Options)` 由 `cmd/Otonashi/main.go` 经 `ExtraPluginsWithDeps` 注入共享 `deps.Illustration`；`use_picture:false`、`c.Render == nil`、模板/渲染/压缩失败均 100% 退回原 `daily(...)` 纯文本。`plugins/rhythmsign/{plugin,config,card}.go` + `assets/{card.css,sign.html}`；真机样卡证据见本机 `verification-logs/rhythmsign-bakery-cards-20261215/cards/`（rhythmsign-hero/pale/nohero）。
- `anime`（`#今日番剧` / `#番剧`，`messages+render+storage`）：只请求编译期固定单端点 `https://api.bgm.tv/calendar`（整体 8 秒预算、TLS 握手 5 秒、响应头 6 秒，仍小于全局 `HandlerTimeout` 30 秒；2 MiB JSON 上限；不额外下载番剧封面或缩略图）。出站保留 `pluginkit.RedirectPolicy(0)`（禁止一切 HTTP 重定向，固定端点不存在用户输入 URL 注入的 SSRF 风险）并使用 `http.ProxyFromEnvironment`（与 `memes` / `rconsole` 对齐），兼容本机显式代理以及 Clash TUN/Fake-IP（`198.18.0.0/15`）等部署环境；抓取失败时仅在真实抓取路径写受控 `slog.Warn`（`plugin=anime`、`stage=fetch`、`err_kind`（`timeout`/`network`/`http_status`/`content_type`/`body_limit`/`decode`）及必要时的 `status`），不记录代理地址/凭据、底层主机错误或任何会话信息。
  - 控制面配置：`enabled`（默认 `true`）与 `use_picture`（“图片卡片”，默认 `true`；关闭或渲染不可用时下一次消息即自动退回纯文本）；`enabled:false` 即时静默并同步在 `#游艺帮助`/`#工具帮助`/`#音无帮助` 中消失（`#游艺帮助`/`#工具帮助` 条目沿用实时可用性门控）。`Descriptor` 声明 `messages`、`render`、`storage`；显式配置 `allowed_capabilities` 时须同时包含 `render` 与 `storage`。
  - 结构化缓存：30 分钟单日正缓存 / 30 秒失败负缓存 / singleflight 并发去重只缓存结构化 `calendarData`（日期、星期、完整星期、可用总数 `Total` 与前 18 条 `{Title, Subtitle, Score}`），绝不缓存最终 HTML 或背景图，因此 `use_picture` 热开关与每次请求的共享随机背景插画立即生效；纯文本 `formatText` 与旧线上回复保持同格式（`【今日番剧】MM-DD · 周X`、`· 片名　X.X 分`、`今天暂时没有收录的番剧。`、`来源 · Bangumi 放送日历`）。
  - 毛玻璃清单卡（`plugins/anime/card.go` + `assets/calendar.html` + `assets/card.css`，与 `plugins/speech` 同源清亮冰晶玻璃视觉，零跨包 import）：760 px、DPR 2、`document_stable` + `#ready`、`OmitBackground` + `CaptureSelector: .card`；无图时晴夜琉璃靛渐变，有图时全幅 `.hero-bg` + 极薄 `.hero-veil` + 低模糊 `.glass`/`.row` 与三层深靛字影；零内联 `style="..."`、零外链，背景仅接受 `validDataURI` 白名单的 base64 `png/jpeg/gif/webp`。Header 为 `ANIME CALENDAR` / `今日番剧` / 周X 胶囊与摘要（`今日收录 N 部` / `共 N 部（展示前 18 部）` / `今日暂无更新`）；每条 `.row` 固定 56 px 高（主片名 + 原名副标题占位或单行省略、前三名金色等宽序号徽章、右侧评分胶囊有分 `X.X 分` / 无分“暂无评分”）；0 部固定 114 px 空态；footer 为 `OTONASHI · 音无` 与 `来源 · Bangumi 放送日历`。`cardHeight` = 226 + 行高/空态（0/1/10/18 部实测 340/282/840/1336 px，与真实 Chromium DOM `.card` 高度及 2× PNG 像素高度逐像素一致）。
  - 原图回执与降级：`anime.New()` 保留零依赖离线装配，`anime.NewWithOptions(Options)` 由 `cmd/Otonashi/main.go` 经 `ExtraPluginsWithDeps` 注入 `deps.Illustration`（`BackgroundImageWithOrigin`，不修改 `ExtraPluginDeps`）；卡片发送成功后用 `pluginkit.StoreCardOrigin` 记录原图与空态回执，`anime.origin`（`pluginkit.OriginPattern`，不经过 `ClaimsHigherPriority`）响应引用卡片的 `#查看原图` / `查看原图`。`use_picture:false`、`c.Render == nil`、模板错误、`RenderWithFallback` 无图、`CompressCardTo`（256 KiB 上限，超限 JPEG/PNG 压缩）失败均自动降级为同内容纯文本。
  - 离线测试全部走本地 fake transport、本地 CONNECT 代理 + 自签 TLS 上游、fake renderer 与临时 KVStore（不访问公网/真实 QQ）；真实浏览器几何与截图证据见本机 `verification-logs/anime-card-20261215/cards/`（hero-10 / pale-10 / nohero-10 / hero-18 / hero-1 / hero-0）。
- `party`（`#派对帮助` / `#大话骰` / `#你说我猜` / `#一站到底` / `#故事接龙`，`messages+render+storage`，`Priority 49`）：单包聚合四款 100% 离线群聊派对玩法；控制面 6 个 bool 开关全部默认 `true`：`enabled`、`use_picture`、`dice_enabled`、`guess_enabled`、`trivia_enabled`、`story_enabled`，任意关闭后下一次消息立即静默，`#游艺帮助` 随实时可用性隐藏。所有对局状态按 `account:group` 存 KVStore（`updateGame` 泛型 CAS 原子更新 + 闲置 TTL 回收），唯一后台任务 `party.timers`（`Every: 5s`，最多处理 16 条到期记录，索引 `party:timers` 上限 128，按 `Epoch` 校验防陈旧；每条到期项从父插件 ctx 派生 `timeoutItemBudget=20s` per-item ctx）：**状态阶段** 4s 预算处理 CAS 结算与索引/定时器写入，**通知阶段**主预算 `notifyTimeout=10s`（私聊发词 / 群通知 / 结算卡渲染与发送 / `StoreCardOrigin`）、纯文本/次级通道独立短预算 `fallbackTimeout=4s`、回滚预留 4s（主通知截止钳制 `itemDeadline-回滚预留-兜底预留`，兜底/次级通道钳制 `itemDeadline-回滚预留`），卡片渲染或发送失败改用 4s 独立预算降级等价纯文本；通知阶段全部失败时由全量状态守卫（`sameGuessState`/`sameTriviaState` 逐字段比较 Players/牌堆/位置等）保护的 CAS 回滚到同一 `Epoch` 并恢复原定时器条目，定时器条目带可选 `failures` 计数（同一 `Epoch` 连续失败第 1/2 次回滚并 `+1`，第 3 次不再回滚、按原语义推进/结算并记脱敏 `<kind>-timeout-rollback-exhausted`，成功写入新条目即清零）；超时路径写入的 `finished` 记录保留 `timeoutFinishedTTL=25s`（常规结束仍 1s 墓碑）以覆盖慢通知/回滚窗口，其可观察含义是该 25s 仅是内部回滚/对账窗口——期间 `#看题目`、加入/开始/猜/答/换词/跳过/结束均按“当前没有进行中的对局”拒绝，重新 `#发起` 直接覆盖为新大厅（新 `RoundID`、`Epoch=1`），窗口过后记录过期后的只读回复与重开行为一致且陈旧/重复定时器不重复结算；不启动游离 goroutine 或 `time.AfterFunc`。
  - 大话骰：2–6 人，`#发起/#加入/#开始大话骰`，`#开始` 私聊发 5 颗手骰并写私聊索引，投递失败时群内提示 `#看骰子` 兜底；`#叫 3个4` / `#叫骰 3 个 4 斋|飞` 校验叫数 2..总骰数与轮转，比较 `Count*6 + faceOrder(face, pure)` 严格递增（飞模式 1 可当万能且点序 `2<3<4<5<6<1`，斋模式 `1<2<3<4<5<6`；喊斋或叫 1 后本局锁定不可退回飞）；任意非刚叫骰者 `#开蛊` 结算（命中 ≥ 叫数叫骰方胜）并出毛玻璃结算卡（6 人满局 640 px），`#大话骰规则` 完整说明规则，`#结束大话骰` 限发起者或管理员。
  - 你说我猜：2–8 人、206 条自编健康中文词库，每人轮流 1 轮出题；`#开始` 私聊发词（失败群内提示 `#看题目`），出题人可私聊/群内 `#看题目`、`#换词`（每轮 1 次并重置 90 秒），其他玩家 `#猜 <答案>`（忽略大小写与首尾空白，出题人不可作答），答对双方各 +1 分（答题者正确分/出题人助攻分），`#跳过本词`、`#结束你说我猜`；每题 90 秒超时由 `party.timers` 自动揭晓并推进/结算，完结出毛玻璃积分卡（`GUESS PARTY`）。
  - 一站到底：2–10 人、118 道离线四选一题库，`#开始` 按顺位 @ 当前玩家并在 20 秒内 `#答 A/B/C/D`（大小写无关、仅当前顺位响应）；答对 +1 题切入下一位存活玩家出新题，答错/超时淘汰并揭晓正确答案；仅剩 1 人直接出毛玻璃站神战绩卡（`TRIVIA KING`），题库打光仍多人存活按共同存活者并列站神结算（绝不越界）；`#结束一站到底` 限发起者或管理员。
  - 故事接龙：2–8 人、66 个健康关键词 + 12 个开篇句，`#开始` 给出开篇与首段关键词，当前玩家 `#续写` / `#讲述` 4–160 rune 正文（拒绝控制/格式/双向控制符并折叠空白），过程中仅纯文本确认并给出下一关键词 @ 下一位；每人 2 轮或满 12 段自动完结，`#结束故事接龙`（发起者或管理员）在已有 ≥1 段时提前结算为一次性毛玻璃故事合集卡（长文用与 notecard 同源的 `wrapCount` 混排折行模型与固定块高逐像素校准，实测 10 段混排长文 1410 px）。
  - 毛玻璃卡片（`plugins/party/card.go` + `assets/{card.css,help.html,dice.html,score.html,story.html}`）：与 anime/speech 同源清亮冰晶玻璃，760 px / DPR 2 / `document_stable` + `#ready` + `OmitBackground` + `CaptureSelector: .card`；零内联 `style`/外链，背景仅接受 `validDataURI` 白名单 base64；经 `pluginkit.CompressCardTo`（≤256 KiB，超限转 JPEG）后发送，成功后 `StoreCardOrigin` 记录原图回执，`party.origin` 响应引用卡片的 `#查看原图`/`查看原图`（任务发送的卡片按群作用域回执）；`#派对帮助` 固定 8 行 716 px；`use_picture:false`、`Render==nil`、模板异常、无图、压缩失败均 100% 回退等意纯文本；`cmd/Otonashi/main.go` 经 `ExtraPluginsWithDeps` 注入共享插画 `partyCardBackground`。
  - 离线测试：`plugins/party/*_test.go` 覆盖词库合法/去重、四玩法全部边界与权限、CAS 并发加入、私聊兜底失效、定时器批次/陈旧 Epoch/开关/脱敏日志、卡片渲染/回执/降级与 256 KiB 压缩；`render_smoke_test.go` + `go-render/internal/renderer/browser_party_geometry_test.go` 真机 Chromium 覆盖 7 类样卡（帮助有图/无图、6 人大话骰结算、你说我猜/一站到底积分、10 段混排故事长文极浅底图/无图），截图证据见本机 `verification-logs/party-plugin-20261215/cards/`。
- `p520`（`520卡池` / `咱俩试试？`，`messages`，`Priority 49`）：每年 5 月 20 日 00:00–24:00（上海固定 UTC+8，不依赖宿主 tzdata）开放的离线 520 限定卡池，兼容上游裸口令与可选 `#`/`/` 前缀；`520卡池` 公示抽取池 14 个结果、原始权重（总权重 101）及按权重计算的真实百分比，`咱俩试试？` 在窗口内按可注入随机源加权抽取并只回复命中名称，窗口外回复下次开放日期；不声明 `storage`/`render`、不触网、不使用上游模板与表情公告。上游公告中不在抽取池内的“？？？”3% 幽灵项已剔除，概率表完全由抽取池生成；`p520.NewWithOptions(Options{Now, Rand})` 支持注入上海时钟与确定性随机源，`New()` 为生产零依赖装配；`#游艺帮助` 新增“520卡池 / 咱俩试试？”一行。
- `notecard`（`#md <正文>`，仅核心主人，`messages+render`）：离线排版标题、列表、引用与普通段落，正文经安全正则/前缀解析（兼容 `#md` / `/md` / `#MD`，不再硬切片），数据转义、不读文件/URL/原始 HTML/脚本；卡片 700 px、DPR 2、`document_stable` + `#ready`，折行宽度与行高按真实 Chromium 实测校准并保留 ≥16 px 底部安全余量，失败回退纯文本。
- `bakery`（`#面包帮助` / `#面包商店` / `#买面包` / `#啃面包`（别名 `#吃面包`）/ `#面包记录` / `#面包排行`，`messages+render+storage`，`Priority 48`）：每个用户独立背包键 `bag:<account>:<group>:<user>`（CAS，30 秒冷却、30 天 TTL、最高 9999 个），群榜键 `board:<account>:<group>` 保持 `map[int64]int` JSON 兼容（最多 1024 人，8 次 CAS）仅在余额变化时轻量同步；写入 `inventory` 时顺带记录 `Name`（`json:"name,omitempty"`，`Sender.Card` 回落 `Sender.Nickname`，过滤控制/格式/双向控制符并折叠空白、限 16 runes，零额外群查询）。`#买面包` 与 `#啃面包`/`#吃面包` 保持原有纯文本快回、冷却校验与 CAS 逻辑。控制面新增 `use_picture`（默认 `true`、Title“图片卡片”）：`#面包帮助`/`#面包商店`（群聊与私聊）渲染 4 行帮助卡（468 px），`#面包记录`（群聊）渲染个人记录卡（持有/吃掉/本群排名/购买冷却，408 px），`#面包排行`（群聊）按 `board` 排序（同分按 userID 升序）渲染最多前 10 名并附不在前 10 的本人行（高亮自己，56 px 行高；空榜 340 px 空态卡），昵称快照只对展示行按 `bag` 读取一次、旧记录无昵称回退 `群友 #N`，不泄露完整 QQ 号、不调 OneBot 查询 API；`bakery.origin`（`pluginkit.OriginPattern`，不经过 `ClaimsHigherPriority`）响应 `#查看原图`/`查看原图`，`New()` 保持零依赖离线渐变卡，`NewWithOptions(Options)` 经 `ExtraPluginsWithDeps` 注入共享插画；`use_picture:false`、无 renderer、模板/渲染/压缩失败均退回原 `help` / `【我的面包】还剩 X 个，累计吃掉 Y 个。` / `b.ranking(user)` 文本。`plugins/bakery/{plugin,config,card}.go` + `assets/{card.css,help.html,record.html,board.html}`；真机样卡证据见本机 `verification-logs/rhythmsign-bakery-cards-20261215/cards/`（bakery-help-hero / bakery-record-hero / bakery-board-hero / bakery-board-nohero）。

**聚合帮助目录**：`helpDirectEntries` 只保留既有 6 项（`rconsole`、`memes.core`、`miao.profile`、`stats`、`webpage`、`speech`），不在主目录平铺扩展。11 个扩展条目归入 `helpFeatures` 的两个标准分组供两个新二级作用域展示：`#游艺帮助`（`logier.help.games`，`^#?(?:游艺|娱乐|游戏)帮助$`）展示“群聊游艺”（`gomoku`/`idiom`/`minigames`/`bakery`/`rhythmsign`/`party`/`p520`），`#工具帮助`（`logier.help.tools`，`^#?(?:工具|扩展)帮助$`）展示“实用扩展”（`reminder`/`texttools`/`anime`/`notecard`；`#md` 条目 `MasterOnly`，普通群友视图自动隐藏；`gomoku`/`idiom`/`bakery`/`party` 标 `GroupOnly` 私聊不显示）。主目录 `mainEntries` 仅在该组至少有一个扩展插件当前运行且启用时加入“游艺/工具”目录行：只挂内置集仍为 9 行 `923 px`，全部扩展启用时为 11 行 `455 + 11×52 = 1027 px`（< 1500 px 分页上限；`party` 追加后主菜单保持 11 行 1027 px，`#游艺帮助` 为 6 行 745 px；2026-12-16 追加 `p520` 后 `#游艺帮助` 为 7 行 797 px 且主菜单仍 11 行 1027 px），分页、封面 `plugin_covers` 与纯文本降级均沿用既有实现。`#音无帮助` 的 Usage 提示同步提及 `#游艺帮助` / `#工具帮助` 并保持 4 行高度模型不变。

### 网页检查三切片（`plugins/webpage`、`plugins/webpage.github` 与 `plugins/webpage.auto`）

`plugins.settings.webpage` 独立配置，默认 `enabled: false`、`master_only: true`。开启后注册三组命令：`#网页截图 <url>`、`#解析网页 <url>`、`#http状态` / `#http状态查询 <url>`。`#解析网页` 先走插件内标准库静态 HTTP 提取（2 MiB 响应上限、8 秒静态子超时、逐跳重定向校验、DNS 全地址校验与固定 IP 拨号），遇到 SPA 特征或静态请求失败再升级到 `go-render` 浏览器；`always_browser_on_parse: true` 可跳过静态路径。静态解析与纯 HTTP 状态在浏览器路径使用 `dom_content_loaded`，截图与 `both` 仍使用两阶段 `load`（先交互、再最多 5 秒等完整加载，超窗后等一帧抢拍），避免正文提取或慢资源被完整加载拖死。显式 `#网页截图` 保持“标题+链接+状态+尺寸”文字加图片，默认 PNG，不受自动切片的 JPEG 默认影响。截图与浏览器解析需要 go-render 启动参数 `-allow-webpage=true`，否则返回明确禁用提示。`allow_private_hosts` 只影响插件静态路径，浏览器路径始终受 go-render 公网 SSRF 策略约束；生产默认 `false`。截图沿用 8 MiB 上限，超限只回文字。`screenshot_timeout_seconds` 默认 15、`max_text_runes` 默认 1500。

`plugins.settings.webpage`、`["webpage.github"]` 与 `["webpage.auto"]` 均支持 `proxy_url`，默认空字符串关闭。需要经本机 Clash Verge 等本地 HTTP 代理出站时填 `http://127.0.0.1:7897`，并同步给 go-render 加 `-webpage-proxy http://127.0.0.1:7897`；插件静态路径复用该代理的受控 `http.Client`，仍逐跳校验域名、端口与内网主机名。畸形代理值 fail-closed，不退化直连。

`plugins.settings["webpage.auto"]` 是同一 webpage 包内的独立插件切片（`AutoPluginID = "webpage.auto"`、`AutoPriority = 5100`），默认 `enabled: false`；它与显式切片共享同一套 SSRF 策略、静态抓取、浏览器解析、格式化与截图尺寸校验，但拥有独立的生命周期、冷却和去重状态。开启后不需要命令前缀：从各 text 段拼接的整条消息中取首个 `http/https` 链接（只处理 text 段，忽略图片 JSON），按空白、ASCII `<>"'` 与中文全角标点划界，剥离 URL 尾部零散标点并按配平规则保留成对括号。`mode` 只接受 `extract` / `screenshot` / `both`，默认 `extract`；`screenshot_format` 默认 `jpeg`，仅接受 `jpeg` / `png`，`screenshot_quality` 默认 85 且限制 1..100，`include_text` 默认 `false`。`mode: screenshot` 默认只发 1 个 `image` 段（首屏 JPEG），不附标题、链接或状态文字；`include_text: true` 才恢复“文字+图片”。非 HTML、主文档 `status_code >= 400` 在自动截图分支视为失败，`reply_errors: false` 时静默。`cooldown_seconds` 默认 15（按账号+群+用户），`dedup_seconds` 默认 60（同群+规范化 URL，去 fragment，0 关闭），主人与普通成员共用去重。`reply_errors` 默认 `false`，网络失败、404/403、非 HTML、私网/域名拦截全部静默；开启后才对合法 URL 的超时、状态码或域名拦截发一句简短失败提示。域名、私网、大小、模式与截图格式/质量配置异常一律 fail-closed，不放行。

`plugins.settings["webpage.github"]` 是同一包内的 GitHub 裸链接切片（`GitHubPluginID = "webpage.github"`、`GitHubPriority = 4600`），默认 `enabled: false`、`master_only: true`，只声明 `messages`，因此不依赖 go-render 或 `webpage` 能力。它只从 text 段识别首个 `github.com/<owner>/<repo>`（支持 `https://`、裸域名、`.git` 后缀及 `/issues/<n>`、`/pull/<n>`），过滤 `topics`/`features` 等非仓库顶层路由；先按与自动切片相同的 SSRF、代理和冷却门控，再静态抓取页面，优先使用页面 `og:image`/`twitter:image:src`，缺失或非 GitHub 图片域时回退 `opengraph.githubassets.com`。图片下载只允许 `github.com`、`githubassets.com`、`githubusercontent.com` 根域及子域，仍叠加管理员 `blocked_domains`，不会拉取第三方或私网图片。成功获取预览图时**只发送 1 个 `image` 段**，不附带 `GitHub：`/`简介：`/`摘要：` 等文字；只有图片地址为空、超限、非 200 或解码失败时，才降级为纯文字摘要，`max_text_runes`（默认 260，0 表示只显示仓库名与简介）和 `include_url`（默认 `false`）仅作用于该降级路径。`dedup_seconds` 默认 60、`reply_errors` 默认 `false`；成功回复后才写群级去重，404/网络失败不占去重窗口。

显式 `#网页截图` / `#解析网页` / `#http状态`、`webpage.github`、`webpage.auto` 与 `rconsole` 的五个被动链接入口都通过公开 `CommandArbiter.ClaimsHigherPriority` 仲裁，不会双回复；`webpage`（37）先接管显式命令，`rconsole`（4500）先接管平台裸链接，GitHub 裸链接归 `webpage.github`（4600），其余普通网页裸链接才由 `webpage.auto`（5100）解析。详细契约与阻断集合见 ADR 0013。

QQ / NapCat 分享卡片的 `json` 段也进入同一条链路：`pluginkit.ExtractJSONCardURLs` / `ExtractCardURLsFromData` 按 `qqdocurl > jumpUrl > url > 标量兜底` 的有界提取（64 KiB payload、深度 16、节点 1024、单 URL 2048 B、最多 32 个候选），拒绝 userinfo、显式端口、非 HTTP(S) 与危险字符。`webpage.github` 与 `webpage.auto` 的 `Accept` 先检查是否含 `json` 段，再用 `ClaimsHigherPriority(eventText)` 让出显式命令；逐个候选 URL 再查 `ClaimsHigherPriority(cardURL)`，平台卡片让给 `rconsole`，GitHub 卡片让给 `webpage.github`，低优先级切片不会补位。候选仍复用原配置/域名/私网/冷却/去重/8 MiB 限制；只有实际回复成功才返回 `AcceptReturn`。原始卡片 JSON 不进入回复或日志。默认随两切片既有 `enabled` 开关生效，无新增必填键。

**三态语义（缺省 / 空值 / 显式 false 或 0）**：YAML 中 `debug.enabled` 缺省与显式 `enabled: false` 等价，都为 `false`；只有显式 `enabled: true` 才开启。整数字段缺省取默认值，显式 `0` 会覆盖默认值并由正数校验拒绝；字符串字段缺省与显式空串都为空，必填校验同样拒绝。`cmd/Otonashi-bench` 的 `-store` 是标准库 `flag.Bool`：标准库无法区分“未设置”与“显式 `-store=false`”，二者等价为 `false`，本实现不引入三态区分；若将来需要区分缺省与显式 false，必须改用指针型解析，而不是在现有 bool 上改变行为。

### 触发统计与指令排行（`plugins/stats`）

计数发生在调度中心，而不是插件里：`internal/plugin` 在规则执行后按三阶段记录结果（规则阶段 / Accept 接管 / 会话延续），成功判定为 `err == nil` 且返回 `sdk.Stop`（Accept 为 `sdk.AcceptReturn`）。只统计“已处理”的指令：`sdk.Next` 让行、权限拒绝、调度冷却、开启去重与配置关闭都不产生触发；权限拒绝与冷却分别进入独立的诊断计数器。事件先做内存聚合，由 30 秒周期任务与停机 Flush 合并进 `yzgo:stats:v1` 命名空间；群事件同时写全局桶与本群桶，私聊只写全局桶，日桶保留 90 天、月桶与累计桶永不过期。停机时在 `store.Close()` 之前完成最后一次 Flush，因此进程内已计数但尚未落盘的增量不会随正常退出丢失。2026-12-15 可靠性修复：冷读 `Bucket` 若撞上 `flushing` 进行中且 `persisted[key]` 尚未建立，会把刚读到的 KV 基线与 `flushing`/`pending` 实时增量合并返回（跨桶 `persistEpoch` 变化时不污染读缓存也不丢基线）；`incrementLocked`、`flushLeftovers` 与 `mergePendingLocked` 通过 `dirtyBucketCountLocked` 共同守卫 `len(pending) <= MaxPendingBuckets`、`len(pending ∪ flushing) <= MaxPendingBuckets` 与单桶条目数 `<= MaxEntriesPerBucket`，失败回滚/残留归还不把上限撑到 2 倍。

`plugins/stats` 是该数据的唯一展示面，只读消费 `Provider`，不写任何插件键、不声明 `storage`，因此它不会改变统计口径，也不会与采集链争抢写入。命令：

- `#指令排行`（群内，`PermissionAll`）：本群榜单卡片，可带窗口参数 `total`/`累计`、`month`/`本月`、`day`/`今日` 覆盖配置里的 `window`；`#今日指令排行`、`#本月指令排行`、`#触发排行`、`#功能排行` 是同一规则 ID 的别名，前缀形式直接锁定窗口，私聊使用会提示去群里看。
- `#全局指令统计`（`PermissionMaster`）：全账号累计 / 今日 / 本月与拦截异常（失败、拒绝、冷却），榜单默认今日；带 `累计`/`本月`/`今日` 参数时只切换榜单窗口，四格汇总仍固定展示三个窗口。
- `#指令统计 <关键词>`（`PermissionMaster`）：按插件 ID、插件显示名、规则 ID 与描述做不区分大小写的子串匹配，展示命中条目的窗口触发数与占本窗口比例（保留一位小数）；最多附带 6 条同关键词条目。

`stats` 的 `Priority` 是 `38`，落在显式指令区间：晚于内置文本命令（logier/webpage 的 34–37），早于 `bench`（50）与被动链接切片（`rconsole` 4500、`webpage.github` 4600、`webpage.auto` 5100），所以 `#指令统计 <关键词里带链接>` 会先被本切片接管，不会被 `webpage.auto` 抢走。

卡片版式按真实 Chromium 实测校准：纸张用 `display:flex`、内容区 `flex:1 0 auto`、页脚 `margin-top:auto`，页脚始终贴住纸张底边；高度由 `cardBaseHeight`（344）+ 行数 × `cardRowHeight`（68）拟合，空态与明细卡各有独立基准，`top_n=20` 也不裁切。全 0（累计与当前窗口都为 0）时直接回一句纯文本提示，不再渲染空白大图。

`plugins.settings["stats"]` 的 `enabled`/`master_only`/`top_n`（夹取 3–20，默认 10）/`window`（默认 `day`）/`cooldown_seconds`（默认 3，进程内节流，命中窗口内静默让行）/`show_footnotes` 只影响展示，不影响是否统计。无法渲染时回落到纯文本榜单，信息量按屏幕一屏裁剪。插件的 `cooldown_seconds` 走进程内节流，因此不会出现在引擎的 `cooldown_total` 诊断计数里；引擎侧冷却是调度中心自己的 `sdk.Rule.Cooldown`，两者语义不同。

### 椰奶插件组（`plugins/yenai`，ADR 0026）

`plugins/yenai` 是行为参考 TRSS-Yunzai `yenai-plugin` v1.4.0（GPL-3.0，yeyang）后**纯 Go 重写**的独立领域组；没有复制上游源码、图片、字体或 HTML/CSS 资源。上游目录只读，状态卡为自建内联 HTML + 系统字体。上游 README 的“仅供内部交流/非盈利、素材来自网络”声明记录在 ADR 0026，公开前必须处理；音无自身许可证已定为根 `LICENSE` 的 MIT（Otonashi contributors，与 `AGENTS.md` §7 一致），不再未决。配置段为 `plugins.settings["yenai.assistant"]`、`["yenai.state"]`、`["yenai.nsfw"]`；三者的 `enabled` 默认分别为 `true`、`true`、`false`，字段由各自 `ConfigSchema` 暴露给控制面。

三个切片可独立启停：`yenai.assistant`（`messages`、`storage`、`render`，priority 4900）负责事件通知（含被动撤回转发）、主动发送、合并转发、戳一戳、引用式 `#撤回` 分级、申请/邀请登记、群成员只读查询与 `#椰奶帮助` 玻璃图片卡；`yenai.state`（`messages`、`storage`、`render`）提供 `#椰奶状态` 标准卡与 `#椰奶状态pro` / `#状态pro` 详细卡；`yenai.nsfw`（`messages`，priority 4910）默认关闭，只有 `enabled: true` 且命中 `allow_users`/`allow_groups` 或 `IsMaster` 主人时才可达（群主 `IsOwner` 不是主人，2026-12-13 起不再作为任何全局能力的放行依据）。装配只改 `cmd/Otonashi/main.go`：用 `app.Options.ExtraPluginsWithDeps`（通用注入点，提供共享插画 provider 与脱敏的 `observability.StatusSnapshot`/`HostSnapshot`）构造 `yenai.NewAssistantWithOptions` 与 `yenai.NewStateWithOptions`，并为 `AssistantOptions.RecallAvatar` 注入复用 `pluginkit` 群/好友头像通道（1.5s 超时、24h 缓存）的取图回调（`nil` 时撤回通知保持纯文本、零网络）；`internal/app` 无插件专用分支，`DisableBuiltinPlugins` 下 provider 为 nil 并回落无图渐变、状态卡宿主块显示 `—`。手输消息 ID 的撤回命令已于 2026-12-13 下线；引用式 `#撤回` 由两条正交路径承担：主人走 `builtin.system.recall`（双删），非主人走 `yenai.recall.quoted`（分级，见下）。

事件侧订阅 `group_recall`/`friend_recall`/`group_increase`/`group_decrease`/`group_ban` 与 `request.friend`/`request.group`。撤回默认关闭：开启 `recall_forward_group` / `recall_forward_private` 且存在有效收件人后，插件把非机器人、非主人的消息暂存在 `recall:msg:<account>:<message_id>`（TTL `recall_store_seconds`，默认 600，超 64 KiB 不写；2026-12-15 起写入 `{sender_name, segments}`，发信人快照经控制字符清洗与 ≤32 runes 截断，加入 `sender_name` 会超 64 KiB 时自动丢弃快照保正文，`readRecallStash` 兼容旧版 `[]sdk.Segment` 数组）后撤回时只向有效收件人私聊发送通知，不回落原会话；群名称经可选 `sdk.GroupInfoQuerier` 查询并做纯内存有界缓存（256 项、命中 6h、失败负缓存 60s、单次 1.5s 超时、`Stop()` 清空、零额外 KV 写，失败回落群号），群撤回区分 `【椰奶】群聊撤回`（`撤回人：`）与 `【椰奶】群聊管理撤回`（`撤回管理：` + `被撤回人：`），群聊行 `群聊：<群名>（<群号>）`，好友撤回去掉重复撤回人行只保留 `好友：<identity>`；`recall_avatar`（默认 `true`）开启且注入了 `AssistantOptions.RecallAvatar` 时，元数据与头像以 `[图片, 文本]` 发送，图片发送失败立刻重发纯文本（绝不丢撤回提醒），非法 MIME/空/超限载荷直接忽略；群撤回与含特殊段（`record`/`video`/`forward`/`xml`/`json`/`file`）的好友撤回走合并转发，好友撤回的普通展示段（`text`/`image`/`face`/`at`/`reply`）直接私聊还原内容、`reply` 段洗成 `[引用消息] ` 前缀；合并转发不可用或直发失败时降级文本含最多 300 runes 的截断摘要与 `[图片]`/`@` 等混排线索，摘要只入收件人私聊、不入日志；未准备通知的路径返回 `sdk.Next`，不污染 `yenai.notice` 触发计数。通知时间行与申请台账 `At` 走可注入的 `AssistantOptions.Location`/`Now`（`nil` 保持本机时区与 wall clock）。`notify_group` 只服务申请、进退群、禁言等原有通知。引用式 `#撤回`（非主人）：`quoted_recall` 默认开启，群管/群主可撤他人消息、群友可撤机器人消息（`quoted_recall_member_bot` 可关）、私聊只能撤机器人自己的消息；目标一律经 `c.Query.GetMessage` 核验发送人与群归属，查询不可用或跨群 ID 一律静默；撤回成功后在群聊尽力撤回指令本身（失败忽略），失败则回固定提示且不删指令、不建游离定时器。申请/邀请只登记、不提供同意/拒绝：`requests:<account>` 最多 200 条、默认 30 天 TTL；`allow:<account>` 最多 200 项；跨请求读改写全部 `CompareAndSwap`。`flag` 只用于去重，不进入回复、日志或只读端点。所有消息入口先校验账号与目标 ID 为正数；命令冲突同时问 `ClaimsText`、`ClaimsLiteral`、`ClaimsHigherPriority`，任一命中即让行（`#撤回` 的两个入口按 `IsMaster` 正交分工，不走仲裁）。

NSFW 门禁是硬边界：未显式开启时零回复、零请求、不落到其它 NSFW 路径；开启后只允许显式命令，没有事件播报、定时或后台预取。出站使用 `Proxy=nil` 的独立策略客户端，自行解析并只拨号公网 IP，重定向逐跳复核，`GotConn` 再核对实际对端；默认拒绝回环/私网/link-local/组播/CGNAT/文档保留网段。JSON ≤2 MiB、图片 ≤8 MiB、单边 ≤4096、像素 ≤8 MiB、GIF ≤120 帧，只接受 JPEG/PNG/GIF 完整解码；失败一律文本降级。`api_token`/`pixiv_token`/`bika_username`/`bika_password` 均为 `Secret: true`，只写不读。P 站/哔咔默认走 HibiAPI，瑟图走 `api.lolicon.app/setu/v2`，真实公网响应结构与凭据可用性尚未在本轮生产验证。

状态卡（`#椰奶状态` / `#椰奶状态pro` / `#状态pro`）按 `(账号, 会话)` 读取登录信息与群成员快照，最多展示 8 人，要求 `accountID > 0` 且主人或助手白名单可见。规则正则 `(?i)^#(?:椰奶状态(?:\s*(pro))?|状态\s*(pro))\s*$` 覆盖标准与 Pro 两种写法、大小写不敏感，**不匹配 `#状态`/`#统计`**，`builtin.system.status` 完全不受影响。760 px、DPR 2、`document_stable` + `#ready`、`OmitBackground`；成员按 2 列网格，标准版高度 `428 + 36 × ⌈成员/2⌉`（无成员 469），Pro 版再加 271 基线与 `47 × per-core 网格行数 + 31`、`24 × Top 插件行数 + 40`，统一加 12 px 余量并夹在 320–1500（数值来自 Chromium 760 px 实测）。标准版给出登录号/昵称/在线与运行时长、四格总览（CPU 占用与核数、内存已用/总量与 RSS、分发/消息/丢弃计数、运行插件与 OneBot 断连）与成员快照；Pro 版额外加 `PRO` 徽章、每逻辑核热力矩阵（无 per-core 数据则隐藏矩阵）、Go 运行时明细、分发/渲染/断连链路与 Top 5 插件触发占比。数据全部来自 `NewStateWithOptions` 注入的脱敏 `StateRuntimeStatus`（由组合根把 `observability.StatusSnapshot` 与共享宿主采样器投影成数值），不含 hostname、路径、命令行、IP、token 或 PID；动态比例只走 `lvN`/`cN`/`grid-N` 离散类名，模板零内联 `style`，插画经共享 `logier.illustration`（`kind` 为 `yenai.assistant`）注入。2026-12-14 起模板按 `class="stage{{if .HeroURI}} has-hero{{end}}"` 分两套底态：有插画走真正通透的白玻璃（`.veil` 160° 白雾降到 `.20/.10/.22`，`.card` `rgba(255,255,255,.58→.42→.32)` 并加 `backdrop-filter: blur(10px) saturate(1.18)`，内层格 `.50`、`.core.c0` `.50`，冷蓝描边 `rgba(105,138,204,.26)` 分层），插画的人物轮廓与背景色在卡片中部清晰透出；无插画保持雾蓝渐变（`.card` 约 `.64/.52`、内格 `.60/.66`），不偏暗发灰。通透化同步加深文字（主色 `#14203d`/`#101b36`，次级 `#344468`–`#435478`）并给直接铺在玻璃上的标题、时间、分组标题与页脚加 `text-shadow` 白晕托底，Chromium 实测文本区玻璃中位亮度对次级文字仍有 4.9:1 以上对比度。模板缺失/解析失败/渲染失败/超时/超限/空图时回发一条包含对应版本全部数值的纯文本，绝不发半张图；零参 `NewState()` 保留零依赖形态，宿主块显示 `—`。控制面插件目录通过 Descriptor 自动展示三个切片，不新增 `/api/system` 字段。

`#椰奶` / `#椰奶帮助` / `#椰奶 help` 统一为 760 px、DPR 2、`document_stable` + `#ready` 的通透玻璃帮助卡，模板 `assets/help.html` 只补无图标行距，主体直接使用公开 `pluginkit.PosterGlassCSS`，不 import `plugins/logier`、不复制其私有模板或缓存。背景与 logier / rconsole 帮助卡逐字同源：共享 160° 淡渐变 + `{{.BackgroundCSS}}`，插画由 `cmd` 注入的共享 `logier.illustration` provider 提供（按 `account + group` 缓存 30 分钟、最多 4 项）；无图 / provider 为 nil / 出错时 `BackgroundCSS()` 返回 `none`，与其它帮助卡一样是半透明渐变，没有椰奶专用不透明底，插件自身不发网络请求。卡片自 2026-12-14 起为五组十五行（主动动作、只读与成员、白名单与状态、实用工具、扩展能力；新增 `#取直链`、`#取face`、`#看头像 / #取群头像`），高度按 `389 + 44 × 分组数 + 52 × 行数` 推导（当前 1389 px，Chromium 700×1389 实测单页无折行）；`Usage` 第 2 条为“引用消息发 #撤回 可分级撤回；引用卡片发 #查看原图 取背景原图。”，帮助里不单列 `#撤回` 行以免与 `builtin.system.recall` 归属歧义；标题、分组、命令、说明、三个真实统计、页脚和文本兜底共用同一数据模型。成功时只发一条 inline PNG/JPEG；`c.Render` 缺失、模板缺失/解析/绑定失败、渲染失败/超时或空图时只发一条完整纯文本，不追加 renderer 的 `Text`、错误、URL、本机路径或堆栈。`#椰奶帮助 nsfw` 仍由默认关闭的 NSFW 切片处理，`#椰奶状态` 仍走 `state.html` 状态卡。

`#查看原图` 回执（2026-12-14）：`BackgroundImage` 增加 `Original`/`OriginalMIME`，组合根用 `picture.OriginalImage()` 与 `logier.IllustrationOriginalBytes` 同时注入卡片 URI 与原图；帮助卡与状态卡发送成功后调用 `pluginkit.StoreCardOrigin`（无插画时写 `Empty` 回执），并以不套 `p.claim` 的薄包装注册 `pluginkit.OriginPattern`（`yenai.help.origin` / `yenai.state.origin`，Priority 均 4900；logier/deer/memes/rconsole/miao 已占用同一字面量，套 `commandAllowed` 会永远让路）。共享链负责让行与链尾兜底，引用帮助卡或状态卡发送 `#查看原图` 各自由对应切片返回原图且只回一次；未注入 provider 的零参构造不回答。

实用工具（普通用户可用，只受 `enabled` 与命令仲裁约束）：`#取直链` 只从当前或引用消息的 `image`/`file`/`video`/`record` 段取 `http(s)` URL，拒绝 `user:pass@`、控制字符、本地路径与 `base64://`，去重最多 10 条，≥2 条优先合并转发、不可用时降级一条文本；`#取face` 兼容 string/int/int64/float64/json.Number 的 face id，去重最多 10 个，单个直发、多个优先合并转发；`#看头像`/`#取头像`/`#看群头像`/`#取群头像` 支持手填 ID、`@成员`（`@全体成员` 明确拒绝）、引用消息与当前会话，`取` 只回 640 头像直链，`看` 依次尝试 640/100、单次 5s、≤2 MiB、`image.DecodeConfig` 只接受 jpeg/png 与 16–4096 边长，校验通过才发送字节，失败回固定文案。

通知细分（2026-12-14）：`on_admin_change`、`on_friend_change`、`on_private_poke` 三个默认开启的开关（受 `notify_enabled` 约束）新增 `group_admin`（设/撤管理）、`friend_add` 与好友私聊戳一戳（`notify + sub_type == "poke" && GroupID <= 0`，群戳不播报以免与 `logier.poke` 重复）；`group_increase`/`group_decrease`/`group_ban` 区分 Bot 自身与普通成员。Bot 自身变动与好友事件走“`notify_group` 且不等于产生事件的群 → 发该群，否则逐一私聊 `recallRecipients`（`recall_forward_masters` 或回落 `plugins.masters`）”，至少 1 位成功才 `sdk.Stop`；全部失败记脱敏告警并返回 `sdk.Next`，绝不把“机器人被踢出群”发回该群、也不把台账发给刚加的陌生好友。

### 存储并发原语与出站 HTTP 加固（2026-12-14）

- **`yenai` `CompareAndSwap` 参数序修复（线上必现 Bug）**：`plugins/yenai/store.go` 的 `updateAllow` / `appendRequest` 曾把 SDK 契约的 `CompareAndSwap(ctx, key, expectedOld, newValue, ttl)` 写成 `(encoded, old)`，而 `fakeStore` 把两个形参的名字与语义一起写反，于是单测全绿、真实 SQLite/Redis 上从第一次写入起 100% 冲突失败（`#椰奶许可`、`#椰奶移除`、好友/加群申请台账全部落不了盘）。现统一为 `(old, encoded)`：`Get` 返回 `sdk.ErrKeyNotFound` 时显式 `old = nil`（“要求键不存在”），其余成功读取一律用原始字节；`appendRequest` 对 `retentionDays <= 0` 回落默认 30 天；重试预算从 8 提到 32（`storeCASAttempts`），重复添加直接返回“已在白名单中”而不做无意义重写。`fakeStore` 同步纠正并加编译期接口断言，另以 `internal/app/yenai_sqlite_e2e_test.go` 在真实 `storage.SQLite` 上跑通「首次写入 → 追加 → `#椰奶名单` 核实 → 移除 → 再加 → 好友申请入账 → 重开库复核」。
- **申请台账失败不再静默**：`handleRequest` 捕获 `appendRequest` 错误并记 `slog.Warn("yenai request ledger write failed", plugin/stage/account)`，错误经 `sanitizedLedgerErr` 归一为受控分类（上下文取消/超时、存储不可用/已关闭、命令失败、TTL 非法或固定“写入失败”），不含申请人的 QQ 号、群号、附言或 flag；`notify_enabled` / `on_request` 与 `sdk.Next`/`sdk.Stop` 语义不变。
- **出站 HTTP 重定向纵深收紧**：`pluginkit` 新增稳定导出 `RedirectPolicy(maxRedirects)`（`NewHTTPClient` 复用同一实现：跳数上限、仅 `http`/`https`、拒绝 `user:pass@`、跨 host 剥离 `Authorization`/`Cookie`/`Proxy-Authorization` 并保留 `Referer`）。`rconsole` 的 B 站专用池、`memes` 默认生成器客户端与 `miao/profile` 未注入客户端时的回落客户端都挂上该策略；`memes.fetchImage` 额外拒绝带 userinfo 的图片 URL。故意**不**加任何 `bilibili.com`/`hdslb.com` 域名白名单（会误杀 `*.bilivideo.com` 等官方流节点），也不给 `ProxyFromEnvironment` 的客户端加回环拨号拦截（会误杀 `127.0.0.1:8000` 的托管 meme 服务与本地 HTTP 代理）。
- **申请表/白名单损坏记录拒覆与如实回执（2026-12-15）**：`yenai/store.go` 的 `updateAllow` / `appendRequest` 对已存在键统一走 `decodeStoredRecord` 分类——缺失（`sdk.ErrKeyNotFound`）走 `old = nil` 的创建语义，合法 JSON 正常读写，空白、`null`、非法 JSON 或与目标形状不符（白名单须对象、台账须数组）一律判定损坏并返回固定脱敏错误 `errAllowRecordCorrupt`（`白名单存储记录损坏，已拒绝覆盖`，经 `handleAllowAdd`/`handleAllowRemove` 回执 `白名单更新失败：…`）或 `errRequestLedgerCorrupt`（`request ledger record corrupt`，`sanitizedLedgerErr` 直接透传），绝不调用 `CompareAndSwap` 覆盖原字节；只读入口 `readAllow` / `readRequests` 仍保持容错。`handleRequest` 以 `requestLedgerStatus` 三态生成通知末尾：`ledgerStored` 为 `已登记，可在 #椰奶申请 查看；本插件不提供同意/拒绝。`，`ledgerWriteFailed`（写库任何错误，含损坏拒覆与冲突耗尽）为 `登记失败（记录未保存，#椰奶申请 暂不可查）；本插件不提供同意/拒绝。`，`ledgerUnavailable`（`c.Store == nil`）为 `未启用记录存储（#椰奶申请 暂不可查）；本插件不提供同意/拒绝。`；通知仍照常发送但绝不误报「已登记」或回显底层错误/`flag`。
- **`logier` 与 `deer` 的读改写迁移到 `SetNX` / `CompareAndSwap`**：`logier.welcome` 的 30s 冷却改为 `SetNX` 一次抢占；`logier.cpmaker`/`jrys`/`marry`/`suangua` 与 `deer` 的月记录、鹿友列表改为「读取原始字节 → 判定 → `CompareAndSwap(ctx, key, rawOld, rawNew, 0)`」的有界重试循环（16 次），进程内锁只保留为同进程降噪。关键边界：`sdk.ErrKeyNotFound` 才用 `rawOld = nil`，损坏 / 旧版本 / 越界记录虽然按“不可用”处理，但仍以原始字节参与比较，绝不当成 `nil`——否则真实 SQLite/Redis 会因行已存在而永远换不成功。损坏记录依旧拒绝覆盖（`errDeerCorrupt` / `errDeerFriendsCorrupt` 原样返回）。

### 媒体解析与点歌（`plugins/rconsole`）

- `#R帮助` / `#r帮助` / `#R菜单` / `#r菜单` 与 `#音无帮助` 同源的 760 px 清亮冰晶玻璃海报卡：标题「R插件」、副标 `RCONSOLE MENU · 媒体解析与点歌索引`，三格概览（`5` 解析平台 / `3` 网易云指令 / 页码），按「内容链接与分享解析（B站 / 抖音 / 小红书 / 小黑盒 / 米游社）」与「网易云音乐（`#点歌` / `#听N` / `#播放`）」分组渲染玻璃条目，底部 `.usage` 放触发与返回提示，页脚左侧 `OTONASHI · 音无`、右侧 `RCONSOLE MENU`。
- 背景插画走 `rconsole.Options.BackgroundImageWithOrigin` 窄回调，由 `internal/app` 注入共享 `illustration`（`Kind:"rconsole"`）；插件侧不 import `internal/*` 或 `plugins/logier`，无背景图时退化为同款渐层。发送成功后 `pluginkit.StoreCardOrigin` 记录卡片来源，引用该卡片发送 `#查看原图`（`rconsole.origin`，`pluginkit.OriginPattern` + `pluginkit.HandleCardOriginCommand`）可取回原图。2026-12-03 起 `#R帮助` 同样按 `(账号, 群)` 30 分钟槽位钉住底图并缓存成品 PNG 30 分钟（`CardPNGKey("rconsole.help", version, heroURI)`，4 条 / 16 MiB），命中缓存仍写原图回执。
- `#点歌` / `#播放` 的查询先剥离前导中英文逗号、冒号、顿号与空白，搜索、标题、文本降级、搜索缓存与卡片缓存共用同一规范词；无封面看板娘的背景 URI 哈希进入卡片缓存键，避免跨群复用错误背景。
- 网易云点歌卡使用 700 CSS px、DPR 2、透明圆角外衬、`document_stable` + `#ready` 与 `OmitBackground`：首候选封面同时用于放大黑胶、封面 Hero 与虚化 `.backdrop`，无封面时使用共享看板娘或深空渐层；候选行是暗靛轻玻璃与紫粉描边，页脚为 `OTONASHI · 音无`，说明内容到页脚保持 14px。独立三例（有封面 / 无封面渐层 / 无封面看板娘）经真实 Chromium 验证透明边缘、横向溢出、14px 间距和高度模型；`TestNeteaseCardGeometry` 固化 DOM 断言。
- `c.Render == nil`、模板渲染失败或 PNG 不可用时回落到原 `helpText` 纯文本（不带 `At`）；点歌搜索与候选的完整文本降级同样保留，`miyoushe_test.go`、`netease_test.go` 的文本断言不受影响。
- 生命周期与代际隔离（2026-12-15 第四批）：`Start(ctx)` 为每代创建独立 `rconsoleGeneration`（`ctx`/`cancel`、五条容量为 `QueueSize` 的队列与独立 `WaitGroup`），worker 与抖音/小红书/米游社预取只读取当代句柄；`Stop(ctx)` 在 `startMu` 锁内摘除当前代并阻止新任务登记，正常路径等待 `wg` 后 `drainJobs`，超时路径把旧代的等待与 `drainJobs` 交给后台收口协程，旧代不再消费新代队列也不阻塞新代 `Stop`。预取的 `WaitGroup.Add(1)` 与摘代共用同一把锁（`prefetchGeneration`），避免 `Stop` 已开始 `Wait` 后再 `Add` 的竞态；纯单测未调用 `Start` 时的预取仍按原语义使用无取消父上下文且不登记 `WaitGroup`。

### 卡片视觉：音无印象色

- 四套主题在 `pkg/plugin/pluginkit/theme.go` 收敛为同一角色体系：冰瓷雾白纸底 `#F6F8FF`/`#F3F5FF`，透白纸张 `rgba(255,255,255,.80)`，雾紫蓝强调 `#7D8FF7`、深字 `#4F5EC7`、淡熏衣紫 `#B8B3FB`，正文深柔靛 `#282E4A`、次级 `#6E779E`；深色系统一为静谧深夜雾靛 `#13162B → #20254A`，高光取星雾银紫 `#94A6FF`、淡熏衣紫 `#D2CBFF`、柔樱紫 `#EBB9DB`。
- 控制面在阶段 F 把这套角色色彩语言映射为双主题：默认「冰瓷雾白（`mist`）」取冷雾画布（阶段 Z 已压到 `#E8EDF8`/`#EDF1FB → #E2E8F4 → #EFE9F8`）、冷白润瓷玻璃、深炭靛正文 `#202640`/`#30385D` 与矢车菊雾蓝紫强调 `#687EE8`/`#4E63D6`；「深夜雾靛（`midnight`）」完整保留原有暗色玻璃。看板娘同源的晶体四角星、淡薰衣草内挑染与状态色在两套主题下都保持可读。
- `ThemeFreshLight`（`stats` 与历史媒体卡）、`ThemeMediaLight`（`rconsole` 媒体卡默认）、`ThemeWarmLight`（签到）、`ThemeMysticDark`（运势）只换色，不删变量键、不改布局与尺寸；网易云点歌与 `deer` 月历/榜单/好友名册使用独立的透底玻璃海报，`logier` 老婆/CP/算卦/塔罗/帮助与 `builtin.debug` 的 `#render` 页面同步收拢，塔罗彩虹牌保留原有 `--hue` HSL 渐变。
- 角标 `JournalCornersHTML()` 从五角星改为柔角四瓣花＋微星芒线描，仍是 48×48 viewBox、透明底、零文字、四个 `journal-corner--tl/tr/bl/br`。
- `pluginkit.BrandWatermarkHTML()` 保留 11 条 path 水晶星标、`.brand-*` 类名与 32 px 高度不变，将遗留的 `by Rukawa` 副标题统一收口为 `OTONASHI / 音无`（兼容既有 `stats`/`logier`/`rconsole` 高度模型）；网易云点歌与 deer 三类新玻璃卡继续使用 `OTONASHI · 音无` 文字页脚。
- B 站（`card.html`）与抖音（`douyin_card.html`）媒体卡与帮助/菜单卡在 2026-12-16 统一升级为 **760 px 清亮冰晶玻璃海报**：共用 `pluginkit.PosterGlassCSS` 与新增稳定常量 `pluginkit.PosterGlassWidth = 760`，**封面仍只做顶部独立横带**（`.cover-band`，圆角 16 + 玻璃边线，按真实宽高比推导高度并夹在 180–320 px，`object-fit:cover` 顶部对齐），底图改为晴夜琉璃靛渐变 `.backdrop`（`#242e64 → #2f3c7d → #3b4b96` + 右上雾紫光晕，24 px 透明外衬内 22 px 圆角），数据区落在低模糊（`blur(2px) saturate(1.12)`）半透明冰晶玻璃 `.container` 上，统计格与提示块改为淡白玻璃层、冰白数字 `#F5F7FF` 与淡紫药丸；高度模型不变，画布宽度 700 → 760。标题进 `.header`（26 px `#FFFFFF`、最多两行），作者/BVID/时长/发布/在线进单行省略的 `.subtitle`，互动数据进 `.stat` 玻璃格（B 站 3×2、抖音 4×1，24 px `#F5F7FF` 数值 + 12 px 标签），B 站简介进 `.usage` 块（最多两行），页脚左 `OTONASHI · 音无` 右 `BILIBILI · VIDEO` / `DOUYIN · MEDIA`，与最后一块固定留 14 px。共享几何集中在 `plugins/rconsole/glass_card.go`（`glassLayout.Height()` = 48 + 40 + 封面带（含 2 px 边线）+ 14 + header + 18 + stats + 简介 + 14 + 46），副标题恒为单行，所以超长 UP 主与在线人数不再撑高卡片；无封面时横带整块省略。渲染为 700 px、**2x**、`document_stable`：渐变底让 2x PNG 多数场景落在 256 KiB 内保持无损（实测 1400 px 宽、约 217–259 KB，中位 260–376 ms），仍超限时按既有策略转 JPEG。**封面铺底方案已否决**：视频封面自带标题美术与高饱和色块，半透明面板挡不住，数据必然被抢（对照渲染见 `verification-logs/glass-sharp-20261205/`）。`CoverScrimCSS()` 仍是稳定导出符号，但仓内已无卡片使用。
- 缓存键随之升版：B 站 `rconsole:card:v20`、抖音 `rconsole:douyin:card:v12`，旧 PNG 不会再生效。
- 角色立绘/插画（`help-main.png`、`help-bg.jpg`、`icon.png`、签到本地图库）零改动；`stats` 的 344/68/433/414/455/27 高度模型、`logier` 帮助 6 组/17 个玻璃行/1500 px 分页、塔罗彩虹 HSL 与各卡字段契约均不变。

## 离线测试

默认单元测试只监听 `httptest` 分配的本地临时端口，不读取 SnowLuma 配置，也不连接 `127.0.0.1:3001` 或真实 renderer。只有显式设置 `RENDER_INTEGRATION_URL` 时才运行真实渲染联调。

每个调用 `app.New`/`app.NewWith` 的装配测试都要自己把 `memes.core` 的 `base_url` 指到包内的 `httptest` 503 端点（`plugins/logier`、`plugins/deer`、`plugins/system` 各自维护 `withOfflineMemes`，`internal/app` 用 `withOfflineMemes`/`withOfflineMemesEnabled`）：默认回落是公网 `https://h.winterqkl.cn/memes/`，`memes.availability` 会在启动后 3s 预算内 `GET /memes/keys`，而 `晚安` 又命中内嵌 `bq.json` 的 `kurogames_good_night`，`memes.core`（Priority 38）不会让位给 `logier.hello`（4999），曾把单并发分发器阻塞到 TLS 超时（`TestHelloRoundTripThroughFakeOneBot` 连续 10s 超时）。503 而非空列表是有意的：探测失败保留 `768/1090` 全量词库，`200 []` 会把 accept 索引过滤成 0 条。

从 `Otonashi` 目录执行统一验证脚本：

```powershell
& ..\scripts\Test-Go.ps1
```

脚本依次检查 `Otonashi`、`go-render`、`bench` 和 `bench/tools/sqlite-diag` 的格式、单元测试、构建与 `vet`，遇到失败立即退出。默认使用 `[workspace]\音无\tools\go\bin\go.exe`，本次运行的 `GOPATH`、`GOMODCACHE`、`GOCACHE`、`GOTMPDIR`、`TEMP/TMP` 均放在 `[workspace]\音无` 下，结束后恢复原有进程环境。可用 `-GoExecutable`、`-CacheRoot` 覆盖路径。系统和用户级 Go 配置未全局迁移，直接调用 Go 时需要自行设置路径。2026-11-17 起，`go build` 不再直接写源码目录，而是写到本轮独占的 `gotmp/build-output/build-<yyyyMMdd-HHmmss>-<8 位随机>`（`go build -o <目录>`，纯库模块自动退回普通 build）；`finally` 只回收这一个目录，校验目标必须是 `build-output` 的直接子目录且父/子级都不是重解析点，不遍历其他目录。回收失败会写入日志并以非零退出，但不会覆盖原生命令的失败码，也不会让失败轮显示 PASS。

2026-11-15，该脚本对四个验证目标的检查全部通过。门禁分两档：`Test-Go.ps1 -Level Fast` 只跑格式、构建与 `vet`（不跑 `go test`，本机热缓存三次实测 29.6s / 38.5s / 30.2s，贴线且受 ~30s 级 IO 停滞影响），用于提交前；不传 `-Level` 或 `-Level Full` 是原有行为（格式、测试、构建、`vet`），用于收口；`Fast` 不接受 `-Race`。需要留存 HEAD、时间和日志时，使用 `scripts/Verify-All.ps1 -Level <Fast|Full>`（默认 Full）；日志写入 `-LogDirectory`（默认 `bench/env/results`，整个目录已被 `.gitignore` 忽略）。`Verify-All.ps1` 独占日志文件，记录仓库绝对路径、完整 HEAD、分支、工作区状态、Level、并行度、Go 工具链、起止时间、耗时、退出码和唯一 PASS/FAIL；子脚本的 `Write-Host` 经 `*>&1` 合并后落盘，失败路径也会写完日志再退出。`scripts/Install-GitHooks.ps1` 会安装 `pre-commit` 与 `pre-push`：提交时检查暂存 Go 文件格式与空白，推送前运行 Fast。本机默认使用 `-Parallelism 1` 降低 Go 包级并行内存；可用参数覆盖。
- 2026-12-15 第四批加固：`Verify-All.ps1` 抽出 `Get-RepoVerifyState` 在开始时与 `Test-Go.ps1` 结束后各取一次 `HEAD`/`ShortHead`/`Branch`/`Worktree`（失败写 `unknown` 不复用旧值）；若 HEAD 漂移、开始 clean 而结束变 dirty、或 Git 状态无法确认，强制 FAIL（exit=1）并在日志写出开始/结束状态及最终 `HEAD=`/`结束工作区=`。`scripts/hooks/pre-commit` 改为 `git -c core.quotePath=false diff --cached --name-only --diff-filter=ACMR -- '*.go'`，同时覆盖重命名（R）与含空格/中文路径的暂存 Go blob，找不到 `gofmt` 时保持只读跳过并打印警告。
- `bench/internal/loadgen` 的闭环与突发共用 `session.push` 在 WebSocket `write` 前于同一把锁内预登记 `EventRecord` 与 `sentIndex`/`sentAt` 配对索引，使被测端在 `write` 返回前即回写的同序号回复也能正确配对；写失败且该槽位尚未收到回复时精确回滚（删除映射并缩掉尾部未发送记录），`pushWithRecovery` 重连重试同一 `spec` 不会产生重复记录，已收到真实回复的异常超时样本则保留。
- `bench/tools/sqlite-diag` 对每个基准目录用 `os.MkdirTemp` 创建独占 `otonashi-sqlite-diag-*` 子目录并在退出时 `RemoveAll`，`bench` 捕获 `db.Close()` 错误，`dirLabel` 对空串/单字符/UTF-8 路径安全截断，`runDiagnostics` 校验 `iterations <= 0` 与空/文件路径基准目录，`main()` 在任一诊断失败时打印到 stderr 并以 `os.Exit(1)` 退出。

54 张卡片离线验收使用独立入口（六组：logier 24、deer 12、普通帮助 7、账号帮助 5、主菜单与插件目录 4、`#R帮助` 2），导出真实处理器请求，用显式本地 Chromium 渲染，逐张完整解码 PNG、比对尺寸并检查 ≤8 MiB：

~~~powershell
$cardOutput = Join-Path '[workspace]\音无\verification-logs' ('otonashi-cards-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
& '[workspace]\音无\音无\scripts\Verify-CardRenders.ps1' -ChromiumPath '[program-files]\Tabbit Browser\Application\Tabbit Browser.exe' -OutputDirectory $cardOutput -GoExecutable '[workspace]\音无\tools\go\bin\go.exe' -CacheRoot '[workspace]\音无'
~~~

输出目录必须为空或尚不存在。HEAD、分支、状态的 Git 查询分别检查退出码，HEAD/分支还必须有输出；查询失败立即退出并记录诊断。默认拒绝 dirty，开发用的 `-AllowDirty` 只放行成功查询到的 dirty 状态。此命令不连接 QQ/SnowLuma，也不发送消息。

验收工具的定向测试单独执行；`scripts/card-render-evidence` 没有 Go module，不在四模块 Full 的扫描范围内。直接运行 Go 前需按本机工作区 `AGENTS.md`（路径映射）与仓库根 `AGENTS.md` §6.2 设置工具链与缓存环境：

~~~powershell
& '[workspace]\音无\音无\scripts\Test-CardRenderGit.ps1' -ChromiumPath '[program-files]\Tabbit Browser\Application\Tabbit Browser.exe' -OutputDirectory (Join-Path $cardOutput 'git-tests') -GoExecutable '[workspace]\音无\tools\go\bin\go.exe' -CacheRoot '[workspace]\音无'
Push-Location '[workspace]\音无\音无\scripts\card-render-evidence'
try { & '[workspace]\音无\tools\go\bin\go.exe' test -count=1 -p 1 -v main.go main_test.go } finally { Pop-Location }
~~~

Git 回归只向子进程注入故障环境，不修改真实 `.git`；CSV 回归覆盖最终 Flush 才失败以及 Close 失败的错误传播。

假 OneBot WS 服务端覆盖：

- 正确/错误 Bearer 握手；
- 私聊和群 array 消息进入后各产生一次 `send_msg`，目标与固定回复正确；
- 通知、请求、OneBot 心跳事件的最小解码，非消息事件不回复；
- 未知顶层字段容忍，未知消息段类型及 data 保留；string 消息格式被拒绝；
- 合成 echo、message_id、非零 retcode；
- 请求超时后的 pending echo 清理；
- 模拟突然断线后的 pending 清理、指数退避重连和重连后发送。

### 2026-11-13 实测

工作目录：`[workspace]\go-yunzai`。

```powershell
& "[workspace]\音无\tools\go\bin\go.exe" version
# go version go1.27.4 windows/amd64
```

```powershell
& "[workspace]\音无\tools\go\bin\go.exe" fmt ./...
& "[workspace]\音无\tools\go\bin\go.exe" build ./...
& "[workspace]\音无\tools\go\bin\go.exe" test ./... -count=1
& "[workspace]\音无\tools\go\bin\go.exe" vet ./...
```

四条命令均退出码 0；`fmt`、`build`、`vet` 无标准输出。测试输出：

```text
?    github.com/trss-yunzai/go-yunzai/cmd/yunzai [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/adapter/onebotv11 0.867s
?    github.com/trss-yunzai/go-yunzai/internal/app [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/config 1.378s
?    github.com/trss-yunzai/go-yunzai/internal/dispatch [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/event [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/message [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/observability [no test files]
?    github.com/trss-yunzai/go-yunzai/plugins/builtin [no test files]
```

额外尝试的 `go test -race ./... -count=1` 未运行：当前环境返回 `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`。没有为此安装额外软件，也不将其记为通过。

默认 `proxy.golang.org` 首次拉取依赖超时；随后仅对命令设置 `$env:GOPROXY="https://goproxy.cn,direct"` 后 `go mod tidy` 成功，未修改全局 Go 环境。

## M1 最小设计约定

- 只实现 Universal WS 上的 `send_msg` 与 `delete_msg`，群和私聊共用 `send_msg`；尚未实现其他 OneBot API。
- 同时支持 WS ping 与 OneBot heartbeat 事件解码；蓝图未规定“连续丢失几次 heartbeat 后主动断开”，M1 未自行增加该策略。
- 重连使用无抖动指数退避；连接稳定达到最大退避时长后，下次退避重置为初始值。
- 单事件内按插件优先级和注册顺序调用规则，不同事件可并发；默认最多 256 个事件同时处理，超过后由适配器读取循环形成背压。`sdk.Stop` 只结束当前插件自己的规则遍历，不会截断后续插件——业务插件若配置了与内置命令相同的文字，必须自己做保留判定（见 `logier.customapi`），不能指望注册顺序或 priority 消除重复回复。
- 插件上下文提供账号、用户、群、消息 ID 和消息类型等统一运行时字段。
- 内置调试插件默认关闭，需在配置中设置 `debug.enabled: true` 才注册；`#render` 和 `#session` 仅主人可用，`#note` 按账号/会话/用户隔离且受 `note_max_bytes` 限制。
- 调试处理器回复固定文本，不回显用户正文；默认文本为 `[Otonashi] M1 调试回复`。
- 调试处理器启用渲染客户端后，主人发送独立的 `#render` 文本消息会渲染固定测试页面并发送 OneBot `image` 段；超过 8 MiB 的 PNG 不发送并回复提示。普通消息仍回复固定文本。
- 停止时先停止接收新事件，再在 `DefaultShutdownTimeout`（5 秒）内等待在途事件；超时后取消剩余处理器并丢弃，未完成的事件可能没有回复。
- `reportSelfMessage=false` 是 SnowLuma 侧配置。离线 fake 不上报自消息；真实配置与行为未在 M1 改动或验证。

## 真实 SnowLuma 验证（2026-11-14）

已确认 `[workspace]\SnowLuma` 正在监听 `ws://127.0.0.1:3001/`，配置为 Bearer、`array`、Universal。运行 `TestSnowLumaHandshake` 成功，记录为：

```text
真实 SnowLuma WS 握手成功：url=ws://127.0.0.1:3001/ authorization=Bearer *** message_format=array
```

随后通过 SnowLuma 控制台以账号 `<bot-account>` 调用 `send_private_msg`，向 `<authorized-user>` 发送 `[go-yunzai] 真实联调测试`，返回 `status=ok`、`retcode=0`、`message_id=1077594689`。随后尝试通过控制台账号 `<secondary-bot>` 向 `<bot-account>` 发起入站验证，但该账号当前不在线，SnowLuma 返回 `404 account offline`，因此没有伪称入站通过。没有修改 SnowLuma 配置；临时 Go 联调配置已删除。联调用例仍默认跳过，只有显式提供 `YUNZAI_TEST_ONEBOT_URL` 和 `YUNZAI_TEST_ONEBOT_TOKEN` 才运行，错误输出会脱敏。

## 真实 SnowLuma 入站验证（2026-11-17）

在 2026-11-14 握手与出站基础上，本轮启动了一个受限 Otonashi 实例做真实入站联调：独立 YAML、独立 SQLite、`plugins.allow_users: [<authorized-user>]`、`plugins.allow_groups: []`、`debug.enabled: false`、临时 render 指向不可用的 `127.0.0.1:8099`、只读状态端点 `127.0.0.1:6061`。注意 `allow_users` 只按用户过滤；`allow_groups` 为空表示不限制群，因此该实例并未同时限制授权群。实例 PID 19544，`/healthz` 返回 `{"status":"ok","onebot_connected":true}`，`/status` 显示 15 个插件在线且没有 `debug`；日志没有 `event handler failed`。验证结束后已停止进程（端口 6061 已关闭），并删除临时配置、SQLite、测试二进制与诊断工具。

协议端历史接口（`get_friend_msg_history` / `get_group_msg_history`，机器人 `<bot-account>`）确认的实际往返如下。时间是 2026-11-17，UTC+8。

私聊（`<authorized-user>`）：

| 时间 | 方向 | message_id | 内容摘要 |
| --- | --- | --- | --- |
| 19:48:11 | 用户 | -1038400920 | `#签到` |
| 19:48:11 | bot | -1086832118 | 签到成功；今日好感 +5；累计好感 5；累计天数 1 天；私聊签到；结尾“（图片暂时不可用：渲染服务暂不可用，请稍后重试。）” |
| 19:48:20 | 用户 | -430016336 | `#logier帮助` |
| 19:48:20 | bot | 47395062 | 完整文字帮助菜单（含 `· #签到 / #打卡`、`· #表情包`、鹿、塔罗；本实例未配置图库素材，因此没有 `· #图片指令`，也没有图库只读快照提示；结尾为渲染降级提示） |

群聊（`<authorized-group>`）：

| 时间 | 方向 | message_id | 内容摘要 |
| --- | --- | --- | --- |
| 19:47:44 | 用户 | 1510698680 | `早上好` |
| 19:47:45 | bot | 284394743 | 离线问候 `早上好，吃过早餐再出发，今天也要顺利。` + `现在是晚上，记得按自己的作息来。` |
| 19:48:38 | 用户 | 724154071 | `#logier帮助` |
| 19:48:39 | bot | 1367127130 | 群聊帮助菜单（含 `marry / 今日老婆`、`今日CP`、`鹿榜 / 戒鹿榜`、`进退群通知`，与私聊菜单不同） |
| 19:52:03 | 用户 | -1539546477 | `#logier帮助` |
| 19:52:03 | bot | 1872763092 | 同一份群聊帮助菜单 |

同一窗口内，用户 `<other-user>` 于 19:51:20 发送 `#logier帮助` 没有得到任何回复（19:51:20–19:52:03 无 bot 消息；19:52:03 的回复紧邻授权用户 `<authorized-user>` 的 `#logier帮助`，不是对该负向控制的回复），符合 `allow_users` 只放行 `<authorized-user>` 的配置。这条负向证据只说明群聊事件按用户过滤，不说明群被限制；`allow_groups` 为空时，同一授权用户在其他群仍可能触发回复。

渲染计数为 `requests_total=4`、`failures_total=4`、`fallbacks_total=4`，与“私聊签到 1 + 私聊帮助 1 + 群聊帮助 2”逐条吻合。三次帮助和一次签到都走了文字降级，回复带“图片暂时不可用：渲染服务暂不可用，请稍后重试。”的说明；该实例 render 指向死端口，go-render 没有在该实例启动，因此旧实例的图片卡片路径没有真实验证，只验证了失败降级。标准 Chrome/Edge 的 `Application` 路径在本机确实不存在，但 `[program-files] (x86)\Microsoft\EdgeCore\157.0.4341.46\msedge.exe` 与 `[program-files]\Tabbit Browser\Application\Tabbit Browser.exe` 可用；本轮收尾已用真实 Edge 157 与 Tabbit 离线渲染当前签到/帮助卡片（32 例 logier + 8 例 help，全部 PASS，证据 `verification-logs/liveprobe-fix-livescope-20261117/browser/`），但这不等于旧 SnowLuma 实例的在线图片链路通过。

签到持久化：只读查询临时 `live.sqlite` 的 `yzgo:logier.sign:v1`，只有一行 `sign:user:<bot-account>:<authorized-user> = {"favor":5,"days":1,"last_date":"2026-11-17","last_gain":5}`，没有 `sign:group:*` 行。它只能证明该实例内的首次私聊签到成功，不能证明真实重复签到通过；群聊没有可见的签到记录，但也不能据此断言群签到一定没有到达实例。真实重复签到必须在同一新测试实例、同一临时数据库中连续签到两次并观察第二次回复与存储值。

不一致登记：原计划六项是私聊首次 `#签到`、私聊 `早上好`、私聊重复 `#签到`、群 `早上好`、群 `#签到`、私聊 `#logier帮助`；协议端快照实际观察到私聊签到 1 次、私聊帮助 1 次、群早上好 1 次，以及两次计划外群帮助。未观察到的是私聊 `早上好`、私聊重复 `#签到`、群 `#签到` 三项，不是“只缺第六条”。渲染计数与观察到的五条命令吻合，但历史窗口、计数和单行存储都不能证明未观察项“一定没有到达实例”；正确结论是“本快照未检索到，不计为通过”。客户端实际展示仍未逐条截图确认：上表所有 message_id 只证明协议端已发送/已记录，不证明用户 QQ 客户端当时的渲染效果。

离线回归补充：新增 `internal/app/default_assembly_test.go`，以真实 `config.Load` → `app.New`、假 OneBot、临时 SQLite、受控 render 与临时素材夹具覆盖默认产品装配，包括问候与 `customapi` 重名不双发、账号素材隔离、帮助与可用命令一致、签到存储复用、渲染失败文本降级；全部用 `DeliveredCount` + `WaitContext` 做排空屏障，不使用固定 sleep，并用三例变异做负向验证。该测试不读取 SnowLuma 配置、不连接真实网络；真实发送入口 `cmd/liveprobe` 需要显式 `-enable-live-send`，且 `-private`/`-group` 必须与 `OTONASHI_LIVEPROBE_PRIVATE`/`OTONASHI_LIVEPROBE_GROUP` 一致（`OTONASHI_LIVEPROBE_SELF_ID` 为预期机器人账号，三者均须为正整数）；缺失、非正或与允许列表不一致都在拨号前拒绝，`go test` 不会自动触发；该入口已在本轮修复：预检 `get_login_info` 的 `retcode=0` 与精确 `data.user_id`、`get_status` 的 `retcode=0` 与严格 `data.online=true` 任一失败即 exit=2 且发送 0 次，响应只接受与请求 echo 相同的帧，`data` 不再展平覆盖顶层，发送回执 `message_id` 缺失/畸形时标记 `incomplete` 且 exit=1、不伪造 0。另有 `cmd/livescope`（`-enable-live-scope` + `-config`，并以 `-account`/`-user`/`-group` 显式指定正整数范围）在 dispatcher 层同时限制授权用户与授权群，其他用户、其他群、错误账号和 notice 不进入插件处理。

## 插件 SDK 基础阶段（2026-11-14）

新增 `pkg/plugin/sdk` 稳定契约和 `internal/plugin.Manager`。插件现在可以声明描述信息、优先级、事件规则、能力和生命周期；核心按优先级稳定执行规则，插件错误会被记录并隔离，启动失败会回滚已启动插件，停止按逆序执行。策略层支持能力白名单、用户/群黑白名单、全局冷却和规则级冷却覆盖，运行时上下文提供统一账号、用户、群和消息字段。内置调试处理器已通过 SDK 插件路径注册，原有 OneBot 离线闭环和 `#render` 图片闭环保持通过。

### 会话与回复

调用 `Manager.Start(ctx)` 成功后才接收事件；未启动、启动未完成或停止期间的事件会被忽略。`sdk.Context.Reply` 根据当前事件向私聊用户或群发送消息，校验目标，并返回发送结果或错误。

处理器可以调用 `c.Session.Set(timeout, handler)` 等待同一范围内的下一条消息，调用 `Clear()` 取消等待。范围包含插件、账号、用户、群和消息类型；每个范围最多保留一个等待回调，重复设置会替换原回调。超时必须大于零，到期后静默清除；收到下一条通过主体策略检查的消息时先取出回调，最多执行一次。所有会话先于 accept 和普通规则执行；会话返回 `sdk.Stop` 时跳过该插件本次事件的 accept 和普通规则，返回 `sdk.Next` 则继续，其他插件照常执行。会话回调出错时记录错误并继续后续阶段。

```go
err := c.Session.Set(30*time.Second, func(ctx context.Context, next *sdk.Context) (sdk.Result, error) {
    _, err := next.Reply(ctx, sdk.Segment{
        Type: "text", Data: map[string]any{"text": "已收到下一条消息"},
    })
    return sdk.Stop, err
})
```

会话仅存于内存，停止或重启会丢弃；停止后保存的旧会话对象调用 `Set` 返回 `sdk.ErrNotRunning`。内置 `#session` 命令会提示在 30 秒内发送下一条消息，成功后回复 `[Otonashi] 会话验证完成`；第三条消息恢复普通调试回复。私聊和群聊的完整对话已通过离线 WebSocket 测试。

### 消息段构造器与撤回（2026-11-15）

`internal/message` 与 `pkg/plugin/sdk` 对称提供 `At(userID)`、`AtAll()`、`Reply(messageID)`、`Face(id)`，按 OneBot v11 array 段把 `qq`/`id` 编成字符串；每次调用都新建 `Data` map，改一个段不会污染另一个。SDK 与内部实现的编码由 `TestSegmentConstructorsMatchCoreEncoding` 双向锁定。

撤回走新增的 `delete_msg`：适配器 `DeleteMessage` 复用统一 `call` 的 echo 配对、请求超时清理与 `*APIError` 分类，非正 `message_id` 在本地直接拒绝。插件侧用 `c.Recall(ctx, messageID)` 或 `c.Sender.DeleteMessage`。撤回是破坏性动作，插件必须声明 `messages` 能力，否则返回 `sdk.ErrCapabilityRequired`；插件停止/卸载后再调用返回 `sdk.ErrNotRunning`。`SendMessage` 同样受运行代次校验，但不做逐调用能力门控（保持既有插件行为），取舍记录在 ADR 0008。

### 只读查询与安全 HTML 模板（阶段七 Batch 3）

插件查询走独立的 `sdk.Querier`，而不是往 `sdk.Sender` 加方法：既有 `Sender` 实现者无需改动。`c.Query` 与 `task.Query` 始终非 nil，提供：

- `GetLoginInfo(ctx)` → `get_login_info`，返回 `sdk.LoginInfo{UserID, Nickname}`；
- `GetMessage(ctx, messageID)` → `get_msg`，返回 `sdk.MessageRecord{MessageID, MessageType, UserID, GroupID, Sender, Message []Segment, Time}`；`messageID` 必须非零，SnowLuma 的负数有符号 ID 可用于只读查询；
- `GetGroupMemberInfo(ctx, groupID, userID)` → `get_group_member_info`，返回 `sdk.GroupMemberInfo{GroupID, UserID, Nickname, Card, Role}`；群号与用户号必须为正。

群成员列表是**可选扩展**，不修改 `sdk.Querier`（ADR 0011）：`sdk.GroupMemberLister` 提供 `GetGroupMemberList(ctx, groupID)` → `get_group_member_list`，返回 `[]sdk.GroupMemberInfo`。插件用公开 SDK 类型断言使用：

```go
if lister, ok := c.Query.(sdk.GroupMemberLister); ok {
    members, err := lister.GetGroupMemberList(ctx, groupID)
}
```

`c.Query` 与 `task.Query` 始终实现该扩展，所以断言不会因为后端不支持而失败；后端只实现原三个方法时调用返回 `sdk.ErrQueryUnavailable`。合法空数组返回非 nil 空切片 + nil 错误；缺失 `data`、`null`、非数组、字段类型错误分别给出不含成员内容的诊断。返回切片是副本，插件改写不会污染后端或下一次调用。

查询要求插件声明 `messages` 能力，未声明返回 `sdk.ErrCapabilityRequired`；插件停止/卸载后返回 `sdk.ErrNotRunning`；核心未注入查询后端时返回 `sdk.ErrQueryUnavailable`。门控顺序对可选列表同样生效，非正群号在本地拒绝、不发请求。`GetMessage` 的消息段在交给插件前已深拷贝。四个动作只做了离线 fake WS 往返，尚无真实账号端到端验证。

页面生成使用 `sdk.RenderHTMLTemplate(name, tmplText, data)`，强制走 `html/template` 的上下文自动转义；空模板名/内容被拒绝，缺字段报错而不是渲染 `<no value>`。`plugins/builtin/debug_plugin.go` 的纯 SDK `#render` 是模板绑定范例，`<script>alert(1)</script>` 会输出为 `&lt;script&gt;...`。模板本身仍视为可信代码，只有数据被转义；完整决策见 ADR 0009。

### 后台任务与停止

插件在 `Register` 中通过 `Router.Task` 注册任务，任务 ID 在同一插件中必须唯一，间隔不能为负数，处理函数不能为空。例如：

```go
func (p *ExamplePlugin) Register(r sdk.Router) error {
    return r.Task(sdk.Task{ID: "poll", Every: time.Minute},
        func(ctx context.Context, task *sdk.TaskContext) error {
            return p.poll(ctx)
        })
}
```

`Every == 0` 表示启动后在后台执行一次；大于零时首次执行等待一个间隔，之后按固定间隔串行执行，同一任务不会重叠。不同任务可以并发。任务只在所有插件启动成功后启动，重复 `Start` 不会重复启动任务。周期任务出错或 panic 会记录错误并等待后续执行；规则、会话和启动/停止回调中的 panic 也会被隔离，不输出 panic 内容。

`Stop` 先取消运行中的事件处理与任务、清除等待会话，等待工作结束后逆序调用插件停止回调。重复或并发停止共用同一次清理；没有传入期限时默认等待 5 秒。应用在 OneBot 停止后取消运行上下文，并为插件停止与事件分发排空共用 5 秒期限。

整体停止超时会返回错误，清理仍在后台继续；结束前禁止重新启动或注册插件，后续可再次 `Stop` 等待完成。处理器、任务和生命周期回调必须主动响应 context 取消，框架无法强制终止忽略取消的 Go 代码；生命周期变更串行执行，尚未返回的启动回调也会延迟并发停止。任务目前不支持 cron、持久化或停机期间的补偿执行。

新增测试覆盖会话替换/清除/过期/隔离/并发单次消费、后台任务取消与重启、周期任务失败和 panic 恢复、任务不重叠、启动失败回滚、停止超时与并发停止，以及私聊/群聊对话和应用退出。

### 角色权限与 accept

规则可设置 `Permission: sdk.PermissionMaster`、`PermissionOwner`、`PermissionAdmin` 或 `PermissionAll`，留空也表示允许所有主体。主人只由对应账号的 `plugins.masters` 配置授予，并绕过规则角色限制；群主和管理员来自协议事件的 `sender.role`，未知角色或身份不一致不会被提升权限。`c.Permissions` 提供 `IsMaster/IsOwner/IsAdmin`，群主也具有管理员标记。

拒绝时沿用旧核心的“暂无权限，只有主人/群主/管理员才能操作”文案，并结束当前事件。旧核心在私聊中不应用 `owner/admin` 限制，这里保留该行为；仅群可用的功能应匹配 `message.group`。`master` 在私聊和群中都检查。规则权限只作用于普通规则；accept 和会话回调如需限制，应自行检查 `c.Permissions`。

插件可在 `Register` 中调用一次 `r.Accept(func(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) { ... })`。事件先通过主体策略，再按优先级处理待定会话，之后进入 accept 阶段，最后匹配普通规则。`Descriptor.Events` 会过滤该插件收到的事件；未声明则接收全部类型。

| accept 返回值 | 后续行为 |
| --- | --- |
| `sdk.AcceptNextPlugin` | 执行下一个插件的 accept |
| `sdk.AcceptBreak` | 跳过剩余 accept，进入所有未跳过插件的普通规则 |
| `sdk.AcceptReturn` | 立即结束整个事件 |

accept 出错、panic 或返回非法值会记录错误并继续其他插件，不会终止进程。普通规则的 `sdk.Stop` 仍仅跳过当前插件剩余规则；与旧 JS 全事件短路的差异保留在后续兼容验证范围内。

规则与 `Descriptor.Events` 使用 `<post_type>` 或 `<post_type>.<sub_kind>` 事件串，可再加第三段 `<sub_type>`：消息为 `message.group` / `message.private`，非消息为 `notice.group_increase`、`request.friend`、`meta_event.heartbeat` 等（`sub_kind` 依次取 `notice_type` / `request_type` / `meta_event_type`）。空串匹配所有事件。`Rule.Pattern` 只对 message 事件生效，作用于文本段拼接结果；notice/request/meta_event 没有文本段，带 Pattern 的规则不会因空串而误命中。非消息事件不会消费 `Session` 会话，会话等待只由同一账号/用户/群的下一条 message 事件触发。

### 运行时加载和卸载

启动前使用 `Manager.Register`；应用运行后使用 `application.LoadPlugin(ctx, pluginInstance)`、`application.UnloadPlugin(ctx, pluginID)`，内部对应 `Manager.Load/Unload`。接口接收已构造的 Go 插件实例，提供进程内动态启停；尚不包含磁盘插件发现、原生动态库载入或 JS 宿主。

加载时执行描述和规则校验、能力策略及启动回调，成功后才参与事件处理并启动任务。加载请求结束后的 context 取消不会停止已成功加载的插件；其存活期归应用管理。加载失败不会影响已有插件，启动回调成功后发生取消会调用停止回调回滚；启动回调本身失败时应自行释放其部分初始化资源。

卸载先阻止新的回调，再取消该插件的处理器和任务、清除会话，等待正在执行的工作退出后调用一次停止回调，并清除冷却记录和注册项。卸载不存在的 ID 可重复执行。卸载超时后仍继续清理，同名 ID 在清理结束前不可重新加载，其他插件仍可处理事件或加载；旧事件快照和旧会话对象无法唤起已卸载的实例。整体停止会接管未完成的清理，停止回调不会重复执行。

生命周期接口应由应用控制路径调用；生命周期回调不能同步重入这些接口，处理器也不应同步等待自身卸载，避免等待自身退出。上述角色、accept、动态启停、失败回滚与并发停止路径均已纳入普通测试；`-race` 仍待 C 编译器环境具备后验证。

## go-render 接入

核心组合根创建、持有并关闭 `internal/render.Client`。默认连接 `http://127.0.0.1:8080`，调用 `POST /v1/render`，成功响应必须是可解码的 `image/png`。

- `render.timeout` 是单次 HTTP 尝试的超时；重试和退避时间另计，调用方可通过 context 限制总期限。请求未指定 `timeout_ms` 时由客户端超时推导。
- `render.max_retries` 是首次请求之外的额外重试次数。仅超时、连接失败、429 和 5xx 可重试，退避按 `retry_backoff` 指数增长；400/413 参数错误和坏 PNG 不重试。
- 默认最多 4 个并发调用，等待并发名额可被取消；PNG 响应上限为 32MiB。
- `render.auth_token` 可选；非空时每次 `POST /v1/render` 自动附带 `Authorization: Bearer <token>`，必须与服务端 `-auth-token` 一致。401 归为 `unauthorized`，不参与重试，降级文本提示检查 `auth_token` 配置。
- 错误分为 `timeout`、`unavailable`、`unauthorized`、`invalid_argument`、`invalid_image`，保留服务端 code、HTTP 状态、尝试次数和底层错误。
- `RenderWithFallback` 在失败时返回不含内部细节的可读中文文本，同时保留 `Err` 供调用方记录。
- 业务插件依赖 `render.Renderer` 最小接口；渲染成功的 PNG 通过 `base64://` 内联编码为 OneBot 图片段，失败时发送可读的降级文本。

假 HTTP 服务测试覆盖成功、客户端超时、服务端 504、重试后成功、持续 5xx、400 不重试、非法 PNG、服务未启动、并发上限、本地参数校验和文本降级。

### 真实 go-render 联调

使用本机已有 Chrome 启动隔离服务：

```powershell
$env:CHROMIUM_PATH="[program-files]\Google\Chrome\Application\chrome.exe"
& "[workspace]\音无\tools\go\bin\go.exe" run ./cmd/renderer -addr 127.0.0.1:18080 -concurrency 1 -queue-size 2 -max-timeout 30s
```

随后在 `go-yunzai` 执行：

```powershell
$env:RENDER_INTEGRATION_URL="http://127.0.0.1:18080"
& "[workspace]\音无\tools\go\bin\go.exe" test ./internal/render -run TestRenderIntegration -v -count=1 -timeout=60s
```

实际输出：

```text
=== RUN   TestRenderIntegration
    integration_test.go:48: real render succeeded: elapsed=564.5207ms elapsed_ms=564 bytes=5577 dimensions=640x400 sha256=1681A662C0C9C67B2840FE20B9D9F21DB5EDB4B78ADB400496059A87D73E0B34
--- PASS: TestRenderIntegration (0.56s)
PASS
ok      github.com/trss-yunzai/go-yunzai/internal/render 1.218s
```

服务端同次请求记录为 `status=200 duration_ms=557`。这是单次联调，不是 P50/P95 性能结论。联调后已停止本次后台服务，确认 `18080` 无剩余监听，也未发现本次 headless Chrome 进程残留。

### 渲染接入阶段验证

```powershell
& "[workspace]\音无\tools\go\bin\go.exe" fmt ./...
& "[workspace]\音无\tools\go\bin\go.exe" build ./...
& "[workspace]\音无\tools\go\bin\go.exe" test ./... -count=1
& "[workspace]\音无\tools\go\bin\go.exe" vet ./...
```

均退出码 0。完整测试输出（真实联调用例在未设置环境变量时跳过）：

```text
?    github.com/trss-yunzai/go-yunzai/cmd/yunzai [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/adapter/onebotv11 0.853s
ok   github.com/trss-yunzai/go-yunzai/internal/app 1.846s
ok   github.com/trss-yunzai/go-yunzai/internal/config 1.356s
?    github.com/trss-yunzai/go-yunzai/internal/dispatch [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/event [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/message [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/observability [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/render 1.827s
?    github.com/trss-yunzai/go-yunzai/plugins/builtin [no test files]
```

## M4 B1：首批插件与回复目标（2026-11-16）

### SDK：notice 回复与引用目标

OneBot v11 的 `notice` 事件没有 `message_type`，只有 `group_id`/`user_id`。`sdk.Context.Reply` 现在在 `MessageType == ""` 时按 `GroupID > 0` 优先推断群聊、否则按 `UserID > 0` 推断私聊；两者皆无仍报错。显式的 `private`/`group` 校验和原有错误语义不变。`sdk.ReplyTargetID(evt)` 从首个 `reply` 段提取正整数消息 ID，供撤回等破坏性操作使用；`sdk.ReplyTargetMessageID(evt)` 则提取非零有符号 ID，适配 SnowLuma 的负数只读引用。两者兼容 `string`、`int`、`int64`、`float64` 与 `json.Number`，零、小数或非法字符串返回 `(0, false)`，均登记为 `stable`。

`get_msg` 的 `message` 先按 `json.RawMessage` 读取，去空白后必须以 `[` 开头；字符串、`null`、对象或缺失字段返回 `get_msg requires array message (got string|null|object|missing field)`，错误只描述形状，不回显消息正文。

`bench-gate` 在 `missing_replies` 之外新增 `missing_text_replies <= max_missing` 检查；`cmd/bench-gate` 拆出 `run(args, stdout, stderr) int`，退出码固定为 `0` 通过、`1` 门禁不达标、`2` 参数/文件/schema 错误，并覆盖阈值 flag 覆盖。归档 v2 证据仍为 PASS。

### `plugins/system`（`builtin.system`）

- `#撤回` / `撤回` 仅对 `message` 生效。规则不声明 `PermissionMaster`，避免框架向普通群员回“权限不足”；处理器内非主人直接 `sdk.Next` 静默放行。
- 主人触发时只处理**存在引用目标**的事件：先撤回被引用消息，再撤回命令消息本身；单发 `#撤回` 不删除任何消息，避免误删无关消息。两次撤回都会尝试，适配器报错时返回聚合错误由核心记录，不会崩溃。
- `#状态` / `#统计` 通过构造注入读取应用现有计数器（不 HTTP 自调、不扫存储）。主人收到 `—— Otonashi Status ——` 面板，包含运行时长、`runtime.Version` 与 `GOOS/GOARCH`、`HeapAlloc` MiB、OneBot 连接/断开计数、Dispatcher `delivered/dropped/queue_depth`、运行插件数。
- 非主人只收到 `Otonashi 在线；当前会话：群 <id>` 或 `Otonashi 在线；当前会话：私聊 <id>`，不暴露主机架构、内存或全局指标。
- 应用默认挂载；`app.Options.DisableBuiltinPlugins` 可排除 `builtin.system` 与全部 `logier.*` 业务插件（含 `logier.hello`、`logier.cpmaker`、`logier.help`、`logier.welcome`、`logier.exit`），`Otonashi-bench` 固定使用该开关保持基准规则集纯净。

### `plugins/logier`（`logier.poke`）

- 订阅 `notice.notify.poke`；仅当 `SelfID > 0` 且 `TargetID == SelfID` 时响应。群里 A 戳 B 会立即 `sdk.Next`，不误回复。
- `plugins.settings["logier.poke"]` 分层配置：`enabled`（默认 `true`）、`emoji_rate`（默认 `0.7`，越界钳制到 `[0,1]`）、`category`（默认 `default`）。每个事件读取新的 `ConfigView`，热更新在下一次戳一戳生效。
- 分支：未注入文本源、或 `Rand() < emoji_rate` 时走表情；否则走文本。文本源报错或返回空串自动回退表情；表情源失败回退固定短文本 `[logier] 戳一戳表情暂时不可用`。
- `Options.Rand` 默认使用并发安全的 `math/rand`；`Options.Emoji`/`Options.Text` 可注入 fake，测试不访问公网。默认表情源是确定性的 96×96 PNG 占位图（`base64://` 图片段），不下载外链。
- 普通 app 的图库装配有两层：仅 `plugins.emoji_library_root` 时，同一份只读 `EmojiLibrary` 快照注入 poke、emojihub 与 customapi；配置 `plugins.emoji_library_roots` 后，启动期构造账号表，每个事件按 `c.Event.SelfID` 只解析一次 provider（显式空映射返回权威“无素材”，未映射账号才回落默认根）。poke 按分层 `category`（默认 `default`）取图，缺少 `default` 或取图失败时回退固定文本，绝不把占位图冒充图库图片；customapi 只用当前账号快照里 `commands[].category` 指向的分类；整库加载失败会在协议流量前报错，不会带病启动。相同规范化根共享同一不可变快照；所有实际加载快照的原始图片字节合计 ≤64 MiB（默认根计入），更新素材需重启。
- `sendEmoji` 不再只检查段类型：provider 返回的段必须是最小 `base64://` 内联图片，并通过与 emojihub 相同的完整解码/8 MiB/单边 4096/8 Mi 像素/GIF 64 帧边界；文本段、远程 URL、`file://`、坏 base64、仅 PNG 头等一律回退 `[logier] 戳一戳表情暂时不可用`，不透传不可信来源。
- 群戳与私聊戳都依赖上面修复后的 `c.Reply` 送达；fake OneBot WebSocket 已覆盖两种会话与目标过滤。真实 GPT 与在线图源尚未接线；编译进二进制的默认占位图仍无真实素材，可选本地图库必须由运维显式配置。

## M4 B2：公开渲染契约与 logier 业务插件（2026-11-16）

新增或修改插件前先读 `docs/plugin-development.md`：声明/能力/生命周期、KV 键与配置分层、卡片与缓存预算、测试分层（含真实浏览器几何）、性能 harness 口径与提交证据规则都在那里；它与 ADR 0004/0010 冲突时以 ADR 为准。

### SDK：`Renderer` 与段构造器

- `sdk.Renderer` 只有两个方法：`Render(ctx, RenderRequest) (RenderImage, error)` 与 `RenderWithFallback(ctx, RenderRequest) RenderOutcome`。请求/结果只描述 HTML、视口、等待条件与 PNG 字节，HTTP URL、鉴权 token、重试与错误码全部留在 `internal/render`。新增 `ErrRenderUnavailable`、`ErrRenderImageTooLarge` 与上限 `MaxRenderImageBytes = 8 MiB`（base64 后约 11 MiB）。
- SDK 新增 `sdk.WaitDocumentStable`（精确等待字体、`<img>` 解码、CSS 背景图与双 rAF）与 `sdk.HTMLTemplate`/`ParseHTMLTemplate`/`Render`；`RenderHTMLTemplate` 保留为 parse+render 便捷函数，旧调用方不受影响。logier 用它预解析七个固定模板并切换卡片等待条件，见性能批次小节。
- `Context.Render` 与 `TaskContext.Render` 永远非 nil，调用前按固定顺序门控：运行代次失效 → `ErrNotRunning`；描述符未声明 `sdk.CapabilityRender` → `ErrCapabilityRequired`；核心未注入后端 → `ErrRenderUnavailable`。成功后 PNG 超过上限返回 `ErrRenderImageTooLarge`；返回的 `Data` 是副本，插件改写不会污染后端或下一次调用。
- 渲染失败是正常路径：`RenderWithFallback` 要么给图片，要么给可读中文文案（沿用渲染客户端的分类文案，门控失败时由 SDK 合成），插件只需判断 `outcome.Image != nil`。业务插件因此完全不 import `internal/*`。
- `internal/app` 的 `pluginRenderer` 把 `renderclient.Client` 桥接成 `sdk.Renderer`；`internal/plugin` 的 `scopedRenderer` 负责三层门控与上限判定。同类模板见 ADR 0010。
- `sdk.Text(string)` 与 `sdk.ImagePNG([]byte)` 与 `internal/message` 的同名构造器逐字段一致，`TestSegmentConstructorsMatchCoreEncoding` 互锁；`plugins/system`、`plugins/logier`（含默认占位与可选图库表情源）与核心权限拒绝回复都已改用它。

### `plugins/logier`（`logier.jrys`）

- 规则：`^#?(今日运势|运势)$` 抽签，`^#?(悔签|重新抽取运势)$` 悔签；只对 `message` 生效，声明 `messages`、`storage`、`render`。
- 状态按 `AccountID + UserID` 存于 `c.Store`（`fortune:<account>:<user>`，JSON 含 `date`/`index`/`re_drawn`），以 `Now()` 的本地日期 `YYYY-MM-DD` 为界：
  - 今日无记录（或记录跨日）→ 抽新签并保存，提示“今日运势已测算”（悔签首次则“今日首签已测算”）；
  - 今日已有记录 → 复用原签，提示“今日已测算，签文保持不变”；
  - 悔签在今日仅一次：`re_drawn=false` 时重抽并尽量避开原签，提示“异象骤生，运势已改”；`re_drawn=true` 时保留当前签，提示“今日已悔过签，签文保持不变”。
- 同账号同用户的读取、日期/额度判断、抽取与保存由引用计数按键锁串行化，跨群及群私聊并发不会重复首签或重复悔签；锁在最后一个等待者离开后回收，渲染和发送不持锁。
- `FortuneOptions.Now`/`Rand` 可注入；默认 `time.Now` 与并发安全的 `math/rand`。内置 11 条中文签文（吉凶等级、星级、宜、忌、签语），零外部文件与网络。
- 卡片用 `sdk.RenderHTMLTemplate` 绑定纯内联 CSS 模板（480×700、2x、`document_stable`），不引用任何外网字体或图片，图片只经 Go 校验后内联；昵称/群名片经上下文转义。群聊回复为 `At + 图片`，私聊只有图片。插画可选：`FortuneOptions.Illustration` 未注入时使用内置图，注入后按 `logier.illustration` 读取本地素材或已启用的远程图源，作为卡片最底层背景，详见 `docs/logier-illustration-2026-11-17.md`。
- 渲染不可用、超时、返回错误或 PNG 超限时自动降级为纯文本（含昵称、日期、状态、吉凶、星级、宜忌、签语与降级说明）；存储不可用返回“运势记录暂时不可用，请稍后重试。”，不崩溃。`plugins.settings["logier.jrys"].enabled` 默认 `true`，`false` 时静默 `sdk.Next`。

### `plugins/logier`（`logier.sign`）

- 签到在状态更新与寄语选择后并行准备插画和头像，收齐后出图；插画失败只保留主题渐变与手账边框，头像失败回退首字占位。默认仍不联网，注入 provider 需支持并发与取消，详见 `docs/logier-illustration-2026-11-17.md` §6/§7。
- 规则：`^#?(今日)?(签到|打卡)$`，只对 `message` 生效，声明 `messages`、`storage`、`render`。
- 个人状态按 `AccountID + UserID` 存于 `sign:user:<account>:<user>`（`favor`、`days`、`last_date`、`last_gain`）：当日首次 `gain = 1..10`，`favor += gain`、`days += 1`；当日重复不加分、不加天数，只提示“今日已签到”并回显当日已获得的增量。
- 群榜单按 `AccountID + GroupID` 存于 `sign:group:<account>:<group>`（`userID -> favor`），按 `favor` 降序、同分按 `userID` 升序稳定排序，名次确定可测。读-改-写由插件内互斥锁保护：直接并发调用也不会丢成员；私聊不读写群榜单，卡片显示“私聊签到”。
- `SignOptions.Now`/`RandIntn` 可注入；`QuoteProvider` 可选，返回 error 或空串时回退内置 11 条离线中文寄语，默认绝不访问 `hitokoto.cn` 等外网。时段问候按 `Now().Hour()` 分清晨（5–8）、上午（9–11）、中午（12–13）、下午（14–17）、夜晚（其余）。
- 卡片按原版 `Sign.js` 复刻：800 px 白底 12 px 圆角、135° `#f0f8ff`→`#cce7ff` 渐变头栏、80 px 圆形头像（默认首字占位；仅在 `logier.illustration` 同时启用 `remote_enabled` 与 `avatar_enabled` 时由 Go 校验并内联 QQ 头像，渲染器仍禁网）、19 px 蓝色问候/昵称、15 px 灰色签到行、居中 20 px `2026/11/17` 形式日期、760×428 圆角插画（默认内置，可选经 `logier.illustration` 配置本地/远程图源，见 `docs/logier-illustration-2026-11-17.md`）、灰色斜体引号寄语、`#f8f9fa` 底栏“当前好感度：X，当前群排名：第Y位”与蓝色数值。短昵称 720 CSS px、超过 20 rune 的长昵称 780 px 是内容放得下时的下限；`#ready{height:100vh;min-height:720px}`，页脚绝对贴底。**2026-11-18 起卡片高度按内容推导**（头栏行数 + 图片声明高度 + 寄语行数 + 底栏，不足时向上取整再加 8 px）：760×620 的图得到 920 px、长寄语 795 px、高图加长寄语加长昵称 1029 px。**第二轮把 ASCII 宽度从 0.6em 改为保守 1em**：300 个 `W` 的长寄语按 6 行计算、卡高 842 px，800×795 视口中底栏从被压 25.98 px 变为留 21.02 px；中英混排 4 行；默认中文卡与四张旧卡像素不变。图片盒高固定 428..620，源图比例超出时 `object-fit:cover` 会真实裁切，真实浏览器几何测试按声明高度与自然比例显式核算裁切比例，不把带内豁免写成“任意比例都不裁切”。重复签到、私聊只显示好感、长昵称换行均用真实数据，不硬编码参考图数值；超过 72 个字符的寄语使用紧凑排版并保留完整文字。渲染失败或超限降级为纯文本。群榜单读写失败均只隐藏名次（“群排名暂不可用”），个人签到仍然成功；存储恢复后的重复签到会补齐群榜，不重复增加好感或天数。
- `plugins.settings["logier.sign"].enabled` 默认 `true`，热更新在下一次事件生效。

### `plugins/logier`（`logier.marry`）

- 规则：`^(#|/)?(今日老婆|marry)$`，只对 `message` 生效，声明 `messages`、`storage`、`render`；私聊不查询、不读写状态，回复“今日老婆只能在群里使用哦~”。
- 状态按 `AccountID + GroupID + UserID` 存于 `marry:<account>:<group>:<user>`，JSON 只保存 `date`、`member_id`、`member_name`、`verse` 索引，不持久化整个群成员列表。以 `Now()` 的本地日期 `YYYY-MM-DD` 为界：同日有效记录直接复用（不再查询群成员，登记为相对原版的明确改善）；跨日重新抽取并覆盖旧记录；损坏或字段缺失的记录按“无记录”处理，下一次成功抽取会修复。
- 成员筛选：跳过非正 `user_id`、请求者本人与机器人账号，按 `user_id` 去重后升序排序，再由注入的 `Rand` 取值；不引入原版历史硬编码的 `2854196310` 排除规则。没有互斥配对、双方绑定或唯一性要求，多人可以选中同一成员。
- 同账号同群同请求者的读取、日期判断、群成员查询、抽取与保存由引用计数按键锁串行化；锁在最后一个等待者离开后回收，渲染和发送不持锁。并发请求只会产生一个当天结果，后续请求直接复用。
- 查询失败回复“群成员列表暂时不可用，请稍后重试。”；无候选回复“群里暂时没有可抽取的成员，晚点再试试吧。”；存储读写失败回复“今日老婆记录暂时不可用，请稍后重试。”。这三种失败都不会写入虚假成功记录；同日已有有效记录时，即使成员查询后端不可用也仍能复用。
- `MarryOptions.Now`/`Rand` 可注入；默认 `time.Now` 与并发安全的 `math/rand`。内置 12 条离线婚礼寄语，模板无公网资源、无 QQ 头像或远程字体。
- 卡片为纯内联样式（480×640、2x、`document_stable` + `#ready`），展示请求者、成员名称、`QQ` 身份标识、日期、状态与寄语；超过 12/30 个字符的名称使用紧凑字号并保留完整文字，页脚固定可见。群聊回复为 `At + 图片`。
- 渲染不可用、超时、返回错误或 PNG 超限时降级为包含全部字段的完整文本；`plugins.settings["logier.marry"].enabled` 默认 `true`，`false` 时静默 `sdk.Next`。

### `plugins/logier`（`logier.suangua`）

- 规则：`^#?(算一卦|算卦).*$` 与 `^#?(悔卦|逆天改命).*$`，只对 `message` 生效，声明 `messages`、`storage`、`render`，priority 34。
- 64 卦数据从原版 `data/suangua.json` 逐字节复制为 `plugins/logier/assets/suangua.json`（34966 字节，SHA-256 `F261006F...C3F`），用 `//go:embed` 随构建交付；启动时不依赖原版目录或绝对路径。字段保留 `guachi`/`name`/`Poetry`/`description`/`guayao`。
- 状态按 `AccountID + UserID` 存于 `c.Store`（`suangua:<account>:<user>`），同账号跨群与群私聊共享，与 `logier.jrys` 的 `fortune:<account>:<user>` 是独立命名空间。记录只存 `date`/`index`/`re_drawn`，**不保存问题正文**。
- 状态机（固定时钟可注入）：

| 命令与历史 | 抽取 | 写回 | 状态文案 |
|---|---|---|---|
| 普通算卦，无记录/损坏/跨日 | 抽 1 次 | 写新记录 `re_drawn=false` | 今日首卦 |
| 普通算卦，同日已有记录 | 不抽 | 不写 | 今日已算卦，卦象保持不变 |
| 悔卦，无记录/损坏 | 抽 1 次（原版先占位再重抽，共 2 次） | 写 `re_drawn=true` | 异象骤生，卦象重新推演 |
| 悔卦，同日未悔过 | 抽 1 次 | 写 `re_drawn=true` | 异象骤生，卦象重新推演 |
| 悔卦，同日已悔过 | 不抽 | 不写 | 今日已悔过卦，卦象保持不变 |
| 悔卦，跨日 | 抽 1 次 | 写新记录 `re_drawn=false` | 今日首卦 |

- 悔卦从完整 64 卦池随机，**允许抽到同一卦**，不套用运势的“排除当前签”规则；无历史首次悔卦按原版消耗当日额度。
- 同账号+用户的完整读—判—抽—写由引用计数按键锁保护，渲染与发送在锁外；锁在最后一个等待者离开后回收。8 路并发测试证明只消耗一次额度。
- 问题文本剥离 `算一卦`/`算卦`/`悔卦`/`逆天改命` 四种前缀（修复原版悔卦命令漏进“心中所念”）；超过 120 字符截断并加省略号。JS 与 Go 的 `$` 语义不同：`算卦\n` 在 JS 命中、Go 不命中，已登记并测试。
- 卡片使用 `sdk.RenderHTMLTemplate`：560×900 CSS、2x、纯内联样式、`#ready` 页脚，展示昵称、问题、卦次、卦名、卦爻、诗词、解释、日期与状态；长昵称/长问题用右侧留白避开印章，最长坤卦描述不挤出页脚。
- 渲染不可用、失败或 PNG 超 8 MiB 时回复完整卦象文本；存储失败回复“卦象记录暂时不可用，请稍后重试。”，不宣称已保存。`plugins.settings["logier.suangua"].enabled` 默认 `true`，`false` 时静默 `sdk.Next`。
- 与原版的差异：Go 单次卡片回复（无预备消息/10 秒撤回）、完整卦文卡片（原版实际只截随机装饰图）、四前缀剥离、120 字符截断、账号隔离键；详见源码对照。

### `plugins/logier`（`logier.tarot`）

- 规则逐字移植原版 `Tarot.js` 的三条：`^#?(塔罗牌|塔罗)(.*)$`（单牌）、`^#?(占卜)(.*)$`（三牌）、`^#?(彩虹塔罗牌)(.*)$`（大阿尔卡那），单个可选 `#`、无大小写折叠、无内部空格；只对 `message` 生效，声明 `messages`、`render`，priority 5000、版本 0.1.0，**不声明 storage**，也没有日期状态。
- 数据从原版 `data/tarot.json` 逐字节复制为 `plugins/logier/assets/tarot.json`（98,786 B，本机工作副本 SHA-256 `711167637582B280DEB40437F839ED734DA0D6A76544E7FB124D36B64B0320BD`，CRLF）。启动校验 `version == 1.2`、78 张、键 0..77 完整且不重复、0..21 必须 `MajorArcana`、22..77 必须 `Swords/Wands/Cups/Pentacles`，任一名称、牌义或描述为空即拒绝加载；内嵌数据损坏会在启动时 panic，而不是带病抽牌。Git index 以 LF 存 `tarot.json`（与既有 `suangua.json` 相同），跨平台检出的工作副本哈希会不同，NOTICE 已注明“本机工作副本哈希”。
- 单牌从 78 张中抽一张；彩虹只从 0..21 大阿尔卡那抽取；三牌对整副 78 张做三次部分 Fisher-Yates，**无放回**，再对每张独立掷正逆位。负数与 `math.MinInt` 的随机值用 `int64` 取模后纠正，不调用 `abs`；注入 0 时三牌固定走 0/1/2，不重试、不循环。
- 问题摘要取所有 text 段、剥掉四条命令前缀（最长前缀优先，`彩虹塔罗牌` 不会留下 `牌`）、用 `strings.Fields` 压成单行，超过 60 rune 截断并加省略号。问题只用于展示，不持久化、不发网络、不据此生成个性化解读。
- 卡片 640 CSS px、2x、纯内联 CSS/系统字体、`document_stable` + `#ready`，无水印外链、无 `<img>`/`<script>`/`@font-face`/Gitee 资源。单牌页眉 `离线塔罗 / OFFLINE TAROT`；三牌 `三牌占卜 / THREE CARD · n/3`，页脚标注 `第 n/3 张`，正文注记为普通用户文案“本次抽取三张不同的牌，每张分别解读。”，第一页问题卡注记“仅作展示，不据此生成个性化解读。”；离线说明统一为“离线静态牌义，仅供参考娱乐，不构成个性化解读。”。彩虹页眉 `彩虹塔罗 / RAINBOW · 0–21`，页眉标签为“第 N 位 · 大阿尔卡那 · 彩虹牌”，用 `(id*16+8)%360` 的内联 `--hue` 生成原创 HSL 深色渐变。牌义、描述、问题均 `pre-wrap` 且不设行钳/`overflow:hidden`；高度按描述估计行数加问题/注记，下限 780、上限 1200，测试证明 78×2 张与三牌注记均不触顶。
- 发送：群聊第一页 `At + 图片`，私聊只发图片；三牌发三条消息，第一页带 `At`、后两页只发图片。所有页面先全部渲染成功再发送，任一页失败就整段回退为包含三张完整字段的文本，不会先发半套图；无 renderer 或 PNG 超 8 MiB 同样回退全文，并把 SDK 的降级说明追加在末尾。`plugins.settings["logier.tarot"].enabled` 默认 `true`，每事件重读，`false` 时静默 `sdk.Next`。
- 与原版差异：原版依赖 Gitee 远程牌面、Puppeteer 截图、远程 HarmonyOS 字体与可选 GPT 解读，单牌/三牌还先发“正在为您抽牌…”预备消息并带 `recallMsg: 10`，三牌用 `common.makeForwardMsg` 合并转发；Go 切片不发预备消息、不撤回、不合并转发，三牌改为三张独立卡片依次发送。原版 `formations` 表在 `Tarot.js` 中未被使用，本切片也不宣称过去/现在/未来。Go 的 `$` 不匹配末尾换行，故 `塔罗\n`/`塔罗牌\n`/`占卜\n`/`彩虹塔罗牌\n` 不触发（JS 会触发），已用测试明文登记，未偷偷补第二条规则。
- 测试与证据：单元测试覆盖 78 张加载与 11 类损坏数据拒绝、`MinInt`/负数/大数取模、单牌两次独立随机、三牌三次无放回、全部 78×2 朝向逐字段配对、156 张高度不触顶、问题剥前缀/压平/60 rune、三模式页眉/分页/彩虹色相、三牌全文与任意页失败整段回退。fake OneBot + fake `/v1/render` 端到端跑通单牌群聊 `At+图`、三牌私聊三条图（第一页无 At、三张 ID 不重复）、彩虹群聊 `At+图`、>8 MiB 文本降级，以及默认 app 的私聊/群聊帮助卡都含三条塔罗且私聊不含群专属条目。真实 Edge `157.0.4341.46` 从实际处理器导出的 24 例 logier 中渲染 11 张塔罗 PNG：`tarot-single-up` 640×800/1280×1600/501973 B、`tarot-single-down` 640×780/1280×1560/477172 B、`tarot-long-all` 640×1100/1280×2200/742241 B、`tarot-three-1` 640×864/1280×1728/528809 B、`tarot-three-2/3` 各 640×780/1280×1560/471110/471265 B、`tarot-rainbow` 640×780/1280×1560/657863 B、`tarot-three-mixed-1` 640×1164/1280×2328/768088 B、`tarot-three-mixed-2/3` 各 640×780/1280×1560/459338/438241 B、`tarot-rainbow-zero` 640×800/1280×1600/686561 B；全部小于 8 MiB，截图在 `verification-logs/batch9-20261117/cards-batch3-final/`。混合三牌固定抽 13/5/40（逆/正/逆），第一页为死神逆位 + 60 rune 长问题；彩虹 0 号为愚者正位、hue 8、眉题不再重复“大阿尔卡那”。`TestTarotCardGeometry` 在真实 Edge DOM 逐张断言卡片在视口内、卡片无滚动溢出、描述/牌义/问题不裁切、正文早于说明、说明早于页脚、页脚在卡片内、无横向越界，并把“说明与页脚不得重叠”的界线从说明顶部收紧到说明底部（保留 0.5 px 小数容差）；11/11 PASS，实际间距全部 8.00 px，证据 `verification-logs/batch9-20261117/tarot-geometry-batch3-final.json`。以上均为 fake OneBot 与真实 Edge，**没有真实 QQ 账号证据**。

### `plugins/logier`（`logier.emojihub`）

- 规则：原版 `EmojiReg.json` 23 条按原顺序、原大小写、原别名移植为 Go 有序表，首个匹配优先；组合门正则为 `^(r1|...|r23)$`。只对 `message` 生效，只声明 `messages`，priority 35。
- 内嵌 `assets/emoji_index.json`（21 类、130296 字节，SHA-256 与源一致，首类 `3bk`、末类 `龙图`）。它只是**文件名索引，不是图片本身**；未配置图库时没有离线素材，也没有远程下载。
- 可选本地图库（`plugins.emoji_library_root` 默认根 + `plugins.emoji_library_roots` 账号映射，均默认空）：
  - 启动装配：`internal/app` 在协议流量前构造只读账号表，再把同一批不可变快照注入 `logier.emojihub`、`logier.poke` 与 `logier.customapi`。`emoji_library_root` 是默认根；`emoji_library_roots` 的键是机器人 `SelfID`，值是账号根。选择规则：正账号有显式映射时只用该项，非空根取该快照，空串表示该账号明确无素材；无映射账号才回落默认根；默认根也未配置则无素材；无效/非正账号在账号选择器中无素材，不借默认根。显式空是权威答案，不回退默认根、其他账号或 poke 占位图；未启用账号映射的旧配置保持原有单根行为（完全未配图库时 poke 仍用旧离线占位图）。
  - 键/值约束：映射最多 16 条（显式空值也计数），键必须是规范正十进制 int64（普通 YAML 的 `10` 与 `"10"` 都接受；拒绝 0、负数、`+10`、`01`、`1.0`、`1e1`、首尾空白、溢出与重复账号）；值必须是 YAML 字符串，唯一确切空串才是禁用，`null`/布尔/数字/数组/对象都拒绝，非空值禁首尾空白并沿用绝对本地目录、无网络/设备路径约束。`config.Load` 与程序化 `Config.Validate` 都执行这些检查。
  - 配置片段（无凭据；路径必须是绝对本地目录）：
    ```yaml
    plugins:
      emoji_library_root: "F:/path/to/emoji-library"
      emoji_library_roots:
        "10": "F:/path/to/library-a"
        "11": "F:/path/to/library-b"
        "12": ""
    ```
    ```json
    {"version":1,"categories":{"default":["images/reaction.png"],"阿夸":["images/aqua.jpg"],"自定义":["images/custom.gif"]}}
    ```
    完整占位示例见 `docs/emoji-library-manifest.example.json`；不含真实素材。
  - 根约束：只打开根下固定 `manifest.json` 与其列出的规范正斜杠相对路径；不递归扫描、不读取旧 `EmojiPath`、不从消息或 `ConfigView` 取路径。用 `os.OpenRoot` 的根约束打开，拒绝 `..`、绝对/盘符/UNC、`file/http/data/base64` 地址、Windows ADS/设备名/控制字符、非 canonical 路径；只接受普通文件，所有句柄逐个关闭。链接边界：根外 Windows junction 已实测被拒并返回 manifest 条目名；根内绝对 junction 也被 `os.Root` 拒绝（`path escapes from parent`），这是允许的限制、不放宽；符号链接越界因本机无创建权限 skip，报告只登记限制，不声称已验证逃逸。
  - 严格性：manifest 只允许一个 JSON 对象与 `version:1`、`categories`；未知字段、重复顶层字段/分类键、分类内重复文件、空分类、`null`/非字符串、尾部 JSON/垃圾、`"1"` 与 `1.0` 版本全部失败；未知版本、任何所列文件无效或空库导致**整份加载失败**，启动返回带相对文件/字段与配置项/账号的诊断错误，不会静默降级为占位图。
  - 预算：单库沿用 manifest ≤1 MiB、跨分类最多 256 个唯一文件、单图解码后 ≤8 MiB、单边 ≤4096、像素 ≤8 Mi、GIF ≤64 帧且总帧像素 ≤8 Mi；**所有实际加载的不同快照**聚合原始图片字节上限 64 MiB（`EmojiLibraryBudgetBytes`），默认根也计入。相同 `filepath.Clean` 根共享同一不可变快照，只读一次、只计一次；预算是随 stat/读取执行的硬上限，只能通过私有测试预算收窄，用户配置不能放大。物理别名若无法识别可保守另计，不能因此绕过预算。
  - 快照只保内存字节；加载后不再 stat/open/read，替换/删除源文件不改变当前快照，更新需重启，无 watcher/热重载/下载/目录扫描/远程 URL/配置写回。账号表也只在 `app.New` 建立一次；已有 settings 分层/热更新只影响业务配置，不改变启动图库快照。账号/群设置仍只控制 `enabled`、`emoji_rate`/`category`、`custom_rate` 与黑名单。
  - 帮助与用户文案按账号：配置账号映射时，`logier.help` 的 notice、emoji 描述和 `#图片指令` 可见性都按事件 `SelfID` 的素材状态选择；某账号无素材时使用账号级说明（“当前账号没有可用素材；命令只返回文字说明”/“当前账号没有可用素材；戳一戳只回复文字说明”），`#图片指令` 隐藏，不回落默认根、其他账号或离线占位图；不会因为别的账号有图就宣称全局可用，也不会把单个账号的无素材误写成整个构建无素材。未配置账号映射的旧部署保持进程级 `EmojiLibrary` 行为（零配置继续旧默认文案，旧单根继续图库文案）。
- 配置 `plugins.settings["logier.emojihub"]`：
  - `enabled`：默认 `true`；每事件重读，下一事件生效。
  - `custom_rate`：对应原版 `Config.CustomerRate`，钳制到 `[0,1]`，按 1/10000 分辨率比较；默认 `0`。
  - `blacklist`：对应原版 `BlackList`；条目为 `group`（群号或 `default`）+ `categories`（原 `Emojiindexs`）。群专属条目优先于 `default`，私聊只用 `default`；`categories` 为空的群条目会覆盖 `default`。旧 `Emojiindexs`、`CustomeEmoji`、`EmojiPath`、`SendPicRandom` 不读取。
- 路径：
  - 指定分类：命中规则后先查该群/默认黑名单，被禁回复“该表情分类已被禁用。”；否则调用 `EmojiProvider`。图库缺该分类回复“该表情分类暂无本地素材。”，不发送占位图。
  - 通用仓库：先排除禁用分类，再从有序索引随机；若 provider 实现可选 `EmojiCategoryLister`，候选与实际含图分类相交，避免有阿夸素材却抽到 20 个空分类；`default` 不混入原版 21 类池。旧无清单 provider 维持既有 21 类兼容行为。`custom_rate` 命中时走“自定义”，但**自定义也受黑名单约束**（修复原版 custom 绕过黑名单）；全部禁用/全部缺失分别回复“当前没有可用的表情分类。”/“该表情分类暂无本地素材。”。
  - 自定义：`#自定义表情包`/`#我的表情包`，素材不可用回复“自定义表情素材暂不可用。”。
- 未配置图库时不复用 poke 的占位图 provider，而是由 `emojiHubUnavailableProvider` 显式返回内部哨兵，用户看到“表情包素材暂不可用：当前构建未内置离线素材。”；poke 的 96×96 占位图与这是两条独立路径。
- 输出边界只接受 `base64://` 内联图片，支持标准库可完整解码的 PNG、JPEG、GIF；上限为解码后 8 MiB、单边 4096 像素、8 Mi 像素，GIF 最多 64 帧且所有帧像素总和不超过 8 Mi 像素。校验先限制 base64 文本长度，再限制解码字节数，随后用 `DecodeConfig` 检查尺寸/像素并通过完整解码（GIF 为结构扫描加 `DecodeAll`）证明图片完整；GIF 原字节保留，动画不丢失。
- 拒绝 `http(s)://`、`file://`、Windows/POSIX 磁盘路径、其他 scheme、空 `file`、非法 base64、四字节文件头、损坏或截断图片，且不打开、不下载、不解析这些来源。成功后只由已验证字节重建 `{type:"image", data:{file:"base64://…"}}`，provider 的 `url`/`summary` 等附加字段一律不透传；任何失败只回复“表情包获取失败，请稍后重试。”，不泄露 provider 错误、URL 或本机路径。取消语义保持不变。poke 使用同一段校验与重建规则。
- 默认构建仍无真实表情素材，也不能把注入 provider 或临时夹具的成功报告为真实图库已迁移。
- 测试：`emoji_library_internal_test.go` 用临时目录内程序生成的真实 PNG/JPEG/动画 GIF 覆盖成功、严格 manifest/路径拒绝表、预算、无效/截断图片、只读加载、源替换/删除后仍返回原字节、句柄释放、返回值隔离、取消与并发；`emojihub_test.go` 覆盖稀疏图库、缺分类/缺自定义/全空文本；`emoji_library_e2e_test.go` 用普通 YAML 配置 + 临时 manifest + fake OneBot 断言指定分类图片、仅一类时通用仓库成功、动画 GIF 字节不变、缺失分类/黑名单文本、poke 目标过滤与库图字节、帮助图库文案；`internal/config` 覆盖字段解析与相对/空白/UNC 拒绝，`internal/app` 覆盖无效库启动前报错与 bench 跳过。fake WS 断言 URL/`file://`/非法 base64/截断图片没有进入 `send_msg`。**这些只证明发送链路与离线快照，不证明真实表情库已迁移。**

### `plugins/logier`（`logier.customapi`）

- 规则：原版 `CustomApi.js` 由 `CustomApi.CustomApi[].FunctionName` 拼成正则、handler 用 `^keyword$`；Go **不读** `FunctionName`、不拼正则。`commands[].command` 是一条完整文字，匹配时与整条消息的文字精确比较（`a.b`、`A+B` 都按字面），只有 `message` 事件、只声明 `messages`，priority 5000（与旧 CustomApi.js 一致，排在其他 logier 切片之后）。priority 与注册顺序只决定执行次序，**不是冲突防护**：`sdk.Stop` 只结束当前插件的规则闭包，后面的插件仍会收到同一事件，所以“最后注册”不能避免前面的插件重复回复。保留命令 `#图片指令` 由本切片自己处理，不允许配置成普通命令。
- 冲突保留：装配层把 `plugins.MessagePatternClaims` 注入 `CustomAPIOptions.Reserved`。判定以**当前进程内已注册、Pattern 非空的 `message` 规则**为唯一事实源：完整文字按各插件自己的正则匹配，`message` 子类型（如 `message.private`）保守保留；无 Pattern 的 catch-all 不保留任何文字，`notice`/`request`/`meta` 规则不参与。命中时 handler 直接 `sdk.Next` 静默让行——不调 provider、也不再回复一条“冲突”文本。匹配在注册表读锁释放后用正则对象执行，动态 Load/Unload 在下一事件生效，且不承诺预测第三方之后才注册的动态 handler；customapi 自身用 `excludePluginID` 排除，避免自我保留。
- 配置 `plugins.settings["logier.customapi"]`，按 defaults/user/groups 分层浅覆盖，`commands` 是整字段替换：
  ```yaml
  plugins:
    settings:
      logier.customapi:
        defaults:
          enabled: true
          commands:
            - command: '#今日猫图'
              category: '猫图'
        groups:
          "100":
            commands:
              - command: '#群一狗图'
                category: '狗图'
          "200":
            commands: []   # 明确清空本层
  ```
  - `commands` 的原始 JSON ≤32 KiB、≤32 条；`command` 与 `category` 各 1..64 rune；首尾空白、控制字符、空字段、错误类型、重复命令、未知字段、重复字段、保留命令 `#图片指令`、trailing JSON 全部拒绝。`[]` 表示明确清空；任何一条不合规都会让**整份失效**：不调 provider、不回复、也不吞掉本可交给后续切片的消息。
  - `enabled` 只认 JSON boolean；畸形值保持默认 `true`；`null` 因 Go bool 零值语义为 `false`（已在代码注释与测试中登记，不静默改成 true）。
- 取图：命中后只读一次 `c.Config` 得到值快照，每个事件最多调用一次 provider；随后复用 `emojiImageVerifySegment` 重建最小 `base64://` image.file，provider 的 `summary`/`url`/`subType` 一律丢弃。分类没有可用图片时回复“该图片指令的素材分类暂无可用图片。”；provider 失败或输出非法回复“图片指令获取失败，请稍后重试。”；取消不发；发送错误原样返回、不重试。被保留的命令在 provider 之前就让行，不会额外发送失败文本。
- `#图片指令` 目录：只列**当前层真正可服务**的字面命令（≤32 行，`· <command>` 一行一条，末尾“共 N 条，素材仅来自本地图库”），不列分类名、文件名、路径或 URL，也不列因分类缺素材或与现有消息命令重名而发不出的命令；四种空态按原因分开：未配置 →“当前没有可用的图片指令。”，配置了但无素材 →“已配置的图片指令暂无可发送素材。”，配置了但全部与现有消息命令重名 →“已配置的图片指令与现有消息命令重名，未启用。”，两种原因都有 →“已配置的图片指令暂不可用：部分与现有消息命令重名，部分素材分类没有可用图片。”。固定 `#图片指令` 在任何保留判定之前处理，因此自身的 catch-all 也吞不掉目录。禁用层不回复。
- 帮助可见性：`logier.help` 的“表情包”组新增“#图片指令”条目；`internal/app/help_catalog.go` 对该切片用 `CustomAPIHelpVisible` 窄判定——必须同时满足“切片运行 + 当前账号/群 `enabled` + 至少一条既未被保留、又能取到素材的命令”，因此只丢进图库而没配命令、只有冲突命令的层都不会看到这条。默认无图库构建仍是 5 组 17 项 1 页 1278 px；条目可见时为 5 组 18 项/8 行/1278 px 单页。2026-11-17 原版样式重做后旧 640/1433 数字仅保留在历史 Batch 证据中。
- 装配：`internal/app` 把启动期账号表的 provider 注入 poke、emojihub 与 customapi 三处（未配置账号映射时仍注入旧单根快照），并把 `plugins.Manager.MessagePatternClaims` 以闭包注入 `customAPIOptions.Reserved` 与 `helpAvailability.customAPIReserved`，handler、目录、帮助共用同一个判定；配置 `emoji_library_roots` 后，帮助可见性改用当前账号的 provider 计算，账号 12 这类显式空项不会看到 `#图片指令`。`DisableBuiltinPlugins` 仍在其之前返回，不读图库也不注册本切片；`Otonashi-bench` 不加载也不注册。
- 测试：13 类配置边界（含保留命令、重复/未知字段、trailing JSON、整份失效不调 provider）、完整文字精确/近失配、分层整字段替换、单条消息只读一次快照、字节保真（PNG/JPEG/动画 GIF）、拒绝非内联 provider 输出、缺分类/失败文本、取消不发、发送错误返回、目录只列可服务命令/有界有序/拷贝隔离、handler+目录+帮助三方一致；保留判定另有 12 例表驱动（锚定/备选/拒绝长短文本/catch-all/notice/exclude/子类型/前缀边界/空文本）与动态 Load/Unload 边界，并用真实两个插件固化“`sdk.Stop` 不截断后续插件”；`customapi_e2e_test.go` 走 `config.Load`→`app.New`→fake OneBot + fake render，逐字节比对图片并覆盖 `11:100` 覆盖、其他群回退、`commands: []` 清空、`enabled: false`、未命中静默、私聊仅 base 层、启动后删/换源文件仍发原字节、poke default 分类、emojihub 稀疏文本与目录四场景；`customapi_reserved_e2e_test.go` 在同一普通装配下覆盖默认层/普通组/账号:组/私聊、仅冲突/混合/清空/禁用/缺分类、帮助 HTML 隐藏与重新可见，并断言冲突字面只有一条内置问候回复、无图片段。
- 与原版差异：旧 `FunctionName` 正则拼接与 `imageUrls`/远程图源**不迁移**；远程下载、监听、存图、运行期写文件都不在本切片内。临时图库夹具只证明快照与发送链路，不能报告为真实图库迁移完成。

### `plugins/logier`（`logier.cpmaker`）

- 规则：原版 `CPmaker.js` 的 `^#?(今日cp|今日CP|cp生成|CP生成)$` 逐字移植，priority 5000，只对 `message` 生效，声明 `messages`、`storage`、`render`；普通 app 默认装配。只接受群聊，私聊回复“今日CP只能在群里使用哦~”，不创建 `g0` 之类的伪群记录。
- 抽取：通过可选 `sdk.GroupMemberLister` 读取当前群成员，过滤非正 ID、明确标注为其他群的成员、机器人自身、请求者，按用户 ID 去重并排序；`group_id` 为 0 表示未标注、可接受。不携带原版硬编码的 `2854196310` 排除规则（与 `logier.marry` 的 Go 规范一致）。随机源可注入，负数与大数索引均归一化到候选范围。无候选、成员列表不可用、存储不可用分别有固定提示。
- 存储：键 `cpmaker:<account>:<group>:<user>`，值为 `{"version":1,"date":"YYYY-MM-DD","partner_id":<id>,"partner_name":"<name>"}`；同账号+群+请求者的读—判—抽—写由引用计数按键锁保护，渲染/发送在锁外。同一天有效记录直接复用且**不查询群成员**；跨日重新抽取；保存的是当日展示快照，对象后来退群或改名不会自动替换。写入成功但发送失败时，重试会复用已保存记录而不是重抽；损坏 JSON、未知版本或缺少 partner 的记录按无记录修复，读/写失败不伪造结果。仅承诺单进程锁，不声称跨进程原子。
- 名称：沿用原版白名单（ASCII、CJK 统一汉字、CJK 标点、全角字符保留，emoji/其他文字剔除），空结果回退原版 `七娃`，最多 6 个字符；群名片优先于昵称。请求者名称同样清洗，缺名称回退数字 ID。
- 离线卡片：480×640、2x、纯内联 CSS/系统字体，展示请求者、对象、对象 QQ、日期、首次/复用状态与说明，右上角 `#ready` 页脚；无远程图片、头像、字体或 `api.xingzhige.com` 调用。渲染失败或 PNG 超 8 MiB 时发送同字段完整文本。群聊 `At+卡片`，私聊不涉及卡片。
- 与原版差异：原版用 `e.group.getMemberMap()` 先查群成员再判断同日、只保存原版日期字符串、依赖公网 `cp_generate_2` 图片接口且只发图片；Go 同日复用先读记录、日期用本地 `YYYY-MM-DD`、离线卡片替代远程图片，并新增账号隔离、分层开关、损坏记录修复、并发锁与文本降级。详见源码对照 §6.4。
- 测试：规则别名/优先级、群成员首抽、同日不重查、跨日重抽、跨群成员过滤、无候选、查询失败、读/写失败、发送失败后重试复用、损坏与旧版本记录修复、私聊、关闭、畸形开关默认开、群层关闭、8 并发同用户只查一次、随机负数/大数边界、渲染失败文本、名称清洗/截断/回退、名片优先、卡片字段与 480×640 参数；fake OneBot WS 端到端另验证真实 `get_group_member_list`→`At+image` 发送、同日不二次查成员，以及可完整解码的 >8 MiB PNG 经真实 HTTP/解码后被 SDK 拒绝并发送同等字段完整文本；真实 Edge `cp-first`/`cp-repeat`/`cp-long-name` 三张 PNG（960×1280，732502/732724/735579 B），长名卡片六字截断后可读、页脚完整。

### `plugins/logier`（`logier.hello`）

- 规则：原版 `Hello.js` 的 `^(早上好|晚上好|早安|晚安|早|睡觉了|中午好|午安|上午好|下午好)$` 逐字移植，priority 4999，只对 `message` 生效，只声明 `messages`；无 `#` 前缀、无大小写折叠、无内部空格或尾随文本。处理器在正则命中后再次要求整条消息全部为 `text` 段且整串精确等于短语，图片、At 或其他段混入时不会借“拼接文本命中正则”通过。
- 过滤：群聊与私聊均可；账号（`self_id`）、用户必须为正，机器人自身消息跳过；群聊还要求 `group_id` 为正，缺群号不发送。
- 离线语料：`assets/hello.json` 五个时段各 4 条中文问候，`//go:embed` 随构建交付，全部为 Go 侧原创，**不是原版文本**。原版把消息交给 GPT，`GPTKey` 未配置时直接 `return false`，源码没有离线语料；本切片不读取任何 GPTKey，也不访问网络。随机源可注入，越界索引回退第 1 条。
- 时段：沿用原版 `getTimeOfDay()` 的四桶 0–5 凌晨、6–11 上午、12–17 下午、18–23 晚上。`morning` 对应上午，`noon` 接受上午/下午（原版四桶没有“中午”），`afternoon` 对应下午，`evening` 对应晚上，`night` 接受晚上/凌晨。短语与当前时段明显错位时，在问候语后追加 `\n现在是<period>，记得按自己的作息来。`；语料本身不改写。
- 开关：`plugins.settings["logier.hello"].enabled` 默认 `true`，走统一分层 `ConfigView`，每事件重读、下一事件生效；`false` 时静默 `sdk.Next`；缺失或畸形值按默认开启处理（与 `logier.help` 一致）。
- 回复：群聊 `At(发送者) + 文本`，私聊纯文本；无图片、QQ 头像、文件或公网资源。
- 测试：10 条短语逐条命中并断言群聊 `At` 目标、私聊无 `At`；10:00/23:30/02:00 三个时刻的上下午/凌晨提示，`noon` 在上午与下午均不提示；关闭、畸形开关默认开启、群层关闭而私聊仍开启；非精确短语、前后空格、图片混入、自身消息、缺群号均忽略；语料五时段非空、无链接、短语与时段全覆盖、`helloPeriod` 边界与越界随机回退；默认装配包含 `logier.hello`，帮助默认目录 17 条/7 行/1278 px 单页。
- 与原版差异：原版回复文本来自 GPT 且依赖在线配置，Go 使用自有用语库，不能宣称与原版文案或上下文行为对等；也未迁移 GPT 调用、模型选择与失败静默策略。详见源码对照与迁移清单。

### `plugins/logier`（`logier.help`）

- 规则：原版 `^#?(logier|鸢尾花|yuanweihua|iris|鸢尾|yuanwei)(帮助|help|指令|菜单|命令)$` 逐字移植，单个可选 `#`、无大小写折叠、无内部空格/尾随文本；只对 `message` 生效，声明 `messages`、`render`，priority 37。
- 菜单不是静态宣传页：`internal/app` 构造只读 `helpAvailability`，每次命令读取 `Manager.RunningPluginIDs()` 与 `pluginconfig.Snapshot().View(pluginID, AccountID, GroupID)`。只有**当前运行且对该账号/群 enabled** 的切片才出现；动态卸载立即消失，设置重载在下一事件生效。插件只依赖 `logier.HelpAvailability` 接口，不 import `internal/*`，也未新增通用 SDK 注册表接口。
- 目录只列已迁移的 Go 能力：今日运势、签到、今日老婆、算一卦、表情包仓库、离线问候、今日CP、有界自定义图片命令（仅在可用时出现）、戳一戳、deer.core（独立“鹿”组）、塔罗（`#塔罗牌 / #塔罗`、`#占卜`、`#彩虹塔罗牌`）与“进退群通知”（入群欢迎、退群文本）。天气、定时发图、保存/查看/删除表情包等未迁移功能不出现。文案是启动事实而非硬编码，按三种状态选择：未配置图库且无账号选择器时，`emojihub` 写旧默认“随机发送内置分类；默认构建无真实素材，只返回说明”、`poke` 写“戳机器人时回复离线占位表情；未接入真实 GPT 或图源”，底部说明“默认构建不含真实表情素材、GPT 或外部图源”；有图库（默认根或映射账号有素材）时，两条改为“随机发送本地图库分类；缺素材时明确说明”“从本地图库取表情；缺素材时回退文字”，底部说明“表情素材仅来自本地图库只读快照，不访问在线图源、GPT 或外部服务”；配置 `emoji_library_roots` 且选择器判定当前 `SelfID` 无素材时，两条写“当前账号没有可用素材；命令只返回文字说明”“当前账号没有可用素材；戳一戳只回复文字说明”，底部写“仅显示当前账号/群中已运行且已启用的功能；当前账号没有可用表情素材，相关表情命令只返回文字说明；进退群通知仅纯文本。”。账号级无素材状态覆盖旧 `EmojiLibrary` 布尔，不回退默认根、其他账号或离线占位图；选择器为 nil 的旧单根/零配置部署仍按进程级布尔显示旧默认或图库文案。`HelpOptions.EmojiMaterialForAccount` 让 notice、两条描述和 `#图片指令` 可见性按事件 `SelfID` 选择；`Catalog` 为 nil 时 `NewHelp` 同时构建有图库与账号无素材两份目录，帮助只接收窄的只读布尔函数，不接触路径或图片字节，也不会在 `NewHelp` 构造时固定某一个账号的状态。
- 主菜单同时列出已上线的直达入口：`rconsole`（`#R帮助`）、`memes.core`（`#土块表情列表`）、`miao.profile`（`#面板列表` / `#更新面板` / `#绑定` / `#uid`）、`stats`（`#指令排行`）与 `webpage`（网页/GitHub 预览）。每个直达行都经同一个 `HelpAvailability.Active(pluginID, accountID, groupID)` 判活：插件未运行、对当前账号/群 `enabled: false` 或处于休眠态（例如未配置 `OTONASHI_MIAO_RESOURCE_ROOT` 的 `miao.profile`）时该行自动消失；实现只持插件 ID 字符串，不 import 其他插件包，也没有在 `app.go` 写按插件 ID 的特判。
- `#图片指令` 条目：在“表情包”组，说明“列出可用图片指令；素材仅来自本地图库”。它比其它条目多一道门：`internal/app/help_catalog.go` 对 `logier.customapi` 调 `CustomAPIHelpVisible(view, provider)`，要求切片运行、当前账号/群 `enabled` 且至少一条 `command` 能在当前图库快照里取到素材。只放图库没配命令、`commands: []`、`enabled: false`、分类缺素材都不显示；默认无图库构建因此仍是 5 组 17 项 1 页 1493 px。
- 场景过滤：`今日老婆`、`今日CP`、`鹿榜/戒鹿榜`、`新成员入群`、`成员退群` 仅群聊展示（默认目录显式 `GroupOnly`，私聊菜单不会宣传）；塔罗三条均群/私聊可见。主人专属条目（当前目录未提供，机制已实现）按 `c.Permissions.IsMaster` 过滤。目录最多 6 组、每组 10 条、总计 24 条；组名 20 字、标题 24 字、说明 34 字后截断。卡片按固定视口分页：每页最多 6 组、17 个玻璃命令行、1500 CSS px，分组不跨页，多页时页脚标注 `n/m`；默认目录（无图库、无自定义命令）5 组/17 条/1493 px 单页，`#图片指令` 可见时 5 组/18 条按组拆成 1397 px + 537 px 两页，6 组/24 条上限按组拆页。空目录显示“当前没有已运行且启用的功能。”，固定 497 px。
- 卡片为 760 CSS px、2x、`OmitBackground:true`、纯内联 CSS/系统字体、`document_stable` + `#ready`，与 `memes` 土块表情卡同源的「通透玻璃海报」版式：`html,body{background:transparent}`，`.backdrop{inset:24px;border-radius:22px}` 铺满全幅插画（`cover/center`）并叠加 `linear-gradient(160deg,rgba(22,28,64,.14),rgba(255,255,255,.04) 55%,rgba(22,28,64,.10))` 轻遮罩，无插画时退化为同款渐层；`.container`（22 px、`blur(2px)`）、`.header`（16 px、`blur(5px)`，26 px `#F6F7FF` 标题 + 12 px `#D5DAF2` 英文副标）、`.stats` 三格 `.stat`（14 px、`blur(7px)`，24 px `#FFE3F3` 数值 + 12 px `#DDE2F6` 标签）、`.section-title`（13 px `#D0C8F0`/`.16em`）、玻璃条目行（10 px、`1px solid rgba(184,179,251,.30)`、`blur(3px)`、粉紫胶囊 `blur(4px)`）、`.usage`（12 px、`blur(9px)`）与 `.footer`（16 px、46 px、`blur(5px)`，左侧 `OTONASHI · 音无`、右侧英文索引与 `n/m`）共用 `pluginkit.PosterGlassCSS`，`--grid-pad:12px` 保证标题、概览卡、列表、说明与页脚左右严格对齐。高度按 `389 + Σ(44 + 52×条数)` 估算（主菜单 `455 + 52×入口数`，当前 8 个入口为 871 px；空态固定 497），默认 5 组/17 条/1493 px；主菜单插画改用 `picture.DataURI()` 按原图比例直出，不再裁成 700×200 顶栏。不引用 `http(s)`、`url(file:)`、远程主题图片或 QQ 头像。群聊回复 `At + 图片`，私聊只发图片；多页时第一页 `At + 图片`，其余页只发图片，且所有页面先全部渲染成功才发送，避免半份菜单已发出后才降级。
- 帮助图缓存：`help_image_cache.go` 只缓存渲染后的 PNG（4 条/16 MiB/15 min，LRU+TTL），key 为 `SHA256(完整 HTML + width/height/dpr/wait_until/wait_selector)`。每次请求仍实时计算可见菜单与分页；菜单、账号/群可见性或渲染参数变化都会产生新 key 并重新渲染；命中时直接复用 PNG，不缓存回复、At 目标、账号或菜单。测试覆盖 key 区分、TTL、LRU、超大不入、相同菜单只渲染一次、删插件后菜单变化必须重新渲染。
- 渲染不可用、失败或 PNG 超 8 MiB 时发送与卡片同内容的可读文本（标题、分组、命令、限制说明），并附截断到 34 字的渲染提示；`plugins.settings["logier.help"].enabled` 默认 `true`，每事件重读，`false` 时静默 `sdk.Next`。
- 测试：60 种合法别名组合与 6 类反例、禁用/分层账号群开关/设置重载、运行快照与动态卸载、空目录、长条目截断、模板转义、文本降级、fake renderer 的图片/文本分支；默认目录私聊不出现鹿榜/今日CP/进退群、塔罗三条在群聊和私聊都出现，分页覆盖 24 条且每页不超过 6 组/17 行/1500 px；`#图片指令` 的“可见时拆两页且守上限”“默认构建隐藏”均有断言；另有图库文案变体断言，确保全局默认表不被改写。**2026-12-02 玻璃海报改造**：`help.go`/`help_hero.go` 由 825 px 三列原版主题改为 700 px 通透玻璃海报，共用 CSS 收敛到 `pluginkit.PosterGlassCSS` 并登记 `stability.go`；主菜单新增 `rconsole`/`memes.core`/`miao.profile`/`stats`/`webpage` 五个经 `HelpAvailability.Active` 判活的直达入口。`TestHelpCardGeometry` 改为校验 `.backdrop`/`.container`/`.header`/`.stat`/`.row`/`.usage`/`.footer`/`#ready`，断言 `documentElement.scrollHeight <= viewport+1`、页脚与容器底边不越界、左右 12 px 网格对齐、无水平溢出与文字裁切；`TestCaptureHelpRenderRequests`/`TestCaptureAccountHelpRenderRequests` 及 `scripts/Verify-CardRenders.ps1` 同步导出新请求。旧 batch10 的 640×1433 八图与 batch13 账号卡是历史版式证据，不能用于证明本轮 700 px 玻璃海报版式。
- 与原版差异：帮助卡已改为与 `memes` 同源的 700 px 通透玻璃海报，不再保留原版三列网格、`help-bg.jpg` 底纹与 8 px 实体白框；原始 `resources/help` 的图标 sprite 与角色图仍复用，角色图改为按原图比例直出。仍未迁移 `HelpTheme.js` 的 DIY/实例 `helpCfg`/`helpList` 主题切换，菜单从静态 20 条改为真实运行快照，并新增空态、长条目边界与安全文本降级。原版商业字体 HYWH-65W/NZBZ、真实 QQ 头像与参考版“和服樱花”插画未内嵌，分别以系统粗体+阴影、昵称首字/本地默认插画替代。详见源码对照 §12。
- 插件封面（ADR 0027）：主菜单 5 个直达入口与目录页 13 个 `PluginID` 条目共 18 个 ID，按 `PluginID` 解析 32 CSS px 封面。优先级为 `plugins.settings["logier.help"].plugin_covers` 的本地路径覆盖 > `assets/covers/<pluginID>.<png|jpg|jpeg|webp|svg>` 构建内嵌 > 原 `help-icon.png` 精灵图格子；阶段 Z 起 `plugin_covers` 已声明为控制面可编辑的 `list`，每项写 `pluginID=本地路径`，旧 YAML map 仍兼容并会在设置页读成同样的标签。三个 scope 入口继续用各自 `IconURI`，不参与。V1 不接受 `http(s)`/`file:` 等远程或 URL scheme；本地文件上限 512 KiB、单边 2048 px、250 ms 读取预算，失败只记 `pluginID` 与固定原因并回落，不阻塞消息。封面以完整 `data:` URI 进入 HTML，`helpImageKey` 因此自动随封面字节变化；无封面时模板仍输出原 `<span class="icon">` 与 `background-position`，行高、分页与卡片高度不变。目录只放 `README.md`，不新增任何图片素材；后续素材必须自绘、生成或已授权，禁止从 `yenai-plugin`（GPL-3.0）或 `mysy2/` 的 TRSS 插件复制。

### logier 卡片性能批次（2026-11-17）

- 先测量后优化：真实 `go-render` + 真实 Tabbit 1.21.21.0、`-allow-network=false`、n=10/并发 1、固定时钟/昵称/菜单/素材 fixture、每次运行临时目录内的真实 SQLite，基线 HEAD `a01b65e`；签到首图 1043.38 ms、重复签到 2066.67 ms、运势 883.78 ms、帮助 1855.54 ms、帮助翻页 3910.93 ms、同一帮助 HTML 重渲染 1708.00 ms。渲染占比均超过 98%，存储读写为 1 ms 量级。**2026-11-18 更正**：旧文本写的“内存 KVStore”不成立；`sign_repeat` 的 2066.67 ms 是每样本 2 个处理器之和，修正为只计 1 个处理器后约 0.55 s，详见 `docs/logier-performance-2026-11-17.md` §9。
- 第 1 轮 `43b91ff`：新增可配置插画 provider（本地素材/显式启用且校验通过的远程源/内置图），签到与运势接入；运势因此从 2.6 KB HTML/637 KB PNG 变为 56.5 KB HTML/852 KB PNG，属于产品要求的变化，不是性能回归。详见 `docs/logier-illustration-2026-11-17.md`。2026-11-18 策略收口：逐跳记录整条重定向路径、单 URL 池目标 3 张、1 分钟探测冷却、探测/退避活跃条目上限、`Close()` 等待补图退出；默认离线与本地/缓存优先顺序不变，见同文档 §10。
- 第 2 轮 `5685ad8`：所有 logier 卡片改用 `sdk.WaitDocumentStable`（`readyState=complete` → `document.fonts.ready` → 每个 `<img>.decode()` → CSS `background-image` 全部 load/error → 双 `requestAnimationFrame`）；七个固定模板用 `sync.OnceValue` 预解析；帮助 PNG 增加 4 条/16 MiB/15 min 的 LRU+TTL 缓存，key 含完整 HTML 与渲染参数；`rankOf` 改单次遍历计数，保持同分按更小 ID 在前的顺序。
- A/B 结果（同一机器、两个全新渲染器进程）：签到 -46.3%、重复签到 -46.3%（旧口径，两边同为 2 个处理器）、运势 -48.4%、帮助首次 -19.9%/分页首次 -22.1%、同一 HTML 重渲染 -26.7%；帮助缓存命中中位 20.37 ms（常规）/37.55 ms（两页），这是命中成本，不是单张完整卡片的成本。Go heap delta 从 46.89 MB 降到 23.76 MB，`total_alloc` 从 2.87 GB 降到 2.12 GB。
- 2026-11-18 同口径复测（`942ac53` vs 本轮修复，n=10/并发 1）：签到 553.98→557.57 ms、重复签到 550.88→552.12 ms、运势 522.35→511.95 ms、帮助命中 22.00→21.26 ms（p95 1451→1473 ms）、分页命中 37.64→38.13 ms（p95 3039→3042 ms）、同 HTML 重渲染 1242.72→1255.44 ms；六项修复无性能回退。四张旧签到卡 HTML 与 `942ac53` 逐字节相同，重渲染 PNG SHA-256 与 `round3/cards/` 完全一致。
- 2026-11-18 配图收口批次复测（`ba94bc5` vs 最终代码，同机/Tabbit/`go-render`/fixture，n=10、并发 1）：签到 545.24→549.56 ms、重复签到 539.55→532.57 ms、运势 510.83→511.34 ms、同 HTML 重渲染 1240.57→1221.00 ms；`help_normal` 纯命中 19.82→19.90 ms、`help_paginated` 36.92→39.44 ms（中位与 p95 方向相反，按小样本噪声读），新增 `help_first` 冷渲染 1392.57→1371.91 ms。插画本地假源冷取图中位 0.963→0.772 ms、warm 命中低于 1 µs、10 条命令/270 s 补图请求 1→3 且不同图片 1→3（单源轮换的预期收益）。`send_ms` 仍是 fake sender，真实上传未测。详见 `docs/logier-performance-2026-11-17.md` §10。
- 2026-11-18 帮助首次出图批次（`6c21203` vs 最终代码，同机/同一 Tabbit/`go-render`/fixture，n=10、并发 1）：阶段拆分显示 `screenshot` 915.92 ms、`document_stable` 52.51 ms，瓶颈是截图光栅与 PNG 编码，不是角色图解码。只改渲染器：请求 HTML ≥ 1 MiB 时用无损 `optimizeForSpeed` PNG，普通卡保持原编码；`help_first` 中位 1388.13→787.92 ms（−43.2%），p95 1411.86→812.77 ms。代价：帮助 PNG 2,398,945→3,179,684 B（+32.5%），缓存命中多约 1.2–6.5 ms；签到/运势 PNG 字节与耗时未变。12 页帮助/账号菜单与基线逐像素 0 差异，几何 7+5 页 PASS，菜单/分页/权限/文字降级均已验证；真实 QQ 上传未测。详见 `docs/logier-performance-2026-11-17.md` §11。
- 2026-11-19 签到/运势截图编码批次（基线 `b5fb74e`，同机/Tabbit/同一确定性 HTML/fake OneBot/DPR 2/两槽共享池，基线与候选交替各两轮）：截图阶段是单次回复主要开销（签到约占渲染执行 86–89%），模板约 1 ms、SQLite 与内置配图 <1 ms。只把快速无损 PNG 的 HTML 阈值从 1 MiB 降到 32 KiB：`#签到` 首签 588.7/587.6→297.2/284.7 ms、重复签到 558.9/586.5→293.4/261.6 ms，`#今日运势` 551.7/581.5→243.3/224.2 ms；帮助先发 +300 ms 混合负载中签到 −59.7%/−51.9%、运势 −52.6%/−51.9%，帮助页未回退。代价：签到 PNG 1,097,446→1,560,016 B（+42.2%）、运势 860,565→1,293,474 B（+50.3%），发送探针只多约 5–13 ms。6 组代表卡片解码像素 0 差异、尺寸不变；重复签到 10/10 样本状态不变，8 MiB 补拍与文字降级规则不变；真实 QQ 上传未测。数据与勘误见 `docs/sign-fortune-latency-2026-11-19.md`。
- 帮助首次仍是 1.44～1.46 s：3.11 MB HTML 内含 1.96 MB base64 角色图，模板预解析只省约 0.21 ms/512 次分配，主要成本在 Chromium 解析与图片解码；容量规划必须按首次成本，不能按缓存命中中位。
- 视觉：16 张签到/帮助 PNG 与本轮前 `style-20261117/cards` 的 SHA-256 逐字节相同（含长昵称、私聊、空菜单、长条目、两页上限、自定义指令、账号三态）；运势卡用旧 `network_idle` 与新 `document_stable` 各渲染同一 HTML，851527 B 逐字节相同。
- 完整数字、命令、证据路径与边界见 `docs/logier-performance-2026-11-17.md`。最终 Full 门禁在 `d3ad0c5` 干净工作区通过（四模块全部包 `ok`，exit 0，99.42 s；代码修复树 `5685ad8` 另有一份 99.26 s 的 Full 日志）；测量只覆盖签到/运势/帮助；`send_ms` 由 fake sender 记为 0，真实图片上传与 QQ 发送未计入。

### `plugins/logier`（`logier.welcome`）

- 事件：真实 OneBot `notice.group_increase`（不是 Node 的 `notice.group.increase`），priority 4999，只声明 `messages`、`storage`。普通 app 默认装配，`DisableBuiltinPlugins` 下隔离；`plugins.settings["logier.welcome"].enabled` 默认 `true`，走 `ConfigView` 分层，每事件重读、下一事件生效。
- 过滤：账号（`self_id`/`Runtime.AccountID`）、群、用户都必须为正；机器人自身入群（`user_id == self_id`）直接跳过；私聊消息、无关 notice、`group_increase` 但缺少群号/用户号的载荷都不当成群通知。
- 昵称：先取事件中 `sender.user_id` 与加入者一致的名称（`nickname` → `card`）；没有时调用 `GetGroupMemberInfo`，并再次校验返回的 `group_id`/`user_id`。查询失败、身份不一致或昵称为空都回退十进制数字 ID，绝不把别的成员名字写进欢迎语。
- 欢迎语：`assets/welcome.json` 从原版 `data/welcome.json` 逐字节复制（126 条、8444 字节，SHA-256 `C3A6731C...DFD59F`），`//go:embed` 随构建交付；随机源可注入，越界索引回退第 1 条；只替换第一条 `{0}`，保留原文本首尾空格。
- 冷却：KVStore 键 `welcome:<account>:<group>`，TTL 固定 30 秒；同一键的 Get→判→Set 由引用计数进程内锁保护，释放锁后才查询昵称并发送。并发同群只发一条，不同账号/群互不抑制。先成功写冷却再尝试发送，发送失败仍消耗本次冷却；存储不可用或读/写失败不发送并返回可诊断错误。**只保证单进程，不声称跨进程原子。**
- 回复：群内 `At(加入者) + 新人 QQ 头像图 + 文本`，与原版 `At+q1.qlogo.cn 头像+文本` 形态一致。头像走 `q1.qlogo.cn` 640px、失败回退 100px，单请求 5s 超时、2 MiB 上限、jpeg/png 解码校验后内联 base64 发送，不依赖协议端二次下载。头像获取失败时回退为 `At+文本`（Warn 日志，不阻塞欢迎、不影响冷却）；`plugins.settings["logier.welcome"].avatar_enabled=false` 可显式关闭头像（默认 `true`，关闭时完全跳过下载）。原版先写 Redis 30s CD、再取 `welcome.json`；Go 增加账号隔离、存储失败显式错误与并发锁。详见源码对照 §6.2。

### `plugins/logier`（`logier.exit`）

- 事件：真实 OneBot `notice.group_decrease`，priority 显式 4999（原版构造器未写 priority），只声明 `messages`，无 storage、无冷却。普通 app 默认装配；`plugins.settings["logier.exit"].enabled` 默认 `true`，分层重读。
- 过滤：账号/群/用户必须为正；机器人自身退群跳过；私聊消息、无关 notice、缺群号/用户号不处理。
- 文案：身份一致的 `card_old` → `nickname` → `card` 可用时 `${name}(${id}) 永久的离开了我们`，否则 `${id} 永久的离开了我们`。`card_old` 来自可选 notice `member` 扩展且 `member.user_id` 必须等于事件 `user_id`；标准最小 notice 没有名称时直接回退数字 ID。**不查询已退出的成员**，未知 `sub_type` 不编造主动退出/被踢原因。
- 回复：仅群文本，无 At、无 QQ 头像/图片/文件，不访问公网。与原版差异：原版回复 QQ 头像+文本；Go 按离线规范去掉头像，并把名称来源限制为身份一致的现有事件字段。详见源码对照 §6.2。

### `plugins/memes`（`memes.core`）

- 启动：`Start()` 只启动可选的本机 Python 生成器 supervisor（`OTONASHI_MEMES_EMBED_SERVER` 未开启时为零操作），不再同步请求 `GET {base}/keys`。可用性刷新改为 SDK 一次性任务 `memes.availability`（`Every: 0`），由插件管理器在所有插件 `Start` 成功后运行；任务从管理器 ctx 派生 3s 预算，成功时把 accept 索引过滤到 live 模板集，失败/超时/取消时只记 warn 并保留 768 条全量语料。网络完全不可达时 `Start()` 立即返回（单测中阻塞 `/keys` 的 fixture 实测低于 1µs），控制面与其他插件不再被该探测拖住。
- 停机：任务不创建插件自有 goroutine；管理器在 Stop 前取消 `run.ctx` 并等待任务退出，之后才调用插件 `Stop` 关闭 HTTP 连接池，因此不会出现探测在 `Stop` 之后继续跑。任务 panic 由 SDK `callTask` 隔离，不逃出插件边界。
- 监督与取消（2026-12-15 第四批）：`probeContext` 使用 `http.NewRequestWithContext`，`waitHealthyContext` 在 `ctx.Done` 或超时到达时立即中断在途探测与 400ms 等待；`memeProcess` 每次监督持有独立 `memeWatch`（`watchCtx`/`cancel`、`stopCh`、`doneCh`），上一代 `stop(ctx)` 超时遗留的监督必须在下一次 `start(ctx)` 中先取消并等待 `doneCh`（或随新 ctx 返回错误），绝不允许两个 `watch` 并行。`stop(ctx)` 返回 `ctx.Err()` 或 `memes supervisor stop timed out`，`plugin.Stop(ctx)` 先 `server.stop(ctx)`，无论是否出错都执行 `client.close()`，最后把错误返回给插件管理器。
- 语义与边界：`availableKeys` 失败仍保留全量语料（原 `TestStartKeepsCorpusWhenKeysUnavailable` 语义不变）；成功过滤仍按 live `/keys`（`TestStartFiltersUnavailableTemplates` 语义不变）；远程生成、匹配语料、卡片版式、配置键、`Descriptor.ID` 与 KV 前缀均未改。该任务只跑一次，不做周期重试；`OTONASHI_MEMES_EMBED_SERVER=0` 不影响可用性任务本身。
- 运维（`memes.core` 托管 Python 冷启动）：托管土块生成服务首次冷启动的 Python 导入可能超过 25 秒健康窗口（`memeProcessStartTimeout`），此时 `otonashi` 按设计以 `meme generator did not become healthy` 退出；该失败不代表任何数据损坏。处置流程：保留首次失败日志（`logs/otonashi-*.err.log` / `logs/go-render-*.err.log`）→ 对残留的本仓 `go-render` 执行优雅停止（`taskkill.exe /PID <go-render PID>`，不带 `/F`，先等进程与端口释放）→ 重新执行 `scripts/start-otonashi.ps1 -Background -SkipBuild -StatusAddr 127.0.0.1:6061` 启动。健康窗口值不因此放宽、启动脚本不做预热、冲突检测仍只报 PID 不强杀无关进程（与 ADR 0028 一致）；每轮上线报告如实记录首次 / 重试启动情况。
- 测试：`TestStartDoesNotProbeAvailability` 用阻塞 `/keys` 证明 `Start` 不触网；`TestRegisterRegistersAvailabilityTask` 锁定 task ID/`Every`；`TestAvailabilityTaskStopsOnContextCancel` 证明任务按 ctx 退出；过滤/失败保留测试显式执行同一 task 入口。`-race` 覆盖见门禁记录。

### `plugins/miao/profile`（`miao.profile`）

- 范围：把本机 `miao-plugin@2.3.3` 的角色面板纵向切片重写为 Go 插件，priority 39，Events `message`，声明 `messages`/`render`/`storage`；普通 app 默认装配，`OTONASHI_MIAO_RESOURCE_ROOT` 未设置时插件保持休眠，处理器直接退让，不产生网络或磁盘行为。数据兼容与原生界面契约见 `docs/adr/0016-miao-plugin-compatibility-rendering.md`；`#伤害` 的词条收益矩阵、默认项高亮、`type:"text"` 行与可选 `liangshi-calc` 纯 Go 兼容见 `docs/adr/0020-miao-damage-matrix-and-liangshi-calc.md` 与 `docs/adr/0021-liangshi-gs-calc-basic-compatibility.md`；`#伤害` 多方案切换条与文本兜底见 `docs/adr/0022-sr-damage-plan-switch.md`；同角色模拟换配装（`换`/`变`/`改`，含换武器/光锥、套装、命座/星魂、天赋/行迹、等级与星铁满行迹）与缓存隔离见 `docs/adr/0023-miao-profile-change-outfit.md`；星铁 `liangshi-sr` 全量 `calc_basic.js` 兼容与开拓者命途映射见 `docs/adr/0024-liangshi-sr-calc-basic-and-trailblazer-mapping.md`。
- 已迁移（原神 `gs` / 星铁 `sr`）：`#<角色>面板`（`详细`/`详情`/`面版` 同义）、`#<角色>伤害[序号]`、`*<角色>伤害`、`#<角色>圣遗物` / `#<角色>遗器`、`#面板列表`/`#角色面板列表`（含 `星铁`/`原神` 前缀与显式 UID）、`#更新面板`（`全部面板更新`/`更新全部面板`/`获取游戏角色详情`/`面板更新`）、`#绑定[UID]`/`#星铁绑定[UID]`、`#uid`/`#uid<序号>`/`*uid`、`#删除uid<序号>`/`#星铁删除uid<序号>`、`#解绑`（`取消绑定`/`解除绑定`/`删除绑定`），以及 `#面板帮助` / `#面板菜单` / `#miao帮助` / `#miao菜单`。
- 角色目录与缺省 UID：并发安全的懒加载目录统一合并 `meta-gs` / `meta-sr` 的 `data.json`、标准名、`abbr` 与 `alias.js` 逗号别名，支持 ID、去空白和小写归一化，标准名优先；指定游戏（含 `*` 星铁前缀）先查目标游戏再回退另一款，未指定按 GS→SR。处理器先把 canonical 名称和实际游戏写回请求，再读绑定与生成缓存键，因此 `#雷神面板` 与 `#雷电将军面板` 共用缓存。未命中角色的宽泛匹配静默 `sdk.Next`，直接调用公开 Provider 仍返回 `unknown character`；已知角色公开源拉取失败或未上橱窗时回复简短提示。`#<角色>面板` 不写 UID 时读当前账号+用户的该游戏绑定主 UID；未绑定回复 `请先发送【#绑定+你的UID】来绑定查询目标` 并以 `sdk.Stop` 结束。绑定存 `profile-bind:v1:<account>:<user>:<game>`，`SetNX`/`CompareAndSwap` 更新，兼容旧的单值 UID 格式。2026-12-15 可靠性修复：多 UID 删除按 UID 值重定位当前选中项（删非当前项不漂移、删当前项归零落到首项）；`#uid<n>`/`#删除uid<n>` 在 CAS 回调内按快照锁定的目标 UID 查最新下标，目标并发消失时回复 `该 UID 绑定已变更，请先发送 #uid 查看最新列表。` 且不写盘；已存在但空白、`null`、非法 JSON、形状不符或含非法 UID 项的绑定记录统一返回脱敏 `errCorruptBinding`，写路径绝不 `SetNX`/`CompareAndSwap` 覆盖原字节（缺失键仍走空初始状态）。
- 缓存：单角色卡片缓存 `profile:v1:<世代>:<sha256(game,uid,name,mode,damageIndex,liangshi)>`，**不含账号/群/用户**，同一 UID 的只读卡片跨群共享；TTL 默认 10 分钟。`profile`、`dmg`、`artis` 由 `mode` 分开缓存，共用 `#更新面板` 成功后的 `profile-gen:v1:<game>:<uid>` 世代失效（`SetNX`/`CompareAndSwap` 自增）。原始上游 JSON 另存 `profile-raw:v1:<世代>:<game>:<uid>`（`MPR1` 头，source/game/raw，单份 ≤8 MiB，TTL 同派生缓存），同一 UID 的跨角色、`profile`/`dmg`/`artis` 共用一次上游请求；`#更新面板` 在新世代写入刚拿到的 raw，紧随其后的查询不再访问外网。同 key 的并发加载由进程内 in-flight 合并（raw 与派生各一组），leader 的上游调用与自身请求取消解耦（60s 上限），等待者不会被别人的取消拖失败。
- 成品图片缓存：详情/列表/UID 使用 `pluginkit.CardPNGCache` 保存最终发送字节（JPEG 或 PNG），预算 24 条 / 48 MiB / 10 分钟，`Stop()` 清空。详情键覆盖模板版本、世代、game、uid、name、mode、damageIndex、liangshi 开关，在数据加载前检查；列表键覆盖世代、game、uid、实际角色字段（ID/Face/Name/Abbr/Star/Level/Cons/IsNew/排序）与 `heroURI`；UID 键覆盖两组绑定、Main 标记、每个条目的 Name/Level/Face 与 `heroURI`。共享看板娘按 `(accountID, groupID)` 30 分钟钉住，缓存命中仍写 `StoreCardOrigin`，`#查看原图` 不因跳过 Chromium 而丢失。模板或发送编码变化必须递增 `profileCardVersion`。
- 数据层：公开 API（MiniGG/Enka、Mihomo/EnkaHSR）先校验 UID/游戏再选源，单源响应 ≤8 MiB、9 秒请求预算，同游戏两源串行合计 ≤11 秒（为 30 秒分发超时留出计算与渲染余量），请求统一携带 `Miao-Plugin/3.1` UA。GS 按 UID 前缀选 `mgg`/`enka` 首源，另一家为备用；SR 首源 `homo`、备用 `enkaHSR`；429/5xx/超时/可重试网络错误使该源冷却 45 秒，所有候选都在冷却时快速失败。显式 `PublicProviderOptions.Source` 只保留单源，不漂移。schema 转换、面板数值、圣遗物评分与 `dmg/` 伤害计算全在 Go 内完成，继续受 GS/SR 黄金测试和离线数据对照守护，不因界面改版改变结果。
- `liangshi-calc` 可选兼容：Go 源码默认关闭；`OTONASHI_MIAO_LIANGSHI_CALC=1` 或 `Options.LiangshiCalc` 开启后，仅 `mode == "dmg"` 优先加载 `plugins/liangshi-calc/damage/liangshi-<game>/<name>/calc_complete.js`，其次 `calc_basic.js`，失败静默回落原生 `meta-<game>/character/<name>/calc.js`；`mode == "profile"` 保持轻量 `calc.js`。本机 `scripts/start-otonashi.ps1` 在检测到 `resourceRoot/plugins/liangshi-calc/package.json` 且调用方未显式设置该环境变量时自动注入 `1`（显式 `0`/`false` 优先），二进制本身的默认值不变。加载器是纯 Go `jsmini`，按 ADR 0021 支持原神 `calc_basic.js` 与 `damage/liangshi-gs/index.js` 依赖的语法子集（`function` 声明提升、`?.`/`??`/`try..catch..finally`/`for..in`/`switch`/`typeof`/展开运算/RE2 正则/`Object.assign`、`Array.{some,every,sort}`、数组命名属性、`Math.random`、`Format.number` 与 `artis` 矩阵透传），将相对 `components/{index,LSconfig,jsRecord}.js` 虚拟化为同源只读视图，`node:path`/`node:fs` 经严格路径与符号链接边界限制在 `plugins/liangshi-calc`（可写 ≤2 MiB 单次求值内存覆盖层、零落盘）和 `plugins/miao-plugin`（只读）内，拒绝其余 `node:*`、越界访问与子进程；脚本与文件缓存上限扩展到 `512` 项（保留 `24 MiB` 与 `Stop()` 清空），只存不可变 `*jsmini.Program`，每次求值独立作用域。ADR 0024 进一步接入星铁 `liangshi-sr` 全部 65 个 `calc_basic.js`：`星·存护`/`穹·存护`、`星·毁灭`/`穹·毁灭`、`星·同谐`/`穹·同谐` 6 个 canonical 名分别映射到 `开拓者存护`/`开拓者毁灭`/`开拓者同谐` 规则目录，`meta-sr` 数据仍按 canonical 名读取；62 个同名角色目录直接匹配，`meta-sr` 中 47 个无上游规则的角色保留原生 `calc.js` 回落。
- 原生玻璃卡：`profile-detail`、`profile-list`、`uid-list`、`artis` 与 `#面板帮助` 使用强类型视图 + `sdk.HTMLTemplate` 和音无通透玻璃海报，不再使用 art-template、TRSS 旧字体/旧皮或 `Created By TRSS-Yunzai ...` 页脚。统一 760px 宽、DPR 2、透明圆角外衬、`document_stable` + `#ready`、PNG、20s 渲染预算；高度按属性、词条、角色和空状态行数推导，使用说明与页脚保持 14px 间距，页脚为 `OTONASHI · 音无`。`#伤害` 详情额外渲染「圣遗物词条收益」矩阵（N×N、对角 `-`、正负红绿、`val` 与 `dmg/avg` 双数值）并把 `dmgCfg.userIdx` 作为默认高亮（0-based，用数值存在性判断，`0` 不按 JS falsy 回落；显式 `#角色伤害N` 优先）；文本/固定值行只显示标题与值，不套「暴击/期望」；多方案规则（方案数 >1）在伤害列表与词条矩阵之间额外渲染单行「方案切换」条：序号胶囊（当前方案高亮、文本方案虚线、最多 8 个并用 `+N` 表示溢出）+ 当前方案标题 + 与上游前缀一致的切换命令（星铁 `*<角色>伤害N`，原神 `#<角色>伤害N`），文本兜底同步输出「【方案切换】」（ADR 0022）；`#伤害` 行使用紧凑行高（Chromium 实测普通行 33 px、文本行 28 px、间隙 3 px，5 行矩阵 273 px，说明区按 108 半角单位换行；`#面板` 仍为 46 px/6 px 与 106 单位）。列表、UID 与帮助卡经 `Options.BackgroundImageWithOrigin` 接入共享看板娘，无图时回落渐层；发送成功后保留通用 `#查看原图` 回执。2026-12-03 起 `#面板帮助` 的底图按 `(账号, 群)` 在 30 分钟固定槽位内钉住，成品 PNG 以 `CardPNGKey("miao.profile.help", version, heroURI)` 缓存 30 分钟（4 条 / 16 MiB）；命中缓存仍写 `StoreCardOrigin`，模板改版必须递增版本常量。
- 发送编码：渲染仍保持 ADR 0016 的透明 PNG 输出；详情/列表/UID 在发送前把透明像素合成到深靛底 `#101828`，以 JPEG q90 编码，超过 512 KiB 时按 2 的步长降到 q86，JPEG 仅在小于原 PNG 时替换；`mode == "dmg"` 的 59 行级长卡上限为 2 MiB（实测胡桃 1400×6870、q90 1,458,901 B），避免为过 1 MiB 而把密集文字压糊；`#面板帮助` 继续发送透明 PNG。Phase 0 实测典型卡从 2.43–3.49 MB 降到 372–471 KB（列表 164–314 KB），保留 2x 文字清晰度；透明圆角外衬会变成深色矩形，这是已记录的代价。
- 素材与体积：只读 `plugins/miao-plugin/resources` 下当前卡片所需立绘/头像/武器/装备图标，规范化与符号链接解析后限制在资源根内，只接受 `.webp`/`.png`；单文件 ≤2 MiB，进程内 64 项 / 24 MiB / 30 分钟 LRU 缓存在 `Stop()` 清空。最长边超过 1400 px 的 PNG/WebP 在本地按 Catmull-Rom 等比缩放并以 PNG 重编码，保留 alpha，且只有重编码更小才采用。每份 HTML 必须低于 go-render 默认 4 MiB、PNG 低于 8 MiB，不再依赖旧版 32 MiB 请求或临时 `file://` 文档来规避 413。
- 本地 IO 与诊断：`dmg` 的 `data.json`/`calc.js`/武器/圣遗物 JSON，以及列表渲染读取的 `meta-*` 角色数据、`alias.js` 和 `face-q.webp` 存在性检查进入有界进程内缓存；`Stop()` 同时清空 profile 与 dmg 缓存。`detail`/`list`/`refresh` 各输出一条脱敏 INFO 计时日志，字段为 `game`、`mode`、`source`、`raw_cache_hit`、`img_cache_hit`、`fetch_ms`、`calc_ms`、`render_ms`、`send_ms`、`card_bytes`、`card_fmt`、`total_ms`、`ok`，不含 UID 原文、玩家名、账号信息、Token 或本地路径。
- 降级与启动：渲染不可用、失败、超时或图片超限时回复携带 UID、角色、核心属性、评分和伤害等真实数值的可读文本，而非空泛“图片暂时不可用”。`Start()` 只校验 `meta-gs` / `meta-sr` 角色元数据，不要求 `temp/html`、旧布局或旧面板模板。`OTONASHI_MIAO_RESOURCE_ROOT=<TRSS-Yunzai 根>` 即可启用；ADR 0017 的 `file://` 基础能力仍保留，但原生 miao 卡片不使用它。
- 未迁移差异（**不要当成已兼容**）：`rank-dmg`/`rank-mark`（最强/最高分与群排名）、换配装/换面板（`换`/`变`/`改` 分支；仅同角色同 UID 的武器/光锥、套装、命座/星魂、天赋/行迹、等级与星铁满行迹已由 ADR 0023 迁移，其余子项仍未迁移）、Cookie/米游社（mys）账号绑定与 `#登录`、OneBot 按钮段（上游 `Button` 行的卡片/面板/排行等快捷按钮）、自定义立绘上传，以及原插件的定时任务。命中仍未迁移的模式时规则**主动跳过**（不接管、不回复），留给后续切片或其他插件；ADR 0023 已迁移子集命中未迁移项时返回明确文本并 `Stop`，不会误当角色名查询。
- 仲裁与安全：除 `#查看原图` 外，所有 `miao.profile` 规则入口先看 `sdk.CommandArbiter.ClaimsHigherPriority`，已有更高优先级规则时直接 `sdk.Next` 退让，不会吞掉别的插件命令；换配装入口遵循同一仲裁，未迁移子项在查 provider 前直接返回文本；`#查看原图` 交由共享实现按事件防重、逐插件查回执并由最后一个启用插件兜底。规则只从事件纯文本解析，不接受外部 URL、路径或脚本，渲染请求零外链并受 HTML/图片预算与外网隔离约束。
- 测试：离线覆盖规则解析、绑定增删切换、缺省 UID、跨群缓存与刷新失效、UID 并发回复隔离、`ClaimsHigherPriority` 退让、强类型视图、XSS、素材边界、文本降级和精确高度模型；`MIAO_LIVE_EVIDENCE` + `MIAO_TRSS_ROOT` + `MIAO_NATIVE_GLASS_REQUESTS` 可导出 13 张真实/合成验收卡（含 `sr-damage` 多方案切换条卡），go-render 的 `TestMiaoNativeGlassGeometry` 在真实 Chromium 断言视口、页脚、零横向溢出、零文字裁切/重叠与无异常空白。ADR 0020/0021 另加 `MIAO_LIANGSHI_CAPTURE` / `MIAO_LIANGSHI_CARDS` 与 liangshi 合成/真实测试：默认高亮、显式序号覆盖、矩阵正负与对角、文本行、`jsmini` 新增语法与内建 API、`#liangshi` 别名与相对 `components/*` 虚拟化、只读内存覆盖、路径/符号链接逃逸拒绝、Program 缓存并发隔离；零下标修复由 dmg 的 `userIdx=0`/`defDmgIdx=0` 单测、profile 的 `#1` 高亮渲染测试及 `goldenZeroUserIdxSlugs` 显式矩阵覆盖，其余 golden 字段仍严格对比。真实 `胡桃` / `流萤` 与典型 `calc_basic.js` 实证样本（`甘雨`/`雷电将军`/`夜兰`/`纳西妲`）由 `MIAO_LIVE_EVIDENCE` + `MIAO_LIVE_RESOURCE_ROOT` 驱动；`TestLiveLiangshiAllGSCharactersLoadWithoutFallback` 另遍历 `damage/liangshi-gs/` 全量 112 项（105 个常规角色 + 6 个元素旅行者共 111 个规范目标无回落加载与全量 `Calculate`，以及 `旅行者/null` 校验；单 `dmg` 包含实算约 `~10–11s`）。2026-12-03 几何复测：胡桃 `3435/3435`、流萤 `1736/1736`（`scrollHeight == clientHeight`），页面 `1400×6870` / `1400×3472` PNG，JPEG `1,458,901` / `759,930` B；证据在 `verification-logs/miao-liangshi-20261203/cards-geofix/`。`TestLiveLiangshiAllSRCharactersLoadWithoutFallback` 遍历 `damage/liangshi-sr/` 全部 65 个 `calc_basic.js` 目标，含 3 个开拓者规则目录及 `星·`/`穹·` 双前缀；`TestLiveLiangshiSRCalcBasicRealEvidence` 对有规则的真实 SR 证据样本（当前 9 角色 × 2 来源）实算并断言 `profile` 不变，无规则的 meta-only 样本明确跳过。ADR 0023 另加换配装解析（`换`/`变`/`改`、UID 前后缀、未迁移子项）、普通/换装卡键隔离与并发、GS 武器/等级/命座/天赋实算、SR 套装/光锥/行迹应用及渲染失败文本兜底。

### `plugins/deer`（`deer.core`）

- 本轮范围：个人月历（`鹿`/`🦌`、`补鹿N`/`补🦌N`、`戒鹿N`/`戒🦌N`、`看鹿`/`看🦌`）、当前群月榜（`鹿榜`/`🦌榜`/`戒鹿榜`/`戒🦌榜`）、持久好友管理（`添加鹿友`/`添加🦌友`、`绝交鹿友`/`绝交🦌友`、`我的鹿友`/`我的🦌友`）与帮鹿（`帮鹿`/`帮🦌`）。旧 Redis 数据迁移与真实账号接入仍不在范围。
- 规则：`^(?:🦌|鹿)$`、`^补(?:🦌|鹿)([0-9]+)$`、`^戒(?:🦌|鹿)([0-9]*)$`、`^看(?:🦌|鹿)$`、`^(?:🦌|鹿|戒🦌|戒鹿)榜$`、`^帮(?:🦌|鹿)(.*)$`、`^添加(?:🦌|鹿)友(.*)$`、`^绝交(?:🦌|鹿)友(.*)$`、`^我的(?:🦌|鹿)友$`。Priority 36，Events `message`，声明 `messages`/`storage`/`render`；普通 app 默认装配，`DisableBuiltinPlugins` 下仍隔离全部业务插件。
- 存储：月记录 `deer:month:<accountID>:<YYYY-MM>`，值为 `{"version":1,"month":"YYYY-MM","users":{"<uid>":{"days":{"<day>":<count>}}}}`；好友记录 `deer:friends:<accountID>:<ownerID>`，值为 `{"version":1,"owner":<id>,"trusted":[<ids>]}`，只保存规范正 ID、升序，不保存昵称。状态按机器人账号隔离，同账号同用户跨群与私聊共享；`YYYY-MM` 覆盖跨年。缺失、损坏与存储失败严格区分；损坏记录返回错误并**拒绝覆盖**。
- 状态语义：`鹿` 同日累计；`补鹿N` 仅 1..今天，空/零置 1、已有正次数保持不变；`戒鹿` 当天减一最低 0，`戒鹿N` 当天减一、过去清零；日期 0、未来、解析失败、单日溢出或月合计溢出均提示且不写；查看、榜单与好友列表只读；`戒鹿` 在空状态会持久化一条零记录（对应“有月记录且合计零可入榜”）。
- 好友：A 添加 B 表示 **B 可帮 A**（不是 A 可帮 B）；文案固定写明授权方向。每个 owner 独立键，添加/绝交只改发送者自己的列表；重复操作幂等且不重复写；精确 `int64` 集合，不使用字符串子串；损坏、缺失、Get/Set 失败分别处理。添加/绝交保存成功后昵称查询或渲染失败，仍保留“已成功”的事实。
- 帮鹿：只有目标明确授权当前发送者，才给目标当天 `+1`；每条有效命令一次；未授权不创建月记录、不写授权、不调用渲染；群聊目标必须属于当前群，查询失败/不存在不计数；私聊用明确目标与同样授权规则，不查询群成员，名称可回退 ID。源码没有每日帮助额度，Go 不新增额度；更新同一份单键月记录，月历与榜单立即一致。
- 目标解析：好友命令与帮鹿统一为“明确 At > 引用消息发送者 > 命令尾部数字 ID”。引用使用公开 SDK `ReplyTargetMessageID` + `Query.GetMessage`，支持 SnowLuma 的非零有符号 ID，并校验返回 `UserID`/`Sender` 与会话一致；高优先级目标无效或查询失败时明确拒绝，不回退低优先级。At 精确解析字符串/整数/JSON 数字，拒绝小数、NaN/Inf、溢出、非正数、未知类型、AtAll 与多目标。
- 并发：月记录完整读—判—改—写由可回收月份键锁保护；好友添加/绝交持 owner 好友键锁。帮鹿唯一双锁顺序为 **好友键锁 → 月份键锁**，授权读取在好友锁内，保存完成后昵称查询、渲染、发送在锁外；绝交只持好友锁，无反向路径。撤销在帮鹿持好友锁期间等待；撤销完成后才检查授权的帮鹿拒绝；撤销前已完成检查与保存的帮助成功。只承诺单进程同步。
- 计数与卡片：`int64`，赋值前检查单日与月合计 `MaxInt64`，拒绝溢出；展示端 `>99` 显示 `x99+`，真实值不截断。月历、名册与榜单统一为 700 CSS px、DPR 2、透明圆角外衬、轻玻璃和 `OTONASHI · 音无` 页脚，保留 7 列、今日/记录高亮、单次 `✓` 与多次计数、前三名奖牌、前 20 行与长名截断；月历三项统计为通透玻璃块，说明/汇总到页脚均保持 14px。榜单按 47px/行、名册按 45px/行的高度模型覆盖真实行高与间距，不裁切底部。文本降级仍包含月份、用户、状态、合计、非零日期/榜单区间/好友范围。
- 看板娘与原图：`deer.Options.BackgroundImageWithOrigin` 由 `internal/app` 的通用插件装配注入共享 `illustration`（`Kind: deer.core`），无回调、空图或取图失败时保留深靛紫渐变，不阻塞主流程。月历、名册、榜单发送成功后写入 `pluginkit.StoreCardOrigin`，`deer.core.origin` 直接走 `pluginkit.HandleCardOriginCommand`，与 logier、memes、miao、rconsole 等共七条原图规则共享事件防重；默认装配回归同时覆盖内联看板娘和负数回执取回原图。
- 查看与榜单：`看鹿` 查看自己；群聊明确 At 时用 `GetGroupMemberInfo`，失败再用 `GroupMemberList` 区分“成员不在本群”与“查询失败”；多目标、AtAll、非法 At、私聊 At 均有确定提示。榜单只读当前账号、当前月、当前群成员中已有月记录的用户；普通榜降序、戒鹿榜升序、同数 ID 升序；完整排序后取前 20，并注明总人数/区间；零合计可入榜，完全无记录成员不凭空创建。
- 与原版差异：补签不把已有多次覆盖为 1；非法日期改为明确提示；月份用 `YYYY-MM`；同分按用户 ID 确定性排序；榜单只展示前 20；好友授权改为精确集合并修复 `String(...).includes` 子串误授权；好友列表增加群查询失败区分、私聊全部 ID 与 20 人截断；帮鹿增加群成员校验与好友锁→月份锁语义；原版无每日额度，Go 也不设。详见 `docs/deer-source-comparison-2026-11-16.md`。
- 测试：状态表/边界/18 类损坏月记录/读写失败/锁回收、跨群与私聊共享、账号隔离、跨月跨年、单时钟快照、重复补签不减、月合计与单日溢出、At 精确解析、好友授权方向/账号隔离/跨群跨月/目标优先级/重复幂等/只读/并发/失败恢复、帮鹿精确防子串/群成员/双锁撤销竞争/20 并发/无额度、fake OneBot WS 全链路及超 8 MiB 文本降级；真实渲染请求由 `deer_render_smoke_test.go` 从实际处理器导出 12 例。

### 真实浏览器卡片（deer，2026-12-02 玻璃重构）

- `TestCaptureDeerRenderRequests` 继续严格导出 12 例真实处理器请求，包含有记录插画月历、真实零次数空月历、普通/闰年/四周/六周月历、长名月历、正倒排行榜、20 人以上排行榜与名册、帮鹿月历。全部请求为 700 CSS px、DPR 2、`document_stable`、`#ready`、`OmitBackground=true`，不访问公网。
- 真实 Chrome 渲染 12/12 通过，透明边缘与 8 MiB 上限均通过；`TestDeerCardGeometry` 对七列、今日格、三项统计、✓/多次标签、前三名奖牌、长名不重叠、说明/汇总到页脚 14px、无横向溢出与底部裁切逐项断言。最终图片证据与 `deer-geometry.json` 均归档在 `verification-logs/ui-glass-20261202-231002/`。
- 早期 2026-11-16 的 12 卡 Edge 证据属于旧白底版式，不能替代本轮玻璃重构验收；本节之后的 2026-11 历史记录仅用于行为对照。

### 原版对照与边界（deer）

- 已只读核对 `apps/core.js`（物理 251 行，`helpLu` 209–251）、`apps/leaderboard.js`（物理 79 行）、`apps/friends.js`（物理 189 行，`add` 74–119、`del` 121–166、`my` 168–188）、`utils/core.js`、`utils/redis-util.js`、`utils/common.js`、`constants/core.js`、`model/leaderboard.js` 与 `leaderboard.html`。逐项结果见 `docs/deer-source-comparison-2026-11-16.md`，迁移状态与证据分级见 `docs/deer-migration-inventory-2026-11-16.md`。
- 一致：五个个人/帮助命令正则、四个好友命令正则、周一为首列、当天减一最低 0、过去日期清零、查看自己/明确 At、群成员过滤、普通榜降序与戒鹿榜升序、A 添加 B 表示 B 可帮 A。
- Go 增强/修复：`YYYY-MM` 账号隔离键、补签不减少已有次数、无效日期明确提示、At 精确解析、单日/月合计溢出前置拒绝、同分 ID 升序、榜单前 20、损坏记录不覆盖、按键锁并发、零记录可入榜、好友精确授权与 owner 独立键、群查询失败不等于没有好友、私聊 ID 回退、帮鹿群成员校验、好友锁→月份锁、离线内联卡片。
- 未迁移：旧 Redis `Yz:deer_pipe:core:sign` 与 `Yz:deer_pipe:core:friends` 的数据迁移；原版 PNG/MiSans 字体与 Puppeteer 流程；添加/绝交后立即附图的交互（Go 为文本确认 + 独立列表卡）。字体 8,073,152 B **小于 8 MiB**，继续不引入的理由是体积仍大且系统字体已满足离线契约。
- 证据边界：原版仅静态源码只读核对；fake OneBot WS 使用合成账号；真实 Edge 只证明卡片渲染；29 次脱敏聚合只用于排序。**不能宣布整个 deer、logier 或 B2 已完成。**

### 原版源码对照与旧数据边界

已只读核对仓内 `Jrys.js`、`Sign.js`、`marry.js`、`SuanGua.js`、`EmojiHub.js`、`help.js` 与 `Help/` 主题、`welcome.js`、`exit.js` 及 `data/welcome.json`（含 `utils/getdate.js`、`suangua.json`、`EmojiReg.json`、`EmojiIndex.json`），逐项记录见 `docs/logier-source-comparison-2026-11-16.md`。五个业务插件的命令正则一致，但完整行为并不对等：原版无历史记录首次悔签会消耗当日额度，Go 版首签不消耗；原版签到同分共享名次，Go 版按用户 ID 破同分；原版今日老婆在检查日期前总是先查群成员，Go 版同日复用不查；原版硬编码排除账号 `2854196310` 未带入；原版远程头像/字体与 Puppeteer 卡片改为离线 HTML + 文本降级。算卦方面，原版无历史首次悔卦先占位再重抽（2 次随机），Go 只抽 1 次但最终消耗额度；原版实际只截随机装饰图，Go 发完整卦文卡片；原版悔卦命令漏剥前缀，Go 剥离四种前缀；JS `$` 可匹配末尾换行而 Go 不匹配。表情包仓库方面，原版远程 `BASE_URL`/本地 resources 未接入，Go 默认只发“素材暂不可用”；原版 custom 概率可绕过黑名单，Go 先查黑名单。帮助菜单方面，原版静态 20 条与 DIY/主题资源未迁移，Go 只列当前运行且启用的切片。进退群方面，原版欢迎语带 `q1.qlogo.cn` 头像、Redis 30s CD 无账号维度；Go 内嵌 126 条欢迎语、At+文本、账号/群 30s KVStore 冷却、无头像；退群原版带头像和 `member` 名称，Go 仅身份一致的现有名称+纯文本、不查询已退成员。原版 Redis 键与当前 SDK 命名空间、JSON 字段及账号维度不同，当前没有旧数据迁移。累计天数、账号隔离、私聊跳过群榜、离线寄语、安全模板与文本降级属于既有 Go 规范，不因对照而撤销；是否迁移旧数据及是否调整未决兼容差异需要另行决策。16 个尚未迁移的 logier app 及观测口径见 `docs/logier-migration-inventory-2026-11-16.md`。

### 真实浏览器卡片与发送上限验证（2026-11-16，旧版式）

> 本节及 Batch 3/7/8/9/10 的 640/1433 帮助尺寸是 **2026-11-17 原版样式重做前** 的历史证据。`verification-logs/style-20261117/` 的 825/1278 版式截图同样属于历史证据；当前帮助菜单为 2026-12-16 升级后的 760 px 清亮冰晶玻璃海报（原 2026-12-02 为 700 px 通透玻璃海报）（1493/1145/871/641/537/497 px 代表高度），不能把本节或 style-20261117 的旧图当作本轮版式通过依据。

- `TestCaptureLogierRenderRequests` 从实际插件处理器导出普通运势、长昵称运势、重复签到、长寄语签到、今日老婆首次、同日重复和长新娘名七份原始 HTML；`go-render/internal/renderer` 的 `TestChromedpSmoke` 使用本机 Edge `157.0.4341.46` 和真实 `go-render` 渲染，未开放页面公网访问。
- 输出目录：`bench/env/results/logier-cards-20261116-marry-rerun/`。运势 CSS 480×700、缩放 2，PNG 为 960×1400；签到 CSS 480×620、缩放 2，PNG 为 960×1240（旧版式；2026-11-17 已改为 800×720/780）；今日老婆 CSS 480×640、缩放 2，PNG 为 960×1280。七张 PNG 均小于 8 MiB。已逐张目视检查中文字体、长昵称/长寄语/长新娘名换行、重复签到与同日复用文案、底部边框和页脚；最终版本无内容横向溢出或底部裁切。
- 冒烟同时修复了签到模板缺少 `#ready` 等待节点的问题；长寄语最初挤出页脚，后改为紧凑排版并重新生成确认。截图和请求 JSON 属于本机证据，不作为 fake WS 或真实账号证据。首次七例运行中 `marry-repeat` 单例耗时 28.4s、总耗时 38.41s；原样重跑为 0.96s、总耗时 13.35s，未改动任何检查项，按一次浏览器瞬时停顿记录。
- `jrys_e2e_test.go`、`sign_e2e_test.go` 与 `marry_e2e_test.go` 另用 **可完整解码的 2048×2048、超过 8 MiB 且低于 32 MiB 响应上限的 PNG**，经过真实渲染 HTTP 客户端、应用桥接、SDK 门面和插件回复，确认 fake OneBot WS 收到的是包含“渲染图片超过 8 MiB，已改为文字结果”的完整文本而非图片。`marry_e2e_test.go` 同时验证同日第二次命令不再发出 `get_group_member_list`。该用例是 fake WS 证据，不是浏览器或真实 QQ 证据。
- **2026-11-16 B2 收口扩展到十张**：导出入口新增 `suangua-first`、`suangua-exhausted`、`suangua-long-all`，`TestChromedpSmoke` 的期望数改为 10。使用真实 Edge `[program-files] (x86)\Microsoft\EdgeCore\157.0.4341.46\msedge.exe` 渲染，输出目录 `[workspace]\音无\verification-logs\logier-cards-20261116-171218`。七张既有卡片与基线 `logier-cards-20261116-153929` **逐字节相同**（656507/707992/586509/698125/698931/699962/720023 字节），证明模板未被本轮意外改动。三张算卦卡片为 560×900 CSS、2x、PNG 1120×1800：`suangua-first` 885486 字节、`suangua-exhausted` 907954 字节、`suangua-long-all` 991194 字节，均小于 8 MiB。长昵称/长问题最初与右上“卦”印章轻微重叠，给 `.requester` 与 `.question` 增加 `padding-right:84px` 后重导出并重渲染；最终十张全部 PASS（10.9s），目视确认中文、卦爻换行、正文、页脚、边框与无底部裁切。十份 HTML 均无 `http://`/`https://`/`src=`/`href=`/`@import`/`url(` 外部引用。
- 同批复跑浏览器出站回归：`TestChromedpEgressRealBrowser` 在 `AllowNetwork=false` 时 HTTP 0、WebSocket 握手 0；`true` 时 HTTP 1、WS 2；`TestChromedpInlineCardStillRenders` 4110 字节、320×200 通过。日志 `[workspace]\音无\verification-logs\browser-cards-20261116-171218.log` 与 `browser-regression-20261116-171300.log`。该回归只统计 HTTP/WS 到达次数，不等于完整 WS 会话，也不证明 WebRTC/Direct Sockets/QUIC 等非 HTTP 代理通道隔离。
- **2026-11-16 Batch 3 最终浏览器复跑**：真实 Edge `157.0.4341.46` + 真实 `go-render` 同批渲染 logier 10、deer 12、help 3，25/25 子测试 PASS，测试 20.77s、整体 20.885s，日志 `[workspace]\音无\verification-logs\browser-smoke-20261116-batch3-final.log`，输出 `[workspace]\音无\verification-logs\final-browser-20261116-batch3\`。logier 10 张与 deer 12 张和上一轮（`logier-cards-20261116-171218` / `deer-cards-20261116-batch3`）**逐字节相同**，证明帮助/通知改动未影响既有卡片。新帮助正常卡因新增“进退群通知”分组变为 640×806 CSS / 1280×1612 PNG / 390680 B；空态 1280×840 / 259673 B；长条目 1280×1120 / 327921 B，均 < 8 MiB。已目视确认新增分组、At/30 秒说明、退群纯文本说明、空态、截断与页脚；请求文件 `help-render-requests-20261116-batch3.json`。进退群本身只有文本，不制造“通知截图验证真实 QQ”的结论。
- **2026-11-16 Batch 3 最终回归（batch7）**：真实 Edge `157.0.4341.46` + 真实 `go-render` 同批渲染 logier 13（含 CP 首次/重复/长名）、deer 12、help 5，30/30 子测试 PASS，`TestChromedpSmoke` 24.91s、整体 27.805s、exit 0，日志 `[workspace]\音无\verification-logs\browser-smoke-20261116-batch7.log`，输出 `[workspace]\音无\verification-logs\browser-smoke-20261116-batch7\`。与 batch6 相比，既有 10 张 logier、2 张 CP 与 5 张 help 共 17 张**逐字节相同**；12 张 deer 与 `deer-cards-20261116-batch3` **逐字节相同**，22 张既有卡片零差异，证明 CP 跨群过滤、重试与长名用例未影响既有模板。新增 `cp-long-name` 960×1280、735579 B；`cp-first`/`cp-repeat` 仍为 732502/732724 B。三张 CP 均已目视：没有“请求者名片 的今日CP”重复文案，label 为“今日配对结果”，右下 `♡` 水印未被裁切，六字长名可读且页脚完整。同批 `TestHelpCardGeometry` 2.78s PASS，证据 `help-geometry-20261116-batch7.json`。
- **2026-11-16 Batch 8 塔罗与帮助回归**：真实 Edge `157.0.4341.46` + 真实 `go-render` 渲染 20 例 logier（原 13 例 + 新增 7 例塔罗）20/20 PASS、35.50s，输出 `[workspace]\音无\verification-logs\tarot-smoke-batch3\`；7 张塔罗 PNG 尺寸/字节见 `plugins/logier` 的 `logier.tarot` 小节，全部 < 8 MiB。随后渲染 help 5 例 + deer 12 例，17/17 PASS、43.06s，输出 `[workspace]\音无\verification-logs\smoke-help-deer-batch3\`；帮助五张 CSS 高度为 1433/420/560/1213/895，PNG 1280×2866/840/1120/2426/1790，均 < 8 MiB。`TestTarotCardGeometry` 7/7 PASS（38.87s，`tarot-geometry-20261116.json`），`TestHelpCardGeometry` 5/5 PASS（21.27s，`help-geometry-20261116-batch8.json`）。
- **2026-11-17 Batch 8 最终复跑**：用同一组请求一次渲染 37 张业务卡，37/37 PASS（测试 33.49s），日志 `[workspace]\音无\verification-logs\browser-smoke-20261117-batch8-final.log`，输出 `[workspace]\音无\verification-logs\batch8-final-20261117\`；37 张 PNG 与前述两目录及 batch7/deer 旧证据**逐字节相同**。`TestTarotCardGeometry` 7/7 PASS（11.89s，日志/JSON `tarot-geometry-20261117-final.log`/`.json`），`TestHelpCardGeometry` 5/5 PASS（4.85s，`help-geometry-20261117-final.log`/`.json`）。两轮均为真实浏览器 + 真实处理器请求导出，不是真实 QQ 账号证据。

- **2026-11-17 Batch 9 塔罗文案与可选本地图库**：Batch 1 `2f8e65a` 自然化塔罗三牌/问题/离线说明文案，彩虹眉题改为“彩虹牌”，新增混合正逆位三牌与彩虹 0 号真实 Edge 证据；Batch 2 `7f2853a` 新增有界只读本地图库快照（固定 manifest、根约束、1 MiB/256 文件/64 MiB 预算、完整解码、并发/取消、夹具测试）；Batch 3（本提交）新增 `plugins.emoji_library_root` 装配、同一快照注入 emojihub/poke、稀疏分类选择、poke 内联图片边界、普通 YAML + fake OneBot e2e 与帮助动态文案。最终真实 Edge `157.0.4341.46` 一次渲染 24 logier + 12 deer + 6 help = 42/42 PASS（35.47s，`verification-logs/batch9-20261117/browser-smoke-batch3-final.log`，输出 `cards-batch3-final/`）；30 张既有卡（13 非塔罗 logier、12 deer、5 旧 help）与 batch8 逐字节相同，7 张旧塔罗因文案/高度变化、4 张新塔罗与 1 张图库帮助卡新增，共 12 张变化件逐一有预期。塔罗几何 11/11、帮助几何 6/6 PASS（10.29s，`tarot-geometry-batch3-final.json`/`help-geometry-batch3-final.json`），间距分别 8.00/6.00 px，说明与页脚的重叠界线已收紧到说明底部；新图逐张目视。只有 fake OneBot、临时图库夹具与真实 Edge，仍无真实 QQ、旧 Redis、Node 黄金差分；符号链接越界用例因 Windows 权限 skip，不能报告为已验证通过。

- **2026-11-17 Batch 10 有界自定义图片命令**：Batch 1 `491d142` 新建 `plugins/logier/customapi.go` 与共享 `message_text.go`（把 `emojiHandlerEventText` 抽成 `messageText`），实现 `logier.customapi`（priority 5000、仅 messages、`commands` ≤32 KiB/≤32 条/字段 1..64 rune、保留命令 `#图片指令`、`[]` 清空、畸形整份失效、完整文字精确匹配、单次 provider 取图并重建最小内联图片）；Batch 2 `1d42f95` 在 `app.New` 注入同一 `emojiLibrary` 快照、加 `config.example.yaml` 段与 `customapi_e2e_test.go`（`config.Load`→`app.New`→fake OneBot 逐字节 PNG/JPEG/动画 GIF），并断言 bench 不注册；Batch 3（本提交）新增 `#图片指令` 有界目录、`CustomAPIHelpVisible` 与帮助“表情包”组条目、真实落盘图库夹具下的 app 可见性测试、目录/handler/help 三方一致性测试、Windows junction 边界测试与六份文档同步。真实 Edge 只重跑帮助 8 例（`help-render-requests-batch10.json`）：`TestChromedpSmoke` help 8/8 PASS（7.91s，输出 `cards-batch3/`），`TestHelpCardGeometry` 8/8 PASS（4.42s，`help-geometry-batch10.json`）；旧六张与 batch9 **逐字节相同**，新增 `help-customapi-1` 640×1376/1280×2752/477023 B 与 `help-customapi-2` 640×560/1280×1120/305326 B 已目视。logier/deer 请求本轮未重跑，仍以 batch9 的 24+12 为准。只有 fake OneBot、临时图库夹具与真实 Edge，仍无真实 QQ、旧 Redis。
- **2026-11-17 Batch 11 customapi 冲突保留与门禁产物隔离**：Batch 1 `a989336` 新增 `internal/plugin.MessagePatternClaims`（只读注册表、只认 Pattern 非空的 `message` 规则、catch-all/notice 不保留、动态 Load/Unload 即时生效）与 `CustomAPIReservedFunc`，customapi 命中保留字面时静默 `sdk.Next`，目录/帮助改走统一 `classifyCustomAPICommands`，空态扩为四种并区分“重名/缺素材/混合”；Batch 2 `94dafb5` 在 `app.New` 注入 `MessagePatternClaims` 闭包并补 `customapi_reserved_e2e_test.go`（真实 `config.Load`→`app.New`→fake OneBot + fake render，覆盖默认层/普通组/账号:组/私聊、仅冲突/混合/清空/禁用/缺分类，断言冲突字面只有一条内置问候且无图片、帮助 HTML 仅冲突时不含 `#图片指令`）；Batch 3（本提交）重写 `scripts/Test-Go.ps1` 的构建产物处理（每次运行独占 `gotmp/build-output/build-<时间>-<随机>`、`go build -o`、`finally` 只回收本次目录、重解析点与路径校验、回收失败如实记录且不覆盖原失败码），并用仓库外合成 fixture 验证成功/编译失败/测试失败/清理失败四条路径；六份文档同步。验证：`go test -count=1 -p 1 ./internal/plugin ./plugins/logier ./internal/app ./internal/config` 全 PASS，Batch 1/2/3 的 Fast 分别 34.17s/32.54s/PASS，最终 Full 见本轮唯一报告。帮助 8 例请求重新导出为 `help-render-requests-batch11.json`，46,898 B 与 batch10 **SHA-256 相同**，因此没有重跑 42 张图，继续引用 batch10 的 PNG/几何证据；仍无真实 QQ、旧 Redis 或真实 21 类素材。
- **2026-11-17 Batch 12 按机器人账号选择本地图库**：Batch 1 `30630ab` 新增 `plugins/logier/emoji_account.go`（`EmojiProviderForAccount` + 不可变 `emojiSelection`；selector nil 保持 legacy，非 nil 则答案权威，返回 nil 即该账号无素材、不回退默认根/占位图），poke/emojihub/customapi 在 enabled 检查后按 `c.Event.SelfID` 只选一次，分类列表/候选池/取图/目录共用该结果，并新增三条账号级无素材文案与按账号帮助 notice/描述/`#图片指令` 可见性；Batch 2 `29f3b6d` 新增 `internal/config/emoji_library_roots.go`（`plugins.emoji_library_roots` ≤16 条，键/值严格 YAML 校验、显式空串禁用、`null` probe、程序化表复查）与 `internal/app/emoji_accounts.go`（默认根优先、账号 ID 升序、同 `filepath.Clean` 根共享快照、聚合原始图片 ≤64 MiB、错误定位配置项/账号，`DisableBuiltinPlugins` 仍跳过），普通装配和帮助按账号注入；Batch 3（本提交）新增 `plugins/logier/account_library_e2e_test.go`（真实 `config.Load`→`app.New`→fake OneBot 双账号：默认根+10→A/11→B/12 显式空/13 未映射，覆盖同群同命令字节隔离、私聊、poke、emojihub 黑名单、customapi 目录/缺分类/混合文案、`早上好` 单条、帮助 HTML 按账号、启动后删 A 源仍发旧字节；无默认根时 10/11 正常、13 不借图），`help_render_smoke_test.go` 新增账号请求导出，`config.example.yaml` 与五份文档同步。验证：四包单测与 Fast 全 PASS，最终 Full 见本轮唯一报告；帮助 8 例请求 `help-render-requests-batch12.json`（46,898 B）与 batch11 **SHA-256 相同**，账号 4 例 `help-account-render-requests-batch12.json` 的 10/11/13 第 1 页与 batch10 `help-customapi-1`、12 与 `help-normal` **逐字节相同**，故未新渲 PNG/几何；本轮运行环境无 Edge，没有重跑真实浏览器。已知瑕疵：`29f3b6d` 正文误写 `ifp.Clean`（应为 `filepath.Clean`），按不 amend 保留。仍无真实 QQ/账号、旧 Redis、Node 黄金差分、真实 21 类素材。

- **2026-11-17 Batch 13 账号帮助三态收口**：Batch 1 `1933725` 在 `help.go` 增加第三态 `helpNoticeAccountNoMaterialText`（“当前账号没有可用表情素材，相关表情命令只返回文字说明”）与不可变 `noMaterialCatalog`；`NewHelp` 在 `Catalog` 为 nil 时同时构建有图库与账号无素材两份目录；`handle` 三分支：选择器为 nil 保留旧 `EmojiLibrary` 布尔，选择器判定当前账号无素材时使用账号级 notice/目录并覆盖旧布尔、不回落默认根/占位图，判定有素材时使用图库文案。账号级两条描述为“当前账号没有可用素材；命令只返回文字说明”“当前账号没有可用素材；戳一戳只回复文字说明”，`#图片指令` 仍由 availability 隐藏。测试覆盖旧默认 false、旧图库 true、选择器覆盖 `EmojiLibrary:true`、空菜单、并发分类、自定义 Catalog 双状态，并新增 `TestHelpNoMaterialAccountCopyIsIsolatedAndBounded`；`help_account_test.go` 账号 11/12、`help_render_smoke_test.go` 与 `account_library_e2e_test.go` 的旧断言改为账号级语义并禁止旧默认/占位图。Batch 2 `d8e69b4` 给共享 fake render 增加默认关闭的 `renderFail`，普通装配下逐页断言帮助 notice、真实 `send_msg` 目标与单段 text、账号 12 在 render 500 仍只发一条完整 At+text 菜单，并新增旧单根与零配置保持旧文案的回归。Batch 3（本提交）重写账号导出为 7 场景、同步六份文档并执行 `gotmp` 清理。验证：overlay 修前 FAIL、修后 PASS；定向 `TestHelp|TestAccountLibraries` PASS 8.796s；四包单测 PASS exit0 27.77s（Batch 1）/29.41s（Batch 2）；Fast PASS exit0 44.21s（`3dc6c5f`）/33.77s（`1933725`）；Batch 3 Fast 与最终 Full 见本轮唯一报告。迁移计数保持 13 个 Go 切片 / 12 个未迁移 app。本机无 Edge/Chrome，未声称真实浏览器验证账号无素材卡。

## M0 离线契约回放（2026-11-17）

`internal/contractreplay` 把已审阅的插件契约定为版本化离线门禁，而不是新增一套运行时。manifest 采用 `SchemaVersion = 1`、`SuiteName = "otonashi-m0-contract-replay"`，严格拒绝未知字段/尾随 JSON/重复 case/超限（4 MiB、64 case、256 KiB 单事件、64 action、32 error、128 store op 等）。规范事件把原始 OneBot 事件的全字段按 snake_case 输出，比较器逐项检查事件/解码错误、规则序列、动作与 wire echo/result、错误分类、存储 op/value/ttl/result；数字用 `big.Rat` 精确比较，`base64://` 只显示长度。`RunManifest` 每例 45s 超时，状态只有 `PASS`/`FAIL`/`NOT_RUN`/`ERROR`，只有 `PASS` 计成功。加载期还执行闭合 profile/transport/trace 校验、`synthetic-complete` 与 `missing_fields` 冲突拒绝、decoder 断言存在性检查；`unresolved` 差异固定为 `NOT_RUN` 并带理由，直接构造 `Case`/`RunCase` 也绕不过执行前复检。

三份清单当前共 52 例：`decoder-manifest.json` 6 例（真实 `onebotv11.DecodeEvent` + 2^53+1 ID、混合/未知段、空/非数组/缺 message、notice 身份回填）；`b1-core-manifest.json` 16 例（规则顺序/`Next`/`Stop`、accept 三种返回值、主人/群主/管理员与私聊绕过、分层配置、存储 6 类 op 与 seed、handler 错误、wire API 非零 retcode）；`b1-plugin-manifest.json` 30 例（`#撤回` 双重删除/静默/精确 int64、poke 自戳与阈值/失败回落/账号素材/禁用、system 与 poke 共存、`b1.yenai` 引用撤回与撤回通知，含 2026-12-15 新增的管理撤回标题与暂存发信人快照 2 例）。profile 为闭合注册表：`decoder.static`、`core.*`、`b1.system`、`b1.poke`、`b1.product`、`b1.yenai`。

从 `Otonashi` 目录可复跑：

```powershell
& '[workspace]\音无\tools\go\bin\go.exe' run ./cmd/contract-replay `
  -manifest internal/contractreplay/testdata/decoder-manifest.json `
  -manifest internal/contractreplay/testdata/b1-core-manifest.json `
  -manifest internal/contractreplay/testdata/b1-plugin-manifest.json
```

`-manifest` 可重复；stdout 是确定性 JSON 报告（suite/version、每例来源/coverage/runnable/status/reason/diffs、汇总），不写时间戳或随机数；stderr 是人类摘要；`-json` 可额外落盘 0600 文件；退出码 `0` 全 PASS、`1` 有 FAIL/ERROR/NOT_RUN、`2` 用法/IO/schema/suite 不一致/跨清单重复 case。`cmd/contract-replay/main_test.go` 现已把入口纳入标准 `go test`：在临时目录构建一次真实二进制，覆盖 52 例两次稳定、改错 expected 的 exit 1 与 `case_id`/路径、缺文件/坏 JSON 的 exit 2、四类元数据变异永不 PASS、以及额外期望 action 的负向比较。`internal/contractreplay/product_test.go` 复用同一 `b1/system/recall/master-wire` 清单例的事件、策略与 `expected.actions`，走 `config.Load → app.NewWith(DisableBuiltinPlugins + system) → 假 OneBot → dispatcher → plugin manager → system → wire` 薄装配，并以 `App.Run` 的 dispatcher drain 返回作为完成屏障，再用 `CompareObservation` 核对动作/echo/响应，而不是固定 sleep（只注册一个产品插件，不是全量插件回归）。关闭路径由 harness 明确拥有 cancel、客户端退出信号与 5s 有界 join，清理超时计 `ERROR`。

限制：本轮只启用 `synthetic` + `static-spec` + `synthetic-complete`；没有历史日志脱敏 manifest，也没有 Node 黄金差分，不能把 synthetic 回放当成原版运行时证据。真实 QQ、真实图库素材、除 `send_msg`/`delete_msg` 外的动作与完整 built-in 装配仍未覆盖；未执行例保持 `NOT_RUN` 并带原因。详见 `docs/contract-replay-m0.md`。

## 内置 Web 控制面（ADR 0025，阶段 A/B/C/D/…/U/V/W/X/Y/Z/AA/AB/AC/AD/AE/AG/AH：后端底座、内置前端、UX 收口、持久会话、运势图床背景、双主题视觉、插件目录收敛、套件聚合、总览收口、系统配置归并、插件设置计数/排版/规则区收口、只读帮助页与运行日志恢复并存、卡片表面统一与雾白层次校准、深夜表面收敛、雾白玻璃回落与档位收敛、卡片直铺页面真实对比度修正、登录页共享环境层与低 alpha 玻璃、登录页满宽舞台与登录卡统一玻璃）

Go 核心新增了可选的 Web 控制面 `Otonashi/internal/control/`。它不是 `sdk.Plugin`：需要跨插件的目录、配置与启停视图，并且必须在插件生命周期之外独立启停。契约见 `docs/adr/0025-builtin-web-control-plane.md`；`docs/plan.md` 阶段九/十里「只做 Named Pipe + Rust 桌面端、不暴露管理网页」的产品决定由该 ADR 修订，Rust 端保留为未来可选客户端。阶段 A 完成鉴权、API 与 YAML 原子写回，阶段 B 把音无自有视觉的单页前端通过 `embed.FS` 编进同一个二进制；阶段 C 消除切页/弹窗闪烁、收紧紧凑弹窗、接入 `logier.illustration` 共享配置与内置背景图，并压缩总览首屏；阶段 D 把进程内 opaque session 换成基于 `control.token` 域分离密钥的 HMAC 持久会话，新增 QQ 私聊一次性登录码与前端自动兑换，并提高背景立绘可见度；阶段 E 新增受鉴权的 `/api/background` 接入运势共享图床 `logier.illustration`，支持原图动态轮换、「换一幅」按钮与横竖屏自适应铺底；阶段 F 把默认视觉改为音无看板娘同源的「冰瓷雾白」，保留「深夜雾靛」一键切换，并加入背景图 `data-aura` 光晕联动、竖图构图微调与非 shared 插件角标口径；阶段 G 修正雾白竖图贴顶贴右覆盖与玻璃通透度；阶段 H（方向 A）把总览收成一屏控制台，重排左右卡片与侧栏重心，并把雾白玻璃从「更透」收回「稳重润瓷」，优先保证任何高对比插画上的主指标与 9.5–12px 说明文字清晰；阶段 I 参考锅巴面板收敛插件目录：紧凑检索条、22 个插件 + 1 项共享配置的透明口径、中文标题与状态徽章、配置优先与次级临时启停、共享资源配置独立分组，以及配置弹窗去英文技术黑话；阶段 J 进一步把 22+1 项按套件聚合为默认 8 张核心卡（洛琪 14 项、网页解析 3 项，其余 6 个独立），聚合配置弹窗内可切换子功能，搜索与筛选直接穿透到子模块，并保留「全部平铺」与未映射扩展插件兜底；阶段 K 收口总览 Hero 时钟/运行时长基线、系统视图「需重启」徽章与行高、2×2 运行边界与 1280×760/1366×768 紧凑桌面一屏，并统一插件套件摘要与「N 项 / N 项需重启」中文标签；阶段 L 把系统配置页按领域归并为 4 组，中文说明主名、YAML key 次位、值右对齐，增加按中文名/key/值搜索的紧凑检索条，删除 32 个重复「需重启」药丸并给分组补上毛玻璃面板；阶段 X 新增受鉴权的 `GET /api/help/card`，直接复用 `logier.help` 的主菜单模型、模板、成品图缓存与单飞渲染，用图片与文本兜底两种格式展示与群聊/私聊 `#音无帮助` 同源的只读卡片，不新开第二套帮助数据或渲染链路；阶段 Y 恢复被阶段 X 越界删除的「运行日志」入口与 `app-view-logs.js`，侧栏固定为「总览 → 插件与配置 → 帮助 → 系统配置 → 运行日志」5 项，折叠胶囊同步扩为 `56×380`（7 枚图标），日志与帮助并存、互不替代；阶段 Z 统一四张 pulse card 的整卡玻璃表面（告警只保留图标/数值红），把雾白页面底压到 `#E8EDF8` 并提高面板/卡片不透明度、边线与投影，同时把 `plugin_covers` 以 `pluginID=路径` 列表声明进帮助插件的设置页，旧 YAML map 继续兼容并可在控制面读成标签、保存为等价 list；阶段 AA 只收敛 `midnight` 的组件表面：新增 `--surface-bg` / `--surface-sheen` / `--surface-fill` / `--surface-border` / `--surface-shadow` 与 `15px` 卡、`11px` 单元格、`11px` 控件三档圆角 token，把 `--stat-cell-bg` / `--rule-bg` / `--panel-soft` / `--system-group-bg` / `--toolbar-bg` / `--chip-bg` / `--tag-bg` 全部别名到同一 deep-indigo + card-sheen 填充，并让统计格、账号 pill、主机格、规则行、字段、系统组、帮助兜底、分段控件与中性标签统一消费该表面；`.panel` 保持 0.48 容器底色，只把圆角对齐 `15px`；`mist` 与 pulse card 本身零改动。

### 开关与默认值

```yaml
control:
  enabled: false            # 默认关闭：不监听端口、不启动协程
  listen: "127.0.0.1:6060"  # 只允许回环；0.0.0.0 / :: / 空 host 在绑定前拒绝
  token: ""                 # enabled=true 时必填；也可用 OTONASHI_CONTROL_TOKEN 注入
  session_ttl: 8h           # 1m..168h（7 天），默认 8h
```

`OTONASHI_CONTROL_TOKEN` 优先于文件值，容器/脚本可以不把控制密钥落盘。`Otonashi-bench` 的 `Options.DisableBuiltinPlugins` 会连控制面一起跳过，即使配置里写了 `enabled: true`。未启用时 `App.ControlAddr()` 返回空串，`/healthz`、`/status` 的语义完全不变。

### API（阶段 A 鉴权/数据接口 + 阶段 B 静态壳）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/` | 阶段 B 单页壳：`text/html`、`Cache-Control: no-cache` + ETag；未登录显示登录卡 |
| `GET` | `/assets/{name}` | `embed.FS` 静态资产（`app.css`/`app.js`/`favicon.svg`/`control-bg.webp`），`Cache-Control: no-cache` + ETag/304（阶段 AB 起每次使用前重新验证）；拒绝路径穿越 |
| `POST` | `/api/auth/login` | 提交 `{"token":"..."}` 或 `{"code":"..."}`（二者只能选一）；成功写入 `HttpOnly` + `SameSite=Strict` cookie，凭据不出现在响应体 |
| `POST` | `/api/auth/logout` | 将当前会话 `jti` 写入进程内撤销表并清 cookie |
| `GET` | `/api/auth/session` | 匿名探测返回 `{"authenticated":false}`，不返回 401 |
| `GET` | `/api/overview` | 状态、运行插件、脱敏账号路由、TriggerStats、渲染计数与有界 `/healthz` 探测结果；`dispatcher` 另含 `messages_total`（仅成功入队的 `PostType == "message"` 事件，脱敏整型计数）；`host` 另含主机资源快照（阶段 Q） |
| `GET` | `/api/host` | 需鉴权、`Cache-Control: no-store`：纯 Go 采集的主机资源快照（CPU 型号 / 逻辑核数 / 整体与每核使用率、内存总量与占用、音无进程 RSS 与 Go 堆 / 协程 / GC 计数）；无计算机名、用户名、路径、命令行与网络地址 |
| `GET` | `/api/background` | 需鉴权、`Cache-Control: no-store`：通过 `internal/app` 回调从共享 `logier.illustration` 图床读取一张校验过的原图（竖图/横图均保留原尺寸，空图池或无回调时降级内嵌 `control-bg.webp`） |
| `GET` | `/api/plugins` | 插件目录、规则摘要、能力、运行态与 Schema |
| `POST` | `/api/plugins/{id}/enable` | 运行时加载（`Manager.Load`） |
| `POST` | `/api/plugins/{id}/disable` | 运行时卸载（`Manager.Unload`） |
| `GET` | `/api/plugins/{id}/config` | `defaults`/`user`/`groups` 四层视图，Secret 回显 `***` |
| `PUT` | `/api/plugins/{id}/config` | 校验 → 原子写回 YAML + `.bak` → `Registry.Replace` 热生效；可选 `promote_user_to_defaults: true` 把遗留的旧 `user` 覆盖层安全提升进 `defaults`（密文与 userinfo 都不丢、旧 `user` 节点落盘时消失）；可选 `group_patches` 按 selector 增量更新分群规则（与 `groups` 互斥），可选 `expected_revision` 乐观锁（不匹配返回 `409 revision_conflict` 且不落盘），未传时行为与旧版完全一致 |
| `GET` | `/api/system/config` | 核心配置白名单只读视图，敏感值脱敏，全部标 `restart_required` |
| `GET` | `/api/help/card` | 需鉴权、`Cache-Control: no-store`：复用 `logier.help` 主菜单模型与成品图缓存返回只读帮助卡。默认 `format=image` 输出 PNG/JPEG 字节（`http.DetectContentType` 校验，带 `X-Otonashi-Help-Cached` / `X-Otonashi-Help-Elapsed-Ms`）；`format=json` 返回同一快照的 `image` / `text` / `reason` / `cached` / `elapsed_ms`。provider 直接返回 `context.DeadlineExceeded` 时控制器为 `504 help_timeout`，但 `logier.RenderCard` 在等待超时时会先降级为 `200` JSON 文本兜底；未注入 provider 为 `503 help_unavailable`，无图但有文本时图片端点为 `503 help_degraded` |
| `GET` | `/api/logs` | 需鉴权、`Cache-Control: no-store`：只读返回 `internal/observability` 内存环形缓冲里**已脱敏**的运行日志；不读任何磁盘日志文件。`level`（`all`/`info`/`warn`/`error`，语义为最低级别）、`q`（≤128 字符，匹配消息/字段键值/级别）、`since`（非负 `uint64`，只返回 `seq > since`）、`limit`（默认 100，`1..200`）；参数非法一律 `400`，未注入日志源时 `503` |

鉴权规则：`GET /` 与 `/assets/*` 只承载公开的前端代码/样式，不需要登录；所有 `/api/*`（登录除外）必须鉴权。Bearer 可直接使用配置 token 或 `v1.<payload>.<sig>` 签名会话，不做 CSRF 检查；cookie 鉴权的 `POST/PUT/DELETE` 必须带 `X-Otonashi-Control: 1`，并且 `Origin` 缺省或为同端口回环来源，否则 403。登录失败 1 分钟最多 5 次，超出 429；token 与 code 共用该限流。控制面从不返回 OneBot/render/control 真实凭据、完整本地路径、原始消息正文，也不提供文件浏览器或任意命令。

会话格式为 `v1.<payload>.<sig>`：`payload` 含随机 `jti` 与绝对过期时间 `exp`，签名密钥是 `SHA256("otonashi-control-session-v1:" + control.token)`，校验使用 `hmac.Equal`。因此 `otonashi` 重启后，只要 token 不变，有效期内 Cookie 仍可直接进入；修改 token 会让全部旧会话立即 401。`logout` 的撤销表只保存在进程内、有界并惰性清理过期项，没有后台协程。一次性 `code` 只存在内存，TTL `3m`、最多保留 16 个；群聊永远不会收到 code 或直达 URL。

### QQ 私聊一次性登录

主人在私聊发送 `#音无登录`（也接受 `#控制面登录` / `#控制台登录`）时，`builtin.system` 通过注入回调读取当前活跃的 `*control.Server`，回复形如 `http://127.0.0.1:6060/?code=...` 的直达链接，并标注「3 分钟内单次有效、仅限本机浏览器打开，如已设也可在网页手动输入 control.token」。主人在群里发送同一命令只会收到「请私聊我」的提示；非主人静默忽略。控制面未启用或未监听时返回明确的中文提示。前端打开带 `?code=` 的地址后先 `history.replaceState` 抹掉查询串，再 POST 兑换；失败会回到登录页并提示重新私聊获取或手动输入 token。

### 内置前端（阶段 B/C/D/E/F/G/H/I/J/K/L/M/N/O/P/Q/R/S/T/U/V/W/X/Y/Z/AA/AB/AC/AD/AE/AG/AH）

- 资产位于 `Otonashi/internal/control/ui/assets/`：`index.html`、`app.css`、`favicon.svg`、`control-bg.webp`，以及阶段 M 拆分出的扁平原生 ES Module：`app.js`（入口与路由/轮询/事件委托）、`app-core.js`（状态、API、主题、光晕、通用格式化与登录页）、`app-view-overview.js`、`app-view-plugins.js`、`app-view-help.js`、`app-view-logs.js`、`app-view-system.js`、`app-modals.js`；`//go:embed assets` 编译进 `otonashi.exe`。零构建：不引入 Node、`node_modules`、打包器、CDN 或远程字体；`index.html` 用 `<script type="module" src="/assets/app.js" defer>`，`script-src 'self'` 原生允许同源模块，各模块经 `GET /assets/{name}` 强 ETag 每次重新验证（未变更 304）。`ui.go` 的 `required` 列表覆盖全部模块，缺任一资产启动即 panic；`ui_test.go` 汇总全部 `.js` 资产并对**每个文件**断言无 `.style` / `style="` / `eval(` / `new Function` / 内联事件属性。背景图由仓库既有 825×1167 立绘 `help-main.png` 压缩为 825×1168 WebP（93,650 B，约 91 KiB），没有新增外部素材。
- 视觉默认切到与音无卡片同源的「冰瓷雾白（`mist`）」：冷雾渐变 `#EDF1FB`/`#E8EDF8 → #E2E8F4 → #EFE9F8`，稳重润瓷玻璃，深炭靛正文 `#202640`/`#30385D`、次级 `#3F486F`/`#49537D`，矢车菊雾蓝紫 `#687EE8`/`#4E63D6` 与淡薰衣草 `#7D67E0` 强调；`brand-star` 外八瓣晶面改用 `#667CE8` 并保留冷白中心。侧栏底部设置区上方用 `APPEARANCE` 卡片承载「界面主题：雾白 / 深夜」和「背景氛围：立绘 / 纯净」，标题行右侧的小胶囊按钮「换一幅」负责轮换图床，登录卡隐藏「换一幅」；主题写入 `localStorage` 的 `otonashi.control.theme`，默认 `mist`，可一键切回完整保留的「深夜雾靛（`midnight`）」，Hero kicker 与页脚文案就地更新。毛玻璃不再追求极薄：阶段 Z 曾把 `--panel` / `--card-bg` / `--sidebar-bg` 提高到 `0.86` / `0.84` / `0.90` 白，`--line` 提高到 `0.24`，`--panel-sheen` 顶部纯白保持 `0.18`，配合 `16–17px` 模糊与收轻的纯白高光，让暗紫衣褶、多人复杂构图和霓虹图只作为柔和氛围，不再穿透文字；在 0.86 白玻璃叠加纯黑底图的最坏情况下，12px 次级 `--dim #49537d` 对比度为 `5.39:1`（旧 0.80 为 `4.64:1`），高于 `4.5:1` 口径。阶段 AD 已回落为 `--panel 0.80` / `--card-bg 0.30` / `--sidebar-bg 0.80`；阶段 AE 实测发现 `.pulse-card` / `.plugin-card` 并不在面板内，而是直接铺页面背景，`0.30` 必须在 `mist` 下补 `backdrop-filter` 才能让 8.5~10.5px 次级文字在真实立绘上全部 ≥4.5（390/390，最低 4.82）；面板与 `--system-group-bg` 直接铺底时仍为 `4.64 / 4.94`。登录页与应用页共享 `body[data-stage]` 环境层：内置立绘与已登录后的动态图床背景统一贴右侧或全幅铺底，登录页不再保留独立的左下构图；已登录应用页在「立绘」模式下自动请求 `/api/background`，按宽高比切换「竖图右侧透出 / 横图全幅柔光铺底」；「纯净」下在两种主题中都彻底隐藏背景且不请求图床。应用页竖图仍从视口顶部与右缘完整铺开，只在最顶部 9% 做柔和纵向羽化，不允许再出现 `14vh` 横切线与右缘缝隙。
- 深夜表面（阶段 AA，只影响 `midnight`）：pulse card 继续是唯一基准，新增 `--surface-bg: var(--card-bg)`、`--surface-sheen: var(--card-sheen)`、`--surface-fill: var(--surface-sheen), var(--surface-bg)`、`--surface-border: var(--line)`、`--surface-shadow: var(--card-inset)`，圆角收敛为卡片/面板 `15px`、嵌套单元格/行/字段 `11px`、控件 `11px`、标签与药丸 `999px`。`--stat-cell-bg` / `--rule-bg` / `--panel-soft` / `--system-group-bg` / `--toolbar-bg` / `--chip-bg` / `--tag-bg` 都别名到 `--surface-fill`；`--seg-bg` 因还服务 `.switch__track` 而保留原值，`.segmented` / `.plugin-layout` / `.board-metric` 显式改用 surface。`.panel` 选 A：保留 `--panel` `0.48`、`--panel-sheen` 与 `backdrop-filter`，只把 `20px` 圆角对齐 `15px`。`.system-group` 从深靛 `0.62` 降到 card 档 `0.32` 并补 `--surface-shadow`，保留顶部高光与 blur。为避免浅色文字在 0.32 深底上比原 0.62 组略降，`midnight` 的 `--text` / `--text-soft` / `--muted` / `--dim` 只提亮 2%~3%（`#eef1ff→#f2f5ff`、`#dde3ff→#e2e7ff`、`#c4cbe8→#c8cfea`、`#9aa4cf→#9da7d1`）；逐组件 alpha 合成后 `--dim` 最低从 `6.41` 升到 `7.17`，纯黑底从 `7.57` 升到 `7.96`，全部不低于现状且远高于 `4.5:1`。`.system-entry` / `.log-row` 仍只做发丝分隔线，`.login-card`、`.sidebar`、模态/浮层与状态色徽章有意排除；`mist` 块、`index.html` 的 `theme-color` 与 pulse card 表面零改动。
- 雾白 scrim（阶段 AC，只影响 `mist`）：新增 `--scrim-rgb-bg: 232, 237, 248`、`--scrim-rgb-mid: 236, 240, 250`、`--scrim-rgb-violet: 239, 233, 248`，与 `--bg #E8EDF8` / `--bg-mid #ECF0FA` / `--bg-violet #EFE9F8` 逐项同色。`--scrim-login` / `--scrim-app` / `--scrim-landscape` 全部改为 `rgba(var(--scrim-rgb-*), α)`，登录页、竖图、横图共用同一组底色，不再保留阶段 Z 之前的 `243,245,252` / `246,248,255` / `246,241,252`。应用竖图 alpha 调整为水平 `0.82 / 0.56 / 0.34 / 0.22 / 0.16`、垂直 `0.44 / 0.16 / 0.07 / 0.19`，横图水平 `0.82 / 0.56 / 0.34 / 0.26`、垂直 `0.38 / 0.13 / 0.23`；左端只降 `0.02`，保证纯黑最坏情况下 12px `--dim` 仍有 `4.56:1`，继续降到 `0.80` 会跌破 `4.5:1`。1440×900 实测应用页背景由 `#E2E5F1` 变为 `#DBE1EF`、登录页由 `#F3F4FC` 变为 `#E8EDF8`，白色卡片保持 `#FEFEFF`；`--dim` 在实际背景上 `5.69~6.35:1`、卡片内 `7.40:1`。单测 `TestMistScrimUsesBackgroundFamily` 锁定三元组与 `--bg*` 一致，防止下次改底色再漂移；`midnight` 块与阶段 Z 面板/卡片/边框/投影、`index.html` 的 `theme-color` 均未改。
- 雾白玻璃回落（阶段 AD，只影响 `mist`）：容器 `--panel` / `--sidebar-bg` / `--system-group-bg` 统一为 `0.80`；嵌套卡片 `--card-bg 0.30`、停用卡 `0.24`、共享卡 `0.26`；阶段 AD 当时误以为它们叠在 `0.80` 面板上合成约 `0.85~0.86`，阶段 AE 已用真实渲染证明 `.pulse-card` / `.plugin-card` 直接铺页面背景。统计格/规则行/按钮 `0.34`、工具条/输入框 `0.40`、聚焦输入框 `0.72`、标签 `0.34`，合成值收敛到 `0.87~0.91`；顶栏药丸/图标只轻降至 `0.72` / `0.68`，登录卡阶段 AG 曾为 `mist 0.34` / `midnight 0.36`（更早 `0.52` 为历史值），阶段 AH 起直接复用 `--card-bg`（`mist 0.30` / `midnight 0.32`）与 `--card-sheen` / `--blur-panel`。这样同一页面上不再出现「面板透、卡片实」的三档断层，插件卡片、统计格与规则行能明显透出立绘/花束，同时保留 `--panel-sheen` / `--card-sheen`、`backdrop-filter`、`--line` 与投影。对比度：容器在纯黑/深靛上 `--dim` `4.64 / 4.94`、`--muted` `5.52 / 5.87`；卡片阶段 AE 实测基线 16/390 条低于 4.5（最低 3.75），补 `mist` 卡片 blur 后 0/390 失败（最低 4.82），详见下一条；单元格/行叠面板 `5.49 / 5.72`；标签叠层 `6.03 / 6.21`；顶栏药丸最坏 scrim `4.69 / 4.94`。`--panel` 没有继续降到 `0.72~0.78`，因为原 `--dim #49537d` 在 `0.78` 纯黑上只有 `4.41`、`0.74` 为 `3.97`，低于 4.5；模态 `--sheet-bg` / `--toast-bg 0.97`、`--panel-solid 0.98` 保持高不透明度，`--seg-bg` / 聚焦态等控件档不动。`.system-group` 既有 blur、sheen 与 `--panel-shadow` 保留，只把 alpha 从 `0.78` 抬到 `0.80`；`midnight`、scrim、`--bg*`、`theme-color`、`--line*`、投影、立绘参数全部未改。真实无头 Chromium 覆盖 `mist` × 五视口 × 立绘竖图/横图/纯净 × 五页 + 登录页共 80 个 case，`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出。
- 雾白卡片真实对比度修正（阶段 AE，只影响 `mist`）：阶段 AD 的「卡片叠 `.80` 面板合成 `.86`、`--dim 5.38/5.61`」是错误前提；`.pulse-card` / `.plugin-card` 是 `.panel` 的兄弟或独立 grid 子节点，背景没有面板底色，卡片自身也没有 `backdrop-filter`。真实无头 Chromium 按 `mist` × 五视口 × 立绘竖图/横图/纯净 × 五页，逐条次级文字采样其实际最暗背景，390 条测量基线有 16 条低于 4.5、最低 3.75，集中在 `art-portrait` 的卡片（含最右列，如 `1280×760` 插件卡「立即生效」`3.75`、`1024×700` 总览「队列 0 · 已丢弃 0」`3.89`）。只给 `mist` 的两类卡片补 `backdrop-filter: blur(var(--blur-panel)) saturate(1.06)`，保持 `--card-bg 0.30` / `--card-off-bg 0.24` / `--card-shared-bg 0.26`，实测 0/390 失败、`--dim` 最低 4.82、`--muted` 最低 5.51；卡片实际字号 8.5~10.5px，比 12px 更严格。滚动/切页 rAF 未出现持续性回退，`midnight` 零改动，scrim / `--bg*` / `--line*` / 投影 / 立绘 / `theme-color` 均未动；详见 ADR §5.27。
- 登录页共享环境层与低 alpha 玻璃（阶段 AG）：删除 `body[data-stage="login"] .ambient__portrait` / `.ambient::after` 与 mist 桌面 z-index 覆盖，portrait、横图、双 mask、scrim 与移动端合并条全部改用 `body[data-stage]`，登录页直接继承应用页的右侧贴边几何与 `--scrim-app`；`--scrim-login` 只保留为 `data-stage` 写入前的启动兜底，不再参与登录构图。登录卡从 `mist 0.52 / midnight 0.62` 降到 `mist rgba(255,255,255,0.34) / midnight rgba(18,22,44,0.36)`，sheen 起点 `0.28 / 0.06`，仍保留 `backdrop-filter: blur(var(--blur-login)) saturate(1.1)`。为避免低 alpha 卡上的小字跌破 4.5，新增仅作用于 `.login-card` / `.login-preferences` / `.login-submit` 的 `--login-eyebrow-ink`、`--login-choice-ink`、`--login-choice-active-ink`、`--login-bad-ink` 与更深的主按钮渐变；应用页按钮与侧栏不受影响。真实无头 Chromium 在 `mist` / `midnight` × `1440×900` / `1280×800` / `1024×700` / `390×844` 下 8/8 组 portrait/scrim 几何逐项相等，256 条文字 0 条低于 WCAG 阈值，`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出；主页仅 `midnight` 有 ≤0.07% 的抗锯齿像素差，无布局或 token 回退。详见 ADR §5.28；其中登录卡 token 取值已由阶段 AH 取代。
- 登录页满宽舞台与登录卡统一玻璃（阶段 AH）：`.login-stage` 从 `width: min(1160px, 100%)` 改为 `width: 100%`，保持原 `padding: 48px 36px`、两列网格与 `gap`，`max-width: 900px` 的单列 `min(560px, 100%)` 断点不变。这样窗口最大化后左侧文案始终贴 `36px`，右侧登录卡与立绘水平重叠为卡片宽度 `100%`；`2560×1300` 也不再出现卡片滑出立绘。登录卡删除 `--login-card-bg` / `--login-card-sheen` / `--blur-login` / `--login-shadow` / `--login-choice-*` / `--login-submit-shadow`，直接复用 `--card-sheen` / `--card-bg` / `--blur-panel`、15px 卡片圆角、`--line` 与 `--card-inset`。直接用 `--card-bg` 后仍保留最小 ink：`--login-eyebrow-ink`（`mist #3345b0` / `midnight #b8c4ff`）、`--login-bad-ink`（`#8f2444 / #ffc0ce`）、`--login-submit-gradient(-hover)`（`mist` 深靛渐变、`midnight` 主页主按钮渐变），以及 `.form-note` / 偏好标签 / 偏好按钮的 `--muted` 与激活态 `--text`；不抬高 alpha。真实无头 Chromium 覆盖双主题 × 9 视口、登录/应用共 36 case，566 条登录文字 0 条低于阈值，常规与 8.5–9.5px 小字最小均为 `4.55:1`，18/18 portrait/scrim parity，`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出；应用页同页同状态热切换旧/新 CSS 的 18/18 截图 SHA256 完全一致。详见 ADR §5.29。
- 静态资产缓存（阶段 AB）：`GET /assets/{name}` 使用 `Cache-Control: no-cache` + 强 ETag。浏览器可以保存副本，但每次使用前必须向源站重新验证；未变更返回 `304` 空体，变更后普通刷新即可拿到新 CSS/JS，不再等待 `max-age=3600` 过期。`GET /` 仍为 `no-cache`，`/api/*` 仍为 `no-store`，静态资产仍免鉴权。
- 严格 CSP 下不写任何内联 `style`：主题用 `html[data-theme]`，背景光晕用 `html[data-aura]`。`/api/background` 图片加载完成后通过 24×24 同源离屏 `canvas` 归类为 `cool` / `lavender` / `warm` / `aqua`，只调整 `.ambient__aurora` 的 `--aura-one` / `--aura-two` 角落光晕，异常时回退 `cool`，不改变正文与数据对比度。侧栏「插件与配置」角标只统计非 `shared` 插件，与 Hero 的 `22 / 22 PLUGINS` 一致；共享资源 `logier.illustration` 不占角标，默认「按套件」视图下位于洛琪插件套件首位，顶部摘要写「8 个插件组 · 22 个运行模块 · 1 项共享配置」，切到「全部平铺」时摘要回到「22 个插件 · 1 项共享配置」并显示 23 张单卡。
- 登录壳：输入 `control.token`，显示/隐藏、错误/限流/403 中文提示；也可在私聊向 Bot 发送「#音无登录」获取一次性直达链接。Cookie 是服务端签名的 `HttpOnly` 会话，前端拿不到 token 或签名内容。带 `?code=` 打开时先清除地址栏与历史中的查询串，再自动兑换并进入总览；失败回登录页提示重新获取或手动输入 token。所有 cookie 鉴权的不安全方法自动带 `X-Otonashi-Control: 1`；401 自动回登录态。
- 总览：顶部 `.topbar` 收成单行控制条，Hero 只保留问候、在线/插件/渲染徽章、时钟与运行时长，不再重复 `generated_at` 时间戳，也不再与顶栏叠成「双抬头」；时钟与运行时长按垂直中心对齐，时长下沿不掉出时钟视觉高度。1440×900 / 1600×900 首屏完整容纳四张指标卡、触发脉冲、插件工作台、账号路由、系统视图与运行边界，页脚在视口内；1280×800、1366×768、1280×760 在 `max-height: 820px` 紧凑规则下同样一屏收住，1024×700 与 390×844 单列自然滚动。左列为「触发脉冲 → 插件工作台」，右列为「账号路由 → 系统视图 → 运行边界」，宽屏下触发脉冲拉伸到与右列等高。系统视图四项预览逐行显示「需重启」紧凑徽章，不再用底部一段说明重复；运行边界保留 `STRICT CSP`、无外网托管、静态资源内嵌与四项计数（白名单 / 待重启 / 插件 / 账号），事实条改为 2×2 网格并保证四个中文标签完整不省略。OneBot、脱敏账号、分发器吞吐/队列/丢弃（`dropped_total` 高亮）、render 计数与 800ms 探活保持原语义；四张 pulse card 无论 `good` / 空 / `alert` 都共用同一套 `--card-sheen`、`--card-bg` 与 `--line` 整卡表面，告警只把图标和数值染成 `--bad`，不再让相邻卡片出现两套底色或边框。后台轮询只就地更新 `#ov-*` 局部节点，`#ov-date` / `#ov-clock` / `#ov-uptime` 均保留，不重建整页。插件工作台只列 8 个中文套件名（洛琪、网页解析、平台解析、表情合成、角色面板、鹿管、触发统计、系统指令），摘要写「8 个插件组 · 22 个运行模块 · 1 项共享配置」，未映射扩展按独立项补充。
- 切页零闪屏：`switchView` 只有目标视图尚无缓存时才显示本地加载占位；已预载的总览/插件/系统直接同步切换。`.view`、`.overlay`、`.config-sheet` 不再重放 `opacity: 0` 入场动画。
- 插件工作台：顶部保留一张紧凑检索条——搜索框 +「全部 / 可配置 / 运行中 / 已停用」+「按套件 / 全部平铺」+「刷新」。默认按套件聚合，只渲染 8 张核心卡：洛琪插件（14 项，共享图库置首）、网页解析（3 项）、平台解析、表情合成、角色面板、鹿管、触发统计、系统指令；摘要显示「8 个插件组 · 22 个运行模块 · 1 项共享配置」，平铺时回到「22 个插件 · 1 项共享配置」并渲染 23 张单卡。套件卡展示中文名、`logier.*` / `webpage*` 代表标识、一句概括、`13/13 运行中 · 含共享图库` 或「部分停用」状态，以及前 3 个子功能标签 + `+N`；底部「子功能 (N)」展开紧凑行列表，每行含中文名 + `id`、状态、可折叠规则、次级「临时停用 / 临时启用」与独立「配置 (N 项)」。主入口「配置」打开聚合配置弹窗，洛琪默认共享图库、网页解析默认 `webpage`。`.plugin-card__foot` 用 `margin-top: auto` 保证同排与展开卡底栏贴底；套件视图 4 / 3 / 1 列，1440×900、1280×800、1280×760、1024×700 均一屏完整显示 8 张卡。搜索「图库」「运势」「GitHub」直接命中并展开对应套件子行；未映射的扩展插件自动落入独立卡，不写死丢弃。
- 四层配置：`defaults`/`user`/`groups` tab；聚合套件在 `config-head` 与 `layer-tabs` 之间额外显示 `.config-suite-tabs` 子功能切换栏，标出中文名、可写参数项数与运行/共享状态；14 个洛琪子功能在桌面换行、移动端标签上置，不再横向截断。切换子功能或切层时若有未保存修改，统一用**内置毛玻璃确认框**守卫（阶段 M 起不再调用浏览器原生 `window.confirm`；`Esc` 取消、焦点回到触发元素、底层 `#config-overlay` 不被销毁）。每字段显示本层覆写或继承来源；`bool` 三态「继承/开/关」，`enum` 选择器首项继承，`int/float` 带 min/max 与保存前校验，`list` 逐条标签增删，`secret` 只显示掩码且留空/`***` 不覆盖原值；secret list 整体替换、不会局部删除。阶段 Z 起 `logier.help` 的 `plugin_covers` 也用列表编辑，旧 YAML map 会按 `pluginID=路径` 读成标签，编辑后保存为等价 list。切层、切群、切子功能、增删标签和保存后刷新都在已挂载的 `.config-sheet` 内原地更新，不销毁重插 `#config-overlay`。`groups` 保存整体提交 selector 集合，覆盖顺序按 `default → 账号:default → 群号 → 账号:群号`。阶段 M 同时把桌面弹窗内的字段收成紧凑设置行（标签在左、控件在右，`.field--wide` 仍整行），`webpage.auto`（17 项）与 `logier.illustration`（9 项）少滚动、扫视更快，四层语义与可访问性不变。
- 共享资源配置：`logier.illustration` 以 `kind: "shared"`、`manageable_lifecycle: false` 归入「洛琪插件」套件首位，显示柔和「共享配置」徽章与「共享资源配置」标签，不再占据页面最前面，也不用整卡绿底、绿色按钮或盾牌占位；切到「全部平铺」时仍作为独立共享卡。它在聚合配置弹窗中保留独立子功能 tab，但不提供临时启停。可编辑 `illustration_dir`、`sources`、`illustration_urls`、`remote_illustration_enabled`、`remote_enabled`、`allow_private_hosts`、`remote_batch_interval`、`avatar_enabled`、`avatar_source` 四层配置。图库目录、图源与头像模板以 `***`/`已设置（掩码）` 回显；始终没有目录浏览、缩略图枚举或任意路径读取端点。
- 系统配置：`/api/system/config` 只读白名单视图，敏感值 `***`；页面按领域归并为「基础与运行边界」「OneBot 协议接入」「渲染、存储与分发」「事件权限白名单」4 组，未知前缀进入「扩展配置」兜底。顶部为「运行参数快照（只读）」紧凑检索条，可按中文说明、YAML key 与值过滤，摘要显示 `N / N 项` 与「N 项需重启」；分组头标注「N 项 · 修改后重启生效」或「仅 plugins.settings 热生效」，行内只保留「热生效」「已脱敏」徽章，不再重复 32 个「需重启」药丸。每行中文 `description` 为主名、等宽 `key` 次位、值右对齐，长值自动换行；`.system-group` 与 `.panel` 共用 `--line` 边框、`15px` 圆角、`blur(var(--blur-panel))` 与顶部高光；阶段 AD 起 `mist` 下两者同为 `0.80` 容器档，`midnight` 下仍走 card 档 `--surface-fill`，避免把大容器压成卡片。`plugins.settings` 仍是唯一热生效项，保存入口在插件/共享资源配置页。
- 帮助：侧栏第 3 项为「帮助」（总览 → 插件与配置 → 帮助 → 系统配置 → 运行日志），与第 5 项「运行日志」并存，不是替代关系。页面用 `GET /api/help/card?format=json` 先取文本与缓存状态，再由同源 `<img src="/api/help/card?format=image">` 加载成品 PNG；图片失败由 `addEventListener('error')` 展开 `<details>` 文本兜底，刷新按钮重新走同一端点。工具条写明「与群聊/私聊发送的 `#音无帮助` 同源，只渲染不发送；默认取第一个可用账号的私聊场景」「不展示群成员」「不读取账号 ID」「失败时保留文本菜单」。帮助上下文不注入 `Sender` / `Session` / `Commands`，只读模型与 `p.flows` 单飞复用，8 秒超时只影响本次等待；`.help-*` 面板沿用 `--panel-sheen` / `--panel` / `--panel-shadow` / `--blur-panel` 双主题变量。帮助页刷新不会启动或恢复日志轮询。
- 运行日志：侧栏第 5 项「运行日志」，顶栏标题「运行日志」、副标题「进程内存运行日志（已脱敏 · 只读）」。页面走既有 `GET /api/logs`（阶段 M 后端语义不变）：级别筛选「全部 / 仅告警+错误 (WARN+) / 仅错误 (ERROR)」、关键词搜索、默认开启的 3 秒 `since` 增量自动跟踪、暂停 / 刷新 / 清空屏幕 / 恢复全部 / 复制日志，以及「已捕获 N / 容量、历史覆盖丢弃数、`log.level`、脱敏提示」摘要。日志流为润瓷毛玻璃卡片，等宽行展示时间、级别徽章、消息与脱敏结构化字段；`WARN` / `ERROR` 行带柔和色带。轮询只在页面可见且停留在日志页时运行：切走、页面隐藏、会话失效都会立即停止，会话失效还会清空客户端状态；`log-follow` 同时监听 `input` 与 `change`，避免部分浏览器复选框只派发其一时失灵。
- Toast：固定在右下角（移动端底部安全区），不覆盖弹窗右上角 `×` 与顶栏刷新按钮；连续操作只堆叠提示，不改变弹窗焦点。
- 安全与缓存：全部响应带 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`、`Permissions-Policy`、`COOP/CORP` 与严格 CSP（`default-src 'self'`、`script-src 'self'`、`style-src 'self'`、`img-src 'self'`、`frame-ancestors 'none'`、`object-src 'none'`、`base-uri 'self'`、`form-action 'self'`）。`GET /` 用 `no-cache` + ETag，静态资产用 `no-cache` + ETag/304（每次使用前重新验证），`/api/*` 保持 `no-store`。
- 性能：静态文件内存直出；总览仅在 `document.visibilityState === 'visible'` 且停留在总览时每 10 秒拉取，`pollBusy` 防重入；运行日志仅在页面可见且停留在日志页时每 3 秒按 `since` 增量拉取，切走 / 隐藏 / 会话失效立即停；插件目录、Schema、系统配置按进入页面与保存后的 revision 拉取，不参与高频轮询。帮助页只在进入、点击刷新或顶部刷新时请求一次，不轮询；图片命中 `logier.help` 的成品图缓存时直接复用，冷路径由 `p.flows` 单飞，两个并发控制面请求也只触发一次渲染。本期不新增 SSE，因此没有额外的常驻连接或协程；`WriteTimeout=30s` 语义不变。
- 可折叠侧栏（阶段 M，阶段 N 重做为悬浮胶囊）：桌面端（`> 900px`）品牌区提供「收起 / 展开侧栏」按钮（`aria-label` + `aria-expanded`），状态写入 `html[data-sidebar]` 并持久化到 `localStorage` 的 `otonashi.control.sidebar`，零内联 `style`。`<= 900px` 与 `390×844` 忽略折叠态，维持原有横向响应式导航。
- 左贴边悬浮胶囊侧栏与全站微动效（阶段 N）：
  - 桌面端 `.sidebar` 统一 `position: fixed; top: 50%; transform: translateY(-50%)`，展开/收起只插值 `left` / `width` / `height` / `padding` / `border-radius`（`340ms cubic-bezier(0.22, 1, 0.36, 1)`，胶囊几何带极轻微弹性），避免 `sticky <-> fixed`、`calc() <-> auto` 的一帧瞬移；宽屏用 `@media (min-width: 1561px)` 给出纯 `calc(50vw - 758px)` 起止值保证 `left` 可插值。
  - 折叠态为**左贴边、垂直居中的竖向悬浮胶囊**（`left: 10px`、`width: 56px`、`height: 380px`、`border-radius: 999px`），内含 7 枚图标：展开按钮、发丝分隔线、5 枚页面导航图标（总览 / 插件与配置 / 帮助 / 系统配置 / 运行日志，含 `插件与配置` 迷你角标）、发丝分隔线、主题切换图标；点击胶囊外壳空白处同样顺滑展开。`@media (max-height: 424px)` 时回落为 `max(350px, calc(100vh - 44px))`，保证 5 项在极矮窗口仍完整可见。`<= 900px` 忽略折叠态；`<= 560px` 的导航改为等宽五列、图标在上短标签在下，390px 下五项全部可见且不横向滚动。`.shell` 用 `padding-left`（`296px → 84px`）同步让位，任何桌面视口下工作区都不与胶囊重叠、无横向溢出；展开态与移动端功能一项不缺。
  - 动效：切页入场（`viewEnter`，仅真实切页触发，`patchOverview` / `reloadHelp` / 搜索重绘不重播）、配置弹窗与确认框入场（仅新挂载触发，弹窗内原地更新不重播）、`.is-closing` 退场（`animationend` + 220ms 兜底定时器，幂等收尾，新挂载前先清理仍在退场的旧节点）、按钮与导航项 `:active` 轻压；全部只走 `transform` / `opacity`，并受 `prefers-reduced-motion: reduce` 全局保护。
  - 顺手修复总览 `系统视图` 预览列宽：`minmax(96px, 0.72fr) minmax(0, 1.48fr) auto` + 值列单行，`render.url` / `onebot.url` 在 `1280×760` 及以上完整单行展示。
- 总览口语化命名、真实「消息总数」与看板级可编辑卡片（阶段 O）：
  - **阶段 1（去黑话）**：总览默认文案改为 `事件总数`（原「分发器吞吐」）、`渲染延迟`（原「Render 探活」）、`指令统计`（原「触发脉冲」）、`运行概览`（原「运行边界」）；系统配置页分组标题 `'基础与运行边界'` 等既有锚点不变。
  - **阶段 2 后端**：`internal/dispatch` 新增 `messages atomic.Uint64` 与 `MessagesCount()`，仅在 `Dispatch` 成功入队处（紧邻 `delivered.Add(1)`，队列满丢弃不计）且 `evt.PostType == "message"` 时自增；`notice` / `request` / `meta_event` 心跳不计入但仍计入 `DeliveredCount()`。热路径只有一次条件判断与一次原子自增，不新增锁、阻塞、日志 IO 或分配。经 `observability.DispatcherStatus.MessagesTotal` → `App.statusSnapshot()` 透出到只读 `/status` 与 `GET /api/overview` 的 `dispatcher.messages_total`，同样是脱敏整型计数。
  - **阶段 2 前端**：总览 9 张固定卡片（顶排 `onebot`/`traffic`/`render`/`triggers` + 面板 `stats`/`plugins`/`accounts`/`system`/`summary`）进入「编辑看板」模式后支持自定义标题（1..24 字符，空串失焦回退默认）、显示/隐藏（隐藏区一键恢复，全部隐藏时有引导卡）、调整顺序（顶排 `↑/↓` 与拖拽；面板 `↑/↓` 与 `←/→` 跨栏，另支持拖拽）以及统计口径切换——`traffic` 可在 `events`（`delivered_total`）与 `messages`（`messages_total`，副标题带「全部事件 M」）间切换，未自定义标题时默认名随口径联动（`事件总数` ↔ `消息总数`）；`render`（延迟 ↔ 累计渲染次数）与 `triggers`（触发总量 ↔ 失败数）提供同款副口径。顶排网格列数随可见卡片数自适应（`data-cols`）。
  - 配置持久化在 `localStorage` 的 `otonashi.control.overview_board`（`v: 1` + 字段白名单校验 + 全程 `try/catch`，损坏 JSON / 未知 id / 缺省卡片都平滑补全）；总览 10 秒 `patchOverview()` 在编辑态或焦点位于标题输入框时**不覆写 DOM**，只更新内存态，退出编辑态后再整体刷新；排序、显隐、拖拽高亮与列数自适应全部走 CSS 类或 `dataset`，零内联 `style`。非编辑态不新增整行工具条，`1280×760` 默认仍一屏。
- 全站 60–120fps 丝滑重构（阶段 P）：
  - **统一动效变量**：`--ease-fluid` / `--ease-spring` / `--dur-morph: 400ms` / `--dur-micro: 190ms`；侧栏外盒、工作区让位与内部编排共用同一套曲线与节奏。
  - **侧栏收放编排（不再第 0 帧 `display: none`）**：折叠态隐藏块改为 `opacity` + `transform: translateX(-6px)` + `pointer-events: none` + `max-height` + `visibility` 的双向编排——收起时前 `0–110ms` 淡出微移后才脱离布局，展开时外盒先撑开、内容在 `~120ms` 延迟后淡入落位；过渡属性写在**目标态**规则上，纯 CSS 即可双向编排。5 枚导航图标横向定锚（展开/折叠都保持 `flex-start` + 相同左内距），`.nav__count` 统一绝对定位到右端，`.sidebar__toggle` 用可过渡外边距从右端滑到居中；折叠静止态仍严格只有 7 枚可见可点击图标，其余 `visibility: hidden` + `pointer-events: none`（天然不可聚焦）。
  - **合成卫生**：`.panel` / `.pulse-card` 加 `contain: layout style`；收放期间由 JS 挂 `data-sidebar-morphing="1"`（`transitionend` 目标守卫 + 900ms 兜底定时器清理），期间停掉卡片内部无关竞争过渡并只在动画窗口内给侧栏 `will-change`。
  - **看板与套件 FLIP（Web Animations API）**：`flipOverviewChange` / `flipPluginList` 先记录 `[data-board-card]`（或 `[data-suite-card]` / `[data-suite-row]`）坐标，重绘后用 `element.animate()` 驱动 `transform` 位移补间；新出现的卡片用 `opacity + scale(0.94) translateY(8px)` 淡入；`board-metric` 只对目标卡片数字与副标题播放一次 `metricRefresh`；刚展开的套件子项播放 `suiteChildrenEnter`。WAAPI 是唯一允许的非 CSS 类动效通道，只驱动合成器层 `transform` / `opacity`，不触碰 `.style` 与内联 `style`，不违反 `style-src 'self'`；`reduced-motion` 下全部跳过直接落位。
  - **切页去闪屏**：`switchView` 引入 `navSeq` 防竞态序号与 `120ms` 延迟 loading 阈值——本机回环通常 2–10ms 返回，直接平滑换入，全程不闪「正在切换到…」加载卡；只有超过阈值才展示占位。`playViewEnter` 升级为 `translateY(10px) scale(0.996) → none`、`250ms`。
  - **`animationend` 冒泡守卫（全局）**：`playViewEnter`、配置弹窗与确认框的 `.is-closing` 收尾都校验 `event.target === container`，杜绝子元素动画冒泡误触发提前清理。
  - **不变量**：最终静止几何不变（展开 `250px`、折叠 `left: 10px` / `56×380` / `999px` / 恰 7 枚图标、`workspace.left > sidebar.right`、`1280×760` 一屏、移动端忽略折叠态）；全站零 `.style`、零内联 `style`、零 `window.confirm`。
- 胶囊静态排版归位与收放平滑（阶段 P 热修）：折叠态隐藏块在 `110ms` 收紧拍把 `margin` / `padding` / `min-height` / `border-width` / `flex` 一并归零，`.brand` 显式覆盖 `.sidebar__brand-row .brand` 权重；折叠态 `.sidebar` 恢复 `justify-content: center`、品牌行收 `gap: 0` 并居中、`.sidebar__toggle` 改 `margin: 0 auto`；`.nav__count` 折叠态覆盖为 `top: 2px` / `right: 4px` / `transform: none`（不再压在图标几何中心）；桌面块补回 `.sidebar__hairline` 的 `display: block`（阶段 P 漏项，胶囊两条分隔线此前未渲染），折叠态 hairline / compact 还原 `flex: 0 0 auto`。收放自由空间改为方向不对称：收起方向 `.sidebar__spacer` 不再用 `max-height: 0` 夹紧而让 `flex-grow` 随 `--dur-morph` 平滑降到 `0`，展开方向立即恢复吸收（`flex-grow 0s linear 0ms`），实测收起方向顶部按钮 / 导航图标 / 主题图标的孤立突变降到 `0 / 0 / 0`（严格字面版为 `197.7 / 169.7 / 213.3`），帧间隔不变（空闲 / 收起 / 展开中位均 `16.7ms`）。
- 总览「主机资源」监控卡（阶段 Q）：
  - **采集契约**：新增只读 `GET /api/host`（需鉴权、`Cache-Control: no-store`、未登录 `401`），`GET /api/overview` 同步带 `host` 字段，保证总览首帧即渲染主机卡片、无请求瀑布流。字段：`cpu`（型号 / 逻辑核数 / 活跃核数 / 整体与每核使用率 / `load_avg`）、`memory`（总量 / 已用 / 空闲 / 其他已用 / 音无进程 RSS / 使用率）、`process`（PID / Go 版本 / 平台 / RSS / 堆 / 协程 / GC 次数）、`sampled_at`。
  - **零依赖、零子进程**：`go.mod` 不新增任何依赖；Windows 侧只用标准库 `syscall` 调 `ntdll.dll` / `kernel32.dll` / `advapi32.dll`（每核 `NtQuerySystemInformation(SystemProcessorPerformanceInformation = 8)`，**`KernelTime` 已含 `IdleTime`，故 `busy = (Kernel − Idle) + User`**；核心数组异常回落 `GetSystemTimes`；内存用 `GlobalMemoryStatusEx`；进程 RSS 用 `K32GetProcessMemoryInfo(GetCurrentProcess())`），Linux 侧只读 `/proc/stat`、`/proc/loadavg`、`/proc/cpuinfo`、`/proc/meminfo`、`/proc/self/statm`，其余平台优雅降级。**严禁** `wmic` / `powershell` / `cmd` 等外部子进程。
  - **安全边界**：不改未鉴权 `/status`（`6061`）口径；**严禁**暴露计算机名、用户名、可执行路径、启动命令行、环境变量与 MAC/IP。采集器只由 `*control.Server` 持有，`control.enabled == false` 或 `DisableBuiltinPlugins`（bench 基线）时根本不创建——零采样、零锁、零分配、零常驻 goroutine（`Server.Start()` 内同步采一次 CPU 基线）。
  - **节流与抖动保护**：`Snapshot()` 在 `sync.Mutex` 内按 `400ms` 最小间隔节流，窗口内复用缓存快照；零增量 / 时间逆转 / 超 100% 分别按 `0` / `0` / `100` 处理，`other_used_bytes` 防无符号下溢。
  - **看板接入**：`host` 是第 10 张可编辑卡（4 状态卡 + 5 主体卡 + 1 主机卡），默认标题 `主机资源`，用独立字段 `hostPosition: 'top' | 'bottom'` 表达整块位于主体区上方或下方（旧缓存平滑补齐 `'bottom'`）；编辑态支持改名、`×` 隐藏 / 已隐藏栏恢复、`↑` / `↓` 在上下位之间切换，沿用阶段 P 的 FLIP 滑移与 `localStorage` 持久化。
  - **排版与零内联样式**：全宽三栏（桌面 3 等分、`≤1180px` 两列、`≤720px` 单列）——`CPU 使用率`（SVG 圆角进度条 + 每核热力方块，`data-heat="0..5"` 驱动双主题配色，高负载反白）、`内存使用`（同一 `<svg viewBox="0 0 100 6">` 内的「音无进程 RSS 段 + 其他已用段」双色叠层条 + GB/MB 自动图例）、`运行进程`（`PID` 胶囊 + RSS / Go 堆内存 / 协程·GC 三行）。宽度只写 SVG `width` / `x` **属性**，填色只走 CSS 类与 `data-heat`，**零 `.style`、零内联 `style="..."`**。
  - **刷新节奏**：独立 `4500ms` 轻量轮询只打 `/api/host`（不触发 go-render 探活），仅在已登录 + 页面可见 + 停留在总览 + 未打开设置 + 非看板编辑态 + 焦点不在标题输入框时发起；卡片「刷新」按钮立即拉一次并原地更新数字、SVG 宽度与 `data-heat`，不重建整卡、不重播 `viewEnter`、不抢焦点；切走总览或页面隐藏立即停止请求。
  - **首屏口径**：默认配置下 `1280×760` 首屏仍完整保留 Hero + 4 张状态卡 + 主体 `.split-grid`，主机资源卡位于折叠线以下（下滚可见），`1440×900` 可在首屏看到大部分或全貌——本阶段取代阶段 P「`1280×760` 默认总览 `scrollHeight <= 760`」这一条不变量。
- 真·锅巴（Guoba）分栏设置弹窗与掩码收口（阶段 R）：
  - **左竖向子功能栏**：组合插件套件（洛琪插件 14 项 / 网页解析 / GitHub）不再把 14 颗子功能药丸糊成两排占在表单头顶，改为固定约 `218px` 宽的 `.config-sidenav` 竖排导航（中文名 + 状态点 + 微弱计数），右侧 `.config-content` 独立滚动，顶部与底部操作栏不跟着滚走；`<= 900px` 收敛为顶部横向滚动条，绝不挤压右区产生横向溢出。独立单插件与 1–2 项开关轻插件保留 `.config-sheet--compact` / `--switch` 的轻巧尺寸。
  - **砍掉前半屏废话**：`.config-head` 只留中文标题 + 一行副标题 + 状态点 + 可选紧凑临时启停 + `×`；原先 5 颗徽章下沉到页脚小字。`.config-context`（蓝色大横幅）与 `.layer-note`（灰色大横幅）**整体移除**；`默认层 / 用户层 / 群组层` 与群组选择器合并进顶部仅约 `42px` 高的单行 `.config-toolbar`，打开「共享图库」或「网页自动解析」时视口上半屏直接露出第 1~6 个核心表单项。底部 `.config-foot` 吸底：左轻量元信息、右 `清空本层` / `取消` / `保存并热更新`。
  - **高密度设置行**：一栏一行，标题 + 淡灰键名在左、`已覆写` / `继承中` 点标与 `↺ 恢复继承` 在中、控件在右；每项下方最多一行浅灰简介（`.field__help`），**彻底删除**与描述重复的提示小字。布尔字段换成拨动 Switch（轨道 + 圆形滑块，`160ms` 平滑位移）：继承态展示当前生效值并标 `继承中`，点击即写入本层显式覆写，`↺ 继承` 撤回覆写。列表 Tag 编辑器渲染真实条目、支持单条 `×` 删除与逐条追加，`.tag-add .btn` 强制 `white-space: nowrap; flex-shrink: 0;` 根治 `[添加]` 竖折成「添\n加」。真密文输入末尾配一枚 `👁` 显隐切换（旧密文仍以 `***` 占位保护）。
  - **掩码收口（真凭据 vs 普通路径/图源）**：`secret: true` 的用途收窄为**真凭据**。`logier.illustration` 的 `illustration_dir` / `sources` / `illustration_urls` / `avatar_source` 与 `memes.core` 的 `base_url` 改为**普通可见**，描述同步改成一行简明说明；`webpage` 的 `proxy_url` **保留 `Secret: true`**（出站代理常带 `user:pass@`），`control.token` / `onebot.access_token` / `render.auth_token` 等一切真凭据仍严格 `***` 掩码 + 只写不读回。**依然严禁任意文件浏览器**：不新增目录列举、文件浏览或按路径代理端点，管理员仍手打路径。
  - **URL 内嵌凭据兜底**：普通可见的字符串 / 列表字段若形如 `scheme://user:pass@host`，GET 只把 **userinfo** 掩成 `***`（`https://***@host/path`），主机名 / 路径 / 查询原样保留；`./data/illustrations`、`D:\pics`、`https://api.example.com/img` 一律不掩码。PUT 带回带 `***` userinfo 的值时服务端用该层已存值的 userinfo 还原，**且仅在 host 完全相同时才还原**（改了 host 就不还原，避免把密文挂到另一个目的地），绝不把 `***` 写回磁盘。
  - **不变量**：全站 `.js`（含注释）零 `.style`、零内联 `style="..."`、零 `window.confirm`；`#config-overlay` 原地切换（切子功能 / 切层 / 增删 Tag / 启用停用时不销毁重播入场动画）；`confirmDialog` 内置确认框与 `.is-closing` 幂等退场；四层覆盖语义、群组 selector 整体提交与保存后原地刷新逻辑不变。
- 插件设置两层化收口：全局配置 + 分群覆盖（阶段 S）：
  - **为什么改**：`internal/pluginconfig.Layers` 的覆盖顺序是 `Schema 默认 -> defaults -> user -> groups`，其中 `defaults` 与 `user` **都是无条件生效的全局 map**，根本不存在 QQ `user_id` 维度。把两个全局 map 拆成「默认层 / 用户层 / 群组层」三个 tab 会让人误以为「用户层是按 QQ 用户配置」，而且三个角标里 `默认层 8` 统计的是**字段数**、`群组层 0` 统计的是**群规则数**，量纲混用。
  - **两层视图**：层级标签精简为 **2 枚**——**`全局配置`**（阶段 V 起角标显示 `已设 N / M 项`：`N` 只统计 `{ ...defaults, ...user }` 中真实存在的 Schema 键，`M` 为 Schema 字段总数）与 **`分群覆盖`**（角标 `N 群`，统计 `Object.keys(groups).length`），两个角标都带明确单位。左侧子功能计数显示 `M 项`、页脚显示 `共 M 项`，三处均说明总量口径；历史遗留的不透明键不计入 `N`，不会出现 `已设 10 / 9 项`。**全部 `.js` 资产不再出现「默认层 / 用户层 / 群组层」字样，也不再出现 `data-layer="user"`**；提示语改为「对所有群与私聊生效；未改动项使用默认预设」与「按选择器逐群覆盖全局配置」（完整覆盖顺序保留在 title 属性里，`GROUP_ORDER_NOTE` 同步改为 `覆盖顺序：default → 账号:default → 群号 → 账号:群号`）。
  - **统一工作副本**：新增单一 helper `layerWorkingCopy(data, layer, selector)`，`loadConfigFor` / 切层 / 切群 selector / 新增 selector / 保存后 `reloadConfig` 全部走它——`global` 层取 `{ ...(data.layers.defaults || {}), ...(data.layers.user || {}) }`，`groups` 层取 `deepClone((data.layers.groups || {})[selector] || {})`（`reloadConfig` 不再直接读 `data.layers[config.layer]`，避免 `global` 时取到 `undefined`）。
  - **字段状态文案各安其位**：`全局配置` 下未自定义显示 `预设` 且不显示重置按钮，已自定义显示 `已自定义` + `↺ 恢复默认`；`分群覆盖` 下未在本群覆盖显示 `继承中` 并弱标注真实来源（`来自全局配置` / `来自分群 default` / `来自默认预设`），已在本群覆盖显示 `已覆写` + `↺ 恢复继承`。底栏清空按钮与确认框文案随视图动态切换（`恢复默认` / `清空当前规则`）。
  - **修掉分群覆盖下列表 Tag 的继承编辑缺陷**：原先在分群视图查看一个尚未单独覆写的列表字段时，界面显示继承的条目，但 `addTag` / `removeTag` 从 `working[key] || []` 起手——「添加」会把继承列表整体覆盖丢光、「×」点继承条目毫无反应。现在增删前先把 `effectiveInfo(field).value` 浅拷贝进工作副本，**其余继承项原样保留**。
  - **后端零破坏收口**：`PUT /api/plugins/{id}/config` 新增显式可选字段 `promote_user_to_defaults`（`omitempty`）。**未传或为 `false` 时 `mergeLayers` 原有语义一字节不变**，既有 `defaults` / `user` / `groups` JSON 结构、`internal/pluginconfig` 解析逻辑与 `config.example.yaml` 全部不动。传 `true` 时：参数校验拒绝「缺 `defaults`」或「同时传 `user`」的歧义组合（400 `invalid_settings`）；把 `existing.User` 中**已声明于 Schema 的字段**覆盖进 `defaults` 基线（`user` 覆盖 `defaults`，与运行时一致，不透明键不混入）后执行常规 `applyLayer`；再把 `merged.User` 里的 Schema 键（含密文）全部清除，只留遗留不透明键，为空则置 `nil`（`filestore.go` 落盘时自动省略 `user:` 节点）。
  - **安全后果**：旧 `user` 里的 `Secret: true` 密文（如 `proxy_url`）在本次留空或传 `"***"` 时从基线安全继承进 `defaults`——**既不丢失也不泄露**；带 `user:pass@` 的可见 URL 也按同源 host 规则正确还原 userinfo。**绝不发生「旧 `user` 悄悄继续压住新 `defaults`」或「保存后把旧 `user` 中的密文丢掉」的事故。**
- 日/夜主题切换动效与日月双态图标（阶段 T）：
  - **双态图标**：折叠胶囊底部的切换钮原先是一枚静态的「带点月亮」（`ICONS.theme`，月牙里塞 4 条小短线，`15×15px` 下缩成带斑点的「小月饼」），日间与夜间显示完全相同。阶段 T 拆成两枚几何锐利、缩小后依然一眼可辨的描边图标：**`sun`**（中心日轮 `<circle r="4.2"/>` + 8 条均匀外放射线，外径 `7.0..9.5`，`stroke-width="1.7"`）与 **`moon`**（光滑弯月 `<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>` + 右上角一枚音无小四芒星，**月面内部不再有任何斑点 / 短线**）。胶囊钮内部两枚图标居中层叠（`.theme-cycle-btn` + `.theme-icon--sun/--moon`），靠 CSS 旋转淡变交叉，**不靠切换时替换 `innerHTML`**；`title` 同步为「当前：雾白日间（点击切到深夜）」/「当前：深夜夜间（点击切回雾白）」。展开侧栏 `APPEARANCE` 卡的「雾白 / 深夜」分段按钮保持纯文字（窄屏宽度极紧凑），与「立绘 / 纯净」对称。
  - **径向扩散动效（View Transitions API + WAAPI，零内联样式）**：所有主题切换分支都把点击源元素传给 `setTheme(mode, triggerEl)`——折叠胶囊的日月钮、展开侧栏的「雾白 / 深夜」药丸、登录卡的「雾白 / 深夜」药丸，**圆波都精准从用户手指点下的那个按钮中心扩散**。圆心取按钮 `getBoundingClientRect()` 的视口中心（缺省回落视口中心），半径 `Math.hypot(Math.max(x, innerWidth - x), Math.max(y, innerHeight - y))` 铺满最远四角；`::view-transition-new(root)` 的 `clipPath` 由 WAAPI 驱动，时长 `460ms`、缓动 `cubic-bezier(0.22, 1, 0.36, 1)`（与全站 `--ease-fluid` 一脉相承）。浏览器默认的 `fade-in/fade-out` 被关掉（`animation: none; mix-blend-mode: normal`），只保留我们的径向圆波。
  - **截帧冻结守卫（极其关键）**：切换期间给 `documentElement` 挂 `data-theme-vt="1"`，CSS 临时把全站（含 `::before` / `::after`）的 `transition-duration` 置为 `0s !important`。`.ambient__portrait`（`opacity 240ms, filter 240ms`）、`.nav__item`、`.icon-btn`、`.atmosphere-switch__btn` 与 `.theme-icon` 自身都带 CSS 过渡；不冻结的话新快照会截到渐变的第 0 帧（旧色 / 旧图标），导致圆波扫完后又突兀二次跳色。冻结后新快照 100% 精准捕获终态色彩、立绘明暗与目标日/月图标；单帧合成层的 `clipPath` 完全不重算任何 `backdrop-filter`。
  - **保护与降级**：点已激活的主题只同步存储并应用、**不重复播整屏闪动**；`prefers-reduced-motion: reduce` 或页面不可见时直接同步切换、零动画零延迟；快速连点时安全 `skipTransition()` 上一次并清空残留标记。浏览器不支持 View Transitions 时走 `data-theme-fading="1"` 降级通路，只对 `body`、`.ambient::after`、`.ambient__aurora`、`.ambient__portrait` 做 `240ms` 温和交叉过渡，**绝不给 `.panel` / `.pulse-card` 常驻色彩过渡**。
  - **不变量**：全站 `.js`（含注释）零 `.style`、零内联 `style="..."`、零 `window.confirm`；阶段 P 热修锁住的胶囊图标几何对齐与 `15×15px` 图标尺寸不变（阶段 Y 后为 7 枚 / `56×380`）；侧栏收放动效不退化（rAF 帧间隔中位仍贴近 `16.7ms`）。
- 侧栏收放毛玻璃连续性（阶段 U）：
  - **问题**：阶段 P 在 `data-sidebar-morphing="1"` 窗口内把 `.sidebar` / `.panel` / `.pulse-card` 的 `backdrop-filter` 停掉并替换为 `--morph-*-bg` 近不透明底色（alpha `0.90–0.94`）。实测透出量从 `52%~68%` 压到 `6%~10%`，深夜主题卡片明显变黑、雾白主题遮蔽加深；`.pulse-card` 本来没有 `backdrop-filter`，对它停模糊是空操作。
  - **修复**：删除三层补偿色与窗口态 `backdrop-filter: none` / 背景替换，收放全程保留静止态的 sheen + 半透明底色 + `blur(var(--blur-panel))`；`.pulse-card` 不再参与背景或模糊窗口规则。窗口内仅对 `.sidebar` / `.panel` / `.system-group` 加 `will-change: backdrop-filter`（侧栏同时保留几何提示），动画结束即撤销，不引入常驻背景 / 颜色过渡。`.system-group` 不改成补偿色，保持系统配置页既有毛玻璃。
  - **窗口收口**：`markSidebarMorphing()` 使用单一 `transitionend` 处理器，`clearSidebarMorphing()` 同时 `removeEventListener`、清 `data-sidebar-morphing` 与定时器；兜底时长按侧栏 `transition-duration + transition-delay` 最长值加 `80ms` 计算，不再固定 `900ms`。`prefers-reduced-motion: reduce` 下下一任务立即清理；快速连点、反向过渡与属性未变化均不会累积监听器或长期停在窗口态。
  - **不变量**：静止态 / 强制窗口态的 `.sidebar` / `.panel` / `.pulse-card` 计算背景、sheen、模糊逐项一致；不改 `/api/system`、鉴权、只读 / 脱敏语义与严格 CSP；零 `.style`、零内联 `style="..."`、零 `window.confirm`。验收以真实无头 Chromium 双主题 × 多视口、静止 / 窗口同位对比与 80/200/380ms 中途帧、rAF 帧率与 5 次快速连点收口为准。
  - **实测（2026-12-09）**：桌面四视口 × 双主题静止 / 强制窗口态计算样式一致，真实收放中途帧保持半透明与模糊，`390×844` 移动端无横向溢出；rAF 中位帧间隔 `6.1ms`（约 `164fps`），与阶段 P 同机中位持平；5 次快速连点与减动效下窗口标记均清空，`transitionend` 监听器无残留。
- 插件设置计数口径、中文标题与占位词（阶段 V）：
  - **计数三处对齐**：全局配置 tab 从裸 `7 项` 改为 **`已设 7 / 9 项`**；`9` 是 `logier.illustration` 的 Schema 字段总数，`7` 是其中在 `{ ...defaults, ...user }` 里真实存在的键，历史遗留键不计入。左侧「共享图库」从 `9` 改为 `9 项`，页脚从 `9 项` 改为 `共 9 项`，全自定义 / 全预设分别显示 `已设 9 / 9 项` / `已设 0 / 9 项`；`分群覆盖` 仍为 `1 群`。
  - **行内状态不倒退**：字段仍按层显示 `已自定义` / `预设` / `继承中` / `已覆写` / `↺ 恢复默认` / `↺ 恢复继承` 与 `来自全局配置` / `来自分群 default` / `来自默认预设`；`👁` 仍只切换 `type=password/text`，密文 `value` 保持空、不回读。
  - **全局占位统一「预设」**：新增 `layerBaseLabel()`，全局层的枚举、列表、数字、密文与文本占位分别改为 `预设 · …` / `预设列表为空` / `预设（无值）` / `预设 · 已设置，留空保持` / `预设 · …`；分群层继续使用 `继承 …`，不误伤既有覆盖语义。
  - **标题不再孤字**：`.field__title` 使用 `flex: 0 0 auto; max-width: 62%`，中文标题 `white-space: nowrap; word-break: keep-all; overflow-wrap: normal`，长 YAML key 继续 `overflow-wrap: anywhere` 并在标题列内换行；`<= 900px` 的整行标题规则补 `max-width: none`。`logier.illustration` 9 个字段在 `1440×900` / `1280×800` / `1280×760` / `1024×700` 均单行不越界。
  - **边界**：只改控制面 JS/CSS、UI 契约测试、ADR 与 README；不改 Go 后端接口、配置写入、鉴权与 secret 掩码；全站零 `.style` / 零内联样式，阶段 U 的侧栏收放毛玻璃连续性不受影响。
- 插件设置弹窗的注册规则区（阶段 W）：
  - **位置与数据源**：在配置工具栏（全局配置 / 分群覆盖）之后、Schema 字段列表之前，插入默认收起的「规则 N 条」区。数据直接取 `GET /api/plugins` 已返回的 `rules[]`（`description` / `event` / `pattern` / `permission`），`loadConfigFor` 缓存的 `state.config.plugin` 已带完整规则，**不新增后端接口、不改返回结构**。
  - **为什么不做第三个 tab**：`.layer-tabs` 的语义是「配置范围」，规则是另一种内容；单独加 tab 会破坏 tablist 语义，且该 tab 下的保存 / 恢复默认没有意义。规则区放在工具栏下方、字段上方，默认折叠即可被发现，也不占首屏高度。
  - **文案与行结构**：summary 保持「规则 N 条」，不写「指令 N 条」——规则同时包含 `message`、`notice`、`request`，summary 必须与内容一致。每行仍以中文说明为主、原始正则等宽展示、`id · 权限` 为元信息；不把正则反推成命令。`includeTech` 固定 `false`，不重复能力徽章。
  - **空态**：`state.config.plugin` 为 `null`、共享配置插件（如 `logier.illustration`）或无规则插件时，复用组件返回空串，不出现空「详情」壳子；共享配置行为不变。
  - **样式与窄屏**：只对 `.config-content > details.rules` 增加局部底色、细边、内边距与规则列表分隔线，插件列表页的 `.rules` / `.rule-row` 不动；窄屏规则行改单列、事件徽章左对齐，长正则继续 `overflow-wrap: anywhere`，不横向溢出。`--compact` / `--switch` 弹窗由 `.config-content` 自身滚动。
  - **不变量**：不改任何 Go 后端、四层配置语义、鉴权与脱敏；全站 `.js`（含注释）零 `.style`、零内联 `style="..."`、零 `window.confirm`；`#config-overlay` 仍原地切换，不因规则区重建入场动画。真实 Chromium 双主题 × `1440×900` / `1280×800` / `1280×760` / `1024×700` / `390×844` 验收，共享 / 无规则 / `plugin: null` 三种空态均不渲染。
- 帮助页（阶段 X）：`WORKSPACE` 第 3 项「帮助」，顶栏标题「帮助」、副标题「指令总览 · 只读渲染」。工具条写明与 `#音无帮助` 同源、只渲染不发送、默认取第一个可用账号的私聊场景，右侧保留「只读」徽章与「刷新」；元信息固定「不展示群成员」「不读取账号 ID」「失败时保留文本菜单」。图片舞台直接加载 `/api/help/card?format=image`，下方元信息显示 `PNG · 只读渲染` / `缓存命中` 或 `冷启动` / 毫秒数；加载失败时隐藏破图、展开文本兜底并显示「图片不可用」。文本兜底是默认折叠的毛玻璃 `<details>`，无图时自动展开并提升为主面板。图片与文本都来自 `logier.help` 的同一主菜单模型，账号/群可见性仍按合成上下文判定，不回显账号 ID 或群成员。
- 运行日志页（阶段 M，阶段 Y 恢复入口）：`WORKSPACE` 第 5 项「运行日志」，顶栏标题「运行日志」、副标题「进程内存运行日志（已脱敏 · 只读）」。级别筛选、关键词搜索、自动跟踪、暂停 / 刷新 / 清空屏幕 / 恢复全部 / 复制日志、摘要与毛玻璃日志流均沿用阶段 M 契约；只在页面可见且停留在本页时每 3 秒按 `since` 增量轮询，切走、页面隐藏、会话失效都会立即停止，会话失效同时重置客户端状态。它与帮助页并存，帮助刷新不会启动日志轮询。
- 脱敏运行日志后端（阶段 M）：`internal/observability` 新增并发安全、有界容量（默认 256 条）的内存环形 `LogBuffer` 与同时写 `os.Stderr` 与缓冲的 `slog.Handler`（正确传递 `WithAttrs` / `WithGroup`）；**仅当** `control.enabled && !Options.DisableBuiltinPlugins` 时挂载，其余装配（含 `Otonashi-bench` 基线）零缓冲区、零额外锁、不新增 goroutine。写入即脱敏：凭据键名（`token`/`secret`/`password`/`passwd`/`authorization`/`cookie`/`login_code`/`credential`/`api_key`/`apikey`/`access_key`，大小写不敏感包含匹配）值替换 `***`；`account`/`account_id`/`self_id`/`user_id`/`group_id`/`qq` 与 OneBot 自检的 `expected`/`got` 在值为纯数字时按首尾保留掩码；键名含 `url`/`endpoint`/`proxy` 或文本含 `http(s)/ws(s)://` 时剥离 userinfo 与 query；键名 `path`/`file`/`dir`/`workdir`/`script`/`config`/`python` 或文本含盘符/Unix 绝对路径时只保留末级文件名（`[path]/<basename>`）；文本中的 `Bearer <xxx>`、`token=<xxx>`、`code=<xxx>` 掩码；单条消息与属性值裁剪到 ≤320 rune。`key`（`memes` 表情模板名）、`method`（登录方式枚举）与平台内容 ID 不脱敏。缓冲只保留 `>= INFO`，DEBUG 不入库不出 API。控制面**不读任何磁盘日志文件**，也不提供按路径读取或目录枚举。

### 启动与访问

生产默认仍是 `control.enabled: false`，未启用时没有监听端口、没有控制面协程。需要本机使用时，在显式配置文件中开启：

```yaml
control:
  enabled: true
  listen: "127.0.0.1:6060"
  token: "replace-with-a-random-token"  # 或用 OTONASHI_CONTROL_TOKEN 注入
```

重启 Otonashi 后，用本机浏览器打开 `http://127.0.0.1:6060/`，输入同一 token；或在 QQ 私聊向 Bot 发送 `#音无登录` 直接用一次性链接进入。正常重启不需要重新登录，除非修改了 `control.token`。控制面只允许回环地址；如需远程访问，必须自行加 HTTPS 反向代理并另写 ADR，不能直接把 `listen` 改成 `0.0.0.0`。

控制面关闭收口（2026-12-15 第四批）：`App.stopControlServer()` 返回 `server.Close()` 错误，`App.Run` 将其并入 `runErr`（`stop control plane: ...`），`App.Close()` 将其并入 `closeErr`，不再静默丢弃；`App.Close()` 在 `controlMu` 下置 `controlClosed`，若并发或晚到的 `startControlServer()` 在 `control.Start` 返回后发现已关闭，会立即关闭刚创建的监听并返回 `control plane is closed` 错误，防止端口逃逸；仅测试单独走 `startControlServer`→`stopControlServer` 时保持原可重入语义。配置版本冲突弹窗改为自然中文“获取服务端当前配置内容并替换当前表单”，不向界面暴露 `revision`/`layers` 源码字段名。

### 配置写入边界

- 只有启动时显式提供的 `-config` 路径可写；内存配置、测试与 bench 一律返回 `no_config_file`，不猜默认文件名。
- 写回只替换 `plugins.settings.<pluginID>` 子树，其余键、注释与未修改的值保持不变；临时文件与目标同目录、权限 `0600`，先 `config.Load` 全量校验，再 `os.Rename`；上一份干净文件写入 `<path>.bak`。
- 校验失败不落盘；`Registry.Replace` 失败会把文件恢复为原字节，旧快照不变。
- 并发写由 `FileStore` 串行化，每次重新读取文件再改目标子树，因此两个并发 PUT 不同插件不会互相丢层；`App.ReloadPluginSettings` 与网页保存共用 `settingsMu`，避免 `#重载配置` 在读旧文件后把旧快照覆盖回去。
- **同快照读取、`group_patches` 与 `409 revision_conflict`（2026-12-15）**：`GET /api/plugins/{id}/config` 经 `pluginconfig.Registry.LayersWithRevision` / `SettingsService.LayersWithRevision` 从同一不可变快照返回 `layers` 与 `revision`（不再分两次读取）；`PUT` 的 `layersRequest` 新增可选 `group_patches` 与 `expected_revision`。`group_patches` 保留 `existing.Groups` 中未提及的其它 selector，对每个 selector 复用 `applyLayer`（值 `null` 视作 `{}`，清除非密文 Schema 键、保留密文与未知不透明键；结果为空则删除该 selector），与 `groups` 整表替换互斥（混传返回 `400 invalid_settings`），非法 selector 仍在写锁内经 `pluginconfig.New` 校验且不落盘。`expected_revision` 在 `UpdateLayers` 写锁回调最前校验（回调收到同快照的当前层与版本号），与当前版本不一致立即返回 `409`、错误码 `revision_conflict`，不写 YAML、不生成 `.bak`、不发布新快照；相同版本并发 PUT 恰好一个成功其余 409。前端 `app-modals.js` 分群保存只发送 `{ group_patches: { [selector]: cleaned }, expected_revision: config.data.revision }`（不再整表回传 `groups`），全局保存同样携带 `expected_revision`；遇到冲突先解除保存按钮锁定，再弹出内置 `confirmDialog` 引导「加载最新版本」（`loadPlugins()` + `reloadConfig()`）或「保留草稿」（保留 `dirty` 与已填表单项），严禁原生弹窗。
- `PUT` 的层语义：`defaults`/`user`/`groups` 缺省（nil）表示不动该层；非 nil 时按表单语义替换 schema 字段（缺省即删除），但 Secret 缺省/空串/`***` 保留原值，secret list 的 `["***"]` 或空列表也保留原值，schema 之外已存在的结构化键（如 `logier.customapi.commands`、`logier.emojihub.blacklist`）原样保留。`GET` 只回显 schema 声明过的字段，未知键保留在文件中但不出现在响应里，避免未声明凭据直出。
- `restart_required`：OneBot 连接、账号路由、反连监听、存储后端、全局 Policy、`observability.status_addr`、`control.listen/token` 都必须重启；只有 `plugins.settings` 与单插件启停是热生效。

### 插件配置 Schema

插件可实现可选接口 `sdk.ConfigSchemaProvider`（`ConfigSchema() sdk.ConfigSchema`），声明 `string/int/float/bool/list/enum` 字段、默认值、枚举、数值范围、标题/说明与 `Secret`。sdk 只提供声明类型与 `ConfigSchema.Validate()` 的结构自检；值校验、掩码与合并由控制面统一执行。未声明 schema 的插件仍可运行，但控制面拒绝写入其配置；`miao.profile` 是环境变量驱动，返回空 schema 并显示为只读。

已补齐 schema 的插件：`rconsole`、`logier.poke/sign/jrys/marry/suangua/tarot/help/cpmaker/welcome/exit/hello/emojihub/customapi`、`deer.core`、`webpage`、`webpage.auto`、`webpage.github`、`memes.core`、`stats`、`miao.profile`。`logier.illustration` 不是插件，已作为显式注册的「共享资源配置」接入控制面（`kind: "shared"`、`manageable_lifecycle: false`），只读写四层 `plugins.settings`，不会调用 `Load`/`Unload`；其 Schema 只声明 `illustration.go` 真实读取的 9 个键，目录/图源/头像模板按 secret 或 secret list 掩码回显。控制面仍不提供目录浏览或任意文件读取。

### 仍有限制

- 系统配置的保存接口：`/api/system/config` 只读；需要改连接/存储/Policy 时仍改 YAML + 重启。
- 运行时启停依赖插件 `Stop`/`Start` 可重入；插件自身若在 `Stop` 中释放不可重建资源，重新启用会显式报错，且启停不持久化。
- 控制面 token 只有单密钥，没有多用户、审计日志与权限分级。
- `logier.illustration` 的“图库状态”只显示配置可写，不枚举本地目录清单或提供路径浏览器；背景展示仅通过受鉴权的 `/api/background` 返回单张随机图，不暴露本地路径或远程图源地址。
- 前端没有 SSE/WebSocket 推送，也没有历史审计、批量配置或跨实例管理；静态资源未做 gzip/brotli 预压缩，依赖反向代理或浏览器协商。

## 尚未覆盖

- 真实 SnowLuma 文字入站/回复已用受限实例确认部分用例（观察到私聊签到、私聊帮助、群早上好、两次计划外群帮助；原计划六项中三项未观察到，不能记为全部通过）；旧实例图片路径仍只验证文字降级，当前签到/帮助卡片已用 Edge 157/Tabbit 离线验证但未接入真实 SnowLuma 实例；客户端实际展示、角色数据与旧 2536 链路停用方式仍未验证；当前可见外部账号 `<secondary-bot>` 不在线。
- M0 历史日志脱敏 manifest 与 JS/Go 黄金差分；当前 `contract-replay` 只运行 `synthetic` + `static-spec` + `synthetic-complete`（decoder 6 / core 16 / B1 插件 30，共 52 例），详见 `docs/contract-replay-m0.md`。
- 磁盘插件发现、JS 宿主、更完整的账号模型、通配事件兼容及业务插件迁移；现有普通规则短路语义尚未完成 JS/Go 差分验证。M4 已落地 `builtin.system`、`logier.poke`、`logier.jrys`、`logier.sign`、`logier.marry`、`logier.suangua`、`logier.emojihub`、`logier.hello`、`logier.cpmaker`、`logier.customapi`、`logier.tarot`、`logier.help`、`logier.welcome`、`logier.exit`、`deer.core` 十五个切片；其中 `logier.poke` 的 GPT 服务未接线，`logier.poke`/`logier.emojihub`/`logier.customapi` 已支持 `emoji_library_root` 默认根与 `emoji_library_roots` 按账号覆盖的本地只读快照，但没有随包真实素材，也没有真实 21 类图库证据，`logier.customapi` 不迁移旧 `FunctionName` 正则与 `imageUrls` 远程图源，`logier.hello` 只有 Go 原创离线语料、不复刻 GPT 文案，`logier.cpmaker` 用离线卡片替代远程 CP 图片接口，`logier.tarot` 用离线三模式卡片替代 Gitee 牌面/Puppeteer/GPT，`logier.help` 已复刻原版默认主题版式、三列、图标 sprite、角色图与底纹，但未迁移 `HelpTheme.js` 的 DIY/实例主题切换；`logier.welcome`/`logier.exit` 使用离线纯文本且不迁移旧 Redis 冷却/头像，`deer.core` 的旧 Redis 迁移与真实账号接入尚未开始（好友与帮鹿已迁移）。
- 原版 `Jrys.js`/`Sign.js`/`marry.js`/`SuanGua.js`/`Tarot.js`/`EmojiHub.js`/`CustomApi.js`/`help.js`/`welcome.js`/`exit.js`/`CPmaker.js`/`Hello.js` 已完成静态源码级逐项对照，但 Node 核心及其他 12 个 logier app 尚未完成同等范围差分；本文对照不读取或迁移真实旧数据，也不构成原版运行时、真实 QQ 或完整行为对等证据。剩余功能与观测口径见 `docs/logier-migration-inventory-2026-11-16.md`；deer 已完成个人月历、群成员查看、当前群月榜、持久好友管理与帮鹿，但旧 Redis 数据迁移与真实账号接入仍未开始，不能视为 deer 全量迁移。
- 默认离线表情包仓库只有分类索引，没有图片字节；默认回复“素材暂不可用”。`plugins.emoji_library_root` 是可选默认根，`plugins.emoji_library_roots` 可把机器人账号映射到独立只读快照（显式空串表示该账号无素材）；但本仓库不随附真实 21 类素材，账号选择不等于真实图库迁移，旧 `BASE_URL`/`EmojiPath`/`SendPicRandom` 与在线下载仍未接入，不能报告为真实表情库已迁移。
- 算卦卡片与原版存在已登记差异：Go 单次完整卦文卡片，不复刻原版随机装饰图、预备消息与 10 秒撤回；JS/Go 正则对末尾换行的处理不同。
- 除 `send_msg`/`delete_msg` 外的动作等完整消息能力。
- 持久化会话、LevelDB 兼容迁移、cron 调度、媒体 worker、灰度 owner 和回滚。
- `#render` 已改用 `sdk.RenderHTMLTemplate` 做安全模板绑定，但仍是固定测试页面；业务卡片模板已由 `logier.jrys`/`logier.sign`/`logier.marry`/`logier.suangua`/`logier.help` 示范，尚未迁移更多页面与权限规则。
- M2 及后续里程碑。

## 阶段六第一、二批：插件存储、配置快照与 Redis

`Otonashi` 现在提供插件专属的 `sdk.KVStore` 和 `sdk.ConfigView`。应用默认在 `storage.path` 指定的位置创建独立 SQLite 文件；示例配置使用 `data/plugin-state.sqlite`，不会打开或改写旧 Node 数据库。存储命名空间固定为 `yzgo:<plugin>:v1`，插件只能拿到自己的范围。

- `Get` 区分不存在/过期、存储不可用、存储已关闭和调用方取消；`Set` 支持零 TTL 永久保存、正 TTL 过期，负 TTL 拒绝；返回值会复制，删除幂等。
- 插件停止后旧 `KVStore` 句柄立即失效，重新加载同 ID 后可以读取已保存的数据；停止不会清空持久化数据。
- 配置快照先完整校验再发布，失败保留旧版本。配置字段采用旧核心的浅覆盖，群配置顺序为默认、账号默认、群、账号与群；同一事件的会话、accept 和规则共用一个版本，下一事件或下一次任务看到新版本。
- `App.ReloadPluginSettings` 只替换插件设置，核心连接、权限和数据库路径仍需重启变更；不会把 OneBot token 放进插件配置视图。
- 内置 `#note` 命令验证了私聊/群聊、账号和用户隔离、SQLite 重启保留、删除、配置限制以及存储故障提示。
- 新增可选 Redis 后端：将 `storage.backend` 设为 `redis` 并填写 `storage.redis.addr` 后，应用组合根会使用 Redis；默认仍为 SQLite。Redis 命令遵循调用方 context，连接/关闭错误转换为稳定存储错误，不会把 Redis 原始错误或密钥返回给插件。
- 新增显式 Redis legacy 适配器，保留旧核心的 `Yz:...` 原始键、JSON 字节、秒级 TTL 和 `INCR` 计数行为。它只对兼容/迁移代码开放；`Batch` 使用普通 pipeline，逐条返回结果，错误不会被包装成事务成功。`Inspect` 只读取指定键并返回大小、SHA-256、JSON 有效性和 TTL，不返回值也不写回。

本批新增 SQLite 持久化、Redis 适配、TTL、命名空间、并发写入、关闭/取消/损坏数据库错误、配置原子替换、插件卸载重载和 OneBot 重启对话测试。旧 LevelDB/SQLite 数据迁移、持久化会话和媒体 worker 仍在后续批次。

## 运维：可选 pprof 端点与事件并发上限

### pprof 剖析端点（默认关闭）

`cmd/Otonashi` 与 `cmd/Otonashi-bench` 支持可选的 pprof HTTP 端点，用于阶段零的 CPU/block/mutex/heap 剖析采集：

- 默认完全不监听。只有设置环境变量 `YZGO_PPROF_ADDR`（如 `127.0.0.1:6062`）才会启动；未设置或为空时不打开任何端口。
- **只允许 loopback**：地址解析后必须是 `127.0.0.0/8` 或 `::1`。`0.0.0.0`、`::`、空主机名（`":6060"`）以及解析到非回环地址的主机名一律拒绝并启动失败。测试覆盖了非回环地址被拒绝的用例。
- 路径：`/debug/pprof/`（heap/goroutine/block/mutex 等索引页）、`/debug/pprof/profile`（CPU 采样）、`/debug/pprof/trace`、`/debug/pprof/cmdline`、`/debug/pprof/symbol`。
- 采样开销：启用时 block 采样每 10µs 一次、mutex 采样 1/100。对空闲或低负载进程开销可忽略，但会带来额外的运行时记录成本；`stop`（进程退出）会把采样率归零。长期生产进程不要默认开启。
- **生产环境不要暴露 pprof 端点到本机之外**：它可以直接导出进程内存内容和全部 goroutine 栈。仅在单机剖析时使用 loopback 地址，用完后删除环境变量并重启进程。

### 只读健康/状态端点（默认关闭）

`cmd/Otonashi` 与 `cmd/Otonashi-bench` 通过 `observability.status_addr`（或环境变量 `OTONASHI_STATUS_ADDR`，优先于配置）启用只读状态服务：

- 默认空串：不监听任何额外端口。启用后由 `App.Run` 负责启动，进程返回前关闭监听。
- **只允许 loopback**：`127.0.0.0/8` 或 `::1`；`0.0.0.0`、`::`、空主机名（`:6061`）以及解析到非回环地址的主机名在配置校验和启动绑定两处都会被拒绝。
- `GET /healthz`：返回 `200 OK` JSON，给出进程存活与 OneBot 当前连接布尔态。
- `GET /status`：结构化 JSON，包含 OneBot 的 `connected`/`connect_total`/`disconnect_total`/`malformed_events_total`，Dispatcher 的 `delivered_total`/`dropped_total`/`queue_depth`，渲染客户端的 `requests_total`/`failures_total`/`fallbacks_total`，进程级 `trigger_stats`（`triggered_total`/`failed_total`/`denied_total`/`cooldown_total` 与按插件 ID 的 `plugins` 计数），以及运行中插件的 `running` 数量与排序后的 `ids`。
- 响应只包含计数、布尔量与插件 ID；不含 token、URL 凭据、数据库路径或任何消息正文。
- 示例：`observability.status_addr: "127.0.0.1:6061"`。

### `dispatch.max_concurrent` / `dispatch.queue_size`（事件并发与过载）

`dispatch.max_concurrent` 限制同时执行的事件数（配置范围 1–4096，默认 256），同时是 worker goroutine 的数量上限。事件按顺序域分区调度：同一 `(账号, 群)`、`(账号, 私聊用户)` 或 `(账号, 系统事件类型)` 内严格 FIFO 串行，不同分区可并行；新增顺序域只复用 worker 池，不会按分区数量派生 goroutine。worker 在调度队列为空时立即退出，空闲态不常驻。

`dispatch.queue_size` 限制"等待执行槽位"的事件数（配置范围 1–1048576，默认 1024）。事件只在被 worker 取走、真正开始执行时才释放该配额，因此 `QueueDepth()` 精确等于尚未开始执行的事件数，且无论存在多少个不同顺序域都不会越过上限。队列满时 `Dispatch` 立即拒绝该事件，不阻塞 OneBot 读循环，并累加 `DroppedCount()`（接受入队数见 `DeliveredCount()`），同时输出受控结构化告警（最多每秒一条，不记录消息正文）。事件在等待槽位期间若 `ctx` 已取消，worker 会跳过 handler，立即归还配额与 `Wait` 计数。关闭时 `Wait` / `WaitContext` 会先排空已入队事件。

- 默认值按 100 群/2 万发送者轮转的容量验证结果（221 eps、p99 0.47ms）有充足余量；见 `docs/capacity-100-groups-200rps.md`。
- 若要压更高消息速率或接入耗时较长的插件处理，建议先调 `max_concurrent` 到 512 并用基准复测 p95/p99，不要无依据地调大。

### 存储打开预算（60s）

应用启动时插件存储（默认 SQLite）的打开与建表有 60s 预算：

- 这不是正常路径耗时：正常打开在数百毫秒内完成。预算只为吸收本机已实测的机器级 IO 停滞（持续 ~30s、单次采证 30.23s）——停滞期间 modernc SQLite 的阻塞 IO 无法被 context 中断，ctx 只能在 IO 返回后生效，预算必须大于实测停滞才不会把"慢但能完成"的启动判死。
- 文件锁竞争在 `busy_timeout(2500)` 下最多等待 2.5s 后报错，不会占满预算；`busy_timeout` 只约束 SQLite 文件锁等待，`SetMaxOpenConns(1)` 的连接池排队与阻塞文件 IO 不受它限制。权限不足、目录不可写等损坏路径仍然立即报错。
- 若生产日志出现 `open plugin storage: context deadline exceeded`，说明停滞超过 60s 或存储路径有真实故障：先检查磁盘/杀毒/索引服务对数据目录的干扰，再查数据库文件本身。
