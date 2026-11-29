# Markdown 归档索引

本目录集中存放项目自有 Markdown 文档。此前的 15 个受跟踪文档已用 `git mv` 迁移到这里，未跟踪的 `next-agent-prompt.md` 也已移入；第三方依赖、`mysy2`、`node_modules` 和运行时证据目录中的文档不在归档范围。

2026-11-15 起新增 `docs/adr/`（架构决策记录）、`docs/evidence/`（可复核快照）与两份证据规范文档，结构见 §1。

## 1. 目录结构

| 位置 | 内容 | 入口 |
|---|---|---|
| `docs/*.md` | 计划、基线、审查、两个 README 的归档 | 本文件 §3 |
| `docs/adr/` | 架构决策记录 0001–0013（固定结构：状态/背景/决定/后果/备选方案） | `docs/adr/` |
| `docs/evidence/` | 文档结论的可复核快照（21 个文件，单文件 ≤ 50MB） | `docs/evidence-index.md` §2 |
| `docs/evidence-index.md` | 归档清单、未归档清单、按 HEAD 取回与复算方法、归档选择规则 | — |
| `docs/evidence-conventions.md` | 结果/日志命名、进库口径、Fast/Full 门禁、评审清单 | — |

## 2. 2026-11-15 维护性收口新增

| 文件 | 说明 |
|---|---|
| `docs/adr/0001-result-schema-versioning.md` | 结果 JSON 为什么用独立的 `schema_version`，v1 字段怎么增删 |
| `docs/adr/0002-render-provider-interface.md` | `Page`/`Browser`/`BrowserFactory` 为什么这样切、provider 怎么替换 |
| `docs/adr/0003-storage-error-taxonomy.md` | 存储为什么用六个哨兵错误、默认为什么保持 FULL |
| `docs/adr/0004-plugin-sdk-stability.md` | 插件 SDK 哪些是稳定契约、哪些是实现、变更怎么处理；稳定性分级已落地 |
| `docs/adr/0005-render-provider-registry.md` | 渲染后端如何按名字注册与选择（Q4），以及它的已知边界 |
| `docs/adr/0006-render-auth-and-egress-isolation.md` | 渲染服务可选 Bearer 鉴权、页面 `Fetch` 出站拦截、`-allow-network` 放行边界（M7） |
| `docs/adr/0007-open-loop-pacing-and-result-schema-v2.md` | 压测结果为什么升到 schema v2：默认开环调度、计划时刻起算延迟、反压丢弃与滑移指标（M7 批次 2） |
| `docs/adr/0008-plugin-sender-recall-and-segment-constructors.md` | `Sender` 为什么直接新增 `DeleteMessage`：段构造器、撤回动作、插件代次与能力门控的取舍（M7 批次 3） |
| `docs/adr/0009-plugin-querier-and-safe-template-binding.md` | 只读查询为什么独立成 `Querier`（不碰 `Sender`）、`scopedQuerier` 的代次/能力/后端门控、`html/template` 安全绑定范例（阶段七 Batch 3） |
| `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` | 公开 `sdk.Renderer` 与 `scopedRenderer` 三层门控、`MaxRenderImageBytes`、内置业务插件默认装配与 `DisableBuiltinPlugins` 的 bench 纯净约定（M4 B2 前置批次） |
| `docs/adr/0011-optional-group-member-list-query.md` | 群成员列表为什么作为可选 `GroupMemberLister` 而不是给稳定 `Querier` 加方法；门控顺序、空数组/损坏响应与切片隔离（M4 B3 前置） |
| `docs/adr/0012-reverse-websocket-forward-and-poke.md` | OneBot v11 反向 WS 服务端、账号路由、合并转发与主动戳一戳的线格式和稳定边界（1.0 收口） |
| `docs/adr/0013-webpage-inspection-and-ssrf-isolation.md` | 通用网页截图/正文解析为什么走独立 `POST /v1/webpage`、独立浏览器池与进程级 SSRF 代理，以及阻断集合、SDK 扩展边界、`webpage.auto` 裸链接自动切片、`webpage.github` GitHub 预览切片（路线 1）与 QQ JSON 分享卡片的有界提取/`Accept` 仲裁（2026-11-29 §4.1） |
| `docs/adr/0014-plugin-trigger-stats-and-persistence.md` | 指令触发统计为什么在调度中心采集而不是各插件自报：三阶段口径、成功/失败/拒绝/冷却判定、全局与分群桶布局、TTL、内存聚合 + `SetNX`/`CompareAndSwap` 刷盘、`store.Close()` 前的最终 Flush，以及 `/status.trigger_stats` 的脱敏只读面 |
| `docs/result-schema-v1.md` | `bench` 结果 v1 历史契约（`docs/evidence/` 中的旧结果口径） |
| `docs/result-schema-v2.md` | `bench` 结果 v2 契约：开环口径、新增字段、分母完整性规则 |
| `docs/evidence-index.md` | 证据索引：哪些进 `docs/evidence/`、哪些只留本机、怎么按 HEAD 取回 |
| `docs/evidence-conventions.md` | 证据与验证约定（命名/进库/门禁/追溯） |
| `docs/compatibility-matrix-2026-11-15.md` | Node → Go 功能兼容矩阵（Q8）：九类能力状态、代码/测试证据与已知差异风险定级 |
| `docs/logier-source-comparison-2026-11-16.md` | `Jrys.js`/`Sign.js`/`marry.js`/`SuanGua.js`/`Tarot.js`/`EmojiHub.js` 原版源码逐项对照：既定 Go 规范、未决兼容差异、旧键未迁移、三向结论与证据分级 |
| `docs/logier-migration-inventory-2026-11-16.md` | 原版 logier `apps` 25 个 app 与 Help 目录的迁移清单：源码、规则/任务、依赖、观测证据、当前状态、后续建议；未读真实配置，未命中日志不作退役依据 |
| `docs/logier-illustration-2026-11-17.md` | 卡片插画 provider：选择链、`logier.illustration` 配置、缓存预算/失效、下载校验边界、签到/运势接入与验证边界；§6/§7 含 2026-11-20 签到插画/头像并行准备与局部生命周期验证；§9/§10 为 2026-11-18 的策略隔离、逐跳来源、单源轮换与 `Close` 语义修正 |
| `docs/logier-performance-2026-11-17.md` | logier 卡片性能批次 1～3：真实渲染基线、第 2 轮 A/B、`document_stable`/模板预解析/帮助缓存/排名单次统计、微基准、16 张逐字节视觉回归、证据与边界；§9 为 2026-11-18 的口径更正与同口径复测，§10 为配图收口批次（`ba94bc5` vs 最终）复测，§11 为帮助首次出图与截图编码批次（`6c21203` vs 最终） |
| `docs/plugin-development.md` | 插件开发规范：目录与命名、manifest/能力声明、`Setup`/`Stop` 生命周期、`sdk` 契约（KVStore/Renderer/Sender/Querier）、配置分层与账号隔离、卡片模板与渲染约定、测试分层（包单测/fake OneBot/真实浏览器几何）、性能 harness 口径、提交与证据规则 |
| `docs/deer-source-comparison-2026-11-16.md` | 原版 `yunzai-plugin-deer-pipe` 源码逐项对照：命令正则、Redis 状态模型、个人/榜单/好友/帮鹿差异、子串授权修复、授权方向、锁语义、素材与字体（8,073,152 B < 8 MiB）、未迁移项与证据边界 |
| `docs/deer-migration-inventory-2026-11-16.md` | deer 迁移清单：原版文件（物理 251/79/189 行）、功能状态、月记录/好友记录、并发与双锁、测试覆盖、12 卡真实浏览器证据、剩余旧 Redis/真实账号待办 |
| `docs/logier-help-render-scheduling-2026-11-18.md` | 帮助渲染公平调度候选测量：5 策略（sequential/overlap/lowprio/reserve/pause）× 2 轮 × 7 run 的固定混合负载矩阵；两页全冷 overlap/lowprio/pause 减 23～31%，但签到/运势 +300ms 场景回退 +110%～+155%，reserve 无帮助收益；门槛 `any_landing=false`，保留逐页准备、候选不进版本库，只提交夹具（`OTONASHI_PERF_MIXED_COMMANDS`、`sign_first`/`fortune_first`）与本文档 |
| `docs/perf-review-2026-11-15.md` | 性能评审：测量可信度（open-loop）、存储档位、json/v2 与 PGO 对照及加速优先级排序 |
| `docs/contract-replay-m0.md` | M0 离线契约回放第一切片：三份清单/profile、严格 schema、执行语义、CLI、产品薄测试、未覆盖边界 |

### 2.1 2026-11-16 B2 收口增量

**`logier.emojihub` 轮次**未新增独立文档，增量写在既有文件：

- `docs/README-Otonashi.md` 的 `plugins/logier`（`logier.emojihub`）小节：内联图片格式、8 MiB/4096 像素/8 Mi 像素/GIF 边界、拒绝来源与默认无素材说明。
- `docs/compatibility-matrix-2026-11-15.md` 的 `logier.emojihub` 行与 §10.6：输出边界与测试证据。
- `docs/engineering-quality-plan-2026-11-15.md` §10：`2af77bc` 图片契约与验证日志采集修复记录。
- `docs/evidence-conventions.md` §1.3：验证日志字段、单写入者与 `*>&1` 采集口径。

**deer 边界修复、好友与帮鹿迁移**在既有两份独立文档上更新，并同步：

- `docs/README-Otonashi.md`：`plugins/deer` 扩为个人月历、月榜、持久好友管理与帮鹿；真实浏览器卡片改为 12 例 deer + 10 例 logier；原版对照与边界补好友授权方向、精确集合、双锁与旧 Redis 边界；文末“尚未覆盖”更新。
- `docs/compatibility-matrix-2026-11-15.md`：§10.7 增补命令正则、好友存储/授权、列表、帮鹿、双锁、At 精确解析；§11.1/§11.3 改为 12 卡证据与已迁移状态。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 1 `2e9df20`、Batch 2 `cc2dc6c`、Batch 3 帮鹿/12 卡记录。
- 索引：本文件 §2 与 §2.1。

**`logier.help` 离线帮助菜单**在既有文件补充，未新增独立文档：

- `docs/README-Otonashi.md` 的 `plugins/logier`（`logier.help`）小节：别名规则、app 运行/启用快照、场景/主人过滤、目录边界、固定条目/有界分页、文本降级与五张 Edge 截图；同批真实 DOM 几何断言与证据 JSON。
- `docs/logier-source-comparison-2026-11-16.md` §6.1：原版 `help.js`/`Help` 主题逐项对照、未迁移主题/DIY 配置与验证边界。
- `docs/logier-migration-inventory-2026-11-16.md`：`help.js` 与 `apps/Help/` 改为部分迁移，更新切片/未迁移计数。
- `docs/compatibility-matrix-2026-11-15.md`：新增 `logier.help` 行，§10.6 增补帮助菜单差异。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 2 `logier.help` 记录。
- 索引：本文件 §2 与 §2.2。

**`logier.hello` 离线问候**在既有文件补充，未新增独立文档：

- `docs/README-Otonashi.md` 的 `plugins/logier`（`logier.hello`）小节：10 短语规则、整串纯文本校验、五时段原创语料、原版四时段与 `noon` 容忍、分层开关、群聊 At/私聊纯文本及测试边界。
- `docs/logier-source-comparison-2026-11-16.md` §6.3：原版 `Hello.js` 的 GPT 依赖、`re.reply(content, true)` 引用回复、`getdate.js` 四时段与 Go 离线替代逐项对照。
- `docs/logier-migration-inventory-2026-11-16.md`：切片计数改为 11（完整 4 / 部分 7 / 未迁移 14），`Hello.js` 改为部分迁移，`getdate.js` 的 `getTimeOfDay` 标为已吸收。
- `docs/compatibility-matrix-2026-11-15.md`：新增 `logier.hello` 行，默认装配与 §10.6 增补问候差异；帮助卡更新为 14 条/1164 px 与 batch6 证据。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 2 `logier.hello` 与帮助 14 条复跑记录。
- 索引：本文件 §2。

**`logier.cpmaker` 离线今日CP**在既有文件补充，未新增独立文档：

- `docs/README-Otonashi.md` 的 `plugins/logier`（`logier.cpmaker`）小节：4 别名规则、群成员抽取与跨群过滤、同日/跨日状态、发送失败重试、账号隔离锁、名称白名单、离线卡片与文本降级。
- `docs/logier-source-comparison-2026-11-16.md` §6.4：原版 `CPmaker.js` 的 Redis 键、远程图片接口、名称清洗与 Go 离线替代逐项对照。
- `docs/logier-migration-inventory-2026-11-16.md`：切片计数改为 11（完整 4 / 部分 7 / 未迁移 14），`CPmaker.js` 改为部分迁移。
- `docs/compatibility-matrix-2026-11-15.md`：新增 `logier.cpmaker` 行，默认装配与 §10.6 增补今日CP差异；帮助卡更新为 14 条/1164 px 与 batch7 证据。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 3 `logier.cpmaker` 与 13+12+5 张卡片回归记录。
- 索引：本文件 §2。

**`logier.welcome` / `logier.exit` 离线通知**在既有文件补充，未新增独立文档：

- `docs/README-Otonashi.md` 的 `plugins/logier` 两个新小节：事件过滤、身份名称/数字 ID、126 条内嵌欢迎语、账号+群 30s KVStore 冷却、无头像纯文本、失败与并发边界。
- `docs/logier-source-comparison-2026-11-16.md` §6.2：原版 `welcome.js`/`exit.js`/`welcome.json` 逐项对照、保留与 Go 差异。
- `docs/logier-migration-inventory-2026-11-16.md`：切片计数改为 11（完整 4 / 部分 7 / 未迁移 14），`welcome.js`/`exit.js` 改为部分迁移。
- `docs/compatibility-matrix-2026-11-15.md`：新增 `logier.welcome`/`logier.exit` 行，默认装配与 §10.6 增补通知差异。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 3 通知实现与最终浏览器复跑记录。
- 索引：本文件 §2 与 §2.3。

### 2.4 2026-11-16 Batch 8：`logier.tarot` 三模式与帮助/浏览器收口

`logier.tarot` 在 Batch 2 单牌切片上补三牌与彩虹，未新增独立文档，增量写在既有文件：

- `docs/README-Otonashi.md` 新增 `plugins/logier`（`logier.tarot`）小节：三条原版规则、78 张内嵌数据与校验、单牌/三牌无放回/彩虹 0–21、两条随机步骤、60 rune 问题摘要、三种 640 px 卡片、三页 At 规则、整段文本回退、原版远程依赖/GPT/预备回复与撤回/三牌合并转发未迁移、formations 未被使用、fake WS 与真实 Edge 证据边界；`logier.help` 小节同步为 5 组/17 条/9 行/1433 px、5 组/9 行/1500 px 分页上限与 batch8 截图/几何证据。
- `docs/compatibility-matrix-2026-11-15.md`：新增 `logier.tarot` 行；`logier.help` 行改为 106 px 条目/17 条/1433 px；§10.6 新增塔罗命令、数据、抽牌、素材、正则与交付六行，帮助卡改为 batch8；默认装配加入 `logier.tarot`；§11.1 改为 Batch 8 两轮 37/37 真实 Edge 证据。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 3 三模式、帮助扩容、20 例 logier + 17 例 help/deer 回归与两份几何 JSON 记录；明确此前 14 条/1164 px 是历史状态。
- `docs/logier-source-comparison-2026-11-16.md` §6.5：`Tarot.js`/`tarot.json` 三向结论、原版三条规则、formations 未被使用、Gitee/Puppeteer/远程字体/GPT 未迁移、数据哈希与行尾边界。
- `docs/logier-migration-inventory-2026-11-16.md`：`Tarot.js` 改为完整迁移（单牌/三牌/彩虹），更新切片计数与剩余 app 数。
- `assets/tarot.NOTICE.md`：明确 SHA-256 是本机 CRLF 工作副本哈希，Git index 以 LF 存储、跨平台检出哈希不同。
- 证据文件：`verification-logs/tarot-render-requests-20261116.json`（20 例 logier 请求）、`tarot-smoke-batch3/`（20 张 PNG，塔罗 7 张）、`tarot-geometry-20261116.json`（7/7 几何）、`help-render-requests-20261116-batch8.json`、`smoke-help-deer-batch3/`（help 5 + deer 12）、`help-geometry-20261116-batch8.json`；2026-11-17 最终同批复跑日志 `browser-smoke-20261117-batch8-final.log`、输出 `batch8-final-20261117/`、几何 `tarot-geometry-20261117-final.*` 与 `help-geometry-20261117-final.*`（37 张 PNG 与既有目录逐字节相同）；均为 fake OneBot/真实 Edge，不是真实 QQ 账号证据。

### 2.5 2026-11-17 Batch 9：塔罗文案收口与可选本地表情图库

- `docs/README-Otonashi.md`：`logier.tarot` 普通用户文案/11 张真实 Edge PNG/11 条几何、`logier.poke` 与 `logier.emojihub` 的可选 `plugins.emoji_library_root`、manifest/根约束/预算/重启/失败语义、帮助默认与图库两种文案/6 张帮助 PNG/6 条几何、配置入口、未覆盖边界与 Batch 9 变更记录。
- `docs/compatibility-matrix-2026-11-15.md`：`logier.tarot` 11/11、`logier.emojihub` 可选图库与稀疏分类、`logier.poke` 内联图片边界/共享快照、`logier.help` 动态文案、默认装配与 bench 跳过、本地图库加载契约、§11.1 的 42/42 真实 Edge 证据。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 9 文案/几何与可选图库实现、预算、测试和 42/42 浏览器记录；明确符号链接越界 SKIP 不能计为通过。
- `docs/logier-source-comparison-2026-11-16.md` §6/§6.1/§6.5：图库可选入口与原版 `resources`/`BASE_URL` 差异、帮助双文案、三牌用户文案与 11 张/11 条几何。
- `docs/logier-migration-inventory-2026-11-16.md`：`Poke.js`/`EmojiHub.js`/`Tarot.js` 状态更新；计数保持 25 app 中 12 个 Go 切片（完整 4/部分 8）、13 未迁移。
- 代码/配置：`Otonashi/plugins/logier/emoji_library.go`、`emoji_library_internal_test.go`、`emoji_library_e2e_test.go`、`emojihub.go`、`emojihub_test.go`、`poke.go`、`poke_test.go`、`tarot.go`、`tarot_card.go`、`help.go`、`help_internal_test.go`、`help_render_smoke_test.go`；`Otonashi/internal/config/{config.go,config_test.go,config.example.yaml}`、`Otonashi/internal/app/app.go`；`go-render/internal/renderer/{browser_smoke_test.go,browser_tarot_geometry_test.go,browser_help_geometry_test.go}`；`docs/emoji-library-manifest.example.json`。
- 提交：Batch 1 `2f8e65a`（塔罗文案与混合/彩虹 0 浏览器证据）、Batch 2 `7f2853a`（有界只读图库快照）、Batch 3（本提交，app 装配/e2e/文档）。
- 证据：`verification-logs/batch9-20261117/{tarot-render-requests-batch9.json,help-render-requests-batch9.json,cards-batch3-final/,browser-smoke-batch3-final.log,tarot-geometry-batch3-final.json,help-geometry-batch3-final.json,geometry-batch3-final.log}`；最终 24 logier + 12 deer + 6 help = 42/42 PASS，30 张既有卡与 `batch8-final-20261117` 逐字节相同，7 张旧塔罗改文案/高度、4 张新塔罗与 1 张图库帮助卡新增。Batch 8 的 37/37 与旧几何为历史证据，当前以 Batch 9 为准。
- 边界：只有 fake OneBot、临时图库夹具与真实 Edge；无真实 QQ、旧 Redis、Node 黄金差分、真实 21 类素材；符号链接越界测试因 Windows 权限 SKIP，不能报告为已验证通过。

### 2.6 2026-11-17 Batch 10：有界自定义图片命令、目录与帮助可见性

- 新增切片 `logier.customapi`（version `0.1.0`、priority 5000、仅 `message` + `CapabilityMessages`）：`commands` 原始 JSON ≤32 KiB、≤32 条、`command`/`category` 各 1..64 rune，拒绝首尾空白/控制字符/空字段/错误类型/重复命令/未知或重复字段/保留命令 `#图片指令`/trailing JSON，`[]` 明确清空，畸形整份失效；完整文字精确匹配；命中只取一次本地图库快照并重建最小 `base64://` image；`plugins.settings.logier.customapi` 按 defaults/user/groups 浅覆盖，普通装配与 bench 纯路径都只注册一个切片。
- `#图片指令` 目录回复：只列当前层可服务的字面命令（≤32 行、`· command` + “共 N 条”），三种空态文本分开（无配置 / 有配置但无素材 / 无 provider），不泄露图库路径、分类名或文件名（Batch 11 起扩为四种并区分重名，见 §2.7）。
- `docs/README-Otonashi.md`：新增 `plugins/logier`（`logier.customapi`）小节（配置预算、匹配语义、失败文本、目录、帮助可见性、fake OneBot 与真实 Edge 证据边界）；`logier.help` 小节同步为“默认 5 组 17 项 1 页 1433 px；条目可见时 2 页”。
- `docs/compatibility-matrix-2026-11-15.md`：新增 `logier.customapi` 行；`logier.help` 行补“#图片指令”可见性条件与分页；默认装配加入 `logier.customapi`；§11.1 改为 Batch 10 的 8 例帮助卡（含 2 页 customapi）。
- `docs/engineering-quality-plan-2026-11-15.md` §10：追加 Batch 10 的配置边界、目录/一致性/帮助可见性测试、Windows junction 边界（根外拒绝、根内绝对 junction 被 `os.Root` 拒绝属允许限制、无法建链则 SKIP）与 8 例帮助真实 Edge 记录。
- `docs/logier-source-comparison-2026-11-16.md`：`CustomApi.js` 对照段改为“字面命令 + 本地分类”与旧 `FunctionName` 正则/`imageUrls` 的差异登记。
- `docs/logier-migration-inventory-2026-11-16.md`：`CustomApi.js` 改为部分迁移；计数改为 13 个 Go 切片（完整 4/部分 9）、12 未迁移 app。
- 代码/配置：`Otonashi/plugins/logier/{customapi.go,customapi_internal_test.go,customapi_e2e_test.go,message_text.go,emojihub.go,help.go,help_internal_test.go,help_render_smoke_test.go,emoji_library_internal_test.go}`、`Otonashi/internal/app/{app.go,help_catalog.go,help_catalog_test.go,product_plugin_test.go}`、`Otonashi/internal/config/{config.example.yaml,config_test.go}`、`go-render/internal/renderer/browser_smoke_test.go`。
- 提交：Batch 1 `491d142`（切片核心与有界配置）、Batch 2 `1d42f95`（普通装配 + fake OneBot 逐字节）、Batch 3（本提交，目录/帮助/Windows 边界/文档）。
- 证据：`verification-logs/batch10-20261117/{help-render-requests-batch10.json,cards-batch3/,help-geometry-batch10.json,logs/}`；帮助 8/8 真实 Edge PASS、几何 8/8 无裁切/无溢出。
- 边界：只有 fake OneBot、临时图库夹具与真实 Edge；无真实 QQ、旧 Redis、真实 21 类素材；junction 根内绝对链接按 `os.Root` 被拒绝属允许限制，符号链接越界测试因 Windows 权限 SKIP。

### 2.7 2026-11-17 Batch 11：customapi 冲突保留与门禁产物隔离

- 新增 `Otonashi/internal/plugin/message_reservation.go`：`Manager.MessagePatternClaims` 以当前进程内已注册、Pattern 非空的 `message` 规则为唯一事实源；catch-all 与 notice/request/meta 不保留，`message` 子类型保守保留，`excludePluginID` 排除自身；读锁复制正则后锁外匹配，动态 Load/Unload 下一事件生效，nil Manager 不 panic。
- `logier.customapi` 增加 `CustomAPIReservedFunc` 与 `CustomAPIOptions.Reserved`：命中保留字面时 `sdk.Next` 静默让行（不调 provider、不额外回复“冲突”）；目录与帮助统一走 `classifyCustomAPICommands`，空态扩为四种（无配置 / 无素材 / 全部重名 / 重名+缺素材混合），`#图片指令` 在任何保留判定之前处理。
- 普通装配 `Otonashi/internal/app/app.go` 注入 `plugins.MessagePatternClaims` 闭包到 customapi 与 `helpAvailability.customAPIReserved`；`priority 5000` 与注册顺序只排序，`sdk.Stop` 是插件局部语义，均不能防重复回复。
- 测试：`message_reservation_test.go` 12 例表驱动 + 动态 Load/Unload；`dispatch_scope_test.go` 固化 `sdk.Stop` 只停当前插件；`customapi_internal_test.go` 增 7 个保留场景（含真实 `NewHello`+`NewCustomAPI` 单回复）；`customapi_reserved_e2e_test.go` 真实 `config.Load`→`app.New`→fake OneBot + fake render 覆盖默认层/普通组/账号:组/私聊与仅冲突/混合/清空/禁用/缺分类；`help_catalog_test.go` 补保留项隐藏/混合层可见。
- `scripts/Test-Go.ps1`：每次运行创建独占 `gotmp/build-output/build-<yyyyMMdd-HHmmss>-<8 位随机>`，`go build -o` 写入该目录（纯库模块退回普通 build），`finally` 只回收本次目录并校验直接子目录、命名、父/子级重解析点；回收失败写入日志、非零退出且不覆盖原失败码；源码树不再生成 `bench/tools/sqlite-diag/sqlite-diag.exe`。
- `docs/README-Otonashi.md`、`docs/compatibility-matrix-2026-11-15.md`、`docs/engineering-quality-plan-2026-11-15.md`、`docs/INDEX.md`、`docs/logier-migration-inventory-2026-11-16.md`、`docs/logier-source-comparison-2026-11-16.md` 六份文档同步保留判定、四种目录空态、脚本输出目录与清理、priority 纠正；计数保持 25 app 中 13 个 Go 切片（完整 4/部分 9）、12 未迁移。
- 提交：Batch 1 `a989336`（保留判定与目录/帮助统一分类）、Batch 2 `94dafb5`（普通装配与 fake OneBot 冲突回归）、Batch 3（本提交，脚本产物隔离与文档）。
- 证据：`verification-logs/batch11-20261117/{collision-repro-before.log,batch2-e2e.log,batch2-collision-fixed.log,script-fixture-success.log,script-fixture-compile-failure.log,script-fixture-test-failure.log,script-fixture-cleanup-failure.log,help-render-requests-batch11.json,logs/}`；帮助 8 例请求 46,898 B 与 batch10 SHA-256 相同，未重跑 42 图。
- 边界：只有单元测试、fake OneBot WS、fake render 与合成脚本 fixture；无真实 QQ、旧 Redis、Node 黄金差分、真实 21 类素材；保留判定只覆盖当前进程内已注册规则，不承诺预测第三方未来动态 handler；Batch 1 提交标题含 BOM 属已知瑕疵，未改写历史。

### 2.8 2026-11-17 Batch 12：按机器人账号选择本地图库

- 插件侧新增 `Otonashi/plugins/logier/emoji_account.go`：`EmojiProviderForAccount func(accountID int64) EmojiProvider` 与不可变 `emojiSelection`；selector 为 nil 时保持构造器默认 legacy provider，非 nil 时其答案权威（返回 nil 即“该账号无素材”，不回退 legacy/占位图/构建级文案）。poke/emojihub/customapi 在自身 `enabled` 检查后按 `c.Event.SelfID` 只选一次，分类列表、候选池、取图、目录共用该结果；新增三条账号级无素材文案；帮助按账号选择 notice/描述/`#图片指令` 可见性，旧单根部署仍为进程级布尔。
- 配置新增 `Otonashi/internal/config/emoji_library_roots.go`：`plugins.emoji_library_roots` ≤16 条，键必须是 `!!int`/`!!str` 的规范正十进制 int64（拒绝 0/负数/`+10`/`01`/`1.0`/`1e1`/空白/溢出/重复），值必须是 `!!str`，仅确切空串禁用；非空值禁首尾空白、必须绝对本地目录、禁网络/设备路径；`config.Load` 用 probe 拒绝被 yaml 短路的 `null`，`Validate` 对程序化表复查。
- 普通装配新增 `Otonashi/internal/app/emoji_accounts.go`：默认根优先、账号 ID 升序，同 `filepath.Clean` 根共享只读快照且只计一次，所有实际加载快照聚合原始图片 ≤64 MiB；错误定位到默认根或 `roots[<id>]`；`DisableBuiltinPlugins` 仍完全跳过；无映射时保持旧单根注入，完全未配时零值不变。
- 测试与证据：`emoji_account_test.go` 7 例（两套真实临时库、同群不串图、每事件一次、显式空、旧注入/零值、reserved 静默、4×6 交错）；config 键值/Null/预算边界；app 账号表/同根共享/聚合预算/失败定位；help 按账号；`account_library_e2e_test.go` 两个真实 `config.Load`→`app.New`→fake OneBot 双账号场景（默认根+覆盖/显式空/未映射、无默认根不借图，覆盖 customapi/emojihub/poke/hello/help/目录/启动后删源仍发旧字节）。
- 文档同步：`docs/README-Otonashi.md`、`docs/compatibility-matrix-2026-11-15.md`、`docs/engineering-quality-plan-2026-11-15.md`、`docs/logier-source-comparison-2026-11-16.md`、`docs/logier-migration-inventory-2026-11-16.md` 与 `Otonashi/config.example.yaml`；计数保持 25 app 中 13 个 Go 切片（完整 4/部分 9）、12 未迁移。
- 提交：Batch 1 `30630ab`（插件按账号选择）、Batch 2 `29f3b6d`（配置/装配/帮助，正文 `ifp.Clean` 笔误未 amend）、Batch 3（本提交，端到端证据与文档）。
- 证据：`verification-logs/batch12-20261117/{batch1-unit-four-packages.log,batch1-fast-console.log,batch2-unit-four-packages.log,batch2-fast-console.log,help-render-requests-batch12.json,help-account-render-requests-batch12.json,logs/}`；帮助 8 例请求 46,898 B 与 batch11 SHA-256 相同，账号 10/11 第 1 页与 batch10 `help-customapi-1` 逐字节相同，12 与 `help-normal` 逐字节相同（这是 Batch 13 修正前的错误语义，不能作为修复通过依据），故未新渲 PNG/几何；本轮运行环境无 Edge，不声称浏览器重跑。
- 边界：只有单元测试、临时图库夹具、fake OneBot 与历史帮助几何；无真实 QQ、真实账号、旧 Redis、Node 黄金差分、真实 21 类素材；显式空账号语义只证明“不借图”，不证明真实账号会选择正确目录。

### 2.9 2026-11-17 Batch 13：账号帮助三态与证据收口

- 帮助 `Otonashi/plugins/logier/help.go` 增加“账号无素材”第三态：notice 明说“当前账号没有可用表情素材，相关表情命令只返回文字说明”，两条描述改为“当前账号没有可用素材；命令只返回文字说明”“当前账号没有可用素材；戳一戳只回复文字说明”；`NewHelp` 在 `Catalog` 为 nil 时同时构建有图库/账号无素材目录，`handle` 按选择器结果三分支。账号级状态覆盖旧 `EmojiLibrary` 布尔，不回落默认根、其他账号或离线占位图；选择器为 nil 的旧单根/零配置仍保持旧默认或图库文案。
- 测试：`help_account_test.go` 覆盖旧默认 false、旧图库 true、选择器覆盖 `EmojiLibrary:true`、空菜单、并发分类、自定义 Catalog 双状态；`help_internal_test.go` 增加账号无素材目录隔离/边界；`account_library_e2e_test.go` 普通装配逐页断言 notice、真实 `send_msg` 目标/单段 text、账号 12 render 500 仍单条完整 At+text、旧单根与零配置文案不变；`help_render_smoke_test.go` 与旧账号 12 断言同步改为账号级语义。
- 请求导出：旧 8 例仍 46,898 B/SHA `25B9D169…E5CC` 且逐例 HTML 相同；账号 7 场景（10/11 有图库两页、12 显式空、13 无默认未映射、12 空菜单）为 `help-account-render-requests-batch13.json`（41,357 B），10/11 两页与 batch10 customapi 两页逐字节相同，12/13 无素材页 4,715 字符/SHA 前缀 `1172A044B171B044`，不再等于 `help-normal`。
- 文档与清理：同步六份文档；Batch 3 执行 `gotmp` 实际清理，清单见本轮唯一报告；迁移计数保持 13 个 Go 切片 / 12 个未迁移 app。
- 提交：Batch 1 `1933725`（帮助三态）、Batch 2 `d8e69b4`（普通装配真实行为）、Batch 3（本提交，导出/文档/清理）。
- 证据：`verification-logs/help-account-state-20261117/{batch1-pre-fix-overlay.log,batch1-post-fix-overlay.log,batch1-focused-help-tests.log,batch1-unit-four-packages.log,verify-3dc6c5f-20261117-142041-fast.log,batch2-account-e2e.log,batch2-logier-package.log,batch2-unit-four-packages.log,verify-1933725-20261117-142616-fast.log,batch3-capture-export.log,batch3-render-request-compare.log,batch3-cleanup.log,help-render-requests-batch13.json,help-account-render-requests-batch13.json}`；本机六处 Edge/Chrome 路径全部缺失，账号无素材卡的视觉/几何未在真实浏览器验证，不能把旧 `help-normal` 图冒充修复后证据。

### 2.10 2026-11-17 M0 离线契约回放第一切片

- 新增 `docs/contract-replay-m0.md`：版本化 manifest（`SchemaVersion=1`、suite `otonashi-m0-contract-replay`、4 MiB/64 case 等硬上限）、全字段规范事件与精确比较器、真实 decoder/插件管理器/调度器/内存存储/真实 OneBot 客户端执行器、本地假 OneBot wire、CLI 退出码与确定性报告，以及未覆盖清单。
- 三份清单共 37 例：`decoder-manifest.json` 6、`b1-core-manifest.json` 16、`b1-plugin-manifest.json` 15；profile 为闭合注册表 `decoder.static`/`core.*`/`b1.system`/`b1.poke`/`b1.product`。
- 代码：`Otonashi/internal/contractreplay/{schema,manifest,observe,compare,runner,stubs,wire}.go`、对应测试与 `testdata/`；`Otonashi/cmd/contract-replay/main.go`；`Otonashi/internal/contractreplay/product_test.go`（真实 `config.Load → app.NewWith(DisableBuiltinPlugins + system) → 假 OneBot` 薄装配）。
- 文档同步：`docs/README-Otonashi.md` 新增“M0 离线契约回放”小节并改写“尚未覆盖”条目；`docs/engineering-quality-plan-2026-11-15.md` §10 追加实现与边界；`docs/compatibility-matrix-2026-11-15.md` §11.1 追加验证状态；本文件 §2 与 §2.10。
- 提交：Batch 1 `b3a2490`（schema/比较器/decoder 6 例）、Batch 2 `e544304`（真实核心 + B1 16 + 15 例）、Batch 3（本提交，CLI/薄装配/文档/清理）。最终 Fast/Full 证据见本轮唯一报告。
- 边界：只启用 `synthetic + static-spec + synthetic-complete`；无历史日志脱敏 manifest、Node 黄金差分、真实 QQ、真实图库素材或完整 built-in 装配；`NOT_RUN` 不计 PASS。

### 2.11 2026-11-17 M0 门禁补修、CLI 自动回归与 Otonashi 更名

- Batch 1 `ad7d65a`：闭合 profile/transport/trace 注册表；`synthetic-complete`+缺字段、decoder 静默/空断言、非 silent 空断言在加载期拒绝；`unresolved` 差异固定 `NOT_RUN` 且不可绕过；Dispatcher 错误去重/独立错误/panic 稳定分类；harness 明确拥有 cancel、客户端退出信号与 5s 有界 join，`manager.Stop`→cancel→join→wire/backend 关闭，清理失败计 `ERROR`。新增 `gates_test.go`/`dispatcher_observe_test.go`/`lifecycle_test.go`。37 例 CLI 两次 exit 0、stdout SHA-256 仍为 `4CC78E68…6A26`。
- Batch 2 `21b4fd6`：主模块目录 `go-yunzai`→`Otonashi`，入口 `cmd/yunzai`→`cmd/Otonashi`、`cmd/yunzai-bench`→`cmd/Otonashi-bench`，module path 改为 `github.com/nianyuechan/otonashi/Otonashi`；默认调试/会话/握手文本与日志哨兵统一 `[Otonashi]`/`Otonashi`；Test-Go 四模块列表与 bench 脚本构建入口/二进制名同步。保留 `bench/env/go-yunzai` 运行时目录、`bench/configs/config-render.yaml` 的 `[go-yunzai]` 基准文本与固定调试页 Title。更名后 37 例 stdout 哈希不变。
- Batch 3（本提交）：`cmd/contract-replay` 真实子进程自动回归（37 例两次稳定、改错 expected→exit 1 含 `case_id`/路径、缺文件/坏 JSON→exit 2、四类变异永不 PASS、额外期望 action 负向）；`product_test.go` 复用 `b1/system/recall/master-wire` 清单例并以 `App.Run` 的 dispatcher drain 为完成屏障、共享 `CompareObservation`；`docs/contract-replay-m0.md` 补门禁/观测/关闭/回归/边界；清理本轮临时构建。
- 边界不变：M0 仍是 `synthetic + static-spec + synthetic-complete` 首轮；无历史脱敏 manifest、Node 黄金差分、真实 QQ/Redis、真实 21 类素材或完整 built-in 装配。

### 2.12 2026-11-17 Batch 14：签到卡与帮助菜单原版样式还原

- 签到 `Otonashi/plugins/logier/{sign_card.go,sign.go}`：按原版 `apps/Sign.js` 重做 800 px 白底圆角、135° 浅蓝渐变头栏、80 px 圆形首字头像、19 px 蓝色问候/昵称、15 px 灰色签到行、居中 `2006/01/02` 日期、760×428 圆角本地插画、灰色斜体引号寄语、`#f8f9fa` 底栏与蓝色数值；短昵称 720 px、长昵称 780 px；重复/私聊/长昵称沿用真实数据语义。
- 帮助 `Otonashi/plugins/logier/{help.go,assets_style.go,assets/*}`：按原版 `resources/help/index.html`、`index.css`、`theme/default/config.js` 重做 825 px 三列；`help-main.png`（原 `main.webp` 底部 alpha 渐隐）、`help-bg.jpg`（原 `bg.jpg` 顶裁 825×1400）、`help-icon.png`（原 `icon.png` 顶部 500×500）全部 `//go:embed` 为 `data:` URI；50 px 标题、15 px 圆角深色半透明面板、`#ceb78b` 分组/命令、40 px icon sprite、白色说明、Otonashi 真实页脚；6 组/12 行/1500 px 有界分页，默认 5 组/17 条/7 行/1278 px，`#图片指令` 可见仍单页。
- 安全/契约：`template.URL`/`template.CSS` 修复 `#ZgotmplZ`；帮助总体约 3.11 MB，低于 go-render 4 MiB；不引用 `http(s)`/`file:`/远程字体/图片/GPT；真实注册与账号图库/权限/GroupOnly/命令冲突可见性、未迁移功能隐藏、文本降级、图片大小限制、默认离线、安全边界均保留。
- 测试：`sign_test.go` 增 `sign-line`/`date-text`/`quote`/`highlight` 断言；`help_internal_test.go` 改三列/1278 px/`n/m`；`help_test.go` 825 px/`url(` 安全；`help_render_smoke_test.go`/`customapi_reserved_e2e_test.go` 改单页；新增 `sign_style_render_test.go` 导出 4 例。`go-render/internal/renderer/browser_help_geometry_test.go` 选择器改为 `#ready`/`.container`/`.cont-box`/`.copyright`。
- 证据：`verification-logs/style-20261117/{sign-render-requests.json,help-render-requests.json,help-account-render-requests.json,cards/,help-geometry-current.json,help-geometry-current.log,sign-reference-vs-new.png,help-reference-vs-new.png}`；真实 go-render + Edge 157 `-allow-network=false` 渲染 4 签到 + 7 帮助 + 5 账号 = 16 张 PNG，全部 200 且 < 8 MiB；签到 800×720/780、帮助 825×1278/620/1288/704 逐张目视；帮助几何 7/7 PASS（2.39s）。
- 缺项：参考签到插画“和服少女红伞樱花”本地缺失，使用原版默认 `gallery/114388636.webp`；真实 QQ 头像未请求，用昵称首字；HYWH-65W/NZBZ 商业字体未内嵌；帮助角色图渐隐与页脚对比度仍与原版有差异；`HelpTheme.js` DIY/主题切换未迁移。本轮只做离线视觉验证，未向 QQ 发送新版卡片。

### 2.13 2026-11-17 logier 性能批次 1：可配置插画 provider

- 新增 `Otonashi/plugins/logier/illustration.go` 与 `illustration_fetch.go`：选择链为“本地素材/有效缓存 → 明确启用的远程源 → 内置图”；本地目录 5 分钟重扫、最多 16 图/16 MiB，远程缓存 8 条/16 MiB/10 分钟并按来源 hash 过滤，single-flight 使用脱离调用者的 4s+1s 上下文，失败源退避 30s。
- HTTP 加固：`Proxy=nil`、只拨号已校验 IP、默认拒绝回环/私网/link-local/CGNAT/文档网段、重定向 ≤2 且逐跳校验、TLS 默认校验、4s 总超时、1 MiB 响应上限、仅接受 JPEG/PNG/GIF 并复用表情图库的完整解码与尺寸/像素/GIF 帧限制；失败一律降级内置图，日志只打 host 与原因。
- 卡片接入：`SignOptions.Illustration`（760 px 宽、高度 428–620 钳制）与 `FortuneOptions.Illustration`（`.card` 最底层背景 + 半透明渐变覆盖）；`internal/app` 在注册内置插件前创建共享 provider，按 `AccountID`/`GroupID` 读取 `logier.illustration`。
- 新增 `docs/logier-illustration-2026-11-17.md`（配置示例、预算、失效、边界），并更新 `docs/README-Otonashi.md` 的 `logier.jrys`/`logier.sign` 两条。
- 测试：`illustration_internal_test.go` 16 例（本地/随机/缓存/TTL/并发合并/取消传播/无效载荷/HTML/重定向/私网/超限/跨账号隔离/地址策略/源顺序）；`illustration_e2e_test.go` 普通 YAML → `config.Load` → `app.New` → fake OneBot + fake render，断言签到卡内联 YAML 配置的 PNG、运势卡用作背景且未回退内置 JPEG。
- 边界：全部 HTTP 用例为本机 `httptest`，未访问真实公网图源；不声称任何外部图源长期可用。

### 2.14 2026-11-17 logier 性能批次 2～3：就绪信号、模板复用、帮助缓存与回归

- 基线（`a01b65e`，真实 Tabbit 1.21.21.0、n=10、并发 1、每次运行临时目录内的真实 SQLite）：签到首图 1043.38 ms、重复签到 2066.67 ms、运势 883.78 ms、帮助 1855.54 ms、帮助翻页 3910.93 ms；`render_ms` 占 98% 以上，存储为 1 ms 量级；帮助 3.11 MB HTML 含 1.96 MB base64 角色图，是最大单项。**口径更正（2026-11-18）**：旧“内存 KVStore”不成立；`sign_repeat` 是每样本 2 个处理器之和，修正后约 0.55 s，见 §2.15。
- 第 2 轮 `5685ad8`：go-render 新增 `document_stable`（字体、`<img>.decode()`、CSS 背景图加载、双 rAF；不改默认 `load`/`network_idle`）；SDK 新增 `HTMLTemplate` 预解析；logier 七个固定模板每进程解析一次；帮助 PNG 增加 4 条/16 MiB/15 min LRU+TTL 缓存（key 含完整 HTML 与渲染参数，只缓存图不缓存回复）；`rankOf` 改单次计数并保持同分小 ID 在前。
- A/B（同机、两个全新渲染器进程）：签到 -46.3%、重复签到 -46.3%（旧口径，两边同为 2 个处理器）、运势 -48.4%、帮助首次 -19.9%/分页首次 -22.1%、同一 HTML 重渲染 -26.7%；帮助缓存命中中位 20.37/37.55 ms，必须与首次 1.46/3.00 s 分开解读。Go heap delta 46.89→23.76 MB，`total_alloc` 2.87→2.12 GB。
- 视觉回归：16 张签到/帮助 PNG 与 `style-20261117/cards` 的 SHA-256 逐字节相同（含长昵称、私聊、空/长菜单、两页上限、自定义指令、账号三态）；运势卡旧 `network_idle` 与新 `document_stable` 同 HTML 各渲染一次，851527 B 逐字节相同。
- 新增 `docs/logier-performance-2026-11-17.md`（全部数字、命令、证据路径、微基准、边界）；`docs/README-go-render.md` 增补 `document_stable` 与 `render_queue_wait_seconds`；`docs/README-Otonashi.md` 更新 logier 卡片等待条件、帮助缓存语义与性能批次小节。
- 边界：只测签到/运势/帮助三类；n=10/并发 1/单机暖浏览器，P95 只是指示值；`send_ms` 由 fake sender 记为 0，真实图片上传与 QQ 发送未计入；未访问真实公网图源，未做旧 Redis/Node 黄金差分。
- 最终 Full 门禁在 `d3ad0c5`（含本文档）的干净工作区通过（Otonashi、go-render、bench、bench/tools/sqlite-diag 全部包 `ok`，exit 0，99.42 s，`round3/full/verify-d3ad0c5-20261118-010941-full.log`）；代码修复树 `5685ad8` 另有 `verify-5685ad8-20261118-010548-full.log`（99.26 s）。浏览器测试未设 `RENDER_SMOKE_CHROMIUM` 时 SKIP，真实浏览器证据为单独运行的 `TestChromedpDocumentStableWaitsForInlineAssets` 与 Tabbit 卡片重放。

### 2.15 2026-11-18 复审修正：插画策略隔离、随机池、签到高度与缓存预算

评审针对 `942ac53` 提出六项问题，复现后逐项修复；实现细节见 `docs/logier-illustration-2026-11-17.md` §9 与 `docs/logier-performance-2026-11-17.md` §9，证据见 `verification-logs/fix-perf-20261118/`。

- **跨账号私网绕过**：原实现全体共用一个 `http.Transport`，一个账号允许私网取得的空闲连接会被另一账号复用，跳过地址校验。现按 `allow_private_hosts` 分两套 client/Transport，并发合并键与缓存可用范围同步分区；每个成功响应经 `httptrace` 记录对端，非公网取得的字节只在允许私网的策略下可见（`illustration.go`、`illustration_fetch.go`）。
- **高图挤出寄语/底栏**：签到卡高度改为按内容计算（头栏行数、图片声明高度、寄语行数、底栏），`signCardRequiredHeight` 不足时向上取整加 8 px 余量；默认 720、长昵称 780 保持不变，760×620 图得 920、长寄语 795、极端组合 1029（`sign.go`、`sign_layout_internal_test.go`）。
- **远程池钉一张图**：远端维持有界候选池（目标 3 张，后台按 1 分钟节流补图，单飞、可被 `App.Close` 取消），命中不下载；12 次连续取图至少出现多张而不是同一张。
- **内容去重丢来源**：缓存条目改为最多 8 条来源归属（各自带私网标记），同内容不同来源合并且不覆盖；A 账号的图不会因 B 账号写入同一内容而失配。
- **help 图 LRU 不清 order**：新增 `lruIndex`（order + pos），`entries`/`index`/`bytes` 在 `removeKey` 统一删除；1000 个 key 压测后三者仍为 4。
- **本地快照无总预算**：`illustrationLocalCache` 增加进程级 8 路径 / 24 MiB 预算，每次取图先清理全部过期快照，超限按 LRU 淘汰；单路径 16 图 / 16 MiB 上限保留。`App` 新增 `illustrationStop`，先停补图再关 renderer/store。
- **测量口径**：`perf_baseline_test.go` 改为真实 SQLite 临时库、预热在计时外、每样本只计 1 个处理器并断言渲染次数；`942ac53` 与修复后同口径 n=10 对比无回退（签到 553.98→557.57 ms、重复 550.88→552.12 ms、帮助命中 22.00→21.26 ms）。旧“内存 KVStore”“重复签到 2067 ms”已在 §2.14 与 `docs/logier-performance-2026-11-17.md` 标注更正。
- **回归测试**：插画 9 例（策略隔离 ×2、池轮换、补图合并/取消、归属保留、元数据有界、本地预算 ×2）、`lru_index_test.go` 3 例、help 缓存 4 例、签到位图布局 8 例、真实浏览器几何 `browser_sign_geometry_test.go` 8/8。
- **视觉**：`sign-normal`/`sign-repeat`/`sign-private`/`sign-long-nickname` 四份 HTML 与 `942ac53` 逐字节相同，重渲染 PNG 的 SHA-256 与 `round3/cards/` 完全一致；新增内容用例由几何断言覆盖。
- **规范文档**：新增 `docs/plugin-development.md`，并在 `docs/README-Otonashi.md`、`AGENTS.md` 加入口。

### 2.16 2026-11-18 logier 配图保底收口：逐跳来源、单源轮换、宽拉丁寄语与性能复核

本轮从 `ba94bc5` 接手，分三批独立提交，目标只收口“签到/运势随机配图保底可靠可用”，不代表整个 logier 迁移完成。

- **Batch 1 `67f1118`**：私网首跳→公网末跳改为逐跳记录整条下载路径（任一跳非公网即 `privateOnly`）；前台/后台/合并/退避/探测按 `(sourceKey, allowPrivate)` 分区；单 URL 池目标 3、1 分钟节流、统一探测键与活跃条目上限（attempts 64、failures `2*maxSources+4`）；`Close()` 等待补图退出，第二次 `Close()` 同 `closeDone`。新增 7 个回归测试，合法公网 peer 字节仍可跨账号复用。
- **Batch 2 `c3bc559`**：签到寄语 ASCII 宽度由 0.6em 改为保守 1em，300 个 W 的 6 行寄语卡高 842，底栏从压住 25.98 px 变为留 21.02 px；新增宽拉丁/中英混排/长昵称+长寄语+高图 5 个真实浏览器用例（13/13 PASS）；`browser_sign_geometry_test.go` 改为显式核算 clamp 428/620 与裁切比例。四张旧卡 HTML/PNG 与本轮基线逐字节相同。
- **Batch 3（本轮文档与性能收口）**：校正 `plugin-development.md` 的能力门控、Run/Close 顺序、旧插件恢复规则、逐跳来源与裁切断言；性能 harness 分开 `help_first` 与 `help_normal/help_paginated` 缓存命中（命中行 `NoRender`），新增本地假图源 cold/warm/refill 请求数；`ba94bc5` 与最终代码同机、同浏览器、同 fixture、n=10、并发 1 对照。没有新增 AST 自动门禁，文档只声明“约定 + 现有 SDK 契约测试”。
- 证据：`verification-logs/batch1-20261118/`、`batch2-20261118/`、`batch3-20261118/`；最终 Full 日志与三批 SHA 见 `batch3-20261118/REPORT.md`。网络测试只用本机 `httptest`，未连真实 QQ/SnowLuma/公网图源。



- 现行源码路径以项目根为基准；主模块目录为 `Otonashi/`，Go module path 为 `github.com/nianyuechan/otonashi/Otonashi`，启动入口为 `Otonashi/cmd/Otonashi`，基准入口为 `Otonashi/cmd/Otonashi-bench`。
- `docs/README-Otonashi.md` 中的源码路径相对 `Otonashi/`；`docs/README-go-render.md` 同理相对 `go-render/`。
- 两个 README 因原文件名相同，归档时加了来源前缀，避免同名覆盖。

> **更名说明（2026-11-17）**：主模块目录由 `go-yunzai/` 改名为 `Otonashi/`，模块 path 同步为 `github.com/nianyuechan/otonashi/Otonashi`，不再带 `go-` 前缀；`go-render`、`bench`、`bench/tools/sqlite-diag` 模块名与 `bench/env/go-yunzai` 运行时环境目录不变。历史报告、旧日志与历史命令保留当时的 `go-yunzai/...` 原文，不代表现行布局；迁移表中的“原路径”列同理。

> **历史路径说明（2026-11-15）**：下面迁移表的"原路径"列，以及历史文档（`audit-completed-work-2026-11-14.md`、`code-review-plan-2026-11-15.md`、`fix-plan-2026-11-15.md`、`engineering-quality-*.md`、`review-new-changes-2026-11-14.md`）正文里出现的 `bench/reports/...` 与 `bench/env/results/...` 都是**当时的位置**，不是现行路径：
>
> - `bench/reports/` 已随文档迁移清空，不再有文件；
> - `bench/env/results/` 自 2026-11-15 起整体退出 Git 索引（磁盘 145 个文件保留、不进版本库），归档快照在 `docs/evidence/`；
> - 现行位置以本文件 §1 与 `docs/evidence-index.md` 为准。

## 4. 文件索引

| 原路径 | 当前路径 |
|---|---|
| `2026-11-12/bun-migration/outputs/trss-yunzai-bun-migration-assessment.md` | `docs/trss-yunzai-bun-migration-assessment.md` |
| `2026-11-12/perf-baseline/outputs/TRSS-Yunzai-perf-stability-baseline.md` | `docs/TRSS-Yunzai-perf-stability-baseline.md` |
| `2026-11-12/trss-refactor-assessment/outputs/trss-yunzai-refactor-assessment.md` | `docs/trss-yunzai-refactor-assessment.md` |
| `2026-11-13/framework-survey/outputs/robot-framework-survey.md` | `docs/robot-framework-survey.md` |
| `2026-11-13/go-rewrite-blueprint/outputs/TRSS-Yunzai-Go-native-rewrite-blueprint.md` | `docs/TRSS-Yunzai-Go-native-rewrite-blueprint.md` |
| `2026-11-13/source-verification/outputs/trss-yunzai-bun-migration-source-verification.md` | `docs/trss-yunzai-bun-migration-source-verification.md` |
| `audit-completed-work-2026-11-14.md` | `docs/audit-completed-work-2026-11-14.md` |
| `bench/reports/capacity-100-groups-200rps.md` | `docs/capacity-100-groups-200rps.md` |
| `bench/reports/phase0-baseline.md` | `docs/phase0-baseline.md` |
| `bench/reports/phase0-profile-2026-11-14.md` | `docs/phase0-profile-2026-11-14.md` |
| `bench/reports/phase0-profile-2026-11-15.md` | `docs/phase0-profile-2026-11-15.md` |
| `go-yunzai/README.md` | `docs/README-Otonashi.md` |
| `go-render/README.md` | `docs/README-go-render.md` |
| `plan.md` | `docs/plan.md` |
| `review-new-changes-2026-11-14.md` | `docs/review-new-changes-2026-11-14.md` |
| `next-agent-prompt.md`（未跟踪） | `docs/next-agent-prompt.md` |
| 新建 | `docs/code-review-plan-2026-11-15.md` |
| 新建 | `docs/fix-plan-2026-11-15.md` |
| 新建 | `docs/engineering-quality-plan-2026-11-15.md` |
| 新建 | `docs/engineering-quality-review-2026-11-15.md` |
| 新建 | `docs/result-schema-v1.md` |
| 新建 | `docs/adr/`（11 份，见 §2） |
| 新建 | `docs/evidence-index.md` |
| 新建 | `docs/evidence-conventions.md` |
| 新建 | `docs/evidence/`（21 个快照，清单见 `docs/evidence-index.md` §2） |
| 新建 | `docs/compatibility-matrix-2026-11-15.md` |
| 新建 | `docs/perf-review-2026-11-15.md` |

## 5. 维护规则

2026-11-20 验收工具入口：`docs/README-Otonashi.md`“离线测试”记录 48 卡一键命令、
Git 故障回归与 CSV 定向测试；`docs/engineering-quality-plan-2026-11-15.md` Q2
说明脚本工具与四模块 Full 的覆盖边界。本轮修复前后日志和正式报告位于本机
`F:\Work\音无\verification-logs\otonashi-acceptance-tool-repair-20261120-093922`，历史验收报告保留原文。

- 新增文档必须在本文件登记（§2 或 §4），否则视为漏项。
- 归档文档后，旧路径不再作为现行引用；历史记录里的路径按 §3 的说明理解为"当时位置"。
- ADR 只追加不改写；需要推翻既有决定时新写一份并标注被取代关系。
