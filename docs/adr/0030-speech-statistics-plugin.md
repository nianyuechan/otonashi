# ADR 0030：水群统计插件（`speech`）

- 状态：已接受（2026-12-14）
- 关联：ADR 0004（SDK 稳定性）、ADR 0006（渲染出站策略）、ADR 0014（触发统计）、ADR 0026（椰奶插件组）、ADR 0029（主人列表）

## 背景

音无缺少群聊日常活跃度统计：没有发言次数/字数的日、周、月、年与总榜，没有个人跨群报告，也没有成就系统。上游 `Speech-statistics-plugin`（MIT，QingYing & AI）用 Node 实现了这些能力，但它的形态与音无的架构硬约束冲突：

- 在进程内监听 `39999` 端口做背景上传与编辑器；
- 把每个群的统计写成 `data/group/*.json` 散落文件；
- 用 `sharp` 裁切图片、读取本地字体与 HTML 模板；
- 依赖 `get_group_list` 清理僵尸群。

因此本 ADR 只采纳它的*行为*（命令面、统计口径、成就分级、卡片信息结构），实现为纯 Go 独立领域包 `Otonashi/plugins/speech/`，不复制任何上游 HTML/CSS/JS、字体或图片。

## 决定

### 1. 包与装配

- `PluginID = "speech"`、`Version = "0.1.0"`、`Priority = 29`；只 import `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与标准库（零 `internal/*`、零 `plugins/logier`、零新第三方依赖）。
- `Priority = 29` 位于 `builtin.system`（20）之后、`logier`（30+）与 `memes.core`（38）之前：`memes` 用 `Accept` 钩子在命中表情关键字时返回 `AcceptReturn` 终止链，`speech` 必须排在它前面才能统计到每条真实群聊发言（包括触发 `@成员 打棒球` 这类消息）。
- `Descriptor.Description = "水群统计：群聊发言排行、个人统计与分级成就系统"`；控制面的 `pluginDisplayTitle` 会把它展示为“水群统计”，并按 `ConfigSchemaProvider` 自动生成设置面板。
- 装配只改 `Otonashi/cmd/Otonashi/main.go` 的 `ExtraPluginsWithDeps`：`speech.Options.BackgroundImageWithOrigin` 接共享 `logier.illustration`（同时传 `DataURI` 与 `IllustrationOriginalBytes` 原图），`Avatar` 接 `logier.AvatarProvider`。零参 `speech.New()` 保持纯离线可测：无图、无头像、无网络。
- 包内文件：`plugin.go`（生命周期、`Accept` 计数、注入接缝）、`config.go`（三层配置与 Schema）、`store.go`（键族、LRU、索引集合、CAS 与批量读取）、`achievements.go`（19 个内置 + 自定义成就与求值）、`achievements_view.go`、`commands.go`（查询命令）、`settings.go`（信息与主人命令）、`card.go` + `assets/card.css` + `assets/{board,report,achievements,global}.html`。
- 时间语义：`Options.Location`（`nil` 回落 `time.Local`）决定日/周/月/年桶键、`ActiveDays`、`daily_streak` 以及 `night_time`/`morning_time` 的小时判定；所有 Unix 秒戳（`LastSpeakUnix`、`EarliestUnix`、`ProgressAt`、`UnlockedAt`）仍存 `now.Unix()`，与时区无关。

### 2. 计数入口与返回语义

- 唯一的统计入口是 `Accept` 钩子，只处理 `PostType == "message" && MessageType == "group" && GroupID > 0 && UserID > 0` 且 `accountID > 0`；`record_message` 关闭时直接放行。
- `Accept` **永远返回 `sdk.AcceptNextPlugin`**：即便同一条消息解锁了成就并回复，也不吞掉后续 `memes`/`logier`/`yenai` 的处理。`internal/plugin/dispatch.go` 只把 `AcceptReturn` 计入触发统计，因此本插件不会虚增触发计数。
- 统计口径：`enable_word_count` 为真时，`text` 段按 `utf8.RuneCountInString` 累加，非 `text` 段每段记 1 单位；`only_text_messages` 为真时只统计“至少 1 个非空 text 段且没有任何非 text 段”的消息；`count_bot_messages` 为假时跳过 `UserID == accountID` 的消息。**绝不保存任何聊天正文**。

### 3. KV 数据模型（全部 `TTL = 0`）

| 键 | 内容 | 写入频率 |
| --- | --- | --- |
| `u:<account>:<group>:<user>` | 单用户单群统计：`Nickname`、`Total`、`TotalWords`、`ActiveDays`、`LastSpeakUnix`，以及 `Daily`（最近 400 天）、`Weekly`（ISO 周，最近 60）、`Monthly`（最近 24）、`Yearly`（最近 10）的 `CountWords` | 每条被统计消息一次 CAS |
| `g:<account>:<group>` | 群成员显式索引 `Users []int64`（上限 5000） | 仅成员首次在本群发言时 |
| `idx:<account>` | 账号群索引 `Groups []int64`（上限 1000）+ `EarliestUnix` | 仅群首次出现时 |
| `ach:<account>:<group>:<user>` | 成就档案：`Unlocked`、`Progress`、`ProgressAt`、`DisplayID` | 仅解锁、进度变化或设置展示徽章 |
| `gmeta:<account>:<group>` | 群名快照（`{"name":"...","at":...}`），TTL 24 小时；写入 best-effort，失败不影响返回 | 查询命令 |
| `cfg:<account>` | **账号级**运行时覆盖（QQ 群内主人命令写入的指针字段，作用于该账号全部群），未设置项回落 `ConfigView`；单群定制走控制面分群覆写 | 仅管理命令 |

`ActiveDays` 只在**本次首次新建当日 `Daily` 桶**时自增，因此 400 天裁剪后累计活跃天数仍准确。

卡片高度由 `boardCardHeight`/`reportCardHeight`/`achievementCardHeight`/`globalCardHeight` 按上述 padding 与行高模型给出，并以真实 Chromium 的 `CaptureSelector` 实测像素高度校准（DPR 2，故实测高度 ÷ 2 即 CSS 像素）；0 行、1 行、12 行、20 行、成就超过 19 项都不允许底部裁切或明显留白。

分桶口径一律按 `Options.Location`：日 `2006-01-02`、ISO 周 `2006-Www`、月 `2006-01`、年 `2006`。跨午夜只改变桶归属，不改变 `Unix` 秒戳。

### 4. 并发：有界 LRU + `CompareAndSwap`

- 进程内维护有界 LRU（用户 4096、成就档案 4096、群索引 1000 组 × 5000 人）；每个条目保存“成功写入后的原始 JSON 字节”，热路径直接用 `CompareAndSwap(ctx, key, cachedRaw, rawNew, 0)` **一次写入、省掉 SELECT**。
- 缓存 miss 或 CAS 返回 `false` 时：`Get` → `sdk.ErrKeyNotFound` 显式置 `rawOld = nil`，否则用真实字节；把本次增量重新叠加到最新基线后重试，最多 8 次，**不丢增量**。损坏 JSON 绝不用空结构覆盖，记脱敏告警后放弃该次写入。
- 存储读写统一包在 `context.WithTimeout(ctx, 500ms)`（写）与 2s（读）内；失败只记 `plugin`/`stage`/`account` 三个受控字段并继续放行，不阻塞 30s 的 handler 预算。
- 索引去重：`ensureIndexes` 维护“已确认落盘”的有界内存集合（按 `g:` 键的成员集合，最多 `accountGroupLimit` 组 × 每组 `groupMemberLimit` 人；按账号的群集合，最多 `accountGroupLimit` 群）。只有从 KV 读到该成员/群已存在，或 `CompareAndSwap` 返回 `true` 之后才写入集合；`Get` 或 CAS 失败绝不写缓存。命中集合后热路径不再 `Get` `g:`/`idx:`，真正做到“通常 1 次写、无索引读”。
- 所有命令与 `Accept` 读写共享同一 LRU，因此重启后第一次查询会以真实 KV 字节校准缓存。
- `clearGroup` 必须同时：逐成员删除 `u:` 与 `ach:`（`ErrKeyNotFound` 忽略，真实存储错误返回 `errStatsStore` 并中止）、删除 `g:`、用 CAS 从 `idx:<account>` 的 `Groups` 移除该群，并同步失效 `users`/`profiles`/成员集合/群集合四处内存缓存。否则清群后残留的成就档案会让成员再次发言时被误判为“已解锁”，而空群会一直留在群列表里。
- **清群严格区分“缺失”与“读取错误/损坏”（2026-12-15 补遗）**：`g:` 索引走严格读取 `loadGroupMembers(ctx, c, account, group) ([]int64, error)`——`ErrKeyNotFound` 视为缺失返回 `(nil, nil)`（本群尚未建索引或已清除，允许幂等继续清理残余的 `gmeta:`/`idx:` 与内存缓存）；真实存储错误包装为 `errStatsStore`、JSON 损坏返回 `errCorruptRecord`。`clearGroup` 必须先调用它，任何非缺失错误立刻中止并向上返回，**不删除 `g:`/`gmeta:`/`idx:`/`u:`/`ach:` 任何键、不清缓存、不回报成功**，使 `confirmClear` 回复“清除失败，请稍后再试。”并完整保留数据。容错只读界面（`groupMembers(...) []int64`，如排行/群统计/群列表）继续把读取失败或损坏视为空索引，不做破坏性删除。
- **`#水群全局统计` 有界跨群聚合（2026-12-15 补遗）**：`#水群全局统计` 从“仅索引键聚合”升级为“索引基数 + 有界聚合 `u:`”——`统计群聊` 与 `覆盖成员` 仍由 `idx:<account>` 与各群 `g:<account>:<group>` 的精确成员数给出（先逐群读 `g:` 累加 `MemberTotal`，即使后续聚合截断基数仍准确）；各群 `Messages`/`Words` 由 `statsStore.globalSummary` 聚合 `u:<account>:<group>:<user>` 的 `Total`/`TotalWords` 得到：所有群共用**单次 3s 读预算**（`scanCtx`）与全局 `globalScanLimit = 20000` 次成员键 KV 读取上限（上限与预算可由 `statsStore` 字段注入供单测构造截断）。每个成员先查进程内用户 LRU（命中直接累加、不耗存储 IO），未命中才 `Get`；达到上限或预算到期后不再发起新的 KV 读取，未扫完的群标 `Partial=true`、整体 `Truncated=true`，已扫完的群保持 `Partial=false`；单条缺失或损坏跳过不打断卡片。仅当账号总成员数 `≤ userCacheLimit (4096)` 时把扫描读到的用户写回 LRU，避免大账号扫描洗掉热排行缓存。**零热路径额外写入**：`Accept` 热路径保持每条群消息只对 `u:` 做一次 CAS，不引入群汇总 KV 键、不改变既有 SQLite 键结构，历史数据立即可算。**账号级短缓存（30s）**：只缓存未截断的完整聚合结果（返回副本），并在 `record()` 成功写入、`clearGroup()` 清群与 `Stop()`/`clear()` 时立即按账号失效，保证刚发言或刚清群后秒级看到最新值、连续刷新不重复扫表。排序口径：完整扫描群排在 `Partial` 群之前，其后按 `Messages` 降序 → `Words` 降序 → `Members` 降序 → `GroupID` 升序；`#水群查询群列表` 保持轻量索引读取，不做重扫描。
- **全局统计异常显性化与缓存条带防倒灌（2026-12-15 补遗）**：
  - **完整性状态分类**：`accountGlobalSummary` 新增 `HasError`、`BudgetExpired`、`CapReached` 三个状态位，任一位为真都必须置 `Truncated = true`，且 `globalSummary` 对任何 `Truncated`（含三项任一为真）结果绝不写入 30 秒缓存。`idx:<account>` 走新增的严格读取 `loadAccountIndex`（仅 `ErrKeyNotFound` 返回空；真实存储错误包装 `errStatsStore`，JSON 损坏返回 `errCorruptRecord`），读取失败或损坏时直接置 `HasError=true, Truncated=true` 并返回；各群 `g:` 走严格 `loadGroupMembers`，失败或损坏时该群行 `Partial=true` 且整体 `HasError=true, Truncated=true`；成员 `u:` 读取中 `ErrKeyNotFound` 仅跳过不视为错误，`scanCtx` 超时/取消置 `BudgetExpired=true`、`complete=false` 并提前退出该群，其余真实存储错误或 JSON 损坏置 `complete=false`、`HasError=true` 后继续扫描其他成员；达到 `globalScanMax` 置 `CapReached=true`、`complete=false`。
  - **卡片与纯文本口径**：全局卡片副标题无故障为既有“跨群全量聚合”；`HasError` 时为“… · 部分统计读取失败，结果可能不完整”；无故障且 `BudgetExpired && !CapReached` 时为“… · 读取超时，仅统计已扫描部分”；无故障且 `CapReached`（或兼容旧直构 `Truncated: true`）时为“… · 成员超限，部分群仅按索引计数”。无群列表且 `HasError` 时占位行显示“统计读取失败 / 请稍后再试”，而不是“暂无统计群聊”。`globalStatsText` 在 `Truncated || HasError` 时必须在头部输出明确说明（`HasError` → “说明：部分存储读取失败，以下统计结果可能不完整。”；无错误且 `BudgetExpired && !CapReached` → “说明：读取超时，以下仅统计已扫描部分群聊。”；其余 `Truncated` → “说明：已达扫描上限，部分群仅按索引计数（未扫全）。”），即使纯文本只列前 5 个群且前 5 群均为完整群也不得省略该头部说明。
  - **条带 epoch 防冷读倒灌**：`statsCache` 内建固定大小 `cacheEpochStripes = 256` 的四组条带版本数组（`userEpochs`/`profEpochs`/`memberEpochs`/`groupEpochs`，`hash/fnv` FNV-1a 64-bit `% 256` 映射键或账号）。`loadGroupUsers`、`computeGlobalSummary` 在调用 `Store.Get` 前采样 `userEpoch(key)`；`profileSnapshot` 采样 `profileEpoch(key)`；`ensureGroupMember` 采样 `memberEpoch(key)`；`ensureAccountGroup` 采样 `groupEpoch(account)`。冷读回填只允许通过 `putUserIfFresh`/`putProfileIfFresh`/`markMembersIfFresh`/`markGroupIfFresh`：仅当条带 epoch 仍等于采样值且该键当前不在对应缓存中时才写入；并发期间发生提交、删键、清群或 `clear()` 导致条带变化时跳过回填，读取调用方仍可使用本次读到但可能较旧的返回值。`record()`/`putUserCommitted`、`mutateProfileFrom()`/`putProfileCommitted` 与 `ensureGroupMember`/`ensureAccountGroup` 的 CAS 成功路径无条件写入并推进对应条带；`dropUser`/`dropProfile`/`dropMembers`/`dropGroup` 删键并推进对应条带；`clear()` 清空全部 map 并将四组条带数组每个条带 `+1`。`ensureGroupMember`/`ensureAccountGroup` 中由 `Get` 读到 `containsID` 确认的路径必须用 `IfFresh(..., readEpoch)`，只有 CAS 成功才使用无条件提交版。
  - **清群双失效全局摘要**：`clearGroup` 开始时先调用一次 `dropGlobalSummary(account)`；在 `loadGroupMembers` 严格读取通过、进入删除阶段后注册收尾失效（成功完成、`removeAccountGroup` 后或删除中途失败提前返回均执行第二次 `dropGlobalSummary(account)`），使清群进行中并发算出的残余汇总也会被同步清除并再次推进 `summaryEpoch`，清群完成后不会残留 30 秒脏缓存。

### 5. 成就

- 内嵌 19 个内置成就（common 5、uncommon 6、rare 4、epic 3、legendary 1），定义来自上游 `config/achievements/*.json` 的*语义*，JSON 由本项目重写；`//go:embed assets/achievements/*.json`。
- 支持 10 类条件：`first_message`、`total_count`、`total_words`、`daily_count`、`daily_words`、`daily_streak`、`night_time`（23:00–05:00）、`morning_time`（05:00–08:00）、`text_contains`（字符串/数组/`{pattern, flags}`，RE2 实时匹配，不落盘）、`text_contains_times`（匹配次数 + `times` 阈值 + 60 秒节流）。`daily_streak` 以 `Options.Location` 的当日零点为起点逐日回溯，不使用 UTC 截断。
- 成就命令限群聊：`#水群成就`、`#水群成就详情`、`#水群专属成就`、`#水群专属成就详情` 在私聊只回提示文本，不渲染带“群 — / 0 / 19”的空墙，与 `#水群排行`、`#水群群统计` 的边界一致。
- 群专属成就：`custom_achievements_json` 按群分层配置，整段 ≤32 KiB、单群 ≤32 条、`pattern` ≤256 字节，`regexp.Compile`（RE2 线性时间）校验；非法条目跳过并记脱敏日志。
- 通知：`unlock_notify` 开启时把本次新解锁合并成**一条**群消息；`only_notify_rare` 只通知 `epic`/`legendary`/`special`。通知失败静默，仍返回 `AcceptNextPlugin`。
- **成就 CAS 回调重算与新解锁通知（2026-12-15 补遗）**：`evaluateAchievements` 不再在调用 `mutateProfileFrom` 前预计算 `unlocked`/`pending`。只读输入（`defs`、消息 `text`、`streak`、`today`）在外层准备，所有 `evaluateCondition`、进度比较与解锁判定移入 `mutateProfileFrom` 的 `mutate` 回调内，以每次 CAS 尝试读到的最新基线档案重算；每次进入回调先把 `newlyUnlocked` 重置为空，仅记录本轮相对最新 `target` 真正新解锁的条目。没有成就未解锁且进度无变化时回调返回 `false`，`mutateProfileFrom` 直接返回 `(next, false, nil)` 不写盘。调用方必须接收 `written bool`：`err != nil` 仅记脱敏告警并返回；仅当 `written && len(newlyUnlocked) > 0 && cfg.UnlockNotify` 时按 `OnlyNotifyRare` 过滤后发送一条合并通知；冲突重试后若并发者已抢先解锁导致本轮无新解锁或 `written == false`，绝不重复发送通知，也不得用旧预计算覆盖并发者已推进的进度。

内置成就清单（id 与名称以 `assets/achievements/*.json` 为准）：

| id | 名称 | 等级 | 条件 |
| --- | --- | --- | --- |
| `speech.first_word` | 初次开口 | common | first_message |
| `speech.ten_words` | 十句成行 | common | total_count 10 |
| `speech.hundred_words` | 百句常客 | common | total_count 100 |
| `speech.words_500` | 五百字 | common | total_words 500 |
| `speech.day_ten` | 一日十句 | common | daily_count 10 |
| `speech.day_fifty` | 话匣子 | uncommon | daily_count 50 |
| `speech.day_words_2000` | 千字日 | uncommon | daily_words 2000 |
| `speech.total_1000` | 千句里程碑 | uncommon | total_count 1000 |
| `speech.streak_3` | 三日不断 | uncommon | daily_streak 3 |
| `speech.night_owl` | 深夜电台 | uncommon | night_time 23–05 |
| `speech.morning_call` | 晨间问候 | uncommon | morning_time 05–08 |
| `speech.streak_7` | 七日之约 | rare | daily_streak 7 |
| `speech.day_hundred` | 百句狂人 | rare | daily_count 100 |
| `speech.words_10000` | 万字长谈 | rare | total_words 10000 |
| `speech.laugh_50` | 哈哈哈哈 | rare | text_contains_times 50 |
| `speech.streak_30` | 三十日传说 | epic | daily_streak 30 |
| `speech.total_10000` | 万句神话 | epic | total_count 10000 |
| `speech.greeting_30` | 早八斗士 | epic | text_contains_times 30 |
| `speech.water_god` | 水群之神 | legendary | total_count 50000 |

### 6. 命令与卡片

- 命令面（共 18 条规则，精确匹配先于通配）：

| 指令 | 权限 | 卡片 |
| --- | --- | --- |
| `#水群排行 [日\|周\|月\|年\|总]` | 所有人 | board |
| `#水群总榜` | 所有人 | board |
| `#水群查询 [@成员\|QQ号]` | 所有人 | report |
| `#水群查询群列表` | 所有人 | 文本 |
| `#水群群统计` | 所有人 | global |
| `#水群全局统计` | 所有人 | global |
| `#水群成就` | 所有人 | achievements |
| `#水群成就详情 <名称>` | 所有人 | 文本 |
| `#水群专属成就` / `#水群专属成就详情 <名称>` | 所有人 | 文本 |
| `#水群信息` / `#水群设置` | 所有人 | 文本 |
| `#水群帮助` | 所有人 | 帮助卡（700 px 共享 `PosterGlassCSS`，3 秒冷却） |
| `#水群设置 <显示人数\|字数\|成就\|通知\|仅稀有通知\|榜单转发\|图片> <值>` | 主人 | 文本（写入账号级 `cfg:<account>`，文案如实标注作用域） |
| `#水群设置重置` | 主人 | 文本 |
| `#水群清除统计` + 30 秒内 `#确认清除统计` | 主人 | 文本 |
| `#查看原图` | 所有人 | 共享回执 |
- `#查看原图` 走 `pluginkit.OriginPattern`（2026-12-14 起为 `^\s*#?查看原图\s*$`，引用卡片后省略 `#` 也生效），**不套 `CommandArbiter` 让路包装**，仅 `accountID > 0` 的薄包装；`originEnabled` 要求注入了插画 provider 且插件启用。省略 `#` 时沿用共享链的防误触规则：无引用静默、链尾未命中静默，只有引用命中本插件回执才回答（ADR 0004 §3）。
- 卡片：760 px、DPR 2、`document_stable` + `#ready`、`OmitBackground`、`CaptureSelector: .card`；零内联 `style` 属性、零 <script>、零外网 URL；动态比例走离散 `lvN` 类；头像来自注入 provider，缺失时用昵称首字占位。
- `#水群全局统计` 卡片（2026-12-15）：顶部 `.grid` 扩为 **4 格概览**（统计群聊 / 覆盖成员 / 累计发言 / 累计字数，来自 §4 有界跨群聚合，`globalCardHeight == reportCardHeight`，不增高度）；副标题完整聚合为“自 `<date>` 起累计 · 跨群全量聚合”，`Truncated` 时为“自 `<date>` 起累计 · 成员超限，部分群仅按索引计数”；群行右侧 `.n` 展示 `X 条 · Y 人`（`.group .n` 加 `flex: none; white-space: nowrap;`，避免挤压长群名或换行），`Partial` 群行如实回落为 `N 位成员（未扫全）`，排序见 §4；`.cell .v` 增加 `white-space: nowrap` 并把数字字号收敛到 `20px`，保证 4 等分格内 `99,999,999 字` 等千万级数字不溢出、不把单位折到第二行（`.cell` 的 `height: 92px`、`padding` 与整体高度模型不变）。纯文本兜底同步输出 `统计群聊` / `覆盖成员` / `累计发言` / `累计字数`，列表按新排序给出 `· <群名或脱敏号>：<M> 条 · <W> 字 · <N> 位成员`（`Partial` 群标 `（未扫全）`），保留既有 `统计群聊：X 个`、`覆盖成员：Y 人` 字样。
- **单群扫描对齐与覆盖范围显性提示（2026-12-15，P2-04 补遗）**：`boardScanLimit` 与 `groupMemberLimit` 对齐为 `5000`，并允许经 `statsStore.boardScanMax` 注入更小上限供测试；`loadGroupUsers` 返回结构化 `groupUsersScan`（`Users`、`IndexedTotal`、`Scanned`、`Limit`、`Truncated`、`AtIndexCap`、`ReadError` 以及超时区分），`g:` 索引严格读取，成员读取区分缺失（`ErrKeyNotFound` 跳过）与真实错误/损坏（`ReadError=true`）及读预算超时（`Truncated=true` 并停止读剩余键）；单群索引人数 `> userCacheLimit(4096)` 时仍完整扫描（最多 5000）进榜但不写回 LRU，避免大群洗刷热榜缓存。`#水群排行`/`#水群总榜` 与 `#水群群统计` 的卡片副标题与纯文本附带提示：`ReadError` → “部分数据读取失败，结果可能不完整”；否则 `Truncated` → “仅统计前 5,000/6,000 位已索引成员”（实测/索引总数以 `formatCount` 输出）或超时 → “读取超时，仅统计部分成员”；否则 `AtIndexCap` → “已达 5,000 人索引上限（超出成员不入榜）”；正常未截断、未满 5000、无错的文案与卡片高度公式保持不变。`loadUserAcrossGroups` 升级为 `userGroupsScan`（`Records`、`IndexedTotal`、`Scanned`、`Limit`、`Truncated`、`AtAccountCap`、`ReadError`，生产默认 `reportGroupMax = 200` 可注入），`idx:<account>` 严格读取，真实错误/损坏置 `ReadError`，超 200 群截断置 `Truncated`，索引群数达 `accountGroupLimit(1000)` 置 `AtAccountCap`；`#水群查询` 的卡片副标题与 `reportText` 在异常/截断/满限时如实标注，因 `ReadError` 导致 `covered == 0` 时提示读取失败而非“还没有统计数据”；正常小账号文案保持“最近统计 YYYY-MM-DD · 仅统计本账号已覆盖的群聊”。`#水群清除统计` 提示改为“即将删除本群已索引成员（上限 5,000 位）的水群统计、成就记录与群索引，30 秒内发送 #确认清除统计 生效。”，若轻量检查发现当前 `g:` 索引已有 `>= 5000` 位成员则追加“超出上限的未索引个体记录不在本次清除范围内”；`#确认清除统计` 保持包含“已清除本群 %d 位成员的水群统计与成就记录”，并在 `removed >= 5000` 时追加“\n注：当前群已达 5,000 人索引上限，未入索引成员的个体记录未被清除。”。
- 视觉为**整卡全幅铺底 + 清亮冰晶玻璃**（2026-12-14 第二轮回调，独立实现，不共享 `pluginkit.PosterGlassCSS`）：`.card` 24 px 内边距与 28 px 圆角，`.hero-bg` 全幅 cover。第一轮「夜景化」的深靛三层灰罩在亮色插画上实测严重发灰——`.hero-veil`（`.40/.26/.34`）+ `.glass`（`.30/.22/.26`）+ 子块（`.26`）叠乘后整卡深灰底不透明度约 `57%–69%`，粉白/天蓝立绘的白色高光被压成乌云灰；本轮撤掉该三层厚罩，改为：
  - `.has-hero` 根底 `transparent`（仅无图态保留夜空渐层）；`.hero-veil` 降为极薄氛围微光 `rgba(22,28,64,.10) → transparent(.00,48%) → rgba(22,28,64,.08)`，人物与环境接近原画亮度透出；
  - `.glass` 改为清透晶体高光面 `rgba(255,255,255,.07) → rgba(28,36,78,.06) → rgba(26,34,72,.09)`（对标共享海报 `.container` 的 `.07` 量级），`1px solid rgba(236,238,255,.48)` 冰白描边 + `inset 0 1px 0 rgba(255,255,255,.48)` 顶面反光 + `inset 0 0 28px rgba(255,255,255,.08)` 内反光，`backdrop-filter: blur(2px) saturate(1.18) brightness(1.06)`（继续限制在 2–3 px 低模糊，绝不回到 8–10 px 乳白糊图）；
  - `.row`/`.group`/`.ach` 从 `.26` 灰砖块降为 `.10–.14` 轻盈半透玻璃（亮白高光渐变 + 冰白描边 `rgba(232,236,255,.42)` + `inset 0 1px 0 rgba(255,255,255,.30)`），`.cell` 改用微樱紫高光玻璃 `rgba(255,240,252,.09) → rgba(28,36,78,.11)`（覆盖立绘上半身时眉眼明朗透出），`.badge` 为清透亮边胶囊 `rgba(38,46,98,.20)`，`.row.self` 提亮为 `rgba(102,114,226,.24)` + 亮描边；`.ach.locked` 不透明度由 `.68` 上调至 `.76`，避免减薄后图标/描述发暗；
  - 文字同步提亮：次级字由 `#BFCAF2` 提亮为 `#E4EAFF`，说明行提至 `#EEF2FF`/`#F0F4FF`，`brand`/`rank` 提至 `#DCE4FF`；大字继续使用深靛三层字影 + `.45px` 描边，小字只用三层小半径字影、不加描边（防笔画粘连）；
  - 无图态底态由夜空暗靛提亮一档为通透晴夜琉璃靛 `#242e64 → #2f3c7d → #3b4b96`，`.hero-veil` 改为轻高光冷雾，子块使用 `rgba(255,255,255,.07–.10)` 冰白高光玻璃。
  全部调整**零盒模型改动**：宽高、内边距、间隙、`1px` 描边宽度、字号、行高与四套模板骨架均不变，`TestCardHeightMatchesChromium` 的固定高度期望继续成立。
- 对比度口径与实测边界（2026-12-14 第一轮，深靛玻璃版）：`#水群帮助` 的共享 `PosterGlassCSS` 在近白插画上同样靠字影承担可读性。极端奶白/亮天蓝底图（每通道 225–255）下，玻璃内“明亮背景但无文字”的 8×8 区块白字理论比值约 `2.2–2.4:1`；要让白字在该底图上真正达到 `4.5:1`，需要约 `80%` 的深色叠加（`0.90×(1-a)+0.012a ≤ 0.183 → a ≥ 0.807`），这等于彻底遮掉插画，与“清晰透图”目标直接冲突。因此本插件选择“低模糊 + 深靛玻璃 + 描边字影”的折中，并在报告里如实给出两个方向的数据，不声称达到 4.5:1。
- 清亮冰晶调色实测（2026-12-14 第二轮，撤三层灰罩后）：同一张 `group` 卡（4 个 `.cell` + 3 个 `.group`）用同一组矩形测量平均相对亮度（WCAG 线性化 sRGB，DPR 2 实图）——亮调粉蓝样本的**外露背景 / `.glass` 内部 / `.cell` / `.group`** 改前 → 改后为 `28.2% → 56.5%`、`23.6% → 75.5%`、`9.5% → 64.3%`、`8.8% → 46.3%`；奶白压力图（每通道 225–255）为 `36.6% → 74.8%`、`27.1% → 88.0%`、`10.1% → 69.7%`、`11.0% → 62.0%`；无图态为 `1.6% → 4.6%`、`1.7% → 7.9%`、`1.3% → 10.4%`、`1.6% → 9.3%`。按 8×8 区块白字理论比值口径（背景亮度 > 0.35 的区块，`1.05/(L+0.05)`），奶白压力图由改前 `2.35–2.44:1` 降为 `1.32–1.40:1`（p10 `1.14–1.18`），亮调样本为 `1.61–1.69:1`（p10 `1.24–1.32`）；提亮后整张卡几乎都落入“明亮背景”桶，该比值反映的是白字在亮底上的理论上限而非实测字芯对比。结论：本轮以“去灰透亮”为目标，极端奶白底上白字**仍远低于 `4.5:1`**，可读性依赖三层深靛字影护底与大字 `.45px` 描边（小字仅用字影、不加描边防粘连），不虚报达标；真实亮调插画上人物肤色、瞳色与高光鲜明透出，标题、数字与说明行均清晰可读。
- 群名与群头像（2026-12-14，ADR 0031）：查询命令会解析**最终展示**的群的名称与头像——`gmeta:` 24 小时 KV + 内存 6 小时（负缓存 ≤60 秒），并发度 ≤4、总预算 3 秒，`WaitGroup` 收齐后返回；`accept()` 热路径不调用 `get_group_info`。群行左侧 26×26 圆角头像（缺图用群名首字渐变占位）+ 群名单行省略 + 脱敏小字 `10******59`；`#水群群统计`/`#水群排行`/`#水群成就` 的 `.head` 左侧 44×44 当前群头像，标题单行截断；指标行不带头像槽。群名经 `sanitizeGroupName`（折叠空白、去控制符、≤32 runes），完整群号与群名都不进日志。
- 有图/无图由 `cardBase.HasHero()`（内部复用 `validDataURI` 白名单）决定 `.has-hero` 类，不另设可能脱节的布尔字段。
- `#水群帮助` 不再是一段纯文本：它由 `plugins/speech/help_card.go` + `assets/help.html` 渲染成与 `#椰奶帮助` / `#音无帮助` 同源的 700 px 玻璃海报（共享 `pluginkit.PosterGlassCSS`，`PosterCSS()` 注入 `<style>`，`BackgroundCSS()` 复用 `validDataURI` 白名单）。该模板没有 `.card` 根节点，`.backdrop` 负责全页背景，因此渲染参数是 `Width: 700` + `OmitBackground`，**不传 `CaptureSelector`**；压缩走 `pluginkit.CompressCardTo`，成功后用 `speech.help` 写入共享 `#查看原图` 回执。冷却与其它图像命令一致（3 秒），纯文本兜底由同一个数据模型生成。
- `#音无帮助` 主目录通过 `plugins/logier/help.go` 的 `helpDirectEntries` 收录 `speech`（纯字符串 ID + 实时可用性探针，零包间 import），因此新用户能从总帮助进入水群统计。
- 模板数据以**指针**传入：`renderCard` 收 `cardModel`（`basePtr() *cardBase`）而非“`&data.cardBase` + 值拷贝 `data any`”，避免“改的是局部副本、模板读到空 `BackgroundURI`”的值拷贝脱节（f82caaa 上 5 类卡片因此全部丢失插画，而 `#查看原图` 仍有原图）。
- 渲染失败 / `use_picture: false` / `c.Render == nil` 时回退为完整纯文本（或按 `use_forward` 合并转发）。图像命令设 3s 冷却，防止高频刷图压垮 `go-render`。

### 7. 停机与持久化

- 插件不启动任何 goroutine、定时器或 HTTP 监听；`Stop` 只清空进程内 LRU。
- 每次统计都在 `Accept` 内同步落盘（500ms 子预算），因此停机不依赖“最后 flush”；`store.Close()` 之前已写入的行由 SQLite WAL 保证。

### 8. 明确裁剪

1. 不做上游 `39999` 端口背景上传服务器、`sharp` 裁切与 `#水群设置背景/删除背景/背景帮助`：音无统一走共享 `logier.illustration` 与控制面。
2. 不做 `#水群清理僵尸群聊` / `#确认清理` 与自动删库：音无尚无 `get_group_list`，无法枚举存活群；退群不自动清统计，改由主人显式 `#水群清除统计` + 30 秒内 `#确认清除统计`。
3. 不迁移上游旧 `data/` 文件：上游目录含真实群号与 QQ 号，本项目从未读取其 `data/`，也没有旧数据导入路径。
4. **超过 5000 人的超大群清群边界（2026-12-15 澄清，P2-04 补遗）**：`record()` 先写个体统计 `u:`，随后 `ensureIndexes()` 读 `g:` 索引时发现已有 `groupMemberLimit = 5000` 位成员便不再把新成员写入 `g:`（不上缓存，仍可继续累计个人记录）。`#确认清除统计` 只按 `g:` 索引枚举成员，因此超过 5000 人的超大群清群时只能清除**已索引成员**的 `u:`/`ach:` 以及 `g:`/`gmeta:`/`idx:` 本身，第 5001 位起未入索引成员的个体 `u:` 记录不会被清群枚举到。不取消 5000 上限、不引入全库前缀扫描（那会破坏既定的防写放大保护）；如需覆盖第 5001 位起记数的清理，应另立 ADR 评估索引分片或前缀扫描，本轮不改热路径写入语义。单群排行/群统计扫描上限与 `groupMemberLimit` 对齐为 5000（`boardScanMax` 可注入），索引满 5000、扫描截断、读超时或读错时卡片与纯文本均明确标注覆盖范围与异常；`#水群清除统计` 与确认回执同步标注 5,000 索引上限及未入索引个体不在清除范围。

## 后果

- 新增 4 个 KV 键族与 4 类卡片模板；普通群聊每条消息多一次有界 SQLite CAS（通常 1 次写、无读），配置 500ms 预算内失败不影响消息后续处理。
- 群成员上限 5000、群数上限 1000、用户缓存 4096：超出后新成员/新群不再进入索引（已有成员仍可继续累加），这是有意的写放大保护；如需更大规模应另写 ADR 调整。由此带来的既定边界见 §8 第 4 条：超过 5000 人的超大群，第 5001 位起的新成员不会进入 `g:` 索引，`#水群清除统计`/`#确认清除统计` 只清除索引内成员（按 `g:` 枚举）与 `g:`/`gmeta:`/`idx:` 本身，未入索引成员的个体 `u:` 记录不在清群枚举范围内。
- 成就进度写盘只在解锁/进度变化时发生；`text_contains_times` 的 60 秒节流意味着短时间内重复关键词不会重复计数。
- 卡片与命令都只暴露聚合数字、昵称与群号脱敏后的结果；日志永远不包含群号、QQ 号、昵称或正文。

## 备选方案

1. **在 `internal/app` 里硬编码统计逻辑**：违反“插件即领域包”的边界，且会让 `DisableBuiltinPlugins` 基准带上额外写入，否决。
2. **把统计放 `plugins/stats`（触发统计）里**：触发统计只关心“规则被触发”，无法覆盖普通聊天与成就，语义不同，否决。
3. **每条消息 `Get` + `Set`**：违反 AGENTS.md §2，且热路径多一次读，否决。
4. **直接移植上游 Node 资源**：GPL/资源与内联脚本均与音无模板约束冲突，且上游 `data/` 含真实账号，否决。
