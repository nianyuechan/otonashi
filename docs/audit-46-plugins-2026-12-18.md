# 46 个默认插件的离线契约审计

2026-12-18 · 基线 `84014c4` · 以下 Go 路径相对 `Otonashi/`，行号指修复后源码。

## 结论与复现

本轮未确认 P0。P1 表示影响运行期隔离或停机，P2 表示受条件限制的行为或资源问题。复现均使用合成事件。

| 级别 | 位置 | 修复前观察 | 处理与回归 |
| --- | --- | --- | --- |
| P1 | `internal/plugin/dispatch.go:59–75`、`internal/plugin/command_arbiter.go:96` | 在账号加群的层级覆盖中关闭所有插件，派发状态和重载等指令，仍记录一次系统触发、一次权限拒绝、两次外发。权限判断早于插件内部开关。 | 按事件快照在会话、Accept、权限和冷却前过滤显式布尔 false。事件仲裁让行，静态保留不变。见 ADR 0032、`TestPluginMatrixDisabled`、`TestDisabledOwnerYieldsOnlyInEventScope`。 |
| P1 | `plugins/wordcloud/plugin.go:132` | 空队列启动后只取消父上下文，等待一秒后四个写入协程仍未全部退出。正常调用 Stop 会关队列，不能由此推断正常停机也泄漏。 | 等待队列时同时监听取消，保留正常关闭时的排空路径。见 `TestIdleWritersExitOnCancellation` 与 `TestConcurrentAcceptAndDrain`。 |
| P2 | `plugins/party/guess.go:22`、`plugins/party/plugin.go:133` | 事件仲裁改动后的集成回归。只禁用小游戏，派对仍把 `#猜拳` 解析为抢答。“猜测”也可能只去掉首字。 | 注册和解析共用表达式。短形式按帮助要求写 `#猜 答案`，不再接受无空格的 `#猜答案`。长形式 `#猜测答案` 仍有效。见 `TestRulePatternsMatchExpectedCommands` 及 `internal/app/extensions_e2e_test.go:329,917`。 |
| P2 | `plugins/logier/help_covers.go:339` | 热换本地封面路径时，原 TTL 仅判断单个路径是否要重读。向同一解析器依次写 128 个路径，表内仍有 128 项。 | 写入时淘汰过期项，复用 LRU 索引限制 64 项。单源上限 512 KiB，编码载荷合计约 43 MiB 上限，不含对象开销。见 `TestHelpLocalCoverBound`。 |

## 可重复检查

运行 `go test ./cmd/Otonashi -run '^TestPluginMatrix' -count=1 -p 1 -v`。矩阵复用 `internal/app/builtins.go:27` 与 `cmd/Otonashi/main.go:99` 的工厂，按实际列表迭代，46 是数量下限。管理器、配置快照和内存 KV 走真实实现，协议发送与渲染使用替身，表情服务使用本地 HTTP 端点。初版进群事件走了默认头像获取路径，观察到 HTTP/2 读协程，不能算离线证据。最终回放注入无网络头像函数，保留进群事件。

| 矩阵入口（`cmd/Otonashi/plugin_contract_matrix_test.go`） | 验证内容 |
| --- | --- |
| `Metadata:163` | 46 个描述符，45 个 schema 提供者。校验 SDK 能力、非负优先级、声明及默认值快照往返，再派发错误类型配置下的样例。未逐字段调用各插件私有解析函数。 |
| `Lifecycle:225` | 全量启动、混合事件、重复管理器和插件停止；关闭共享资源后对比进程协程数，最多等待 5 秒。 |
| `Disabled:262` | 群级关闭，断言零外发、零渲染、零触发、拒绝及冷却；另一个群验证仍能应答。 |
| `Faults:286` | 空段、16 KiB 文本、Unicode、脚本字面量、缺字段、分享卡片及畸形 JSON、进退群和戳一戳。五种 SDK 渲染结果模拟 500、503、连接拒绝、超时与空图，逐项断言成语、五子棋、词云实际调用渲染并回复文本。 |
| `Concurrent:309` | 50 个并发调用方，3 个账号、7 个群、50 个用户，共 600 次派发，穿插 12 次配置替换。 |

## 静态抽查与边界

- `internal/app/app.go:591–665,771–834` 先排空分发、再停插件，超时不提前关共享资源。`internal/plugin/lifecycle.go:274,475` 等待运行代次并停止周期 ticker。另核对 rconsole 工作池、表情服务看护、帮助渲染合并和五项注册任务。未启动外部生成进程。
- `internal/plugin/session.go` 在替换、消费与关闭时停计时器；`internal/plugin/manager.go:449` 依赖后续请求按分钟清扫冷却表。音乐元数据缓存有大小及过期淘汰，撤回通知群名缓存限制 256 项。短时压测不能证明数周运行无增长。
- 抽查 `plugins/gamecalendar/client.go:338–379`、`plugins/logier/welcome_avatar.go:81–99` 和 `plugins/memes/client.go:451–473` 的响应体释放与限读。模板和重定向以 SDK 与 pluginkit 的既有防护测试为证据。未逐条证明所有出站分支、日志和模板安全，也未进行攻击性验证。
- 全量装配和混合事件覆盖不等于每个业务分支均被触发。渲染注入位于 SDK 接口，不测浏览器或真实网络时延。协程基线只反映当前采样，竞态检测仅覆盖执行路径。

## 本轮验证

五项矩阵独立复跑均通过。按上表顺序，普通版用时 0.02、0.02、0.01、0.02、0.04 秒，Windows 竞态版用时 0.11、0.22、0.09、0.28、0.60 秒。两次生命周期采样均为 2 → 2。并发阶段两次各记录 319 次模拟发送，次数只作观测。

全模块格式、vet 和关闭 CGO 的构建通过。普通测试覆盖 cmd/Otonashi、internal/app 和 plugins 根包。竞态测试覆盖 cmd/Otonashi、internal/app、internal/plugin、wordcloud、party 和 logier。另跑 SDK 模板 5 项与 pluginkit 重定向策略 2 项测试，均通过。
