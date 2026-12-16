# Markdown 归档索引

本目录集中存放项目自有 Markdown 文档。此前的 15 个受跟踪文档已用 `git mv` 迁移到这里；内部交接提示词不入库（`docs/next-agent-prompt.md` 已由 `.gitignore` 排除，旧的过时交接稿已于 2026-12-14 移出仓库归档），不随公开仓库发布。第三方依赖、`mysy2`、`node_modules` 和运行时证据目录中的文档不在归档范围。

2026-11-15 起新增 `docs/adr/`（架构决策记录）、`docs/evidence/`（原始压测/运行证据的本地历史快照，2026-12-14 起整体被 `.gitignore` 忽略，不入公开仓库）与两份证据规范文档，结构见 §1。

## 1. 目录结构

| 位置 | 内容 | 入口 |
|---|---|---|
| `docs/*.md` | 计划、基线、审查、两个 README 的归档 | 本文件 §3 |
| `docs/adr/` | 架构决策记录 0001–0031（固定结构：状态/背景/决定/后果/备选方案） | `docs/adr/` |
| `docs/evidence/` | 原始压测/运行证据的本地历史快照（22 个文件）；2026-12-14 起已被 `.gitignore` 整体忽略，`git ls-files docs/evidence/` 为空，**不入公开仓库** | `docs/evidence-index.md` §2 |
| `docs/evidence-index.md` | 归档清单、未归档清单、按 HEAD 取回与复算方法、归档选择规则（现行策略见文首说明） | — |
| `docs/evidence-conventions.md` | 结果/日志命名、进库口径、Fast/Full 门禁、评审清单 | — |

> **证据口径说明（2026-12-14）**：原始压测/运行证据一律不入公开仓库。`docs/evidence/` 只保留在本机；`git show`/`cat-file` 追溯只适用仍存在于历史提交中的历史证据，新证据改由本地 `verification-logs/<唯一目录>/` 留档（见 `docs/evidence-conventions.md` §2）。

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
| `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` | 公开 `sdk.Renderer` 与 `scopedRenderer` 三层门控、`MaxRenderImageBytes`、内置业务插件默认装配与 `DisableBuiltinPlugins` 的 bench 纯净约定（M4 B2 前置批次）；§5 补遗：11 个扩展插件经 `extensionPluginsWith(deps)` 装配（2026-12-16 新增 `p520` 纯文本年度 520 卡池，`Priority 49` 与 `party` 同末位，`#游艺帮助` 增至 7 行 `797 px`）、能力清单、优先级带 40–49、玻璃卡契约（≤256 KiB / 零内联 style / 原图回执 / 全链路纯文本降级 / 单一受控任务），以及 2026-12-15 契约收口补遗（`party.timers` / `minigames.timers` 状态与通知预算分离、通知失败回滚不吞局、`minigames` 裸数字提示按索引自愈重建；内联 `style` 分级见 `docs/plugin-development.md` §7）；2026-12-16 补遗：`party`/`minigames` 超时通知回滚加固（全量状态守卫、定时器条目 `failures` 有界重试上限 3、per-item 20s 总预算与 10s 主预算/4s 纯文本兜底/4s 回滚预留、超时 `finished` 记录 TTL 25s、多人牌桌通知全失败回滚与战绩后置方案、注入时钟预算断言与 dispatch/rconsole 确定性证据） |
| `docs/adr/0011-optional-group-member-list-query.md` | 群成员列表为什么作为可选 `GroupMemberLister` 而不是给稳定 `Querier` 加方法；门控顺序、空数组/损坏响应与切片隔离（M4 B3 前置） |
| `docs/adr/0012-reverse-websocket-forward-and-poke.md` | OneBot v11 反向 WS 服务端、账号路由、合并转发与主动戳一戳的线格式和稳定边界（1.0 收口） |
| `docs/adr/0013-webpage-inspection-and-ssrf-isolation.md` | 通用网页截图/正文解析为什么走独立 `POST /v1/webpage`、独立浏览器池与进程级 SSRF 代理，以及阻断集合、SDK 扩展边界、`webpage.auto` 裸链接自动切片、`webpage.github` GitHub 预览切片（路线 1）与 QQ JSON 分享卡片的有界提取/`Accept` 仲裁（2026-11-29 §4.1） |
| `docs/adr/0014-plugin-trigger-stats-and-persistence.md` | 指令触发统计为什么在调度中心采集而不是各插件自报：三阶段口径、成功/失败/拒绝/冷却判定、全局与分群桶布局、TTL、内存聚合 + `SetNX`/`CompareAndSwap` 刷盘、`store.Close()` 前的最终 Flush，以及 `/status.trigger_stats` 的脱敏只读面 |
| `docs/adr/0015-card-illustration-dimension-budget.md` | 卡片插画使用独立尺寸预算，不复用 emoji 校验上限 |
| `docs/adr/0016-miao-plugin-compatibility-rendering.md` | miao-plugin 行为兼容与原生界面渲染 |
| `docs/adr/0017-render-local-file.md` | 本地静态文件（`file://`）渲染路径 |
| `docs/adr/0018-illustration-remote-batch-and-help-png-cache.md` | 插画远端批次缓存与帮助卡成品 PNG 缓存 |
| `docs/adr/0019-miao-profile-raw-and-card-delivery.md` | miao 面板原始数据、成品图片与发送体积治理 |
| `docs/adr/0020-miao-damage-matrix-and-liangshi-calc.md` | miao 伤害词条矩阵、文本伤害行与 liangshi-calc 只读兼容 |
| `docs/adr/0021-liangshi-gs-calc-basic-compatibility.md` | liangshi-calc 原神 calc_basic 与全角色只读兼容扩展 |
| `docs/adr/0022-sr-damage-plan-switch.md` | 星铁 `#伤害` 多方案交互（原生卡片方案切换条与文本兜底） |
| `docs/adr/0023-miao-profile-change-outfit.md` | `miao.profile` 模拟换配装（`换` / `变` / `改`）兼容切片 |
| `docs/adr/0024-liangshi-sr-calc-basic-and-trailblazer-mapping.md` | 星铁 liangshi-calc calc_basic 全量兼容与开拓者命途映射 |
| `docs/adr/0025-builtin-web-control-plane.md` | Go 核心内置 Web 控制面为什么默认关闭、只监听回环、使用独立鉴权与 CSRF 防护，`plugins.settings` 热生效与「需重启」配置的边界，插件配置 Schema 的可选 SDK 扩展，阶段 B 通过 `embed.FS` 内置严格 CSP 的音无风格前端，阶段 X 用同源 `logier.help` 模型提供只读帮助卡与图片/文本双格式端点，阶段 Y 恢复运行日志并与帮助并存、折叠胶囊扩为 `56×380`，阶段 Z 统一 pulse card 表面、校准雾白层次并把 `plugin_covers` 接进设置页，以及阶段 AA 把 `midnight` 的卡片、单元格、行、标签表面收敛到 pulse card 一档且保持 `mist` 零改动的决策 |
| `docs/adr/0026-yenai-plugin-group.md` | 椰奶插件组 V1：上游 GPL-3.0 行为参考与零拷贝边界、`yenai.assistant`/`yenai.state`/`yenai.nsfw` 三切片、`ExtraPlugins` / 通用 `ExtraPluginsWithDeps` 装配偏离、申请登记 CAS、默认关闭 + 双重门禁 + 公网网络策略、状态卡自建模板（2026-12-13 起含 `#椰奶状态pro`/`#状态pro`、共享宿主采集与纯文本兜底）、与 logier/rconsole 同源的共享插画帮助卡与许可证未决、2026-12-15 撤回通知升级（群名/头像/管理撤回语义/发信人快照/好友去重） |
| `docs/adr/0027-help-plugin-covers.md` | 帮助卡按 `PluginID` 解析封面：`plugin_covers` 本地覆盖 > 构建内嵌 `assets/covers/` > 精灵图回落；阶段 Z 起 `plugin_covers` 以 `pluginID=路径` list 在控制面可编辑并兼容旧 YAML map；V1 不开放远程 URL，32 px 图标槽与高度模型不变，缓存键继续由完整 HTML 内容哈希失效 |
| `docs/adr/0028-startup-argument-quoting-and-memes-availability-task.md` | 启动脚本用显式 Windows 参数引用拼成单条命令行，消除 `Start-Process -ArgumentList string[]` 对含空格 Chrome/Edge/Tabbit/`CHROMIUM_PATH` 的隐式 join 依赖；`memes.core` 的 `/keys` 可用性刷新改为 SDK 一次性 `Task`（3s 预算），`Start` 不再触网，失败保留全量语料，Stop 由插件管理器取消并等待 |
| `docs/adr/0029-core-master-list-sdk-export.md` | 核心主人列表为什么以只读字段 `Permissions.Masters` 暴露（本事件账号、升序去重、非 nil 空切片、按插件深拷贝），为什么不给 `Querier` 加方法也不透传 `Policy`，以及椰奶 `recall_forward_masters` 变为可选覆写、留空回落核心主人 |
| `docs/adr/0030-speech-statistics-plugin.md` | 水群统计独立领域插件：上游 MIT 行为参考与零拷贝边界、`Accept` 计数口径与恒返 `AcceptNextPlugin`、5 个 KV 键族（`u`/`g`/`idx`/`ach`/`cfg`，TTL=0）、有界 LRU + `CompareAndSwap` 热路径、19 个内置成就与 10 类条件、4 张清亮冰晶玻璃数据卡与 700 px 帮助海报（`#水群全局统计` 2026-12-15 升级为有界跨群聚合：共享 3s 预算 + 20,000 成员键上限、零热路径写入、30s 账号短缓存、4 格概览与按发言/字数/成员/群号排序、`Partial/Truncated` 降级；第三批补遗：`HasError`/`BudgetExpired`/`CapReached` 显性状态与纯文本头部 `说明：`、单群扫描 5000 对齐与覆盖提示、256 条带 epoch 缓存防倒灌与清群开始/结束双失效、成就 CAS 回调重算与真实新解锁通知）、共享 `#查看原图` 回执（引用后可省略 `#`）、明确裁掉的 39999 端口/sharp/僵尸群清理/旧 `data` 迁移 |
| `docs/adr/0031-optional-group-info-query-and-group-avatars.md` | 可选 `sdk.GroupInfoQuerier`（`get_group_info`）与 `pluginkit` 群头像：不动 `Querier` 三方法、`pluginkit` 独立 `avatar:group:v1:` 键空间防同号串图、`logier.GroupAvatarProvider` 可选扩展、`speech` 的 `gmeta:` 24h KV + 内存缓存 + 负缓存 60s、只解析展示群且并发 ≤4/预算 3s、群名清洗与脱敏展现规则 |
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

### 2026-12-16 760 px 清亮冰晶玻璃海报统一（媒体/帮助/菜单卡）

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补遗：`pluginkit.PosterGlassCSS` 升级为 760 px 清亮冰晶玻璃体系并新增稳定导出 `pluginkit.PosterGlassWidth = 760`；`.backdrop` 改为 24 px 透明外衬内 22 px 圆角的晴夜琉璃靛渐变（`#242e64 → #2f3c7d → #3b4b96` + 右上雾紫光晕）+ 模板 `BackgroundCSS` 插画层 + 渐层回退，`.container` 低模糊 `blur(2px) saturate(1.12)` 半透明玻璃，标题/统计/行/提示/页脚统一冰白与淡紫玻璃层；横向画布 700 → 760，纵向 padding/行高/高度模型不变。
- `docs/adr/0004-plugin-sdk-stability.md`：`pluginkit/card.go` 稳定导出登记 `PosterGlassWidth`；`stabilityIndex` 同步。
- 实现：B 站 `rconsole/card.html`、抖音 `douyin_card.html` 与 deer/logier/rconsole/speech/yenai 帮助卡、memes 土块表情卡、miao.profile 原生卡片/帮助卡全部迁移到 760 px 水晶玻璃；渲染宽度统一 `pluginkit.PosterGlassWidth`；缓存键 B 站 `rconsole:card:v20`、抖音 `rconsole:douyin:card:v12`；封面仍为顶部独立横带。
- 测试：更新 `rconsole`、`deer`、`logier`、`memes`、`miao/profile`、`speech`、`yenai`、`internal/app` 与 `pkg/plugin/pluginkit` 的宽度/样式/缓存键断言；真实 Chromium 样卡见 `verification-logs/crystal-glass-760-20261216/`。

### 2026-12-16 新增 `plugins/p520` 年度 520 限定卡池（TRSS-Yunzai `example/520卡池.js` 窄切片）

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补遗：新增第 11 个扩展插件 `p520`（`PluginID="p520"`、`Version="1.0.0"`、`Priority=49`、能力 `{messages}`），按上海固定 UTC+8 每年 5 月 20 日开放，保留上游 14 项抽取结果与原始权重（总权重 101），`520卡池` / `咱俩试试？` 兼容裸口令与 `#`/`/` 前缀，概率由同一抽取池实时按权重/总权重计算（剔除上游公告中不在池内的“？？？”3% 幽灵项），`NewWithOptions(Options{Now, Rand})` 支持注入时钟/确定性随机源，纯文本、零存储/渲染/网络/模板。
- 实现：`Otonashi/plugins/p520/plugin.go`（权重池、年度窗口、加权映射、规则与 `enabled` Schema）；`Otonashi/cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 挂载 `p520.New()`；`Otonashi/plugins/logier/help.go` 的“群聊游艺”组新增“520卡池 / 咱俩试试？”一行；`docs/README-Otonashi.md` 同步。
- 测试：`Otonashi/plugins/p520/plugin_test.go`（权重合计 101/概率表/窗口边界/加权边界映射/规则匹配/关闭与高优先级让行）；`plugins/logier` 帮助目录与封面覆盖断言（7 行 797 px、主目录 11 行 1027 px）；`cmd/Otonashi/{extensions_test,main_test}.go` 与 `internal/app/extensions_e2e_test.go` 扩展到 11 插件。

### 2026-12-15 `minigames` 找色差 256 块上限、抗压缩色差、裸数字 `Accept` 作答与超时通知修复

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补遗：找色差扩展 `2×2..16×16（256 块）`，高格数 `side>=9` 闲置 60 秒；平滑色差曲线（下限 12）与 G 通道必偏多通道抗 JPEG 算法；不透明深灰 `.color-stage` 托盘（26 px 占位）与更新卡高 `2×2 500 px / 5×5 654 px / 8×8 708 px / 16×16 888 px`；活跃局内裸数字 `Accept` 快速路由 + 有界 `activeSC` 内存提示（零日常查库、不占规则优先级/冷却）；渲染后再落盘 Deadline；超时通知独立 `scNotifyTimeout=10s` 预算与发图失败纯文本必达兜底（含 `sendTableTaskCard`）。
- 实现：`Otonashi/plugins/minigames/{seecolor,plugin,card,tasks,store}.go`、`assets/{seecolor.html,card.css}`、`plugins/minigames/render_smoke_test.go`（新增 `seecolor-16x16-pale` 与可选压缩 JPEG 输出）；`docs/README-Otonashi.md` 同步。
- 测试：`plugins/minigames/{seecolor_test,tasks_test,card_test}.go`（256 块连续通关与计分、60 秒高格超时、色差多通道不变量、裸数字 Accept/@机器人 58/零 KV 读取/容量淘汰/Stop 清理、渲染 2 秒不侵蚀 Deadline、图片失败纯文本回退与双失败脱敏、grid-16 托盘转义）、`go-render/internal/renderer/browser_minigames_geometry_test.go`（模型扩展 2..16、`.color-stage` 几何/背景色不溢出 `.glass`）。
- 证据（本机、不入库）：`[workspace]/verification-logs/seecolor-256-difficulty-20261215/`（11 张真实 Chrome 样卡含 `seecolor-16x16-pale.png` 与压缩 JPEG、几何 JSON、压缩日志、CardRenders、contract-replay、四模块 Full 与 `FINAL-REPORT.md`）。

### 2026-12-15 `minigames` 群聊多人同桌 21 点、多类型定时器与 `#结束找色` 权限收紧

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补遗：`minigames` 21 点新增群聊同桌模式（`#多人21点`/`#开桌21点`/`#加入21点`/`#开始21点`/`#结束多人21点`，2–6 人全明牌同战庄家 Bot，共享 `#叫牌`/`#停牌` 与 `#21点战绩`，受 `blackjack_enabled`/`use_picture` 控制）；`minigames:timers` 新增可选 `Kind`（空串兼容旧 `seecolor`，新增 `bj_table`，按归一化 `Kind+Account+Scope` 匹配同群并行定时器，45 秒超时自动停牌推进/结算）；`#结束找色` 与 `#结束多人21点` 仅发起者或群主/管理员/核心主人可执行。
- 实现：`Otonashi/plugins/minigames/{store,tasks,seecolor,blackjack,plugin,card}.go` 与新增 `blackjack_table.go`、`assets/bj_table.html`、`assets/card.css`（牌桌固定高度模型、玩家行紧凑牌面胶囊换行、高亮/胜利行、`OTONASHI · 音无`/`21点多人桌 · 回复卡片 #查看原图` 页脚、零内联 style/外链、`CompressCardTo`/`StoreCardOrigin`/文本降级）；`plugins/minigames/plugin.go` 规则与 `help` 文本、`card.go` 帮助卡“21点”行、`plugins/logier/help.go` minigames 描述同步；`docs/README-Otonashi.md` 更新。
- 测试：`plugins/minigames/blackjack_table_test.go`（大厅 2–6/私聊/并发 CAS、单人与多人互斥路由、发牌天然/庄家天然/全员天然、叫牌/停牌/爆牌/五小龙/21 自动停牌/全爆无冗余抽牌/牌堆耗尽安全停牌、逐人战绩与中止隔离、结束权限与 `#结束找色` 权限、Kind 定时器共存/陈旧 Epoch/开关/损坏与发送失败脱敏、卡片高度/转义/压缩/原图/文本降级）、`render_smoke_test.go` 新增 3 张多人桌样卡、`internal/app/extensions_e2e_test.go` 多人桌端到端与热切换、`go-render/internal/renderer/browser_minigames_geometry_test.go` 真机几何断言。
- 证据（本机、不入库）：`[workspace]/verification-logs/minigames-multiplayer-bj-20261215/`（10 张真实 Chrome 样卡 + `ext-help-games.png`、`minigames-geometry.json`、压缩日志、`Verify-CardRenders`、`contract-replay`、四模块 Full 与 `FINAL-REPORT.md`）。

### 2026-12-15 Batch 2：`minigames` 并入 `#21点` 与 `#给我点颜色看看` 及玻璃卡片

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补遗：`minigames`（Priority 44）能力升级为 `{messages, render, storage}`，6 个 bool 开关（`enabled`/`use_picture`/`rps_enabled`/`memory_enabled`/`blackjack_enabled`/`seecolor_enabled`，默认 `true`）；`NewWithOptions(Options{Now, Location, BackgroundImageWithOrigin, Rand})` 经 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 注入共享 `deps.Illustration`，保留 `#猜拳`/`#练习记忆力` Session 兼容与 `now`/`continueGame(g game)` 结构；`#21点` 与 `#给我点颜色看看` 在 KVStore 上 CAS+TTL，唯一受控任务 `minigames.timers` 处理找色差 45 秒闲置超时（索引 `minigames:timers` 上限 128、`Epoch` 校验、损坏清理）；`#游艺帮助` 更新 `minigames` 文案保持 6 行 `745 px`。
- 实现：`Otonashi/plugins/minigames/{plugin,config,store,tasks,card,blackjack,seecolor}.go` + `assets/{card.css,help.html,blackjack.html,seecolor.html,sc_board.html}`（52 张四花色 21 点、智能 A 计点、黑杰克/五小龙、战绩与连胜；2×2→8×8 渐进色差、纯 CSS 网格类 + uint8 `GridCSS()`、群聊接力/私聊隔离、色榜上限 512 与个人最佳；四张玻璃卡 760 px/DPR 2 与全链路文本降级/`#查看原图` 回执）；`plugins/logier/help.go` 更新 `minigames` 行文案；`cmd/Otonashi/main.go` 增加 `minigamesCardBackground` 接线；`docs/README-Otonashi.md` 同步能力清单与 `minigames` 章节。
- 测试：`plugins/minigames/{blackjack_test,seecolor_test,tasks_test,card_test,render_smoke_test}.go`、`cmd/Otonashi/{extensions_test,main_test}.go`、`internal/app/extensions_e2e_test.go`（6 开关热切换、`use_picture` 真假图片/文本回退、`#查看原图`、帮助目录移除）；`go-render/internal/renderer/browser_minigames_geometry_test.go` 真机 Chromium 7 类样卡几何断言。
- 证据（本机、不入库）：`[workspace]/verification-logs/minigames-arcade-20261215/`（7 张真实 Chrome 样卡、`minigames-geometry.json`、压缩日志、CardRenders/contract-replay/Full 门禁日志与 `FINAL-REPORT.md`）。

### 2026-12-15 Batch 1：`rhythmsign` 与 `bakery` 清亮冰晶玻璃卡片升级

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补遗：`rhythmsign`（Priority 45）与 `bakery`（Priority 48）能力升级为 `{messages, render, storage}`（`rhythmsign` 的 `storage` 仅用于 `#查看原图` 回执），新增控制面 `use_picture`（默认 `true`、Title“图片卡片”）；保留零参 `New()` 离线渐变卡并新增 `NewWithOptions(Options)` 经 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 注入共享 `deps.Illustration`；`bakery` 保留 `#买面包`/`#啃面包` 纯文本快回与 `board map[int64]int` 兼容，昵称快照随 `inventory.Name` 记录。
- 实现：`Otonashi/plugins/rhythmsign/{plugin,config,card}.go` + `assets/{card.css,sign.html}`（760 px/DPR 2 固定 520 px 签卡：分数/评级/`lv0`–`lv10` 纯 CSS 进度条/宜忌/尾注/日期胶囊，`rhythmsign.origin` 原图回执与全链路纯文本降级）；`Otonashi/plugins/bakery/{plugin,config,card}.go` + `assets/{card.css,help.html,record.html,board.html}`（帮助 468 px 4 行、记录 408 px 三统计+冷却提示、排行最多 10 名+本人行并只读取展示行昵称快照、空榜 340 px，`bakery.origin` 原图回执与纯文本降级）；`cmd/Otonashi/main.go` 增加 `rhythmsignCardBackground`/`bakeryCardBackground` 接线；`docs/README-Otonashi.md` 同步能力清单与两插件章节。
- 测试：`Otonashi/plugins/rhythmsign/card_test.go`、`Otonashi/plugins/bakery/card_test.go`、两包 `render_smoke_test.go`、`cmd/Otonashi/{extensions_test,main_test}.go`、`internal/app/extensions_e2e_test.go`（无渲染器回退路径 + 控制面按群热切换 `use_picture` 真图片段/`#查看原图`/纯文本回退）；`go-render/internal/renderer/browser_batch1_geometry_test.go` 真机 Chromium 7 张样卡几何断言。
- 证据（本机、不入库）：`[workspace]/verification-logs/rhythmsign-bakery-cards-20261215/`（7 张真实 Chrome 样卡、`batch1-geometry.json`、压缩日志、CardRenders/contract-replay/Full 门禁日志与 `FINAL-REPORT.md`）。

### 2026-12-15 群聊派对插件 `plugins/party`（大话骰、你说我猜、一站到底、故事接龙）

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补遗：新增第 10 个扩展插件 `party`（`PluginID="party"`、`Version="1.0.0"`、`Priority=49`、能力 `{messages, render, storage}`），`party.New()` 零依赖离线装配、`party.NewWithOptions(Options)` 在 `cmd/Otonashi/main.go` 的 `extensionPluginsWith(deps)` 中注入共享 `deps.Illustration`（不修改 `ExtraPluginDeps`、不进入内置集）；单包四玩法离线运行，控制面 6 个 bool 开关（`enabled`/`use_picture`/`dice_enabled`/`guess_enabled`/`trivia_enabled`/`story_enabled`，全部默认 `true`）；对局状态按 `account:group` 存 KVStore（`updateGame` 泛型 CAS + TTL 回收），唯一后台任务 `party.timers`（每 5s、单轮 4s 预算、最多 16 条、索引 `party:timers` ≤128、`Epoch` 防陈旧）；私聊 `#看骰子`/`#看题目` 兜底；760 px/DPR 2 清亮冰晶毛玻璃卡、`CompressCardTo` ≤256 KiB、`StoreCardOrigin`/`#查看原图` 回执与全链路文本降级。
- 实现：`Otonashi/plugins/party/{plugin,config,store,data,dice,guess,trivia,story,tasks,card}.go` + `assets/{card.css,help.html,dice.html,score.html,story.html}`（内置 206 词你说我猜、118 题一站到底、66 关键词 + 12 开篇故事接龙，全部自编健康离线内容）；`cmd/Otonashi/main.go` 增加 `partyCardBackground` 并挂载第 10 个扩展插件；`plugins/logier/help.go` 在“群聊游艺”组追加 `party` 行并更新主菜单“游艺”描述（`#游艺帮助` 6 行 `745 px`，`#音无帮助` 保持 11 行 `1027 px`）；`docs/README-Otonashi.md` 同步能力清单与 `party` 章节。
- 测试：`plugins/party/*_test.go`（词库结构/健康/去重、大话骰飞斋点序与开蛊边界、你说我猜私聊发词/换词/计分/90s 超时、一站到底 20s 淘汰/并列站神、故事接龙 4–160 rune/2 轮/12 段/合集卡、CAS 并发加入、定时器批次/陈旧 Epoch/开关/脱敏日志、卡片高度/转义/回执/降级/256 KiB 压缩）；`render_smoke_test.go` + `go-render/internal/renderer/browser_party_geometry_test.go` 真机 Chromium 7 类样卡几何与像素高度断言；`cmd/Otonashi/{extensions_test,main_test}.go`、`plugins/logier/{help_test,help_internal_test,help_covers_internal_test,help_render_smoke_test}.go`、`internal/app/extensions_e2e_test.go` 同步 10 扩展与分玩法/`use_picture` 热开关覆盖。
- 证据（本机、不入库）：`[workspace]/verification-logs/party-plugin-20261215/`（7 张真实 Chrome 样卡 PNG、`party-geometry.json`、压缩复核、CardRenders/contract-replay/四模块 Full 日志与 `FINAL-REPORT.md`）。

### 2026-12-15 anime 毛玻璃番剧清单卡片（方案 A）

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5：`anime` 能力扩展为 `messages`、`render`、`storage`（`render` 渲染 760 px 番剧清单卡、`storage` 持久化 `#查看原图` 回执；显式 `allowed_capabilities` 须同时含两项）；保留零参 `anime.New()` 并新增 `anime.NewWithOptions(Options)`，`cmd/Otonashi/main.go` 经 `ExtraPluginsWithDeps` 的既有 `deps.Illustration` 注入 `BackgroundImageWithOrigin`（不修改 `ExtraPluginDeps`）；只消费固定单次 `https://api.bgm.tv/calendar` JSON、不下载缩略图；30 分钟正缓存/30 秒失败负缓存只缓存结构化 `calendarData`，不缓存 HTML/背景图，使 `use_picture` 热开关与随机插画即时生效；渲染/压缩/存储失败自动回退纯文本。
- 实现与测试：`Otonashi/plugins/anime/{plugin.go,client.go,card.go,assets/calendar.html,assets/card.css}` 完成结构化模型（`calendarEntry`/`calendarData`、`formatText`）、`use_picture` Schema、760 px / DPR 2 / `document_stable` + `#ready` + `CaptureSelector: .card` 清亮冰晶玻璃清单卡（固定 56 px 行高、0 部空态 114 px、18 部封顶、无内联 style/外链、`validDataURI` 白名单）、`anime.origin` 原图回执与全链路纯文本降级；`cmd/Otonashi/main.go` 改为在 `ExtraPluginsWithDeps` 一次性挂载 9 个扩展插件（避免 `anime` 重复注册）；`plugins/anime/{card_test.go,plugin_test.go,client_test.go,render_smoke_test.go}`、`cmd/Otonashi/extensions_test.go`、`internal/app/extensions_e2e_test.go` 全量离线覆盖（含本地 CONNECT 代理、卡片热开关/回执/降级、app 控制面 `use_picture:false` 文本回复）；go-render 新增 `internal/renderer/browser_anime_geometry_test.go` 真机几何与像素高度断言。
- 实测证据（本机、不入库）：`[workspace]/verification-logs/anime-card-20261215/`，含 `cards/{hero-10,pale-10,nohero-10,hero-18,hero-1,hero-0}.png` 真实 Chrome 截图、`logs/anime-geometry.json`（DOM `.card` 高度 840/840/840/1336/282/340 与 2× PNG 像素高度逐像素一致）、`logs/compress-evidence.log`（hero-18 6.88 MB PNG 压缩为 257,085 B JPEG ≤256 KiB）、门禁日志与 `FINAL-REPORT.md`。

### 2026-12-15 anime 出站代理兼容修复与外层收尾清理

- `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补记：`plugins/anime` 仅请求编译期固定单端点 `https://api.bgm.tv/calendar` 且保留 `pluginkit.RedirectPolicy(0)`，改用 `http.ProxyFromEnvironment` 兼容本机代理与 TUN/Fake-IP，并补齐 8s/5s/6s 出站超时预算与受控脱敏失败日志（`plugin=anime`、`stage=fetch`、`err_kind`、`status`）；`docs/README-Otonashi.md` 第 79 行同步更新。
- 代码与测试：`Otonashi/plugins/anime/{client.go,plugin.go,plugin_test.go}` 移除误杀本地代理的 `DialContext` 直连/环回拦截与 `reserved` 过滤，保留 `RedirectPolicy(0)`、2 MiB 上限、失败负缓存 30s、singleflight 与单日正缓存；新增本地 `httptest` CONNECT 隧道代理 + 自签 TLS 上游的离线端到端测试与失败分类/日志脱敏断言。
- 实机诊断（本地证据、不入库）：`[workspace]/verification-logs/anime-proxy-fix-20261215/01-live-probe.log` 记录了 DNS（`108.160.163.116` / `2a03:2880:f131:83:face:b00c:0:25de`）、直连 3s/10s 均在 TCP 建连超时、经本机 `127.0.0.1:7897` 代理 1.81s 返回 200/`application/json; charset=utf-8`/86,425 B 且 JSON 结构兼容、以及 `start-otonashi.ps1` 的 `Start-Process` 子进程继承代理环境变量的核查结果。外层工作区 `AGENTS.md` §3 表格格式修复与已完结历史 `prompt-*.md` 清理记录见同目录 `CLEANUP.md` 与 `FINAL-REPORT.md`。

### 2026-12-15 Yunzai 首批移植整改、聚合帮助目录重构与全量门禁

- `docs/adr/0004-plugin-sdk-stability.md` 补遗：`pluginkit.{CommandText,ReplyText}` 导出登记为 `experimental` 并写明 nil 安全契约（`CommandText(nil)` 返回空串、`ReplyText(nil Context)` 返回 `pluginkit: nil context` 错误）；`docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md` §5 补记 9 个内置扩展插件经 `cmd/Otonashi/main.go` 的 `extensionPlugins()` / `ExtraPlugins` 装配与 `allowed_capabilities` 逐插件清单、优先级带 `40–49`、`logier/help` 动态聚合作用域 `#游艺帮助`/`#工具帮助`（仅组内存在活跃扩展时展示，主菜单 9 行 `923 px` → 11 行 `1027 px` < 1500 px）及 `reminder` 分键 + 租约先于删除的可靠性约定；`docs/adr/0018-illustration-remote-batch-and-help-png-cache.md` 补记帮助动态作用域沿用同一模板与缓存键。
- 代码与文档：移除 `plugins/echo`、`plugins/atlas`、`plugins/recruit` 与 `cmd/Otonashi/catalogues*.go`；保留 `gomoku`/`texttools`/`reminder`/`idiom`/`minigames`/`rhythmsign`/`anime`/`notecard`/`bakery` 9 个扩展插件（全部 `ConfigSchema` + `enabled` 分层开关 + `Priority 40–49` + `ClaimsHigherPriority`），重构 `plugins/reminder`（`item:<account>:<group>:<user>` + `pending:index` + 30 秒 CAS 租约 + 失败 `NextRetry` 补发与单条隔离）、`plugins/bakery`（`bag:` 独立键 + `board:` 有界同步）、`plugins/minigames`（去 `#打我` 并修复记忆练习直猜结算）、`plugins/gomoku`/`plugins/notecard`（DPR 2 + `document_stable` + `#ready`，真实 Chromium 校准高度与折行模型）、`plugins/anime`（直连 `api.bgm.tv` 边界说明）、`plugins/idiom`（32 道自编题）、`plugins/rhythmsign`（可注入时钟）；`docs/README-Otonashi.md` 同步能力清单与 9 插件 + 聚合帮助目录章节。
- 验证证据（本机、不入库）：`[workspace]/verification-logs/yunzai-rectify-20261215/`，含逐项门禁日志、真实 Chromium 渲染截图与几何测量、`YUNZAI_MIGRATION-final.md` 归档与最终报告。

### 2026-12-15 可靠性治理第四批 / 收官批（P2-08 生命周期跨代隔离 + P3-01~P3-04 压测/工具/门禁/文档收口；2026-12-15 全面静态审查 P1 + P2 + P3 四批全量收官）

- `docs/adr/0007-open-loop-pacing-and-result-schema-v2.md` 补遗：`closed-loop` 与 `burst` 共用 `session.push` 在 WebSocket `write` 前同一锁内预登记 `EventRecord` 与 `sentIndex`/`sentAt`（`preRecordPush`），写失败且未收到回复时精确回滚（`rollbackPush`），`pushWithRecovery` 重试同一 `spec` 不产生重复样本；Schema v2 口径不变。
- `docs/adr/0025-builtin-web-control-plane.md` 补遗：`stopControlServer` 向上传播 `server.Close()` 错误（并入 `Run` 的 `runErr` 与 `Close` 的 `closeErr`）；`App.Close()` 置 `controlClosed` 阻止并发/晚到 `startControlServer` 发布监听；冲突弹窗去术语化不暴露 `revision`/`layers`。`docs/adr/0028-startup-argument-quoting-and-memes-availability-task.md` 补遗：`probeContext`/`waitHealthyContext` 立即响应取消、`memeWatch` 按代监督不重叠、`stop(ctx)` 返回超时错误并由 `plugin.Stop` 传播。
- `Otonashi/plugins/rconsole/{plugin,douyin,miyoushe,xiaohongshu}.go` 与 `generation_test.go`：`rconsoleGeneration` 按代持有 context/五条队列/`WaitGroup`，`Start`/`Stop` 摘代与后台 `drainJobs`，三处预取经 `prefetchGeneration` 与摘代同锁门控；`Otonashi/plugins/memes/{server,plugin,server_cancel_test,server_retry_test}.go`：可取消探针/健康等待、单代 `memeWatch`、不吞 `Stop` 错误；`Otonashi/internal/app/{control,app,control_shutdown_test}.go`：控制面关闭错误传播、`controlClosed` 防晚到挂载与停机超时插件重载集成测试。
- `bench/internal/loadgen/{session,run,session_push_test}.go`：写前预登记与失败未回包回滚，闭环/突发快速回包（延迟客户端写确定性复现）与重连重试单记录测试；`bench/tools/sqlite-diag/{main,main_test}.go`：独占临时子目录与清理、捕获 `Close` 错误、`dirLabel` 边界安全、参数校验与 `os.Exit(1)`。
- `scripts/hooks/pre-commit`：`--diff-filter=ACMR` 与 `-c core.quotePath=false` 覆盖重命名和含空格/中文路径；`scripts/Verify-All.ps1`：`Get-RepoVerifyState` 结束态复核（HEAD 漂移、clean→dirty、无法确认均 FAIL）与 `scripts/Install-GitHooks.ps1` 日志目录提示；`Otonashi/internal/control/ui/assets/app-modals.js` 与 `ui_test.go` 弹窗文案自然化。
- `AGENTS.md` 与 `docs/plugin-development.md` 定点消歧：配置分层 `defaults`/`user`/`groups`、只读/审查授权边界、清理授权前提、移除已移出的 `docs/next-agent-prompt.md` 表项，并同步 `rconsole` 代际隔离约定；外层工作区 `AGENTS.md` §3 同步授权边界注脚（不入 Git）。
- 测试与外部实测：`Otonashi` 受影响包 `-race`、`bench` 全模块 `-race`、`bench/tools/sqlite-diag` `-race`；外部合成 Git 仓 `pre-commit` 20 项场景（`R100`/`R084` 重命名、空格/中文路径、部分暂存正反例、非 Go 空白、无 `gofmt` 回退）与 `Verify-All.ps1` 三场景（clean PASS、变 dirty FAIL、HEAD 漂移 FAIL）；Clean HEAD 四模块 `vet`/`CGO_ENABLED=0 build`、`Verify-CardRenders` 54 卡、`Verify-All -Level Full -Parallelism 1`、`contract-replay` 52 例。
- 文档：`docs/README-Otonashi.md`（rconsole/memes 生命周期、控制面关闭、loadgen/sqlite-diag、pre-commit/Verify-All 与配置分层文案）；证据目录（本机、不入库）：`verification-logs/reliability-batch4-20261215/`（含外部合成仓证据、清理与上线探活记录）。

### 2026-12-15 可靠性治理第三批（`plugins/speech` 统计覆盖口径、缓存一致性、存储异常显性化与成就 CAS）

- `docs/adr/0030-speech-statistics-plugin.md` §4/§5/§6/§8 第三批补遗：`statsCache` 256 条带 FNV-1a epoch 冷读防倒灌（提交/删键/`clear()` 推进条带，冷读仅在 epoch 未变且键未缓存时回填）；`clearGroup` 开始、删除阶段结束（含中途失败退出）各 `dropGlobalSummary` 一次；`#水群全局统计` 的 `HasError`/`BudgetExpired`/`CapReached` 任一为真均 `Truncated=true` 且不缓存 30s，`idx:`/`g:` 严格读取与非 `ErrKeyNotFound` 的 `u:` 读取失败/坏 JSON 标 `HasError`，纯文本降级仅在头部输出全局 `说明：`；单群扫描上限对齐 `groupMemberLimit = 5000`（`boardScanMax` 可注入），>4096 成员大群不回写 LRU；`#水群查询` 200 群（`reportGroupMax`）与 1000 群索引满限提示；清群提示与 5000 索引上限对齐；成就评估移入 `mutateProfileFrom` CAS 回调，每次重试重置 `newlyUnlocked` 并仅在真实写入且本次新解锁时通知。
- `Otonashi/plugins/speech/{store,commands,settings,achievements}.go`：`loadAccountIndex`/严格 `loadGroupMembers`、`accountGlobalSummary.{HasError,BudgetExpired,CapReached}`、`groupUsersScan`/`userGroupsScan`、`loadGroupUsers`/`loadUserAcrossGroups`、`groupScanNotice`/`userScanNotice`、`handleGlobalStats`/`handleQuery`/`handleRank`/`handleGroupStats` 覆盖与异常提示、`handleClear`/`confirmClear` 5,000 人上限文案、`statsCache` 条带 epoch 与 `IfFresh`/`Committed` 系列、`clearGroup` 双失效、`evaluateAchievements` 回调内重算与真实新解锁通知。
- 测试：`Otonashi/plugins/speech/reliability_batch3_test.go`（`idx:`/`g:`/`u:` 失败与损坏不缓存、6 群纯文本前 5 裁剪仍保留头部说明、超时副标题、4001/4097/5000 人与注入扫描上限夹具、跨群 200 群截断/读失败/1000 群满限、清群 5,000 文案、缓存慢读与 `record`/`clearGroup` 竞态不倒退不复活、清群中途并发汇总缓存被二次失效、成就 CAS 重试进度不丢失与并发解锁恰好 1 次通知、真实 SQLite 并发记录/清群/成就竞态）；既有 `plugins/speech` 全部测试保持通过。
- 文档：`docs/README-Otonashi.md`（`plugins/speech` 小节补充 5000 扫描对齐、覆盖范围/异常提示、缓存条带防护与成就 CAS 语义）；证据目录（本机、不入库）：`verification-logs/reliability-batch3-20261215/`。

### 2026-12-15 可靠性治理第二批（控制面配置并发与乐观锁 + TriggerStats 与反向路由计数修复）

- `docs/adr/0025-builtin-web-control-plane.md` §3 第二批补遗：`LayersWithRevision` 同快照读取、`UpdateLayers` 传入当前快照版本、`group_patches` 增量补丁（与 `groups` 互斥、`null`/`{}` 保留密文与不透明键并清理空 selector）、`expected_revision` → `409 revision_conflict` 乐观锁与前端 `confirmDialog`「加载最新版本 / 保留草稿」交互；同时更新后果中的分群保存语义。
- `docs/adr/0014-plugin-trigger-stats-and-persistence.md` §5 第二批补遗：冷读撞上 `flushing` 保留 KV 基线三分支（已缓存用实时视图、`persistEpoch` 变化时合并但不缓存、未变时缓存基线），以及 `incrementLocked`/`flushLeftovers`/`mergePendingLocked` 的 `pending ∪ flushing <= maxPending` 与单桶 `<= maxEntries` 联合守卫。
- `docs/adr/0012-reverse-websocket-forward-and-poke.md` §1 补遗：`accountRouter` 按「仅首次从 `r.clients` 实际移出」归档 `ConnectTotal`/`DisconnectTotal`/`MalformedEventsTotal`，`Stats()` 合并归档与活跃客户端且 `Connected` 只计活跃连接。
- `Otonashi/internal/pluginconfig/config.go`：`(*Snapshot).Revision`、`(*Registry).LayersWithRevision`；`Otonashi/internal/control/{types,settings,api}.go`、`Otonashi/internal/app/control.go`：新 `SettingsService` 签名、`group_patches`/`expected_revision`、`revisionConflictError`→409 与同快照 GET；`Otonashi/internal/control/ui/assets/app-modals.js`：分群/全局保存携带 `expected_revision`、分群仅发 `group_patches`、冲突时 `confirmDialog` 引导刷新或保留草稿。
- `Otonashi/internal/plugin/trigger_stats.go`：`dirtyBucketCountLocked`、`incrementLocked`/`flushLeftovers`/`mergePendingLocked` 联合有界守卫与 `bucketCounts` 冷读三分支；`Otonashi/internal/app/account_router.go`：`archived` 归档字段、`removeClientLocked` 一次性归档与 `Stats()` 合并。
- 测试：`internal/pluginconfig/config_test.go`（同快照并发）、`internal/control/{settings_test,config_patch_test}.go`（`group_patches`、`null`/空对象保密文、互斥/非法 selector、`TestPluginConfigPutConcurrentGroupPatchesKeepBothSelectors` 语义的并发补丁、`TestPluginConfigPutExpectedRevisionConflict`、`TestPluginConfigGetReadsLayersAndRevisionFromSameSnapshot`）、`internal/app/{control_save_test,reverse_ws_test}.go`（真实 YAML 端到端与反向 WS 多轮断连归档）、`internal/control/ui/ui_test.go`（前端冲突与补丁静态契约）、`internal/plugin/trigger_stats_test.go`（冷读两路径与回滚联合有界）。
- 文档：`docs/README-Otonashi.md`（控制面配置写入边界、触发统计与 OneBot 反向连接统计）；证据目录（本机、不入库）：`verification-logs/reliability-batch2-20261215/`。

### 2026-12-15 可靠性治理第一批（Miao UID 修复 + 椰奶持久化/提示修复 + go-render 网页池取消与关闭修复）

- `docs/adr/0013-webpage-inspection-and-ssrf-isolation.md` §3.3（新增）：`pageCtx` 取消关联、直接调用 `Inspect` 超时兜底、worker 服务停机取消转接、`WebpageService.CloseContext(ctx)` 有界关闭、`webpageBrowser.Close()` 基于 `b.ctx` 的零错误优雅关闭与进程退出语义。
- `docs/adr/0016-miao-plugin-compatibility-rendering.md` §1 第 3 条（2026-12-15 补充）：多 UID 删除保序不漂移、`#uid<n>`/`#删除uid<n>` CAS 按锁定目标 UID 重定位与目标变更提示、损坏绑定记录 `errCorruptBinding` 不静默覆盖与只读兼容旧裸 UID。
- `docs/adr/0026-yenai-plugin-group.md` §3（2026-12-15 补充）：白名单/申请台账写路径四态分类与损坏拒覆（`errAllowRecordCorrupt`/`errRequestLedgerCorrupt`）、申请通知三态如实回执（`ledgerStored`/`ledgerWriteFailed`/`ledgerUnavailable`）。
- `Otonashi/plugins/miao/profile/{binding,binding_test,uidlist_test}.go`：`profileBinding.delete`/`indexOf`、`parseProfileBinding` 返回错误、`mutateBindingUIDAtIndex`、`handleUID`/`handleUIDDelete` 重定位与 `errBindingTargetChanged` 提示；新增三 UID 删前置保序、删当前归零、并发陈旧下标（删目标消失/重排、切换重排）与损坏记录逐字节不覆盖测试。
- `Otonashi/plugins/yenai/{store,events,store_corrupt_test}.go`：`decodeStoredRecord`、`updateAllow`/`appendRequest` 损坏拒覆、`sanitizedLedgerErr` 透传、`requestLedgerStatus` 与 `requestLedgerNotice`；新增损坏拒覆/脱敏日志/合法空集合追加/三态通知测试。
- `go-render/internal/renderer/{webpage,webpage_service_test,webpage_smoke_test}.go`、`go-render/cmd/renderer/main.go`：`Inspect` 取消转发与超时兜底、`worker` 服务取消转接、`CloseContext`、`webpageBrowser.Close` 边界修复、`main` 共用 `shutdownCtx`；新增离线单测与 `RENDER_SMOKE_CHROMIUM` 实机 Chrome 烟测（`TestWebpageBrowserAndServiceCleanShutdownSmoke`、`TestWebpageTimeoutReleasesWorkerSmoke`）。
- 文档：`docs/README-Otonashi.md`（`miao.profile` 与 `plugins/yenai` 小节）、`docs/README-go-render.md`（并发/排队/超时语义与网页池取消/有界关闭）。
- 证据目录（本机、不入库）：`verification-logs/reliability-batch1-20261215/`（本轮格式/静态/`-race`/实机 Chrome 网页池烟测、Clean HEAD 全量门禁与上线只读探活日志）。

### 2026-12-15 椰奶撤回通知升级（群名 + 头像 + 管理撤回语义 + 发信人快照 + 好友去重）

- `docs/adr/0026-yenai-plugin-group.md` §3 增补撤回通知升级契约：暂存结构 `{sender_name, segments}` 与旧数组兼容、≤32 runes 清洗、超 64 KiB 丢快照保正文；群名经 `sdk.GroupInfoQuerier` 查询 + 256 项纯内存缓存（6h/60s、1.5s 超时、`Stop()` 清空、零额外 KV 写、失败回落群号）；`AssistantOptions.RecallAvatar` 与 `recall_avatar`（默认 `true`）解耦注入，组合根复用 `pluginkit` 1.5s 超时 + 24h 缓存，发送 `[图片, 文本]` 失败立刻回落纯文本；群撤回区分 `【椰奶】群聊撤回` / `【椰奶】群聊管理撤回`（`撤回管理：` + `被撤回人：`），群聊行 `群聊：<群名>（<群号>）`，好友撤回去掉重复撤回人行只保留 `好友：<identity>`。
- `Otonashi/plugins/yenai/{config,help_hero,plugin,store,events}.go`、`Otonashi/cmd/Otonashi/main.go`：实现上述行为与 `yenaiRecallAvatar`/`decodeRecallAvatarDataURI` 组合根接线。
- `Otonashi/plugins/yenai/{yenai_test,recall_polish_test}.go`、`Otonashi/cmd/Otonashi/main_test.go`、`Otonashi/internal/app/yenai_sqlite_e2e_test.go`：单测覆盖双格式解码/清洗、群名缓存与负缓存/超时、发信人快照兜底、头像开关/多主人复用/强降级/非法载荷，以及真实 SQLite + 假 OneBot WS 的暂存到 `[ImageJPEG, Text]` + 合并转发的端到端回归。
- `Otonashi/internal/contractreplay/testdata/b1-plugin-manifest.json`：更新 5 条既有撤回通知文案，新增 `b1/yenai/notice/group-recall-admin-title` 与 `b1/yenai/notice/friend-recall-stashed-sender` 两例（`b1-plugin-manifest.json` 28 → 30，CLI 矩阵 50 → 52）；同步 `cmd/contract-replay/main_test.go`、`internal/contractreplay/replay_test.go`、`docs/README-Otonashi.md`、`docs/contract-replay-m0.md`。
- 证据：`verification-logs/yenai-recall-polish-20261215/`（单测/竞态/四模块 Full/契约回放日志与重启只读探活记录）。

### 2026-12-14 `@成员` 前导空白热修（调度层与 memes）

- 根因：QQ 客户端点 `@成员` 会插入半角空格，消息段为 `[at, text(" 抱")]`；`memes` 的关键词 Trie 与调度层 `matchesPattern` 都直接拿未 trim 的文本去匹配，导致 `@某人 抱`、`@某人 #签到` 这类常见输入静默不响应。
- `Otonashi/internal/plugin/manager.go`（`matchesPattern`）与 `command_arbiter.go`（`claimsOrdered`）统一改为匹配 `strings.TrimSpace(text)`，原始 `evt.Message` 不被改写；纯空白消息 trim 后为空，仍不会误命中 `^#…`/`^.+`。
- `Otonashi/plugins/memes/plugin.go`：`memeMessageText` 返回 trim 后的文本；参数拆分改用 `strings.Fields`（避免 `5000兆 @目标 我去 洛天依` 切出空串）；`memeFirstAt` 改为带 `selfID` 并优先返回非机器人的 `@`，`qq` 兼容 string/int/int64/float64/json.Number 且忽略 `all`。
- `Otonashi/plugins/logier/message_text.go` 与 `plugins/miao/profile/plugin.go`（`profileEventText`）同步 trim，保持 handler 内二次解析与调度层口径一致。
- 测试：`plugins/memes/whitespace_test.go`、`internal/plugin/whitespace_test.go`、`plugins/yenai/tools_test.go`（`@777 #取头像`）、`internal/app/yenai_origin_e2e_test.go`（补帮助卡 `#查看原图` 一步）；同时把 `logier` 的 suangua/tarot/customapi/help 断言里“前导或尾随空白必不命中”的旧期望改为“空白会被规范化后命中/仍不命中真正 near miss”。
- 证据：`verification-logs/at-whitespace-fix-20261214/`（门禁与重启日志）。

### 2026-12-14 椰奶阶段三：原图回执、实用工具与通知细分

- `docs/adr/0026-yenai-plugin-group.md` 新增 §4bis：`#查看原图` 回执闭环（`BackgroundImage.Original`/`OriginalMIME`、`StoreCardOrigin`、无图空回执）、同优先级 4900 禁用 `p.claim` 的薄包装、三项工具的安全边界、通知细分与“Bot 自身/好友事件私聊主人”的路由修复；§6 帮助卡改为五组十五行 / 1389 px。
- `Otonashi/plugins/yenai/help_hero.go`、`help_card.go`、`state.go`、`plugin.go`：`BackgroundImage` 扩展、`AssistantOptions.HTTPClient`、帮助/状态卡发送后写回执、`yenai.help.origin` / `yenai.state.origin` 不仲裁注册、`cardOriginCommand` 薄包装。
- `Otonashi/plugins/yenai/tools.go`（新建）：`#取直链`、`#取face`、`#看头像`/`#取头像`/`#看群头像`/`#取群头像`，含 URL 白名单式校验、face id 多类型解析、`@`/引用/ID 解析、640→100 回退与有界下载校验。
- `Otonashi/plugins/yenai/events.go`、`config.go`：`on_admin_change`/`on_friend_change`/`on_private_poke` 三个开关，`group_admin`/`friend_add`/好友戳一戳，Bot 自身与好友事件改走 `announceOwnerOrNotifyGroup`（禁发产生事件的群、逐一私聊主人、全失败脱敏告警返回 `sdk.Next`）。
- `Otonashi/cmd/Otonashi/main.go`：`yenaiCardBackground` 同时下发 `DataURI` 与归一化原图。
- 测试：`plugins/yenai/{origin_test,tools_test,notices_test}.go`、`internal/app/yenai_origin_e2e_test.go`（真实 plugin manager + 三个原图拥有者，引用状态卡/探针卡各命中一次），`help_test.go` 高度与行数同步为 5 组 15 行 1389 px。
- 证据：`verification-logs/yenai-phase3-tools-notices-20261214/`（帮助卡 700×1389 实图、门禁与重启日志）。

### 2026-12-14 椰奶状态卡通透玻璃与三项信息细节

- `docs/adr/0026-yenai-plugin-group.md` §4：状态卡 `视觉` 段改写为两套底态（`.stage.has-hero` 通透白玻璃 + `backdrop-filter`、无图雾蓝渐变）、通透化后的文字加深与 `text-shadow` 托底；新增 `Pro 版信息分层` 段（Windows 用 `进程常驻` 取代空 loadavg、`事件构成` 取代重复的 OneBot 断连、`formatCPUModel`）。
- `Otonashi/plugins/yenai/assets/state.html`：`class="stage{{if .HeroURI}} has-hero{{end}}"`；有图 `.veil` 降到 `.20/.10/.22`、`.card` `rgba(255,255,255,.58→.42→.32)` + `blur(10px) saturate(1.18)`、内层格与 `.core.c0` `.50`；无图 `.card` `.64/.52`、内格 `.60/.66`；文字加深到 `#14203d`/`#3c4c72`/`#344468`/`#36466b` 并加白晕；`.cell .s` 加 `text-wrap: pretty` 消除中文单字孤行。
- `Otonashi/plugins/yenai/state.go`：新增 `formatCPUModel`（去 `(R)`/`(TM)`/`(C)`、尾部 ` Processor`、压缩空白，再 36 runes 截断）；`data.Runtime` 第 5 格在 `LoadAvg` 为空时改 `进程常驻`（`ProcessRSSBytes`）；`data.Ops` 第 4 格改为 `事件构成：消息 X · 其他 Y`（顶部第 4 格 `断连 X · 连接 Y` 保持不变）。
- `Otonashi/plugins/yenai/state_test.go`：新增 `TestFormatCPUModel`、`TestStateWindowsRuntimeReplacesLoadAvg`、`TestStateHeroTogglesTheGlassClass`；其余既有断言（CPU 型号、负载、事件构成）保持通过。
- 证据：`verification-logs/yenai-state-polish-20261214/`（六张 Chromium 实图、内容高度实测、玻璃对比度测量、门禁日志）。

### 2026-12-14 椰奶 CAS 参数序修复与存储/HTTP 加固

- `docs/adr/0026-yenai-plugin-group.md` §3 新增“阶段一补遗”：`CompareAndSwap(ctx, key, expectedOld, newValue, ttl)` 参数序修复、`ErrKeyNotFound → old=nil`、`fakeStore` 对齐与编译期断言、真实 SQLite 端到端兜底、`appendRequest` 负 TTL 兜底，以及台账写入失败经 `sanitizedLedgerErr` 脱敏告警的契约。
- `Otonashi/plugins/yenai/{store,events}.go`：`updateAllow`/`appendRequest` 改为 `(old, encoded)` 并显式区分“键不存在”；重试预算 `storeCASAttempts = 32`；重复添加不再重写；台账失败记 `yenai request ledger write failed`（只含 plugin/stage/account）。
- `Otonashi/plugins/yenai/{yenai_test,store_cas_test}.go`、`Otonashi/internal/app/yenai_sqlite_e2e_test.go`：`fakeStore` 形参与语义纠正、`var _ sdk.KVStore` 断言、倒置参数必败、四步白名单往返、并发追加不丢条目与上限、TTL 兜底、日志零泄露、受控错误分类，以及真实 `storage.SQLite` + 假 OneBot WS 上的「许可/名单/移除/申请」端到端与重开库复核。
- `docs/adr/0004-plugin-sdk-stability.md`、`Otonashi/pkg/plugin/pluginkit/{httpclient,stability,redirect_policy_test}.go`：新增稳定导出 `RedirectPolicy(maxRedirects)`（跳数、scheme、userinfo、跨 host 去凭据并保留 Referer），`NewHTTPClient` 复用同一实现。
- `Otonashi/plugins/rconsole/bilibili.go`（专用池挂策略）、`plugins/memes/client.go`（生成器客户端 + `fetchImage` 拒绝 userinfo）、`plugins/miao/profile/public_provider.go`（未注入客户端时改用受控默认客户端），并各带重定向/凭据/回环兼容测试；不加域名白名单、不加回环拨号拦截。
- `Otonashi/plugins/logier/{welcome,cpmaker,jrys,marry,suangua}.go` 与 `Otonashi/plugins/deer/{friends,deer_friends,state}.go`：`SetNX` / `CompareAndSwap` 迁移（16 次有界重试，`rawOld` 区分“键不存在”与“存在但损坏”），配套 `cas_migration_test.go` 覆盖冲突重试与损坏记录不被覆盖；进程内锁仅作同进程降噪。
- `docs/README-Otonashi.md` 新增“存储并发原语与出站 HTTP 加固（2026-12-14）”小节；`AGENTS.md`（工作区根的开发规范）§5 增补 CAS 迁移与 `RedirectPolicy` 锚点。

### 2026-12-13 椰奶阶段一修复与状态卡 Pro（ADR 0026 §3/§4）

- `docs/adr/0026-yenai-plugin-group.md` §3 新增“阶段一修复”六条、§5 双重门禁改为“或 `IsMaster` 主人”；§4 整段改写为新的状态卡契约（入口正则、零 `internal/*` 注入面、共享宿主采集、视觉、几何与兜底）；`docs/adr/0004-plugin-sdk-stability.md` §1 事件模型补 `Event.Duration`。
- 阶段一（`Otonashi/plugins/yenai/{events,common,members,nsfw,nsfw_api,plugin,store}.go`）：负数 `message_id` 门槛由 `<= 0` 改为 `== 0`；好友撤回不再无效查群成员；投递全失败返回带脱敏 sentinel 的 `sdk.Next` 并记 `recall notification delivery failed`；`isOwner` 删除并改名 `isMaster`（只认 `IsMaster`），九条全局入口与 NSFW 门禁同步；`group_increase`/`group_decrease`/`group_ban` 统一用 `noticeSubjectID` 与事件 `Duration`，`ban + 0` 不再误判解禁；哔咔 `#椰奶bika看` 接受字母数字 ID、标题按精确 ID 优先、`#椰奶申请` 时间走 `p.location()`。
- `Otonashi/internal/event/event.go`、`internal/adapter/onebotv11/event.go`、`pkg/plugin/sdk/sdk.go`、`internal/plugin/manager.go`：`Event.Duration` 从 wire `duration` 字段一路传到 `sdk.Event`。
- 阶段二：宿主采集器从 `internal/control` 下沉到 `internal/observability`（`HostSnapshot`/`HostSampler`/`NewHostSampler`/`Prime`/`Snapshot`），`internal/control/host_compat.go` 用类型别名与 `Options.Host` 复用同一实例，`/api/host`、`/api/overview` 的 JSON 与单测不变；`internal/app/app.go` 在 `NewWith` 建一个采样器并同步 `Prime()`，新增插件无关的 `ExtraPluginDeps.Status`/`Host`，`internal/app` 无插件专用分支。
- `Otonashi/plugins/yenai/state.go`、`assets/state.html`（重写）：`NewStateWithOptions(StateOptions)` 注入 `RuntimeStatus`/`BackgroundImageWithOrigin`/`Now`/`Location`，规则 `(?i)^#(?:椰奶状态(?:\s*(pro))?|状态\s*(pro))\s*$` 覆盖标准/Pro 且不碰 `#状态`/`#统计`；760 px、DPR 2、`document_stable` + `#ready`、`OmitBackground`，动态比例只走 `lvN`/`cN`/`grid-N` 离散类名，标准与 Pro 各自有完整纯文本兜底。
- `Otonashi/cmd/Otonashi/main.go`：用 `NewStateWithOptions` 装配 `yenai.state`，把 `deps.Status()`/`deps.Host()` 脱敏映射为 `StateRuntimeStatus`，插画走共享 `logier.illustration`（`kind` 为 `yenai.assistant`）。
- 测试：`Otonashi/plugins/yenai/phase1_test.go`（新增）、`state_test.go`（新增）、`yenai_test.go`、`internal/observability/host_test.go`、`internal/app/extra_plugin_deps_test.go`。
- `Otonashi/internal/contractreplay/testdata/b1-plugin-manifest.json`：新增 `b1/yenai/notice/group-recall-negative-id`（SnowLuma 负数 ID 命中暂存并转发），`b1-plugin-manifest.json` 27 → 28，CLI 矩阵 49 → 50。
- `docs/README-Otonashi.md`、`docs/contract-replay-m0.md`、`AGENTS.md`（工作区根的开发规范）§5 同步。

### 2026-12-13 椰奶撤回收口：时区契约、引用分级与好友直发

- `docs/adr/0026-yenai-plugin-group.md` §2/§3/§6/后果：新增 `AssistantOptions.Location`（`nil` 保持 `time.Local`）消除撤回通知时间行的时区漂移；新增 `yenai.recall.quoted`（`^#?撤回$`，不仲裁薄包装，第一行排除主人，`quoted_recall` / `quoted_recall_member_bot` 两个开关默认开启，`GetMessage` 核验发送人与群作用域，撤回失败回固定提示且不建游离定时器）；好友撤回普通展示段改为私聊直发（`reply` 段洗成 `[引用消息] `），特殊段仍走合并转发；降级摘要 80 → 300 runes 并带 `[图片]`/`@` 等混排线索，纯媒体不再输出空 `文本：` 行。
- `Otonashi/plugins/yenai/plugin.go`、`recall_quoted.go`（新建）、`events.go`、`config.go`、`help_card.go`：`now()`/`location()`、分级规则与助手函数、`recallTime`/`nowUnix` 方法化、投递分发重构与摘要升级、两个配置字段、`Usage` 改为“引用消息发 #撤回 可分级撤回”。
- `Otonashi/internal/contractreplay/`：`ProfileYenai` 注入 `Now` + `Location: UTC`；`Setup.Messages` 只读 `get_msg` 桩（`MaxSetupMessages=16`，为空时保持 `Querier == nil`），`b1.yenai` 新增 8 例（撤回通知回落/覆写/好友直发/特殊段降级、普通成员撤机器人、普通成员撤他人静默、群管撤他人、跨群静默），`b1-plugin-manifest.json` 19 → 27，CLI 矩阵 41 → 49。
- `Otonashi/plugins/yenai/yenai_test.go`、`recall_quoted_test.go`（新建）、`help_test.go`：时区注入、规则注册与开关默认值、主人让路、10 条静默门禁、分级撤回、失败固定文案、删指令宽容、好友直发/副作用/特殊段/直发失败降级、300 runes 截断与占位符、日志零泄露。
- `Otonashi/cmd/contract-replay/main_test.go`、`docs/contract-replay-m0.md`、`docs/README-Otonashi.md`：矩阵计数 49、清单与 profile 说明、椰奶小节同步。

### 2026-12-13 通知返回值收口与椰奶契约回放 profile

- `Otonashi/plugins/yenai/common.go`、`Otonashi/plugins/yenai/events.go`：`announce` 改为返回 `(sent, err)`；notice / request 两条链路只在真正发出消息时返回 `sdk.Stop`，`notify_enabled` / `on_member_change` / `on_ban` / `on_request` 关闭、无有效目标或发送失败一律 `sdk.Next`（方案 A：错误仍吞掉、不新增日志面），消除 `yenai.notice` / `yenai.request` 的虚假触发计数。
- `Otonashi/plugins/yenai/yenai_test.go`：新增 `TestNotificationSkipsReturnNext`（6 条跳过路径）与 `TestRequestLedgerSkipsAnnouncementWhenDisabled`，并给既有正负路径补返回值断言。
- `docs/adr/0014-plugin-trigger-stats-and-persistence.md` §2（只增补、不改写原口径）与 `docs/adr/0026-yenai-plugin-group.md` §3：记录“只有真正发送才 `sdk.Stop`”的插件侧义务。
- `Otonashi/internal/contractreplay/`：新增封闭 profile `b1.yenai`（`system` + `yenai.NewAssistant()`，memory/wire，trace `n/a`）与 4 个用例（引用撤回·主人 / 普通成员、群撤回开关关闭、开关开启但无暂存），`b1-plugin-manifest.json` 15 → 19 例。
- 未落地：带回撤通知文本的契约用例。`recallTime` 用 `time.Local` 格式化事件时间，期望会随机器时区漂移；需要先有确定性时钟注入或 TZ 无关格式，属于 yenai 生产代码改动，本轮按“不改生产代码”停在清单。

### 2026-12-13 核心主人列表只读出口（ADR 0029）

- `docs/adr/0029-core-master-list-sdk-export.md`：新增 `Permissions.Masters`（本事件账号的核心主人，升序、去重、过滤非正、非 nil 空切片），每事件计算一次、`withPlugin` 按插件深拷贝；不给稳定 `Querier` 加方法、不把 `Policy` 透传进上下文；椰奶 `recall_forward_masters` 由“唯一来源”变为“可选覆写，留空回落核心主人”。
- `Otonashi/pkg/plugin/sdk/permissions.go`、`Otonashi/internal/plugin/permissions.go`、`Otonashi/internal/plugin/dispatch.go`：字段与文档、`sortedMasterIDs` 填充、按插件克隆切片。
- `Otonashi/plugins/yenai/events.go`、`Otonashi/plugins/yenai/config.go`：`recallRecipients` 覆写优先/留空回落（暂存与通知共用），schema 标题与描述改为“撤回转发主人（可选覆写）”。
- `Otonashi/internal/plugin/permissions_test.go`、`Otonashi/plugins/yenai/yenai_test.go`：升序/去重/空切片/多账号隔离/`SelfID<=0` 为空、两插件底层数组互不影响、覆写优先/回落核心/两者都空不发也不暂存/当前账号被过滤。
- `AGENTS.md`（工作区根的开发规范）§5 表格新增“核心主人列表 SDK 出口”一行；ADR 0004 §1、ADR 0026 §3 同步。

### 2026-12-13 椰奶手输撤回命令下线与撤回通知修复

- `docs/adr/0026-yenai-plugin-group.md` §2/§3/§6/后果：下线 `yenai.recall`（手输消息 ID 的撤回命令；上游只有引用式 `#撤回`、群号参数从未使用、`delete_msg` 无作用域校验、白名单群等于全群授权、零测试覆盖），不提供替代命令，引用式 `#撤回` 仍由 `builtin.system.recall` 唯一承担；撤回通知的“未准备通知”路径一律 `sdk.Next`，只有真正发送才 `sdk.Stop`（避免污染 `yenai.notice` 触发计数）；合并转发失败的降级文本增加最多 80 runes 的截断摘要（只发主人私聊、不入日志）；无有效收件人时不写暂存；群撤回操作者行改用群名片。
- `Otonashi/plugins/yenai/plugin.go`、`patterns.go`、`help_card.go`：删除规则、`handleRecall`、`recallPattern` 与帮助行，`Usage` 去掉撤回措辞；帮助卡四组十二行、高度 1189 px。
- `Otonashi/plugins/yenai/events.go`：`recallRecipients` / `recallRecipientIDs` 统一收件人解析，`recallTextSummary` 生成截断摘要，`handleRecallNotice` 返回值按“是否真正发送”区分。
- `Otonashi/plugins/yenai/yenai_test.go`、`help_test.go`：六个跳过路径返回 Next、无收件人不写 KV、摘要截断/无文本段/只发私聊/不写日志、操作者群名片、规则与帮助行确已下线、1189 px 几何。

### 2026-12-13 椰奶帮助卡接入共享插画源

- `docs/adr/0026-yenai-plugin-group.md` §1/§6/备选方案 3：`internal/app` 新增通用 `Options.ExtraPluginsWithDeps` 与 `ExtraPluginDeps`（提供共享 `logier.IllustrationProvider`，`DisableBuiltinPlugins` 下为 nil，无插件专用分支）；`cmd` 用该注入点装配 `yenai.NewAssistantWithOptions`；帮助卡 `.backdrop` 改为与 logier / rconsole 逐字相同的共享 160° 渐变 + `{{.BackgroundCSS}}`，删除椰奶专用不透明深靛底与两个自加径向光晕。
- `Otonashi/internal/app/app.go`、`cmd/Otonashi/main.go`：注入点与接线；`Otonashi/plugins/yenai/help_hero.go`、`help_card.go`、`assets/help.html`、`plugin.go`：hero 请求/缓存（account+group、30 分钟时间槽、最多 4 项、无常驻 goroutine）、`BackgroundCSS()` 与加法式 `NewAssistantWithOptions`。
- `Otonashi/internal/app/extra_plugin_deps_test.go`、`Otonashi/plugins/yenai/help_hero_test.go`：注入点在建内置/bench 两种装配下的行为、模板不再含椰奶专用底色、`none` 与 `url("data:...")` 两态、provider 入参与缓存命中、文本兜底不变。
- `docs/README-Otonashi.md`：`plugins/yenai` 小节的装配与帮助卡背景说明同步。

### 2026-12-11 启动脚本参数引用与 memes 可用性任务

- `docs/adr/0028-startup-argument-quoting-and-memes-availability-task.md`：启动脚本改为逐参数 Windows 引用后拼成单条命令行，`Start-Process` 不再接收 `string[]`；记录最小 `argdump` 复现（显式引号数组在 5.1/7.6 均正确，裸路径才在空格处分裂）与上轮 `chrome failed to start` 日志不能证明 argv 截断的边界。
- `Otonashi/plugins/memes/plugin.go`：`memes.availability` 一次性 `Task`（`Every: 0`）通过 3s 预算调用 `/keys`，`Start` 只保留可选生成器 supervisor；失败/超时保留全量语料，Stop 由插件管理器先取消并等待任务。
- `Otonashi/plugins/memes/plugin_test.go`：新增 Start 不触网、Task 注册、Task 取消测试；原有过滤/失败保留测试显式执行 Task。
- `docs/README-Otonashi.md`：启动脚本显式引用说明与 `plugins/memes` 启动期任务语义。

### 2026-12-10 椰奶插件组（yenai）V1

- `docs/adr/0026-yenai-plugin-group.md`：行为参考自 `yenai-plugin` v1.4.0（GPL-3.0，yeyang），未复制其代码与资源；记录三切片、V1 命令、申请登记 CAS、NSFW 默认关闭/双重门禁/公网策略、状态卡、`cmd` 装配偏离与许可证未决。
- `docs/README-Otonashi.md` 的 `plugins/yenai` 小节：事件通知、助手发送、申请/邀请只读登记、成员只读、状态卡降级、NSFW 门禁与真实 API 未验证边界。
- 代码与测试：`Otonashi/plugins/yenai/`（配置、命令、事件、KV、成员、状态卡、网络策略、NSFW API、自建 `assets/state.html` 与 `yenai_test.go`）、`Otonashi/cmd/Otonashi/main.go` 的 `ExtraPlugins` 装配、`Otonashi/plugins/import_boundary_test.go`。

### 2026-12-12 椰奶主帮助统一为玻璃图片卡

- `docs/adr/0026-yenai-plugin-group.md` §2/§6：`yenai.assistant` 新增 `render` 能力；`#椰奶` / `#椰奶帮助` / `#椰奶 help` 共用 700 px 共享玻璃海报，四组十三行、高度 `389 + 44 × 分组 + 52 × 行`，渲染失败只回同一模型生成的完整纯文本；NSFW 帮助与状态卡保持独立。
- `Otonashi/plugins/yenai/assets/help.html`、`help_card.go`、`plugin.go`：公开 `pluginkit.PosterGlassCSS` + 少量无图标行距/光晕 CSS；成功单条 inline PNG/JPEG，`c.Render` 缺失、模板或渲染失败、空图单条文本，不泄露 renderer 错误。
- `Otonashi/plugins/yenai/help_test.go`、`help_capture_test.go`：覆盖 Descriptor、三个别名、单图/单文本、HTML 转义、1241 px 高度、账号与仲裁门禁、NSFW 帮助分离；可选导出真实 handler 的渲染请求。
- `docs/README-Otonashi.md`：`plugins/yenai` 小节同步能力清单、帮助卡视觉、兜底和 1241 px 几何。

### 2026-12-10 阶段 Z：pulse card 表面统一、雾白层次与 `plugin_covers`

- `docs/adr/0025-builtin-web-control-plane.md` §5.22：四张 pulse card 统一基础玻璃表面（方案 A），雾白 `mist` 变量取值与 `--dim` 对比度核算（旧 4.64–4.94，新 5.39–5.61，纯黑/深靛底图），以及 `plugin_covers` 采用不改 SDK 的 list 方案 A、旧 YAML map 兼容的边界。
- `docs/README-Otonashi.md`：主题取值、pulse card 告警表达、四层配置的 `plugin_covers` 列表编辑与阶段 Z 摘要。
- `docs/INDEX.md`：ADR 0025/0027 索引同步。

### 2026-12-10 阶段 AA：`midnight` 表面收敛到 pulse card

- `docs/adr/0025-builtin-web-control-plane.md` §5.23：新增 `--surface-bg` / `--surface-sheen` / `--surface-fill` / `--surface-border` / `--surface-shadow` 与 `15px` 卡、`11px` 单元格、`11px` 控件、`999px` 标签四档圆角；`--stat-cell-bg` / `--rule-bg` / `--panel-soft` / `--system-group-bg` / `--toolbar-bg` / `--chip-bg` / `--tag-bg` 别名到同一 deep-indigo + card-sheen 填充；`.panel` 选 A，保留 0.48 容器底只对齐圆角；逐组件对比度旧→新与有意排除清单。
- `docs/README-Otonashi.md`：新增「深夜表面（阶段 AA）」说明，更新系统配置组与 `.panel` 的材质关系；`mist` 与 pulse card 零改动。
- `docs/INDEX.md`：ADR 0025 索引补阶段 AA。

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



### 2.17 2026-12-02 网易云与 deer 玻璃卡、共享插画原图链

- 上一轮 SnowLuma 有符号引用与原图防重先独立收口于 `e10649c`；本轮界面重构基于该提交单独实施，不回写历史。
- 网易云 `#点歌` / `#播放` 先剥离前导中英文逗号、冒号、顿号，搜索、标题、降级文本和缓存统一规范词。点歌卡改为 700px / DPR2 / 透明圆角 / 暗靛玻璃，首封面同时驱动 Hero 与虚化背景，无封面走共享看板娘或深空渐层；背景 URI 哈希纳入缓存键，三例独立 smoke 与 `TestNeteaseCardGeometry` 覆盖透明边缘、无横向溢出和 14px 页脚间距。真实压缩后为 1400×1632 JPEG、148,585 B，保留 256 KiB 发送上限。
- `deer.Options.BackgroundImageWithOrigin` 由通用 `internal/app` 装配注入共享 illustration，月历、名册、榜单成功后写入原图回执，`deer.core.origin` 直接复用共享仲裁；七条原图规则共存只回一次，默认装配覆盖看板娘与负数回执找回。三卡使用 `PosterGlassCSS`，保留月历 7 列与统计、✓/多次、前三名奖牌、前 20 与长名截断，真实行高模型保证说明/汇总到页脚 14px。
- 证据：`verification-logs/ui-glass-20261202-231002/`。真实 Chrome 先后完成基线 54 与新版 54，前后仅 12 张 deer 卡变化，其余 42 张逐字节不变；网易云有封面/无封面/看板娘三例、deer 12 例及各自 DOM 几何均通过。受影响包 `internal/app`、pluginkit、logier、rconsole、deer 与 go-render renderer 完整单测通过。所有浏览器用例均离线，未向真实 QQ 群发送测试消息。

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
| `next-agent-prompt.md` | 仅本机交接稿，已由 `.gitignore` 排除，不入公开仓库 |
| 新建 | `docs/code-review-plan-2026-11-15.md` |
| 新建 | `docs/fix-plan-2026-11-15.md` |
| 新建 | `docs/engineering-quality-plan-2026-11-15.md` |
| 新建 | `docs/engineering-quality-review-2026-11-15.md` |
| 新建 | `docs/result-schema-v1.md` |
| 新建 | `docs/adr/`（11 份，见 §2） |
| 新建 | `docs/evidence-index.md` |
| 新建 | `docs/evidence-conventions.md` |
| 新建 | `docs/evidence/`（历史快照，现由 `.gitignore` 整体忽略，不入公开仓库；清单见 `docs/evidence-index.md` §2） |
| 新建 | `docs/compatibility-matrix-2026-11-15.md` |
| 新建 | `docs/perf-review-2026-11-15.md` |

## 5. 维护规则

2026-11-20 验收工具入口：`docs/README-Otonashi.md`“离线测试”记录 48 卡一键命令、
Git 故障回归与 CSV 定向测试；`docs/engineering-quality-plan-2026-11-15.md` Q2
说明脚本工具与四模块 Full 的覆盖边界。本轮修复前后日志和正式报告位于本机
`[workspace]\音无\verification-logs\otonashi-acceptance-tool-repair-20261120-093922`，历史验收报告保留原文。

- 新增文档必须在本文件登记（§2 或 §4），否则视为漏项。
- 内部交接提示词、临时盘点和本机路径清单不得进入公开仓库；`docs/next-agent-prompt.md` 由 `.gitignore` 精确排除。
- 归档文档后，旧路径不再作为现行引用；历史记录里的路径按 §3 的说明理解为"当时位置"。
- ADR 只追加不改写；需要推翻既有决定时新写一份并标注被取代关系。
