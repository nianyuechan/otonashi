# Otonashi 帮助渲染池容量测量（2026-11-18）

## 结论

共享渲染池并发 1、2、3、4 没有任何一组同时通过“两页帮助净收益”和“签到/运势不回退”门槛，因此**渲染池容量本身不能解决两页帮助并行与签到/运势延迟之间的取舍**。

独立帮助渲染池能把两页帮助首帧压低 24.5%–36.0%，并让签到、运势在 +300 ms 到达时不再回退；但它需要再启动一个完整 renderer，帮助池单独峰值 1117.6 MB、14 个进程、启动到健康 1.98 s，合计峰值约 1.73–1.87 GB，对比当前生产 1.09 GB，资源门槛不通过。

最终决定：**保留当前生产实现（sequential、共享池 2）**；不修改共享池配置，不把独立帮助池带入生产。候选调度代码与独立池路由代码只保留在测量 worktree，不进入主仓库；主仓库只提交测量夹具和本结论。

## 仓库与测量口径

- 主仓库：`[workspace]\音无\音无`，起点 `master` / `11ad0c55c9a51e83f1234d4b0ce41288355dbe10`，工作区 clean；本轮未 push/amend/reset/git clean。
- 构建：当前 HEAD 的 `go-render`，`-tags renderstage`，输出 `renderer-rs-11ad0c5.exe`，16,373,248 B，SHA-256 `8D7F2E32455672B02ED8C153D9CD6716B63433E0462705D300F4CDCF9576F67B`。
- 启动参数：`-concurrency {1..4} -queue-size 64 -max-timeout 30s -body-limit 4194304`。
- 固定夹具：`scripts\Measure-OtonashiE2E.ps1` + `Otonashi\internal\app\perf_e2e_test.go`，浏览器 Tabbit 1.21.21.0、DPR 2、快速无损 PNG、8 MiB 补拍、HTML 菜单、fake OneBot v11 WebSocket。
- 每个普通场景 10 个样本；`mixed`/`c2`/`pairsign` 为 8 批。每配置每场景至少两轮，r1 正序、r2 反序。
- 共享矩阵 2 策略 × 4 池 × 2 轮 × 8 场景 = 128 run；独立池矩阵 8 场景 × 2 轮 = 16 run。原始 JSON、阶段日志、PNG、资源采样均在证据目录。

## 共享池结果

对比基线是同一轮的当前生产 `sequential-p2`；负值表示比生产快。百分比取每轮中位数，未把不同轮次拼成合并样本。

| 池 | 轮 | 帮助首帧 | 帮助收齐 | 单页帮助 | 暖缓存 | 单独签到 | 单独运势 | 签到 +300ms | 运势 +300ms |
|---|---|---|---|---|---|---|---|---|---|
| 1 | r1 | -13.1% | -12.8% | +7.1% | -9.4% | -6.8% | -4.2% | **+203.1%** | **+175.3%** |
| 1 | r2 | -11.9% | -12.5% | -6.8% | -4.6% | -0.9% | +14.4% | **+148.4%** | **+198.6%** |
| 2 | r1 | -17.8% | -17.6% | +4.8% | -3.8% | -1.5% | -0.4% | **+92.2%** | **+121.8%** |
| 2 | r2 | -25.3% | -25.3% | -0.2% | +11.6% | +2.3% | -0.3% | **+62.8%** | **+100.6%** |
| 3 | r1 | -23.3% | -23.1% | +1.7% | -7.7% | -1.0% | -1.6% | **+9.9%** | +3.4% |
| 3 | r2 | -24.0% | -24.2% | -3.9% | +7.0% | +27.1% | +0.4% | **+19.5%** | **+20.8%** |
| 4 | r1 | -28.0% | -27.6% | -0.8% | -20.2% | +0.3% | +3.1% | +4.6% | **+10.2%** |
| 4 | r2 | -30.5% | -30.8% | -1.5% | +5.8% | +5.5% | +3.0% | -12.9% | +6.7% |

关键读数：

- 池 1 的“帮助 -13%”不是 overlap 的收益，而是池 1 的 sequential 基线本身比生产池 2 慢；同池 overlap vs sequential 只有 r1 -4.0%、r2 -12.1%，第二页仍在排队。
- 池 2 的两页帮助确实快 17.6%–25.3%，但签到/运势 +300 ms 到达时，命令在帮助两页占满两个槽后排队，首条回复回退 62.8%–121.8%。
- 池 3/4 的排队已基本归零，但回退没有消失：`analysis-extra.json.stage` 显示 +300 ms 场景 queue median 为 0，签到 render median 从 ~570–580 ms 升到 ~645–816 ms，最大 1518 ms。增加槽位只是把等待从队列转移到 CPU/浏览器并发竞争。
- 因此共享池 1–4 全部失败：p1/p2 是排队型回退，p3/p4 是 CPU 竞争型回退。

绝对回退（中位数）：

| 配置 | 签到 +300ms r1/r2 | 运势 +300ms r1/r2 |
|---|---|---|
| overlap p1 | 2156 / 1928 ms | 1774 / 1851 ms |
| overlap p2 | 1367 / 1264 ms | 1430 / 1243 ms |
| overlap p3 | 781 / 928 ms | 667 / 749 ms |
| overlap p4 | 744 / 676 ms | 710 / 661 ms |

## 独立帮助池结果

候选装配在测试中注入两个 renderer 地址：主 renderer 18600，帮助专用 renderer 18750；帮助插件通过 SDK `Renderer` 接口路由到独立 client，签到、运势和其他插件继续使用主 renderer。该路由只存在于测量 worktree，未提交生产。

独立池 16 run 的结果（对比同一轮 `sequential-p2`）：

| 指标 | r1 | r2 |
|---|---|---|
| 两页帮助首帧 | 1261 ms（-36.0%） | 1414 ms（-24.5%） |
| 两页帮助收齐 | 1297 ms（-35.5%） | 1460 ms（-24.3%） |
| 单页帮助 | 964 ms（+0.8%） | 1014 ms（-1.0%） |
| 暖缓存 | 72 ms（-4.8%） | 82 ms（+21.8%，+14.7 ms） |
| 单独签到 | 613 ms（-0.9%） | 598 ms（+4.3%） |
| 单独运势 | 583 ms（+1.0%） | 533 ms（-4.0%） |
| 签到 +300ms | 713 ms（+0.2%） | 629 ms（-18.9%） |
| 运势 +300ms | 593 ms（-8.0%） | 562 ms（-9.3%） |
| c2 两页帮助 | 1418 ms（-30.4%） | 1347 ms（-24.2%） |
| 两个帮助 + 签到：help1 | 1436 ms（-37.8%） | 1472 ms（-30.5%） |
| 两个帮助 + 签到：sign | 609 ms（-11.0%） | 625 ms（-6.0%） |

独立池确实把帮助两页并行的收益从共享池的“用签到/运势换”变成了“额外资源换”：帮助和签到/运势的延迟门槛基本都过，暖缓存只有一次 14.7 ms 的绝对抖动（另一轮反而快 3.7 ms），不构成稳定回退。

但资源代价明确：

| 项目 | 当前共享池 2 | 独立帮助池 |
|---|---|---|
| 帮助/混合峰值工作集 | 1083–1089 MB | 1.73–1.87 GB（上限相加） |
| 帮助 renderer 单独峰值 | — | 1117.6 MB，平均 849.9 MB |
| 进程数 | 14，Chrome 7 | 主池 14 + 帮助池 14；帮助池 Chrome 7 |
| 帮助池启动 | — | 健康 1.978 s；首个采样 1.22 s |
| 端口 | 18600 | 18600 + 18750 |
| CPU | 平均 108%，峰值 266% | 帮助池平均 51.3%，峰值 197.8%；主池另计 |
| 残留 | 0 | 0（帮助池停止后 0 残留、无新 profile） |

合计峰值按“主池峰值 + 帮助池峰值”的上界计算；共享池对比值为 `sequential-p2` 的 1083–1089 MB。独立池比生产高约 59%–72%，比共享池 4 的 1540 MB 仍高 12%–21%。另外，帮助池的 1.98 s 启动没有计入帮助首帧；本次矩阵让帮助 renderer 在 16 run 前保持热态，真实冷启动会把首帧推高约 2 s，除非在应用启动时并行预热，但那会抬高应用启动成本。

## 门槛判定

| 门槛 | 共享池 | 独立帮助池 |
|---|---|---|
| 两页帮助首帧/收齐两轮 ≥10% 净收益 | 池 1–4 的 overlap 均达到（p1 为基线差，见上） | 达到（-24.5%～-36.0%） |
| 签到 +300ms 无稳定回退 | 全部失败（p1/p2 排队，p3/p4 CPU） | 达到（+0.2% / -18.9%） |
| 运势 +300ms 无稳定回退 | 全部失败 | 达到（-8.0% / -9.3%） |
| 单页、暖缓存、单独签到/运势 | p2/p3/p4 有不同项失败 | 单页/单独签到/运势达标；暖缓存一次 +14.7 ms 抖动，按严格 5% 记为失败但不稳定 |
| PNG 字节/尺寸/像素一致 | 45 个场景对全部 equal；160 张图 0 mismatch | 6 个场景对全部 equal；页 1/2 SHA 与生产一致 |
| 渲染错误/降级/丢弃/超时 | 128 run，372 calls/配置，0 失败/0 降级/0 丢弃 | 16 run，372 calls，0 失败/0 降级/0 丢弃 |
| 行为测试（single-flight/取消/Stop/panic/二页失败） | `plugins/logier` 测试全过（42.0 s） | `plugins/logier` 测试全过；独立池停止/重启/超时/取消/失败隔离未执行 |
| 无显著 CPU/内存/启动增加 | 池 3/4 CPU/内存上升，但无残留 | **失败**：+59%–72% 峰值内存、+14 进程、+1.98 s 启动 |

最终：共享池 1–4 全部不通过；独立池延迟门槛基本通过，但资源门槛不通过，因此也不进入生产。没有配置或架构候选同时达到全部门槛。

## 最终落地

- 主仓库保持 `sequential`、共享池 2 的当前生产实现；不启用两页并行，不启用独立帮助池。
- 候选 `help.go`、`RenderOverrides`、双 renderer 测试装配只留在 `[workspace]\音无-pool\cand` 测量 worktree，不提交主仓库。
- 主仓库只提交本轮测量夹具（`perf_e2e_test.go` 的 pairsign/发送顺序/At 证据，`Measure-OtonashiE2E.ps1` 的 `pairsign` 模式）和本报告。
- 上一轮的 `candidate-sched.patch`、报告、原始 JSON 保留在 `[workspace]\音无\verification-logs\otonashi-help-sched-20261118`，不覆盖。

## 未执行、失败和限制

1. 未连接真实 QQ、SnowLuma、旧 Redis 或生产账号；所有发送端是 fake OneBot。
2. 独立帮助池的停止、重启、超时、取消、渲染失败隔离行为矩阵未执行；只做了路由 smoke（主 renderer 0 个 help render，帮助 renderer 15/15）和 `plugins/logier` 现有行为测试。
3. 独立池帮助首帧不含帮助 renderer 的 1.98 s 冷启动；矩阵中帮助 renderer 保持热态，启动成本单列。
4. 暖缓存 r2 +21.8% 是 14.7 ms 绝对抖动，r1 为 -4.8%；按严格 5% 记为失败，但不构成稳定回退。
5. 共享池 p4 资源采样有 2 个 PID 复用导致的 `invalid_sampling`，已排除聚合，未重跑整轮。
6. 发送探针 p95 按每轮样本计算；本报告没有把不同轮次拼成合并 p95。
7. 单轮单场景 10 样本，池 3/4 存在 worker 槽位漂移，5%–27% 的单轮抖动可能混入单页/暖缓存/单独签到读数；报告以两轮和绝对 ms 对照区分策略效应与机器噪声。

## 证据

- 证据根：`[workspace]\音无\verification-logs\otonashi-help-pool-20261118`
- 汇总：`analysis-summary.json`、`analysis-extra.json`、`dual-analysis.json`、`dual-analysis-extra.json`、`gate-evaluation.json`
- 原始 run：`rounds\{label}.json`、`rounds\{label}-meta.json`
- 日志：`logs\matrix.log`、`logs\dualhelp-matrix.log`、`logs\pixel-compare.log`、`logs\*\{label}-renderer.stderr.log`
- PNG：`png\<label>\<scenario>\page-*.png`，内容去重库 `png\_store`
- 像素比较：`pixel\pixel-*.json`、`pixel\dualhelp-*.json`
- 资源：`resource\<label>-summary.json`、`resource\startup-p{1..4}-summary.json`、`resource\dualhelp-renderer-summary.json`、`resource\dualhelp-renderer-meta.json`
- 复现脚本：`tools\run-matrix.ps1`、`tools\run-one.ps1`、`tools\run-dual-matrix.ps1`、`tools\measure-startup.ps1`、`tools\measure-help-renderer-resource.ps1`、`tools\analyze.py`、`tools\analyze_dual.py`、`tools\build_gate.py`
- 上一轮候选补丁：`[workspace]\音无\verification-logs\otonashi-help-sched-20261118\candidate-sched.patch`
