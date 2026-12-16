# 工程规范与可扩展性优先计划（2026-11-15）

## 1. 优先级与边界

当前排序：

1. **规范性**：契约、验证、证据、文档先于功能数量。
2. **可扩展性**：接口和生命周期先于具体实现；新增实现不应要求改核心调用方。
3. **功能对齐**：在以上门槛下逐项补 Node 原版功能；不把“先跑通更多功能”作为第一目标。

硬约束：

- 不破坏现有核心消息闭环、插件运行时、渲染客户端和存储行为；每个行为变化必须有回归测试。
- 不把 WAL/NORMAL 设为默认；不先改 `#note` 权限；不先做 M7 出站隔离；不跑 `-race` 作为默认门禁。（**已部分过期**：M7 鉴权与出站隔离已于 2026-11-15 本轮落地，见 §10；其余仍适用。）
- 不重跑 30 分钟/15 分钟长测；长测只在独立受控窗口执行。
- 本计划阶段只做设计、契约和只读复审；代码改造按 Phase 分批提交。

## 2. 当前基线

- HEAD：`c42953b`；工作区干净。
- 统一入口 `scripts/Test-Go.ps1` 已覆盖四个目标：
  `Otonashi`、`go-render`、`bench`、`bench/tools/sqlite-diag`。
- 当前可自动验证的规范项：gofmt、`go test ./... -count=1 -timeout=120s`、`go build ./...`、`go vet ./...` 全部通过。
- 当前规模：`Otonashi` 59 个 Go 文件/27 个测试文件；`go-render` 11/5；`bench` 14/1；`sqlite-diag` 1/0。
- 已知缺口：结果 schema 未冻结、无 CI 门禁、`sqlite-diag` 无单元测试、go-render 无 pprof/鉴权/出站隔离、部分 P2/P3 未修。

## 3. 目标定义

### 3.1 规范性完成标准

- 每个模块有明确入口、配置、错误分类和测试入口。
- 结果 JSON 有 schema 版本、字段说明和兼容性测试。
- 统一验证入口是合并前硬门禁；CI 或等价的自动执行存在。
- 每个提交只做一件事，带验证证据；不把测量、文档、脚本和功能混在一个提交。
- 文档只有一个事实源；`docs/INDEX.md` 可检索到全部项目自有 Markdown。
- 关键行为有回归测试；未验证项在文档中显式标注，不写成已达标。

### 3.2 可扩展性完成标准

- 插件、渲染 provider、存储后端、基准 workload 都是可替换接口，不在核心层硬编码单一实现。
- 新增一个插件/provider/backend 时，原则上只新增实现和注册代码，不改调用方协议。
- 接口有版本或兼容策略；新增字段/方法不破坏旧调用方。
- 生命周期（启动、停止、超时、错误、回收）由契约定义，不由调用方各自拼接。
- 配置有 schema/默认值/未知字段策略；新增配置不会静默改变旧行为。

## 4. 工作包

### Q1：基准结果 schema 与兼容层

目标：让 `bench` 结果从“代码结构体直接序列化”变成有版本、可校验、可兼容的契约。

范围：

- 现有 `Result` 只有 `protocol_version`（工作负载协议版本），不能代替结果 schema；
- 在 `bench/internal/loadgen/metrics.go` 的 `Result` 增加 `schema_version`；
- 定义 `summary` 必填/可选字段和类型；
- 增加 JSON Schema 文件（放在 `bench/schema/` 或 `docs/`，二选一，避免双份事实源）；
- `WriteResult` 写入前校验必填字段；
- 增加旧结果反序列化兼容测试；
- 明确 `expected_text_replies` / `missing_text_replies` 是新增可选字段，旧结果缺省为 0。

验收：

- 新旧结果都能读；
- schema 校验失败时有明确错误；
- 字段语义有文档；
- `go test ./...`、`go vet ./...` 通过。

### Q2：统一验证入口与 CI 门禁

目标：把“本地手动跑绿”变成可重复的硬门禁。

范围：

- `scripts/Test-Go.ps1` 保持四个目标覆盖；
- 增加“快速检查”和“长测”分离：默认只跑单元/构建/vet，不跑长测；
- 增加 CI 配置（若仓库托管环境允许）；不支持 CI 时，至少提供 `scripts/Verify-All.ps1` 和固定运行记录；
- `sqlite-diag` 增加最小单元测试（参数解析或临时目录路径），不只依赖 `[no test files]`；
- 更新 README 中“三个模块”的旧表述，改为四个验证目标；
- 记录每次验证的 HEAD、时间、退出码和日志路径。

验收：

- 新提交在统一入口下通过；
- `sqlite-diag` 不再是零测试；
- 验证结果可按 HEAD 追溯；
- 失败时能定位到模块和检查项。

2026-11-20 验收工具补充：四模块 Full 不包含无 module 的脚本 Go 工具。
修改验收工具后，另行执行 `scripts/Test-CardRenderGit.ps1` 与
`scripts/card-render-evidence` 下的 `go test -count=1 -p 1 -v main.go main_test.go`，
保存 Git 查询故障及 CSV 最终 Flush/Close 故障的定向证据；实际入口和参数见
`docs/README-Otonashi.md` 的“离线测试”。48 卡验收和最终 clean HEAD 四模块 Full 分别留日志，不能互相代替。

### Q3：插件 SDK 契约

目标：让插件扩展不依赖核心实现细节。

范围：

- 审核 `pkg/plugin/sdk` 的公开类型、错误、上下文和生命周期；
- 明确“稳定 API”与“内部 API”边界；
- 增加 SDK 版本或兼容说明；
- 提供一个最小扩展示例（测试插件或文档示例）；
- 契约测试覆盖：注册、规则、权限、会话、任务、停止、错误隔离。

验收：

- 新增插件只依赖 SDK 和文档；
- 公开 API 有版本/兼容说明；
- 核心 Manager 不向插件泄漏具体存储/渲染实现；
- 现有插件测试通过。

### Q4：渲染 provider 与生命周期

目标：在已有 `Page`/`Browser`/`BrowserFactory` 基础上补齐 provider 选择、生命周期和可观测性，支持替换/测试。

范围：

- 保留现有 `Page`、`Browser`、`BrowserFactory` 接口，不重复引入基础抽象；
- 增加 provider 注册/选择机制（chromedp 为默认实现），让部署层不必改 `main` 才能换实现；
- 明确请求队列、并发、超时、Close、worker 回收语义；特别是 `Close` 超时返回后仍在运行的 worker 由谁负责；
- 增加 opt-in pprof/goroutine 快照（默认关闭）；
- 暂不做鉴权和出站隔离，登记为 M7 安全项；
- 保持现有 HTTP 契约和降级行为不变。

验收：

- 单元测试可用 fake provider 验证队列/超时/Close；
- 浏览器 provider 行为不回归；
- pprof 端点默认关闭，开启不影响正常请求；
- 渲染器 goroutine 有界性可被独立观测。

### Q5：存储接口与错误分类

目标：让存储后端可替换，并让上层不依赖 SQLite 细节。

范围：

- 审核 `internal/storage` 的公开接口、事务、错误类型；
- 把“打开/迁移/读写/WAL 实验”分成明确层次；
- 明确错误分类（连接失败、忙、超时、约束、关闭）；
- 不改变默认 FULL；
- 为存储接口增加 fake 或内存实现用于上层测试。

验收：

- 上层测试不依赖真实 SQLite 文件；
- 错误可用类型判断，不靠字符串匹配；
- 默认 FULL 行为不变；
- WAL+NORMAL 仍为显式实验开关。

### Q6：配置 schema 与默认值

目标：新增配置不静默改变旧行为。

范围：

- `Otonashi` 已有 `KnownFields(true)` 和手写 `Validate`；保留并补充字段类型/默认值/未知字段的文档与测试；
- 为 `go-render` CLI flag 和 `bench` flag 定义等价的字段、默认值和校验规则；
- 增加配置校验测试；
- 明确“空值/缺省/显式 false”的区别；
- 文档与配置示例保持单一事实源。

验收：

- 缺失字段按文档默认值生效；
- 未知字段不会静默忽略到危险状态；
- 配置错误在启动时给出明确错误；
- 现有配置兼容。

### Q7：文档、ADR 与证据

目标：规范不是口头约定，而是可检索的决策记录。

范围：

- 新建 `docs/adr/`，至少记录：
  - 结果 schema 版本策略；
  - 渲染 provider 接口；
  - 存储错误分类；
  - 插件 SDK 稳定性边界；
- `docs/INDEX.md` 纳入 ADR、本计划和复审报告；
- 所有结果/日志命名规则写入文档；
- 证据目录只保留可追溯文件，历史不可复核项显式标注。

验收：

- 关键接口变更都有 ADR；
- `docs/INDEX.md` 无漏项；
- 新成员可按文档完成一次验证；
- 不出现 `bench/reports/` 旧路径。

### Q8：Node→Go 功能兼容矩阵

目标：把“功能对齐”从口头声明变成可检查的矩阵。

范围：

- 建立功能矩阵：命令、事件、权限、会话、插件、渲染、存储、配置、错误语义；
- 标注“已实现/已测试/未实现/不适用”；
- 每个“已实现”指向代码和测试；
- 对已知差异（32 KiB、panic、渲染降级、出站隔离）标注风险等级；
- 不要求本轮补齐全部功能，只要求不再声称“严格等价”。

验收：

- 每个功能有状态和证据；
- 未验证项不被写成达标；
- 后续功能开发按矩阵排期。

## 5. 阶段顺序

### Phase 1：契约与门禁（优先）

Q1 结果 schema → Q2 统一验证/CI → Q7 文档/ADR 骨架。

产出：schema、验证入口、ADR、索引更新。

### Phase 2：扩展接口

Q3 插件 SDK → Q4 渲染 provider → Q5 存储接口 → Q6 配置 schema。

产出：接口、fake/测试实现、契约测试；不改变现有行为。

### Phase 3：兼容矩阵与功能补齐

Q8 功能矩阵 → 按矩阵补功能 → 每项回归。

产出：Node→Go 对照表、逐项回归、发布说明。

## 6. 验证与回滚

每个 Phase 的验证：

- `scripts/Test-Go.ps1` 四个目标 exit 0；
- 新增契约测试；
- `git diff --check`；
- 关键行为回归（消息闭环、插件、渲染、存储）；
- 结果 schema 兼容测试；
- 不跑长测时，在计划中记录“未跑”及原因。

回滚：

- 每个 Phase 独立提交；接口变更保留旧实现适配层；
- schema 变更保留旧字段读取；
- provider/存储变更用 feature flag 或构造注入，默认走旧路径；
- 失败时优先回滚该 Phase 的提交，不回滚历史证据。

## 7. 非目标

- 不把 Node 全部功能在本轮一次性补齐；
- 不把 WAL/NORMAL 设为默认；
- 不先做 M7 出站隔离和鉴权；（**已过期**：2026-11-15 本轮已落地，见 §10）
- 不把 `-race` 设为默认门禁；
- 不重跑长测；
- 不在本计划阶段修改生产代码。

## 8. 复审门禁

计划写完后，允许对当前代码做一次只读复审，重点检查：

- 现有接口是否已具备可扩展性；
- 结果/配置/错误契约是否有版本和测试；
- 是否存在硬编码实现阻碍替换；
- 文档和验证入口是否足以支撑规范。

复审只读：不改代码、不重跑长测、不提交；复审报告单独落盘，发现按 P1/P2/P3 分级，并标注证据路径和行号。

## 9. Phase 1 执行记录（2026-11-15）

### Q1 结果 schema

- 提交：`bdadc08 bench: version and validate result schema`。
- `Result` 增加 `schema_version`，常量 `ResultSchemaVersion` 固定为 `"1"`；`protocol_version` 继续表示负载协议，两个版本不混用。
- `Result.Validate` 校验版本、模式、负载、时间、`sent` 和计数非负；`WriteResult` 写入前调用，失败不落盘。
- 机器 schema：`bench/schema/result-v1.schema.json`；口径文档：`docs/result-schema-v1.md`。
- 测试：`TestWriteResultAtomic`、`TestWriteResultRejectsMissingSchemaVersion`、`TestLegacyResultJSONReads`、`TestResultSchemaFileIsValidJSON`；`go test ./internal/loadgen` 通过。
- 旧结果不重写：没有 `schema_version` 的历史 JSON 仍可 `json.Unmarshal`，但不作为新结果模板。

### Q2 统一验证/门禁

- 提交：`5591f4b test: add four-target gate and verify log`、`daad916 test: serialize go checks for low-memory host`。
- `bench/tools/sqlite-diag` 增加 `TestDBPathUsesTempDirectory`，不再依赖 `[no test files]`。
- 新增 `scripts/Verify-All.ps1`：记录 HEAD、时间、日志路径；调用 `Test-Go.ps1`。
- `Test-Go.ps1` 增加 HEAD 记录；默认 `-Parallelism 1`，可用参数覆盖，避免本机 16GB 内存下 Go 包级并行触发分页文件错误。
- 修正 `go build`/`go vet` 的参数顺序，`-p` 必须在 `./...` 之前。
- 当前仓库没有配置 Git remote，因此没有添加 GitHub Actions；本地统一入口作为当前等价门禁，待托管后接入 CI。（**已过期**：2026-11-15 仓库接上 `origin` 后已接入 Actions，见 §10。）
- 验证：`Verify-All.ps1 -Parallelism 1` 在脚本 HEAD `daad916` 四目标 exit 0，日志 `bench/env/results/verify-daad916-20261115-145342.log`（本机日志，已随结果目录退出索引，不进版本库），用时 68.49s；此前代码 HEAD `5591f4b` 也通过（日志 `verify-5591f4b-20261115-145016.log`，121.13s）。文档提交不改代码。
- 未跑：30 分钟/15 分钟长测、`-race`（仍受 CGO/C 编译器约束）；历史结果未重写。

## 10. 后续执行记录（2026-11-15，Phase 1 收尾之后）

- **Q7 已落地**（`7439c95`）：`docs/adr/` 四份决策记录（结果 schema、渲染 provider、存储错误分类、插件 SDK 稳定契约）、`docs/evidence-conventions.md`、`docs/INDEX.md` 重写。
- **证据减负**（`6a3185f`、`64307cb`）：`bench/env` 全部 157 个跟踪文件退出索引（磁盘 18,311 个文件未删），`.gitignore` 改为整体忽略 `bench/env/`；`docs/evidence/` 保留 20 个可复核快照。
- **模块路径统一**（`a71f133`）：四个模块改为 `github.com/nianyuechan/otonashi/<module>`，56 个文件替换；`go-render`、`sqlite-diag` 的裸模块名一并归位。
- **CI 已接入**（`.github/workflows/verify.yml`）：默认分支 push 与 PR 跑 **Full**（gofmt + test + build + vet），其他分支 push 跑 **Fast**；手动触发可选 Level。脚本通过 `YZGO_GO_BIN` / `YZGO_CACHE_ROOT` / `RUNNER_TEMP` / `PATH` 解析工具链，本机仍走 `tools\go`。
- **本地钩子分层**（`2cc8611`）：`pre-commit` 只查暂存 `.go` 的格式（实测 0.75s 可拦截）；`pre-push` 跑 Fast（首次真实推送实测 33.93s 通过），**找不到 PowerShell 时失败关闭**，跳过必须显式 `YZGO_SKIP_GATE=1`。
- **未验证**：GitHub Actions 的实际运行结果尚未人工确认；脚本的 PATH 分支只能由 CI 验证。
- **Q3 已落地**（`b4291e9` `feat: declare plugin SDK stability levels`）：`Otonashi/pkg/plugin/sdk/stability.go` 用 `stable` / `experimental` / `reserved` 三级声明公开符号；不设 `internal` 级，因为 SDK 里导出的东西按定义就是插件能碰到的。`stability_test.go` 用 `go/ast` 扫描本包，要求每个导出顶层符号都被登记、登记表里不能有已消失的符号——**新增导出符号忘了分级，测试直接失败**。生产行为零变化。
- **Q4 已落地**（`63a3ace` `feat: add render provider registry`）：`go-render/internal/renderer/registry.go` 提供进程内注册表，`provider_chromedp.go` 在 `init()` 里自注册，`main.go` 新增 `-provider` 参数（默认 `chromedp`，行为不变）。未知名字会报错并列出可用名字。ADR 0005 记录决定与两条已知边界（外包后端仍需一行空白导入；`-chromium` 目前仍全局必填）。契约测试 6 条。
- **Q5 已落地**（`9fff146`）：`Otonashi/internal/storage/sqlite.go` 按打开参数、连接、迁移、作用域读写四层拆分（行为零变化，默认保持 FULL，`YZGO_STORAGE_EXPERIMENT=wal-normal` 仍为显式开关，`sqlite_layers_test.go` 守卫）；新增进程内内存后端 `Memory`（`memory.go`）与共享 KV 契约测试（`contract_test.go`），上层 `internal/plugin/dependencies_test.go` 改注入 `NewMemory()` 不再依赖真实 SQLite 文件；`redis_test.go` 补齐 `context.DeadlineExceeded` 透传守卫，ADR 0003 增补 §4–§5。
- **Q6 已落地**（`2d07ffa`）：`go-render/cmd/renderer/config.go` 建立 CLI 配置单一事实源与三要素校验，并用 `TestConfigMatchesREADME` 反向守卫 `docs/README-go-render.md` 参数表；`bench/internal/loadgen/config.go` 抽出 `Defaults()` 单一登记并补齐默认值与空串三态测试；`Otonashi/internal/config/config_test.go` 补齐顶层/嵌套未知字段拒绝、缺省保留默认值及 bool/string/int 三态测试，两份 README 同步说明。
- **Q8 与性能评审已落地**（`59ac0fa`、`b2a96c4`）：`docs/compatibility-matrix-2026-11-15.md` 建立九类能力状态矩阵、代码/测试定位与四条已知差异风险定级；`bench/cmd/jsonbench` + `bench/internal/jsonbench` 落地 OneBot 事件 v1/v2 解码对照微基准，`docs/perf-review-2026-11-15.md` 给出测量可信度（open-loop）、存储档位、json/v2 与 PGO 优先级结论，`docs/INDEX.md` 完成登记。
- **跨模块契约与工具链统一已落地**（`2d86136`、`72a9242`）：四个模块的 `go.mod` 统一对齐至 `go 1.27.4`；新增 `Otonashi/internal/render/wire_contract_test.go` 用 `go/ast` 双向锁死双端渲染 HTTP JSON 协议结构体与枚举。
- **Batch D 核心加固已落地**（`3015de9`、`4624be6`、`6b72577`）：OneBot WS 入站新增 `read_limit`（默认 16 MiB，上限 64 MiB，闭合 P2-3）；`Dispatcher`、OneBot 帧/ping 循环、`App.Run`、入口顶层及 `go-render` 页面渲染补齐 `recover()` 保护（闭合 P2-4）；`go-render` 新增默认关闭的回环 `pprof` 通道（`-pprof-addr` / `OTONASHI_RENDER_PPROF_ADDR`）并明确 `Service.Close` 超期 worker 页面回收契约与 `WaitWorkers`（闭合 P2-1、P2-7）。
- **仍未开始（M7 排期）**：渲染服务 HTTP 鉴权与浏览器出站网络隔离（P2-2，已由 `3099a14` 闭合），以及压测负载器 open-loop 改造（已由本轮 Batch 2 闭合，见下）。
- **调度保序与过载已落地**（`670abf1`）：`Dispatcher` 改为顺序域分区队列，同 `(账号, 群/私聊用户/系统事件类型)` 严格 FIFO，不同分区受 `dispatch.max_concurrent` 并行；新增 `dispatch.queue_size`（默认 1024）与 `DroppedCount`/`DeliveredCount`/`QueueDepth`，队列满立即拒绝、每秒最多一条不含正文的告警，空闲分区排空即回收；`Wait`/`WaitContext` 先排空已入队事件。测试覆盖同分区保序、跨分区并行、过载非阻塞拒绝、panic 后分区存活与有界排空。
- **非消息事件路由已落地**（`71ea829`）：`matchesEvent` 支持 `<post_type>.<sub_kind>`（`notice_type`/`request_type`/`meta_event_type`）与可选第三段 `sub_type`；`matchesPattern` 仅对 message 生效，避免空串误命中 notice/request/meta；`Descriptor.Events` 同步按子类型过滤，会话仍只消费 message。`toSDKEvent` 深拷贝消息段与 `status` 嵌套结构；`event_test.go` 补齐 `operator_id`/`comment` 断言。
- **M7 鉴权与出站隔离已落地**（`3099a14`）：`go-render` 新增可选 `-auth-token`/`OTONASHI_RENDER_AUTH_TOKEN`（`subtle.ConstantTimeCompare`，401 时不重试，`/healthz`/`/metrics` 免鉴权）；页面默认用 CDP `Fetch` 拦截全部请求，仅放行 `data:`/`about:`/`blob:`，`-allow-network` 只放行 `http(s)`/`ws(s)`、`file:` 仍阻止。ADR 0006 记录决定与残留边界；`Otonashi` 客户端新增 `render.auth_token` 与 `ErrorUnauthorized`。离线单测覆盖鉴权、401、token 透传与策略判定；2026-11-16 已用本机 Edge 跑通 `TestChromedpSmoke` 基础及四张离线业务卡片渲染。后续审查复现了该实现的缺口：默认拒绝下 WebSocket 握手仍到达本机服务，页面级 `Fetch` 不覆盖 WS，Worker 内的 WS 又绕过页面级阻断表；该缺口已在下一节闭合。
- **调度配额与 worker 有界性修复已落地**（本轮 Batch 1）：`Dispatcher` 的排队与执行解耦——`Dispatch` 只入队并按需拉起 worker，worker 取走分区后才扣减 `pending`（取得执行槽位），因此 `QueueDepth` 精确等于"已入队但尚未开始执行"的事件数且严格不超过 `queue_size`；worker 总数以 `dispatch.max_concurrent` 封顶，10,000 个不同 `orderKey` 不再派生 10,000 个阻塞 goroutine；同一分区由单个 worker 独占串行，不同分区仍可并行；等待槽位期间 `ctx` 已取消的事件直接跳过，立即归还配额与 `Wait` 计数。回归测试覆盖多分区不绕过配额（200 分区 / 2 槽位 / 4 队列 → 194 丢弃、深度 4、goroutine 增量有界）与取消快速释放。
- **负载器 open-loop 与结果 schema v2 已落地**（本轮 Batch 2）：`bench/internal/loadgen` 稳态默认按绝对时间表发射（`planned(i) = t0 + i*interval`，`-pacing open-loop|closed-loop`），有界写管道（容量 64）与独立写协程把 `conn.Write` 阻塞隔离在调度循环之外；延迟起点改为计划时刻（协调遗漏纠正），实际写入完成相对计划的偏移记入 `schedule_slip_ms`，写队列满记 `dropped_backpressure` 且槽位保留在缺失统计里，写失败记 `write_errors`。结果契约升到 v2（`pacing_mode`/`planned_count`/`dropped_backpressure`/`write_errors`/`achieved_rps`/`schedule_slip_*`/`write_blocked_*`），v1 证据只读兼容；ADR 0007 记录决定，`docs/result-schema-v2.md` 与 `docs/phase0-baseline.md` §2 同步口径。`TestEvidenceResultsRemainReadable` 直接读取 `docs/evidence/*.json` 验证旧结果仍可反序列化，`TestOpenLoopExposesBackpressureWithoutStretchingSchedule` 证明反压下计划表不被推迟、`sent + dropped` 守恒。
- **协议基础能力已补齐**（本轮 Batch 3）：`internal/message` 与 `pkg/plugin/sdk` 对称新增 `At`/`AtAll`/`Reply`/`Face` 段构造器（OneBot v11 把 `qq`/`id` 编成字符串，`Data` 每次新建，SDK 与内部编码由 `TestSegmentConstructorsMatchCoreEncoding` 互锁）；适配器新增 `DeleteMessage`（`delete_msg`），并把请求生命周期收敛到 `call`——echo 配对、超时清理与 `*APIError` 分类由 `send_msg`/`delete_msg` 共用，非正 `message_id` 在本地拒绝。`sdk.Sender` 新增 `DeleteMessage` 方法、`Context.Recall` 与 `ErrCapabilityRequired`；`internal/plugin` 改用插件代次作用域发送器 `scopedSender`：停止/卸载后调用返回 `ErrNotRunning`，撤回额外要求 `messages` 能力，`SendMessage` 不做逐调用门控（历史行为保持，理由见 ADR 0008）。离线测试覆盖段线格式与独立 `Data`、`delete_msg` 成功/非零 retcode/超时清理/本地拒绝、能力门控与代次校验；兼容矩阵 §1/§10.5 与 `README-Otonashi` 同步。
- **开环性能门禁与首份 v2 基线已落地**（本轮 Batch 2）：`bench/internal/gate` + `bench/cmd/bench-gate` 读取 `schema_version="2"` 结果，按 `missing_replies`/`action_errors`/`write_errors`/`dropped_backpressure`（默认 0）、`latency_p99_ms`（默认 10ms）、`schedule_slip_p99_ms`（默认 25ms，留 Windows 定时器粒度余量）、`achieved_rps/rate`（默认 0.95，仅 steady）逐项输出 PASS/FAIL；v1 与 closed-loop 稳态结果在解码阶段直接拒绝，避免旧闭环乐观数据误过。2026-11-15 本机 10 秒短窗实测（200 rps / steady / reply / open-loop）：sent 2000、missing 0、action_errors 0、dropped_backpressure 0、achieved_rps 200、p99 1.563ms、滑移 p99 1.448ms；归档 `docs/evidence/go-reply-openloop-200rps-10s-v2.json`，`bench-gate` 默认阈值 exit 0、`-max-p99-ms 1` 验真 exit 1，单测直接读取该证据过默认门槛。长窗与多轮稳定性仍未做。
- **插件只读查询与安全模板已落地**（本轮 Batch 3）：`sdk.Querier` 独立于 `Sender`（既有实现零改动），适配器复用 `call` 实现 `get_login_info`/`get_msg`/`get_group_member_info`；`scopedQuerier` 按运行代次、`messages` 能力与后端注入三层门控，新增 `sdk.ErrQueryUnavailable`，`GetMessage` 返回前深拷贝消息段；`sdk.RenderHTMLTemplate` 强制 `html/template` 上下文转义，内置 `#render` 改为模板绑定范例。离线单测覆盖三动作解码、非正 ID 本地拒绝、能力/代次/后端门控、深拷贝与 `<script>` 转义；ADR 0009 与兼容矩阵 §1/§6 同步。真实账号查询往返未验证。
- **M4 B1 衔接细节已闭合**（2026-11-16，Batch 1）：`Context.Reply` 为无 `message_type` 的 `notice` 事件按 `group_id` 优先、`user_id` 其次推断目标；新增 `sdk.ReplyTargetID`（登记 `stable`）解析首个 `reply` 段的正整数 ID，兼容协议端的 string/int/int64/float64/`json.Number`。`get_msg` 拒绝非数组 `message` 并给出形状诊断，不回显正文；`bench-gate` 增加 `missing_text_replies <= max_missing` 检查，`cmd/bench-gate` 拆出可测 `run()`，退出码 0/1/2 与阈值覆盖均有 CLI 单测。归档 v2 证据仍 PASS。
- **M4 B1 首批插件已落地**（2026-11-16，Batch 2/3）：`plugins/system`（`builtin.system`）提供主人静默语义的 `#撤回` 与 `#状态/#统计`，状态来自 app 现有只读计数器、无 HTTP 自调、无存储全键扫描；`plugins/logier`（`logier.poke`）提供 `notice.notify.poke` 切片，`TargetID==SelfID` 严格过滤，`enabled`/`emoji_rate`/`category` 走 `ConfigView` 热更新，文本/表情双 provider 注入并有“文本失败→表情→固定短文本”的回退链。普通 app 默认挂载两者，`app.Options.DisableBuiltinPlugins` 让 `Otonashi-bench` 保持基准规则集纯净。fake OneBot WS 覆盖群/私聊送达与 `#撤回` 两次 `delete_msg`；真实图源/GPT、真实账号与真实协议端仍未验证。
- **M4 B2 渲染契约已落地**（`de70e12`）：`sdk.Renderer`（`Render` / `RenderWithFallback`、`RenderRequest`/`RenderOptions`/`RenderImage`/`RenderOutcome`）、`ErrRenderUnavailable`、`ErrRenderImageTooLarge`、`MaxRenderImageBytes = 8 MiB`；`Context.Render` 与 `TaskContext.Render` 恒为非 nil 门面，按"运行代次 → `render` 能力 → 后端注入"三层门控，成功返回字节副本、超限返回超限错误并由 `RenderWithFallback` 给可读文案。`internal/app` 用 `pluginRenderer` 把 `renderclient.Client` 桥接进 `pluginmanager.Options.Render`，`internal/render` 因此不进入 SDK；`sdk.Text`/`sdk.ImagePNG` 与 `internal/message` 互锁，现有插件与核心权限拒绝回复改用构造器。ADR 0010 记录契约与内置插件装配约定，`docs/INDEX.md` 登记。测试：`internal/plugin/render_test.go`（三层门控、副本隔离、超限、降级文案、任务上下文）。
- **`logier.jrys` 已落地**（`23a58e7`）：`#今日运势`/`#运势` 与 `#悔签`/`#重新抽取运势` 走 `KVStore` 跨日状态机（`fortune:<account>:<user>`，`date`/`index`/`re_drawn`），同日复用、悔签每日一次、跨日重置；`Now`/`Rand` 可注入，内置 11 条结构化签文；卡片用 `sdk.RenderHTMLTemplate` 绑定纯内联 CSS，渲染失败/超限/存储不可用分别降级为纯文本或友好提示。附带修正：新增默认业务插件后，能力白名单只允许 `messages` 的配置会在注册阶段报缺失能力（既有语义，README 已写明），`TestNewOmitsDebugPluginWhenDisabled` 改为在 `DisableBuiltinPlugins` 下继续验证调试插件省略；新增 `TestDefaultFortunePluginDeclaresStorageAndRender` 固定该行为。fake OneBot + 真实渲染客户端 + fake HTTP 渲染服务的闭环见 `jrys_e2e_test.go`。
- **`logier.sign` 已落地**（本轮 Batch 3）：`#签到`/`#今日签到`/`#打卡`；个人 `sign:user:*` 记录 `favor`/`days`/`last_date`/`last_gain`，首签 `1..10` 好感、重复不加分；群榜 `sign:group:*` 按 `favor` 降序、同分按 `userID` 升序，读改写由插件内互斥锁保护，私聊不读写群榜。`RandIntn`/`QuoteProvider` 可注入，内置 11 条离线寄语；时段问候按 `Now().Hour()` 五档；纯内联 CSS 卡片（480×620）失败降级纯文本，群榜读写失败均只隐藏名次，恢复后的重复签到补齐排名且不重复加分/天数。并发测试用 8 个成员同一群并发签到，末位名次为 8 以证明无丢分；`sign_failover_test.go` 另覆盖群榜读/写失败与恢复、个人记录读写错误。
- **原版业务源码对照已补齐（2026-11-16，Batch 2）**：仓内指定 `Jrys.js`/`Sign.js` 已找到并逐行只读核对，结果登记于 `docs/logier-source-comparison-2026-11-16.md` 并纳入 `docs/INDEX.md`。两个插件仅命令正则一致：旧 Redis 键与 SDK 命名空间不同且无迁移；无历史首次悔签额度不同；原版同分共享名次而 Go 按用户 ID 破同分；回复、远程资源和失败路径也不完全对等。累计天数、账号隔离、私聊跳过群榜、离线寄语、安全模板、文本降级及确定性排名等既有 Go 规范保留，未决兼容差异单列，本轮未读取或迁移真实旧数据。
- **Batch 1 并发与故障降级已闭合**（`273703e`）：`logier.jrys` 以可回收的账号+用户按键锁保护完整读-判-抽-写，渲染/发送在锁外；定向并发测试覆盖跨群首签/悔签、群私聊与账号隔离。`logier.sign` 群榜读失败与写失败统一降级，个人记录错误仍返回存储错误提示，恢复重试幂等。对应 Fast 为 50.1s。
- **真实业务卡片与发送上限已验证（2026-11-16，Batch 3）**：实际插件 HTML 经真实 `go-render` + Edge `157.0.4341.46` 生成普通运势、长昵称运势、重复签到、长寄语签到四张 PNG，保存于 `bench/env/results/logier-cards-20261116/`；CSS/PNG 分别为 480×700→960×1400、480×620→960×1240，四图均小于 8 MiB。逐张目视确认中文字体、换行、底部边框与页脚，无横向溢出或底部裁切；本轮修复签到缺失 `#ready` 节点及长寄语挤出页脚。有效 2048×2048 超 8 MiB PNG 已经真实 HTTP 客户端完整解码、应用桥接、SDK 门面与插件回复，两条 fake WS 用例均断言文本降级。Fast 与 Full 不自动运行真实浏览器，需按 `render_smoke_test.go`/`browser_smoke_test.go` 的环境变量显式执行。
- **渲染出站 WebSocket 缺口已闭合（2026-11-16，Batch 1）**：先用审查诊断复现默认策略下 `AllowNetwork=false` 仍向本机服务发出 1 次 WebSocket 握手（HTTP 0 次），确认是 `Fetch` 只覆盖页面子资源、WS 握手完全不经过该域。修复为三层：`Fetch` 继续判定页面子资源；页面创建时用 `Network.setBlockedURLs` 的 `http(s)` 模式阻断主框架 WS（Chromium 以 URL 的 http(s) 形式匹配 ws(s)，`ws://`/`wss://` pattern 不被接受，Edge 157 实测）；默认拒绝时以本机 `127.0.0.1:0` 的 sinkhole 监听器作为进程级 `--proxy-server` 并加 `<-loopback>`，覆盖页面级阻断表看不到的 dedicated worker WS。真实 Edge 回归 `TestChromedpEgressRealBrowser` 用 `httptest` 统计到达次数：拒绝时 HTTP 0、页面 WS 0、Worker WS 0；允许对照 HTTP 1、页面 WS 1、Worker WS 1。`TestChromedpInlineCardStillRenders` 验证 `data:`/`blob:` 内联卡片仍渲染。测试用页面完成标记 + 有界 5 秒等待，不以截图代替出站检查；Local Network Access feature 关闭只存在于测试启动路径。ADR 0006、README、兼容矩阵 §6 同步；WebRTC/Direct Sockets/QUIC 等非代理通道仍未验证。
- **群成员列表查询已作为可选 SDK 扩展落地（2026-11-16，Batch 2）**：不修改稳定接口 `sdk.Querier`，新增 `sdk.GroupMemberLister`（`GetGroupMemberList(ctx, groupID)`），插件通过公开 SDK 类型断言使用；`scopedQuerier` 恒实现该扩展并复用“运行代次 → `messages` 能力 → 后端注入 → 本地参数校验 → 后端可选能力”的门控顺序，后端不支持时返回 `ErrQueryUnavailable`，因此只实现原三方法的 fake 仍兼容。适配器复用 `call` 实现 `get_group_member_list`：非正群号本地拒绝，合法空数组返回非 nil 空切片，缺失 `data`/`null`/非数组/字段类型错误分别诊断且不回显昵称或名片，`user_id` 非正的损坏元素被拒绝。门面在返回前复制切片，插件改写不影响后端或下一次调用。测试覆盖四动作解码、非正 ID、空列表、`null`、缺失字段、非数组、字段类型、协议错误、取消、能力/后端/代次门控、旧 fake 兼容、切片隔离与 `TaskContext`；ADR 0011 与索引、ADR 0004 表、README、兼容矩阵 §1/§6 同步。仍只有离线 fake WS 往返，无真实账号证据。
- **`logier.marry` 今日老婆已落地（2026-11-16，Batch 3）**：规则 `^(#|/)?(今日老婆|marry)$`，声明 `messages`/`storage`/`render` 并由普通 app 默认挂载。状态按 `marry:<account>:<group>:<user>` 保存日期、成员 ID/名称与寄语索引；同日有效记录先复用，跨日重抽，损坏记录按无记录修复。成员来自 Batch 2 的 `sdk.GroupMemberLister`，过滤非正 ID、请求者和机器人，按用户 ID 去重排序，不携带原版硬编码排除账号；私聊、无候选、查询失败、存储读/写失败分别有友好提示且不写虚假记录。同账号+群+请求者的完整读-判-查-抽-写由引用计数按键锁保护，渲染与发送在锁外；并发测试证明 8 个请求只查询一次、只产生一个当天结果。卡片为 480×640、2x、纯内联 CSS，含成员名、`QQ`、日期、状态与离线寄语，长名称分级字号且页脚固定；失败或超 8 MiB 返回完整文本。fake OneBot WS + 真实渲染 HTTP 客户端闭环覆盖首次、同日不重查与超限降级；真实 Edge 生成首次/同日重复/长名称三张 PNG。README、兼容矩阵、源码对照与索引同步；真实账号仍未验证。
- **`logier.suangua` 算卦与悔卦已落地（2026-11-16，Batch 1，`a6232fa`）**：规则 `^#?(算一卦|算卦).*$`/`^#?(悔卦|逆天改命).*$`，声明 `messages`/`storage`/`render` 并由普通 app 默认挂载。64 卦数据逐字节内嵌（34966 字节，SHA-256 与源一致），状态按 `suangua:<account>:<user>` 只存 `date`/`index`/`re_drawn`，不存问题正文；同账号+用户完整读—判—抽—写由引用计数按键锁保护，渲染/发送在锁外。无历史首次悔卦 Go 抽 1 次、原版抽 2 次但最终契约等价；同日复用不重写；跨日/跨月/跨年、损坏记录、存储失败均有测试。问题文本剥离四前缀并做 120 字符截断，HTML 用 `html/template` 转义；卡片 560×900、2x，完整卦象/日期/状态/页脚，渲染失败或超 8 MiB 回全文。fake OneBot WS + 可解码超 8 MiB PNG 降级、8 路并发只抽一次、锁回收均通过。JS `$` 匹配末尾换行、Go 不匹配已登记。
- **`logier.emojihub` 表情包仓库已落地（2026-11-16，Batch 2，`c8001a0`，默认无素材）**：23 条规则按 `EmojiReg.json` 原顺序/大小写/别名移植为有序表，首个匹配优先；内嵌 21 类 `EmojiIndex.json`（130296 字节，SHA 与源一致）。只声明 `messages`，配置 `enabled`/`custom_rate`/`blacklist[].categories` 每事件重读；群专属黑名单优先 `default`、私聊用 `default`、空群条目覆盖 `default`。通用仓库先排除禁用分类，自定义概率也尊重黑名单（修复原版绕过）。复用 `EmojiProvider`；默认 provider 返回内部哨兵，用户看到“素材暂不可用：当前构建未内置离线素材”，绝不把占位图报告为已迁移图库。**输出边界已在 `2af77bc` 收紧**：只接受 `base64://` 内联 PNG/JPEG/GIF，先限编码长度与 8 MiB 解码字节，再限单边 4096/8 Mi 像素/GIF 64 帧与帧像素总和，完整解码后才由已验证字节重建仅含 `file` 的图片段；URL、`file://`、磁盘路径、其他 scheme、非法 base64、文件头/截断图片均只发固定失败文本，provider 附加字段不透传，GIF 动画保留。23 条别名/大小写、黑名单优先级、全禁、概率 0/1/0.25、自定义空、配置异常、开关重载、provider 失败/取消、有效 PNG/JPEG/动画 GIF、拒绝来源、大小/尺寸/GIF 边界与 fake WS 发送断言均覆盖。
- **通知身份与数字字面量边界修复（2026-11-16，Batch 4）**：`internal/adapter/onebotv11` 的 notice 解码不再把无 `user_id` 根 sender 的 `nickname/card/card_old` 直接绑定到同事件的 `member` 身份——这类名称没有身份归属，现先丢弃，再仅用 `user_id` 一致的 member 重建；根 sender 自带一致 `user_id` 时其名称仍优先、member 只补空字段。fake WS 覆盖未绑定昵称不进入入群欢迎、退群文本用已验证 `card_old`、错身份仍数字 ID。`sdk.exactDecimalInt64` 与 `deer.deerExactDecimalInt` 先做 JSON 数字语法校验（`json.Valid`），因此 `1e--2`、`1e+-2`、`1.`、`01`、`+1`、`1e`、`.5`、`1.2.3` 不再被指数/小数逻辑“解释”成合法 id；`1e2`/`1E2`/`1e+2`/`23.0` 仍精确接受，近整数与溢出继续拒绝。公式与用例见 `pkg/plugin/sdk/reply_test.go`、`plugins/deer/deer_identity_test.go`、`internal/adapter/onebotv11/notice_event_test.go`。
- **`logier.help` 离线帮助菜单已落地（2026-11-16，本轮 Batch 2）**：原版 `apps/help.js` 的 6 前缀 × 5 后缀正则逐字移植，只对 `message` 生效，声明 `messages`/`render`。菜单不再静态宣传：`internal/app` 的 `helpAvailability` 每次读取 `Manager.RunningPluginIDs()` 与分层 `ConfigView`，只显示当前账号/群中运行且启用的 jrys/sign/marry/suangua/emojihub/hello/cpmaker/poke/deer/help/welcome/exit 能力；动态卸载立即消失，设置重载下一事件生效，插件不 import `internal/*`，未新增通用 SDK 注册表接口。该批次目录不出现塔罗、天气、定时图、保存表情包等未迁移功能，明示 emojihub 默认无素材、poke 未接真实 GPT/图源；群聊专属与未来主人专属条目分别按场景/`Permissions.IsMaster` 过滤，最多 6 组/每组 10 条/总计 24 条、组名 20 字/标题 24 字/说明 34 字截断。**2026-11-16 边界修复（Batch 4）**：旧 `170+42×组数+78×行数` 公式在默认 12 条菜单就比真实内容少约 18 px，导致最后一组与说明重叠（真实 Edge 复现：末组底 765.28 px > 说明顶 746 px）；改为每个条目固定 97 px（两行标题 + 两行说明 + 内边距/边框），组基数 45 px、行距 106 px、卡面固定开销 206 px，说明/页脚 `margin-top:auto` 贴底，并按每页最多 4 组/8 行/1280 px 分页（组不拆分、页脚 `1/N`、多页先全部渲染再发送）。默认目录的 `鹿榜/戒鹿榜` 补 `GroupOnly`，私聊不再宣传群榜。加入 Hello 与 CP 后默认目录 14 条/7 行/1164 CSS px；真实 Edge 五张 PNG（640×1164/420/560/1213/895 CSS；1280×2328/840/1120/2426/1790，443439/259673/315806/364614/300967 B），新增 `TestHelpCardGeometry` 可失败断言：分组不重叠、末组早于说明、说明早于页脚、内容/页脚在卡片内、无横向越界、无行钳裁切（`help-geometry-20261116-batch6.json`）。60 种合法别名、6 类反例、禁用/分层开关/设置重载、运行快照、空目录、长条目、转义、文本降级均覆盖。当时主题/DIY 未迁移；2026-11-17 Batch 14 已补默认主题版式与本地素材，`HelpTheme.js` 的 DIY 主题切换仍未迁移；浏览器证据不等于真实账号证据。
- **`logier.cpmaker` 离线今日 CP 已落地（2026-11-16，本轮 Batch 3）**：原版 `apps/CPmaker.js` 的 4 别名规则与 priority 5000 逐字移植，只对 `message` 生效，声明 `messages`/`storage`/`render` 并由普通 app 默认挂载。群聊通过 `GroupMemberLister` 抽取，排除机器人/请求者、明确其他群成员、按 ID 去重排序，不携带原版硬编码排除账号；随机源可注入并归一化负数/大数。状态键 `cpmaker:<account>:<group>:<user>`，存 `version/date/partner_id/partner_name`；同一天有效记录直接复用且不查成员（原版先查成员再判日期，Go 明确改进），跨日重抽；保存的是当日展示快照，对象退群/改名不自动替换；发送失败后重试复用已保存记录。损坏 JSON/未知版本/缺 partner 按无记录修复，读/写失败不伪造。读—判—抽—写由引用计数按键锁保护，渲染在锁外；8 并发同用户只查一次。名称沿用原版 ASCII/CJK/CJK 标点/全角白名单、空值 `七娃`、6 字符上限，群名片优先。离线卡片 480×640、2x、纯内联 CSS，展示双方名称、对象 QQ、日期、首次/复用状态与说明，无远程图片/头像/字体，不调用 `api.xingzhige.com`；渲染失败或超 8 MiB 发完整文本。私聊明确提示只能群聊，分层 `enabled` 与畸形默认开启均有测试；`cp_e2e_test.go` 用 fake OneBot WS + 真实 HTTP 渲染验证图片发送、同日不重查和 >8 MiB 真实可解码 PNG 的完整文本降级。真实 Edge `cp-first`/`cp-repeat`/`cp-long-name` 三张 960×1280、732502/732724/735579 B；13 张 logier + 12 张 deer + 5 张 help 共 30/30 PASS，既有 22 张逐字节相同（`browser-smoke-20261116-batch7.log`）。原版图片接口、旧 Redis 与真实 QQ 未验证，不能宣称图片效果对等。
- **`logier.hello` 离线问候已落地（2026-11-16，本轮 Batch 2）**：原版 `apps/Hello.js` 的 10 短语锚定正则与 priority 4999 逐字移植，只对 `message` 生效、只声明 `messages` 并由普通 app 默认挂载。处理器在正则命中后再要求整条消息全部为 text 段且整串精确等于短语，图片/At 混入不能借拼接文本通过；跳过自身、非正账号/用户与缺群号的群事件。原版把消息交给 GPT，`GPTKey` 未配置直接 `return false`、源码无离线语料；Go 新建 `assets/hello.json` 五个时段各 4 条原创中文问候（**不是原版文本**），随机源可注入、越界回退首条。时段沿用原版 `getTimeOfDay()` 四桶（0–5 凌晨、6–11 上午、12–17 下午、18–23 晚上），`noon` 因原版无中午桶同时接受上午/下午，错位时追加“现在是<period>，记得按自己的作息来。”。分层 `enabled` 每事件重读、缺失/畸形按开启；群聊 `At+文本`、私聊纯文本，无图片/头像/网络。测试覆盖 10 短语、At 目标、私聊无 At、10:00/23:30/02:00 与 noon 双向、关闭/畸形开关/群层关闭、非精确与混合段/自身/缺群号、语料五时段与 period 边界、越界随机，以及默认装配与帮助 17 条单页（Batch 8 扩容后；本轮落地时为 14 条）。GPT 配置、模型与在线失败策略未迁移，不能宣称与原版文案对等；真实 QQ 未验证。
- **Batch 3 浏览器与清单收口（2026-11-16）**：导出入口从 7 张扩到 10 张（新增 `suangua-first`/`suangua-exhausted`/`suangua-long-all`），真实 Edge `157.0.4341.46` + 真实 `go-render` 全部 PASS（10.9s）。输出 `[workspace]\音无\verification-logs\logier-cards-20261116-171218`：七张既有卡片与基线逐字节相同；三张算卦 560×900→1120×1800，885486/907954/991194 字节，均 < 8 MiB。长昵称/长问题与右上印章重叠，给 `.requester`/`.question` 加 `padding-right:84px` 后重导出重渲染，最终页脚完整、无底部裁切；十份 HTML 无外部资源引用。同批复跑出站回归：拒绝 HTTP 0/WS 0、允许 HTTP 1/WS 2、内联卡片 4110 字节 320×200 通过。源码对照扩为五份 app + `getdate.js` + 三份 data，新增三向结论与证据分级；剩余 16 个 logier app 的迁移清单（源码/规则/依赖/观测/状态/建议）落在 `docs/logier-migration-inventory-2026-11-16.md`。仍只有静态源码、fake WS 与真实浏览器证据，无真实账号证据。
- **`logier.welcome` / `logier.exit` 离线通知已落地（2026-11-16，本轮 Batch 3）**：使用真实 OneBot `notice.group_increase` / `notice.group_decrease`，默认装配、分层 `enabled`，`DisableBuiltinPlugins` 下隔离并断言运行列表为空。welcome 内嵌原版 126 条欢迎语（8444 字节，SHA-256 与源一致），注入随机源，身份一致昵称 → `GetGroupMemberInfo` → 数字 ID；KVStore 键 `welcome:<account>:<group>` TTL 30s，引用计数锁覆盖 Get→判→Set，释放后查询/发送；先写冷却再发送，发送失败仍消耗；存储不可用/读/写失败不发送并返回可诊断错误；并发同群只发一条，账号/群隔离。exit 仅使用身份一致 `card_old`/`nickname`/`card`，否则数字 ID，不查询已退成员、无冷却、未知 subtype 不编造原因。两者均 At/纯文本、无头像/图片/公网。fake WS 覆盖标准最小 notice、查询回退、30s 边界、并发、隔离与退群纯文本；真实 Edge 复跑 logier 10 + deer 12（22 张与旧回归逐字节相同）+ help 3，25/25 PASS、20.885s（测试 20.77s；日志 `browser-smoke-20261116-batch3-final.log`），新的 help 正常卡 1280×1612/390680 B。旧 Redis 与真实 QQ 未验证，只承诺单进程锁。
- **验证日志采集与退出状态已修复（2026-11-16，本轮 Batch 2）**：复现 `Verify-All.ps1` 的 `2>&1 | Tee-Object` 只合并成功流与错误流，而 `Test-Go.ps1` 的 `Write-Host` 写入 PowerShell 信息流（stream 6），因此没有 Go 标准输出的成功 Fast 可能不生成日志文件，Full 日志也缺验证头与最终结论；此前“Tee 在 exit 前未刷新”的归因不成立。改为 `Verify-All.ps1` 独占 `StreamWriter`，用 `*>&1` 合并信息流、正常输出与错误输出并逐行 flush；日志记录仓库绝对路径、完整 HEAD、分支、工作区状态、Level、并行度、Go 工具链、PowerShell 版本、起止时间、耗时、退出码和唯一 PASS/FAIL。`Test-Go.ps1` 捕获原生命令退出码并显式 `exit`，失败路径也先写日志再退出；`-LogDirectory`、F: 缓存与环境恢复行为保持不变。真实 Fast 在 `2af77bc` 用时 25.9s PASS（`verification-logs/verify-2af77bc-20261116-182116-fast.log`）；编译失败临时夹具 exit 1、缺失工具链 exit 1、伪造子脚本 exit 7 均保留 FAIL 与原因；`Write-Host`/stdout/原生 stderr 三路探针全部进入日志。build、vet、test 检查范围未削减。
- **仍未验证（M4 B2）**：真实 QQ 展示、发送结果与账号侧字体效果仍无证据；fake WS、fake HTTP 和真实浏览器截图都不能替代真实账号验证。`logier.emojihub` 默认没有随包真实离线素材/远程图库，默认只发“素材暂不可用”；`plugins.emoji_library_root` 默认根与 `plugins.emoji_library_roots` 账号映射已接线（Batch 12），但未提供真实 21 类素材，也没有“真实账号 + 真实素材”的图库证据（双账号只由临时夹具证明）；`logier.poke` 的 GPT/在线图源未接线；`logier.hello` 只有 Go 原创离线语料、未迁移 GPT 文案/模型；`logier.cpmaker` 用离线卡片替代 `api.xingzhige.com`，未验证原版图片效果；算卦原版随机装饰图、预备消息与 10 秒撤回未复刻；`logier.welcome`/`logier.exit` 的旧 Redis 冷却与远程头像未迁移，真实进退群事件、真实 QQ 名称/群号未验证。真实 Edge 基础与十三张 logier 卡片冒烟已跑；页面主动发起 HTTP/WebSocket（含 Worker）时的出站拦截已由 `TestChromedpEgressRealBrowser` 专项验证，但 HTTP/WS 到达计数不等于完整会话，WebRTC/Direct Sockets/QUIC/WebTransport 等非 HTTP 代理通道仍未验证，不能表述为全协议隔离。
- **待人工完成（本轮不动作，仅登记）**：仓库当前是 **public**，而文档与证据里有真实 QQ 号（`<bot-account>` 等）与本机绝对路径 `D:/...`，建议改为 private；分支保护（Require status checks → `Full 门禁（含单元测试）`）未开启，因此 CI 红目前仍不阻止合并。
- **`logier.tarot` 三模式离线切片与帮助/浏览器收口（2026-11-16，本轮 Batch 3）**：在 Batch 2 单牌切片上补 `#占卜` 三牌与 `#彩虹塔罗牌`，原版 `Tarot.js` 三条规则逐字保留、priority 5000；78 张数据仍逐字节内嵌（98,786 B，SHA-256 `71116763...B0320BD`，CRLF，NOTICE 注明本机工作副本哈希）。三牌用三次部分 Fisher-Yates 无放回选 0/1/2，再逐张独立正逆位，注入 0 不重试；彩虹只从 0..21 大阿尔卡那抽取，`(id*16+8)%360` 生成内联 HSL。单牌/三牌/彩虹三种 640 px 内联 CSS 卡片，三牌逐页 `n/3` 并注明 formations 未被原版使用、不宣称过去/现在/未来（该开发说明已在 Batch 9 改为“本次抽取三张不同的牌，每张分别解读”普通用户文案）；所有页先渲染成功再发送，群聊仅第一页 At、私聊无 At，任一页失败/无 renderer/>8 MiB 整段文本回退。帮助默认目录扩为 5 组/17 条/9 行/1433 CSS px，分页上限 5 组/9 行/1500 px，塔罗三条在群聊和私聊都可见，群专属集合仍为 `今日老婆`、`今日CP`、`鹿榜/戒鹿榜`、入群、退群。证据：`tarot_internal_test.go`/`tarot_test.go` 覆盖 78×2 朝向、三牌无放回、彩虹边界、三页发送、任意页失败整段回退；`tarot_e2e_test.go` fake OneBot + fake `/v1/render` 跑通单牌/三牌/彩虹/超限文本与默认帮助私聊/群聊三标题；`render_smoke_test.go` 导出 20 例 logier（新增塔罗 7），真实 Edge `157.0.4341.46` 20/20 PASS、35.50s，7 张塔罗 PNG 均 < 8 MiB；`TestTarotCardGeometry` 7/7 PASS、证据 `verification-logs/tarot-geometry-20261116.json`；帮助 5/5 + deer 12/12 回归 PASS、43.06s，输出 `verification-logs/smoke-help-deer-batch3/`，帮助几何 `help-geometry-20261116-batch8.json` 5/5 PASS。此前 bullet 的 14 条/1164 px 与 batch6/batch7 证据是历史状态，本条 17 条/1433 px 与 batch8 为当时版式；2026-11-17 Batch 14 已改为 825/1278，见下条。2026-11-17 最终同批复跑 37/37 PASS（33.49s，`browser-smoke-20261117-batch8-final.log`，输出 `batch8-final-20261117`），37 张 PNG 与既有各目录逐字节相同；几何复跑 7/7（11.89s）与 5/5（4.85s），日志/JSON `tarot-geometry-20261117-final.*`、`help-geometry-20261117-final.*`。原版 Gitee 牌面、Puppeteer、远程字体、GPT 均未迁移，`formations` 未被原版使用；只有 fake WS 与真实 Edge，没有真实 QQ 证据。**2026-11-17 Batch 9（`2f8e65a` + Batch 2 `7f2853a` + Batch 3 本提交）已把用户卡片中的 formations/源码说明改为普通文案，新增混合正逆位三牌与彩虹 0 号真实浏览器证据，并把说明/页脚重叠界线收紧到说明底部；可选本地图库快照与 app 装配见下一条。**
- **可选本地表情图库与 app 装配（2026-11-17，Batch 9）**：`emoji_library.go` 新增根约束、只读、manifest 驱动的 `EmojiLibrary` 快照：固定 `manifest.json`、version 1、严格 JSON、1 MiB manifest/256 唯一文件/64 MiB 总字节/单图 8 MiB + 4096 边 + 8 Mi 像素 + GIF 64 帧，复用 `emojiImageValidateBytes` 完整解码，加载后不再读盘；`Emoji(ctx,category)` 返回最小 `base64://` 图片段，`EmojiCategories()` 供稀疏仓库相交，`Rand` 可注入，负数/极大值归一化，取消与并发安全。普通 `plugins.emoji_library_root` 为空保持默认占位/缺素材文本；非空且内置插件启用时在协议流量前加载，失败关闭已打开资源并返回 `plugins.emoji_library_root: ...` 诊断；`DisableBuiltinPlugins` 跳过，bench 不打开。同一快照注入 poke/emojihub，帮助只读布尔切换文案；无按账号独立图库（Batch 12 已补账号映射，见下）。emojihub 通用仓库与实际分类相交、`default` 不混入 21 类池、缺分类/自定义缺失/黑名单有专门文本；poke 统一最小内联图片边界并保留目标过滤/回退。证据：`emoji_library_internal_test.go` 覆盖夹具 PNG/JPEG/动画 GIF、严格路径/manifest/预算/解码/只读/源变化/句柄释放/并发/取消；`emojihub_test.go` 覆盖稀疏库与文本；`emoji_library_e2e_test.go` 用普通 YAML + 临时 manifest + fake OneBot 断言指定分类、仅一类仓库、动画 GIF 原字节、缺分类/黑名单、poke 目标过滤与实际图字节、帮助图库文案；`config_test.go` 覆盖字段/相对/空白/UNC；`internal/app` 覆盖无效库启动前报错与 bench 跳过。真实 Edge Batch 9 一次渲染 24 logier + 12 deer + 6 help = 42/42 PASS（35.47s），30 张既有卡与 batch8 逐字节相同，7 张旧塔罗因文案/高度变化、4 张新塔罗与 1 张图库帮助卡新增；塔罗几何 11/11、帮助几何 6/6（6.64s/3.53s），间距 8.00/6.00 px。符号链接越界用例因 Windows 权限 SKIP，不能计为通过；没有真实 21 类素材、真实 QQ、旧 Redis 或 Node 黄金差分。
- **deer 边界修复与好友/帮鹿迁移（2026-11-16，Batch 1–3）**：在既有个人月历/群成员查看/月榜基线上，Batch 1 `2e9df20` 修复四处已复现边界：单次时钟快照（`deerNow{Month,Today}`，跨日/跨月/跨年/闰日）、严格月记录（`strict.go` 检查重复键/尾随 JSON/规范用户与日期键/缺失或 null 容器/计数）、月合计溢出前置拒绝、At 精确解析（string/int/uint/float/json.Number，拒绝小数/NaN/Inf/≥2^53/溢出/非正数）；旧 overlay 四组探针先 exit=1 复现，再整理为 `deer_internal_test.go` 回归。Batch 2 `cc2dc6c` 迁移持久好友管理：`deer:friends:<accountID>:<ownerID>`、`version/owner/trusted`、精确集合、owner 锁、A 添加 B 表示 B 帮 A、统一“At > reply > tail”目标解析、群过滤/查询失败区分/私聊 ID/20 人截断、离线好友卡；Fast 30.67s。Batch 3 迁移 `帮鹿`：精确授权、群目标成员校验、单时间快照、`mutateHelpLocked`、固定“好友键锁 → 月份键锁”、撤销竞争语义、无每日额度、文本降级；`deer_render_smoke_test.go` 扩为 12 例真实处理器请求，真实 Edge `157.0.4341.46` 渲染 deer 12/12 + logier 10/10、22/22 子测试 PASS、无 skipped（纯 deer 18.68s、整体 18.793s）。Batch 1/2 Fast 31.07s/30.67s PASS（`verify-f80e144-20261116-195235-fast.log`、`verify-2e9df20-20261116-200034-fast.log`）。源码对照与迁移清单落在 `docs/deer-source-comparison-2026-11-16.md`、`docs/deer-migration-inventory-2026-11-16.md`，README/矩阵/索引同步。旧 Redis 迁移、真实账号仍未实现；最终 HEAD Full 与完整证据见 `[workspace]\音无\verification-logs` 的 Batch B2 报告，不能宣布整个 deer、logier 或 B2 完成。
- **有界自定义图片命令、目录与帮助可见性（2026-11-17，Batch 10）**：`logier.customapi`（priority 5000、仅 messages）把原版 `CustomApi.js` 的“`FunctionName` 拼正则 + `imageUrls` 远程图源”收窄为“有界字面命令 + 本地图库分类”。`commands` 原始 JSON ≤32 KiB、≤32 条、command/category 各 1..64 rune；拒绝首尾空白/控制字符/空字段/错误类型/重复命令/未知或重复字段/保留命令 `#图片指令`/trailing JSON；`[]` 明确清空；任一不合规整份失效（不调 provider、不回复、不吞消息）。每条消息只读一次 `c.Config`，解析成值快照；完整文字精确匹配（`a.b`/`A+B` 当字面）；命中只取一次 provider 图并复用 `emojiImageVerifySegment` 重建最小 `base64://` 图片，丢弃 provider 附加字段；缺分类/失败/取消/发送错误各有固定语义。`#图片指令` 回复有界目录（≤32 行，只列当前层可服务命令 + “共 N 条”，三种空态分开，不泄露路径/分类名/文件名；Batch 11 起扩为四种并单独区分“与现有消息命令重名”，见下一条）。`internal/app` 注入同一 `emojiLibrary` 快照并给 `helpAvailability` 增加 `customAPI` 窄判定：`#图片指令` 仅在切片运行、当前层 `enabled` 且确有可服务命令时出现在帮助菜单（Batch 11 起还要该命令未被 `MessagePatternClaims` 保留）。默认无图库构建当时为 5 组 17 项 1 页 1433 px，条目可见时按既有行/组/高度上限分页为 2 页（1376 px + 560 px）；2026-11-17 Batch 14 后为 5 组 17 项/1278 px、条目可见仍单页 1278 px。修复了一处捷径判断 bug：`Active` 原先在 `enabled` 缺失时提前返回 true，会让空覆盖场景错误显示条目，现改为只在 `enabled` 显式为 false 时提前返回 false。测试覆盖 13 类配置边界、分层整字段替换、单条消息只读一次快照、字节保真、非内联拒绝、目录有界/有序/拷贝隔离、handler+目录+帮助三方一致、真实落盘图库夹具下六种 app 可见性、普通 YAML→`app.New`→fake OneBot 的目录四场景，以及 bench 不注册该切片。真实 Edge 只重跑帮助 8 例：`TestChromedpSmoke` 8/8（7.91s）、`TestHelpCardGeometry` 8/8（4.42s，`help-geometry-batch10.json`），旧六张与 batch9 逐字节相同，两张新 customapi 卡已目视。Windows 边界：真实 junction 夹具证明根外 junction 被 `os.Root` 拒绝并返回 manifest 条目名，根内绝对 junction 同样被拒绝（`path escapes from parent`，属允许限制、不放宽）；符号链接越界仍因本机无创建权限 SKIP，不能计为通过。四个模块的 Full 门禁与最终报告见本轮唯一报告；仍无真实 QQ、旧 Redis 或真实 21 类素材。
- **customapi 冲突保留与门禁产物隔离（2026-11-17，Batch 11）**：复核确认 P2“`早上好` 配成图片命令后同一消息双发”的根因是 `sdk.Stop` 只停当前插件规则、priority 5000 只排序；按复核建议不改 SDK 语义，新增 `internal/plugin.Manager.MessagePatternClaims`（只读复制规则 Pattern、锁外匹配、只认 `message` 且 Pattern 非空的规则、catch-all/notice 不保留、`excludePluginID` 排除自身、动态 Load/Unload 即时生效），`logier.customapi` 增加 `CustomAPIReservedFunc`，命中保留字面静默 `sdk.Next`；目录与帮助统一走 `classifyCustomAPICommands`，空态从三种扩为四种并区分重名/缺素材/混合，`#图片指令` 自身固定在保留判定之前处理。Batch 2 在普通 `app.New` 注入 `plugins.MessagePatternClaims` 闭包，`customapi_reserved_e2e_test.go` 用真实 `config.Load`→`app.New`→fake OneBot + fake render 覆盖默认层/普通组/账号:组/私聊、仅冲突/混合/清空/禁用/缺分类，并断言冲突字面只有一条内置问候、无图片段、帮助 HTML 仅冲突时隐藏；`help_catalog_test.go` 补保留项隐藏/混合层可见。门禁脚本同步根治“每轮在 `bench/tools/sqlite-diag` 生成 `sqlite-diag.exe`”的问题：每次运行创建独占 `gotmp/build-output/build-<yyyyMMdd-HHmmss>-<8 位随机>`，`go build -o` 写入该目录（纯库模块退回普通 build，当前四模块均有 main 包），`finally` 只回收本次目录并校验直接子目录、命名、父/子级重解析点，回收失败写入日志并以非零退出、不覆盖原失败码；仓库外合成 fixture 验证成功（exit 0、环境恢复、目录回收）、编译失败（exit 1）、测试失败（exit 1）与清理失败（门禁本身通过但 exit 1、无 PASS 文案）四条路径，42 个合成源文件（3 份脚本副本 + 12 个模块文件 ×3 + 2 个故障注入文件 + 1 个 exit 探针）已保存在 `gotmp/script-fixture-b11`。帮助 8 例请求重新导出为 `help-render-requests-batch11.json`（46,898 B），与 batch10 SHA-256 相同，故未重跑 42 图；仍无真实 QQ、旧 Redis、Node 黄金差分或真实 21 类素材，保留判定也只覆盖当前进程内已注册规则。
- **按机器人账号选择本地图库（2026-11-17，Batch 12）**：`plugins.emoji_library_roots` 在 `emoji_library_root` 默认根之上增加 ≤16 条账号映射（显式空值计数）。`internal/config` 用自定义 `UnmarshalYAML` 拒绝 yaml 对 int64 键的强转：键须 `!!int`/`!!str`、规范正十进制、拒绝 0/负数/`+10`/`01`/`1.0`/`1e1`/空白/溢出/重复；值须 `!!str`，仅确切空串表示禁用，`null`/bool/number/sequence/mapping 拒绝，非空值禁首尾空白且沿用绝对本地目录/无网络路径；`config.Load` 另用 probe 检测被 yaml 在字段级 Unmarshaler 前短路的 `null` 字段，`Config.Validate` 对程序化表复查。`internal/app` 新增 `emojiAccountTable`：默认根优先加载、账号 ID 升序、同 `filepath.Clean` 根共享同一只读快照并只计一次；所有实际加载快照聚合原始图片 ≤64 MiB（`EmojiLibraryBudgetBytes`，私有测试可收窄、用户配置不可放大），错误定位到 `plugins.emoji_library_root` / `roots[<id>]`；`DisableBuiltinPlugins` 仍完全跳过。`plugins/logier` 新增 `EmojiProviderForAccount` 与不可变 `emojiSelection`，customapi/emojihub/poke 在各自 enabled 检查后按 `c.Event.SelfID` 只选一次；selector 答案权威，显式空不回退默认根、其他账号或 poke 占位图，并有三条账号级无素材文案；帮助的 notice、两条描述与 `#图片指令` 可见性按 `EmojiMaterialForAccount` 逐事件选择，旧单根部署保持进程级布尔。测试：`emoji_account_test.go` 7 例（两套真实临时库、同群不串图、每事件只选一次、显式空、旧注入/零值、reserved 静默、4 goroutine×6 轮交错）、config 键值/Null/预算边界、app 账号表/同根共享/聚合预算/失败定位、help 按账号，以及 `account_library_e2e_test.go` 两个真实 `config.Load`→`app.New`→fake OneBot 双账号场景（默认根+覆盖/显式空/未映射与无默认根不借图，覆盖 customapi/emojihub/poke/hello/help/目录/启动后删源仍发旧字节）。帮助 8 例请求与 batch11 SHA-256 相同，账号 4 例 HTML 与 batch10 `help-customapi-1`/`help-normal` 逐字节相同（12 与 `help-normal` 相同是当时未修正的错误语义，已被 Batch 13 取代），未新渲 PNG/几何；本轮无 Edge，不声称浏览器重跑。仍无真实 QQ、旧 Redis、Node 黄金差分、真实 21 类素材。
- **账号帮助三态收口（2026-11-17，Batch 13）**：`plugins/logier/help.go` 增加“账号无素材”第三态（notice 明说“当前账号没有可用表情素材，相关表情命令只返回文字说明”），`NewHelp` 在 `Catalog` 为 nil 时同时构建有图库/账号无素材目录，`handle` 按选择器结果三分支；账号级状态覆盖旧 `EmojiLibrary` 布尔，不回落默认根、其他账号或离线占位图，选择器为 nil 的旧单根/零配置仍保持旧默认或图库文案。测试覆盖旧默认/旧图库/选择器覆盖旧布尔/空菜单/并发分类/自定义 Catalog，普通装配逐页断言 notice、真实 `send_msg` 目标与单段 text，并验证账号 12 在 render 500 时仍只发一条完整 At+text 菜单、旧单根与零配置文案不变。请求重导出：旧 8 例仍 46,898 B/SHA `25B9D169…E5CC` 且逐例 HTML 相同；账号 7 场景（10/11 有图库两页、12 显式空、13 无默认未映射、12 空菜单）为 `help-account-render-requests-batch13.json`（41,357 B），10/11 两页与 batch10 customapi 两页逐字节相同，12/13 无素材页 4,715 字符/SHA 前缀 `1172A044B171B044`，不再等于 `help-normal`。本机无 Edge/Chrome，未重跑账号无素材卡；Batch 3 同时执行 `gotmp` 实际清理，清单见本轮唯一报告；迁移计数保持 13 个 Go 切片 / 12 个未迁移 app。
- **签到/帮助原版样式还原（2026-11-17，Batch 14）**：`sign_card.go`/`sign.go` 按原版 `apps/Sign.js` 重做 800 px 白底圆角、135° 浅蓝渐变头栏、80 px 圆形头像、19 px 蓝色问候/昵称、15 px 灰色签到行、居中 20 px `2006/01/02` 日期、760×428 圆角插画、灰色斜体寄语、`#f8f9fa` 底栏与蓝色数值；短昵称 720 px、长昵称 780 px，`#ready{height:100vh;min-height:720px}`，页脚贴底，不再沿用 1433 px 旧帮助高度或挤压原版间距。`help.go` 按 `resources/help/index.html`/`index.css`/`theme/default/config.js` 重做 825 px 三列：`help-main.png`（原版 `main.webp` 底部 alpha 渐隐）与 `help-bg.jpg`（原版 `bg.jpg` 顶裁 825×1400）、50 px 白字标题/16 px 副标题、15 px 圆角 `rgba(6,21,31,.5)` + blur(3px) 面板、`#ceb78b` 18 px 分组/16 px 命令、13 px 白色说明、40 px `icon.png` sprite（500 px、`x=(n-1)%10`、`y=(n-1)/10`）、6 组/12 行/1500 px 分页、页脚 `Otonashi · 音无` + `Otonashi v0.1.0 · n/m`。四个素材全部 `//go:embed` 为 `data:` URI；`template.URL`/`template.CSS` 避免 `#ZgotmplZ`；帮助请求体约 3.11 MB，低于 go-render 默认 4 MiB。真实 `go-render` + Edge 157 以 `-allow-network=false` 渲染 4 签到 + 7 帮助 + 5 账号 = 16 张 PNG，全部 200 且 < 8 MiB，逐张目视头栏/日期/插画/寄语/面板/三列/页脚/裁切；`TestHelpCardGeometry` 改用 `#ready`/`.container`/`.cont-box`/`.copyright` 后以 7 例新请求在真实 Edge 下 7/7 PASS（2.39s，`help-geometry-current.json`）。`TestSign|TestHelp`、`TestCaptureSignStyleRenderRequests`、`TestCaptureHelpRenderRequests`、`TestCaptureAccountHelpRenderRequests` 通过。缺项：参考签到插画“和服少女红伞樱花”本地缺失，使用原版默认 `gallery/114388636.webp`；真实 QQ 头像未请求，用昵称首字；HYWH-65W/NZBZ 商业字体未内嵌；帮助角色图渐隐/页脚对比度仍与原版有差异；主题/DIY 仍未迁移。浏览器截图不是真实 QQ 证据，本轮未向 QQ 发送新版卡片。
- **M0 契约回放第一切片已落地（2026-11-17，Batch 1–3）**：新建 `Otonashi/internal/contractreplay`，`SchemaVersion=1`、`SuiteName=otonashi-m0-contract-replay`，严格 manifest（4 MiB/64 case/256 KiB 事件/64 action/32 error/128 store op 等上限，未知字段/尾随 JSON/重复 case/必填/枚举/冲突全拒绝）与 `*SchemaError{Code,Path,Detail}`；`CanonicalEvent` 输出全字段规范事件，比较器用 `big.Rat` 精确比较数字、内联 base64 只显示长度、对象键顺序无关而数组顺序严格；执行器用真实 `plugin.Manager`、`dispatch.Dispatcher`、`storage.Memory`、`pluginconfig.Registry` 与真实 `onebotv11.Client`，wire 传输由 `httptest` + `coder/websocket` 的本地 OneBot v11 服务端驱动，每例 45s，状态 `PASS/FAIL/NOT_RUN/ERROR`，`NOT_RUN` 永不转 PASS。Batch 1 `b3a2490`（schema/比较器/真实 decoder 6 例）、Batch 2 `e544304`（真实核心 + B1 core 16 例 + B1 插件 15 例，共 37 例）、Batch 3（本提交）补 `cmd/contract-replay`（可重复 `-manifest`、确定性 JSON、stderr 摘要、`-json` 0600、退出码 0/1/2）、`internal/contractreplay/product_test.go`（真实 `config.Load → app.NewWith(DisableBuiltinPlugins + system) → 假 OneBot → dispatcher → plugin manager → system → wire` 的薄装配，只注册一个产品插件）与 `docs/contract-replay-m0.md`，同步 README/矩阵/索引/本计划。边界：只启用 `synthetic + static-spec + synthetic-complete`；没有历史日志脱敏 manifest、Node 黄金差分、真实 QQ、真实图库素材或完整 built-in 装配；除 `send_msg`/`delete_msg` 外的动作未覆盖。三份清单可复跑且两次 stdout 逐字节一致；最终 Fast/Full 证据见本轮唯一报告。
- **M0 门禁补修与自动回归（2026-11-17，Batch 1/3）**：`profiles.go` 闭合 profile/transport/trace 校验；`synthetic-complete`+`missing_fields`、decoder 静默/空断言、非 silent 空断言在加载期拒绝；`unresolved` 差异固定 `NOT_RUN` 且 CLI exit 1；Dispatcher 汇总错误去重、独立错误/panic 稳定分类；harness 明确拥有 cancel、客户端退出信号与 5s 有界 join，清理失败计 `ERROR`。`cmd/contract-replay/main_test.go` 以临时目录构建的真实子进程验证 37 例两次稳定、改错 expected→exit 1 含 case/path、坏输入→exit 2、四类变异永不 PASS；`product_test.go` 复用 `b1/system/recall/master-wire` 清单例并以 `App.Run` dispatcher drain 为屏障、共享 `CompareObservation`，不再 sleep 100ms 或手写第二套期望。主模块全量单测、四模块 Fast 与最终 clean HEAD Full 证据见本轮唯一报告；无新第三方依赖，SDK 导出/行为与 bench 规则集/负载/测量法不变。
