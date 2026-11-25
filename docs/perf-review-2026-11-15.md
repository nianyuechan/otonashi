# 性能评审：这个项目要不要、以及怎么优化速度（2026-11-15）

- 评审日期：2026-11-15
- 评审基线：commit `63a3ace`（`feat: add render provider registry`），收口时复核至 Q5/Q6 落地代码。
- 行号口径：`bench/internal/loadgen/` 下 `run.go`、`session.go`、`wire.go`、`metrics.go` 未改动，`config.go` 与 `loadgen_test.go` 以 Q6 收口后的行号为准。
- 范围：消息链路（reply/scan 工作负载）、存储写入链路（SQLite）、JSON 编解码热点、负载器测量方法学。渲染链路、长时稳定性、真实协议端不在本文结论范围内。
- 只读声明：本次评审未修改任何既有文件，未执行 git 写操作；未跑长耗时压测，未编译全量目标。
- 路径约定：文中所有路径均为仓库相对路径。

> **后续进展（2026-11-15，M7 批次 2）**：§B.5 的开环负载器已实现并默认启用（`-pacing open-loop`，结果 schema 升到 v2，见 `docs/adr/0007-open-loop-pacing-and-result-schema-v2.md` 与 `docs/result-schema-v2.md`）。本文的测量结论仍全部来自 v1/closed-loop 口径；开环 p99、`schedule_slip`、`dropped_backpressure` 与实测/目标 rps 对比**尚未重跑**，因此 §C 第 2 项（性能门禁）的门槛仍不能定稿。§D 第 1 项据此更新。

## 结论速览（给决策者）

1. 当前不建议以「压榨 CPU / 编解码」作为提速主线：profile 显示单核占用仅 1.67% / 4.10%、整机 1.2% / 1.9%，算力远未饱和，热点分散，端到端延迟主因不在 CPU（`docs/phase0-profile-2026-11-15.md` §2）。
2. 第一优先是修测量可信度，不是修性能：`runSteady` 是半闭环节奏（`bench/internal/loadgen/run.go:159` 与 `bench/internal/loadgen/run.go:168`），反压时自然后移降速，现有 p99 存在系统性偏乐观风险；不先改成 open-loop，任何「优化了多少」都无法被正确验证（C 节项 1）。
3. 目前证据最强、最接近端到端的收益点在存储档位：机械盘 FULL 约 9.3–11.8 提交/s vs WAL+NORMAL 约 22,411–28,708 提交/s（L7），但要按持久性要求分场景，不能默认全切 NORMAL（C 节项 3）。
4. json/v2：不改代码也已吃到收益（Go 1.27 起 v1 底层即 v2 引擎，E1）；显式迁移只多拿解码层 26.5%（struct）/42.8%（map），端到端 CPU 上界约 4.8%–5.2% / 7.7%–8.4%（A.3 的 Amdahl 估算），属中优先（C 节项 4）。
5. PGO 本机对照无稳定收益（0.985–1.082，噪声区间内），低优先；换 SQLite 驱动的收益只落在存储 CPU，最低优先（C 节项 5、6）。

本速览中的端到端数字除 L7 存储提交率外均为上界或未测，详见 D 节。

## A. 证据表

### A.1 外部证据（联网核实，原始 URL 可点开）

| # | 结论 | 来源类型 | 来源 URL | 复现方式 / 原文要点 |
|---|---|---|---|---|
| E1 | Go 1.27 起标准库 `encoding/json`（v1）底层已由 v2 实现提供；行为保留，仅错误文案可能不同；marshal 与旧实现大体持平，unmarshal 明显更快；可用 `GOEXPERIMENT=nojsonv2` 回退旧引擎（该回退预计未来版本移除）。 | 外部官方文档 | https://go.dev/doc/go1.27 | Go 1.27 Release Notes，"New encoding/json/v2 and encoding/json/jsontext packages" 一节："The `encoding/json` package is now backed by the v2 implementation."、"Marshal performance is broadly at parity with the previous implementation, while unmarshal performance is significantly faster." |
| E2 | 显式使用 `encoding/json/v2` API 时，unmarshal 相对 v1 在实验期基准上最高约 10 倍；marshaler/unmarshaler 迁移到 `MarshalerTo`/`UnmarshalerFrom` 流式接口可获得更大收益；基准明细见 jsonbench 仓库。 | 外部官方文档（Go 博客） | https://go.dev/blog/jsonv2 | 博客 "Performance optimizations" 一节："The `Unmarshal` performance of `v2` is significantly faster than `v1`, with benchmarks demonstrating improvements of up to 10x."；基准仓库链接见同节。 |
| E3 | 实验期 jsonbench 对 JSONv1、JSONv1in2（v1 API 跑在 v2 引擎上）、JSONv2 分具体类型/接口类型/RawValue 三类给出发散倍数：具体类型 unmarshal JSONv2 相对 JSONv1 为 2.7–10.2 倍、相对 JSONv1in2 为 1.1–1.3 倍；接口类型相对 JSONv1in2 为 1.8–2.6 倍。 | 外部官方基准仓库 | https://github.com/go-json-experiment/jsonbench | README "Unmarshal Performance" 三个小节（Concrete / Interface / RawValue）；注意该基准基于 Go 1.23.5 与 2025-01 实验期版本，不是 Go 1.27 标准库的最终数字。 |
| E4 | 第三方在 Go 1.27.1 上用 `-count=10` + benchstat 复现：unmarshal 五个负载形状全部更快，区间 -8.80%（深层嵌套 struct）至 -35.40%（`map[string]any`），几何平均 -13.92%；分配在多数形状上与 v1 持平，仅动态 `map[string]any` 路径从 1273 次分配降到 793 次。该来源为第三方实测，非官方发布；其绝对 ns/op 不代表本机硬件。 | 外部第三方实测（非官方，仅作方向参考） | https://stevenpg.com/posts/go-1-27-encoding-json-v2/ | 文中 "Part 2: Is It Faster?" 基准表与 geomean 行；作者注明跑在共享云容器，相对倍数可比、绝对数字不可外推。 |
| E5 | 协调遗漏（Coordinated Omission）：闭环（发一条、等响应、再发下一条）负载器在高延迟窗口会与被测端"协调"地避免采样，最严重的样本被系统性排除在分位数之外，p99 及以上被低估；开环恒定吞吐生成器按预定时间表发送，并按"本应发送的时刻"起算延迟来纠正该偏差。 | 外部权威工具文档（wrk2 README，Gil Tene） | https://github.com/giltene/wrk2 | README "A note about wrk2's latency measurement technique"："high latency responses result in the load generator coordinating with the server to avoid measurement during high latency periods."；纠正方式："measures response latency from the time the transmission *should* have occurred according to the constant throughput configured for the run." |
| E6 | Go PGO（Profile-Guided Optimization）从 Go 1.20 起支持，输入为 CPU pprof profile；截至 Go 1.22，一组有代表性的 Go 程序构建后性能提升约 2–14%；profile 必须代表真实运行行为，微基准通常不适合作为 PGO 采样来源。 | 外部官方文档 | https://go.dev/doc/pgo | 文档 Overview："As of Go 1.22, benchmarks for a representative set of Go programs show that building with PGO improves performance by around 2-14%."；"microbenchmarks are usually bad candidates for PGO profiling"。 |
| E7 | SQLite `synchronous` 档位语义：FULL(2) 在继续前用 VFS 的 xSync 把所有内容落到磁盘表面，安全但更慢，是非 WAL 模式下最常用档位；NORMAL(1) 只在最关键时刻同步，WAL 模式下 NORMAL 不会因损坏而丢库，但断电/崩溃后可能丢失持久性（事务可能回滚）；WAL + FULL 会在每次事务提交后额外同步一次 WAL，WAL + NORMAL 大多数事务期间不做同步。 | 外部官方文档（SQLite 官网） | https://www.sqlite.org/pragma.html#pragma_synchronous | PRAGMA synchronous 条目 FULL / NORMAL / OFF 三段；WAL 补充段："In WAL mode when synchronous is NORMAL (1), the WAL file is synchronized before each checkpoint … but no sync operations occur during most transactions." |
| E8 | WAL 多数场景下更快、并发更好（读写互不阻塞）、磁盘 I/O 更顺序、fsync 次数显著更少；代价是所有进程必须在同一主机（不支持网络文件系统）、存在 checkpoint 额外操作、WAL 文件需要定期回收；NORMAL 档位下只有 checkpoint 会发 I/O 屏障/同步。 | 外部官方文档（SQLite 官网） | https://www.sqlite.org/wal.html | 文档 §1 Overview 优势/劣势清单；§2.3 Performance Considerations："Writers sync the WAL on every transaction commit if PRAGMA synchronous is set to FULL but omit this sync if PRAGMA synchronous is set to NORMAL." |
| E9 | `mattn/go-sqlite3` 是 CGO 驱动：必须 `CGO_ENABLED=1` 并在路径上具备 gcc 编译器；功能扩展通过 build tags 开启；交叉编译需要配套交叉工具链。 | 外部官方仓库 README | https://github.com/mattn/go-sqlite3 | Installation / Compilation 段："*go-sqlite3* is *cgo* package … you need gcc."、"you are required to set the environment variable `CGO_ENABLED=1` and have a `gcc` compiler present within your path." |
| E10 | `modernc.org/sqlite` 是 CGo-free 的 SQLite 移植（C 源码转译为 Go）；转译核心在 CPU 密集型工作上慢于原生 C 编译版本，差距集中在字节码解释循环、B-tree 页平衡与记录构建；I/O 密集型工作两端都主要由操作系统决定。当前仓库依赖即此驱动。 | 外部官方包文档（pkg.go.dev） | https://pkg.go.dev/modernc.org/sqlite | 包描述："Package sqlite is a sql/database driver using a CGo-free port of the C SQLite3 library."；Performance 段："The transpiled SQLite core runs slower than the same C compiled natively. The gap is in CPU-bound work … I/O-bound work is dominated by the operating system either way." |

### A.2 本地证据（本地产物，只摘文件中真实存在的结论与数字）

| # | 结论 | 来源类型 | 本地产物路径 | 实测命令 / 复现方式 |
|---|---|---|---|---|
| L1 | 当前 HEAD 剖析：200 档（requested 250，actual 215.5/s）30s CPU 窗口单核 1.67%，p99 0.53ms，missing=0；400 档（requested 600，actual 436.3/s）单核 4.10%，p99 0.43ms，missing=0；两档远未饱和，无单一业务函数瓶颈，热点为 JSON 编解码与运行时调度（semawakeup/cgocall）。 | 本地实测（CPU/heap/block/mutex 剖析） | docs/phase0-profile-2026-11-15.md | 复现脚本 `bench/scripts/Invoke-Z1Profile.ps1 -Rate 250 -OutDir <目录>` 与 `-Rate 600`；原始 profile 在 `bench/env/profiles/current-2026-11-15/`（本机工作副本）。 |
| L2 | 分配集中在每事件 JSON 解码与 SDK 事件复制：200 档 `Manager.withPlugin` cum 57.15%（内含 `toSDKEvent` 19.94%、`DecodeEvent` 14.29%、`io.ReadAll` 12.96%、`cloneData` 7.64%）；400 档 `io.ReadAll` 11.98%、`toSDKEvent` 16.08%、`DecodeEvent` 14.60%。常驻 heap 2.05–2.56MB，goroutine 恒 9，无泄漏迹象。 | 本地实测（heap/分配剖析） | docs/phase0-profile-2026-11-15.md §3 | 同 L1 剖析采集流程；heap 采样带 `?gc=1` 强制 GC 后取值。 |
| L3 | 阶段零同机对照（QPC 计时、全样本入分位数）：Go 版稳态 p50 0.41–0.42ms、p95 0.83–0.86ms、p99 1.33–1.36ms；突发 500 条 p99 5.90–6.46ms。旧 Node 版稳态 p99 37.05–62.68ms、突发 p50 约 696.55–736.57ms。该倍数不是迁移完成结论：旧版承载了 Go 版尚未实现的完整 loader 行为。 | 本地实测（同批两侧对照） | docs/phase0-baseline.md §4.1、§4.2、§4.4 | `bench/scripts/Invoke-BenchScenario.ps1 -Variant go -Workload reply -Scenario steady -Rate 20 -DurationSec 60`（旧版 `-Variant old`；突发 `-Scenario burst -Count 500`）；原始快照见 `docs/evidence/` 对应 JSON。 |
| L4 | 群聊 200 目标档结果：requested 200、steady 60s，sent 10671，paired 5336，missing=0，action_errors=0，throughput_eps 152.38（分母含 grace），p50 0.2849ms、p95 0.4523ms、p99 0.7617ms、max 1.2501ms，CPU 均值 1.41%，RSS 峰值 21.43MB。该旧结果未记录 `actual_injection_eps` 字段，不能把 throughput_eps 当作开环注入率。 | 本地实测（结果 JSON） | docs/evidence/go-reply-group-200rps.json | 结果由 `bench/internal/loadgen` 写出；汇总字段计算见 `bench/internal/loadgen/metrics.go` `BuildSummary`。 |
| L5 | 群聊 600 目标档验证轮：requested 600、steady 60s，sent 26225，paired 13113，missing=0，action_errors=0，throughput_eps 374.64，p50 0.2551ms、p95 0.4165ms、p99 0.5435ms、max 1.4998ms，CPU 均值 1.78%，RSS 峰值 20.10MB。同样未记录 `actual_injection_eps` 字段。 | 本地实测（结果 JSON） | docs/evidence/go-reply-group-600rps-verified-run1.json | 同 L4；结果 schema 版本见 `bench/internal/loadgen/metrics.go` `ResultSchemaVersion`。 |
| L6 | 真实写入 200 目标 WAL+NORMAL 实验 run2（30 分钟）：日志首行 `rate=250 duration=30m0s`；收尾行 sent=377380、paired=174835、missing=13855、eps=206.9、p50 0.30ms、p95 0.51ms、p99 1.31ms、max 29407.41ms、CPU 均值 7.7%、RSS 峰值 39.9MB；尾部 8 条"读循环提前结束"WARN，连接被对端强制关闭。该轮 FAIL 于 missing 硬标准，缺失窗口与断连时间逐秒对齐；存储侧原始 stderr 未留存，store 错误/平均写延迟/慢写计数无法从现存原始数据复核。 | 本地实测（负载器 stderr 日志） | docs/evidence/go-reply-group-realwrite-200-wal-run2.json.log.err；对照结论 docs/phase0-baseline.md §9.3 | 负载器输出；四轮汇总表与逐窗口对齐见 `docs/phase0-baseline.md` §9.3。 |
| L7 | SQLite 独立基准（顺序单连接，100 提交 × 4 持久性组合 × 机械盘/NVMe 两块盘 × 2 轮，modernc 驱动）：机械盘 FULL+回滚日志 9.3–11.8 提交/s（p50 72–84ms）；WAL+NORMAL 22,411–28,708 提交/s；WAL+FULL 24.9–32.8 提交/s。NVMe 盘 FULL 298.8–314.4 提交/s；WAL+NORMAL 20,445–25,003 提交/s；WAL+FULL 1,577.7–1,681.3 提交/s。 | 本地实测（诊断工具原始输出） | docs/evidence/sqlite-diag-2026-11-15.txt | 源码 `bench/tools/sqlite-diag/main.go`；顺序单连接测量，无排队干扰；复现按该工具默认参数在两块盘上各跑两轮。 |
| L8 | 存储默认档位：代码默认 `synchronous(FULL)` + 回滚日志；仅环境变量 `YZGO_STORAGE_EXPERIMENT=wal-normal` 时切换 `journal_mode(WAL)` + `synchronous(NORMAL)`。单连接池（MaxOpenConns=1、MaxIdleConns=1）。 | 本地代码事实 | go-yunzai/internal/storage/sqlite.go:155-172（`experimentPragmas`）、go-yunzai/internal/storage/sqlite.go:122-130（`openConnection`） | 读源码确认；DSN 构造见同文件 `buildDSN`（:109-117）。 |
| L9 | 当前仓库 SQLite 驱动为 `modernc.org/sqlite v1.62.0`（纯 Go、CGO-free），间接依赖 `modernc.org/libc v1.80.1`；本机当前 `CGO_ENABLED=0`、缺 C 编译器，`go test -race` 尚未运行。 | 本地模块事实 | go-yunzai/go.mod:10,23；docs/phase0-profile-2026-11-15.md §5 | `go list -m modernc.org/sqlite`；限制记录见剖析报告 §5。 |

### A.3 本地 JSON 解码实测数字（本机 jsonbench，2026-11-15）

环境与口径：go1.27.4 windows/amd64，单核 `-cpu 1`，bench 模块 go directive 1.26.0；数字为 `-count 3` 三轮中位数，B/op、allocs/op 三轮恒定。struct 路径为两段式解码（顶层事件 + 消息段数组），对齐上游 `onebotv11.DecodeEvent` 真实路径；map 路径为直接解 `map[string]any`。payload 全部脱敏。源码 `bench/internal/jsonbench/`，对照表入口 `bench/cmd/jsonbench/`。

| payload（字节） | 路径 | ns/op | B/op | allocs/op | v2/v1 |
|---|---|---:|---:|---:|---:|
| private_message（309） | v1 struct | 5395 | 864 | 12 | — |
| private_message（309） | v2 struct | 4293 | 848 | 11 | 0.796 |
| private_message（309） | v1 map | 11165 | 2616 | 60 | — |
| private_message（309） | v2 map | 6621 | 2304 | 41 | 0.593 |
| group_message（1292） | v1 struct | 21906 | 5328 | 58 | — |
| group_message（1292） | v2 struct | 16700 | 5192 | 49 | 0.762 |
| group_message（1292） | v1 map | 30095 | 8960 | 167 | — |
| group_message（1292） | v2 map | 16095 | 7960 | 112 | 0.535 |
| heartbeat（306） | v1 struct | 6491 | 1216 | 31 | — |
| heartbeat（306） | v2 struct | 4245 | 1224 | 22 | 0.654 |
| heartbeat（306） | v1 map | 8422 | 1400 | 47 | — |
| heartbeat（306） | v2 map | 4971 | 1312 | 31 | 0.590 |

几何平均 v2/v1：struct = 0.735（v2 快约 26.5%），map = 0.572（v2 快约 42.8%）。struct 三条负载均更快；map 收益更大且分配显著下降（60->41、167->112、47->31）。唯一非严格占优是 heartbeat struct 的 B/op（1224 vs 1216，+8B），同项 allocs 31->22、ns/op 快约 35%。

复现命令（工作目录 bench 模块根）：

- `go test -p 1 ./internal/jsonbench/`（正确性）
- `go test -p 1 -cpu 1 -bench . -benchmem -count 3 ./internal/jsonbench/`（基线数字来源）
- `go run -p 1 ./cmd/jsonbench/`（对照表入口）
- `go vet ./internal/jsonbench/ ./cmd/jsonbench/`、`go build -p 1 ./cmd/jsonbench/`

边界（微基准口径，不得外推为端到端结论）：

- 本组只证明同一 payload、同机单线程下 decode 更快、分配更少，不代表端到端 p99 或吞吐提升。
- 端到端 CPU 上界（Amdahl）：profile 中 JSON 解码占比见 `docs/phase0-profile-2026-11-15.md` §2（`docs/phase0-profile-2026-11-15.md:34`：200 档 JSON 解码 cum ~18%；400 档 `json makeStructArshaler` cum 19.51%）。按该占比 X 与解码提速比 s 估算，端到端 CPU 时间下降上界：struct 路径约 4.8%–5.2%，map 路径约 7.7%–8.4%。该上界基于 cum 占比（非严格解码 CPU 分解），是 CPU 时间上界，不是 p99/吞吐承诺；实际端到端收益未测（见 D 节）。
- PGO 本机对照结论见 C 节第 5 行与 D 节；PGO profile 采集自测试基准，存临时目录（未入库）。

## B. 压测器半闭环问题的方法学审计

审计范围：`bench/internal/loadgen/` 下 `run.go`、`session.go`、`wire.go`、`metrics.go`、`config.go`。本次只读，未修改其中任何文件。

### B.1 一句话判定

`runSteady` 是「记录发送时刻 -> 同步写 WebSocket -> 按完成时刻加间隔排下一次」的半闭环节奏：一旦写路径被反压，节奏自然后移降速，延迟样本系统性偏乐观，p99 存在低估风险（`bench/internal/loadgen/run.go:159` 与 `bench/internal/loadgen/run.go:168`）。

### B.2 关键代码行与漂移机制

`runSteady` 定义于 `bench/internal/loadgen/run.go:152`：

| 行号 | 代码 | 作用 |
|---|---|---|
| `run.go:153` | `interval := time.Duration(float64(time.Second) / cfg.Rate)` | 由目标速率算固定间隔。 |
| `run.go:154` | `deadline := time.Now().Add(cfg.Duration)` | 负载窗口截止时刻。 |
| `run.go:159` | `at := time.Now()` | 每轮循环取当前时刻作为本条的发送时刻。 |
| `run.go:164` | `pushWithRecovery(ctx, session, spec, index, log, &reconnects)` | 同步推送；内部经 `session.push` 走到阻塞写。 |
| `run.go:167` | `index++` | 序号递增。 |
| `run.go:168` | `next := at.Add(interval)` | 下一次时刻锚定在「本条完成时刻 `at`」加间隔，而不是绝对时间表上的预定槽位。 |
| `run.go:169-175` | `if sleep := time.Until(next); sleep > 0 { … time.After(sleep) }` | 睡到 `next`；若本条已被反压推迟，`next` 同步后移。 |

写路径是同步阻塞的：`session.push`（`bench/internal/loadgen/session.go:309`）在 `session.go:358` 调用 `s.write(payload)`；`write`（`bench/internal/loadgen/session.go:298-304`）持 `writeMu` 互斥锁，用带 15s 超时的 context 执行 `conn.Write`。当被测端反压、套接字写缓冲堆积或单次写变慢时，`push` 阻塞时间直接计入本轮循环耗时，`at` 随之变晚，`:168` 重排出的 `next` 继续后移。

机制要点：

1. 下一次发送时刻由「本次完成时刻」推算，而不是由「绝对开始时刻 + 槽位序号」推算；反压产生的延误不会被追平，而是被节奏循环吸收为发射降速。
2. 没有任何 missed-slot / 欠账计数：延误多少槽位、实际发射速率与目标速率差多少，当前结果结构不直接记录。
3. 对比纯闭环：本实现不等回复到达才发下一条（读循环在独立 goroutine，见 `session.go:64-69`），所以它不是严格的请求-响应闭环；但同步写阻塞 + 完成时刻重排，使反压同样传导为发射密度下降，方法学上属于半闭环/完成时刻锚定，而非开环时间表。

### B.3 采样点在哪一侧

两端计时都落在负载器本机（发送侧）时钟上：

- 起点：`session.go:324` `startQPC := clockNow()`，在写入前一刻取值；`session.go:370` 把起点存入 `sentAt[seq]`，`session.go:364` 记录 `SentNS`。
- 终点：`session.go:217` `s.recordReply(text, time.Now())`；`session.go:284` `latency = clockDuration(start, clockNow())`；`session.go:294` 写入 `ReplyNS`，`session.go:295` 算出 `LatencyMS`。
- 口径：这是「负载器本机推送前一刻 -> 负载器本机解析到回复动作帧」的间隔；不含真实协议端与网络传输（口径说明见 `docs/phase0-baseline.md` §2）。
- 现有汇总：分位数由 `metrics.go:119-135` 的 `latencies` 列表排序后取线性插值（`metrics.go:100-115`）；`throughput_eps` 分母是含 grace 的墙钟（`metrics.go:168-170`）；`actual_injection_eps` 用首尾 `sent_ns` 跨度计算（`metrics.go:139-156`），但 A.2 引用的两份旧群聊 JSON 未记录该字段。

### B.4 采样侧如何叠加半闭环问题

1. 反压窗口内，同步写把后续事件逐条推迟；按完成时刻重排使该窗口的发射密度下降，本应在该窗口发出的事件没有进入队列，也没有进入延迟样本集。
2. 已记录样本的起点取推送前一刻；被推迟后实际排队/等待时间没有作为「计划延误」独立记到样本上。高延迟窗口对应的最差一批请求要么没发出去，要么其延误被节奏漂移掩盖，分位数自然偏向良好样本——与 wrk2 README 描述的协调遗漏方向一致（见 E5）。
3. 现有结果里能间接看到发射未达目标：L4/L5 的 throughput_eps 低于 requested 速率，但口径分母含 grace 且缺 `actual_injection_eps`，只能作为方向旁证，不能据此定量低估幅度。
4. 缓解因素：读循环独立、不等回复才发下一条，且重连机制（`run.go:126-139`、`session.go:86-105`）允许断连后续跑；这些不消除节奏漂移问题，只影响故障场景下的样本保留方式。

### B.5 open-loop（开环）改造设计稿（伪代码，不改动现有文件）

以下为设计稿，供后续单独立项实现；本次不修改 `run.go` 或 `loadgen` 下任何文件，也未在本机跑过开环版本。

设计目标：按绝对时间表发射，单条写失败或阻塞不改变后续槽位计划；反压以指标形式暴露，而不是被节奏循环悄悄吸收；延迟按计划时刻起算以补偿协调遗漏。

伪代码：

```text
// 1. 绝对时间基准
t0 := clockNow()                       // 单调时钟基准，全程不变
interval := 1s / targetRate
planned(i) = t0 + i*interval           // 第 i 条的预定时刻，与本次写是否完成无关

// 2. 调度循环：槽位驱动，不等待上一条写完成
for i := 0; i < plannedCount; i++ {
    slot := planned(i)
    now := clockNow()
    slip := now - slot
    if slip > missThreshold {
        missedSlots++                  // 欠账：错过的槽位计数，不追发、不后移计划表
    }
    scheduleSlip.observe(slip)         // 调度偏移分布（均值/p95/p99/max）

    // 3. 写路径非阻塞化：有界管道 + 写 goroutine；单条写超时/失败计入指标
    select {
    case writeQueue <- job{index: i, planned: slot, payload: build(i)}:
        queuedDepth.observe(len(writeQueue))
    default:
        droppedDueToBackpressure++      // 队列满：丢弃并计数，不得阻塞调度循环
    }

    // 4. 睡到下一个槽位；用绝对时刻，不用“完成时刻 + interval”
    sleepUntil(planned(i+1))
}
drainGracePeriod()                      // 保留现有 grace 等待回复
```

写侧与指标约定：

- 写 goroutine 从 `writeQueue` 取任务执行 `conn.Write`；写阻塞时长单独记录为 `write_blocked_ms` 分布，队列深度记录 `queue_depth_max`，写失败/超时计入 `write_errors`，反压事件计数 `backpressure_events`。
- 延迟样本起点改用计划时刻 `planned(i)`（wrk2 方式，见 E5），终点仍取负载器本机解析到回复帧的时刻；未按计划发出的槽位进入缺失/丢弃统计，而不是从分母里悄悄消失。
- 反压暴露原则：调度循环绝不因单条写失败、队列满或写超时而推迟后续槽位；积压只能体现在队列深度、写阻塞时长、丢弃计数与 slip 指标上。

新增/扩展进结果结构（`Summary`/`Result`，schema 版本需相应升级）的指标：

| 指标 | 含义 |
|---|---|
| `target_rps` | 目标速率（命令行参数，原值保留）。 |
| `planned_count` | 计划发射槽位总数。 |
| `sent_count` | 实际写入成功的事件数。 |
| `dropped_backpressure` | 队列满/反压丢弃计数。 |
| `missed_slots` | 错过预定时刻阈值以上的槽位数（欠账计数）。 |
| `achieved_rps` | 实测发射速率 = sent / 负载墙钟，与目标速率并列展示。 |
| `schedule_slip_ms`（mean/p95/p99/max） | 实际发射时刻相对计划时刻的偏移分布。 |
| `write_blocked_ms`（分布） | 单条 WebSocket 写阻塞时长。 |
| `queue_depth_max` | 写管道最大深度。 |
| `backpressure_events` | 触发反压/丢弃的事件计数。 |

实现边界与注意事项：

- WebSocket 单连接写仍受互斥锁与内核缓冲约束；开环前提是写路径可排队、可超时丢弃，不能让调度 goroutine 阻塞在 `conn.Write` 上。
- 计划表可按固定时长窗口生成；若需要变速负载，需额外的到达模型设计，不在本稿范围内。
- 改造后新旧结果口径不同：延迟起点、缺失定义、速率口径都会变，历史 JSON 不可直接与开环结果并排比较，需在结果中保留 schema 版本与负载模型标注。

## C. 加速项排序表

排序原则：先修测量可信度，再建防回退门禁，最后做有证据支撑的存储/编码优化。每项注明能改变什么与不能改变什么。

| 排序 | 项 | 预期收益 | 实施成本 | 风险 | 能改变什么 / 不能改变什么 | 排序建议 |
|---|---|---|---|---|---|---|
| 1 | open-loop 基线修订（见 B.5） | 让 p99、缺失数、实测速率在反压场景下不失真；后续所有优化结论有可信基线。不直接提升被测端性能。 | 中：负载器调度循环改造、写路径排队化、结果 schema 升级、历史口径标注；需补开环回归测试。 | 改造后口径变化，历史数字不可直接对比；写路径排队化引入队列/丢弃语义，需定义丢弃与缺失的判定。 | 能改变测量偏差与决策依据；不能改变被测端的 CPU、锁、队列任何一项实际表现，也不能把现有 p99 直接改成开环数字。 | 最高优先。测量不可信时，其余优化项的收益都无法被正确验证。 |
| 2 | 性能门禁（regression gate） | 在 CI/验收脚本中固化关键指标门槛（如稳态 p99、missing=0、action_errors=0、CPU/RSS 上限），防止后续改动悄悄回退。 | 低到中：依赖现有基准脚本与结果 JSON 字段；阈值需先由可信基线（项 1）确定。 | 阈值过紧会误报、过松形同虚设；单机波动可能导致门禁不稳定，需要多轮取数留余量。 | 能改变变更评审的自动化兜底；不能替代 profiling 定位，也不能在基线失真时给出正确门槛。 | 紧随项 1；2026-11-15 已落地 `bench/internal/gate` + `bench/cmd/bench-gate`（默认阈值与首份基线见 §D 第 1 项）。 |
| 3 | 存储档位化：FULL -> WAL+NORMAL 按场景分级 | 本地 diag 证据最强：机械盘 FULL 9.3–11.8 提交/s，WAL+NORMAL 22,411–28,708 提交/s（L7）；写提交吞吐与写延迟可大幅改善。 | 低：代码已有实验开关（L8），档位化即把开关升级为按部署场景配置的显式选项；需补持久性说明与 checkpoint 策略。 | WAL+NORMAL 在断电/崩溃后可能丢失最后未 checkpoint 的事务（E7、E8）；WAL 要求同主机、需关注 `-wal` 文件回收；快速重启竞争需评估。 | 能改变存储提交吞吐与写路径延迟；不能消除机器级 IO 停滞导致的断连/缺失（L6 主因未闭合），不改变消息链路 CPU/锁结论。 | 高优先，但必须按持久性要求分场景选择档位，不能默认全量切 NORMAL。 |
| 4 | json/v2 迁移（显式使用 `encoding/json/v2`） | 本机 jsonbench 实测：struct 路径 v2/v1 geomean 0.735（快约 26.5%）、map 路径 0.572（快约 42.8%），map 路径分配显著下降（A.3）；剖析显示 JSON 解码是主要分配/热点之一（L1、L2）。端到端 CPU 上界见 A.3 Amdahl 估算，端到端实测未做。 | 中：除调用点迁移与行为差异核对（字段大小写敏感、nil 集合序列化、`time.Duration` 默认表示、重复字段名/非法 UTF-8 报错等，见 E1 迁移说明）外，本机实测到两项真实改动量：(a) `encoding/json/v2.Unmarshal` 与 `encoding/json/jsontext.Value` 被 stdversion 标记为 go1.27 引入，而 bench/go.mod 是 `go 1.26.0`，`go build`/`go test` 能过但 `go vet` 报 `requires go1.27 or later (file is go1.26)`，需在引用 v2/jsontext 的文件顶部加文件级 `//go:build go1.27`（本次即如此处理，未改 go.mod）；(b) v2 不会填充 `json.RawMessage`（普通 `[]byte` 被当 base64 字符串解），原始消息段须换成 `jsontext.Value`（v2 体系等价 RawMessage，v1/v2 均可填充）。可用 `DefaultOptionsV1()` 分两步迁移。 | 静默行为差异可能导致字段丢失或配置解析失败；marshal 在部分形状上持平甚至略慢；收益高度依赖负载是解码密集还是编码密集。 | 能改变 JSON 编解码 CPU 与分配；不能改善网络读写、调度阻塞或存储 fsync；在 Go 1.27 下 v1 调用已走 v2 引擎（E1），不显式迁移也已吃到底层引擎收益。 | 中优先；按 A.3 实测方向，先在解码密集的热点调用点分批迁移。 |
| 5 | PGO（profile-guided optimization） | 本机 jsonbench 对照为负面结果：count 1 采集 CPU profile（47.5KB，存临时目录未入库）后 `-pgo=<profile>` 复跑，PGO 相对基线的单路中位数提速比落在 0.985–1.082（仅 GroupV1Struct 0.985 略慢，其余 1.018–1.082），落在单机噪声区间，无可观测的稳定 PGO 收益；v2/v1 结论在 PGO 前后不变（struct 0.727、map 0.574）。判定依据：解码热点在预编译 stdlib 内部，PGO 只重编本模块薄封装层，无法优化 stdlib 解码函数。官方 2–14%（E6）针对用真实二进制 profile 的应用级优化；本次是测试级 profile + stdlib 未重编，结论只对本工作负载成立。 | 低：测试内 profile 采集 + 构建链接；若要接入真实发布流程，需补代表性线上 profile 采集与合并流程。 | 本机当前 CPU 占用极低（L1：单核 1.67%/4.10%，整机 1.2%/1.9%），热点分散；profile 不具代表性时收益有限，微基准不适合做 PGO 采样（E6）；本模块薄封装层可优化空间小。 | 能改变编译器对本模块代码的优化布局；不能重编 stdlib、不能消除解码热点本身，不能替代算法/数据结构优化，不改变延迟口径与存储瓶颈。 | 低优先；本机测试级对照未观测到收益，真实二进制 PGO 增益未测（见 D 节）。 |
| 6 | 换 SQLite 驱动（modernc <-> mattn） | 若转向 CGO 的 mattn 驱动，CPU 密集型存储计算（解释循环、B-tree、记录构建）可能接近原生 C 速度（E10、E9）；当前 modernc 转译核心在这类工作上慢于原生 C。 | 中高：引入 CGO 工具链依赖（本机当前 `CGO_ENABLED=0`、缺 C 编译器，L9），跨编译/打包流程要改造；驱动行为与扩展兼容性需回归。 | CGO 工具链门槛、交叉编译复杂度；不同驱动对扩展/DSN 支持有差异；本机若仍无 C 编译器则无法落地。 | **收益只落在存储 CPU 上**：I/O 密集型工作两端都主要由操作系统决定（E10），换驱动不改变 fsync/盘瓶颈，不改变端到端延迟结论，也不解决 L6 的断连/缺失问题。 | 最低优先；先确认存储 CPU 是否真为瓶颈，再评估是否值得引入 CGO 依赖。 |

## D. 未验证清单

以下内容本次未测或未从可访问来源核实，不得在其他文档中写成结论：

1. open-loop 版本已实现（M7 批次 2，默认 `-pacing open-loop`）。2026-11-15 补了一次 **10 秒短窗**本机回环实测（200 rps / steady / reply）：sent 2000、missing 0、action_errors 0、dropped_backpressure 0、achieved_rps 200、p99 1.563ms、schedule slip p99 1.448ms，归档 `docs/evidence/go-reply-openloop-200rps-10s-v2.json`，并由 `bench-gate` 默认阈值验真（exit 0；`-max-p99-ms 1` 验真 exit 1）。仍**未做** 15/30 分钟长窗与多轮稳定性；单轮 10 秒数字不得外推为长时承诺。
2. 未做跨架构、跨机器的 p99 对比：现有数字全部来自单机回环（Windows 10.0.19045 x64，20 逻辑核），不能外推到其他机器、架构或真实网络环境。
3. JSON 端到端收益未测：A.3 是解码微基准，只覆盖同机单线程 decode；消息链路上 v1/v2 的端到端延迟、CPU 与分配未做对照。A.3 的 Amdahl 上界（struct 约 4.8%–5.2%、map 约 7.7%–8.4% CPU 时间下降）基于 profile cum 占比推算，不是实测端到端数字，不得当作 p99/吞吐承诺。
4. 「分配少 29%」「显式 v2 API 再快 1.5–2.3 倍」未在可访问官方来源核实，且本机实测口径与之不同：本机 jsonbench 实测 struct 快约 26.5%（0.735）、map 快约 42.8%（0.572），分配确实下降，但 struct 路径仅 1–9 个 allocs/op 的差、map 路径分配降幅更大，29% 这个具体数字不能写成已证实；13.9% geomean 亦仅第三方复现口径（E4）。官方发布材料只给定性表述（marshal 持平、unmarshal 显著更快）与实验期最高约 10 倍区间（E1、E2、E3）。
5. 驱动替换未实测：modernc 与 mattn 未在本机跑对照基准；驱动切换对存储 CPU 的实际影响、对端到端指标的影响均无本地数据。
6. PGO 对真实二进制（非测试 profile）的增益未测：本次 PGO 对照基于测试基准采集的 profile，stdlib 未被重编，测试级对照无可观测稳定收益；生产/真实二进制上的 PGO 收益未评估，官方 2–14% 数字不能直接套用到本项目。
7. Z2 真实写入轮的存储侧 stderr 未留存：store 错误数、平均写延迟、慢写计数无法从现存原始数据复核（L6、`docs/phase0-baseline.md` §9.3、§9.8）；机器级 IO 停滞是当前最有力的方向性解释，但未完全闭合。
8. 长时稳定性窗口未做：现有最长窗口 30 分钟，>=6 小时的 RSS 斜率与 GC 曲线未观察。
9. `go test -race` 未运行：环境 `CGO_ENABLED=0`、缺 C 编译器（L9、`docs/phase0-profile-2026-11-15.md` §5）。
10. 渲染链路仅覆盖固定页面：不含任意 HTML/真实模板、单浏览器实例、崩溃恢复未充分验证；渲染延迟不与消息核心 p99 混算（见 `docs/phase0-baseline.md` §9.4）。
11. 本评审未复核 400/700/900 等其余档位结果 JSON；L4/L5 之外的群聊容量数字以对应证据文件与 `docs/capacity-100-groups-200rps.md` 为准，本文不替其背书。
12. 存储持久性边界未在本机故障注入验证：WAL+NORMAL 断电/崩溃后的实际丢失窗口、checkpoint 停顿分布，均来自官方语义说明（E7、E8）与历史报告，未做故障注入复测。
