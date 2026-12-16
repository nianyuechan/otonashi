# 签到 / 今日运势单次回复耗时与截图编码对照（2026-11-19）

## 结论

- 本轮唯一采纳的候选：**请求 HTML ≥ 32 KiB 时使用无损 `optimizeForSpeed` PNG 编码**（`go-render/internal/renderer/screenshot.go`，原阈值 1 MiB）。签到（58,960 B HTML）与运势（56,500 B）因此进入快速编码；很小的文档仍走默认编码。
- 基线是上一轮验收的 `b5fb74e19fa9a386a8085622e09ca5e47d8dcee0`，测量时工作区 clean。被测二进制标识以各轮运行 meta 的 `renderer_sha256` 为准：基线 12 轮一致为 `9e06cdd5a5bf390c26c2294fc6bac6bff876baf17647c9e2660c2b5d1fae308e`，候选为 `76f7d02a4ca217bf799c1e9c369295c2f28197c49a3a8686680c4e6916c78005`，最终 HEAD 为 `b1ea3251e1e5f521a49ef970a48da2b3d91913047a4842ce6acdf7e9aa6acdab`。本机 Go 构建不具备字节级可复现性（同一源路径、同一 SHA 重建也会得到不同哈希），因此不用跨构建的哈希相等性作证据；候选与基线的差异只有阈值与注释，由 `tools/candidate-fastpng32.patch` 固定。
- 结果：首签首帧 −49.5% / −51.6%，重复签到 −47.5% / −55.4%，今日运势 −55.9% / −61.4%（两轮中位数）。改善远大于轮间波动（同一二进制两轮首签差约 0.2%，重复签到差约 5%）。
- 代价：签到 PNG +42.2%、运势 PNG +50.3%，OneBot 帧约 1.46 MB → 2.08 MB；发送探针中位只多约 5–13 ms。帮助卡（≥1 MiB，原本就走快速编码）字节不变，混合负载中帮助页没有回退。
- 渲染并发槽保持两槽共享池，卡片像素、尺寸、配图选择、状态、权限与文字降级行为均未改；8 MiB 补拍与 SDK 文字降级规则原样保留。

## 测量方法

复用 `Otonashi/internal/app/perf_e2e_test.go` 与 `scripts/Measure-OtonashiE2E.ps1`，渲染器用 `-tags renderstage` 构建并设置 `OTONASHI_RENDER_STAGE_TIMING=1`，阶段日志落到各 run 的 `logs\<label>\<label>-renderer.stderr.log`。

固定夹具：

- 场景：`sign_first`（每样本全新 app+临时 SQLite）、`sign_repeat`（暖机先完成当日首签，再逐样本发同一条命令）、`fortune_first`（每样本全新 app）；混合对照为 `help,sign` 与 `help,fortune`，后到的命令 +300 ms。
- 每个样本只发一条业务命令，账号 10、用户 4002/4003，期望恰好 1 次渲染、1 张图片回复、1 个 At。
- 日期固定 `2026-11-19 10:00 +08:00`，签到/运势的随机源固定为 `n/2`，因此同一 HTML 在基线与候选之间逐字节一致，像素与字节都可直接对比。首轮 `base-*` 运行仍是随机卡片，只作初步定位，不进入 A/B 结论。
- 素材为内置本地 `sign-illustration.jpg`（40,248 B）经 data URI 内联，无网络请求；临时 SQLite、回环 fake OneBot、Tabbit 1.21.21.0、DPR 2、渲染并发 2、应用渲染并发 2。
- 暖机（含浏览器启动、页面预热、首签状态准备）全部在计时区间之外；每轮 10 样本 × 3 场景，混合每轮 8 批，基线与候选按 r1、r2 交替执行。

计时口径：`first_reply_ms` 从入站写入开始到 fake OneBot 收到第一条帧；`last_send_return_ms` 是发送调用返回；`render_queue_ms`/`render_exec_ms` 来自渲染器 histogram（`render_service_ms = 排队 + 执行`，`exec = service − queue`）；截图等阶段来自 renderstage 日志。阶段日志按 worker 归属：一个 worker 同时只跑一个 job，job 记录前的阶段行属于该 job；单命令运行剔除每个场景的 1 次暖机渲染，混合运行剔除全局帮助暖机。

## 第一批：单次请求的主要开销

中位数（毫秒），基线两轮：

| 场景 | 首条收帧 | 发送返回 | 渲染排队 | 渲染执行 | 截图阶段 | 非渲染残差* |
|---|---|---|---|---|---|---|
| sign_first r1 | 588.7 | 592.2 | 0.0 | 498.7 | 426.7 | 87.5 |
| sign_first r2 | 587.6 | 589.3 | 0.0 | 495.0 | 440.9 | 92.0 |
| sign_repeat r1 | 558.9 | 561.2 | 0.0 | 483.7 | 426.7 | 77.7 |
| sign_repeat r2 | 586.5 | 589.0 | 0.0 | 506.9 | 440.9 | 79.4 |
| fortune_first r1 | 551.7 | 553.2 | 0.0 | 500.2 | 439.5 | 52.1 |
| fortune_first r2 | 581.5 | 583.1 | 0.0 | 526.0 | 465.2 | 55.5 |

\* 非渲染残差 = 首条收帧 − 排队 − 执行，含分发、存储、配图、模板、渲染 HTTP 交换、base64 与 WebSocket 帧写入。截图阶段按 HTML 归类统计，`sign_first` 与 `sign_repeat` 合并为 sign 类（每轮 20 个计时样本），因此两行列同一组阶段中位数。

- **截图阶段是主要开销**：签到约占渲染执行 86–89%，运势约占 88%。`document_stable`（解码）只有约 21–27 ms，`content_set` 约 22–28 ms，说明瓶颈在光栅与 PNG 编码，而不是素材解码或模板。
- 存储 / 配图 / 模板不占显著时间。临时探针（`plugins/logier` 内临时测试，源码存于证据目录 `tools/zz_prerender_probe_test.go`）：签到模板中位约 1 ms、运势模板 <1 ms、内置配图近 0 ms（进程内缓存）、SQLite `Set`/`Get` 中位 <1 ms（300 次）。发送探针（同 app 再发同一图片）基线中位约 10–17 ms。
- 因此候选只针对截图编码，不改存储、配图、模板、发送或池结构。

## 第二批：普通 PNG 与快速无损 PNG 的端到端对照

同一 HTML、同一浏览器、同一 harness，基线与候选交替各两轮；表中为首条收帧中位数（毫秒）与变化比例：

| 场景 | 基线 r1 | 候选 r1 | Δ% | 基线 r2 | 候选 r2 | Δ% |
|---|---|---|---|---|---|---|
| sign_first | 588.7 | 297.2 | −49.5% | 587.6 | 284.7 | −51.6% |
| sign_repeat | 558.9 | 293.4 | −47.5% | 586.5 | 261.6 | −55.4% |
| fortune_first | 551.7 | 243.3 | −55.9% | 581.5 | 224.2 | −61.4% |
| 混合 sign（+300 ms） | 805.1 | 324.2 | −59.7% | 660.0 | 317.3 | −51.9% |
| 混合 fortune（+300 ms） | 578.1 | 273.8 | −52.6% | 596.4 | 287.0 | −51.9% |
| 混合 help（sign 组） | 2,136.3 | 2,130.2 | −0.3% | 2,335.0 | 2,205.3 | −5.6% |
| 混合 help（fortune 组） | 2,365.5 | 2,004.6 | −15.3% | 2,446.6 | 2,144.9 | −12.3% |

混合负载中帮助页没有回退；fortune 组帮助更快是后到的运势更早释放渲染槽，帮助首帧不是独立优化目标。

截图阶段（中位，毫秒）：签到 426.7 / 440.9 → 140.3 / 129.1，运势 439.5 / 465.2 → 115.2 / 105.2；混合签到 484.5 → 158.4，混合运势 456.2 → 134.1。

字节与发送代价：

| 卡片 | 基线 PNG | 候选 PNG | Δ | 基线 OneBot 帧 | 候选 OneBot 帧 | 发送探针基线 | 发送探针候选 |
|---|---|---|---|---|---|---|---|
| sign_first | 1,097,446 | 1,560,016 | +42.2% | 1,463,441 | 2,080,201 | 13.7 / 16.8 ms | 26.3 / 27.2 ms |
| sign_repeat | 1,103,427 | 1,565,933 | +41.9% | 1,471,414 | 2,088,090 | 12.3 / 12.8 ms | 20.1 / 16.3 ms |
| fortune_first | 860,565 | 1,293,474 | +50.3% | 1,147,597 | 1,724,809 | 9.9 / 9.8 ms | 14.9 / 15.4 ms |

截图阶段省下约 290–330 ms，发送只多约 5–13 ms，**截图提速没有被发送成本抵消**，端到端首帧改善成立。

## 业务与图像验证

- 代表卡片尺寸保持签到 1600×1440、运势 960×1400（DPR 2）；基线与候选 6 组代表 PNG 解码像素 `diff_pixels=0`（`pixel\r1-*.json`、`pixel\r2-*.json`）。
- `sign_first`/`fortune_first` 在确定性夹具下同场景 10 个样本 PNG 逐字节一致，harness 的确定性断言通过；`sign_repeat` 暖机是首签卡、样本是复签卡，二者按设计不同。
- 状态：首签样本后 `days=1, favor=gain=6, last_date=2026-11-19`；重复签到 10/10 样本 `days/favor/last_gain` 全部不变（报告内 `state` 字段），渲染次数恒为 1，无重复发送、无 drop。
- 8 MiB 补拍与文字降级规则未改：`TestCaptureScreenshotBudgetFallback`、`TestFastPNGFallsBackToNormalWhenOversize`、`TestFastPNGForLargeDocumentRetriesNormalCaptureWithSlightlyReducedMaxAge` 等仍然通过；签到/运势快速 PNG 约 1.29–1.57 MB，低于 8 MiB，不发生补拍。
- 应用层 e2e 渲染降级由 `Verify-All.ps1 -Level Full` 一并验证；本测量只覆盖 fake OneBot 与本地浏览器，未验证真实 QQ 上传或生产机延迟。

## 勘误（针对 2026-11-18 帮助池报告）

1. 上一轮 `pool1` 表格里的 **−13.1% / −11.9%** 是相对 **sequential-p2 首帧** 的跨方案对照；**同池两槽对照**（sequential-p1 vs overlap-p1）应为 **−4.0% / −12.1%**。两组数字都保留，不能混用为同一结论。
2. `pairsign` 两页帮助在每次请求里**只在第一页带一个 At**，第二页没有 At；原文只写“每个请求一个 At”容易引起歧义。
3. 双池工作集按**两棵进程树峰值之和的上界**引用（约 1.9–2.3 GiB），不是实测叠加峰值，也不是槽位数换算。
4. 历史报告与原始数据原样保留：`verification-logs/otonashi-help-pool-20261118/`，本轮不改写。

## 最终 HEAD 复核

- 提交后用最终 HEAD 重新构建渲染器，按同一 harness 再跑一轮：首签 278.7 ms、重复签到 271.6 ms、运势 252.4 ms（首条收帧中位），混合签到 341.1 ms、同组帮助 2,055.2 ms，与候选两轮结果一致；最终 HEAD 的 3 组代表卡片与基线解码像素仍为 0 差异（`pixel\final-*.json`）。
- 四模块 Full 门禁在最终 clean HEAD 通过（exit 0）。

## 证据与复现

- 证据目录：`[workspace]\音无\verification-logs\otonashi-sign-fortune-latency-20261119\`
  - `rounds\det-*.json`：12 轮正式 A/B 原始报告；`rounds\base-*.json`：首轮随机卡片的初步定位（不用于 A/B 结论）。
  - `logs\<label>\`：harness 与渲染器 stdout/stderr（含 renderstage 阶段行）。
  - `png\`：代表 PNG，按内容寻址硬链接去重；`pixel\`：解码像素对比；`analysis-det.json`：汇总与对照计算；`tools\`：运行脚本、候选补丁、探针源码、分析脚本。
- 复现：用最终代码构建 `-tags renderstage` 渲染器，执行 `tools\run-case.ps1`（内部调用 `scripts/Measure-OtonashiE2E.ps1`），再用 `tools\analyze.py` 汇总。
- 限制：固定素材与固定随机源让卡片可比，但不代表所有配图尺寸；真实 OneBot 上行带宽、真实生产机负载未测。
