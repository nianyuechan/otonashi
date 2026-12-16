# ADR 0007：压测结果 schema 升到 v2（默认开环调度与反压可见性）

- 状态：已采纳（2026-11-15，M7 批次 2）
- 相关代码：`bench/internal/loadgen/config.go`（`Pacing`、`-pacing`）、`bench/internal/loadgen/pacing.go`（`runOpenLoop`）、`bench/internal/loadgen/session.go`（`prepareOpenLoopJob`/`sendOpenLoopJob`）、`bench/internal/loadgen/metrics.go`（`ResultSchemaVersion`、`ApplyPacing`）
- 相关文档：`docs/result-schema-v2.md`、`bench/schema/result-v2.schema.json`、`docs/perf-review-2026-11-15.md` §B.5、`docs/adr/0001-result-schema-versioning.md`

## 背景

2026-11-15 之前的 `runSteady` 是"记录发送时刻 → 同步写 WebSocket → 按写完时刻排下一次"的半闭环节奏。它在被测端反压时同时产生三种测量失真（评审项 E5，协调遗漏）：

1. **节奏被写阻塞吸收**：`conn.Write` 慢 10ms，下一条的发送时刻就顺延 10ms，请求速率静默下降，报告里的 `actual_injection_eps` 只反映"实际发出去的"，不反映"计划应该发出去的"。
2. **延迟起点随发送时刻后移**：排队等待的时间被排除在延迟之外，最严重的样本（被反压挡住的那批）反而记成低延迟。
3. **慢响应事件从分母消失**：闭环下"没发出去"的消息不会有 `EventRecord`，`expected_replies` 只统计已记录事件，`missing_replies` 因此变好看。

ADR 0001 规定：新增字段可以留在 v1，但**字段语义变化必须升 `schema_version`**。本次延迟起点与 `sent` 语义都发生变化，因此必须升版本，而不是继续往 v1 追加。

## 决定

1. **默认 open-loop**：`Config.Pacing` 默认 `open-loop`（`-pacing open-loop|closed-loop`）。`closed-loop` 保留旧节奏，只用于复现 2026-11-15 之前的历史数字；结果里 `pacing_mode` 标明，禁止与开环数字混表比较。
2. **绝对时间表**：第 i 个槽位的计划时刻是 `planned(i) = t0 + i*interval`，`planned_count = floor(duration/interval)`。调度循环只做两件事：睡到计划时刻、非阻塞入队。单次 `conn.Write` 阻塞不会推迟后续槽位。
3. **有界写管道**：写队列容量 64（`openLoopWriteQueueDepth`），由独立写协程消费；队列满时不阻塞调度，记 `dropped_backpressure`。
4. **延迟从计划时刻起算**：`plannedQPC = t0QPC + clockTicks(i*interval)`，回复延迟 = `clockDuration(plannedQPC, 回复时刻)`。实际写入完成时刻记进 `sent_ns`，并计算 `schedule_slip_ms = 写入完成 − 计划时刻`；单条写阻塞时长汇总为 `write_blocked_*_ms`。
5. **反压不改变分母**：被丢弃的槽位仍生成 `EventRecord`（`dropped=true`、`drop_reason=backpressure`），因此进入 `expected_replies` 与 `missing_replies`；写失败（含重连重试后仍失败）记 `write_errors` 并标 `drop_reason=write_error`。`sent` 只统计真正写入成功的条数，`achieved_rps = sent / 负载窗口`（steady 用 `-duration`，burst 用实际推送耗时）。
6. **schema v2**：`ResultSchemaVersion = "2"`，`bench/schema/result-v2.schema.json`；v1 的 schema 与文档原样保留，作为历史契约。每个版本一份 schema，不再沿用 ADR 0001 里"只保留一份"的写法。
7. **历史证据只读**：`docs/evidence/*.json` 不重写、不回填版本；新增测试直接读这些文件验证反序列化（`TestEvidenceResultsRemainReadable`）。
8. **闭合/突发发送写前预登记（2026-12-15 补遗）**：`closed-loop` 与 `burst` 共用的发送入口（`session.push`）也在 WebSocket `write` 前同一锁内预登记 `EventRecord` 与 `sentIndex`/`sentAt` 配对索引（`preRecordPush`），使被测端在 `write` 返回前就立即写回的同序号回复也能命中配对并计算延迟。若 `write` 失败且该槽位尚未收到回复，则在同锁内精确回滚该未发出槽位（删除指向它的 `sentIndex`/`sentAt` 并撤销尾部未发送记录）；若异常路径中已收到回复，则保留该真实配对样本。`pushWithRecovery` 重连后重推同一 `spec` 时不会产生重复记录或错位时间。结果 schema v2 的字段与口径不变。

## 后果

- 相同负载下，开环 p99 通常**变大**（反压窗口尤其明显）。这是纠正偏差后的真实值，不是性能退化；v1 数字与 v2 数字不可直接比较，报告必须写明 `pacing_mode`。
- `missing_replies` 不再因为丢弃而变好看：反压窗口越大，缺失越多，这是有意的。
- 极端情况（全部槽位丢弃、`sent=0`）会被 `Validate` 拒绝：这类运行没有可用延迟样本，不应产出"通过"的结果。
- `burst` 不适用开环：`pacing_mode=burst`，延迟仍从推送前一刻起算（突发场景没有固定计划表）。
- 维护成本：每个 schema 版本一份 JSON Schema + 一份口径文档；任何口径变化（不只是字段增删）都要升版本。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 只追加字段、维持 v1 | 延迟起点与 `sent` 语义已变，v1 文档会同时描述两套口径，机器无法判定结果属于哪套；ADR 0001 明确要求语义变化升版本。 |
| 升版并重跑、改写历史证据 | 违反"历史证据不可变"：`docs/evidence/*.json` 已被报告引用，改写会让旧结论失去可追溯性。只允许读。 |
| 默认保持 closed-loop、开环做成可选 | 默认继续低估尾延迟，后续优化收益无法被正确验证；评审 C 节第 1 项要求先把测量修对。保留 closed-loop 只为复现历史。 |
| 写队列无界 | 反压时内存无界增长，且"丢弃"从统计里消失；有界队列 + 丢弃计数才能让反压可见。 |
| 多线程/多进程负载器同时上 | 本次只解决测量偏差；注入上限（900 msg/s 时实际 639）来自单线程发射模型，属于另一项改造，混在一起会让归因困难。 |

## 如果重来一次

仍会先修测量口径，再谈任何优化结论。这次的核心不是"加几个指标"，而是让**分母**完整：计划了多少、发出多少、丢了多少、被挡住多久，四件事必须能同时从结果里读出来。只改延迟起点而不补丢弃与滑移，仍然会得到一份"p99 好看但缺样本"的报告。
