# `bench` 结果 schema v2

## 1. 机器 schema

- 文件：`bench/schema/result-v2.schema.json`
- `schema_version` 固定为 `"2"`。
- Go 常量：`bench/internal/loadgen.ResultSchemaVersion = "2"`。
- `WriteResult` 在写入前调用 `Result.Validate`：缺版本、缺必填字段、计数为负、`sent > planned_count`、`dropped_backpressure > planned_count` 都会拒绝写入。
- v1 契约（`bench/schema/result-v1.schema.json`、`docs/result-schema-v1.md`）原样保留，仅用于解释历史结果。

## 2. 为什么升到 v2

v2 不是"多加了几个统计字段"，而是口径变化（ADR 0001 要求语义变化必须升版本）：

- 稳态默认改为**开环**调度：延迟起点是计划时刻 `planned(i)`，不再是推送前一刻；
- `sent` 只统计真正写入成功的事件，被反压丢弃或写失败的槽位单独计数；
- `missing_replies` 的分母包含被丢弃的槽位，不再只含"已经发出去的事件"。

因此 v1 与 v2 的 p99、`sent`、`missing_replies` **不可直接比较**；任何引用都必须同时写明 `pacing_mode`。

## 3. 新增字段

| 字段 | 位置 | 含义 |
|---|---|---|
| `pacing_mode` | 顶层 | `open-loop`（默认）/ `closed-loop`（历史口径复现）/ `burst`（突发场景不适用开环） |
| `planned_count` | `summary` | 计划槽位总数：开环为 `floor(duration/interval)`；closed-loop 为实际尝试推送的条数；burst 为 `-count` |
| `dropped_backpressure` | `summary` | 写队列（容量 64）已满被丢弃的槽位数 |
| `write_errors` | `summary` | 经重连重试后仍失败的写入条数 |
| `achieved_rps` | `summary` | 实测发射速率 = `sent / 负载窗口`（steady 用 `-duration`，burst 用实际推送耗时） |
| `schedule_slip_mean/p95/p99/max_ms` | `summary` | "实际写入完成时刻 − 计划时刻"的分布，含调度启动延迟、排队等待与写阻塞 |
| `write_blocked_mean/max_ms` | `summary` | 单条 WebSocket 写的阻塞时长 |
| `planned_ns` | `events[]` | 该事件的计划时刻（epoch ns）；closed-loop 与 v1 结果没有 |
| `schedule_slip_ms` | `events[]` | 单条事件的实际写入完成相对计划时刻的偏移 |
| `dropped` / `drop_reason` | `events[]` | 该槽位未成功写入；原因 `backpressure` 或 `write_error` |

## 4. 关键口径

- **延迟**：起点是计划时刻（开环）或推送前一刻（closed-loop / burst），终点是负载器本机解析到回复动作帧的时刻；不含真实协议端与网络传输。开环的延迟样本同时包含"本应发送"之后的一切等待，这是协调遗漏纠正的核心。
- **分母完整性**：开环下每个计划槽位都会产生一条 `EventRecord`——成功写入、反压丢弃、写失败都在里面。`expected_replies` 统计 `Seq > 0` 的记录，`missing_replies` 因此包含丢弃；`dropped_backpressure + write_errors + sent` 应能还原 `planned_count`（丢包只可能来自这两类）。
- **`achieved_rps` 与 `actual_injection_eps` 的区别**：前者分母是负载窗口（`-duration`），用于回答"计划速率实现了多少"；后者由事件首尾 `sent_ns` 计算，只覆盖真正发出去的事件，用于容量判定。两者都不等于命令行 `-rate`。
- **`throughput_eps`** 仍是历史口径（分母含 grace），保留用于和旧报告对齐。
- **极端情况**：全部槽位被丢弃时 `sent=0`，`Validate` 会拒绝写入——没有延迟样本的运行不能算"通过"。

## 5. 历史结果兼容

- `docs/evidence/*.json` 中的 v1 结果（以及没有 `schema_version` 的更早文件）继续可读，读取时不调用 `Validate`，也不回填版本。
- `TestEvidenceResultsRemainReadable` 直接读取 `go-reply-steady-qpc-run1.json`、`go-reply-group-200rps.json`、`go-render-single-run1.json`、`old-reply-steady-run1.json` 等文件，确保结构演进没有破坏旧证据的可反序列化性，并断言它们不会出现 `pacing_mode`。
- 旧结果不能作为新写入模板：新结果必须带 `"schema_version": "2"` 与 `pacing_mode`。

## 6. 变更规则

1. 新增字段：先更新 schema、`Result`/`Summary`，再补兼容测试；旧字段语义不变。
2. 删除/改名/类型变化/**口径变化**：升级 `schema_version`，不要直接改 v2。
3. 任何口径变化都要同步 `docs/phase0-baseline.md` 的口径说明与 `docs/result-schema-v2.md`。
4. 每个版本一份 machine schema；v1 文件只增注释性说明，不改 `const`。
