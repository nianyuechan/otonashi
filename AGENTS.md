# 音无（Otonashi）项目规范

本文件是 Otonashi 仓库（`Otonashi/`、`go-render/`、`bench/`、`docs/`、`scripts/`）的项目级开发规范，固化已落地的核心架构约定。它随仓库一起开源，任何只克隆本仓库、没有外层工作区目录的开发者都可以独立阅读并遵循。

- **优先级**：用户当前明确指令 > 本文件 > 历史报告与阶段文档。要改本文件固化的契约，必须先在 `docs/adr/` 写/更新 ADR，再改实现，最后同步本文件；三者冲突时以 ADR 与代码实际契约为准，并回头修正本文件。
- **边界**：本文件只写跨任务稳定的架构约定，不记录当前 HEAD、批次进度、迁移数量、用例数量、临时证据或一次性任务。
- **路径占位符**：`[repo]` 为 Git 仓库根（本文件所在目录），`[workspace]` 为包含该仓库的工作区根，`[go-root]` 为 Go 工具链根目录；本机实际路径映射放在外层工作区的 `AGENTS.md`，不写进本文件。

## 1. 项目定位与布局

Otonashi（音无）是面向 OneBot v11 的 Go 原生机器人框架，是 TRSS-Yunzai / logier / deer 生态常用能力的纯 Go 重写：主程序负责协议接入、事件分发、插件生命周期、存储与权限，复杂卡片交给独立的 `go-render` 进程。优先建设可验证的核心契约和可用业务能力，避免增加只有占位回复的迁移壳，或为凑用例数量反复验证无关功能。

| 路径 | 角色 | Go module |
| --- | --- | --- |
| `Otonashi/` | 主程序（协议接入、分发、插件、存储、渲染客户端、Web 控制面） | `github.com/nianyuechan/otonashi/Otonashi` |
| `go-render/` | 无头浏览器渲染服务，独立进程 | `github.com/nianyuechan/otonashi/go-render` |
| `bench/` | 基准与压测 | 独立 module |
| `bench/tools/sqlite-diag/` | SQLite 诊断工具 | 独立 module |
| `docs/adr/` | 架构决策记录（ADR），架构决策的唯一权威来源 | — |
| `scripts/` | 验证、构建与启动脚本 | — |

命名约定（2026-11-17 起）：项目名、主模块目录、启动入口与二进制统一用 `Otonashi` / `Otonashi-bench`，不再带 `go-` 前缀；主模块 Go module path 为 `github.com/nianyuechan/otonashi/Otonashi`。`go-render`、`bench`、`bench/tools/sqlite-diag` 三个模块的路径与名字不变。`bench/env/go-yunzai` 是保留的既有运行时环境目录（含历史证据与配置），不改名；`bench/configs/config-render.yaml` 的 `[go-yunzai]` 调试文本属于固定基准证据，不随更名改写。历史报告与日志中的旧路径/命令是当时原文，不伪造重写；上游 TRSS-Yunzai 与 JS 源名称不改。

### 1.1 物理隔离（硬约束）

1. `Otonashi` 与 `go-render` 是两个独立 Go module、两个独立二进制、两个独立进程。任何一方都不得 import 另一方的包（含 `internal/*`）。
2. 两者只通过 HTTP 渲染契约通信：主程序 `Otonashi/internal/render` 客户端 → `go-render/internal/httpapi` 的 `POST /v1/render`（可选 `POST /v1/webpage`）；请求/响应类型在 `go-render/pkg/render/api`。渲染后端接口、注册表、鉴权与出站隔离、内置装配见 ADR 0002 / 0005 / 0006 / 0010 / 0013。
3. 渲染是可选增强，不是事件链路的硬依赖：渲染不可用、超时或报错时必须走文本兜底（`render.fallback_text` / `FallbackText`），不得阻塞或放大事件分派延迟。
4. 不得把 Chromium / chromedp 相关编译期依赖引回主程序，也不得让主程序直接拉起浏览器进程。

### 1.2 go-render 探针与安全边界

| 端点 | 语义 | 要求 |
| --- | --- | --- |
| `GET /healthz` | 纯存活探针 | 进程活着就 200，即使 Chromium 正在重启或渲染池未就绪；不得因渲染不可用返回 5xx |
| `GET /readyz` | 就绪 / 流量闸门 | 仅当服务已启动、未关闭、worker 数 > 0 且 `BrowserAlive == true` 时 `Ready=true` 返回 200；否则 503 并带 `reason`。**全部 worker 忙碌（`IdleWorkers=0`、`BusyWorkers>0`）时仍保持 `Ready=true`（200）**，不得写成“无可用容量返回 503” |

- 两个探针不得合并，也不得把 `/healthz` 改成依赖渲染池状态：编排器用 `/healthz` 判活、用 `/readyz` 决定是否导流。锚点：`go-render/internal/renderer/service.go`（`Readiness`）、`go-render/internal/renderer/service_test.go`（worker 全部忙碌仍 ready；浏览器死亡与关闭后 not ready）、`go-render/internal/httpapi/handler_test.go`（`/readyz` 200/503、`/healthz` 纯存活）。
- `/healthz` 与 `/metrics` 有意免鉴权且不暴露敏感信息；其余接口（含 `/v1/render`、`/v1/webpage`）必须走 `go-render/internal/httpapi/auth.go` 的鉴权中间件。新增端点沿用同一中间件，不允许单独开裸端点。
- 外网网页检查是独立可选能力：`POST /v1/webpage` 仅在 `-allow-webpage=true`（或 `OTONASHI_RENDER_ALLOW_WEBPAGE`）时启用，必须沿用 `requireAuth`，使用独立浏览器池与独立 SSRF 代理；`/v1/render` 的出站由 `-allow-network`（或 `OTONASHI_RENDER_ALLOW_NETWORK`）显式开关控制，默认 sinkhole 离线。两个开关相互独立，不得复用或放宽默认离线策略，也不得改变 `/healthz`、`/readyz` 的既有语义。
- 探针与鉴权行为有测试锚点：`go-render/internal/httpapi/handler_test.go`、`auth_test.go`；改语义必须同步改断言。

### 1.3 Web 控制面边界（ADR 0025）

- `Otonashi/internal/control` 是 Go 核心内置的可选 Web 控制面，不是 `sdk.Plugin`：默认关闭（`control.enabled: false`）；启用时必须监听回环地址（`control.listen` 校验为 loopback）且配置非空 `control.token`；未启用时不监听端口、不启动协程。
- 独立鉴权：短期一次性登录码（`login_code.go`，内存存储、单次消费、短 TTL）+ 基于 `control.token` 域分离密钥的 HMAC 会话 Cookie（`HttpOnly`、`SameSite=Strict`）；非安全方法经 `auth.go` 的 CSRF 边界校验（自定义控制头 + 同源 `Origin`），未鉴权 API 返回 401。
- 仅提供白名单操作面与 `SettingsService` 热生效的插件配置（`plugins.settings` 的 `defaults`/`user`/`groups` 分层）；系统配置条目由应用侧白名单与脱敏决定，标记 `RestartRequired` 的项只读提示、不能热生效，连接、权限策略与存储仍须重启。日志接口只读内存日志环里已脱敏的条目，不访问文件系统，不泄露凭据、完整账号、密文或本机路径。

- 环境体检 `GET /api/diagnostics` 沿用控制面鉴权。仅直连回环 HTTP 就绪探针及回环代理 TCP 端口，禁止外网访问和重定向。响应与可复制摘要共用脱敏字段，网页池状态不影响主渲染池就绪判定（ADR 0025 §7）。

## 2. 存储并发规范

默认后端是 SQLite（`Otonashi/internal/storage/sqlite.go`），每个连接 DSN 固定携带：

```
_pragma=busy_timeout(5000)
_pragma=journal_mode(WAL)
_pragma=synchronous(NORMAL)
```

- 这三项是默认契约，不是性能实验开关。不得按环境变量或配置在运行时切换成 `FULL` / 回滚日志；确需改变先写 ADR，并同步 `sqlite_test.go`（`TestSQLiteDefaultsToWALNormal`）与 `sqlite_layers_test.go` 的逐连接断言。
- 后台 TTL 清理必须保留：`startCleanup` 默认 1 分钟一轮，单轮 `cleanupTimeout` 为 15s；`Close` 先停 sweeper 并等待 `cleanupDone`，再关连接池，不得让清理协程与关闭中的连接池竞争。
- 跨请求、插件任务、榜单/排行/签到/抽签等「读—改—写」必须在 `sdk.KVStore` 上用原子原语完成，并用返回值判断是否生效：
  - `SetNX(ctx, key, value, ttl)`：仅当键不存在（或旧 TTL 已过期）时写入，返回是否由本次调用写入；
  - `CompareAndSwap(ctx, key, expectedOld, newValue, ttl)`：仅当当前值等于期望值时才替换，返回是否替换成功。
  - 返回 `false` 是正常竞争结果（未抢到 / 已被替换），按业务语义重试、放弃或返回冲突提示；不得当作存储故障吞掉，也不得重抛成后端错误。
- 禁止用「先 Get 再 Set」实现需要原子的逻辑，也禁止仅依赖进程内 `sync.Mutex` 作为跨请求、跨连接、跨进程或跨实例的互斥保证。进程内锁只能保护本进程的内存结构（缓存、索引等），不能替代存储层原语。
- KV 键必须经 `Scope(pluginID)` 命名空间隔离（`yzgo:<pluginID>:v1`），不同插件不得共享键空间，不得靠键名拼接越界。
- TTL 语义：`0` 表示永不过期，负值返回 `sdk.ErrInvalidTTL`；错误按 ADR 0003 的分类区分「未找到」「冲突」「后端故障」。

## 3. 分发与生命周期规范

### 3.1 事件分派

- 单个事件的整条 handler 链受 `HandlerTimeout` 保护，默认 `30s`（`dispatch.DefaultHandlerTimeout = 30 * time.Second`，配置项 `dispatch.handler_timeout`，`<=0` 回落默认）。超时通过 `context` 传给 handler，所有处理器必须尊重 `ctx`，不得无限阻塞。
- 超时只释放当前分区给下一个事件，不得写成「超时即停掉整个分发器」。
- 队列满立即丢弃该事件、累加 `DroppedCount()`，并输出受控告警；绝不阻塞 OneBot 读循环。`DeliveredCount()` 与 `DroppedCount()` 之和等于提交给分发器的事件总数，改动必须保持该守恒关系。
- 丢弃量通过只读 `/status` 的 `dispatcher.dropped_total` 观察；新增指标不得把消息正文、token、路径等敏感信息带出去。

- 显式 `enabled=false` 在会话、Accept、权限提示和规则前生效，当前事件的命令仲裁同步让行。静态目录与后台任务语义见 ADR 0032。

### 3.2 停机顺序（硬约束）

停机严格按以下逆序执行，各阶段不得交叉：

1. **断接入**：取消根 context，`accounts.Run`（`onebot.Run` / 反向 WS）返回，适配器停止接收新事件（不再有新事件进入分发器）。
2. **排空分发器**：`dispatcher.WaitContext` 等待在途 handler 结束，受 `pluginmanager.DefaultShutdownTimeout`（5s）限时。
3. **停插件并等待排空**：`plugins.Stop` 停止规则循环、后台任务与 `Stop` 钩子，并等待其排空。
4. **停共享资源并关渲染**：`illustrationStop()`（停共享插画 provider 的后台补图与未认领下载）→ `renderer.Close()`。
5. **关存储**：`store.Close()`（内部先停 TTL sweeper，再关连接池）。

- 各阶段使用各自独立的超时预算（`Run` 中 drain / stop 各一个 `DefaultShutdownTimeout`，`Close` 用 `2×`），前一段超时不得消耗后一段预算。锚点：`Otonashi/internal/app/app.go` 的 `Run` 与 `Close`。
- 前两个屏障未在限时内排空（仍有用例、任务或 Stop 钩子活跃）时，宁可不关闭渲染客户端与存储（避免 use-after-close），如实向上返回 deadline 错误，也不要在活跃执行下提前关共享依赖。
- 新增后台协程、定时任务、下载池或缓存刷新必须挂到插件生命周期或 App 的停止链，不允许游离 goroutine。`illustrationStop` 这类共享资源停止钩子位于插件停止之后、渲染客户端关闭之前，顺序不得调换。
- 触发统计的最终 Flush 只在两个屏障都通过之后、`store.Close()` 之前执行（ADR 0014）。

### 3.3 接入模式

- 正向 WS 与反向 WS 共用同一个 `onebotv11.Client` 动作路径、账号路由（`internal/app/account_router.go` 的 `accountRouter`）和停机阶段。反向服务端只负责握手鉴权（`Authorization: Bearer` + `X-Self-ID`）与把已接受的连接交给 App；不得另起一套事件循环或直接暴露给插件。
- 反向连接是运行时账号：连接建立后动态注册到 `SelfID -> Client` 路由，断开后保留已知但离线的路由；同一 `self_id` 在线冲突必须拒绝。反向监听与已接受连接由 `accountRouter.Run` 的同一 context 关闭，取消后不得再有事件进入分发器。任一接入 runner（正向 `Client.Run` 或反向 `ReverseServer.Run`）在父 ctx 尚未取消时提前返回（错误、recovered panic 或意外返回 nil）视为接入层致命故障：`accountRouter.Run` 取消共享子 context 让其余连接停止接收并返回 `errors.Join` 错误，`App.Run` 照常走完整停机链后向上返回该错误（ADR 0012）。
- 合并转发与主动戳一戳是可选发送扩展（`sdk.ForwardSender` / `sdk.PokeSender`），不得给稳定 `sdk.Sender` 直接加方法。线格式以 ADR 0012 为准。

## 4. 插件契约与通用装配

- 新插件实现 `sdk.Plugin`（`Descriptor()` / `Register(Router)` / `Start(ctx)` / `Stop(ctx)`），通过标准 SDK 注册；能力（`CapabilityMessages` / `CapabilityRender` / `CapabilityStorage` / `CapabilityWebpage`）必须在 `Descriptor` 中声明；缺能力按既有语义注册失败，不得静默跳过插件，也不得为测试放宽白名单。
- 插件只 import `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与自身包，不 import `Otonashi/internal/*`；`plugins/import_boundary_test.go` 是自动门禁，所有生产插件文件均为零 `internal/*` 豁免（`pluginInternalImportExemptions` 为空 map），不得恢复历史 debug 双文件豁免。`sdk.Stop` 只停止当前插件，`priority` 只决定顺序，二者都不是跨插件独占语义。
- 通用装配：内置装配只走 `internal/app`（`Options.ExtraPlugins`、`ExtraPluginsWithDeps`、`DisableBuiltinPlugins` 等）。**禁止**在 `internal/app` 中针对特定插件写硬编码特判：不得出现「按插件 ID / 具体类型 if 分支」、不得为某个插件在 `app.go` 插入专用字段或专用调用序列。需要共享服务（插画 provider、只读状态快照、宿主采集）的外置插件由 `internal/app` 提供插件无关的 `ExtraPluginDeps`，在 `cmd/Otonashi/main.go` 通过 `ExtraPluginsWithDeps` 接线；字段为 nil 时回调必须优雅降级；`DisableBuiltinPlugins` 下共享插画 provider 为 nil。通用装配逻辑与插件自身逻辑分离。
- 命令与字面量冲突检查走通用仲裁接口 `sdk.CommandArbiter`（实现见 `Otonashi/internal/plugin/command_arbiter.go`）：`ClaimsText` / `ClaimsLiteral` 判断其他插件是否已占用，`ClaimsHigherPriority` 判断是否有更高优先级规则会先执行。禁止插件间私下拉群协商、读取别的插件配置，或把注册顺序当互斥。
- 可选能力一律走独立扩展接口，按需类型断言，不往稳定接口加方法：发送侧 `sdk.ForwardSender` / `sdk.PokeSender`（ADR 0012）；只读查询侧 `sdk.GroupMemberLister`（`get_group_member_list`，ADR 0011）与 `sdk.GroupInfoQuerier`（`get_group_info`，ADR 0031）是 `sdk.Querier` 的可选扩展，核心门面总是实现它们，后端不支持时返回 `sdk.ErrQueryUnavailable`；核心主人列表只通过 `Permissions.Masters`（本事件账号、升序去重、非 nil 空切片、按插件深拷贝）只读暴露（ADR 0029），不得日志、回显或发布。
- 新增独立领域插件或产品组必须按领域在 `Otonashi/plugins/<group>/` 建独立包（参考 `plugins/webpage/` 的 `plugin.go` + `core.go`/`auto.go`/`github.go`），不得继续往历史大杂烩目录 `plugins/logier/` 堆放新功能。目录名与 `Descriptor.ID` 保持 `<group>` / `<group>.<name>` 对齐；功能包内优先省略与包目录同名的文件前缀。存量插件（`builtin.*`、`deer.core`、`logier.*`、`rconsole.*`、`webpage.*`）保留既有包路径、`Descriptor.ID`、KVStore key 前缀与 YAML 配置键，不做破坏兼容的目录迁移或重命名。
- 多账号出站与查询：入站事件按 `self_id` 绑定到对应 OneBot 连接；`sdk.Outgoing.AccountID == 0` 表示当前事件绑定账号或默认账号，非 0 表示显式目标账号。出站 `Sender` 与只读 `Querier` 必须经 `internal/app` 的账号路由表（`SelfID -> Client`）分发，不得在插件内自行选择连接；未知/离线账号必须返回明确错误，禁止静默发往其他账号。单账号配置继续使用原有单连接路径，现有插件不填 `AccountID` 时行为不变。
- 插件开发细则（目录命名、模板、素材、缓存、网络与安全、测试分层、性能口径、配置分层）见 `docs/plugin-development.md`；SDK 稳定性与渲染契约以 ADR 0004 / 0010 为准。

## 5. 变更与验证锚点

改上述契约时，实现、测试与本文件必须一起更新，不允许只改实现留下文档漂移。下表只列稳定子系统及其代码/测试入口；具体用例数、批次与历史计数属于历史报告，不写进本表。

| 约定 | 代码锚点 | 测试锚点 |
| --- | --- | --- |
| SQLite pragma / TTL 清理 | `Otonashi/internal/storage/sqlite.go` | `sqlite_test.go`、`sqlite_layers_test.go` |
| KV 原子原语 | `Otonashi/pkg/plugin/sdk/storage.go`、`internal/storage/sqlite.go`（单语句）、`internal/storage/redis.go`（Lua） | 各插件 `*_test.go` 的 store stub 与并发用例 |
| 分派超时 / 丢弃计数 | `Otonashi/internal/dispatch/dispatcher.go` | `internal/dispatch/timeout_test.go`、`dispatcher_test.go` |
| 停机顺序 / Close 屏障 | `Otonashi/internal/app/app.go`（`Run` / `Close`） | `internal/app/shutdown_test.go` |
| 渲染探针与鉴权 | `go-render/internal/renderer/service.go`（`Readiness`）、`go-render/internal/httpapi/handler.go`、`auth.go` | `go-render/internal/renderer/service_test.go`、`go-render/internal/httpapi/handler_test.go`、`auth_test.go` |
| 网页检查 / SSRF 隔离 | `go-render/internal/renderer/ssrf.go`、`webpage.go`、`Otonashi/plugins/webpage`、`Otonashi/internal/render/webpage.go` | `go-render/internal/renderer/ssrf_test.go`、`webpage_service_test.go`、`Otonashi/plugins/webpage`、`internal/render/webpage_test.go`、ADR 0013 |
| Web 控制面鉴权 / CSRF / 设置热生效 | `Otonashi/internal/control/{server,auth,login_code,settings,api}.go`、`internal/app/control.go` | `internal/control/*_test.go`、`internal/app/control_test.go`、ADR 0025 |
| 插件仲裁 | `Otonashi/internal/plugin/command_arbiter.go` | `internal/plugin/command_arbiter_test.go`、`plugins/deer/deer_reservation_test.go`、`plugins/deer/deer_internal_test.go` |
| 插件公开工具包 / import 边界 | `Otonashi/pkg/plugin/pluginkit/stability.go`、`plugins/import_boundary_test.go` | `pkg/plugin/pluginkit/stability_test.go`、`plugins/import_boundary_test.go` |
| 通用装配注入点（ExtraPluginsWithDeps） | `Otonashi/internal/app/app.go`（`ExtraPluginDeps` / `ExtraPluginsWithDeps`）、`cmd/Otonashi/main.go` | `internal/app/extra_plugin_deps_test.go`、`internal/app/product_plugin_test.go` |
| 多账号路由表 | `Otonashi/internal/app/account_router.go` | `internal/app/multi_account_test.go`、`internal/config/config_test.go` |
| 反向 WS / forward / poke | `internal/adapter/onebotv11/reverse.go`、`internal/app/app.go`、`pkg/plugin/sdk/sdk.go` | `reverse_ws_test.go`、`client_test.go`、`forward_test.go`、ADR 0012 |
| 可选查询扩展（群成员 / 群信息） | `Otonashi/pkg/plugin/sdk/query.go`（`GroupMemberLister`、`GroupInfoQuerier`）、`internal/adapter/onebotv11/query.go`、`internal/plugin/manager.go`（`scopedQuerier`）、`internal/app/account_router.go`、`pkg/plugin/pluginkit/avatar.go` | `internal/adapter/onebotv11/query_test.go`、`query_list_test.go`、`internal/plugin/querier_test.go`、`internal/app/multi_account_test.go`、ADR 0011 / 0031 |
| 触发统计采集 / 停机 Flush / 只读排行 | `Otonashi/internal/plugin/trigger_stats.go`、`dispatch.go`、`internal/app/app.go`（`store.Close()` 之前 Flush）、`internal/app/stats_bridge.go`、`Otonashi/plugins/stats` | `internal/plugin/trigger_stats_test.go`、`stats_plugin_integration_test.go`、`internal/app/trigger_stats_e2e_test.go`、`stats_bridge_test.go`、`plugins/stats/plugin_test.go`、ADR 0014 |
| 核心主人列表 SDK 出口 | `Otonashi/pkg/plugin/sdk/permissions.go`、`internal/plugin/permissions.go`、`internal/plugin/dispatch.go`（每插件深拷贝）、`plugins/yenai/events.go`（`recallRecipients` 覆写/回落） | `internal/plugin/permissions_test.go`、`plugins/yenai/yenai_test.go`、ADR 0029 |
| 通知返回值只在真正发送时 `sdk.Stop` | `Otonashi/plugins/yenai/common.go`（`announce` 返回 `sent`）、`plugins/yenai/events.go`（notice / request 两条链路） | `plugins/yenai/yenai_test.go`（`TestNotificationSkipsReturnNext`、`TestRequestLedger*`）、ADR 0014 §2、ADR 0026 §3 |
| 契约回放 profile | `Otonashi/internal/contractreplay/runner.go`（`ProfileYenai`、`system` + `yenai.NewAssistantWithOptions`、`Now`+UTC）、`profiles.go`、`testdata/b1-plugin-manifest.json`、`Setup.Messages` 只读 `get_msg` 桩 | `internal/contractreplay/replay_test.go`（`TestOfficialManifestsPass`、`TestManifestCaseCounts`）、`cmd/contract-replay/main_test.go`、ADR 0026 §2–§3 |
| 椰奶引用撤回分级 | `Otonashi/plugins/yenai/recall_quoted.go`（`yenai.recall.quoted`、主人第一行排除、`GetMessage` 作用域核验、固定失败文案）、`plugins/yenai/plugin.go`（薄包装注册）、`plugins/yenai/config.go`（`quoted_recall`/`quoted_recall_member_bot`） | `plugins/yenai/recall_quoted_test.go`、`b1/yenai/recall/*`、ADR 0026 §3 |
| 主人 / 群主权限口径 | `Otonashi/plugins/yenai/common.go`（`isMaster` 只认 `c.Permissions.IsMaster`；`IsOwner` 是当前 QQ 群群主，不作任何全局能力放行依据） | `plugins/yenai/phase1_test.go`（`TestGroupOwnerIsNotMaster`、`TestGroupOwnerCannotReadProState`）、ADR 0026 §3/§5 |
| 事件禁言时长 | `Otonashi/internal/event/event.go`、`internal/adapter/onebotv11/event.go`（wire `duration`）、`pkg/plugin/sdk/sdk.go`、`internal/plugin/manager.go`、`plugins/yenai/events.go`（`noticeSubjectID` + `Duration`） | `plugins/yenai/phase1_test.go`（`TestGroupNoticeUsesUserIDAndDuration`）、ADR 0004 §1 |
| 存储 CAS 迁移（logier / deer / yenai） | `Otonashi/plugins/yenai/store.go`（`storeCASAttempts`、`old=nil` 仅限 `ErrKeyNotFound`）、`plugins/logier/{welcome,cpmaker,jrys,marry,suangua}.go`、`plugins/deer/{friends,deer_friends,state}.go` | `plugins/yenai/store_cas_test.go`、`internal/app/yenai_sqlite_e2e_test.go`、`plugins/logier/cas_migration_test.go`、`plugins/deer/cas_migration_test.go` |
| 出站重定向策略 | `Otonashi/pkg/plugin/pluginkit/httpclient.go`（`RedirectPolicy`）、`plugins/rconsole/bilibili.go`、`plugins/memes/client.go`、`plugins/miao/profile/public_provider.go` | `pkg/plugin/pluginkit/redirect_policy_test.go`、`plugins/rconsole/bilibili_redirect_test.go`、`plugins/memes/redirect_test.go`、`plugins/miao/profile/public_client_test.go` |
| 共享宿主采集与状态卡注入面 | `Otonashi/internal/observability/host.go`（`HostSnapshot`/`HostSampler`/`Prime`/`Snapshot`）、`internal/control/host_compat.go`（类型别名）、`internal/control/types.go`（`Options.Host`）、`internal/app/app.go`（单实例 `hostSampler`、`ExtraPluginDeps.Status/Host`）、`cmd/Otonashi/main.go`、`plugins/yenai/state.go` | `internal/observability/host_test.go`、`internal/control/*_test.go`、`internal/app/extra_plugin_deps_test.go`、`plugins/yenai/state_test.go`、ADR 0026 §4 |
| 水群统计采集 / 成就 / 卡片 / 帮助海报 | `Otonashi/plugins/speech/{plugin,config,store,achievements,achievements_view,commands,settings,card,help_card}.go`、`plugins/speech/assets/*`（含 `help.html`）、`plugins/logier/help.go`（`helpDirectEntries` 的 `speech` 行）、`cmd/Otonashi/main.go`（`speech.New` 与插画/头像注入） | `plugins/speech/*_test.go`、`internal/app/speech_sqlite_e2e_test.go`、`plugins/logier/help_test.go`、`help_covers_internal_test.go`、`help_render_smoke_test.go`、ADR 0030 |
| 扩展插件玻璃卡契约（10 插件，ADR 0010 §5） | `Otonashi/plugins/{minigames,party,rhythmsign,bakery,anime,gomoku,texttools,reminder,idiom,notecard}/`（`plugin.go` 规则与 `router.Task`，有卡片的包 `card.go` 渲染与降级；`minigames`/`party` 的 `store.go` CAS+TTL；`minigames`/`party`/`rhythmsign`/`bakery` 的 `config.go` 与 `anime` 的 `plugin.go` 中的 `use_picture`）、`Otonashi/pkg/plugin/pluginkit/card.go`（`MaxCardBytes`）、`Otonashi/cmd/Otonashi/main.go`（`extensionPluginsWith(deps)` / `ExtraPluginsWithDeps` 接线，不改 `ExtraPluginDeps`） | 各插件 `*_test.go`（有卡片的包 `card_test.go` / `render_smoke_test.go`）、`go-render/internal/renderer/browser_{minigames,party,batch1,anime}_geometry_test.go`、`Otonashi/internal/app/extensions_e2e_test.go`、`Otonashi/cmd/Otonashi/{extensions_test,main_test}.go` |

- 这些约定属于默认行为，不允许把「临时放宽」「仅本次例外」直接落到默认路径；需要例外时通过配置显式开启，并在 ADR 记录原因与回收条件。
- 涉及这些契约的改动，至少运行受影响包测试；不要只改实现不补断言。

## 6. 开发流程、安全测试与 Git 门禁

### 6.1 默认离线与安全测试

- 保持默认离线：不发真实公网请求、不读真实账号配置/凭据/生产数据/旧 Redis、不启动真实 QQ 或旧 Node；外部依赖通过明确接口注入，用临时夹具、fake provider、fake OneBot 与本地 `httptest` 验证。只有用户明确授权的具体范围才可例外。
- 复用真实解码器、分发器、存储与业务处理器，避免测试另写一套业务实现。预期值根据契约独立审阅，不由实际输出自动生成后自证正确。
- 界面/卡片测试区分包单测、fake 协议端、真实浏览器与真实账号证据；未执行、SKIP 与 unsupported 均不能计为 PASS。业务 HTML 未变且请求哈希相同时可以沿用历史视觉证据，新 HTML 不能冒用旧图；浏览器是否可用先检查，缺失时按当前任务处理，不擅自安装或下载。
- 保持 bench 的 `DisableBuiltinPlugins` 隔离及既有规则集，未经任务明确要求不改性能基线或缩减门禁。
- 稳定 SDK、能力白名单、运行代次、权限和资源所有权属于契约；接口变更先核对稳定性约定（ADR 0004）与相关 ADR，避免破坏旧实现。
- 默认省略（Omit）约定：默认不新增第三方 Go 依赖；未获用户明确要求时不运行 `-race` 或长时间压力测试。用户明确要求竞态门禁时，用 `scripts/Test-Go.ps1 -Level Full -Race`（或等价的 `go test -race ./...`）执行，不得以「默认不跑」为由跳过；`Fast` 不接受 `-Race`。

### 6.2 工具链环境与验证门禁

本机直接运行 Go 时使用以下环境（占位符由外层工作区 `AGENTS.md` 映射为真实路径），避免落回故障盘或其他旧环境：

~~~powershell
$env:GOROOT='[go-root]'
$env:GOPATH='[workspace]\gopath'
$env:GOMODCACHE='[workspace]\gopath\pkg\mod'
$env:GOCACHE='[workspace]\gocache'
$env:GOTMPDIR='[workspace]\gotmp'
$env:TEMP=$env:GOTMPDIR
$env:TMP=$env:GOTMPDIR
$env:GOTOOLCHAIN='local'
~~~

- 受影响包测试使用 `-count=1 -p 1`；脚本使用 `-Parallelism 1`（本机内存偏紧，包级并行会 OOM 或触发停滞超时）。
- `scripts/Test-Go.ps1 -Level Fast` 只有 gofmt + build + vet，不运行 `go test`，不能当作单测或 Full 的替代品；`Full` 是唯一可以作为「这批收口」的门禁。
- 实施批次完成后，按交接要求在全部提交、工作区 clean 的最终 HEAD 运行四模块 Full：

~~~powershell
& '[repo]\scripts\Verify-All.ps1' -GoExecutable '[go-root]\bin\go.exe' -CacheRoot '[workspace]' -LogDirectory '[workspace]\verification-logs' -Level Full -Parallelism 1
~~~

- 四模块指 `Otonashi`、`go-render`、`bench`、`bench/tools/sqlite-diag`；每次检查均覆盖 gofmt、`go test`（Full）、构建与 `go vet`。不得削减四模块检查，也不要因任意 60 秒阈值中断正常 Full。
- `Fast` 使用同一命令，仅将 `Level` 改为 `Fast`；日志写到 `verification-logs`，不写仓库内 `bench/env/results`。
- 记录每次验证的真实 HEAD、dirty 状态、命令、退出码、耗时与日志路径。提交前 dirty 验证不能写成提交后的 clean HEAD 验证。最终验收后又改变仓库内容时，按改动影响补做验证；声称“最终 clean HEAD Full”必须有该 HEAD 对应的完整证据。
- 纯文档/指令文件变更只需核对内容、路径、编码与空白，不为此启动无关测试；已获测试/验证授权的复核按需要执行定向测试，未授权的纯只读与静态代码审查不写文件、不执行会落盘或改动缓存的构建与测试，不重复无关门禁。通过后不因焦虑重复相同测试；只有新修改、失败或未解决疑点才扩大验证范围。
- 桌面/真实渲染验收（如 `scripts/Verify-CardRenders.ps1`）是独立入口，不替代也不在四模块 Full 的扫描范围内；`scripts/card-render-evidence` 没有 Go module。

### 6.3 协作、提交与证据交付

- 开始前先核对实际 HEAD、分支、工作区与适用的 `AGENTS.md`，再读当前交接提示词及其引用的报告；按需读相关源码、ADR 和文档，不全盘扫描。保留用户和其他 agent 的在途修改（含未跟踪文件与同文件内的其他改动），先记录归属；只有实际冲突且无法安全区分时才请求澄清。
- 用户要求实施时，完成实现、必要验证和交付，不停在计划；已经授权的步骤无需反复确认。纯只读评审不擅自修复业务代码或文档、也不未经授权写盘跑测；若任务已授权复现或留存评审证据，相关复现脚本、Go overlay 与证据目录应放到仓库外的独立目录（如 `verification-logs/<唯一目录>/`）。
- 用户允许按需派子代理；可分派独立实现、源码阅读或复核。主代理明确文件所有权，并负责检查实际 diff、整合、验证与最终交付。不让多个 agent 同时修改同一文件、操作 Git 暂存/提交，或同时运行重门禁；后批编辑不要提前混入前批验收。
- 按当前任务约定独立提交各实施批次；提交前先检查暂存内容，只提交本轮拥有的改动，禁止 `git add -A` 式混入无关文件。无关在途文件不能顺手提交；单独的文档或评审任务不要为了凑实施批次流程而擅自提交他人改动。
- 默认不 push、不 amend、不 reset、不执行 git clean；用户后续明确要求的操作按其授权范围执行。文本与提交消息使用 UTF-8 无 BOM。补修和勘误用追加提交，历史失败日志保留。
- 每轮证据放 `verification-logs/<唯一目录>/`，报告唯一命名，不覆盖旧输出。兼容差异标明「保留/有意改变/未解决」及依据；原版未完整迁移、旧数据未迁移或真实链路未验证时，不宣称整个插件、阶段或项目完成。交付先说明结果、验证与限制，再给绝对路径链接；维护相关 README、兼容矩阵、质量计划和 `docs/INDEX.md` 的受影响段落，避免机械复制长报告。

### 6.4 临时与过时文件清理

当任务属于已授权实施或用户明确要求清理时，按清单实际处理本轮明确无用的临时物，不只在报告中写“已注意”；未获清理授权的只读/审查任务不得删除文件。先检查本轮执行产物和已知临时位置，确认用途、引用、进程占用及是否仍作为证据，再处理明确无用的文件。

- 删除或移动前核对解析后的绝对路径仍在预期范围；Windows 使用原生 PowerShell 与 `LiteralPath`，不跨 shell 拼接删除，不穿越 junction/reparse point。
- 优先回收站；接口不可用或挂起时不要无界重试。本轮拥有且确认无用的临时物可精确删除，并如实记录。
- 不删除 Git、工具链、共享模块/构建缓存、`mysy2`、`bench/env`、用户数据，或被报告引用的日志、fixture、PNG、哈希、性能/PGO 证据。
- `Test-Go.ps1` 已使用独占 build-output 并自动回收。验收后检查其残留，以及相关源码目录的 exe/test 和本轮 SQLite 临时文件；不要清理用户的正式程序或数据库。
- 清单记录绝对路径、文件数/字节数、删除依据、动作及保留项。确实没有额外待删物就记录 0，不为凑清理删除有效证据。

## 7. 公开范围与许可证

公开仓库只包含可发布的源码、测试、ADR 与必要的构建脚本；以下内容只保留在本机，不得进入公开仓库（与 `.gitignore` 对齐）：

| 内容 | 处理 |
| --- | --- |
| `Otonashi/config.local.yaml`、`*.local.yaml`、任何真实 token/账号配置 | 一律 `.gitignore`；只发布 `Otonashi/config.example.yaml` |
| `2026-11-12/`、`2026-11-13/`、`docs/evidence/`、`reference/` | 内部评估、验证证据与历史交接材料，不在公开仓库（`docs/evidence/` 已整体忽略；旧 `docs/next-agent-prompt.md` 交接稿已移出） |
| `mysy2/`、`bench/env/`、`gocache/`、`gopath/`、`gotmp/` | 本机工具链/运行环境/构建缓存 |
| `bin*/`、`*.exe`、`*.test.exe`、`*.sqlite*`、`*.db`、`logs/`、`data/`、`*.log` | 构建或运行产物 |
| `AGENTS-*.md`、`.gitignore-*`、`.gitattributes-*` | 重复备份/临时副本 |
| 原版 TRSS-Yunzai 插件源码 | 只作行为参考；归档在仓库外的工作区参考目录，不随 Otonashi 源码发布 |

- 许可证现状：仓库根 `LICENSE` 为 MIT（Otonashi contributors）。第三方归属：`logier` 的 `tarot.json` 为 logier-plugin 的 MIT 静态数据副本（见 `tarot.NOTICE.md`）；Go 依赖以四个模块的 `go.mod` / `go.sum` 为准，各按其自身许可证分发，本仓库不 vendoring 第三方 Go 源码。
- 行为参照口径：原版 TRSS-Yunzai 为 GPLv3，`logier-plugin` / `yunzai-plugin-deer-pipe` 为 MIT；纯 Go 重写只参考行为与接口，不直接复制上游 JavaScript 源码或资源。如后续引入上游代码、数据或素材，必须在对应目录补充版权与许可证声明并复核归属。
- 本文件与 `.gitignore` 冲突时，以用户当前明确的发布范围为准；任何豁免都要先脱敏并在 ADR 记录。

## 8. 与其他文档的关系

- 外层工作区 `AGENTS.md`：只写本机环境与交互边界（路径映射、协作与交付习惯、操作授权边界表），技术规范以本文件为准。
- `docs/plugin-development.md`：插件开发细则（声明、能力、生命周期、KV 与配置分层、卡片渲染、缓存、网络与安全、测试与性能口径）。
- `docs/adr/`：架构决策的唯一权威来源，冲突时以 ADR 为准。
- `docs/INDEX.md` 与 `docs/evidence-conventions.md`：文档与验证证据的命名、归档与追溯规则。
