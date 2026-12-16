# M0 离线契约回放（2026-11-17 第一切片）

本切片把“插件契约”从分散的单测提升为可复跑、可审阅、可扩展的离线回放门禁。它回答的是“同一份已审阅的期望在 Go 代码升级后是否仍然成立”，不是“Go 与 Node 原版逐字节相同”。仓库没有历史日志的脱敏 manifest，也没有运行 Node 原版做黄金差分；本轮只启用 `synthetic` + `static-spec` 回放。

## 1. 组成

| 位置 | 作用 |
|---|---|
| `Otonashi/internal/contractreplay/schema.go` | 版本化 manifest 类型、枚举、硬上限 |
| `Otonashi/internal/contractreplay/manifest.go` | 严格加载（4 MiB、未知字段、尾随 JSON、重复 case、必填/枚举/冲突/边界）、可运行性判定与 `*SchemaError{Code,Path,Detail}` |
| `Otonashi/internal/contractreplay/profiles.go` | 封闭的 profile→transport/trace 注册表，加载与执行共用同一份校验 |
| `Otonashi/internal/contractreplay/observe.go` | 规范事件、动作/响应/错误/存储观测、解码错误分类 |
| `Otonashi/internal/contractreplay/compare.go` | 严格比较器；数字用 `big.Rat` 精确比较，内联图片只显示长度 |
| `Otonashi/internal/contractreplay/runner.go` | 真实插件管理器/调度器/内存存储/真实 OneBot 客户端执行 |
| `Otonashi/internal/contractreplay/stubs.go` | 记录式 sender、tracer、存储、emoji/text 源、B1 测试插件 |
| `Otonashi/internal/contractreplay/wire.go` | 本地 `httptest` + `coder/websocket` 的假 OneBot v11 服务端 |
| `Otonashi/cmd/contract-replay/` | 只调用上述执行器的薄 CLI |

`SchemaVersion = 1`，`SuiteName = "otonashi-m0-contract-replay"`。上限：manifest 4 MiB、64 case、单事件 256 KiB、64 action、32 error、128 store op、32 rule、64 字段名、16 依据、32 差异、16 设置层、32 组、64 策略 ID、32 随机值、16 账号图库项、16 种子项、16 消息段、16 条 `setup.messages` 只读 `get_msg` 桩。

## 2. 三份清单

| 清单 | case | profile | 覆盖 |
|---|---:|---|---|
| `internal/contractreplay/testdata/decoder-manifest.json` | 6 | `decoder.static` | 真实 `onebotv11.DecodeEvent` + 规范事件：2^53+1 ID、私聊 mixed/未知 mface 段、空数组/非数组/缺 message、群成员 notice 身份回填 |
| `internal/contractreplay/testdata/b1-core-manifest.json` | 16 | `core.order`/`core.accept`/`core.permission`/`core.config`/`core.store`/`core.error`/`core.wireerror` | 规则顺序与 `sdk.Next`/`Stop`、accept next/break/return、主人/群主/管理员与私聊绕过、分层配置、存储 6 类 op 与 seed、handler 错误、wire API 非零 retcode |
| `internal/contractreplay/testdata/b1-plugin-manifest.json` | 30 | `b1.system`/`b1.poke`/`b1.product`/`b1.yenai` | `#撤回` 双重删除、普通用户/无引用/畸形引用静默、精确 int64 reply；poke 自戳/他人/阈值两侧/文本失败回落/非法图片/账号素材/禁用；system 与 poke 共存；`b1.yenai` 的引用撤回主人/普通成员、跨群拒绝、群管撤他人、撤回通知（核心主人回落/显式覆写/好友直发/特殊段降级/负数 `message_id` 命中暂存、管理撤回标题、暂存发信人快照）与 UTC 固定时间行 |

合计 52 例。所有例子的 `source.kind` 为 `synthetic`、`source.reference` 为 `static-spec`、`coverage` 为 `synthetic-complete`；`differences.status` 只使用 `reserved`/`intentional-change`/`unresolved` 三种登记值，未把未解决差异计为 PASS。

## 3. 执行语义

- `transport`：`decoder` 只解码；`memory` 用记录式 sender；`wire` 走本地假 OneBot Universal WebSocket，记录每个请求帧并按 echo 回包。
- `profile`：`closedProfiles` 是唯一注册表（`decoder.static`；`core.order/accept/permission/config/store/error`；`core.wireerror`；`b1.system/poke/product/yenai`），每项固定 transport/trace 组合。未知 profile、transport/trace 不匹配在加载期报 `schema.profile_unknown`/`schema.profile_transport`/`schema.profile_trace`；解析与执行共用 `validateProfile`，构造 `Case` 或调用 `RunCase` 也绕不过。`b1.yenai` 以 `Now` + `Location: UTC` 装配 yenai，撤回通知的时间行因此与时区无关。
- 断言语义：decoder 例必须写 `event` 或 `event_error` 之一，禁止 `silent`、actions、errors、store；非 decoder 的非 silent 例必须有可观测断言，否则 `schema.required`。`synthetic-complete` 携带非空 `missing_fields` 一律 `schema.conflict`，不允许“完整覆盖”与缺字段并存。
- 未解决差异：`differences.status=unresolved` 使 `Runnable=false`，`RunManifest` 返回 `NOT_RUN` 并带 `unresolved differences: <ids>`；CLI 进程非零，不会自动降级为 `reserved` 或计 PASS。
- `trace`：`sdk` 必须带 `matched_rules`；`n/a` 的实际规则序列必须为空。未执行 trace 断言不会被当作通过。
- `RunManifest` 每例 45s 超时。状态只有 `PASS`/`FAIL`/`NOT_RUN`/`ERROR`；只有 `PASS` 计成功，`NOT_RUN` 永不转成 PASS。
- `Runnable()` 只接受 `synthetic` + `static-spec` + `synthetic-complete` 且无未解决差异；`RunCase` 执行前再次调用 `validateForRun()`（完整 schema + 可运行性），直接构造的 case 不能绕过门禁。
- 比较器逐项检查事件/错误、规则序列、动作数量与参数（对象键顺序无关、数组顺序严格）、wire echo 与 result、响应数量、错误 category/plugin/stage/retcode、store op/namespace/key/value/ttl/result；`Completed=false` 报 `not_completed`。
- Dispatcher 观测：管理器包装记录 `HandleEvent` 的汇总错误；插件 `plugin handler failed` 保留 plugin/stage/category 与底层 error，等值或 `errors.Is` 的 dispatcher 汇总错误不重复计数；独立 dispatcher 错误记 `Stage:"dispatcher"`；panic 用稳定哨兵 `event handler panicked` 映射 `handler.panic`。
- 生命周期：harness 拥有 cancel、客户端退出信号与有界 join。关闭顺序为 `manager.Stop`（8s 界）→ cancel → 等待客户端真实退出（5s 界，超时计清理失败）→ `wire.Close` → backend.Close；清理失败返回 `case ... cleanup: ...` 的 `ERROR`，不冒充 PASS。关闭幂等，`RunCase` 正常路径释放 wire。
- 期望 action 禁止写 `echo`；wire 的 echo 必须与实际请求一致。`base64://` 只显示 `<inline base64: N chars>`，长文本截断 160 字符。

## 4. CLI

从 `Otonashi` 目录：

```powershell
& '[workspace]\音无\tools\go\bin\go.exe' run ./cmd/contract-replay `
  -manifest internal/contractreplay/testdata/decoder-manifest.json `
  -manifest internal/contractreplay/testdata/b1-core-manifest.json `
  -manifest internal/contractreplay/testdata/b1-plugin-manifest.json
```

- `-manifest` 可重复，至少一次；不合并为单一文件，保留三份清单的批次边界。
- stdout 是确定性 JSON 报告：`suite`、`schema_version`、`manifests`（基名）、逐例 `case_id`/`manifest`/`batch`/`profile`/`transport`/`trace`/`source`/`coverage`/`runnable`/`status`/`reason`/`diffs`、汇总计数。不写时间戳、随机数或绝对路径。
- stderr 是人类摘要；FAIL 逐条打印 `diff.String()`，NOT_RUN/ERROR 打印原因。
- `-json <path>` 可额外落盘同一份 JSON（0600）。
- 退出码：`0` 全部 PASS；`1` 存在 FAIL/ERROR/NOT_RUN；`2` 用法、IO、schema、suite/version 不一致或跨清单重复 `case_id`。

### 4.1 自动回归

`Otonashi/cmd/contract-replay/main_test.go` 把入口语义纳入标准 `go test`，在系统临时目录构建一次真实可执行文件（目录名为 `contract-replay-cli-*`），每个断言都读取子进程实际退出码与分离的 stdout/stderr，不在进程内调用 `run()` 冒充退出码：

- 原三份清单连续两次运行：exit 0、52 PASS、stdout 可完整解析且两次逐字节一致、stderr 只承载摘要与失败诊断。
- 改错一项 `expected.event.self_id`：exit 1，FAIL 差异路径为 `event.self_id`，stderr 同时给出 `case_id` 与路径。
- 缺失 manifest、截断 JSON、无 `-manifest`：exit 2。
- 四类 Batch 1 变异：unresolved → `NOT_RUN`（exit 1，理由含 `unresolved differences`）；`synthetic-complete`+缺字段、未知 profile、decoder 静默 → 加载期 `schema.conflict`/`schema.profile_unknown`（exit 2）。
- 期望多写一条 action → exit 1，产生 `action_count`/`missing_action`；不提供 update-golden 或忽略差异开关。
- 额外动作/额外写入的包级负向比较仍由 `compare_test.go` 覆盖（`extra_action`、`store_count`/`extra_store_write`）。

临时目录的创建、构建、`m.Run` 与清理都在一个能正常返回退出码的窄函数内完成，最外层 `TestMain` 最后才 `os.Exit`：成功、构建失败与测试失败都会回收目录并保留正确的非零失败结果；清理失败打印含路径与原因的诊断，并在原本成功时把退出码改为非零，不静默忽略。该生命周期由注入式单测覆盖：正常流程真实创建并回收目录、构建失败回收、测试失败回收且退出码不变、清理失败可观测且整体非零、清理失败不掩盖测试失败码、目录创建失败不做误清理。注入只替换测试内的窄构建/运行/清理/选路回调，不改共享工具链、不写进程级环境、不在 `go test` 里递归启动同一套测试。

包测试还在独占 TEMP/TMP 父目录下执行，`go test` 进程退出后由外部枚举该父目录，确认没有 `contract-replay-cli-*` 目录或 `contract-replay.exe` 残留；该进程外检查在修复前同样执行，曾稳定复现每次成功运行遗留一个 18,830,848 B 程序。

同一组清单连续运行两次，stdout 应逐字节相同（2026-11-17 更名时复核为 37 PASS、SHA-256 `4CC78E68690DA0F01DB58EA147133F6876AF008613FC20CAF2B951B6EDEA6A26`（28,394 B）；2026-12-15 增补 `b1.yenai` 两例后以 `cmd/contract-replay/main_test.go` 的 52 PASS 稳测为准）。

## 5. 产品装配薄测试

`internal/contractreplay/product_test.go` 不再手写事件与期望：它加载 `b1-plugin-manifest.json` 的 `b1/system/recall/master-wire` 代表例，复用同一 `event`、`setup.policy`、`expected.actions`、transport/trace，用真实 `config.Load` 读取临时 YAML，`app.NewWith(..., DisableBuiltinPlugins: true, ExtraPlugins: [system])` 建立最小装配，再由本地假 OneBot 驱动该事件。处理完成由 `App.Run` 的 dispatcher drain 返回作为屏障，而不是固定 sleep 或“刚好看到两条”：先有界等待动作存活，再取消、等待 `Run` 返回，最后用 `CompareObservation` 断言完整动作数量/顺序/参数、wire echo 相关性、响应数量与 `Completed`。测试配置与 sqlite 都在 `t.TempDir`，不读真实账号或用户配置。

这是“装配路径 + 单插件”的薄验证，不是全量产品插件回归；完整 B1 产品面仍由上述插件清单中的 profile 覆盖。

## 6. 未覆盖 / 未执行

- 历史日志脱敏 manifest（`history`/`historical-extract`/`historical-partial`）尚未产出；schema 已声明但本轮 0 例。
- Node 原版运行时黄金差分；synthetic/static-spec 回放不能替代。
- 真实 QQ/SnowLuma 账号、真实协议端、真实 emoji 图库素材。
- 除 `send_msg`/`delete_msg` 外的动作，转发/合并转发，真实网络错误分类。
- 完整 built-in 产品插件装配；薄测试只证明 `config.Load → app.New → OneBot → dispatcher → plugin manager → system → wire` 这一条路径。
- 未执行例在 JSON 中保持 `NOT_RUN` 并带原因；报告不会把它们计入 PASS。
