# logier 卡片性能批次（2026-11-17）

本文件记录 Otonashi `logier` 卡片性能工作的第 1～3 轮：先建立可重复的真实渲染基线，再根据测量结果优化，最后做全量测试与逐字节视觉回归。所有数字都来自本机真实 `go-render` 进程、真实插件分发和真实 Chromium 系浏览器，不是按代码量推算。

## 1. 结论

- 基线中渲染绝对主导：签到首图 1043 ms、重复签到 2067 ms、帮助 1856 ms、帮助翻页 3911 ms，其中 `render_ms` 分别占 98% 以上；存储读写在 1 ms 量级，不是瓶颈。
- 第 2 轮把 logier 卡片的等待条件从 `network_idle` 换成精确的 `document_stable`，并预解析固定模板、为帮助 PNG 增加有界缓存、把签到排名从全量排序改为单次计数。相对第 1 轮同一 fixture：签到 -46.3%、重复签到 -46.3%、运势 -48.4%、帮助首次 -19.9%、帮助分页首次 -22.1%、同一帮助 HTML 重渲染 -26.7%；帮助缓存命中时中位 20.37 ms，但这只是缓存命中成本，不是单张完整卡片的成本。
- **口径更正（2026-11-18）**：上面两行的“重复签到”数字是按每样本 2 个处理器（预热 1 次 + 计时 1 次，一起计时）测得的；修正为只计一个处理器后，`942ac53` 上重复签到中位 550.88 ms，与首次签到同量级。§9 给出同口径复测，§10 给出 `ba94bc5` 与最终代码的配图收口批次复测；本节及 §3 的旧表保留为历史记录，不与 §9/§10 混比。
- 帮助仍是最大的单项：3.11 MB HTML 内含 1.96 MB base64 角色图；即使模板预解析后，真实 Chromium 首次渲染仍需 1.44～1.46 s。缓存只对“完整 HTML + 渲染参数完全相同”的重复请求生效。
- 16 张签到/帮助回归 PNG 与本轮前的 `style-20261117/cards` **SHA-256 逐字节相同**；运势卡在旧 `network_idle` 渲染器与新 `document_stable` 渲染器下也逐字节相同（851527 B）。证明第 2 轮的等待信号、模板复用和帮助缓存没有改变像素或版式。
- 没有新增第三方 Go 依赖；没有为了性能降低清晰度、裁切内容、缩小图片或跳过真实浏览器验证。

## 2. 测量方法与环境

- 仓库：`[workspace]\音无\音无`，master。
- 基线 HEAD `a01b65e`；第 1 轮 `43b91ff`；第 2 轮 `5685ad8`。
- Go `1.27.4`（`[workspace]\音无\tools\go\bin\go.exe`），`GOTOOLCHAIN=local`；`GOPATH`/`GOCACHE`/`GOTMPDIR` 均在 F 盘。
- 渲染器：`go-render` 的 `cmd/renderer`，真实 Chromium 系浏览器 `[program-files]\Tabbit Browser\Application\Tabbit Browser.exe`（1.21.21.0），`-allow-network=false`、`-concurrency 1`、`-queue-size 8`、`-browser-start-timeout 30s`。
- 测量入口：`Otonashi/plugins/logier/perf_baseline_test.go` 的 `TestLogierPerfBaseline`；使用真实 HTTP `renderclient`、真实插件处理器、固定时钟/昵称/菜单/素材 fixture、每次运行在临时目录新建的 SQLite 库（2026-11-18 更正：旧文本写的“内存 KVStore”不成立，harness 从未使用内存存储；改存储口径必须另立场景名，不能与这些行比较）。每个场景 n=10、并发 1，渲染器在测量前已暖机，`browser_starts_total=1`。每个样本只计一个处理器（`timed_handlers=1`），场景所需的前置状态在计时前准备。
- 渲染器命令：

```powershell
Set-Location '[workspace]\音无\音无\go-render'
go build -o '[workspace]\音无\verification-logs\logier-perf-20261117\tools\renderer.exe' ./cmd/renderer
& '[workspace]\音无\verification-logs\logier-perf-20261117\tools\renderer.exe' `
  -addr 127.0.0.1:18081 `
  -chromium '[program-files]\Tabbit Browser\Application\Tabbit Browser.exe' `
  -allow-network=false -concurrency 1 -queue-size 8 -browser-start-timeout 30s
```

- 测量命令：

```powershell
Set-Location '[workspace]\音无\音无\Otonashi'
$env:LOGIER_PERF_OUT = '[workspace]\音无\verification-logs\logier-perf-20261117\baseline\perf-a01b65e-n10-c1.json'
$env:LOGIER_PERF_RENDER_URL = 'http://127.0.0.1:18081'
$env:LOGIER_PERF_METRICS_URL = 'http://127.0.0.1:18081/metrics'
$env:LOGIER_PERF_SAMPLES = '10'
$env:LOGIER_PERF_CONCURRENCY = '1'
$env:LOGIER_PERF_HEAD = 'a01b65e'
go test -run TestLogierPerfBaseline -count=1 -v ./plugins/logier
```

`LOGIER_PERF_SCENARIOS` 可按逗号过滤场景，`LOGIER_PERF_DUMP_DIR` 可把每次渲染的实际 HTML 落盘；两者默认不生效，仅用于诊断，不改变生产路径。

- 本机唯一可用的 Chromium 系浏览器是 Tabbit；标准 Chrome/Edge 路径不存在。真实浏览器 smoke 的环境变量为 `RENDER_SMOKE_CHROMIUM`，未设置时相关测试自动 SKIP，不记为通过。

## 3. 三轮数字

### 3.1 基线（a01b65e，n=10，并发 1）

| 场景 | 中位总耗时 | 中位 render | HTML | PNG | 说明 |
|---|---:|---:|---:|---:|---|
| `sign_first` | 1043.38 ms | 1025.73 ms | 58.9 KB | 1.09 MB | 首次签到；内置插画 |
| `sign_repeat` | 2066.67 ms | 2061.17 ms | 58.9 KB | 1.09 MB | 旧口径：每样本执行 2 个处理器，重复签到每轮渲染 2 次 |
| `fortune_draw` | 883.78 ms | 877.50 ms | 2.6 KB | 637 KB | 尚未接入插画 background |
| `help_normal` | 1855.54 ms | 1839.06 ms | 3.11 MB | 2.40 MB | 3.11 MB HTML 含 1.96 MB base64 角色图 |
| `help_paginated` | 3910.93 ms | 3885.88 ms | 3.11 MB | 2.14 MB | 两页各渲染一次 |
| `same_html_rerender` | 1708.00 ms | 1708.00 ms | 3.11 MB | 2.14 MB | 绕过帮助缓存、直接重渲染同一 HTML |

基线判定：`network_idle` 在 `load` 之后还要等连续 500 ms 无在途请求；这些卡片的图片全是 `data:` URI，早已可用，但每次仍要支付固定静默窗。帮助的 3.11 MB HTML 解析和 1.96 MB base64 图片解码是最大成本，存储不是。

### 3.2 第 2 轮 A/B（同一台机器、两个全新渲染器进程、同 fixture）

before = detached `43b91ff` worktree，after = `5685ad8` 工作区；两轮均为 n=10、并发 1。

| 场景 | 第 1 轮后 before | 第 2 轮后 after | 变化 |
|---|---:|---:|---:|
| `sign_first` | 1039.79 ms | 558.30 ms | -46.3% |
| `sign_repeat` | 2044.12 ms | 1097.07 ms | -46.3%（旧口径，两边都是每样本 2 个处理器） |
| `fortune_draw` | 997.21 ms | 514.29 ms | -48.4% |
| `help_normal` | 1827.24 ms | 中位 20.37 ms；p95/首次 1463.19 ms | 中位 -98.9%；首次 -19.9% |
| `help_paginated` | 3851.58 ms | 中位 37.55 ms；p95/首次 3000.80 ms | 中位 -99.0%；首次 -22.1% |
| `same_html_rerender` | 1697.06 ms | 1244.02 ms | -26.7% |

`help_normal`/`help_paginated` 的 n=10 中只有第 1 个样本是冷渲染，其余 9 个是缓存命中，因此中位被命中拉低；p95 恰好等于首次冷渲染。报告和容量规划必须把这两个数字分开看：

- 首次完整帮助卡：约 1.46 s（常规）、约 3.00 s（两页）。
- 命中同一 HTML/参数的帮助卡：中位约 20 ms（常规）、约 38 ms（两页）；仍会重新计算菜单与分页、重新发送已缓存的 2.4 MB/2.1 MB PNG，只是跳过 Chromium 渲染。
- 不是“帮助卡从此只要 20 ms”，菜单变化、账号/群可见性变化、图片字节变化都会 miss。

运势卡的基线 883.78 ms 反而低于第 1 轮后的 997.21 ms：第 1 轮按产品要求给运势卡加了插画背景，HTML 从 2616 B 增至 56513 B，PNG 从 636962 B 增至 851527 B。第 2 轮在更大的 HTML/图片下仍降到 514.29 ms，比最初基线快 41.8%，属于“新增插画后仍然更快”，不是拿掉功能换性能。

### 3.3 资源与渲染器

| 指标 | 第 1 轮后 before | 第 2 轮后 after |
|---|---:|---:|
| Go heap delta | 46,887,448 B | 23,763,200 B（-49.3%） |
| `total_alloc_bytes` | 2,867,795,704 B | 2,119,680,656 B（-26.1%） |
| `num_gc` | 144 | 117（-18.8%） |
| 渲染器请求数 | 80 | 53 |
| 渲染耗时均值 | 1.326 s | 0.647 s（-51.2%） |
| 队列等待均值 | 7.54 µs | 1.66 µs |
| 浏览器启动次数 | 1 | 1 |

请求数不同是因为帮助缓存命中后不再发渲染请求，不能把 80 与 53 当成同一工作量；渲染耗时均值可比，因为两边都是 `document_stable`/`network_idle` 改变前后的真实服务端耗时。

### 3.4 微基准（`round3/microbench.log`）

| 基准 | one-shot/旧实现 | parsed/新实现 | 变化 |
|---|---:|---:|---:|
| 帮助模板 | 4.297 ms，588 allocs | 4.086 ms，76 allocs | -0.211 ms，-512 allocs |
| 签到模板 | 79.17 µs，349 allocs | 15.61 µs，74 allocs | -80.3%，-275 allocs |
| 5000 人排名 | 全排序 1.078 ms，82008 B，4 allocs | 单次计数 0.162 ms，4 B，1 alloc | 约 6.6 倍 |

帮助模板的解析节省相对 3.11 MB HTML 的渲染只是零头；它的主要收益是每次少 512 次分配、降低 GC 压力，不能宣称“预解析让帮助快了 1 ms 以上”。签到模板字符串短、执行轻，预解析的 5 倍收益更明显。

## 4. 第 2 轮改了什么

### 4.1 `document_stable` 精确就绪信号

- `go-render` 新增 `api.WaitDocumentStable = "document_stable"`，请求校验与错误文案同步；未改默认 `load`，`network_idle` 语义也未改。
- 等待顺序：`document.readyState === "complete"` → `document.fonts.ready` → 所有 `<img>` 的 `decode()`（失败也继续，不挂死）→ 遍历所有节点的 `getComputedStyle().backgroundImage`，收集 `url(...)` 并逐个 `new Image()` load/error → 双 `requestAnimationFrame`。
- SDK 新增 `sdk.WaitDocumentStable` 常量；所有 logier 卡片（签到、运势、帮助、CP、老婆、算卦、塔罗）从 `network_idle` 切到该模式。其他项目仍可用旧模式。
- 真浏览器测试 `TestChromedpDocumentStableWaitsForInlineAssets`：HTML 同时含 `<img>` 红图和 CSS 蓝背景 data URI，渲染后采样像素 (20,20) 红、(300,150) 蓝，证明截图前两类资源都已 decode；Tabbit 实跑通过。

### 4.2 模板预解析

- SDK 新增 `HTMLTemplate` 与 `ParseHTMLTemplate`/`Render`；`RenderHTMLTemplate` 改为 parse+render 委托，旧 API 不变。
- `logier/card_templates.go` 用 `sync.OnceValue` 每进程只解析签到、运势、老婆、算卦、塔罗、CP、帮助七个固定模板并共享；插件结构体持有 `*sdk.HTMLTemplate`，渲染时只执行不重解析。

### 4.3 帮助图有界缓存

- `help_image_cache.go`：4 条/16 MiB/15 min，LRU + TTL；key = SHA256(完整 HTML + width/height/dpr/`wait_until`/`wait_selector`)。
- 只缓存渲染后的 PNG，不缓存回复、At、账号、菜单或文本降级；每次请求仍实时计算可见菜单和分页，再按 key 查缓存。
- 菜单变化 → HTML 变化 → key 变化 → miss；账号/群变化 → 菜单不同 → miss；相同 HTML 必然产生相同图，因此命中不会返回“过期内容”，TTL 只负责回收内存。
- 测试覆盖 key 区分 HTML/高度/dpr、TTL、LRU、超大不入、相同菜单只渲染一次、删插件后菜单变化必须重渲染；账号库 e2e 断言第 13 个账号命中已有页、无新渲染请求，渲染失败段用全新空缓存 app 验证文本降级。

### 4.4 签到排名单次统计

- `rankOf` 从“复制全量成员 + 排序”改为单次遍历计数：高 favor 在前；同 favor 时更小用户 ID 在前，与原确定性顺序一致。
- 分配很小但不是零分配：5000 人排名单次计数为 4 B、1 alloc（排名表原文），旧实现 82008 B、4 alloc；持锁时间更短。`sign_rank_bench_test.go` 保留旧全排序实现做同输入 benchmark 与一致性测试（含 tie、非法 key、缺失成员）。

## 5. 视觉回归

第 3 轮用同一批真实渲染请求重放，与第 2 轮前的 `verification-logs/style-20261117/cards` 比较：

- 签到 4 张：`sign-normal`、`sign-repeat`、`sign-private`、`sign-long-nickname`。
- 帮助 12 张：`help-normal`、`help-library-normal`、`help-empty`、`help-long`、`help-max-1`、`help-max-2`、`help-customapi-1`，以及账号 `10`/`11` 有图库、`12` 显式无素材、`12` 空菜单、`13` 无默认映射。
- 上述 16 张 PNG 的 SHA-256 **全部逐字节相同**，字节大小也完全相同（例如 `sign-normal` 1090919 B、`help-normal` 2840382 B、`help-max-1` 2799636 B）。
- 运势卡没有旧的同版式 PNG，改用同一份 56513 B HTML：旧 `network_idle` 渲染器（端口 18082）与新 `document_stable` 渲染器（端口 18081）各渲染一次，`fortune-normal.png` 与 `fortune-before-round2.png` 均为 851527 B、SHA-256 相同；目视确认标题、昵称、日期、状态、等级、星级、宜忌、寄语、页脚完整。
- 覆盖了长昵称、私聊无排名、帮助空菜单/长条目/两页上限/自定义指令/账号三态，说明等待信号、模板复用与帮助缓存没有改变像素、版式或裁切。

## 6. 证据路径

目录：`[workspace]\音无\verification-logs\logier-perf-20261117`

| 文件 | 内容 |
|---|---|
| `baseline\perf-a01b65e-n10-c1.json` / `.log` | a01b65e 基线 n=10 |
| `round2\perf-before-round2-n10-c1.json` / `.log` | 43b91ff before A/B |
| `round2\perf-round2b-n10-c1.json` / `.log` | 5685ad8 after A/B |
| `round2\perf-round2-n10-c1.json` | 首轮异常波动样本，已弃用为结论 |
| `round2\sign-only.json` | 暖机后签到复测（550/545 ms） |
| `round3\requests\*.json` | 签到 4 例、帮助 7 例、账号帮助 5 例的真实请求 |
| `round3\cards\*.png` | 16 张逐字节回归图 + 运势新旧两张 |
| `round3\microbench.log` | 模板与排名基准原始输出 |
| `renderer-baseline.log`、`renderer-before-round2.log`、`renderer-round2b.log` | 渲染器运行日志 |
| `round1\verify-a01b65e-20261118-002527-fast.log` | 第 1 轮提交前 Fast 门禁（HEAD a01b65e，工作区 16 paths） |
| `round2\verify\verify-43b91ff-20261118-005520-fast.log` | 第 2 轮提交前 Fast 门禁（HEAD 43b91ff，工作区 25 paths） |
| `round3\full\verify-5685ad8-20261118-010548-full.log` | 代码修复树 Full 门禁：Otonashi、go-render、bench、bench/tools/sqlite-diag 全部包通过，exit 0，99.26 s |
| `round3\full\verify-d3ad0c5-20261118-010941-full.log` | 最终 HEAD（含本文档）Full 门禁，工作区 clean，四模块全部包通过，exit 0，99.42 s |

最终 Full 门禁在 `d3ad0c5`（包含性能文档）的干净工作区通过：Otonashi 24 个包、go-render 5 个包、bench 6 个包、bench/tools/sqlite-diag 1 个包全部 `ok`，99.42 s。代码修复树 `5685ad8` 也已单独跑过 Full（99.26 s），两份日志都保留。浏览器相关测试未设置 `RENDER_SMOKE_CHROMIUM` 时按设计 SKIP，不计为通过；真实浏览器证据来自单独运行的 `TestChromedpDocumentStableWaitsForInlineAssets` 与第 3 轮 Tabbit 卡片重放。

## 7. 边界与未证明项

- n=10、并发 1、单机、暖浏览器；P95 在 10 个样本上只是指示值，不是尾延迟保证。冷启动浏览器、并发排队、真实公网和真实 QQ 发送不在本轮测量范围。
- `send_ms` 由 fake sender 记为 0；1.4 MB/3.2 MB 图片的真实上传、OneBot 发送和客户端下载时间未测。20 ms 帮助命中不含发送成本。
- 渲染器与插件同机、HTTP 走回环；没有跨机网络、TLS 或代理开销。
- 只测了签到、运势、帮助三类；老婆/算卦/塔罗/CP 只切换了就绪模式和模板预解析，未单独做 A/B 数字。
- 帮助缓存 16 MiB + 插画缓存 16 MiB 是进程内上限；多账号/多群高频不同菜单会持续 miss，缓存不解决首次渲染的 1.4～3.0 s。
- 没有对原版公开图源做批量探测；插画仍遵守“未配置在线源不联网、失败降级内置图”。
- 真实浏览器只有 Tabbit 1.21.21.0；标准 Chrome/Edge 未安装，不能声称在其他浏览器上逐字节一致。

## 8. 决策与保留项

- `render_queue_wait_seconds` histogram 保留：本轮用它证明队列等待可以忽略（均值 1.66 µs），后续并发压测可继续观测；默认随 `/metrics` 输出。
- `LOGIER_PERF_SCENARIOS`、`LOGIER_PERF_DUMP_DIR` 保留在测试 harness：默认不生效，不影响生产构建，便于复现单场景与导出 HTML。
- `document_stable` 只作为显式选项，不替换全局默认 `load`；其他调用方仍可选 `network_idle`。
- 帮助缓存只缓存 PNG，不缓存 HTML 或回复，避免把账号/权限/At 目标固化进缓存。

## 9. 2026-11-18 口径修正与同口径复测

复核发现旧 harness 有两个测量口径缺陷，本轮修正后在同一台机器、同一浏览器、同一 fixture 上重跑了 before/after。

### 9.1 修正了什么

| 问题 | 旧行为 | 现在 |
|---|---|---|
| 重复签到把准备阶段计入计时 | 一个样本连续调用 2 次处理器（第 1 次让第 2 次成为“重复”），总耗时是两次之和 | `WarmRepeats` 在计时外准备状态，样本内只计 1 个处理器；行内记 `timed_handlers=1` |
| 存储口径写错 | 报告与文档写“内存 KVStore”，实际 harness 用 SQLite | 每次运行 `os.MkdirTemp` 新建 `logier-perf.db`，运行后删除；报告 `store={"kind":"sqlite"}`，备注写明“不是内存 KVStore” |

另外补了 `ExpectRenderCalls` 断言：每个计时样本的渲染次数与场景声明不符即失败，防止“一次样本偷偷跑两个处理器”再次混进数字。

### 9.2 同口径结果（`942ac53` vs `942ac53` + 六项修复，n=10、并发 1）

两个全新渲染器进程、各自暖机后测量；before 是 detached worktree，after 是本轮工作区，两边跑的是**同一份**修正后 harness。

| 场景 | before | after | 变化 |
|---|---:|---:|---:|
| `sign_first` | 553.98 ms | 557.57 ms | +0.6% |
| `sign_repeat` | 550.88 ms | 552.12 ms | +0.2% |
| `fortune_draw` | 522.35 ms | 511.95 ms | -2.0% |
| `help_normal` | 中位 22.00 ms；p95 1451.48 ms | 中位 21.26 ms；p95 1473.18 ms | 命中成本同量级 |
| `help_paginated` | 中位 37.64 ms；p95 3039.33 ms | 中位 38.13 ms；p95 3042.39 ms | 命中成本同量级 |
| `same_html_rerender` | 1242.72 ms | 1255.44 ms | +1.0% |

结论：六项修复没有带来可观测的性能回退，差异都在单机 n=10 的噪声范围内（签到类 ±3%、帮助命中 ±几毫秒）。修正口径后的真实关系是：**首次签到与重复签到同量级（约 0.55 s），旧的 2067 ms 是两次处理器之和**；帮助首次仍是 1.45～3.0 s，命中仍是 20～38 ms。

### 9.3 默认卡片像素不变

- 本轮工作区导出的 `sign-normal` / `sign-repeat` / `sign-private` / `sign-long-nickname` 四份 HTML 与 `942ac53` 的 round3 请求**逐字节相同**（58864 / 58876 / 58825 / 58901 B，高度 720/720/720/780）。
- 用同一渲染器重新渲染这四份 HTML，PNG 大小与 SHA-256 与 `logier-perf-20261117/round3/cards/` **完全一致**（如 `sign-normal` 1090919 B、`a271619c…`）。因此“默认卡像素未变”有重渲染证据，不只是推理。
- 新增长内容用例（`sign-tall-image` 920、`sign-wide-image` 800、`sign-long-quote` 795、`sign-tall-image-long-quote` 1029）由真实浏览器几何断言 8/8 通过，寄语与底栏不再重叠。

### 9.4 证据

目录：`[workspace]\音无\verification-logs\fix-perf-20261118`

| 文件 | 内容 |
|---|---|
| `perf-before-942ac53-n10-c1.json` | `942ac53` worktree，修正后 harness |
| `perf-after-942ac53-worktree-n10-c1.json` | 工作区六项修复后，同一 harness |
| `sign-requests.json` / `cards/*.png` | 8 例签到请求与重渲染结果（含 4 张与 round3 逐字节相同的旧用例） |
| `sign-geometry-after.json` / `.log` | 真实浏览器几何 8/8 PASS |
| `repro/` | 六项问题的复现日志与修复前的几何/请求快照 |

## 10. 2026-11-18 配图收口批次的同口径复测

本轮从 `ba94bc5` 接手，Batch 1/2 只改插画策略与签到高度，Batch 3 校正文档并扩充 harness。对照仍是**同一台机器、同一个 Tabbit 1.21.21.0、同一个 `go-render` 二进制、同一份 fixture、n=10、并发 1**；before 是 `ba94bc5` 的 detached worktree，after 是最终工作区（`c3bc559` + Batch 3 测试/文档改动）。两个渲染器分别在 18096/18097 启动，各跑一次，浏览器启动次数各 1。

### 10.1 口径变化

- `help_normal`/`help_paginated` 现在在**每个样本计时前**预热一次同一菜单，10 个样本全部是缓存命中；行内 `render_calls=0`、`NoRender` 断言通过。之前“第 1 个样本冷、其余 9 个命中”的混合口径不再用于本轮对比。
- 新增 `help_first`：每个样本新建一个 help 插件（per-plugin 图片缓存为空），计时内恰好一次 `HandleEvent`，断言 `render_calls=1`。它才是“帮助首次渲染”的数字。
- 插画单独测：`cold` 每个样本新建 provider（缓存为空），只计 `Illustration()`；`warm` 用一个 provider 预热后连续 10 次命中；`refill_window` 用可控时钟在 10 条命令之间推进 30 秒，只记本地假图源的 HTTP 请求数与不同图片数。插画行不含卡片渲染、也不含发送。
- 每行仍是真实临时 SQLite、真实 HTTP render client、真实插件分发；`send_ms` 来自 fake sender，不能当真实上传延迟。

### 10.2 结果

| 场景 | before `ba94bc5` | after 最终 | 变化 |
|---|---:|---:|---:|
| `sign_first` 中位 / p95 | 545.24 / 604.14 ms | 549.56 / 572.80 ms | 中位 +0.8%，p95 -5.2% |
| `sign_repeat` 中位 / p95 | 539.55 / 560.26 ms | 532.57 / 552.95 ms | 中位 -1.3% |
| `fortune_draw` 中位 / p95 | 510.83 / 534.55 ms | 511.34 / 547.47 ms | 中位 +0.1% |
| `help_normal`（纯命中）中位 / p95 | 19.82 / 23.88 ms | 19.90 / 21.37 ms | 中位 +0.4% |
| `help_paginated`（纯命中）中位 / p95 | 36.92 / 41.46 ms | 39.44 / 40.52 ms | 中位 +6.8%，p95 -2.3% |
| `help_first` 中位 / p95 | 1392.57 / 1416.39 ms | 1371.91 / 1395.36 ms | 中位 -1.5% |
| `same_html_rerender` 中位 / p95 | 1240.57 / 1253.41 ms | 1221.00 / 1247.34 ms | 中位 -1.6% |

插画（本机 loopback `httptest`，单个随机 URL，每次请求返回不同 PNG）：

| 指标 | before `ba94bc5` | after 最终 |
|---|---:|---:|
| cold `Illustration()` 中位 / p95 | 0.963 / 1.718 ms | 0.772 / 1.606 ms |
| cold HTTP 请求 / 不同图片 | 10 / 3 | 10 / 3 |
| warm 10 次命中中位 | <0.001 ms（JSON 记 0） | <0.001 ms（JSON 记 0） |
| warm 期间新增 HTTP 请求 | 0（总 1） | 0（总 1） |
| 10 条命令 / 模拟 270 s 的补图请求 | 1 | 3 |
| 该窗口不同图片 | 1 | 3 |

`sign_first`/`sign_repeat`/`fortune_draw`/`same_html` 的差异都在单机 n=10 的噪声范围内；`sign` 与 `fortune` 的典型约 0.51～0.55 s 水平未变，没有用“减少内容/降低清晰度”换性能。`help_paginated` 命中中位从 36.92 到 39.44 ms、p95 从 41.46 到 40.52 ms，方向不一致，属于小样本噪声，不能据此宣称回退或优化；同一菜单的 3.11 MB PNG 仍要重新发送，命中成本没有数量级变化。帮助首次仍在约 1.37～1.39 s，容量规划不能用命中中位替代。

插画冷取图比 `ba94bc5` 略低（0.963→0.772 ms 中位），但两者都只是 1 MiB 内的本机 64×64 PNG 下载；不能外推到真实公网图源。warm 命中低于毫秒表的可打印精度，因此 JSON 中位数、p95 都记为 0；这只说明缓存命中在微秒以下，不把 0 当成真实零成本。补图请求从 1 升到 3 是本轮**有意**的单源轮换收益：同一个 URL 在 10 分钟内能提供 3 张候选，而不是一张固定图；它不是“每条命令都下载”，10 条命令仍只有 3 次请求。

### 10.3 小样本与未测项

- n=10、并发 1、暖浏览器、单机；p95 只是 10 个样本上的指示值，不是尾延迟保证。`help_paginated` 的中位与 p95 方向相反，正好说明小样本不能做百分比定论。
- fake sender 只记录入参长度，`send_ms` 接近 0；1～3 MB 图片的真实 OneBot 上传、QQ 客户端下载未测。
- 插画只用 loopback `httptest`，没有访问真实公网图源，也没有真实 CDN/TLS/代理开销；冷取图的 0.7～1.0 ms 不能代表外网。
- 仍只测签到、运势、帮助；老婆/算卦/塔罗/CP 没有本轮单独数字。
- 浏览器只有 Tabbit 1.21.21.0；未做跨浏览器逐字节比较。

### 10.4 证据

目录：`[workspace]\音无\verification-logs\batch3-20261118`

| 文件 | 内容 |
|---|---|
| `perf-before-ba94bc5-n10-c1.json` / `.log` | `ba94bc5` worktree，同一份 harness |
| `perf-after-final-n10-c1.json` / `.log` | 最终工作区，同一份 harness |
| `perf-extended-before-ba94bc5-n10-c1.json` | `help_first` + 插画 cold/warm/refill |
| `perf-extended-after-final-n10-c1.json` | 同上，最终代码 |
| `renderer-before-18096.log` / `renderer-after-18097.log` | 两个全新渲染器进程日志 |

## 11. 2026-11-18 帮助首次出图与截图编码批次

本轮从 `6c21203535850bbe0f0adc3ea0d26632fa44169e` 接手，只优化 `#logier帮助` 在 PNG 缓存未命中时的首次出图。普通菜单、分页、账号无素材、权限差异、原素材、版式、DPR 与 8 MiB 发送预算都保持；没有改 SDK、渲染协议或插件模板，没有连真实 QQ／SnowLuma／公网图源。

### 11.1 先测瓶颈：阶段拆分

诊断用 `-tags renderstage` 构建（默认构建把 `stageStart`/`stageEnd` 编译成空操作），`OTONASHI_RENDER_STAGE_TIMING=1` 时每个阶段输出一行 JSON 到 stderr。基线是 `6c21203` 的同一份 `help_first` HTML（3,111,104 B、CSS 825×1012、DPR 2），n=5 加 1 次暖机（暖机不计入中位），真实 Tabbit 1.21.21.0：

| 阶段 | 中位 | 范围 | 边界 |
|---|---:|---:|---|
| `content_set`（CDP 传输 HTML + 注入文档） | 255.32 ms | 250.69–268.30 | 含 3.11 MB JSON/CDP 传输与 `SetDocumentContent` 返回 |
| `content_ready`（readyState/fonts 轮询） | 1.00 ms | 0.52–1.09 | 只做状态轮询 |
| `selector`（`#ready`） | 6.58 ms | 6.51–8.16 | 只证明选择器可见 |
| `document_stable`（图片/背景解码 + 双 rAF） | 52.51 ms | 49.65–61.85 | 显式解码边界；不含截图光栅 |
| `screenshot`（光栅 + PNG 编码 + CDP 回传） | **915.92 ms** | 910.02–932.35 | 本批的主要成本 |
| `total` | 1,231.47 ms | 1,223.85–1,271.67 | 与上表同一进程内的串行阶段 |

边界说明：这些阶段在 `Render` 内串行，`total` 约等于五项之和；`content_ready` 可能已包含部分图片加载，不能把它和 `document_stable` 当成两个独立的解码总时间简单相加。图片解码本身只有 50–62 ms，**不能把角色图解码直接认定为 1.2 s 的主因**。

同一份 HTML 的控制变量实验（探针直接连渲染器，n=5，仅改一个因素）：

| 变体 | 改动 | HTML 字节 | PNG 字节 | 中位 |
|---|---|---:|---:|---:|
| `full` | 原样 | 3,111,104 | 2,398,945 | 1,221.42 ms |
| `no-images` | 去掉三张 CSS 背景图 | 411,841 | 493,132 | 354.94 ms |
| `tiny-main` | 仅把 1.96 MB 角色图换成 1×1 | 497,472 | 989,793 | 562.18 ms |
| `no-icon` | 去掉 303 KB 图标 sprite | 2,706,407 | 2,326,412 | 1,187.61 ms |
| `no-bg` | 去掉 64 KB JPEG 底纹 | 3,025,594 | 2,390,587 | 1,220.69 ms |
| `no-blur` | 去掉 `backdrop-filter:blur(3px)` | 3,111,044 | 2,787,542 | 1,184.96 ms |
| `no-menu` | 去掉所有分组面板 | 3,107,603 | 3,056,976 | 1,199.75 ms |

角色图存在时约贡献 660 ms（`full` 与 `tiny-main` 的差），但 `document_stable` 只有 50–69 ms，说明这 660 ms 主要落在截图光栅与 PNG 编码，而不是图片解码；图标、底纹、模糊和菜单布局都只有几十毫秒。

备选实验：启用 GPU（去掉 `chromedp.DisableGPU`）后 `screenshot` 819.37 ms、`total` 1,144.55 ms，只快约 6%，且与基线的 3,339,600 个像素中 2,857,049 个不同（最大通道差 53）。**否决**：收益小且改变像素。

### 11.2 改动：大文档使用无损快速 PNG 编码

只改渲染器的截图动作：请求 HTML ≥ 1 MiB 时，`CaptureScreenshot` 带 `optimizeForSpeed=true`；普通卡保持原编码路径。Chromium 仍输出无损 PNG，解码后的像素与默认编码逐字节一致，只有压缩力度和文件大小变化。阈值依据是请求 HTML：当前只有帮助卡超过 1 MiB（约 3.1 MB 内联素材），签到/运势约 60 KB；这样不改线协议，也不让其他卡片的 PNG 字节发生变化。代码在 `go-render/internal/renderer/screenshot.go`、`screenshot_fast.go`，策略边界由 `TestFastPNGOnlyForLargeDocuments` 固定。

| 指标 | 默认编码 | 快速编码 |
|---|---:|---:|
| `help_first` HTML | 3,111,104 B | 3,111,104 B（不变） |
| `help_first` PNG | 2,398,945 B | 3,179,684 B（+32.5%） |
| 普通帮助页 PNG（CSS 825×1278） | 2,840,382 B | 3,795,215 B（+33.6%） |
| `screenshot` 阶段 | 915.92 ms | 314.37 ms（−65.7%） |
| 像素差异 | — | 0 / 3,339,600（0 通道差） |

### 11.3 同口径端到端（n=10、并发 1）

before 为 `6c21203` 的干净渲染器，after 为最终代码；同机、同一 Tabbit 1.21.21.0、同一份 harness、同一份 fixture，两个渲染器各暖机一次后测量。

| 场景 | before 中位 / p95 | after 中位 / p95 | 变化 |
|---|---:|---:|---:|
| `help_first` 总耗时 | 1,388.13 / 1,411.86 ms | **787.92 / 812.77 ms** | 中位 −43.2% |
| `help_first` 内 `render_ms` | 1,360.84 / 1,385.44 ms | 760.67 / 776.97 ms | 中位 −44.1% |
| `help_normal` 纯命中 | 20.07 / 22.72 ms | 22.05 / 28.89 ms | 中位 +1.98 ms |
| `help_paginated` 纯命中 | 37.26 / 39.84 ms | 43.80 / 49.40 ms | 中位 +6.54 ms |
| `sign_first` | 550.08 / 604.02 ms | 553.77 / 598.09 ms | 噪声内；PNG 1,091,344 B 不变 |
| `fortune_draw` | 504.39 / 524.86 ms | 506.50 / 530.60 ms | 噪声内；PNG 851,527 B 不变 |

命中路径的差异另做两轮交替复测（baseline 20.94/37.35 → after 22.17/42.35；baseline 20.61/38.05 → after 22.48/43.24），方向一致：**首次渲染的收益是真实的，但更大的缓存 PNG 让纯命中多约 1.2–1.5 ms（普通）和 5 ms（分页）**。这是本改动的已知代价，不是噪声，报告不把它藏掉。

逐页首图（同一份捕获请求、真实渲染器直接渲染，单次）：

| 页面 | before | after |
|---|---:|---:|
| `help-normal`（825×1278） | 1,466.52 ms | 771.16 ms |
| `help-library-normal` | 1,456.93 ms | 757.35 ms |
| `help-empty`（620 高） | 952.66 ms | 508.15 ms |
| `help-long` | 936.85 ms | 511.69 ms |
| `help-max-1`（分页 1/2） | 1,402.21 ms | 749.58 ms |
| `help-max-2`（分页 2/2） | 992.67 ms | 556.34 ms |
| `help-customapi-1` | 1,437.38 ms | 745.16 ms |
| 账号 `10/11` 图库页 | 1,458.16 / 1,458.81 ms | 745.75 / 739.67 ms |
| 账号 `12` 显式空 | 1,455.47 ms | 741.36 ms |
| 账号 `13` 未映射无默认根 | 1,450.74 ms | 737.71 ms |
| 账号 `12` 空菜单 | 927.80 ms | 506.43 ms |

浏览器冷启动（进程启动到 `/healthz` 200，各 3 次）：baseline 863.00 / 1,104.66 / 1,109.13 ms，after 1,124.33 / 1,109.84 / 1,121.21 ms；中位变化在 1.5% 内，说明本轮改动不影响浏览器冷启动。冷启动与首次出图分开记录，不把 1.1 s 启动时间算进 `help_first`。

客户端固定成本（同一台机器、10 次中位）：请求 HTML 的 `json.Marshal` 4.25 ms；最终帮助 PNG 的 Go `png.Decode` 121.26 ms（默认编码 PNG 为 136.79 ms）。本轮**没有改** `internal/render` 的整图解码校验，因此这约 120 ms 仍留在路径上；它属于“已测量但未采用”的候选，若改用 `png.DecodeConfig` 可再省，但会弱化 PNG 完整性校验，不作为本批最小改动。

### 11.4 视觉与行为验证

- 捕获 7 个帮助菜单请求（普通、图库文案、空态、长条目、2 页最大目录、自定义命令）和 5 个账号请求（10/11 图库、12 显式空、13 未映射无默认根、12 空菜单）。用最终渲染器逐页出图，再与 `6c21203` 的基线渲染器逐页解码对比：**12/12 页 `diff_pixels=0`、`max_channel_diff=0`**，尺寸从 1650×1240 到 1650×2576 全部一致。
- 真实 Tabbit 的 `TestHelpCardGeometry`：7/7 与 5/5 PASS；卡片都在视口内，分组无重叠、分组不压 notice、notice 不压 footer、无横向溢出、无未声明截断。
- 菜单矩阵：普通 5 组/17 条；最大目录第 1 页 4 组/18 条、第 2 页 2 组/6 条，页脚 `1/2`、`2/2` 正确；自定义命令页含且仅含一条 `#图片指令`（18 条）；图库文案页不含该命令；账号 10/11 含 18 条与图库 notice，账号 12/13 为 17 条且无 `#图片指令`，notice 为账号级“没有可用表情素材”；空菜单 0 组。
- 渲染失败文本降级：`TestAccountLibrariesThroughOrdinaryConfigAndFakeOneBot` PASS；失败夹具下帮助只发一条完整文字菜单，带 `【音无帮助】`、分组与账号 notice，不夹带图片，也不保留“默认构建无真实素材”等过期文案。
- 新增常驻浏览器回归：`TestChromedpSmoke` 在首张默认编码卡之后，用同一张卡加一段不可见注释跨过 1 MiB 阈值，再走快速编码，逐像素比较两张解码图；本次 Tabbit 下默认 5,989 B、快速 10,263 B、像素一致。该断言只在显式设置 `RENDER_SMOKE_CHROMIUM` 时运行，不会把真实浏览器塞进普通单测。

### 11.5 证据、代价与未测边界

目录：`[workspace]\音无\verification-logs\help-first-20261118`

| 文件 | 内容 |
|---|---|
| `raw/dump-html/render-001-*.html` | 基线 `help_first` 的 3,111,104 B HTML |
| `logs/renderer-18100-stage.log` / `renderer-18101-stage.log` | 默认编码与快速编码的阶段 JSON |
| `raw/probe-*.json`、`cards/probe-*.png` | 7 个控制变量实验与像素对照图 |
| `raw/before-help-first-n10.json` / `after-final-help-first-n10.json` | 端到端 `help_first` 原始样本 |
| `raw/before-help-hits-n10.json` / `after-final-help-hits-n10.json` | 首次端到端命中/回归样本；`raw/hits-*-r1/r2.json` 为交替复测 |
| `raw/browser-cold-start.json` | 冷启动 3+3 次 |
| `raw/help-cases.json`、`help-account-cases.json` | 12 页捕获请求 |
| `cards/before-*`、`cards/after-*` | 12 页 PNG 与逐页像素对照 |
| `raw/help-geometry.json`、`help-account-geometry.json` | 真实浏览器几何 7+5 页 |
| `raw/help-matrix.json`、`help-account-matrix.json` | 菜单/页脚/notice 矩阵 |
| `raw/pixel-compare.json` | 12 页 `diff_pixels=0` 汇总 |
| `logs/help-fallback-e2e.log` | 渲染失败文本降级 |
| `logs/logier-package-tests.log`、`go-render-tests.log` | 包级测试 |
| `tools/*` | 探针、像素对比、菜单矩阵与客户端成本工具（仓库外） |

未测/代价：

- PNG 变大 32–34%，首次出图和缓存的发送字节都变大；fake sender 不产生真实 OneBot 上传延迟，**3.18–3.80 MB 在真实 QQ 的上传/压缩表现未测**。缓存命中多 1.2–6.5 ms 是实测代价。
- 只用了 Tabbit 1.21.21.0；本机没有可用 Edge，没有跨浏览器逐字节比较。
- 没有跨请求复用静态素材，没有改渲染协议，没有预渲染，没有把 PNG 命中算成首次完整渲染。
- n=10、并发 1、暖浏览器、单机；p95 只是 10 个样本的指示值，不是尾延迟保证。
