# 帮助渲染公平调度候选测量（2026-11-18）

本文件记录"两页帮助是否值得并行提交、以及能否用调度策略把并行带来的阻塞让给签到/运势"这一轮的候选测量。结论先行：**没有任何策略同时满足落地门槛，生产代码保持逐页准备（sequential），候选实现不进版本库**；本批只提交测量夹具与本文档。

- 基线：`master` 的 `7237e83`（`test(perf): delay trailing commands in the mixed scenario`），工作区 clean。
- 候选：独立 worktree `[workspace]\音无-sched\音无` 分支 `wt-help-sched`，基于同一提交、全部未提交；候选补丁另存在本机证据目录的 `candidate-sched.patch`（72,588 字节）。
- 证据目录（本机，未归档）：`[workspace]\音无\verification-logs\otonashi-help-sched-20261118`。代表文件 `docs/evidence/go-help-sched-run1.json`（矩阵全量中位数汇总，709,538 字节）。
- 上一轮两页并行的结论（`verification-logs\otonashi-help-twopage-20261118`）：两页全冷首帧 1.84s → 1.31s，但 +300ms 场景签到回退约 878ms、运势约 438ms，当时决定"不合入"。本轮就是回答：**调度的公平性能不能把这条回退消掉。**

## 1. 结论

### 1.1 哪种调度策略实际减少了帮助延迟

| 策略 | 两页全冷（首帧，r1/r2） | 两页全冷 pooled | 重叠两个两页帮助（c2，pooled） |
|---|---|---|---|
| sequential（基线） | 1735.5 / 1911.6 ms | 1742.1 ms | 1914.0 ms |
| overlap | 1341.3 / 1377.8（-22.7% / -27.9%） | 1346.5 ms | 1360.0（-28.9%） |
| lowprio | 1282.3 / 1431.7（-26.1% / -25.1%） | 1389.0 ms | 1344.1（-29.8%） |
| reserve | 1758.3 / 1701.2（+1.3% / -11.0%） | 1715.9 ms | 1870.7（-2.3%） |
| pause | 1198.5 / 1315.2（-30.9% / -31.2%） | 1235.5 ms | 1252.9（-34.5%） |

- **overlap / lowprio / pause 都真实减少了帮助延迟**：两页全冷约 -23% ～ -31%，重叠两页约 -29% ～ -35%，两轮同向。
- **reserve 没有帮助收益**：池固定 2 槽时，"给签到/运势留一槽"等价于第二页不许并行，两轮里一轮是 +1.3%（等于没动）、一轮 -11%（不足以判定可重复），c2 也只 -2.3%（与 sequential 的抖动同量级）。
- pause 的收益最大，但它是"队列里出现签到/运势就先别提交第二页"——收益来自更早的提交时机与 25ms 的让位窗口，不是来自并行本身。

### 1.2 签到和运势是否受影响

同一时刻（0ms）到达：**没有稳定回退**。签到 679.4 → 648 ～ 677 ms、运势 622.0 → 598 ～ 652 ms，两轮方向不一致，全部落在噪声内（±8% 以内、绝对值 ≤30ms）。

帮助先开始、签到/运势 +300ms 到达：**overlap / lowprio / pause 全部稳定回退**。

| 场景 | sequential | overlap | lowprio | reserve | pause |
|---|---|---|---|---|---|
| 签到 +300ms 首帧 | 620.8 ms | 1341.2（+110.8% / +122.3%，r1/r2） | 1369.0（+117.5% / +124.9%） | 596.2（-5.8% / +0.2%） | 1412.2（+113.4% / +133.0%） |
| 运势 +300ms 首帧 | 574.0 ms | 1307.5（+118.1% / +134.9%） | 1309.3（+118.2% / +135.7%） | 615.2（-3.1% / +17.8%） | 1332.4（+122.3% / +155.3%） |

机理在渲染器的阶段行里是可见的（§4.5）：第二页在 ~40ms 就提交并占住 B 槽，+300ms 才到的签到/运势只能排队等一个槽，**排队中位数 overlap 517/455ms、lowprio 404/546ms、pause 605/617ms（签到/运势）**；sequential 与 reserve 的这个排队是 0。所以这 400～750ms 的回退不是"策略没调好"，而是"两页帮助同时占满两槽"的必然代价——除非让第二页等，而让第二页等就等于 sequential。

### 1.3 是否有策略达到生产门槛

**没有。** 机械判定见 `docs/evidence/go-help-sched-run1.json` 与本机 `gate-evaluation.json`（`tools\evaluate-gates.ps1` 生成，`any_landing=false`）：

| 策略 | ①两页全冷净收益 | ②签到无回退 | ③运势无回退 | ④单页/暖缓存/像素 | 结论 |
|---|---|---|---|---|---|
| overlap | 通过（-22.7/-27.9） | 失败（+110.8/+122.3） | 失败（+118.1/+134.9） | 通过 | 不落地 |
| lowprio | 通过（-26.1/-25.1） | 失败（+117.5/+124.9） | 失败（+118.2/+135.7） | 通过 | 不落地 |
| reserve | 失败（+1.3/-11.0） | 通过（区间内） | 失败（r2 +17.8） | 通过 | 不落地 |
| pause | 通过（-30.9/-31.2） | 失败（+113.4/+133.0） | 失败（+122.3/+155.3） | 通过 | 不落地 |

`reserve` 的运势 r2 有一次 +17.8%（573→615ms 级别的一个点，样本 8 个），本轮按"任一轮超 5% 即失败"的口径记为失败；即便把它当噪声，reserve 也过不了门槛①。

### 1.4 最终保留什么

保留**当前逐页准备实现**（生产 HEAD `7237e83` 的 `help.go` 原样）。候选的 `HelpOptions.PageWindow/Admit`、`render.Pressure`、`help_render_admission.go` 及其 14 个测试全部删除，不进版本库；候选补丁作为证据留在本机 `candidate-sched.patch`。依据：门槛②③是交接里明确的不牺牲项，而全部四种策略要么牺牲它们（overlap/lowprio/pause），要么拿不到帮助收益（reserve）。

## 2. 候选策略与实现边界

### 2.1 五个策略

| 名称 | 语义 | 与池的交互 |
|---|---|---|
| `sequential` | 生产路径：页 1 收完再提交页 2 | 任意时刻只占 1 槽 |
| `overlap` | 两页同时提交 | 可能占满 2 槽 |
| `lowprio` | 页 1 立即提交；页 2 等"池内当前无更高优先级任务"再提交，最迟 25ms 后照样提交 | 让位但不等价于放弃 |
| `reserve` | 页 2 提交前要求 `渲染需求 < 池大小-1`（池=2 时即"池内必须为空"） | 理论上永不占满 2 槽 |
| `pause` | 队列里出现签到/运势请求时，页 2 暂停提交，最多等 25ms 让位窗口；窗口内无更高优先级就照常提交 | 有条件的让位 |

共同不变量（实现与测试都断言）：

- 策略**只影响帮助页进入渲染池的顺序**，不改全局 dispatcher 优先级、不改池大小、不改事件顺序；
- 帮助必须**先收齐全部页面**再按页序发送；第二页先渲染完也要等第一页；
- 任一页失败 → 仍然只发一条完整文字菜单（不半页、不重复）；
- 取消/Stop/panic 的既有隔离语义不变。

### 2.2 门控 v1 的实现缺陷（第一遍矩阵作废）

第一遍矩阵（`evidence\run1-gauge-race\`，42 个 JSON）在 `reserve` 上跑出 +712ms 的签到回退——与策略语义矛盾。定位：门控读"渲染需求计数器"时，**本请求已提交但尚未进入渲染客户端的那一页还不可见**，于是 `reserve` 看到"池内是空的"就把第二页提交了。这是实现缺陷，不是策略不可行。修正（v2）：

- `HelpOptions.Admit` 增加 `unstarted func() int`，由帮助侧用 `submittedCount` / `started` 两个原子量维护"已提交未进入渲染器"的页数；
- `submitPage` 增加 `onRenderStart` 回调（leader 在真正调用渲染前触发，join 的跟随者立即触发）；
- 门控条件改为 `pressure.Inflight() + unstarted() < limit`；
- 新增回归 `TestHelpPageAdmissionCountsUnstartedPages`（app 包）。
第一遍数据整体作废并归档，正式矩阵是修正后**整批重跑**的结果。

### 2.3 混合夹具的接线修正

正式矩阵第二遍的 c2（重叠两个两页帮助）最初有 10 个 run 的 `appConfig` 没把策略传进夹具，等于全按 sequential 跑（数据归档在 `evidence\run2-c2-wiring-fix\`）。修好后重跑这 10 个 run，才出现 §1.1 里 c2 的策略差异。这也是本轮唯一一次"数据看起来对、其实测的不是目标对象"的事故，记在这里以免后人复算时对不上。

## 3. 测量方法

### 3.1 环境与参数

| 项 | 值 |
|---|---|
| 渲染器 | `go build -tags renderstage`，证据目录 `tools\renderer-rs-7237e83.exe`（16,373,248 字节） |
| 浏览器 | `[program-files]\Tabbit Browser\Application\Tabbit Browser.exe`（Tabbit 1.21.21.0），每 run 独立 `--user-data-dir` 临时 profile |
| 渲染池 | `-concurrency 2 -queue-size 64 -max-timeout 30s -body-limit 4194304`，端口 18440 |
| 图片 | DPR 2、快速无损 PNG、8 MiB 补拍上限、`-StageTiming` 开 |
| 计时 | 首帧 = 该请求首条发送调用返回；全部页面 = 该请求所有图片段发送返回；排队/执行取渲染器 `render job` 阶段行（按 PNG 字节签名归因）；排空 = dispatcher 排空时刻 − 批次开始 |
| 机器 | 同一台机器、同一时段；两轮之间做策略逆序（r1: sequential→overlap→lowprio→reserve→pause；r2: pause→reserve→lowprio→overlap→sequential），以暴露位置漂移 |

### 3.2 负载矩阵

每策略 2 轮，每轮 7 个 run，共 70 个 run，0 失败、0 降级、0 丢弃：

| run | 负载 | 每样本/批 | 说明 |
|---|---|---|---|
| `help` | 4 个场景 × 10 样本 | 10 | `help_first` 单页冷、`help_paginated` 两页全冷、`help_paginated_hit` 暖缓存、`help_paginated_half` 半暖 |
| `single` | 2 个场景 × 10 样本 | 10 | `sign_first`（只装签到）、`fortune_first`（只装运势），单命令对照 |
| `c2` | 重叠两个两页帮助 | 8 批 × 2 请求 | `-concurrency 2`，同页 single-flight 合并 |
| `sign0` / `sign300` | 帮助 + 签到 | 8 批 | 同时到达 / 签到 +300ms |
| `fortune0` / `fortune300` | 帮助 + 运势 | 8 批 | 同时到达 / 运势 +300ms |

### 3.3 样本集合（每个百分比的分母）

- **单请求场景**（`help_first` / `help_paginated` / `_hit` / `_half` / `sign_first` / `fortune_first`）：每策略每轮 10 个样本，中位数取 10；两轮合并（pooled）取 20。百分比 = **同一轮内** 策略中位数 与 该轮 sequential 中位数的相对差。r1 和 r2 分别算，不跨轮混合。
- **c2**：每策略每轮 8 批、每批 2 个请求，共 16 个请求；中位数取 16；pooled 取 32。
- **混合**：每策略每轮每个 worklo​ad 8 批，每个命令 8 个请求；中位数取 8；pooled 取 16。
- **不做的事**：不把 r1 的 sequential 和 r2 的 pause 拼成一个"阶段占比"；所有环比都在同轮内完成。

### 3.4 夹具新增能力（本批提交内容）

`Otonashi/internal/app/perf_e2e_test.go` 与 `scripts/Measure-OtonashiE2E.ps1`：

1. `OTONASHI_PERF_MIXED_COMMANDS=help,sign` / `help,fortune`：混合批次只写一条尾随命令，避免签到与运势互相争槽；
2. `sign_first` / `fortune_first` 两个单命令场景，配套 `only`（只注册一个业务插件）与 `command`（预热与采样都发该命令，避免"预热发帮助被静默忽略"）；
3. `timeVarying`：签到/运势卡片内嵌时钟，逐样本字节必然不同，因此不参与"逐样本 PNG 全等"断言（仍保存 PNG、仍报告尺寸）；
4. `-MixedCommands` 参数与 `mixed_commands` meta 字段。

这些能力对生产代码零影响（纯测试夹具 + 测量脚本参数），已按 `docs/evidence-conventions.md` §4 过 Full 门禁后提交。

## 4. 结果

### 4.1 两页全冷与重叠两页

见 §1.1。补充：两页全冷的"全部页面收齐"与首帧同向（pooled 1779.5 → 1273.2 ～ 1443.9ms），说明收益来自第二页更早开始渲染，而不是发送环节的抖动。

### 4.2 / 4.3 混合场景

0ms 与 +300ms 两档的完整表格见 §1.2；这里只记一个反直觉点：**overlap 在 `help,sign/0ms` 里帮助自己变慢**（1902.3 vs 2248.8 仍更快，但比 +300ms 档的 1312.7 慢），因为签到先抢到 B 槽后，帮助页要排队 248.9ms 才拿到槽——这就是"公平"的另一面：谁先到谁先占，池永远是 2 槽。

### 4.4 回归场景

| 场景 | sequential | overlap | lowprio | reserve | pause |
|---|---|---|---|---|---|
| `help_first`（单页冷） | 974.1 | 934.9 | 938.3 | 953.4 | 983.1 |
| `help_paginated_hit`（暖缓存，0 渲染） | 66.8 | 65.8 | 71.2 | 67.7 | 62.9 |
| `help_paginated_half`（半暖） | 667.7 | 675.6 | 664.9 | 673.1 | 691.8 |

- 单页路径没有门控参与（没有第二页），五个臂的差异是机器位置漂移，不是策略效应；`help_first` 在 r1 里 sequential 是第一个 run（1134.5ms），r2 里是最后一个（939.5ms），同一个实现差 195ms，就是漂移幅度的直接证据。
- 暖缓存路径的差异是 3～15ms 级别；`lowprio` 的 +8.4%/+6.9% 绝对值 3～4ms，属噪声，但按机械口径仍记为"超过 5%"。
- `sign_first` / `fortune_first` 是**代码完全相同的探针**（所有策略下都不经过帮助），r1 里 sequential 比候选慢 10～16%（695.3 vs 574～602ms），r2 里差异消失（587.4 vs 571～588ms）——同样证明 r1 的"第一个 run"整体偏慢，因此本轮所有跨策略比较都同轮进行、并做了逆序轮。

### 4.5 渲染阶段：排队与执行

渲染器阶段行按 PNG 字节签名归因到具体页面。两页全冷的单页执行中位数（r2）：

| 策略 | 页 1 执行 | 页 2 执行 |
|---|---|---|
| sequential | 862.7 ms | 613.4 ms |
| overlap | 1091.9 ms | 694.0 ms |
| lowprio | 1071.9 ms | 670.8 ms |
| reserve | 774.8 ms | 582.9 ms |
| pause | 861.8 ms | 1050.9 ms |

并行时单页变慢（两个页面在同一浏览器里抢 CPU/光栅化），但总时长仍然更短——这也是"并行收益真实存在，只是代价转移给了尾随命令"的直接证据。

尾随命令在池内的排队中位数（签到 +300ms / 运势 +300ms，r1 与 r2）：

| 策略 | 签到排队 r1 / r2 | 运势排队 r1 / r2 |
|---|---|---|
| sequential | 0 / 0 ms | 0 / 0 ms |
| overlap | 471.5 / 516.3 ms | 428.9 / 454.8 ms |
| lowprio | 454.9 / 404.4 ms | 373.8 / 545.8 ms |
| reserve | 0 / 0 ms | 0 / 0 ms |
| pause | 541.0 / 604.9 ms | 582.4 / 617.2 ms |

### 4.6 图片与渲染计数

- 帮助页在所有臂、所有轮**逐字节相同**：页 1 `1650×2960 / 4,054,488 B / SHA-256 541dc823bd45eb61…`，页 2 `1650×1776 / 2,821,696 B / SHA-256 48bed456912381e8…`，单页 `1650×2556 / 3,795,215 B / SHA-256 2d2e13536e37da57…`。
- `pixelcompare`（Go 小程序，逐像素比对）对 24 个方案对（r1/r2 × 4 策略 × `help_first`/`help_paginated`/`help_paginated_hit`）全部 `all_equal=true`。
- 签到约 1,095,700～1,097,700 B、运势约 856k～882k B（卡内含时钟，逐批微差），不参与全等断言。
- 渲染调用次数：两页冷 2、单页 1、暖缓存 0、半暖 1、c2 每批 2（同页 single-flight 合并，`render_calls_per_req=1.00`）、混合每批 2 页 + 1 短命令。每个 run 都以"实际渲染数 == 期望渲染数"断言，失败/降级/丢弃全为 0。
- fake OneBot 侧：每批回复数、At 数、`delivered/dropped` 增量、以及两页按高度分页的页序（页 1 高于页 2）都在夹具里硬断言，未出现重复回复、乱序或半页发送。

## 5. 门槛判定

规则（`tools\evaluate-gates.ps1` 内声明，结果未出之前定好，不随数据改）：

1. 收益：两页全冷首帧两轮都要 ≥5% 更快；
2. 回退：签到（0ms 与 +300ms）与运势（0ms 与 +300ms）任一轮超过 +5% 即失败；
3. 回归：单页、暖缓存、半暖任一轮超过 +5% 即失败（同时记录绝对值，避免把 3ms 当 8%）；
4. 像素必须与 sequential 一致；行为门禁靠单测与夹具断言（取消、Stop、panic 隔离、同页 single-flight、第二页失败、无重复回复/乱序/半页）。

判定结果：`any_landing=false`（表格见 §1.3）。行为门禁本批全部通过：`plugins/logier` 全包 31.16s、`internal/app` 帮助相关 1.89s，含 `TestHelpRenderPanicIsolatedFromProcess`、`TestHelpRenderStopWakesAndDrains`、`TestHelpRenderLeaderCancelKeepsWaiter`、`TestHelpRenderAllWaitersCancelRecyclesFlight`、`TestHelpSamePageColdCacheRendersOnce`、`TestHelpRenderTwoPageSecondFailureSendsOneTextMenu`。

## 6. 决策

1. 生产代码保持 `7237e83` 的逐页准备实现，不合入任何候选。
2. 候选代码（`help_render_admission.go`、`render.Pressure`、`HelpOptions.PageWindow/Admit`、`help.go` 的 `preparePages/submitPage/awaitPage` 重写、4 个新增测试文件、`help_render_flight_internal_test.go` 的改动）全部删除；补丁留在本机证据目录，便于日后重新评估。
3. 本批提交**只有夹具与文档**：`Otonashi/internal/app/perf_e2e_test.go`（`OTONASHI_PERF_MIXED_COMMANDS`、`sign_first`/`fortune_first`、`only`/`command`、`timeVarying`）、`scripts/Measure-OtonashiE2E.ps1`（`-MixedCommands` 与 meta）、本文件、证据索引。
4. 若将来要重新评估"帮助两页并行"，需要先回答一个新的问题：**池大小能不能不是 2**（例如给帮助单独一个浏览器实例），因为只要池是 2 槽、且帮助要占两页，"并行"与"不阻塞签到/运势"在数学上互斥。

## 7. 复现

```powershell
# 1) 构建带阶段计时的渲染器（证据目录里的二进制只作对照，不入库）
$go = '[workspace]\音无\tools\go\bin\go.exe'
& $go -C '[workspace]\音无\音无\go-render' build -tags renderstage -o '[workspace]\音无\verification-logs\renderstage.exe' .

# 2) 一个混合 pair run（本批提交的夹具即可跑，不需要候选代码）
& '[workspace]\音无\音无\scripts\Measure-OtonashiE2E.ps1' `
    -Renderer '[workspace]\音无\verification-logs\renderstage.exe' `
    -Chromium '[program-files]\Tabbit Browser\Application\Tabbit Browser.exe' `
    -Port 18440 -MenuMode mixed -MixedCommands 'help,sign' -Concurrency 2 `
    -Batches 8 -Samples 10 -SendSamples 10 -StageTiming `
    -Out '[workspace]\音无\verification-logs\mixed-help-sign.json' -Label 'mixed-help-sign'
```

策略臂（overlap/lowprio/reserve/pause）需要先应用本机证据目录的 `candidate-sched.patch`（`git apply` 到 clean 的 `7237e83` 上），再按 `-MenuMode mixed -Scenarios 'help,single,mixed'` 组合跑；`tools\run-sched-matrix.ps1` 是这一轮的驱动脚本，`tools\summarize-sched.ps1` 复算中位数，`tools\evaluate-gates.ps1` 复算门槛。

原始数据（70 个 run 的 JSON、每条 run 的 meta/test/renderer 日志、PNG、pixel 比对、作废的第一遍与 c2 旧数据）都在本机证据目录，未进版本库；代表汇总归档为 `docs/evidence/go-help-sched-run1.json`。

## 8. 边界与未验证

- 只在一台机器、一个浏览器版本、DPR 2、池=2 上测过；不覆盖低配机、移动端 DPR、池>2。
- 每策略每场景 8～10 个样本，中位数对 5% 量级的差异够用，但对 1～2% 的差异不够；本文所有"差异"结论都只在 ≥5% 时下。
- `reserve` 的运势 +300ms 在 r2 出现 +17.8% 的单点，样本 8 个，未单独复测；不影响"reserve 无帮助收益"的结论。
- 混合负载的"同一时刻"是夹具层面的同一时刻（同一批内连续写 socket），不是物理同刻；±5ms 内的先后顺序不可控，这也是 0ms 档偶尔出现"帮助自己排队 248.9ms"的原因。
- 本轮不连接真实 QQ、SnowLuma、旧 Redis 或生产配置；fake OneBot 的回复/At 断言只覆盖夹具侧。
