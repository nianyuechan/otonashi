# ADR 0025：Go 核心内置 Web 控制面（默认关闭、仅回环、独立鉴权、配置热生效边界）

- 状态：已采纳（2026-12-06，阶段 A 后端底座；阶段 B 内置静态前端已落地；2026-12-07 阶段 C 控制面 UX 与共享资源配置；2026-12-07 阶段 D HMAC 持久会话、私聊一次性登录码与立绘可见度微调；2026-12-07 阶段 E 运势共享图床动态背景与横竖图自适应；2026-12-07 阶段 F 冰瓷雾白/深夜雾靛双主题、背景光晕联动与非 shared 插件角标；2026-12-08 阶段 G 雾白贴边覆盖与玻璃通透度校准；2026-12-08 阶段 H 方向 A：一屏总览、稳重润瓷与背景氛围收敛；2026-12-08 阶段 I 插件目录与配置弹窗去技术黑话、22+1 口径与临时启停降级；2026-12-08 阶段 J 插件套件聚合视图、弹窗内子功能切换与搜索穿透；2026-12-08 阶段 K 总览时钟/系统视图/运行边界收口、760–820px 紧凑桌面一屏与系统配置中文标签；2026-12-08 阶段 L 系统配置页按领域归并、中文名优先、紧凑检索与毛玻璃分组；2026-12-09 阶段 M 零构建 ESM 模块化、侧栏收放、脱敏运行日志页与内置确认框；2026-12-09 阶段 N 左贴边悬浮胶囊侧栏与全站克制微动效；2026-12-09 阶段 O 总览口语化命名、真实消息总数计数与看板级可编辑卡片；2026-12-09 阶段 P 全站 60–120fps 丝滑重构（胶囊编排、FLIP 与去闪屏）；2026-12-09 阶段 P 热修 胶囊静态排版归位与收放自由空间平滑（顶部展开按钮居中、`22` 角标归位）；2026-12-09 阶段 T 日/夜主题切换径向动效与日月双态图标；2026-12-09 阶段 U 侧栏收放窗口保持毛玻璃视觉连续（取消近不透明补偿底色）；2026-12-10 阶段 V 插件设置计数口径与中文标题排版；2026-12-10 阶段 W 插件设置弹窗展示注册规则；2026-12-10 阶段 X 控制面只读帮助页与同源 `/api/help/card`）
- 相关代码：`Otonashi/internal/control/`、`Otonashi/internal/control/ui/`、`Otonashi/internal/app/app.go`、`Otonashi/internal/app/control.go`、`Otonashi/internal/config/config.go`、`Otonashi/internal/pluginconfig/config.go`、`Otonashi/internal/plugin/manager.go`、`Otonashi/internal/observability/`（含阶段 M 的环形日志缓冲与脱敏）、`Otonashi/pkg/plugin/sdk/config_schema.go`、`Otonashi/pkg/plugin/sdk/stability.go`、`Otonashi/plugins/system/system.go`
- 相关测试：`Otonashi/internal/control/*_test.go`、`Otonashi/internal/control/ui/ui_test.go`、`Otonashi/internal/observability/*_test.go`（含阶段 M 的 `logbuffer_test.go` / `redact_test.go`）、`Otonashi/internal/config/config_test.go`、`Otonashi/internal/pluginconfig/config_test.go`、`Otonashi/internal/plugin/plugins_status_test.go`、`Otonashi/internal/app/control_test.go`、`Otonashi/internal/app/logs_assembly_test.go`、`Otonashi/plugins/system/system_test.go`、`Otonashi/plugins/system/system_e2e_test.go`、`Otonashi/pkg/plugin/sdk/config_schema_test.go`
- 相关文档：`docs/plan.md` §阶段九、§阶段十、`docs/plugin-development.md` §3/§6、`docs/README-Otonashi.md`
- 取代关系：修订 `docs/plan.md` §阶段九「不暴露管理网页」与 §阶段十「Rust 桌面端管理 Go 核心」的产品形态决定；Named Pipe / Rust 桌面端路线不再作为唯一控制路径。不取代 ADR 0004（SDK 稳定性）、ADR 0010（渲染与内置装配）、ADR 0012（可选接口扩展风格）、ADR 0014（触发统计）。

## 背景

`docs/plan.md` 的阶段九/十原本把管理能力寄托在「Windows Named Pipe + Rust 原生桌面端」，并明确不暴露管理网页。该决定的前提是只需要单机、单管理员、进程级控制。实际部署环境已经变化：

1. 多账号路由、插件动态启停、`plugins.settings` 分层配置、`TriggerStats`、渲染池运维指标都已落地，运维者需要一个随时可用、无需另装桌面端的观察与配置入口。
2. 浏览器是最低成本的跨平台 UI 载体：后续可以用 `embed.FS` 把静态站点直接编进 Go 二进制，不引入 Node 运行时，也不增加第二个可执行文件。
3. Guoba（Yunzai 生态的 Web 配置面板）的正向经验可以借鉴：状态概览、配置表单、插件管理；但它的高危面（文件浏览器、任意命令执行、原始消息与凭据直出）必须明确拒绝。
4. 现有 `/healthz`、`/status` 是刻意的免鉴权只读端点（`internal/observability`）。把写操作或敏感视图挂到这两个端点上，会把「本机诊断」升级成「本机任意配置改写」，是不可接受的安全回退。

因此需要一份新的契约：控制面是 Go 核心内置的可选子系统，默认关闭，只在显式配置后监听回环端口，并且与既有只读诊断端点完全分离。

## 决定

### 1. 定位：核心内置、默认关闭、零开销

- 控制面位于 `Otonashi/internal/control/`，由 `internal/app` 装配，**不是** `sdk.Plugin`：它需要跨插件的目录/配置/启停视图，且必须在插件生命周期之外独立启停，做成插件会复刻 ADR 0014 已经否决的「插件互相窥视」问题。
- 配置段 `control`：`enabled`（默认 `false`）、`listen`（默认 `127.0.0.1:6060`）、`token`（必填，启用时）、`session_ttl`（默认 `8h`）。环境变量 `OTONASHI_CONTROL_TOKEN` 可覆盖 token，便于容器/脚本注入而不落盘。
- 未启用时：不创建 listener、不启动 goroutine、不分配 session 存储；`App.startControlServer` 直接跳过，`control.Start` 不会被调用。配置值仍做静态校验（回环地址、session TTL），避免启用时才暴露错误。`Otonashi-bench` 的 `DisableBuiltinPlugins` 装配同时强制不启动控制面，保证性能基线不被额外端口/协程污染。
- 启动时机：插件 `Start` 成功之后、OneBot 协议流量开始之前。这样受控启停面对的一定是完整运行的插件集合，而不是半启动状态。
- 控制服务不拥有存储、渲染或插件实例的所有权；它只通过构造时注入的只读/受控回调访问这些依赖。

### 2. 网络与鉴权边界

- **只监听回环**：复用 `internal/observability` 的「解析一次、校验后绑定同一地址」理念，新增 `observability.ListenLoopback`，同时服务 `observability` 与 `control`。`0.0.0.0`、`::`、空 host、解析到非回环地址的主机名一律在绑定前拒绝。
- 放开外网不属于本期能力：如未来需要，必须显式新增配置项、强制 HTTPS 反向代理说明与独立 ADR，不能只改 `listen`。
- **独立鉴权中间件**：`/healthz`、`/status` 保持免鉴权、只读、无 session；控制面所有 `/api/*`（除登录）都经过 `control` 自己的中间件。
  - 登录：`POST /api/auth/login` 用配置 token 或短期一次性 code 换取会话。配置 token 走常量时间比较；成功后签发 `v1.<payload>.<sig>` 的 HMAC-SHA256 会话凭证，写入 `HttpOnly` + `SameSite=Strict` + `Path=/` 的 cookie，响应体不暴露凭据。该凭证也可直接作为 `Authorization: Bearer` 使用；机器客户端仍可直接使用配置 token。
  - 一次性 code 只保存在进程内存，默认 TTL `3m`、最多保留 16 个，过期项惰性淘汰；同一请求只能提交 `token` 或 `code` 之一，全空或混传返回 400。`code` 校验失败与 `token` 失败共用固定窗口限流，任何日志/错误响应都不打印明文 code 或含 `code=` 的完整 URL。
  - 机器客户端也可直接用配置 token 作为 Bearer；Bearer 不依赖浏览器环境，因此不做 CSRF 检查。
  - cookie 鉴权的非安全方法（POST/PUT/DELETE）必须同时满足：`X-Otonashi-Control: 1` 自定义头 + `Origin` 缺省或为同一端口的回环来源。缺任一项返回 403；未认证返回 401。
  - 登录失败按固定窗口限流（同一进程 1 分钟内最多 5 次失败，超出 429；回环单操作员场景不按来源建表），日志只记录结果与来源，不记录提交的 token。
- **明确不做的高危能力**：文件浏览器/任意路径读取、任意命令或 Shell、插件源码/二进制下载、原始消息正文与昵称展示、未脱敏的 OneBot/render/control 凭据、完整本地磁盘路径、多账号 token 明细。控制面只做「状态概览、配置表单、插件目录与受控启停」。

### 2.1 HMAC 持久会话与 QQ 私聊一次性登录

- **会话格式**：`v1.<payload>.<sig>`。`payload` 是 base64url 编码的紧凑 JSON，含随机 `jti` 与绝对过期时间 `exp`；`sig` 是对 `v1.<payload>` 的 HMAC-SHA256。签名密钥固定域分离派生：`SHA256("otonashi-control-session-v1:" + control.token)`。Cookie 中不出现明文 token；校验使用 `hmac.Equal` 常量时间比较，并严格检查版本、载荷长度、`jti` 非空与 `exp` 未过期。
- **重启语义**：会话不落盘。只要 `control.token` 不变，`otonashi` 重启后既有有效期内 Cookie 仍能通过验签；修改 token 会因密钥变化使全部旧会话立即 401。`POST /api/auth/logout` 把当前会话 `jti` 写入进程内有界撤销表，惰性清理已过期条目；不新增后台 goroutine。进程重启后撤销表清零，但已过期的会话仍受 `exp` 约束。
- **TTL 边界**：`control.session_ttl` 允许 `1m`–`168h`（7 天），默认仍为 `8h`；`s.now` 注入时钟决定签发与过期判断，测试可推进时钟。
- **签发入口**：`Server` 内存签发单次 code，TTL `3m`、上限 16 个；`builtin.system.control_login` 仅响应主人私聊，通过 `system.Options` 注入的回调在每次指令触发时惰性读取当前活跃 `*control.Server`，避免 `NewWith` 阶段捕获尚未启动的 nil。控制面未启用/未监听时返回清晰提示。
- **群聊防泄密**：主人在群聊发送登录命令时只回复「为保护登录安全，请私聊我发送「#音无登录」获取一次性直达链接。」，绝不把 code 或直达 URL 发进群；非主人静默忽略。前端打开 `?code=` 时先 `history.replaceState` 抹掉查询串，再 POST `{code}` 原子兑换；失败回登录页并提示重新私聊获取，或手动输入 `control.token`。

### 2.2 只读脱敏运行日志（`GET /api/logs`）

- **定位**：控制面新增第四类只读视图「进程内存运行日志」，用于排障。它**只**读取 `internal/observability` 的有界内存环形缓冲，**绝不**读取 `logs/*.log` 等磁盘文件，也不提供任何按路径读取、目录枚举或文件浏览器能力；不暴露原始群/私聊消息正文、用户昵称、真实 QQ 号/群号、完整本地磁盘路径、`control.token`/OneBot/Render/代理凭据、登录一次性 `code` 或 Session Cookie。
- **装配边界（零开销默认）**：`observability.LogBuffer` 与双写 handler **仅当** `cfg.Control.Enabled && !Options.DisableBuiltinPlugins` 时创建并挂载；其余装配（含 `Otonashi-bench` 的 `DisableBuiltinPlugins` 基线、`control.enabled=false`）继续使用原有 `os.Stderr` handler——零缓冲区分配、零额外锁、不新增常驻 goroutine。`control` 包不持有底层文件或 app 所有权，只接收 `internal/app` 注入的只读查询函数。
- **缓冲语义**：并发安全、固定容量（默认 `256` 条，容量可配置但必须有界）、递增 `Seq`（`uint64`）、环绕覆盖时累计 `dropped_total`。handler 必须正确传递 `WithAttrs` 与 `WithGroup` 状态，子 logger 附带的 `plugin` / `account` 等公共属性不得丢失。缓冲**只保留 `>= INFO` 的记录**：DEBUG 级记录不入库、不出 API（既符合 `level=all` 只含 `INFO`/`WARN`/`ERROR` 的口径，也避免把最可能携带原始载荷的调试日志留在内存里）。
- **写入即脱敏**（缓冲内不保存原文，输出前不再二次还原）：
  - 凭据键名（大小写不敏感，含子串匹配）`token`、`secret`、`password`、`passwd`、`authorization`、`cookie`、`login_code`、`credential`、`api_key`、`apikey`、`access_key` → 值一律替换为 `***`，空值保持 `""`。**业务普通键不得误杀**：`memes.core` 的 `"key", entry.Key`（表情模板名，如 `capoo_love`）必须原样保留。
  - 账号/群/用户标识：键名 `account`、`account_id`、`self_id`、`user_id`、`group_id`、`qq`，以及 OneBot 自检对账用的 `expected` / `got`，且值为纯正整数/数字串时，复用 `control.MaskAccountID` 的首尾保留掩码（如 `20******77`）。平台内容 ID（`post_id`、`note_id`、`aweme_id`、`link`、`song` 等）不是身份标识，保持原值以保留排障价值。
  - URL 与代理：键名含 `url`、`endpoint`、`proxy`，或文本中出现 `http://` / `https://` / `ws://` / `wss://` 时，剥离 userinfo（`user:pass@`）与 query（如 `?code=…` / `?token=…`），保留可排障的协议/主机/路径骨架（参考 `maskEndpoint`）。
  - 本地磁盘路径：键名 `path`、`file`、`dir`、`workdir`、`script`、`config`、`python`，或文本中含 Windows 盘符路径（`[A-Za-z]:\…`）与 Unix 绝对路径（`/home/…`、`/root/…` 等）时，剥离上层目录，只保留末级文件名（统一形如 `[path]/<basename>`，例如 `plugin-state.sqlite`、`official_server.py`），绝不泄露本机目录结构或用户名。
  - 文本兜底与裁剪：任意文本中的 `Bearer <xxx>`、`token=<xxx>`、`code=<xxx>` 模式做正则掩码（**只按 `键名` 与 `xxx=` 形态匹配，不按值里的 `token`/`code` 字样匹配**，避免误伤 `method="token"` 这类方法名）；单条 `Message` 与属性值裁剪到 `<= 320` rune，超出截断并追加 `…`。
  - 现有日志源必须逐一复核（2026-12-09 审计：141 处调用点 / 29 个文件）：**未发现**任何调用点把原始群/私聊消息正文或昵称写入日志；高风险集中在 `account`（69 处）、`self_id`（5 处）、`user_id`（`logier/welcome.go`）、`expected`/`got`（OneBot 自检）、`path`（`app.go` 的 SQLite 绝对路径）、`python`/`script`/`workdir`（memes 生成器绝对路径）、`output`（Python traceback 原文）与 `error`（可能内嵌 URL/路径）。以上键名与文本规则必须覆盖这些来源；`memes` 的 `key`（表情模板名）、`method`（登录方式枚举）、平台内容 ID 属于业务普通字段，不得误杀。
- **HTTP 契约**：注册为 `mux.HandleFunc("GET /api/logs", server.authenticated(server.handleLogs))`。未携带有效 Cookie/Bearer 一律 `401`；响应固定 `Cache-Control: no-store`；**绝不**挂到免鉴权的 `/status` 或 `/healthz`。
  - `level`：`all`（默认，含 `INFO`/`WARN`/`ERROR`）、`info`、`warn`、`error`，语义为「最低级别」（`info` >= INFO、`warn` >= WARN、`error` >= ERROR）。
  - `q`：关键词过滤，大小写不敏感，匹配 `msg`、属性键/值与 `level`；长度上限 `128` rune，超出返回 `400`。
  - `since`：可选非负 `uint64`，只返回 `seq > since` 的新增条目，供前端增量拉取。
  - `limit`：默认 `100`，允许 `1..200`。
  - 参数非法一律返回 `400 Bad Request` + 明确错误 JSON，**不静默兜底**。
  - 响应结构：`entries`（按 `seq` 升序，每条含 `seq`、`time`、`level`、`msg`、`attrs`）、`latest_seq`、`total_captured`、`capacity`、`dropped_total`、`effective_level`（来自配置 `log.level`）。
- **性能边界**：不使用 SSE、不改 `http.Server.WriteTimeout=30s`、不新增常驻 goroutine；前端仅在页面可见且停留在「运行日志」页签时轮询（默认 3 秒 `since` 增量），切走页签或页面隐藏立即停止；日志功能不得拖慢高吞吐事件分发。

### 3. 两类配置变更边界

| 类别 | 范围 | 生效方式 | 失败处理 |
| --- | --- | --- | --- |
| 热生效 | `plugins.settings`（含 `defaults`/`user`/`groups` 四层，含显式注册的共享资源配置命名空间） | 校验 → 同目录临时文件原子替换 YAML → 保留上一份 `.bak` → `pluginconfig.Registry.Replace` | 校验失败不落盘；`Replace` 失败恢复原文件字节并返回错误，旧视图不变 |
| 热生效 | 运行时单插件启停 | `Manager.Load` / `Manager.Unload` | 返回明确错误；运行态不持久化，重启回到装配默认值 |
| 需重启 | OneBot 连接、账号路由、`onebot.reverse_ws`、存储后端、全局 Policy、`observability.status_addr`、`control.listen/token` | 只读展示；保存接口如未来开放必须返回 `restart_required: true` | 绝不在运行时半改连接/存储状态 |

- 写回只操作启动时显式提供的 `configPath`。`configPath` 为空（内存配置、测试、bench）时，任何写操作返回 `ErrNoConfigFile`，不猜测默认文件名。
- 写回前必须做完整结构校验：先按 `yaml.Node` 只替换目标插件的 `plugins.settings.<id>` 子树（保留其余键、注释与 secret），把结果写到同目录临时文件，再用 `config.Load`（`KnownFields(true)` + `Config.Validate`）校验整份文件；通过后才写上一份 `.bak`，再 `os.Rename` 原子替换。临时文件权限 `0600`，失败即删除。
- 写回串行化：`FileStore` 内部互斥，每次写入重新读取当前文件再改目标子树，因此两个并发 PUT 不同插件不会互相丢层。
- **同插件并发保存原子化（2026-12-15 补遗）**：上一条只覆盖不同插件；两个并发 PUT 同一插件、分别改不同层时，旧实现先在锁外 `Settings.Layers(id)` 读取当前层并 `mergeLayers`，再进锁整包 `Save`，后写者会覆盖前写者的层。现在 `control.SettingsService` 增加回调式 `UpdateLayers(ctx, pluginID, merge func(current pluginconfig.Layers) (pluginconfig.Layers, error)) (uint64, error)`：`app.settingsMu` 持锁期间完成「读取当前 `pluginconfig.Registry` 层 → 调用 `merge` → 校验 → 写盘 → `Registry.Replace`」，`handlePluginConfigPut` 把 `mergeLayers(existing, request, schema)` 与 `pluginconfig.New` 校验都放进 `merge` 闭包；合并/校验错误映射回 `400 invalid_settings`（不落盘、不改视图），其余错误仍按 `no_config_file`/`save_timeout`/`save_failed` 映射。`Save` 与 `#重载配置` 的 `ReloadPluginSettings` 共用同一 `settingsMu`，三者不得交叉。**并发语义边界**：不同层/不同字段的并发保存不再互相丢失；同一层同一字段的并发保存仍是最后写入者生效（已由下方 2026-12-15 第二批补遗加入可选 `expected_revision` 乐观锁，未携带时保持兼容）。测试替身 `fakeSettings` 必须与生产实现同走 `UpdateLayers` 路径。
- **同快照读取、`group_patches` 增量补丁与 `expected_revision` 乐观锁（2026-12-15 第二批补遗）**：
  - **同快照读取**：`pluginconfig.Registry` 新增 `LayersWithRevision(pluginID string) (Layers, uint64, bool)`（单次 `Snapshot()` 中同时取 `Layers` 与版本）与 `(*Snapshot).Revision() uint64`；`control.SettingsService` 新增同名方法（保留既有 `Revision()` / `Layers()` 以兼容旧调用方），`UpdateLayers` 签名更新为 `UpdateLayers(ctx, pluginID, merge func(current pluginconfig.Layers, revision uint64) (pluginconfig.Layers, error)) (uint64, error)`，生产与测试替身都在写锁内把当前快照版本原样传入。`GET /api/plugins/{id}/config` 改用 `LayersWithRevision` 一次性读取并填充响应 `revision`，返回的 `layers` 与 `revision` 必定来自同一不可变快照。
  - **`group_patches` 增量补丁**：`PUT /api/plugins/{id}/config` 的 `layersRequest` 新增可选 `group_patches`（`map[string]map[string]any`）与 `expected_revision`（`*uint64`），保留既有 `defaults`/`user`/`groups`/`promote_user_to_defaults` 全部语义。`groups` 与 `group_patches` 同时为 `nil` 以外值时互斥拒绝（HTTP `400 invalid_settings`）；`groups` 保持整表替换兼容语义；`group_patches` 保留 `existing.Groups` 中未被提及的全部其它 selector，对每个提交的 selector 复用 `applyLayer`（字段值 `null` 视作 `{}`，仍遵守“清除非密文 Schema 键、保留密文与未知不透明键”，未知键/类型错误返回 `400 invalid_settings`），若合并结果为空则删除该 selector，最终 `len(Groups)==0` 置 `nil`；非法 selector（如 `default:10` 或空串）继续由写锁内 `pluginconfig.New` 校验并映射 `400 invalid_settings`，不落盘不改视图。
  - **乐观锁**：`handlePluginConfigPut` 在 `UpdateLayers` 回调最前面（写锁内、`mergeLayers` 之前）校验 `expected_revision`：非 `nil` 且不等于当前快照版本时立即返回内部 `revisionConflictError`，不修改磁盘文件也不发布新快照；处理器将其映射为 **HTTP `409 Conflict`**、错误码 **`revision_conflict`** 与自然中文提示（沿用 `errorEnvelope`，不泄露本地路径或密文）；`nil` 维持原兼容语义。相同 `expected_revision` 的并发 PUT 因 `settingsMu` 串行化，恰好一个成功、其余返回 `409`。`DisallowUnknownFields` 错误文案同步提及新字段。
  - **前端冲突交互契约**：`app-modals.js` 的 `saveConfig` 保存分群时仅发送 `{ group_patches: { [groupSelector]: cleaned }, expected_revision: config.data.revision }`，不再 `deepClone(config.data.layers.groups)` 整表回传；保存全局发送 `{ defaults: cleaned, promote_user_to_defaults: true, expected_revision: config.data.revision }`。请求失败且 `error.code === 'revision_conflict'` 时先安全解除保存按钮锁死态，再弹出内置毛玻璃 `confirmDialog`（严禁 `window.confirm`），提供「加载最新版本」（调用 `loadPlugins()` + `reloadConfig()` 同步最新 `revision` 与 `layers`）与「保留草稿」（停留在当前弹窗并保留 `dirty = true` 与已填表单项，不被悄然清空）；`saveErrorText` 补充 `revision_conflict` 自然中文说明。全站仍保持零 `.style`、零 `style="..."`、零 `window.confirm`。冲突弹窗面向管理员使用自然中文描述“获取服务端当前配置内容并替换当前表单”，不向界面文本暴露 `revision`/`layers` 等源码字段名。
- `plugins.settings` 的读取以 `pluginconfig.Registry` 的当前快照为准（与运行中插件看到的一致），不从磁盘二次读取；写回成功后再用新文件内容整体 `Replace`。

### 4. SDK 可选扩展：插件声明配置 Schema

参考 ADR 0011/0012 的可选接口风格，不修改稳定 `sdk.Plugin`：

```go
type ConfigSchemaProvider interface {
    ConfigSchema() ConfigSchema
}
```

- `ConfigSchema` 由 `ConfigField` 组成：`key`、`kind`（`string`/`int`/`float`/`bool`/`list`/`enum`）、`default`、`enum`、`min`/`max`、`title`、`description`、`secret`。
- `list` 当前只支持字符串数组（与 `ConfigView` 的数组整字段替换语义一致）；`enum` 的取值必须是字符串。
- `secret: true` 可用于 `string`/`enum`/`list`：GET 一律返回 `"***"`（字符串为空或列表为空时返回空值）；PUT 收到 `"***"`、`""`、`["***"]` 或空列表时保留该层原值，绝不把掩码写回磁盘。列表型 secret 只能整体替换，不能局部增删；清空 secret 只能手工编辑 YAML，这是有意的取舍。**`secret: true` 的用途收窄为「真凭据」**（密码、令牌、含账号密码的代理等）：真凭据只写不读回。本地图库目录、图源 URL、头像模板与生成服务地址这类「管理员需要逐条查看与微调、但不必然含凭据」的配置在阶段 R 起改为普通可见字段（`secret: false`），详见 §5.14。
- **URL 内嵌凭据兜底（阶段 R）**：普通可见的字符串 / 列表字段若形如 `scheme://user:pass@host`，GET 只把 **userinfo** 掩成 `***`（`https://***@host/path`），路径、查询与主机名原样保留；`./data/illustrations`、`D:\pics`、`https://api.example.com/img` 这类不含 userinfo 的普通值**一律不掩码**。PUT 带回带 `***` userinfo 的值时，服务端用该层已存值的 userinfo 原样还原，绝不把 `***` 写回磁盘。
- sdk 只提供声明类型与可选接口；校验由控制面基于这些声明统一执行：未知字段、类型不符、枚举越界、数值越界一律拒绝；插件未声明 schema（或声明为空且没有可写字段）时，控制面拒绝写入，而不是放行任意 YAML。
- GET 只返回 schema 声明过的字段：schema 之外的已存在键仍保留在 YAML 中、保存时不被删除，但不出现在 API 响应里。原因是未知键无法判断是否含凭据，不能假设它安全。
- 稳定性：新增符号全部标为 **StabilityExperimental**：schema 的字段集合与 UI 表达仍可能随前端阶段调整；`ConfigSchemaProvider` 作为可选扩展点不变，但字段语义在阶段 B 之前允许增量修订。`stability_test.go` 的 AST 全覆盖检查要求每个导出符号都在索引里。

### 5. 阶段 B 内置静态前端（`embed.FS` 单二进制）

- 前端源文件放在 `Otonashi/internal/control/ui/assets/`，由 `//go:embed assets` 编进 `otonashi.exe`；不引入 Node、`node_modules`、外部 CDN、远程字体或运行期静态文件依赖。单页壳通过 `GET /` 直出，资产通过 `GET /assets/{name}` 直出，`ui.AssetByName` 只接受扁平名称并拒绝空名、`.`、`..`、`/`、`\`。内置背景图同样是扁平资产（`control-bg.webp`，由仓库既有 825×1167 立绘压缩为 825×1168、约 91 KiB 的 WebP），`ui.contentType` 显式支持 `.webp`/`.jpg`/`.jpeg`/`.png`，仍受 `img-src 'self'` 约束。
- 视觉与交互约定：控制面默认使用与群内音无卡片同源的「冰瓷雾白（`mist`）」浅色玻璃体系，并保留「深夜雾靛（`midnight`）」作为本地一键切换主题；画布、玻璃卡、文字、强调色与状态色全部收敛到语义 CSS 变量，不在模块里残留另一主题的写死色块。登录页与应用页共享同一组 `body[data-stage]` 环境层规则：内置立绘与动态图床背景贴右侧或全幅铺底，并以主题对应的雾白/深夜遮罩消除硬边（阶段 AG，见 §5.28）；登录卡复用主页卡片玻璃并以必要局部 ink 修正保持可读（阶段 AH，见 §5.29），背景只作为氛围透出，不能压过表单正文。提供「界面主题：雾白 / 深夜」与「背景氛围：立绘 / 纯净 / 换一幅」两组本地开关（均存 `localStorage`，不写服务端）；「换一幅」只在已登录的侧栏出现，登录卡不请求图床。390px 窄屏继续收敛透明度与构图，避免遮挡表单和表格文字。总览 Hero 是紧凑状态条，1280×800 / 1440×900 首屏可看到四张指标卡与触发脉冲；高度 ≤820px 的桌面视口额外收紧 Hero/指标卡/间距，保证触发脉冲整卡在首屏内；Toast 固定在右下角，不得覆盖配置弹窗右上角关闭按钮；配置浮层的打开/切层/切群/增删标签/刷新原地更新内容，不销毁重插 overlay。
- 静态资源与 API 共用同一个回环监听端口和同一套安全响应头，但不经过控制面登录中间件：静态文件本身不含秘密，未登录的浏览器必须先加载登录壳。`/api/*` 的鉴权、CSRF 与 `no-store` 语义完全不变。
- 新增严格 CSP：`default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'`。前端不得使用内联脚本、内联事件、`eval`/`new Function` 或外站资源；`style-src 'self'` 也禁止内联 `style` 属性。
- 缓存分流：`GET /` 返回 `Cache-Control: no-cache` + 强 ETag；`GET /assets/{name}` 返回 `Cache-Control: no-cache` + 强 ETag，并支持 `If-None-Match` 304（阶段 AB 起每次使用前重新验证）；`/api/*` 与认证接口继续保持 `Cache-Control: no-store`。静态 handler 在 `WriteHeader` 前覆盖 `securityHeaders` 的默认 `no-store`，不改变 API 行为。
- 前端功能范围：登录/登出/session 壳层；总览（OneBot、分发器、render 探活、脱敏账号、TriggerStats、系统白名单预览）；插件目录与运行时启停；Schema 驱动的 `defaults`/`user`/`groups` 四层配置编辑器；显式注册的共享资源配置（`logier.illustration`）；系统配置只读白名单视图。仍不提供文件浏览器、任意命令/Shell、原始消息正文、未脱敏凭据或完整本地路径。
- 性能边界：静态资源由内存 `embed.FS` 直出，无新增常驻 goroutine；总览只在页面可见且停留在总览时每 10 秒刷新，插件/Schema/系统配置按进入页面与保存后的 revision 拉取。本期不新增 SSE，因此 `http.Server.WriteTimeout=30s` 与断连回收语义不变。
- 运行时启停与配置保存仍沿用阶段 A 的 `Manager.Load/Unload`、`FileStore` 原子写回与 `pluginconfig.Registry.Replace`；前端只是调用既有 `/api/*`，不绕过校验，也不在浏览器端推断或改写 `restart_required` 语义。

### 5.1 阶段 F：双主题、背景光晕联动与角标口径

- **主题契约**：`index.html` 的 `<html>` 默认带 `data-theme="mist"`，`<meta name="color-scheme">` 为 `light dark`，首屏 `theme-color` 为雾白画布 `#F3F5FC`（阶段 Z 改为 `#E8EDF8`，见 §5.22）；已登录后允许在「界面主题」组切换 `mist` / `midnight`，选择写入 `localStorage` 的 `otonashi.control.theme`，下次打开就地恢复。主题只影响 CSS 语义变量与 `theme-color`，不改变任何 API、鉴权、配置写入或主题外的持久化状态；服务端不读取、不记录该选择。
- **严格 CSP 下的动态视觉**：`app.js` 不使用任何 `.style` 赋值或内联 `style` 属性。主题用 `document.documentElement.dataset.theme`，光晕用 `document.documentElement.dataset.aura`，所有颜色都落在 `:root, html[data-theme="mist"]` 与 `html[data-theme="midnight"]` 的预设 CSS 规则里；`style-src 'self'` 不变。
- **背景光晕联动**：背景图 `load` 后，在内存中创建 24×24 同源离屏 `canvas`，对已加载图片做轻量颜色归类并离散为 `cool` / `lavender` / `warm` / `aqua`；`getImageData` 异常、空图或跨源污染时回退 `cool`。`data-aura` 只调整背景角落的 `--aura-one` / `--aura-two`，不得改变正文、数字、图表与状态色的对比度。该分类不发网络请求、不读取本地文件、不向服务端传递图片内容。
- **角标口径**：侧栏「插件与配置」计数只统计非 `kind: "shared"` 的运行目录项，与总览 Hero 的 `running / ids` 口径一致（当前 22 / 22）；共享资源 `logier.illustration` 不占侧栏角标。阶段 J 起默认「按套件」视图把它放在洛琪插件套件首位，顶部摘要写「8 个插件组 · 22 个运行模块 · 1 项共享配置」；切到「全部平铺」时摘要回到「22 个插件 · 1 项共享配置」并渲染 23 张单卡。共享资源不可 `Load`/`Unload` 的语义不变。
- **验收锚点**：在 1440×900、1280×800、1024×700、390×844 下分别目视检查 `mist` / `midnight`、竖图 / 横图 / 纯净模式与登录页；要求零 `consoleErrors`、零 `pageErrors`、零 4xx/5xx 失败请求、无横向溢出，正文在亮图/暖图上仍清晰。

### 5.2 阶段 G：雾白贴边覆盖与玻璃通透度校准

- **贴边契约**：`mist` 与 `midnight` 的应用页竖图共享 `--portrait-top: 0`、`--portrait-right: 0`、`--portrait-height: min(100vh, 1000px)`；390px 移动端应用页的 `mist` 竖图同样贴顶贴右，不再用整图下移制造顶部截断线。登录页自阶段 AG 起复用同一套 `body[data-stage]` 贴边/遮罩几何，不再保留左下独立构图；历史阶段 G 的“登录页桌面端左下构图保持不变”已由 §5.28 取代。
- **玻璃通透度（阶段 G 历史值，阶段 H 已回收）**：阶段 G 曾把 `mist` 的 `--panel` / `--card-bg` / `--sidebar-bg` 与纯白高光收敛到更薄的白雾层，并减弱 `--scrim-app` / `--scrim-landscape` 右半区。真实桌面实拍确认深色衣褶与复杂画面会穿过低不透明玻璃，污染 9.5–12px 辅助文字，因此阶段 H 重新提高遮盖力；当前契约以 §5.3 为准。配置弹窗 `--sheet-bg` 与 Toast `--toast-bg` 始终保持约 `0.97` 高不透明。
- **小字底线**：阶段 G 的 `#4B557F` / `#56618E` 已被阶段 H 的 `#3F486F` / `#49537D` 取代，用于高明度亮白、粉嫩、冰蓝、暖色与暗紫衣褶插画上的 9.5–12px 辅助文字；`midnight` 的变量与视觉保持不变。`ui_test.go` 拒绝旧的 `--portrait-top: 14vh`，并锁定当前的贴边几何与润瓷遮盖值。
- **影响边界**：本阶段只改 `app.css` 的 `mist` 变量、应用页移动端竖图覆盖规则、`ui_test.go` 与本 ADR/README；不改 `app.js` 严格 CSP 规则、后端 API、鉴权、配置写入路径和 `midnight` 变量。

### 5.3 阶段 H：方向 A（稳重可读、一屏收住、功能优先）

- **首屏节奏**：顶部 `.topbar` 收成单行控制条（eyebrow / 页面标题 / 页面副标题在同一基线，右侧保留回环状态与刷新），不再与 `.hero--compact` 形成两块大抬头。总览 Hero 去掉与右上大钟重复的 `generated_at` 胶囊，日期留在 kicker 行内；`#ov-date`、`#ov-clock`、`#ov-uptime` 节点仍存在，`patchOverview()` 的局部刷新引用不变。
- **首屏覆盖**：1440×900 与 1600×900 必须完整容纳四张指标卡、触发脉冲、插件工作台、账号路由、系统视图与运行边界，页脚位于视口内且卡片底边不被窗口截断。1280×800 至少完整显示四张指标卡、触发脉冲与右侧主卡，插件卡/页脚允许自然滚动；阶段 K 进一步把 1280×800、1366×768 与 1280×760 收到一屏内。1024×700 与 390×844 保持单列自然滚动，禁止横向溢出。
- **卡片重排**：`.split-grid` 左列固定为「触发脉冲 → 插件工作台」，右列为「账号路由 → 系统视图 → 运行边界」；宽屏下左列触发脉冲拉伸到与右列等高，避免一高一低。运行边界保留 `STRICT CSP`、无外网托管、embed.FS 直出、仅 `plugins.settings` 热写与四项白名单/重启/插件/账号计数，但压缩为标题 + 两行说明 + 单行事实条。
- **侧栏重心**：侧栏不再重复 `LOCAL LOOPBACK` 卡片；导航之后只保留一个弹性间隔，把 `APPEARANCE` 卡片锚定在底部 SESSION / 退出登录设置区上方，卡片底边与 `.sidebar__foot` 分隔线保持约 `10–12px` 间距（700px 高桌面与 390px 窄屏同样收口），不再让控件悬在两块空白之间。「换一幅」移到 `APPEARANCE` 标题行右侧作为轻量胶囊按钮，主题与氛围两排共享同一标签宽度与等分按钮比例；小胶囊按钮的键盘焦点改为 `outline: none` + `box-shadow: var(--focus-ring)`，不再用外扩粗蓝描边压住分隔线。非 shared 插件角标仍与 `PLUGINS` 口径一致（当前 `22`）。
- **稳重润瓷**：`mist` 的 `--panel: rgba(255,255,255,0.82)`、`--card-bg: rgba(255,255,255,0.76)`、`--sidebar-bg: rgba(248,250,255,0.86)`，`--panel-sheen: .22 → .02`、`--card-sheen: .24 → .03`，`--blur-panel: 16px` / `--blur-sidebar: 17px`；`--scrim-app` 右半区为 `.36 → .18`，`--scrim-landscape` 为 `.36 → .28`，顶部另有 `.46` 起笔的纵向白雾。目标是高对比暗花、多人复杂构图与霓虹图下，主指标和 12px 级说明文字仍像纯色卡片一样锐利。阶段 Z 已把三值提高到 `0.86 / 0.84 / 0.90`，见 §5.22。
- **文字对比**：`mist` 的 `--muted` / `--dim` 定为 `#3F486F` / `#49537D`；在 08 号暗紫高对比竖图实拍采样中，`--dim` 对卡片实际渲染色最低约 `5.9:1`，满足 WCAG AA 普通文字对比。`--sheet-bg` / `--toast-bg` 维持 `0.97` 高不透明。
- **背景氛围**：应用页竖图 `--portrait-opacity: 0.64`、横图 `--landscape-opacity: 0.56`；竖图仍从 `top: 0`、`right: 0` 起铺满，`height: min(100vh, 1000px)` 不变。担心顶部与浅色 Hero 反差时，只用第二层 `linear-gradient(180deg, ... 0% → #000 9%)` 做柔和羽化，并以 `mask-composite: intersect` 与横向渐隐求交，不得再整图下移。登录页桌面端左下构图与登录页移动端规则不变。
- **模式边界**：`clean` 仍将 `.ambient__portrait` 的 `opacity` 置 `0` 且禁用「换一幅」；`art` 继续走受鉴权的 `/api/background` 与 `data-aura` 光晕联动。两种模式的差异由立绘/图床与角落光晕共同承担，不能靠降低玻璃不透明度制造「氛围」。
- **影响边界**：本阶段改 `app.css`（`mist` 变量、shell/sidebar/topbar/hero/pulse/split/boundary/overview 密度与移动端规则）、`app.js`（`renderShell` / `renderOverview` / `heroMetaHTML` / `boundaryStatsHTML`）、`ui_test.go`、本 ADR 与 README；不改后端 API、鉴权、配置写回、`app.js` 严格 CSP 规则，也不改 `midnight` 的任何 CSS 变量。结构重排对两套主题共同生效，`midnight` 的颜色与透明体系保持原样。

### 5.4 阶段 I：插件目录与配置弹窗的锅巴式收敛

- **顶部检索条**：移除过高的「插件目录」说明卡与重复图例，收成一张紧凑工具条：搜索框 +「全部 / 可配置 / 运行中 / 已停用」+「刷新」；摘要显示「22 个插件 · 1 项共享配置」，筛选时只在右侧补「筛选后 N 项」，不再出现 `22` 与 `23` 两个总数口径，也删除「切片」「参数丰富」等源码黑话。阶段 J 起默认套件视图改为「8 个插件组 · 22 个运行模块 · 1 项共享配置」，「22 个插件 · 1 项共享配置」保留在全部平铺视图。
- **卡片中文与瘦身**：`app.js` 为内置插件与共享项提供 `PLUGIN_TITLES` 中文标题映射（无映射时回落描述首句或 ID），卡片标题中文优先、`plugin.id` 用等宽小字作副标；默认正面只保留标题、ID、两行描述、运行状态与一条可折叠的「规则 N 条」，能力、后台任务、版本与优先级都收进该折叠详情。默认不再外露 `SHARED CONFIG`、`NO LIFECYCLE`、`NO SCHEMA`、`PARAM N`、`RUNNING`、`STOPPED`、`v0.1.0 · priority` 等英文/源码标签。
- **底栏贴底**：`.plugin-card__foot` 使用 `margin-top: auto`，同一行卡片因描述或折叠高度不同而出现高差时，底部分隔线与操作区仍严格贴齐；1440×900 下完整可见的插件卡由旧版 4 张提升到 8 张（1280×800 为 6 张）。平铺视图仍保持双列、1024px 及以下自然单列；阶段 J 的套件视图改用 4 / 3 / 1 列并进一步压缩卡片内边距，保证 1440×900、1280×800、1024×700 都能一屏完整显示 8 张套件卡。
- **操作主次**：右上角只放克制的状态徽章「运行中 / 已停用 / 共享配置」；底部主入口统一为「配置」或「配置 (N 项)」，所有含可写 schema 的插件都可进入，不再用「分群开关」按字段数制造两套说法。运行期可 `Load/Unload` 的插件在底部次级位置提供「临时停用 / 临时启用」，按钮和 toast 都明确写「仅本次运行生效」，与持久配置分层。
- **共享分组（阶段 J 已收敛为套件内首位）**：`logier.illustration` 不再占据列表最前面，不再使用整卡绿底、绿色按钮或盾牌占位图标；阶段 I 曾把它放在普通插件列表下方的「共享资源配置」轻分组，阶段 J 改为默认「按套件」视图中的洛琪插件套件首位，标注「共享配置」与「共享资源配置」，不再单独占一条页面级分组；切到「全部平铺」时仍作为独立共享卡出现。卡片本身始终走同一套四层配置弹窗。
- **配置弹窗去黑话**：头部把 `SHARED SETTINGS / PLUGIN SETTINGS`、`SCHEMA WRITABLE / READ ONLY`、`RUNNING / STOPPED`、`REV`、`N FIELDS`、`Load/Unload` 统一改为「插件配置/共享配置」「可保存/只读」「运行中/已停用/共享配置」「配置版本 N」「N 项设置」等自然中文；字段类型显示为「文本/开关/整数/小数/选项/列表/三态」，`Schema 默认` 改为「默认值」。默认层 / 用户层 / 群组层的四层覆盖、密钥掩码、群组 selector 整体提交和保存后原地刷新逻辑不变，弹窗继续维持高不透明质感。
- **影响边界与验收**：本阶段只改 `app.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改后端 Go API、鉴权、`FileStore` 原子写回与四层 YAML 语义，也不新增内联 `style`/`.style`，`style-src 'self'` 与双主题其余视觉保持不变。`ui_test.go` 锁定「22 个插件 · 1 项共享配置」、`margin-top: auto`、中文状态徽章与共享入口位置（阶段 J 后由套件聚合契约继续守护），并拒绝旧英文标签回退。真实 Chromium 在 1440×900、1280×800、1024×700、390×844 双主题验收插件页、筛选、规则展开、临时启停、普通/共享配置弹窗切层、增删标签与保存，要求零控制台/页面/失败请求错误、无横向溢出；随后跑 `node --check`、`gofmt -l`、`git diff --check`、Go `-race`、54 卡与 `Verify-All.ps1 -Level Full -Parallelism 1`。

### 5.5 阶段 J：插件套件聚合与弹窗内子功能切换

- **纯前端聚合**：只在控制面前端 `app.js` / `app.css` 做展示层聚合，不改后端 `rconsole`、`logier.*`、`webpage*` 等插件的包边界、`Descriptor.ID`、API、鉴权或四层 YAML 语义。`PLUGIN_SUITES` 定义两个套件：`logier` 聚合 14 项（共享图库 `logier.illustration` 置首，其后为签到、运势、老婆、CP、塔罗、算卦、戳一戳、表情包、自定义指令、入群欢迎、退群通知、问候、帮助），`webpage` 聚合 3 项（`webpage`、`webpage.auto`、`webpage.github`）。其余 `rconsole`、`memes.core`、`miao.profile`、`deer.core`、`stats`、`builtin.system` 各为独立卡。`PLUGIN_GROUP_ORDER` 固定 8 个核心组顺序：洛琪、网页解析、平台解析、表情合成、角色面板、鹿管、触发统计、系统指令。
- **扩展兜底**：`suiteForPluginId` 先按显式子项匹配，再对未列出的 `logier.*` / `webpage*` 做前缀归组；任何未映射的扩展插件（例如未来通过 `ExtraPlugins` 接入）进入 `standalone` 独立卡，绝不写死丢弃或隐藏。
- **默认视图与口径**：`state.filters.layout = 'suite'` 为默认值，主列表只渲染 8 张核心卡；顶部摘要显示「8 个插件组 · 22 个运行模块 · 1 项共享配置」，左侧角标与总览仍为 `22`（共享项不占角标）。工具条提供「按套件 / 全部平铺」切换；平铺摘要回到「22 个插件 · 1 项共享配置」并渲染 23 张单卡，共享图库保持独立共享卡。搜索框、全部/可配置/运行中/已停用筛选与刷新在两套布局中共用。
- **套件卡**：显示中文套件名、`logier.*` / `webpage*` 代表标识、一句概括、运行汇聚状态（如「13/13 运行中 · 含共享图库」「部分停用」）和前 3 个子功能中文标签 + `+N`。主按钮「配置」打开聚合配置弹窗，默认定位到首个可配置子模块；`logier` 默认共享图库，`webpage` 默认 `webpage`。底部「子功能 (N)」折叠按钮展开紧凑行列表，每行含中文名 + `id`、运行/共享状态、可折叠规则、次级「临时停用/临时启用」与独立「配置 (N 项)」；共享图库行只标「共享资源配置」，不提供临时启停。`logier.illustration` 不再于页面底部单独成组。
- **套件配置弹窗**：`config-head` 与 `layer-tabs` 之间插入 `.config-suite-tabs`，横向列出该套件全部子功能中文名与可写参数项数（共享项标「N 项」和共享状态）。切换 tab 时若 `state.config.dirty`，复用切层同款未保存守卫；阶段 M 起该守卫改为内置毛玻璃确认框（见 §5.8），不再调用浏览器原生 `window.confirm`；确认后只拉取 `/api/plugins/{subId}/config` 并替换 `#config-overlay` 内的 `.config-sheet`，禁止销毁重插 overlay，保留四层覆盖、secret 掩码、群组 selector 整体提交与表单校验。弹窗头部继续展示当前子模块运行状态；支持生命周期的子模块提供轻量次级临时启停，共享图库明确不可停用。
- **搜索与筛选穿透**：搜索先匹配套件标题/标识，再匹配子模块标题与 ID；命中子模块时自动展开对应套件并只保留命中行，若只有描述或规则命中则回退宽匹配。输入「图库」「运势」「GitHub」必须直接命中对应子模块，不允许只显示整张套件卡再让用户二次展开。「可配置 / 运行中 / 已停用」筛选同样按子模块状态计算，套件状态与命中计数实时联动。
- **视觉底线**：套件网格 base 4 列，`<=1280` / `<=1180` 3 列，`<=900` 单列；套件卡与子功能行继续压缩内边距，`1440×900`、`1280×800`、`1024×700` 均一屏完整显示 8 张核心卡。`.plugin-card__foot` 保持 `margin-top: auto`，同排与展开卡底栏严格贴底。全页不出现 `SHARED CONFIG`、`NO LIFECYCLE`、`NO SCHEMA`、`PARAM `、`Load/Unload`、`切片` 等开发黑话；不新增内联 `style` / `.style`，`style-src 'self'`、`APPEARANCE` 侧栏、顶栏与 `mist` / `midnight` 其余视觉不变。
- **影响边界与验收**：本阶段只改 `app.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改后端 Go API、鉴权、`FileStore` 原子写回与四层 YAML 语义，也不改 `plugins/system` 行为。`ui_test.go` 的 `TestPluginSuiteAggregationContract` 锁定 8 组、14/3 聚合、共享图库置首、套件 tab、`pluginTitleMatches` 搜索穿透、`config-subtab` / `config-toggle`、未映射 `standalone` 兜底与无旧 `plugin-shared-group`，并保留 `TestOverviewOneScreenAndGlassContract`。真实 Chromium 在 1440×900、1280×800、1024×700、390×844 双主题验收默认 8 卡、展开 14 行、聚合弹窗切子功能、未保存确认、四层保存、`allowed_domains` 增删、secret list 掩码、临时停用联动、搜索「图库」「运势」「GitHub」、平铺 23 卡与顶栏左对齐；要求 `consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、无横向溢出、无非空内联 `style`。随后跑 `node --check`、`gofmt -l`、`git diff --check`、Go `-race`、54 卡与 `Verify-All.ps1 -Level Full -Parallelism 1`。

### 5.6 阶段 K：总览收口与 760–820px 紧凑桌面一屏

- **Hero 时钟基线**：`.hero--compact .hero__side` 从 `align-items: baseline` 改为 `center`，`.hero--compact .hero__uptime` 保留 `2px` 行间距。`#ov-clock` 与 `#ov-uptime` 的垂直中心在 1600×900 至 390×844 的实测偏差 ≤2px，时长下沿不再掉出时钟视觉高度；`#ov-clock` / `#ov-date` / `#ov-uptime` 的局部刷新节点与 `patchOverview()` 契约不变。
- **系统视图图文一致**：`buildSystemPreview()` 为四项预览保留 `restart_required`，`systemRowsHTML()` 在键值同一行内渲染紧凑的 `badge badge--restart`「需重启」；删除总览卡底部重复说明 `.form-note`，不再出现「写了需重启但看不见标记」的矛盾。总览预览行改为 `minmax(0,1fr) minmax(0,1.2fr) auto`，键/值提升到 `10px` 并把行内上下内边距收到 `5px`。
- **运行边界不再截断**：`.boundary-facts` 从 4 等分改为 `repeat(2, minmax(0, 1fr))` 的 2×2 网格，标签字号提到 `9px`；在 1600×900、1440×900、1280×800、1280×760、1024×700、390×844 下四个标签均满足 `scrollWidth <= clientWidth`，不再出现「白… / 需… / 已… / 账…」。
- **紧凑桌面高度**：`@media (min-width: 901px) and (max-height: 820px)` 现在同时收紧 `.shell` 底部留白、总览 `.view` 间距、Hero 标题与面板内边距、指标卡、空态、账号行、系统预览行与运行边界格。1440×900、1366×768、1280×800、1280×760 的 `document.documentElement.scrollHeight` 均不超过视口高度，1280×760 可完整看到插件工作台、运行边界与页脚；1024×700 与 390×844 保持单列自然滚动、零横向溢出。宽屏 `>=1181px` 的触发脉冲继续拉伸到与右列底部平齐。
- **插件工作台摘要**：总览不再渲染旧文案「卡片外侧开关……分群持久配置……」或 `个运行中 · 个已加载` 口径，改为「8 个插件组 · 22 个运行模块 · 1 项共享配置」；`pluginChipsHTML()` 复用 `PLUGIN_TITLES` / `PLUGIN_SUITES` / `PLUGIN_GROUP_ORDER`，按洛琪、网页解析、平台解析、表情合成、角色面板、鹿管、触发统计、系统指令顺序显示中文套件名，未映射扩展按 `plugin:<id>` 独立补充，绝不写死丢弃或回退原始 ID 碎片。
- **系统配置中文标签**：`renderSystemView()` 的组头改为 `N 项`，右上角改为 `N 项需重启`，不再出现 `N FIELDS` / `N RESTART`；全站其余开发黑话清单与 `TestPluginDirectoryCopyContract` 保持拒绝。系统页只读、敏感值 `***`、`restart_required` 徽章与 `plugins.settings` 热生效语义不变。顺手把 `.config-suite-tabs__list` 从横向滚动改为换行，14 个洛琪子功能在桌面与移动端都能直接看到并切换，不再出现右缘被截断却没有滚动提示；移动端「洛琪插件」标签上置。`.footer-note` 使用 `margin-top: auto` 贴住工作区底部，短页面不留半屏空白。
- **玻璃质感**：`mist` 的 `--panel` 从 `0.82` 收到 `0.80`、`--panel-sheen` 顶部纯白从 `0.22` 收到 `0.18`，与 `--card-bg: 0.76` 更协调；`--muted: #3F486F` / `--dim: #49537D` 保持，`midnight` 颜色变量不动。按 0.80 白玻璃叠加最暗底图的最坏情况估算，12px 次级文字对比度仍 ≥4.5:1；`TestOverviewOneScreenAndGlassContract` 锁定新值与旧 `0.82` / `0.44` 不得回退。阶段 Z 已把 `--panel` / `--card-bg` / `--sidebar-bg` 提高到 `0.86 / 0.84 / 0.90`，见 §5.22。
- **影响边界与验收**：本阶段只改 `app.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改后端 API、鉴权、会话、OneBot、渲染契约、四层 YAML 写回或 `plugins/system` 行为，不新增内联 `style` / `.style`，`style-src 'self'` 不变。新增 `TestOverviewPolishContract` 守护 baseline 回退、2×2 边界、紧凑媒体查询、系统预览徽章、套件中文 chips、`N 项` / `N 项需重启` 与旧文案。真实 Chromium 在六个视口、`mist` / `midnight`、亮色图与高对比暗紫图下验收总览、插件套件展开/弹窗切子功能/平铺、系统配置与登录页；要求 `consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、零横向溢出、零非空内联 `style`。随后跑 `node --check`、`gofmt -l`、`git diff --check`、Go `-race`、54 卡与 `Verify-All.ps1 -Level Full -Parallelism 1`。


### 5.7 阶段 L：系统配置按领域归并与中文名优先

- **分组收敛**：系统配置页只在前端按领域归并 `/api/system/config` 的条目，不改后端接口、只读白名单、secret 掩码或 `restart_required` 语义。默认渲染 4 组：`基础与运行边界`（`control` + `log` + `debug` + `observability`，6 项）、`OneBot 协议接入`（8 项）、`渲染、存储与分发`（`render` + `storage` + `dispatch`，10 项）、`事件权限白名单`（`plugins`，9 项）。任何未识别前缀统一落入 `扩展配置` 组，绝不丢弃；空组不渲染。两列 `align-items: start`，6/8 与 10/9 的行数配对避免单卡被拉出大片空白。
- **顶部收紧**：系统页顶部改为一张紧凑面板，标题「运行参数快照（只读）」，说明「修改请编辑 `config.local.yaml` 并重启；仅 `plugins.settings` 支持在插件页热更新」，右侧保留 `${restart_required_count} 项需重启` 与刷新；下方是可按中文名、YAML key 与格式化值过滤的搜索框和 `${filtered.length} / ${total} 项` 计数。原绿色「只读白名单」banner 删除，避免与标题说明重复。
- **行内去重**：分组头部统一显示 `${group.entries.length} 项 · 修改后重启生效`，权限组显示 `仅 plugins.settings 热生效`；行内只在 `!entry.restart_required` 时显示绿色「热生效」、在 `entry.secret` 时显示「已脱敏」，不再为 32 个普通只读项重复铺黄色「需重启」药丸。总览预览的紧凑「需重启」徽章保持原契约。
- **中文主名**：每行第一层为 `entry.description`（11.5px、加粗、正文色），第二层为等宽 `entry.key`（9px、次级色），右侧为当前值（10.5px、等宽、右对齐、长值 `overflow-wrap:anywhere`）。移动端条目改为单列，值与徽章左对齐；中文说明始终优先于 YAML key，secret 值继续显示 `***` 或「未设置」。
- **毛玻璃质感**：`.system-group` 与 `.panel` 共用 `var(--panel-sheen)`、`box-shadow: var(--panel-shadow)`、`backdrop-filter: blur(var(--blur-panel)) saturate(1.06)` 与面板文字阴影；`--system-group-bg` 在 `mist` 为 `0.78` 白、`midnight` 为 `0.62` 深靛，避免底图纹理直接透在字段下方。搜索框沿用插件检索条尺寸，移动端 `flex: 0 0 auto` 防止纵向拉伸。
- **影响边界与验收**：本阶段只改 `app.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改 Go API、鉴权、会话、OneBot、渲染契约或四层 YAML 写回，不新增内联 `style` / `.style`，`style-src 'self'` 不变。新增 `TestSystemConfigConsolidationContract` 锁定 4 组、未知扩展兜底、搜索字段、无行内重启药丸、中文主名与毛玻璃规则；真实 Chromium 在 1440×900、1280×800、1280×760、1024×700、390×844 双主题验收分组无空洞、搜索 `token` / `onebot` / `plugins.settings`、热生效与脱敏徽章、无横向溢出、无非空内联 `style`，并抽检总览与插件页。随后跑 `node --check`、`gofmt -l`、`git diff --check`、Go `-race`、54 卡与 `Verify-All.ps1 -Level Full -Parallelism 1`。

### 5.8 阶段 M：零构建 ESM 模块化、侧栏收放、脱敏运行日志页与内置确认框

- **零构建模块化**：`assets/` 保持**一层扁平**（`path.Base(name) != name` 会 panic，禁止新建子目录），按职责把原单文件 `app.js` 拆成原生 ES Module：`app.js`（入口与事件分发）、`app-core.js`（状态 / API / 主题 / 光晕 / 通用格式化）、`app-view-overview.js`、`app-view-plugins.js`、`app-view-system.js`、`app-view-logs.js`、`app-modals.js`（配置弹窗与内置确认框）。`index.html` 改为 `<script type="module" src="/assets/app.js" defer></script>`；`script-src 'self'` 原生允许同源模块加载，各模块经 `GET /assets/{name}` 强 ETag 缓存，缓存与 CSP 语义不变；不引入 Node、`node_modules`、打包器、外站 CDN 或远程字体。
- **护栏同步**：`ui.go` 的 `required` 列表补齐全部新增 `.js` / `.css` 模块，缺任一资产即启动 panic；`ui_test.go` 改为汇总 `assets/` 下**全部** `.js` 资产（新增辅助函数），并对**每一个** `.js` 文件逐一断言不出现 `.style`、`style="`、`eval(`、`new Function` 与内联事件属性；`TestThemeAndBackgroundContract`、`TestPluginSuiteAggregationContract`、`TestOverviewPolishContract`、`TestSystemConfigConsolidationContract` 等既有静态契约全部继续有效（定位符随模块化调整为跨模块汇总语义，断言本身不回退）。
- **可折叠侧栏**：桌面端（`> 900px`）侧栏品牌区提供「收起 / 展开侧栏」按钮，带 `aria-label` 与 `aria-expanded`；状态写入 `document.documentElement.dataset.sidebar = 'collapsed' | 'expanded'` 并持久化到 `localStorage` 的 `otonashi.control.sidebar`，零内联 `style`。折叠态侧栏从 `250px` 平滑收窄到约 `72–78px` 图标栏：导航项只留图标（高亮胶囊居中 + `title` 提示，「插件与配置」保留紧凑角标），`APPEARANCE` 收敛为纵向图标快捷钮（一键切换雾白/深夜、一键切换立绘/纯净、换一幅小图标）与退出登录图标钮；右侧工作区随之拓宽。`<= 900px` 与 `390×844` 自动忽略折叠态，维持原有横向响应式导航。
- **运行日志页**：`WORKSPACE` 增加第 4 项「运行日志」（位于「系统配置」下方），顶栏标题「运行日志」、副标题「进程内存运行日志（已脱敏 · 只读）」；`1280×760` 展开态下 `OTONASHI` 到「退出登录」全部元素仍完整留在侧栏内、不截断不溢出。
  - 顶部紧凑工具条（与插件/系统检索条统一）：级别分段按钮（`全部` / `仅告警+错误 (WARN+)` / `仅错误 (ERROR)`）、关键词搜索框、`自动跟踪` 开关（默认开启 3 秒 `since` 增量轮询，仅页面可见且停留在本页时轮询）、`暂停` / `刷新`、`清空屏幕`（只在前端记录 `clearSeq` 隐藏旧行，不删服务端缓存，配「恢复全部」）与 `复制日志`（复制当前过滤后的脱敏文本）。
  - 状态摘要条：显示 `已捕获 N / 容量`、历史覆盖丢弃数（如有）、生效 `log.level` 与脱敏提示。
  - 日志流卡片：润瓷毛玻璃，双主题可读；等宽紧凑行展示 `时间（HH:mm:ss.SSS）`、`级别徽章（INFO 冰蓝 / WARN 琥珀 / ERROR 玫红）`、消息正文，以及行内紧凑的脱敏结构化字段标签（如 `plugin=memes.core`、`key=capoo_love`、`latency_ms=686`）；`WARN` / `ERROR` 行带柔和色带/淡底高亮；默认最新在顶部，与 `since` 增量更新无缝配合。
- **内置毛玻璃确认框**：`setLayer`、`switchConfigSub`、`addGroupSelector`、`closeConfig` 不再使用浏览器原生 `window.confirm`，统一改为与双主题一致的内置毛玻璃浮层（挂在配置弹窗之上），支持明确提示语、主/次按钮、`Esc` 取消与合理焦点管理，**绝不销毁**底层正在编辑的 `#config-overlay` DOM。
- **配置表单紧凑化**：`#config-fields` 的 `.field-grid` / `.field` 收成 AstrBot 式紧凑设置行（布尔三态 `继承 / 开 / 关`、数字与文本输入更利落），减少大片留白，让 `webpage.auto`（17 项）与 `logier.illustration`（9 项）少滚动；保留四层标签、继承提示、secret 掩码、`allowed_domains` 标签编辑与全部可访问性语义，不破坏既有 E2E 交互路径。
- **影响边界与验收**：本阶段改 `app.js`（拆分为多个扁平模块）、`app.css`、`index.html`、`ui.go`、`ui_test.go`、`internal/observability`（环形缓冲 + 脱敏 + 双写 handler）、`internal/control`（`/api/logs`）、`internal/app`（装配注入）、本 ADR 与 `docs/README-Otonashi.md`；不改鉴权中间件语义、OneBot/渲染契约、四层 YAML 写回与 `plugins/system` 行为，不新增内联 `style` / `.style` / `eval`，`style-src 'self'` 不变。验收：`go test -race -count=1 -p 1 ./internal/observability/... ./internal/control/... ./internal/app ./plugins/system`、全部 `.js` 模块 `node --check`、`gofmt -l` 为空、`git diff --check`、clean HEAD 下 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`，以及真实无头 Chromium 在 `1600×900`、`1440×900`、`1280×800`、`1280×760`、`1024×700`、`390×844` × `mist` / `midnight` 下的隔离验收（侧栏收放与记忆、运行日志过滤/增量轮询/切页停轮询/清空恢复、内置确认框零原生 dialog、总览/插件/系统/登录零退化、`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、无横向溢出、DOM 零非空内联 `style`、页面无未脱敏路径或凭据、未登录 `/api/logs` 与 `/api/overview` 均 `401`）。

### 5.9 阶段 N：左贴边悬浮胶囊侧栏与全站克制微动效

- **桌面侧栏定位契约（防瞬移）**：桌面端（`@media (min-width: 901px)`）`.sidebar` 统一使用**可连续插值**的固定定位：始终 `position: fixed; top: 50%; transform: translateY(-50%)`，展开态与折叠态只切换 `left` / `width` / `height` / `border-radius` / `padding`，因此收放是真正的连续过渡而不是 `sticky <-> fixed`、`calc() <-> auto` 的一帧瞬移。
  - 展开态：`left` 为主容器左内缘（`<=1560px` 用 `22px`，`>=1561px` 用 `calc(50vw - 758px)`，由媒体查询给出纯 `px` / 纯 `calc()` 起止值以避免 `max()` 混用阻断插值）、`width: 250px`、`height: calc(100vh - 44px)`、`border-radius: var(--radius-xl)`，视觉与原先严丝合缝。
  - 折叠态（`html[data-sidebar="collapsed"]`）：`left: 10px`、`width: 56px`、`height: 380px`（阶段 Y 前为 336px；极矮窗口由 `@media (max-height: 424px)` 回落为 `max(350px, calc(100vh - 44px))`，见 §5.21）、`border-radius: 999px`，成为**左贴边、垂直居中的独立竖向悬浮胶囊**，保留与双主题一致的毛玻璃高光与柔和投影。
  - 过渡曲线：几何属性统一 `340ms cubic-bezier(0.22, 1, 0.36, 1)`；胶囊 `border-radius` / `width` / `height` 允许极轻微弹性（`cubic-bezier(0.34, 1.18, 0.64, 1)`），不得过弹晃眼。
- **工作区让位**：侧栏脱离文档流后，`.shell` 在桌面端改为单列并用 `padding-left` 让位——展开态 `296px`（22 + 250 + 24），折叠态 `84px`（胶囊 10 + 56 + 18 净空），与侧栏同一曲线同步过渡；任何桌面视口下 `.workspace.left > .sidebar.right`，无重叠、无横向溢出。`<= 900px` 移动端继续 `display: block` + 静态侧栏，**忽略**桌面胶囊折叠态。
- **胶囊内容契约（阶段 Y 后约 7 枚图标）**：折叠态只保留顶部「展开侧栏」按钮（`data-action="sidebar-toggle"`）、极细发丝分隔线、5 枚页面导航图标（总览 / 插件与配置 / 帮助 / 系统配置 / 运行日志，点击直接切页，不强迫展开）与 `插件与配置` 的迷你角标、底部 1 枚 `data-action="theme-cycle"` 主题切换图标；品牌副标题、文字标签、`APPEARANCE` 卡片、氛围/换一幅次级按钮、`SESSION` 行与退出登录长按钮在折叠态收敛隐藏，**展开态与移动端功能一项不缺**。折叠态点击胶囊外壳空白/分隔区域（未命中任何 `[data-action]`）同样顺滑展开。文字块统一 `white-space: nowrap` + `overflow: hidden` + 显隐过渡，避免收缩过程中换行跳动。
- **动效契约（克制、只走 `transform` / `opacity`）**：
  - 切页入场：`#view-root` 只在**真实切页并首次渲染完整内容**时获得一次 `viewEnter`（`opacity 0→1`、`translateY(8px)→0`、`220ms cubic-bezier(0.22, 1, 0.36, 1)`）；总览 10 秒 `patchOverview()`、日志 3 秒 `updateLogsStream()`、插件/系统搜索筛选重绘与 loading 占位**绝不**重播。
  - 配置弹窗：`.overlay` 遮罩淡入 `180ms`、`.config-sheet` 轻缩放上浮 `220ms`，**仅在 `#config-overlay` 新挂载时**播放；弹窗打开期间的切层、切子插件、增删 tag、刷新字段继续走 `renderConfigSheet(false)` / `renderConfigFieldsInto()` 原地更新，严禁重建或重播。
  - 内置确认框：`.confirm-layer` 淡入 + `.confirm-card` 微弹性弹出 `190ms`。
  - 优雅退场：关闭配置弹窗与确认框不再硬删 DOM，而是加 `.is-closing` 播放约 `150ms` 反向淡出，等待 `animationend` **加短兜底定时器**后再 `.remove()`；收尾必须**幂等**（连点关闭、连续 `Esc`、快速开合都不重复触发）、不得留下孤立遮罩、`state.config` 不得错乱；新挂载弹窗前先清理仍在退场的旧节点，避免旧动画误删新弹窗；`switchView` 的 `closeConfig(true)` 不得卡住切页。
  - 控件触感：按钮与导航项 `:active` 统一轻压（`scale(0.985)`），与全站曲线一致。
- **Reduced Motion**：保留全局 `@media (prefers-reduced-motion: reduce)`（动画/过渡时长 `0.01ms !important`）；所有依赖 `animationend` 的退场收尾在缩短动画下仍能立即完成，浮层绝不卡死或残留不可点击遮罩。
- **总览系统视图预览列宽修复**：`.system-entry--preview` 由 `minmax(0, 1fr) minmax(0, 1.2fr) auto` 调整为 `minmax(96px, 0.72fr) minmax(0, 1.48fr) auto` 并让值列单行不折行，使 `http://127.0.0.1:18080` 与 `ws://127.0.0.1:3001/` 在 `1280×760` 及以上视口完整单行展示；`TestOverviewPolishContract` 的列宽断言同步更新。
- **不变量**：折叠状态仍持久化到 `localStorage` 的 `otonashi.control.sidebar`（`collapsed` / `expanded`）；继续使用内置 `confirmDialog`，全站零 `window.confirm`；任何 `.js` 不得出现 `.style` 赋值、内联 `style="..."`、`eval`、`new Function` 或内联事件属性，所有动效一律通过 CSS 类或 `dataset` 状态切换实现。
- **影响边界与验收**：本阶段只改 `app.css`、`app.js`（侧栏外壳点击与切页入场类）、`app-core.js`（`applySidebar` 相关状态）、`app-modals.js`（弹窗/确认框退场收尾）、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改后端 API、鉴权、配置写入、日志契约与 `plugins/system` 行为。验收：`go test -race -count=1 -p 1 ./internal/control/... ./internal/app`、全部 `.js` 模块 `node --check`、`gofmt -l` 为空、`git diff --check`、clean HEAD 下 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`，以及真实无头 Chromium 在六视口 × 双主题下的量化验收（胶囊几何与居中、收放中间帧非瞬移、刷新后恢复折叠态、移动端不受污染、切页与局部刷新隔离、弹窗/确认框动效与原地更新不重播、`reducedMotion: 'reduce'` 下全部立即可用、`render.url` 单行、`consoleErrors=[]` / `pageErrors=[]` / `failedRequests=[]` / 零横向溢出 / DOM 零 `[style]`）。

### 5.10 阶段 O：总览口语化命名、真实「消息总数」计数与看板级可编辑卡片

- **阶段 1（语义去黑话）**：只改**总览页**默认文案，系统配置页 `'基础与运行边界'` 等既有锚点不动。默认主标题：`分发器吞吐 → 事件总数`、`Render 探活 → 渲染延迟`、`触发脉冲 → 指令统计`、`运行边界 → 运行概览`；空状态、告警条与辅助说明同步口语化。
- **阶段 2 后端契约（`dispatcher.messages_total`）**：
  - `Otonashi/internal/dispatch/dispatcher.go`：`Dispatcher` 新增 `messages atomic.Uint64` 与只读 `MessagesCount() uint64`；在 `Dispatch(ctx, evt)` **成功入队**处（紧邻 `d.delivered.Add(1)`，队列满被丢弃时**不**计入）仅当 `evt != nil && evt.PostType == "message"` 时 `d.messages.Add(1)`。
  - 口径锁定：`MessagesCount()` 只统计入队的**聊天消息**事件；`notice`、`request` 与 OneBot 心跳/生命周期 `meta_event` 不计入，但仍计入 `DeliveredCount()`（后者等于全部成功入队事件）。热路径上只有一次轻量条件判断与一次原子自增，**不新增锁、阻塞、日志 IO 或额外分配**。
  - 透出链路：`observability.DispatcherStatus.MessagesTotal`（`json:"messages_total"`）→ `App.statusSnapshot()`（`MessagesTotal: a.dispatcher.MessagesCount()`）→ 只读 `/status` 与 `GET /api/overview` 的 `dispatcher.messages_total`。两者依然**绝不**暴露原始消息正文、发送者昵称、真实 QQ 号/群号或敏感路径；`messages_total` 只是脱敏整型计数。
- **阶段 2 前端：总览看板级可编辑模式**：
  - 卡片集合固定为 9 张：顶排状态卡 `onebot` / `traffic` / `render` / `triggers`，主体面板卡 `stats` / `plugins` / `accounts` / `system` / `summary`；每张卡都有稳定 id，默认标题取自阶段 1 文案。
  - 编辑入口只在 `state.view === 'overview'` 时出现在顶栏操作区（`编辑看板` ↔ `完成编辑` + `恢复默认`，需要确认时走内置 `confirmDialog`）；**非编辑态不新增整行工具条**，`1280×760` 默认仍一屏（`scrollHeight <= 760`）。切走视图再切回自动退出编辑态。
  - 编辑态能力：自定义标题（`1..24` 字符，空串失焦回退默认标题）、显示/隐藏（隐藏区可一键恢复；全部隐藏时有引导卡，绝不出现空白死区）、调整顺序（顶排卡 `↑/↓` + 拖拽；面板卡 `↑/↓` 与 `←/→` 跨栏 + 拖拽）、切换统计口径。
  - 口径切换：`traffic` 支持 `events`（默认，主数字 `delivered_total`，副标题 `队列 N · 已丢弃 N`）与 `messages`（主数字 `messages_total`，副标题 `全部事件 M · 队列 N · 丢弃 N`）；用户未自定义标题时默认名随口径联动（`事件总数` ↔ `消息总数`），自定义后尊重别名。`render`（`延迟(ms)` ↔ `累计渲染次数`）与 `triggers`（`触发总量` ↔ `失败数`）提供同款克制副口径。
  - 顶排网格列数随可见卡片数自适应（`data-cols="1|2|3|4"`），不留空洞；面板卡按左右两栏组织，可跨栏移动。
  - **持久化**：`localStorage` 键 `otonashi.control.overview_board`，结构 `{ v: 1, pulse: [...], left: [...], right: [...], hidden: [...], titles: {...}, metrics: {...} }`；读写全程 `try/catch` + 字段白名单校验，损坏 JSON、未知 id、旧版缺省卡片都平滑补全并清洗，绝不抛异常或丢卡。
  - **轮询隔离（高优先级不变量）**：总览 10 秒 `loadOverview({ patch: true })` → `patchOverview()` 在**看板编辑态或焦点位于卡片标题输入框内**时不得覆写 `.pulse-grid` / 面板头部 DOM，只更新内存态数据；退出编辑态后再整体刷新，确保用户输入不丢焦点、拖拽不被打断。
  - 全部排序、显隐、拖拽高亮、列数自适应与编辑态高亮一律通过 **CSS 类或 `dataset`** 切换实现；任何 `.js` 不得出现 `.style` 赋值、内联 `style="..."`、`eval`、`new Function` 或内联事件属性。
- **不变量**：系统配置页分组标题 `'基础与运行边界'` 不变；左贴边悬浮胶囊侧栏与全站微动效（§5.9）不受影响；折叠态下 `workspace.left > sidebar.right`；`render.url` / `onebot.url` 保持单行。
- **影响边界与验收**：本阶段改 `internal/dispatch/dispatcher.go`、`internal/observability/status.go`、`internal/app/app.go`（`statusSnapshot`）、上述包的单测、`app-view-overview.js` / `app.js` / `app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改鉴权、配置写入、日志契约与插件行为。验收：`go test -race -count=1 -p 1 ./internal/dispatch/... ./internal/observability/... ./internal/control/... ./internal/app`、全部 `.js` `node --check`、`gofmt -l` 为空、`git diff --check`、clean HEAD 下 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`，以及真实无头 Chromium 六视口 × 双主题 + 胶囊折叠态的量化验收（默认文案与 `1280×760` 一屏、注入 `meta_event`/`notice`/`message` 后 `messages_total < delivered_total`、看板编辑全链路含刷新后恢复与恢复默认、编辑期间轮询不丢焦点、全局零错误零横向溢出零 `[style]`）。

### 5.11 阶段 P：全站 60–120fps 丝滑重构（胶囊编排、FLIP 与去闪屏）

- **统一动效变量**：`app.css` 顶部建立 `--ease-fluid: cubic-bezier(0.22, 1, 0.36, 1)`、`--ease-spring: cubic-bezier(0.2, 0.9, 0.22, 1.04)`、`--dur-morph: 400ms`、`--dur-micro: 190ms`；侧栏外盒、工作区让位与内部编排全部用同一套曲线与节奏，不再出现外盒弹太快、工作区拖在后面。
- **侧栏收放编排（严禁第 0 帧 `display: none`）**：
  - 折叠态隐藏块（`.brand`、`.nav__label`、`.nav__text`、`.sidebar__spacer`、`.sidebar__ambience`、`.sidebar__foot`、`.sidebar__compact` 的氛围/换图按钮、`.sidebar__hairline`）不再用 `display: none`，改为 `opacity` + `transform: translateX(-6px)` + `pointer-events: none` + `max-height` + `visibility` 的**双向编排**：收起时前 `0–110ms` 淡出微移、随后才脱离布局；展开时外盒先撑开，内容在 `~120ms` 延迟后 `180–220ms` 淡入落位，绝不在 `56px` 窄缝里硬挤大块元素。
  - 过渡属性写在**目标态**规则上（收起走 collapsed 规则的 delay，展开走展开规则的 delay），纯 CSS 即可双向编排，无需 JS 计时。
  - 5 枚 `.nav__icon` **横向定锚**：展开/折叠都保持 `justify-content: flex-start` + 相同左内距（`padding-left: 11px`），`.nav` 不再切换 `align-items`，`.nav__count` 统一绝对定位到右端，避免图标横向突跳；`.sidebar__toggle` 用 `margin-left/right: auto` 的可过渡外边距从右端滑到居中（折叠态的角标位点与按钮外边距已在 §5.12 热修中收紧）。
  - 折叠静止态仍严格只有 7 枚可见可点击图标（阶段 Y 前为 6 枚）；其余按钮 `visibility: hidden` + `pointer-events: none`（`visibility: hidden` 天然不可聚焦），不占布局、不截断。
- **右侧工作区合成卫生**：`.panel` / `.pulse-card` 加 `contain: layout style` 隔离重排传播；Toggle 期间由 JS 给 `document.documentElement` 挂 `data-sidebar-morphing="1"`（`transitionend` 目标守卫 + 兜底定时器清理），期间关闭卡片内部无关竞争过渡，并只在动画窗口内对侧栏启用 `will-change`。
- **看板 FLIP（Web Animations API）**：`app-view-overview.js` 提供 `flipOverviewChange(mutateAndRender)`——First 记录 `[data-board-card]` 的 `getBoundingClientRect()`、Last 执行状态变更与 `renderOverview()`、Invert & Play 用 `element.animate([...], { duration: 280, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' })` 做 `transform` 位移补间；`board-show` / `board-show-all` 新出现的卡片用 `opacity + scale(0.94) translateY(8px)` 淡入；`board-move`、`board-hide`、`board-show`、`board-show-all`、`board-reset` 与拖拽 `drop` 全部接入。`board-metric` 只对目标卡片的数字与副标题播放一次 `metricRefresh`，其余卡片原地不动。
  - **WAAPI 是唯一允许的「非 CSS 类」动效通道**：`element.animate()` 只驱动合成器层的 `transform` / `opacity`，不触碰 `.style` 与内联 `style="..."`，不违反 `style-src 'self'`；其余状态切换仍一律走 CSS 类与 `dataset`。
  - `reduced-motion` 下（`matchMedia('(prefers-reduced-motion: reduce)').matches`）跳过全部补间直接落位。
- **切页去闪屏**：`switchView` 引入 `navSeq` 防竞态序号与 `120ms` 延迟 loading 阈值——本机回环通常 2–10ms 内返回，直接平滑换入并 `playViewEnter()`，全程零 `.boot` 加载卡闪现；只有超过 120ms 才展示占位，响应回来且序号仍为最新时清定时器再入场。`playViewEnter` 的 `animationend` 必须校验 `event.target === root`。
- **插件套件手风琴**：`suite-toggle`、筛选与布局切换接入卡片 FLIP（`[data-suite-card]` / `[data-suite-row]`），刚展开的那张卡片额外播放 `suiteChildrenEnter`（仅在该卡片上），保留 `next.focus()` 与 `aria-expanded`。
- **`animationend` 冒泡守卫（全局）**：所有依赖 `animationend` 的收尾（`playViewEnter`、配置弹窗 `.is-closing`、确认框 `.is-closing`）都必须 `if (event.target !== container) return`，杜绝子元素动画冒泡误触发提前清理。
- **不变量**：最终静止几何不变——展开态 `250px`（`<=1560px` `left: 22px`、`>=1561px` `left: calc(50vw - 758px)`）、折叠态 `left: 10px` / `56×380` / `border-radius: 999px` / 恰 7 枚可见可点击图标（阶段 Y 前为 `56×336` / 6 枚）、`workspace.left > sidebar.right`、`1280×760` 默认总览 `scrollHeight <= 760`、`<= 900px` 移动端忽略折叠态；全站零 `.style` 赋值、零内联 `style="..."`、零 `window.confirm`；`prefers-reduced-motion: reduce` 下零补间直达且退场兜底永不卡死。
- **影响边界与验收**：本阶段只改 `app.css`、`app.js`、`app-core.js`、`app-view-overview.js`、`app-view-plugins.js`、`app-modals.js`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改后端 API、鉴权、配置写入、日志契约与插件行为。验收：`go test -race -count=1 -p 1 ./internal/control/... ./internal/app`、全部 `.js` `node --check` 与 ESM 依赖完整、`gofmt -l` 为空、`git diff --check`、clean HEAD 下 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`，以及真实无头 Chromium 的 rAF 全帧采样量化（侧栏收放中间帧与内部透明度曲线、终值几何、FLIP 期间 `getAnimations()` 有运行中补间且零 `[style]`、切日志页零 `.boot` 闪现、套件展开平滑且焦点保持、`reducedMotion: 'reduce'` 全链路直达、六视口 × 双主题零溢出零错误）。

### 5.12 阶段 P 热修：胶囊静态排版归位（顶部展开按钮居中与 `22` 角标归位）

- **问题**：阶段 P 用 `max-width: 0` / `max-height: 0` 隐藏折叠态的 `.brand` / `.nav__label` / `.sidebar__spacer` / `.sidebar__ambience` / `.sidebar__foot`，但没有清零它们的 `padding` / `margin` / `border-width` / `min-height` / `flex`；`.sidebar__brand-row` 仍带 `gap: 6px`、`.sidebar__brand-row .brand` 仍为 `flex: 1 1 auto`，于是在 `56px` 胶囊里凭空多出约 `22px` 隐形宽度，把 `26px` 的 `.sidebar__toggle` 顶到右侧圆弧壁上（实测水平中心偏差 `16px`、右缘 `67px` 溢出胶囊右缘 `66px`）。桌面通用 `.nav__count` 改成 `top: 50%` + `translateY(-50%)` 后，折叠态覆盖只改了 `right`，`22` 角标因此精确压在「插件与配置」图标几何中心（实测两者中心 Y 同为 `339px`）。
- **修复**：
  - 折叠隐藏块在 `110ms` 收紧拍把盒模型残余一并归零（`margin: 0; padding: 0; min-height: 0; border-width: 0; flex: 0 0 0;`，与 `max-height: 0` / `visibility: hidden` 同拍），展开态规则对称声明 `120ms` 的同名过渡；折叠态 `.brand` 同时显式覆盖 `.sidebar__brand-row .brand` 的权重。
  - 折叠态 `.sidebar` 恢复 `justify-content: center`、`.sidebar__brand-row` 收 `gap: 0` 并居中、`.sidebar__toggle` 改 `margin: 0 auto`，让图标与两条发丝分隔线在胶囊内垂直对称居中（当时为 6 枚 / `56×336`；阶段 Y 增加「运行日志」后为 7 枚 / `56×380`，见 §5.21）。
  - 折叠态 `.nav__count` 明确覆盖展开态的垂直居中规则：`top: 2px; right: 4px; transform: none; pointer-events: none; z-index: 1`。
  - 桌面块为 `.sidebar__hairline` 显式恢复 `display: block`（基础规则是 `display: none`，阶段 P 漏了这条，胶囊里两条分隔线此前根本没渲染），折叠态 `.sidebar__hairline` / `.sidebar__compact` 同时还原 `flex: 0 0 auto`，避免被展开态的 `flex: 0 0 0` 压成 0 高。
- **实测锚点**（无头 Chromium，1280×760，当时为 6 枚 / `56×336`；阶段 Y 后为 7 枚 / `56×380`）：`.sidebar__toggle` 与 `.sidebar` 水平中心偏差 `0px`（阈值 `≤1.5px`）、`toggleRect.left = 25px ≥ sidebarRect.left + 10`、`toggleRect.right = 51px ≤ sidebarRect.right - 10`；折叠态 `.brand` / `.nav__label` / `.sidebar__spacer` / `.sidebar__ambience` / `.sidebar__foot` 高度全为 `0`；胶囊顶部留白与底部主题图标下留白同为 `29px`；`.nav__count` 中心 Y `345px` 显著高于 `.nav__icon` 中心 Y `356px` 且不覆盖图标几何中心；rAF 中位 `16.7ms` / p90 `16.7ms` / max `33.4ms`；`mist` / `midnight` × `1280×760` / `1440×900` / `390×844` 零 `consoleErrors` / `pageErrors` / 失败请求。
- **收放中途的自由空间分配（平滑）**：严格按字面把 `.sidebar__spacer` 在 `110ms` 一并归零后，图标簇会在那一帧从胶囊顶部直接落到居中位（实测收起方向顶部按钮单帧 `+197.7px`、导航图标 `+169.7px`、主题图标 `−213.3px`；展开方向主题图标 `+314.7px`）。因此弹性间隔改为方向不对称：收起方向 `.sidebar__spacer` 不再用 `max-height: 0` 夹紧，而是让 `flex-grow` 随 `--dur-morph` 从 `1` 平滑降到 `0`（静止态 `flex: 0 0 0` 仍保证高度为 `0`），图标簇因此在收紧窗口内滑向胶囊中心；展开方向 `.sidebar .sidebar__spacer` 立刻恢复吸收（`flex-grow 0s linear 0ms`），内容在 `120ms` 落位前就贴住胶囊顶部，避免「先居中、再被内容顶回」的二次位移。实测孤立突变（单帧位移 ≥ 前后两帧 3 倍且 ≥ `20px`）：收起方向顶部按钮 / 导航图标 / 主题图标 `0 / 0 / 0`（严格字面版 `197.7 / 169.7 / 213.3`、阶段 P `0 / 0 / 308.5`），展开方向 `0 / 0 / 75.5`（严格字面版 `0 / 0 / 314.7`、阶段 P `0 / 39.7 / 244.6`）；主题图标那几档发生在它自身 `visibility: hidden` 期间，不构成可见跳变。帧间隔不变（空闲 / 收起 / 展开中位均 `16.7ms`，max `33.3ms`）。
- **影响边界**：只改 `app.css`（全部落在 `@media (min-width: 901px)` 内，`≤900px` 的计算样式与阶段 P 逐字节相同）与 `ui_test.go` 的 `TestSidebarCollapseContract`；不改 `app.js`、后端 API、鉴权、配置写入与日志契约。零 `display: none` 新增、零 `.style` 赋值、零内联 `style="..."`、零 `window.confirm` 的红线不变。

### 5.13 阶段 Q：总览「主机资源」监控卡（纯 Go 采集 + 双主题 + 看板可编辑）

- **采集契约（新增只读接口）**：新增 `GET /api/host`（`server.authenticated(...)`，`Cache-Control: no-store`，未登录 `401`），返回 `hostSnapshot`；`GET /api/overview` 的 `overviewResponse` 同步补 `Host *hostSnapshot`（`json:"host,omitempty"`），保证总览首帧即渲染主机卡片、无请求瀑布流。字段口径：
  - `cpu`：`model`（只读注册表 `HKLM\HARDWARE\DESCRIPTION\System\CentralProcessor\0` 的 `ProcessorNameString`，读取失败留空由 UI 回退 `N 核处理器`）、`logical_cores`、`active_cores`（使用率 ≥ `15%` 判定活跃）、`usage_percent`、`per_core_percent`（长度 == 逻辑核数）、`load_avg`（`[]float64,omitempty`，仅 Unix 有真实值时给出，Windows 不造假 `0.00 / 0.00 / 0.00`）；
  - `memory`：`total_bytes`、`used_bytes`、`free_bytes`、`other_used_bytes`、`process_rss_bytes`（uint64）、`usage_percent`；
  - `process`：`pid`、`go_version`、`os`、`arch`、`rss_bytes`、`heap_alloc_bytes`、`heap_sys_bytes`、`goroutines`（int）、`num_gc`（uint32）；
  - `sampled_at`（RFC3339）。
- **零依赖、零子进程**：`Otonashi/go.mod` 不引入 `gopsutil` 或任何新依赖、不引入 CGO 依赖；Windows 侧只用标准库 `syscall` + `ntdll.dll` / `kernel32.dll` / `advapi32.dll`，Linux 侧只读 `/proc`，其余平台优雅降级为 `runtime.NumCPU()` 与 Go 运行时指标。**严禁** `wmic` / `powershell` / `cmd` / `top` 等外部子进程。
- **安全边界**：不改未鉴权的 `observability.StatusSnapshot` 与 `6061` 的 `/status` 口径，不向免鉴权端口暴露 CPU 型号、PID、本机内存规模或核数等主机指纹；**严禁**暴露计算机名（`os.Hostname`）、系统用户名、本机可执行文件路径、启动命令行、环境变量与 MAC/IP 地址。采集器只由 `*control.Server` 持有，`control.enabled == false` 或 `DisableBuiltinPlugins`（`Otonashi-bench` 基线）时根本不创建——零采样调用、零锁、零额外分配。
- **采样语义**：`Server.Start()` 内同步采一次初始 CPU 基线（耗时 `< 1ms`，**不单起后台定时协程**）；每次 `Snapshot()` 在 `sync.Mutex` 内按最小间隔（`400ms`）节流：窗口内且已有缓存快照则直接复用缓存，避免并发刷接口产生极短时间窗口下的 `0%/100%` 抖动；超过间隔则采新快照并更新基线，用两次采样的时间差算真实区间使用率。
- **Windows CPU 关键公式**：`NtQuerySystemInformation(SystemProcessorPerformanceInformation = 8)` 的每核 `IdleTime` / `KernelTime` / `UserTime`（每核 48 字节）中，**`KernelTime` 已包含 `IdleTime`**，因此 `busy = (KernelTime − IdleTime) + UserTime`、`total = KernelTime + UserTime`，严禁 `Idle + Kernel + User` 重复累加；核心数组与 `retLen` 边界异常时回落 `GetSystemTimes` 整体口径。内存用 `GlobalMemoryStatusEx`，进程 RSS 用 `K32GetProcessMemoryInfo`（`GetCurrentProcess` 伪句柄，不额外申请进程权限）。
- **看板集成**：`host` 是第 **10** 张可编辑卡片，默认标题 `主机资源`，用**独立字段** `hostPosition: 'top' | 'bottom'` 表达「在 `.split-grid` 上方 / 下方」，不进 `left` / `right` 数组；`sanitizeBoard` 对阶段 O 的旧缓存（不含 `host` 字段）平滑补齐 `'bottom'` 且不丢已有设定；编辑态提供改名（`1..24` 字符）、`×` 隐藏 / 已隐藏栏恢复、`↑` / `↓` 在上下位之间切换，并沿用阶段 P 的 FLIP 滑移与 `localStorage` 持久化。
- **前端排版与零内联样式**：卡片为全宽三栏（桌面 `repeat(3, minmax(0, 1fr))`，`≤1180px` 自适应 2/1 列，`390×844` 单列）：左栏 `CPU 使用率`（SVG 圆角进度条 + 每核热力方块，`data-heat="0..5"`（`0`: <10%、`1`: 10–30%、`2`: 30–50%、`3`: 50–70%、`4`: 70–88%、`5`: ≥88%）驱动双主题配色，高负载文字自动反白）、中栏 `内存使用`（同一 `<svg viewBox="0 0 100 6">` 内的「音无进程 RSS 段 + 其他已用段」双色叠层条 + GB/MB 自动图例）、右栏 `运行进程`（`PID` 胶囊 + RSS / Go 堆内存 / 协程·GC 三行）。进度条宽度只用 SVG `width` / `x` **属性**，颜色只用 CSS 类或 `data-heat`，**零 `.style`、零内联 `style="..."`**（严格 CSP `style-src 'self'`）。
- **刷新节奏**：独立轻量 `GET /api/host` 轮询（`4500ms`），仅在已登录 + 页面可见 + 停留在总览 + 未打开设置 + 非看板编辑态 + 焦点不在标题输入框时发起；卡片右上「刷新」按钮立即拉一次并局部刷新数字、SVG 宽度与 `data-heat`，**不重建整卡、不重播 `viewEnter`、不抢焦点**；切走总览、打开设置或页面隐藏后立即停止请求。
- **首屏与验收（取代 §5.11 的一条不变量）**：默认配置下 `1280×760` 首屏仍完整保留 Hero + 4 张状态卡 + 主体 `.split-grid`（主机资源卡位于折叠线以下，下滚可见）；`1440×900` 可在首屏看到大部分或全貌。本阶段**取代** §5.11「`1280×760` 默认总览 `scrollHeight <= 760`」这一条不变量——新契约是「首屏核心区（Hero + 状态卡 + 主体区）不越界，主机资源卡允许整卡下移、总览文档可滚动」。
- **影响边界**：新增 `Otonashi/internal/control/host.go` / `host_windows.go` / `host_linux.go` / `host_other.go` / `host_test.go`，改 `internal/control/server.go` / `api.go` / `api_test.go` 与 `internal/control/ui/assets/app-view-overview.js` / `app.css` / `app.js` / `ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改后端插件行为、鉴权模型、日志契约、`/status` 口径与 `go.mod` 依赖面。

### 5.14 阶段 R：真·锅巴分栏设置弹窗与「真凭据 vs 普通路径/图源」的掩码收口

- **问题**：阶段 J 起的插件设置弹窗有四个真实痛点——① 14 颗子功能药丸糊成两排占在表单头顶（`.config-suite-tabs`）；② `.config-context` 蓝色大横幅 + `.layer-note` 灰色大横幅常驻，挤掉半屏；③ 每个字段下方把同一句提示重复三遍、布尔字段是僵硬的三方格；④ 普通本地目录（`illustration_dir`）、图源 URL 列表（`sources` / `illustration_urls`）、头像模板（`avatar_source`）与生成服务地址（`memes.base_url`）因为声明了 `Secret: true` 而全部变成 `***` 盲盒，管理员既看不到当前值也无法逐条微调。
- **安全边界不变（不降级真凭据保护）**：
  - **真凭据继续严格掩码**：`webpage.*.proxy_url`（出站代理常带 `user:pass@`）、`control.token`、`onebot.access_token`、`render.auth_token` 等一切 `Secret: true` 字段仍走 `***` 掩码 + 只写不读回（PUT 带回 `***` / 空值保留原密文）。`webpage` 的 `proxy_url` **明确保留 `Secret: true`**。
  - **依然严禁任意文件浏览器**：控制面只监听本机回环并严格登录鉴权；不新增目录列举、文件浏览、缩略图预览或按路径代理端点。管理员仍然手打路径，由插件自己校验。
- **后端掩码收口（§4 同步修订）**：`secret: true` 的用途收窄为「真凭据」。下列字段改为 `Secret: false`（普通可见文本 / 列表）：
  - `logier.illustration`：`illustration_dir`、`sources`、`illustration_urls`、`avatar_source`；
  - `memes.core`：`base_url`。
  这四类字段的 `Description` 同时从整段「内容以 *** 回显，留空或 *** 保留原值……」改写为**一行简明说明**（如「本地图片目录路径，默认 ./data/illustrations（不支持浏览目录）」）。
  - **URL 内嵌凭据兜底**：普通可见的字符串 / 列表字段若形如 `scheme://user:pass@host`，GET 只把 **userinfo** 掩成 `***`（`https://***@host/path`），主机名 / 路径 / 查询原样保留；`./data/illustrations`、`D:\pics`、`https://api.example.com/img` 一律不掩码。PUT 带回带 `***` userinfo 的值时，服务端用该层已存值的 userinfo 原样还原，绝不把 `***` 写回磁盘。
- **前端：锅巴式宽体分栏浮层（1000–1100px）**：
  - **组合插件套件**：放弃顶部 `.config-suite-tabs`，改为**左竖向子功能栏 + 右侧纯净表单滚动区**——左侧固定约 `210–224px` 的 `.config-sidenav`，列出全部子模块中文名、状态点（运行中 / 已停用 / 共享配置）与微弱计数，点击或键盘切换右侧内容并让右区滚回顶部；弹窗主体只有内容区滚动，顶部与底部操作栏不跟着滚走；`<= 900px` 收敛为顶部可横向滚动的紧凑切换条，绝不挤压右区产生横向溢出。
  - **独立单插件与 1–2 项开关轻插件**：保留 `.config-sheet--compact` / `.config-sheet--switch` 的轻巧居中尺寸，不把只有 1 个开关的小插件拉成 1080px 空旷大宽窗。
  - **头部大瘦身（`.config-head`）**：只留插件中文标题、一行极短副标题、右上角状态点、可选紧凑临时启停按钮与 `×` 关闭钮；原先那排 5 颗徽章（`可保存` / `配置版本 N` / `N 项设置` 等）下沉到页脚小字。
  - **移除两块常驻长提示框**：`.config-context`（蓝色大横幅）与 `.layer-note`（灰色大横幅）**直接移除**；`默认层` / `用户层` / `群组层`（及群组选择器下拉 + `+` 新增）合并进顶部仅约 `42px` 高的单行 `.config-toolbar`，右侧只留一句极简浅灰说明或 `?` 悬浮提示。**打开 `共享图库` 或 `webpage.auto` 时，视口上半屏必须直接露出第 1~6 个核心表单项。**
  - **底部吸底页脚（`.config-foot`）**：左侧轻量元信息（如 `默认层 · 配置版本 1 · 改后热生效`），右侧 `清空本层` / `取消` / `保存并热更新`。
- **前端：锅巴式高密度设置行**：
  - **一栏一行、零重复废话**：标题 + 轻量灰色键名；本层显式覆写时显示小巧 **`已覆写`** 点标与 **`↺ 恢复继承`** 小字按钮；`.field__foot` 中与描述重复的提示语**彻底删除**，每项下方最多只保留一行浅灰简介（`.field__help`），没有说明的字段不占底部行高。
  - **真·滑动 Switch 替代三方格**：布尔字段改为轨道 + 圆形滑块的拨动 Switch（滑块位移 `160ms`）。继承态展示当前生效的开 / 关并旁带柔和 `继承中` 小标签；点击 Switch 即写入本层显式覆写（`开` / `关`）；本层显式覆写后旁给出极小巧的 **`↺ 继承`** 还原按钮。切换子功能 / 层级时的未保存守卫、内置 `confirmDialog` 与 `.is-closing` 幂等退场语义不变。
  - **列表 Tag 编辑器**（`.tag-add .btn` 强制 `white-space: nowrap; flex-shrink: 0;`）：根治 `[添加]` 竖折成「添\n加」；图源 / 域名列表直接渲染真实条目 Tag，支持单条 `×` 删除、输入框按 `Enter` 或点 `添加` 单条追加。
  - **真密文 `👁` 显隐切换**：仅对 `Secret: true` 的字符串字段在输入框末尾配一枚小巧 `👁` 按钮，允许临时切 `text` / `password` 确认没输错字（已存旧密码仍以 `***` 占位保护，不读回明文）。
- **不变量**：全站 `.js`（含注释）零 `.style`、零内联 `style="..."`、零 `window.confirm`；`#config-overlay` 原地切换（切子功能 / 切层 / 增删 Tag / 启用停用时不销毁重播入场动画）；`confirmDialog` 内置确认框与 `.is-closing` 幂等退场；四层（默认 / 用户 / 群组）覆盖语义、群组 selector 整体提交与保存后原地刷新逻辑不变；`style-src 'self'` 与双主题其余视觉不变。
- **影响边界与验收**：改 `Otonashi/plugins/logier/schema.go`、`Otonashi/plugins/memes/schema.go`、`Otonashi/plugins/logier/illustration_schema_test.go`、`Otonashi/internal/control/settings.go`（userinfo 掩码与还原）及其单测、`Otonashi/internal/control/ui/assets/app-modals.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；**不改** `webpage` 的 `proxy_url` 掩码语义、不改鉴权模型、不改 `FileStore` 原子写回、不新增目录列举端点。验收：`go test -race -count=1 -p 1 ./plugins/logier/... ./plugins/memes/... ./plugins/webpage/... ./internal/control/... ./internal/app`、全部 `.js` `node --check`、`gofmt -l` 为空、`git diff --check`、clean HEAD 下 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`，以及真实无头 Chromium 四视口 × 双主题验收（左竖栏、右区首屏露出、overlay 同一 DOM 节点不重播动画、内置确认框且 `nativeDialogs=0`、明文目录与 URL 可见、逐条增删与保存回读一致、`[添加]` 按钮单行不换行、`proxy_url` 仍为 `***` 且留空保存不抹掉旧密文、Switch 与 `↺ 恢复继承` 正确写回、全视口零溢出零错误零 `[style]`）。

### 5.15 阶段 S：插件设置两层化收口（全局配置 + 分群覆盖）

- **问题**：阶段 R 之后的配置弹窗顶部仍是 `默认层 8` / `用户层 0` / `群组层 0` 三枚标签，但它们既误导又单位混乱：
  - **「用户层」是幽灵概念**：`internal/pluginconfig.Layers` 的覆盖顺序是 `Schema 默认 -> defaults -> user -> groups`，其中 `defaults` 与 `user` **都是无条件生效的全局 map**，根本不存在 QQ `user_id` 维度。把两个全局 map 拆成两个 tab，会让管理员误以为「用户层是按 QQ 用户配置」，也不知道平时该改哪一个。
  - **角标单位混用**：`默认层 8` 统计的是**字段数量**，`群组层 0` 统计的是**群规则数量**，两个不同量纲的数字并排显示（`8 | 0 | 0`）无法一眼读懂。
- **前端两层模型（阶段 S）**：
  - 层级标签精简为 **2 枚**：**`全局配置`**（角标 `N 项`，统计 `Object.keys({ ...defaults, ...user }).length`）与 **`分群覆盖`**（角标 `N 群`，统计 `Object.keys(groups).length`），两个角标**都带明确单位**。
  - **彻底去除「用户层」「默认层」「群组层」字样**（全部 `.js` 资产不得再出现这三个词，也不得再出现 `data-layer="user"`）。提示语改为 `对所有群与私聊生效；未改动项使用默认预设` 与 `按 覆盖顺序：default → 账号:default → 群号 → 账号:群号 覆盖全局配置`；`GROUP_ORDER_NOTE` 同步改为 `覆盖顺序：default → 账号:default → 群号 → 账号:群号`；页脚显示 `全局配置 · 配置版本 N · 改后热生效` / `分群覆盖 (selector) · 配置版本 N · 改后热生效`。
  - **统一工作副本**：抽出单一 helper `layerWorkingCopy(data, layer, selector)`，`loadConfigFor` / `setLayer` / 切群 selector / `addGroupSelector` / 保存后 `reloadConfig` 全部走它——`global` 层取 `{ ...(data.layers.defaults || {}), ...(data.layers.user || {}) }`，`groups` 层取 `deepClone((data.layers.groups || {})[selector] || {})`。`reloadConfig` 不再直接读 `data.layers[config.layer]`（`global` 时该键并不存在，必须走合并副本）。
  - **字段状态文案各安其位**：`全局配置` 下未自定义显示 `预设`（Switch 旁柔和灰字 `默认`）且**不显示重置按钮**，已自定义显示 `已自定义` + `↺ 恢复默认`；`分群覆盖` 下未在本群覆盖显示 `继承中` 并弱标注真实来源（`来自全局配置` / `来自分群 default` / `来自默认预设`），已在本群覆盖显示 `已覆写` + `↺ 恢复继承`。
  - **底栏清空按钮与确认框**文案随视图动态切换（`恢复默认` / `清空当前规则`；确认框标题 `清空当前全局非密钥自定义？` / `清空该分群的非密钥覆盖？`），保留「密钥字段由服务端保留原值；保存后才会写回 YAML」说明。
  - **修复分群覆盖下列表 Tag 的继承编辑缺陷**：在 `分群覆盖` 查看一个尚未单独覆写的列表字段时，界面显示继承的条目，但 `addTag` / `removeTag` 从 `working[key] || []` 起手——「添加」会把继承列表整体覆盖丢光、「×」点继承条目毫无反应。修复：非 `Secret` 列表字段在 `!hasOwn` 时先把 `effectiveInfo(field).value` 浅拷贝进 `config.working[key]`，再执行追加或删除。
- **后端：显式 opt-in 的旧 `user` 层收口（零破坏 API）**：
  - **不动** `internal/pluginconfig` 解析逻辑、不改 `config.example.yaml`、**不改既有 `GET`/`PUT` 的 `defaults` / `user` / `groups` JSON 结构**；仅在 `internal/control` 增加一个**显式 opt-in** 标记，使现有所有 API 与存量用例 100% 向后兼容。
  - `layersRequest` 新增 `PromoteUserToDefaults bool`（JSON tag `promote_user_to_defaults,omitempty`）。**未传或为 `false` 时，`mergeLayers` 原有语义一字节不变。**
  - 当 `PromoteUserToDefaults == true` 时：
    - **参数校验**：`request.Defaults == nil || request.User != nil` 一律返回参数错误（HTTP 400 `invalid_settings`），禁止歧义组合。
    - **合并旧全局基线**：构造 `baselineDefaults` = `existing.Defaults` 叠加 `existing.User` 中**已声明于 Schema 的字段**（顺序与运行时一致：`user` 覆盖 `defaults`；`existing.User` 里 Schema 之外的不透明键**不得**混进 `defaults`）。
    - 对 `baselineDefaults` 执行常规 `applyLayer(baselineDefaults, request.Defaults, schema)`，结果作为 `merged.Defaults`。于是 `existing.User` 里的 `Secret: true` 密文（如 `proxy_url`）在本次留空或传 `"***"` 时从基线安全继承进 `merged.Defaults`——**既不丢失也不泄露**；带 `user:pass@` 的可见 URL 也会按同源 host 规则从基线正确还原 userinfo。
    - **清理 `merged.User`**：拷贝 `existing.User` 后删除所有 Schema 声明过的 key（**包括 `Secret: true` 字段**），仅保留 Schema 之外的遗留不透明键；清理后为空则置 `nil`。由于 `filestore.go` 的 `layersNode` 在 `len(layers.User) == 0` 时自动省略 `user:` 节点，YAML 落盘后自动变得清爽，并**彻底根除「旧 `user` 继续遮蔽 `defaults`」**。
  - **安全后果**：绝不允许「旧 `user` 悄悄继续压住新 `defaults`」，也绝不允许「保存后把旧 `user` 中的密文丢掉」——这正是该 opt-in 标记存在的唯一理由。
- **不变量**：`internal/pluginconfig` 的四层 YAML 读取格式、`config.example.yaml`、既有 `GET`/`PUT` JSON 结构与所有未带该标记的调用全部不变；全站 `.js`（含注释）零 `.style`、零内联 `style="..."`、零 `window.confirm`；`#config-overlay` 原地切换（切全局/分群、切群 selector、增删 Tag、切子功能、保存后刷新均不销毁重建遮罩、不重播弹入动画）。
- **影响边界与验收**：改 `internal/control/settings.go`（`layersRequest` + `mergeLayers` 的 promote 分支）、`internal/control/api.go`（错误文案）、`internal/control/settings_test.go`、`internal/control/api_test.go`、`internal/control/ui/assets/app-core.js`（`GROUP_ORDER_NOTE`）、`app-modals.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改 `internal/pluginconfig`、`config.example.yaml`、插件行为与鉴权模型。验收：`go test -race -count=1 -p 1 ./internal/control/... ./internal/app ./internal/pluginconfig/...`、全部 `.js` `node --check` 与 ESM `link()` 验证、`gofmt -l` 为空、`git diff --check`、clean HEAD 下 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`，以及真实无头 Chromium 隔离 E2E（夹具含遗留 `user:` 覆盖：普通项、`Secret: true` 密文、带 userinfo 的可见 URL、分群规则）：顶部只有 2 枚层切换且角标带单位、页面无「默认层 / 用户层 / 群组层」字样、全局配置正确呈现原 `user` 覆盖后的生效值、保存后**实查磁盘 YAML** 确认新改动落在 `defaults`、旧 `user` 的 Schema 字段已清除且密文安全转移、分群覆盖下继承列表可逐条增删、未保存时切换弹内置确认框且 `nativeDialogs === 0`、双主题 × 多视口零溢出零错误零 `[style]`。

### 5.16 阶段 T：日/夜主题切换动效与日月双态图标

- **问题 1：日间与夜间显示同一枚「带点月亮」**。`ICONS.theme` 是一枚静态 SVG（月牙里塞了 4 条小短线），在 `.sidebar__compact .icon-btn svg` 仅 `15×15px` 时缩成一块「带斑点的小月饼」；`app.js` 的折叠胶囊直接写死 `${ICONS.theme}`，而 `applyTheme()` 只更新 `title` 与 `aria-pressed`，**从不在 `mist` 与 `midnight` 之间切换日/月图标**。
- **问题 2：切换没有任何过渡**。主题是瞬时跳变的，缺少从用户手指点下的位置扩散开来的明暗波浪。
- **为什么不能给全站元素加常驻色彩过渡**：阶段 P（`6b4419f`）已实测定位 `.sidebar` / `.panel` / `.pulse-card` / `.topbar` 大量组件带 `backdrop-filter`；给容器或 `*` 常驻 `transition: background, color, border-color` 会与侧栏收放、滚动画帧竞争重绘，拖慢帧率。全站严格 CSP 为 `style-src 'self'`，`ui_test.go` 对**所有 `.js`（含注释）**硬断言**零 `.style`**、**零 `style="..."` 内联样式**、**零 `window.confirm`**——绝不能靠 `element.style.setProperty('--x', ...)` 传点击坐标。
- **图标改造（`app-core.js` / `app.js` / `app.css`）**：
  - 移除易混淆的 `ICONS.theme`，拆为两枚几何锐利、`15×15px` 依然一眼可辨的描边图标：
    - **`sun`**（`mist` 日间态）：中心干净日轮 `<circle cx="12" cy="12" r="4.2"/>` + 8 条均匀外放射线（外径 `7.0..9.5`，与圆心留出清晰呼吸间距，`stroke-width="1.7"`）；
    - **`moon`**（`midnight` 夜间态）：光滑弯月轮廓 `<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>` + 右上角凹口外侧 1 枚音无小四芒星点缀 `<path d="M18.5 3.5v4M16.5 5.5h4"/>`，**月面内部绝不再画斑点 / 短线**。
  - 折叠胶囊内的 `[data-action="theme-cycle"]` 改挂 `.theme-cycle-btn` 类，内部**同时叠放两枚居中层叠节点**（不靠切换时 `innerHTML` 暴力替换）：`.theme-icon--sun` 与 `.theme-icon--moon`，靠 CSS 旋转淡变交叉。
  - `applyTheme()` 把 `[data-action="theme-cycle"]` 的 `title` 更新为清晰中文指示（`当前：雾白日间（点击切到深夜）` / `当前：深夜夜间（点击切回雾白）`），保持 `aria-label="切换界面主题"` 与 `aria-pressed`。
  - 展开侧栏 `APPEARANCE` 卡的 `雾白 / 深夜` 分段按钮与下方 `立绘 / 纯净` 对称，在 `max-height: 820px` 下宽度极紧凑（字号 `8.5px`），**继续保持简洁文字分段按钮**，不强行塞图标以免窄屏折行。
- **动效改造：View Transitions API + WAAPI（零内联样式）**：
  - **传递点击源**：`onRootClick` 的所有主题切换分支都把 `actionEl` 传给 `setTheme`——折叠胶囊底部的日月钮、展开侧栏的「雾白 / 深夜」药丸、登录卡上的「雾白 / 深夜」药丸，**波纹都精准从用户手指点下的那个按钮中心扩散**。
  - **编排**：`setTheme(mode, triggerEl)` 先做 **`next === state.theme` 去重**（点已激活主题只同步存储并 `applyTheme()`，不重复播整屏闪动）；`prefers-reduced-motion: reduce` 或页面不可见时**直接同步 `applyTheme()`**，零动画零延迟。
  - **主通路**（`typeof document.startViewTransition === 'function'`）：上一次动画未结束时安全 `skipTransition()` 并清旧引用、清除残留 `dataset.themeFading`；由 `themeTransitionOrigin(triggerEl)` 读取点击源的视口中心坐标（缺省回落视口中心），算到最远四角的 `endRadius = Math.hypot(Math.max(x, innerWidth - x), Math.max(y, innerHeight - y))`；**在调用 `startViewTransition` 之前先挂 `documentElement.dataset.themeVt = '1'`**；`transition.ready` 后用 `document.documentElement.animate` 驱动 `::view-transition-new(root)` 的 `clipPath` 从 `circle(0px at x y)` 扩到 `circle(endRadius at x y)`，时长 `460ms`、缓动 `cubic-bezier(0.22, 1, 0.36, 1)`（与全站 `--ease-fluid` 一脉相承）；`transition.finished` 收尾时清理 `dataset.themeVt`，`startViewTransition` 同步抛异常时也在 `catch` 里兜底清理并同步 `applyTheme()`，确保任何极端情况下界面都不会卡在半途或禁用过渡状态。
  - **截帧冻结守卫（极其关键）**：`html[data-theme-vt="1"] *`（含 `::before` / `::after`）临时把 `transition-duration` 置为 `0s !important`。`.ambient__portrait`（`opacity 240ms, filter 240ms`）、`.nav__item`、`.icon-btn`、`.atmosphere-switch__btn` 与 `.theme-icon` 自身都带 CSS `transition`；不冻结的话 `::view-transition-new(root)` 截到的将是渐变的第 0 帧（旧色、半透明或旧图标），导致圆波扫完后又突兀二次跳色。冻结后新快照 100% 精准捕获终态色彩、立绘遮罩明暗与目标日/月图标；单帧合成层的 `clipPath` 完全不重算任何 `backdrop-filter`。
  - **降级通路**（不支持 `startViewTransition`）：挂 `documentElement.dataset.themeFading = '1'`（配 `280ms` 定时器清理，清理前先 `clearTimeout`），CSS 只对 `body`、`.ambient::after`、`.ambient__aurora`、`.ambient__portrait` 做 `200–260ms` 温和交叉过渡，**绝不**给 `.panel` / `.pulse-card` 常驻 color / background 过渡；此时 `.theme-icon--sun / --moon` 自然播放旋转缩放交叉切换。
  - **View Transition CSS**：关闭浏览器默认的 `fade-in/fade-out`，只保留我们的 `clipPath` 径向扩散——`::view-transition-old(root)` / `::view-transition-new(root)` 设 `animation: none; mix-blend-mode: normal;`，旧快照 `z-index: 1`、新快照 `z-index: 2`。
- **不变量**：全站 `.js`（含注释）零 `.style`、零内联 `style="..."`、零 `window.confirm`；阶段 P 热修（`f61f57e`）锁住的胶囊图标几何对齐与 15×15px 图标尺寸不变（阶段 Y 增加「运行日志」后为 7 枚 / `56×380`，见 §5.21）；`TestThemeAndBackgroundContract`、`TestSidebarCollapseContract`、`TestConsoleMotionContract` 的既有选择器与规则约束不被破坏；侧栏收放动效不得退化（rAF 帧间隔中位仍贴近 `16.7ms`）。
- **影响边界与验收**：只改 `internal/control/ui/assets/app-core.js`、`app.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；**不改任何 Go 后端**、不改 `internal/pluginconfig`、不改鉴权与配置写入。验收：7 个 `.js` 的 `node --check` 与 ESM 模块图 `link()`、`gofmt -l` 为空、`git diff --check` 干净、`go.mod` / `go.sum` 零漂移、`go test -race -count=1 -p 1 ./internal/control/... ./internal/app`、clean HEAD 下 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`，以及真实无头 Chromium 隔离 E2E：日月双态图标两态计算样式与 `<svg>` 内容验证、径向扩散中间帧截图与圆心匹配、`data-theme-vt` 收尾清理、快速连点 4 次的最终态与零错误、`reducedMotion: 'reduce'` 下的瞬时切换与无残留、多视口 × 双主题零溢出零失败请求零 `[style]`、胶囊收放帧率不回退。

### 5.17 阶段 U：侧栏收放窗口保持毛玻璃视觉连续

- **问题**：阶段 P 为了让胶囊侧栏收放期间的右侧卡片少做 `backdrop-filter` 逐帧重采样，在 `html[data-sidebar-morphing="1"]` 窗口内把 `.sidebar` / `.panel` / `.pulse-card` 的 `backdrop-filter` 置为 `none`，并用 `--morph-sidebar-bg` / `--morph-panel-bg` / `--morph-card-bg` 三层近不透明补偿色替换原有的「sheen 渐变 + 半透明底色」。实测静止态与窗口态的背景透出量从 `68% → 10%`（midnight `.pulse-card`）、`52% → 8%`（midnight `.panel`）、`14% → 6%`（mist `.sidebar`）断崖式下跌，表现为深夜卡片变黑、雾白卡片遮蔽加深；`.pulse-card` 本身没有 `backdrop-filter`，窗口态对它的 `backdrop-filter: none` 是空操作，因此背景替换是**纯视觉损失、零性能收益**。
- **决定（方案 A：保留毛玻璃）**：删除阶段 P 的三层 `--morph-*-bg` 变量、窗口态背景替换，以及 `.sidebar` / `.panel` / `.pulse-card` 的 `backdrop-filter: none`。收放全程继续使用各元素静止态的 `background`（sheen + 半透明底色）与 `backdrop-filter: blur(var(--blur-*)) saturate(1.06)`，不再发生底色 / 透出量跳变。`.pulse-card` 完全退出 morph 窗口规则；`.panel` 的 `transition: none` 与侧栏 `will-change` 作为阶段 P 的独立性能措施保留。
- **性能补偿**：仅在 `html[data-sidebar-morphing="1"]` 窗口内给带毛玻璃的 `.sidebar` / `.panel` / `.system-group` 加 `will-change: backdrop-filter`（侧栏同时保留 `left` / `width` / `height` / `border-radius` 的既有提示），让浏览器在收放开始前把玻璃层提升为稳定合成层，避免逐帧重新分配 / 降级；窗口结束后由 `data-sidebar-morphing` 清理，`will-change` 随之撤销，不留下常驻全属性过渡或常驻提升。禁止给 `.panel` / `.pulse-card` / `.sidebar` 增加统一的 `background` / `color` 常驻过渡。
- **`.system-group` 口径**：系统配置页的 `.system-group` 本来就带 `backdrop-filter`，此前不在 morph 窗口规则内，因此它一直保留模糊、没有变黑路径。本阶段**不把它改成近不透明补偿色**，只把它纳入同一 `will-change: backdrop-filter` 合成提示，保持其静止态视觉与系统配置页的毛玻璃面板一致；该选择不改变系统配置接口、只读白名单或脱敏语义。
- **窗口收口**：`markSidebarMorphing()` 改为保存单一 `transitionend` 处理器，`clearSidebarMorphing()` 同时移除处理器、清空 `data-sidebar-morphing` 与定时器；每次 toggle 不再累积监听器。兜底窗口不再固定 `900ms`，而是从侧栏 `getComputedStyle()` 的 `transition-duration` / `transition-delay` 取最大和加 `80ms`（展开约 `480ms`、收起约 `590ms`）；`prefers-reduced-motion: reduce` 下在下一任务立即清理，避免 `0.01ms` 过渡仍靠长定时器悬挂。
- **不变量**：静止态 `.sidebar` / `.panel` / `.pulse-card` 的计算背景、sheen、`backdrop-filter` 与阶段 T 完全一致；强制窗口态与静止态逐项相同（`.pulse-card` 两者均为 `backdrop-filter: none`）；收放期间零可辨亮度 / 透出量跳变；不新增 `display: none`、零 `.style`、零内联 `style="..."`、零 `window.confirm`、零常驻 `background` / `color` 过渡；不改后端 `/api/system`、鉴权、只读 / 脱敏语义与严格 CSP。
- **影响边界**：只改 `Otonashi/internal/control/ui/assets/app.css`、`app-core.js`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改 Go 后端接口、配置写入、插件行为、鉴权模型与静态资源清单。
- **回收条件**：若未来在目标低端设备上实测保留毛玻璃会导致收放掉出 60fps，才允许回到方案 B；届时必须保留 sheen 层、仅把 `--morph-*-bg` 的 alpha 略高于静止态，并以隔离 Chromium 的同位对比图确定数值，禁止恢复近不透明补偿色。当前机器的真实 Chromium 实测数据见验收回报。
- **实测（2026-12-09，隔离无头 Chromium）**：`1440×900` / `1280×800` / `1280×760` / `1024×700` 桌面四视口 × `mist` / `midnight` 的静止态与强制窗口态计算背景、sheen、`backdrop-filter` 逐项一致，真实收放 80 / 200 / 380ms 中途帧保留半透明与模糊；`390×844` 移动端无横向溢出。rAF 中位帧间隔 `6.1ms`（约 `164fps`），与阶段 P 同机中位 `6.1ms` 持平。5 次快速连点与 `prefers-reduced-motion: reduce` 均清空 `data-sidebar-morphing`，`transitionend` 监听器 `added=5 / removed=5 / active=0`。

### 5.18 阶段 V：插件设置弹窗的计数口径与中文标题排版

- **问题**：同一个「共享图库」弹窗里，左侧 `9 项` 与页脚 `共 9 项` 是 schema 字段总数，全局配置 tab 的 `7 项` 却是 `Object.keys({ ...defaults, ...user }).length`（实际已设字段），三个数字量纲不同却都写成「N 项」，没有任何界面说明。字段行把中文标题与 YAML key 放在同一个可压缩 flex 容器，标题列被 `state` / `control` 挤到很窄时，`overflow-wrap: anywhere` 会让「启用远程图源」这类中文标题按单字竖折；全局配置层又没有继承对象，枚举、列表、数字、密文与文本占位仍写「继承」，与 layer 语义冲突。
- **计数口径**：全局 tab 固定显示 **`已设 N / M 项`**；`M` 是当前 Plugin/Shared Schema 的字段总数，`N` 只统计 `{ ...defaults, ...user }` 中真实存在的 Schema 键（历史遗留的不透明键不计入，避免 `N > M`）。`分群覆盖` 继续显示 `N 群`，统计 `Object.keys(groups).length`；左侧子功能计数改为 `M 项`，页脚改为 `共 M 项`。三个位置都带单位或 `共` 前缀，全自定义时为 `已设 9 / 9 项`，全预设时为 `已设 0 / 9 项`。
- **标题排版**：`.field__title` 改为 `flex: 0 0 auto`、桌面 `max-width: 62%`，让标题列不再被 `field__state` / `field__control` 压缩；`.field__title strong` 使用 `white-space: nowrap` + `word-break: keep-all` + `overflow-wrap: normal`，中文标题只在完整词边界内保持单行，不再逐字断行；`.field__key` 保留 `flex: 0 1 auto`、`min-width: 0` 与 `overflow-wrap: anywhere`，长 YAML key 仍可优雅换行且不越出标题列。窄屏既有 `.field__title { flex: 1 1 100%; }` 保留，并显式补 `max-width: none`，避免桌面上限把移动端标题压回半行。
- **占位词按层分支**：新增 `layerBaseLabel()`，全局层返回「预设」、分群层返回「继承」。全局层枚举首项为 `预设 · …`，空列表为 `预设列表为空`，数字无值为 `预设（无值）`，密文为 `预设 · 已设置，留空保持`（有真实继承值时才显示），普通文本为 `预设 · …`；分群层原样保留 `继承 · …` / `继承列表为空` / `继承（无值）`。`fieldHint()` 仍只定义并导出、未被 `renderField` 调用，属于未使用导出；本轮按最小改动不删除，仅在验收回报中记录。
- **不变量**：只改控制面前端资产、UI 契约测试、本 ADR 与 README；不改 Go 后端 `/api/*`、`internal/pluginconfig`、鉴权、secret 掩码与只读语义。保持阶段 R/S 的 `已自定义` / `预设` / `继承中` / `已覆写` / `恢复默认` / `恢复继承` / `来自全局配置` / `来自默认预设` 状态文案，`👁` 仍只写不读回；全站 `.js` 零 `.style`、零内联 `style="..."`、零 `window.confirm`，`#config-overlay` 不重建入场动画，阶段 U 的面板毛玻璃不受影响。
- **验收**：真实无头 Chromium 覆盖 `mist` / `midnight` × `1440×900` / `1280×800` / `1280×760` / `1024×700`，全量 `logier.illustration` 9 字段标题单行且无越界、key 可换行、`已设 7 / 9`（7/9）、`已设 9 / 9`（全自定义）、`已设 0 / 9`（全预设）三态计数、网页字段数字/密文/枚举/列表占位与分群继承回归、列表增删、零横向溢出、`consoleErrors=[]` / `pageErrors=[]` / `failedRequests=[]` / `[style]=0`。实现、`ui_test.go` 断言与文档同步后再提交。

### 5.19 阶段 W：插件设置弹窗展示注册规则

- **问题**：插件设置弹窗只有 Schema 字段，用户在配置 `logier.help`、`yenai.assistant` 等插件时看不到它实际注册了哪些规则，必须退回插件列表页再展开一次。`GET /api/plugins` 已返回 `rules[]`（`id` / `description` / `event` / `pattern` / `permission`），`loadConfigFor` 也把完整 plugin view 存进 `state.config.plugin`，因此这是纯前端可发现性缺口，不需要新增接口。
- **方案选择**：在 `configToolbarHTML()` 之后、`renderConfigFields()` 的 `.field-grid` 之前插入默认折叠的 `pluginRulesHTML(config.plugin, false, false)`。不选第三个 tab：现有 `.layer-tabs` 的语义是「配置范围」（全局配置 / 分群覆盖），规则是另一种内容，混进 tablist 会破坏语义，且该 tab 下的保存 / 恢复默认没有意义。也不放页脚小字链接或左侧栏独立条目，避免不可发现或破坏子插件模型。`includeTech` 固定为 `false`，弹窗内只展示规则，不重复能力徽章。
- **文案口径**：沿用现有 `pluginRulesHTML` 的 **「规则 N 条」**，不改成「指令」。`rules[]` 同时包含 `message`、`notice`、`request` 等事件类型，逐行已有事件标签；若 summary 写「指令」却列通知 / 请求规则会误导。插件列表页沿用同一文案与渲染，无行为变化。每行继续以 `Description` 为主、等宽原始 `Pattern` 为副、`id · 权限` 为元信息，不对正则做「美化」或命令反推。
- **空态与折叠**：`pluginRulesHTML` 对 `null` 安全；共享配置插件（如 `logier.illustration`）返回空串；无规则且 `includeTech=false` 时也返回空串。因此 `state.config.plugin` 为 `null`、共享插件或无规则插件都不会出现空「详情」壳子。`<details>` 默认不写 `open`，打开弹窗时规则区收起，字段列表位置只下移折叠标题高度。
- **样式边界**：只给 `.config-content > details.rules` 增加弹窗局部底色、细边、内边距与 `rule-list` 分隔线，不改插件列表页的 `.rules` / `.rule-row` 既有样式。长正则继续依赖 `.rule-row__pattern` 的 `white-space: pre-wrap` + `overflow-wrap: anywhere`；窄屏把规则行收敛为单列，事件徽章左对齐，避免横向溢出。`--compact` / `--switch` 弹窗沿用同一规则区，内容超出时由 `.config-content` 自身滚动。
- **不变量**：不改任何 Go 后端、`/api/plugins` 返回结构、插件列表页规则文案、四层配置语义、鉴权与 secret 掩码；全站 `.js`（含注释）零 `.style`、零内联 `style="..."`、零 `window.confirm`；`#config-overlay` 仍原地切换，不因规则区重播入场动画。
- **影响边界与验收**：只改 `Otonashi/internal/control/ui/assets/app-modals.js`、`app.css`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`。验收覆盖 `mist` / `midnight` × `1440×900` / `1280×800` / `1280×760` / `1024×700` / `390×844`：有规则插件显示与 `/api/plugins` 一致的条数及描述 / 事件 / 原始 pattern / id+权限；共享插件、无规则插件与 `plugin: null` 不渲染；规则区默认折叠，展开后长正则不横向溢出；打开 / 切换子功能 / 切层时 `#config-overlay` 节点不重建；`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`；插件列表页无回归。

### 5.20 阶段 X：控制面「帮助」页与同源只读帮助卡片

- **问题**：控制面原来的「运行日志」入口只适合排障，不能回答「这个 Bot 有哪些指令」。群聊/私聊的 `#音无帮助` 已有完整菜单，但控制面没有可发现的只读视图；另起一套帮助数据或渲染器会与 `logier.help` 漂移，形成第二份指令事实。
- **单一事实源**：新增认证只读 `GET /api/help/card`，由 `internal/app` 注入 `logier.HelpCardRenderer`，内部直接复用 `logier.help` 的主菜单模型、`p.card` 模板与 `p.images` 成品图缓存。`mainCardData()` 从原 `handleMain` 抽出，聊天路径和帮助页走同一份 `helpFeatures` / 可用性与分页逻辑；不新增第二套目录、模板或渲染器，也不改 `/api/logs` 后端语义。
- **双格式契约**：默认 `format=image`，返回 PNG/JPEG 字节；`?format=json` 返回同一份快照的 `image` 布尔、完整文本兜底、`reason`、`cached`、`elapsed_ms`。`format` 只接受 `image` / `json`，其他值 `400 invalid_format`；未注入 provider 为 `503 help_unavailable`；provider 直接抛出 `context.DeadlineExceeded` 时为 `504 help_timeout`。`logier.RenderCard` 在本轮等待超时时会先降级为文本并正常返回，因此控制面实际得到 `200` JSON（`image=false` + `reason`），不会丢掉完整菜单；无图但文本可用时图片端点返回 `503 help_degraded`，原因只使用固定的安全文案。图片响应带 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`X-Otonashi-Help-Cached` 与 `X-Otonashi-Help-Elapsed-Ms`，且在写出前用 `http.DetectContentType` 校验 PNG/JPEG。
- **渲染复用与单飞**：`RenderCard()` 先查 `p.images` 的同一成品图键，命中即 `Cached=true`；冷路径走既有 `renderPage`，继续使用 `p.flows` 的账号级单飞与插件生命周期 context，两个并发请求只触发一次真实渲染。`helpRenderOptions()` 同时供聊天与帮助页使用，保证缓存键一致；控制器 8 秒超时只影响本次等待，不会取消其他等待者共享的渲染。渲染失败只返回文本与原因，不回复、不写消息来源、不做命令仲裁。
- **只读边界**：帮助上下文由 `controlHelpCard()` 合成，取第一个在线账号，否则第一个已配置账号；`MessageType="private"`、`GroupID=0`，只注入 `Event`、`Query`、`Render`、`Runtime.AccountID`、`Permissions.IsMaster=true`、只读 `Config` 与 `Store`。不注入 `Sender`、`Session`、`Commands`，因此帮助代码无法发消息、注册会话或参与规则仲裁；页面不展示群成员、不读取或回显账号 ID。`plugins.settings` 仍只由插件页热更新，帮助页不写任何配置。
- **前端**：侧栏顺序调整为「总览 → 插件与配置 → 帮助 → 系统配置」，移除「运行日志」入口与 `app-view-logs.js`。帮助页先用 `?format=json` 获取文本与缓存状态，再用 `<img src="/api/help/card?format=image">` 加载同一份卡片；图片 `error` 由 `addEventListener('error')` 展开 `<details>` 文本兜底，不使用内联事件、`data:` URI 或 `.style`。工具条写明「与群聊/私聊发送的 `#音无帮助` 同源，只渲染不发送」，并提供刷新按钮。
- **样式与不变量**：新增 `.help-*` 面板沿用 `--panel-sheen` / `--panel` / `--panel-shadow` / `--blur-panel` / `--text-shadow-panel`，`mist` 与 `midnight` 都由现有主题变量驱动；图片舞台、文本兜底与工具栏在桌面与 `390×844` 移动端均不横向溢出。全站 JS 继续零 `.style`、零内联 `style="..."`、零 `window.confirm`；不改 `/api/system`、鉴权、只读/脱敏语义、`/api/logs` 后端语义与严格 CSP。
- **影响边界与验收**：只改 `Otonashi/plugins/logier/help.go`、`Otonashi/internal/control/{types,api,server}.go`、`Otonashi/internal/app/{app,control}.go`、控制面 `app.js` / `app-core.js` / 新增 `app-view-help.js` / 删除 `app-view-logs.js` / `app.css` / `ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`。真实无头 Chromium 覆盖 `mist` / `midnight` × `1440×900`、`1280×800`、`1280×760`、`1024×700`、`390×844`：帮助图片成功、图片失败展开文本兜底、刷新与缓存状态、无横向溢出、`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`；同时抽检总览与插件页无退化。

### 5.21 阶段 Y：恢复「运行日志」并与「帮助」并存（胶囊几何随之扩为 `56×380`）

- **问题与越界**：`db87ca5` 把「帮助」作为「运行日志」的替代入口，删除了 `app-view-logs.js` 与全部接线（含会话失效停轮询、切页停轮询、页面隐藏停轮询、`log-follow` 的 `input` + `change` 双监听）。用户要求的是**新增**一条侧边栏，不是替换；运行日志是排障入口，帮助是指令总览，两者的职责不重叠，不能二选一。该删除视为越界，本轮恢复。
- **恢复口径**：`app-view-logs.js` 从删除前最后提交 `bb32f08` 逐字取回，不手写重写；`TestRuntimeLogsViewContract` 同样从 `bb32f08` 取回。`app.js` 恢复 13 个具名 import、`renderLogsView()` 分支、`cached = view === 'logs' ? false : ...`、`loadLogs` / `startLogsPolling`、刷新分支 `reloadLogs()`、`resetLogsState()`、6 个 `log-*` action、`log-search` / `log-follow` 的 `input` 与 `change` 双监听、三处停轮询（切走、会话失效、页面隐藏）。`app-core.js` 恢复 `stopLogsPolling, resetLogsState` import、`VIEW_META.logs`、`ICONS.logs`，并与既有 `ICONS.help` 并存；`ui.go` 的 `required` 同时保留 `app-view-logs.js` 与 `app-view-help.js`。
- **导航顺序**：固定为「总览 → 插件与配置 → 帮助 → 系统配置 → 运行日志」。日志保持原来的末位相对顺序；帮助保持在插件与系统配置之间。`TestHelpViewContract` 不再把 `data-view="logs"` / `运行日志` 视为「已退休」，改为断言 5 项顺序完整且两个视图并存。
- **胶囊几何（选 A：扩高，不做内容推导）**：折叠态仍为 `left: 10px` / `width: 56px` / `border-radius: 999px`，高度由 `336px` 调整为 `380px`。推导：折叠态每个 `.nav__item` `min-height: 40px`，4px gap；第 5 项净增 `40 + 4 = 44px`，`336 + 44 = 380`。保持原 336px 中 34px 的垂直余量不变，7 枚图标（顶部展开、5 个导航、底部主题）与两条发丝分隔线继续垂直居中。展开态与 `<=900px` 移动端不受影响。
- **极矮窗口兜底**：原 `@media (min-width: 901px) and (max-height: 380px)` 在 380px 高度下仍回落为 336px，会小于 5 项内容所需高度，因此把断点推到 `max-height: 424px`（`380 + 44`），并把回落值改为 `height: max(350px, calc(100vh - 44px))`：在 424px 视口正好回到 380px，在 380px 视口仍有 350px 可容纳 5 项，不再被裁切；低于 350px 的极端窗口属于既有能力边界，不在本轮验收范围。`TestSidebarCollapseContract` 同步断言 `height: 380px`、`max-height: 424px` 与 `max(350px, calc(100vh - 44px))`。
- **移动端不藏项**：`<= 900px` 忽略折叠态；`390px` 下 5 个带文字的横排项原本需要约 402px，`overflow-x: auto` 会把首项滚出可视区。`@media (max-width: 560px)` 改为 `display: grid` + `grid-template-columns: repeat(5, minmax(0, 1fr))` + `overflow: visible`，每项图标在上、10.5px 短标签在下，角标绝对定位到右上；390px 五列完整可见、无横向滚动、不裁字。`TestMobileNavigationShowsFiveItems` 锁定该规则，真实 Chromium 额外断言 `nav.scrollWidth <= nav.clientWidth`、5 个按钮均在 `.nav` 内、每个标签 `scrollWidth <= clientWidth`。
- **不变量**：`/api/logs` 后端、`internal/observability`、`app.css` 中既有 `.logs__*` / `.log-*` 样式一律不改；帮助页与 `GET /api/help/card` 的只读边界、缓存/单飞、401/400/503/504 分流一律不改；全站 `.js` 仍零 `.style`、零内联 `style="..."`、零 `window.confirm`、零 `eval` / `new Function`；日志轮询只在日志页可见时运行，帮助页刷新不得启动日志轮询。
- **影响边界与验收**：只改控制面 `app-view-logs.js`（恢复）、`app.js`、`app-core.js`、`app.css`（仅折叠胶囊高度与极矮窗口断点）、`ui.go`、`ui_test.go`、本 ADR 与 `docs/README-Otonashi.md` / `docs/INDEX.md`。真实无头 Chromium 覆盖 `mist` / `midnight` × `1440×900`、`1280×800`、`1280×760`、`1024×700`、`390×844`：5 项导航顺序、折叠态 7 枚图标完整可见且居中、运行日志级别/搜索/自动跟踪/暂停/刷新/清空/恢复/复制、三处停轮询、帮助页无回归、`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出；clean HEAD 下跑 `Verify-CardRenders.ps1` 与 `Verify-All.ps1 -Level Full -Parallelism 1`。

### 5.22 阶段 Z：pulse card 表面统一、雾白层次校准与 `plugin_covers` 进入设置页

- **问题**：总览四张 pulse card 只有告警态会改写整卡背景与边框，同一行出现「白卡 / 粉卡」两套表面；雾白主题的 0.80 白色面板叠在 `#f3f5fc` 浅底上，边界只剩低 alpha 阴影；`logier.help` 的 `plugin_covers` 没有声明进 `ConfigSchema`，控制面看不到、也不能编辑，只能直接改 YAML。
- **卡片统一（选 A）**：统一到基础卡表面，`.pulse-card--alert` 不再改 `border-color` 与整卡 `background`；四张卡无论 `good` / 空 / `alert` 组合，都共用 `--card-sheen` + `--card-bg` + `--line`。告警只保留 `.pulse-card__icon` 与 `.pulse-card__value` 的 `--bad` 颜色，正常态只保留图标的 `--good` 颜色。实测 28 px 红色图标加 22 px 红色数值在双主题、五视口下仍能一眼识别，因此不额外加左侧色条，避免把状态语义重新扩散到整卡。两套主题里的 `--card-alert-sheen` 一并删除，避免留下会再次被误用的死变量。方案 A 的语义是「告警色只做状态强调，不做整卡材质」。
- **雾白层次**：只调整 `mist` 变量，不改 `midnight` 的任何取值。页面底从近似纯白往冷雾蓝灰压一档，面板与卡片提高不透明度并加强边线、投影：`--bg` `#f3f5fc → #e8edf8`、`--bg-deep` `#eef2fc → #e2e8f4`、`--bg-mid` `#f6f8ff → #ecf0fa`、`--bg-violet` `#f6f1fc → #efe9f8`、`--bg-gradient` 同步为 `#edf1fb → #e8edf8 → #efe9f8`；`--panel` `0.80 → 0.86`、`--panel-solid` `0.97 → 0.98`、`--card-bg` `0.76 → 0.84`、`--sidebar-bg` `0.86 → 0.90`；`--line` `0.16 → 0.24`、`--line-strong` `0.30 → 0.38`、`--line-faint` `0.09 → 0.12`，`--panel-shadow` / `--sidebar-shadow` 的投影不透明度 `0.13/0.14 → 0.18/0.17`。保留 `--panel-sheen` 与 `backdrop-filter`，不把玻璃改成实心；不给 `.panel` / `.pulse-card` / `.sidebar` 增加常驻全属性 color/background 过渡。
- **对比度核算**：以最坏的纯黑底图（`#000000`）和实际深靛底 `#181d38` 做 alpha 合成，12 px 次级 `--dim #49537d` 在 `--panel` 上的 WCAG 对比度：旧 `0.80` 为 `4.64 / 4.94`，新 `0.86` 为 `5.39 / 5.61`；`--muted #3f486f` 新值为 `6.41 / 6.67`。卡片 `0.84` 叠在面板上更亮，`--dim` 对比度 > 7。页面底色本身对 `--dim` 为 `6.36`。均高于既有 `4.5:1` 口径，因此本次提高不透明度不会牺牲可读性。
- **`plugin_covers`（选 A，不改 SDK）**：在 `logier.help` 的 `ConfigSchema` 声明 `plugin_covers` 为 `ConfigFieldList`，每项 `pluginID=本地路径`；`helpCoverOverrides` 同时接受旧 YAML map 与新的字符串列表，map 的键值仍按原校验规则过滤，列表按第一个 `=` 拆分、忽略空键/空值/无等号项，重复键后者覆盖前者。既有 YAML map 的键值不会被保存冲掉；控制面读到旧 map 时在列表编辑器里转成 `pluginID=路径` 标签，保存时写回等价 list，不改变封面解析优先级、缓存键或回落链。列表标签保持自身宽度、在桌面横向滚动；`max-width: 640px` 时标签行与新增输入拆成两行，避免长路径被挤成竖排字。没有给 `sdk.ConfigField` 增加 map kind，因此不触发 ADR 0004 的 SDK 稳定性流程。
- **影响边界与验收**：只改 `Otonashi/internal/control/ui/assets/app.css`、`Otonashi/internal/control/ui/assets/index.html`、`Otonashi/internal/control/ui/assets/app-modals.js`、`Otonashi/plugins/logier/{schema.go,help_covers.go}`、对应单测、本 ADR、`docs/README-Otonashi.md` 与 `docs/INDEX.md`。真实无头 Chromium 覆盖 `mist` / `midnight` × `1440×900`、`1280×800`、`1280×760`、`1024×700`、`390×844`：四张卡在 `mixed` / `all-alert` / `healthy` 三种 tone 组合下整卡背景与边框逐项一致，告警仍可辨；雾白改造前后同位对比边界清楚；旧 map 在设置页显示为标签并可追加保存；`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出；总览、插件、帮助、系统配置、运行日志均无回退。

### 5.23 阶段 AA：把 `midnight` 组件表面收敛到 pulse card 一档

- **问题**：阶段 Z 只统一了四张 pulse card 之间的表面；同一深夜页面上的其它表面仍各用各的 token。底色同时存在两类叠加方式：`--stat-cell-bg` / `--rule-bg` / `--panel-soft` / `--chip-bg` / `--tag-bg` 是「白色 2%~4.5% 微透」，`--card-bg` / `--system-group-bg` / `--toolbar-bg` 是「深靛半透」，两族在深色立绘上呈现为完全不同的材质；圆角同时存在 `6/8/9/10/11/14/15/18/20px` 多档；`--system-group-bg` 的 `0.62` 比 pulse card 的 `0.32` 实近一倍。结果是同一视口里，pulse card、统计单元格、系统配置组、规则行、标签像来自不同设计系统。

- **基准与 scope**：以 `.pulse-card` 为唯一视觉基准：`--card-sheen` + `--card-bg`（`rgba(18,22,44,0.32)`）+ `1px solid var(--line)` + `15px` 圆角 + `--card-inset`。本轮只改 `midnight`；`mist` 块一个字符不动，`index.html` 的 `theme-color` 不动；`.pulse-card` 自身规则与 `--card-bg` / `--card-sheen` 不改，只把它们抽成表面 token 的引用源。

- **表面 token（仅 `html[data-theme="midnight"]`）**：
  - `--surface-bg: var(--card-bg)`、`--surface-sheen: var(--card-sheen)`、`--surface-fill: var(--surface-sheen), var(--surface-bg)`、`--surface-border: var(--line)`、`--surface-shadow: var(--card-inset)`、`--surface-radius-card: 15px`、`--surface-radius-cell: 11px`、`--surface-radius-control: 11px`。
  - 把既有别名收敛到同一填充：`--stat-cell-bg` / `--rule-bg` / `--panel-soft` / `--system-group-bg` / `--toolbar-bg` / `--chip-bg` / `--tag-bg` 全部改为 `var(--surface-fill)`。
  - **`--seg-bg` 不别名**：它还服务于 `.switch__track`，那是控件而不是表面；若整体改成 0.32 会把开关轨道做脏。`.segmented` / `.plugin-layout` / `.board-metric` 改为显式使用 `--surface-fill`，`.switch__track` 保留原 `--seg-bg`。
  - 文字 token 只做防回退微调：`--text #eef1ff → #f2f5ff`、`--text-soft #dde3ff → #e2e7ff`、`--muted #c4cbe8 → #c8cfea`、`--dim #9aa4cf → #9da7d1`。原因见下条：换成 0.32 深靛后，浅色文字在最坏底上的对比度会略低于原 `0.62` 组，仅靠表面 token 无法满足「不得低于现状」。

- **`.panel` 选 A**：保留容器身份与 `--panel` `0.48`、`--panel-sheen`、`backdrop-filter: blur(var(--blur-panel))` 不变；只把圆角从 `20px` 对齐到 `15px`，边框本来已是 `--line`。不选 B：0.48→0.32 会让帮助页、日志流、主机卡等大容器整体变透，且没有必要——大容器与卡片本来就允许一档不透明度差，统一的是叠加方式、边框强度与圆角语言，不是把层级压平。移动端 `@media` 里的 `.panel` `18px` 也被同一条 midnight 作用域规则覆盖为 `15px`。

- **完整表面承载者清单**（选择器 / 改后底色 / 改后边框 / 改后圆角 / 处置）：

  | 选择器 | 底色 | 边框 | 圆角 | 处置 |
  | --- | --- | --- | --- | --- |
  | `.pulse-card` | `--card-sheen` + `--card-bg` | `--line` | `15px` | **基准，不改** |
  | `.panel` | `--panel-sheen` + `--panel`（0.48） | `--line` | `15px` | 选 A，只改圆角 |
  | `.plugin-card`（含 `--shared`） | `--surface-fill` | `--line` | `15px` | 纳入；`.is-off` 保留 `--card-off-*`，只统一圆角 |
  | `.system-group` | `--surface-fill` | `--line` | `15px` | 纳入；保留 `backdrop-filter` 与顶部高光 `::before`，补 `--surface-shadow` |
  | `.help-fallback` | `--surface-fill` | `--line` | `15px` | 纳入；保留 `backdrop-filter` |
  | `.stat-cell` / `.account-pill` | `--surface-fill` | `--line` | `11px` | 纳入 |
  | `.host-cell` | `--surface-fill` | `--line` | `11px` | 纳入 |
  | `.host-rows__row` | `--surface-fill` | `--line` | `11px` | 纳入 |
  | `.rule-row` | `--surface-fill` | `--line` | `11px` | 纳入 |
  | `.field` | `--surface-fill` | `--line` | `11px` | 纳入 |
  | `.config-content > details.rules` | `--surface-fill` | `--line` | `11px` | 纳入；内部 `.rule-row` 改透明，由容器提供唯一表面，避免双层 0.32 叠黑 |
  | `.sidebar__ambience` | `--surface-fill` | `--line` | `11px` | 纳入 |
  | `.segmented` / `.plugin-layout` / `.board-metric` | `--surface-fill` | `--line` | `11px` | 纳入；内部按钮仍是控件，不改 |
  | `.layer-tab`（非 active） | `--surface-fill` | `--line` | `11px` | 纳入；`.is-active` 保留 `--accent-soft` / `--accent-line` |
  | `.logs__follow` | `--surface-fill` | `--line` | `999px` | 纳入 |
  | `.tag:not(.tag--masked)` | `--surface-fill` | `--line` | `999px` | 纳入；脱敏标签保留紫色语义 |
  | `.chip:not(.chip--accent):not(.chip--good)` | `--surface-fill` | `--line` | `999px` | 纳入；语义色 chip 保留 |
  | `.plugin-suite__tag:not(.plugin-suite__tag--more)` | `--surface-fill` | `--line` | `999px` | 纳入；`+N` 保留 accent |
  | `.plugin-status:not(.plugin-status--on/off/shared)` | `--surface-fill` | `--line` | `999px` | 纳入；运行态颜色保留 |
  | `.config-status:not(.config-status--on/off/shared)` | `--surface-fill` | `--line` | `999px` | 纳入；运行态颜色保留 |
  | `.badge--suite` | `--surface-fill` | `--line` | `999px` | 纳入 |
  | `.log-attr` | `--surface-fill` | `--line` | `999px` | 纳入 |
  | `.pill`（中性） | `--surface-fill`（经 `--chip-bg`） | `--line` | `999px` | 纳入；`good/warn/bad` 变体保留语义底色 |

- **有意排除**：
  - `.system-entry` 只有 `border-top: var(--line-faint)`，是分隔线而非表面；给它 0.32 底色会把系统配置列表变成密集色块，保留发丝线。
  - `.log-row` 同样只有 `border-bottom`，`--warn` / `--error` 行已有语义底色；保留列表分隔语义，不叠 0.32。
  - `.login-card`（登录整卡需要更高不透明度）、`.sidebar`（阶段 U 容器）、`.config-sheet` / `.toast` / `.overlay`（模态与浮层）、`.pulse-card`（基准）不纳入。
  - `.btn` / `.icon-btn` / `.board-tool` / `.switch__track` / `.input` 是控件而非表面，保留原控件 token。
  - 状态语义色一律保留：`--bad-soft` / `--warn-soft` / `--good-soft` / `--accent-soft`、`.tag--masked`、`.badge--restart/hot/shared/secret`、`.plugin-status--on/off/shared`、`.config-status--on/off/shared`、`.log-row--warn/error`、共享容器 `.plugin-suite-row--shared` 的 accent 边。
  - `.pulse-card__icon` 的 `9px` 是图标底座，不是表面语言的一档，保留。

- **对比度核算**（alpha 合成，不计 sheen；`--dim` 为 12px 次级文字，`--muted` 为 11px 辅助文字；格式为旧→新）：
  - 深靛底 `#181d38`：`.panel` `dim 6.75→6.98` / `muted 10.27→10.67`；`.stat-cell` / `.account-pill` `6.41→7.17` / `9.74→10.95`；`.host-cell` / `.host-rows__row` `5.97→7.17` / `9.08→10.95`；`.sidebar__ambience` `6.20→7.33` / `9.42→11.19`；`.system-group` / `.plugin-card` / `.help-fallback` 直铺 `7.09→7.17` / `10.79→10.95`；`.rule-row` 叠面板 `6.32→7.17` / `9.61→10.95`；`.rule-row` / `.field` 叠 sheet `6.93→7.58` / `10.53→11.58`；`.tag` 叠 sheet `6.66→7.58` / `10.13→11.58`；`.segmented` 类叠面板 `7.07→7.17` / `10.76→10.95`；`.chip` / `.pill` / `.log-attr` 等小标签与其所在容器的复合值同档，最低 `6.41→7.17`。
  - 纯黑底 `#000000`：`.panel` `7.85→8.13` / `11.94→12.41`；`.stat-cell` / `.account-pill` `7.57→7.96` / `11.51→12.15`；`.host-cell` / `.host-rows__row` `7.16→7.96` / `10.89→12.15`；`.sidebar__ambience` `7.36→8.08` / `11.19→12.34`；`.system-group` / `.plugin-card` / `.help-fallback` `7.87→8.50` / `11.96→12.99`；`.rule-row` 叠面板 `7.49→7.96` / `11.39→12.15`；`.rule-row` / `.field` 叠 sheet `7.02→7.64` / `10.67→11.67`；`.tag` 叠 sheet `6.76→7.64` / `10.27→11.67`；`.segmented` 类叠面板 `7.88→7.96` / `11.98→12.15`。
  - 结论：所有纳入表面在两种最坏底上的 `--dim` / `--muted` 均 **不低于改造前**，且远高于 4.5:1；文字 token 的 2%~3% 提亮是为此服务的，不是重新调色。未计 sheen 与既有 ADR 口径一致，真实浏览器截图作为最终目视校验。

- **不变量**：`mist` 零改动（新 token 与覆盖规则全部包在 `html[data-theme="midnight"]`）；`.pulse-card` 表面零改动；阶段 U 侧栏收放窗口、V 设置计数、W 配置规则区、X 帮助页、Y 日志、Z 卡片统一行为均不改；控制面全部 `.js` 仍零 `.style`、零内联 `style="..."`、零 `window.confirm`、零 `eval` / `new Function`；不给带 `backdrop-filter` 的 `.panel` / `.pulse-card` / `.sidebar` 加常驻全属性 color/background 过渡。

- **影响边界与验收**：只改 `Otonashi/internal/control/ui/assets/app.css`、`Otonashi/internal/control/ui/ui_test.go`、本 ADR、`docs/README-Otonashi.md` 与 `docs/INDEX.md`。真实无头 Chromium 覆盖 `midnight` × `1440×900`、`1280×800`、`1280×760`、`1024×700`、`390×844` × 总览/插件与配置/系统配置/运行日志/帮助五页，做改造前后同位截图与逐组件裁剪对比；pulse card 四卡计算样式与阶段 Z 完全一致；`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出；clean HEAD 下跑 54 卡与 `Verify-All.ps1 -Level Full -Parallelism 1`。

### 5.24 阶段 AB：静态资产改为每次重新验证

- **问题**：`GET /assets/{name}` 使用 `Cache-Control: public, max-age=3600`。浏览器在 1 小时新鲜期内直接复用本地副本，不会发出条件请求，因此 `ETag` / `If-None-Match` 只有缓存过期后才生效。控制面资产编译进二进制，重启后 URL 不变，表现为「已经重编重启，页面仍是旧样式」，最多持续 1 小时；`index.html` 的 `no-cache` 只能保证页面骨架更新，无法让浏览器重新询问 CSS/JS。
- **决定**：`assetCacheControl` 改为 `no-cache`。浏览器可以保存副本，但每次使用前必须向源站重新验证；资产未变化时服务端返回 `304` 空体并保留 ETag，变化时返回 `200` 新内容。`indexCacheControl` 继续 `no-cache`，`/api/*`、认证接口、`/api/help/card` 与 `/api/background` 继续 `no-store`。
- **选择理由**：控制面只监听回环，资产总量约 160 KiB，`304` 只返回响应头；本机每次重新验证的成本远低于「更新不可见」的排障成本。`no-cache` 不是 `no-store`：前者保留缓存与 304，后者会每次重下整份，失去 ETag 的意义。强 ETag 仍由嵌入字节生成，未变更时条件命中稳定。
- **否决方案**：
  - 版本化 URL `/assets/app.css?v=<etag>`：能同时获得长缓存与即时更新，但 `handleIndex` 当前直接返回嵌入的 `ui.Index()` 字节，要注入版本就得在服务端改写 HTML 或引入构建清单，改动面远大于收益；本机回环场景下每次验证的成本几乎为零。
  - `must-revalidate` 配非零 `max-age`：无效。响应在新鲜期内不算 stale，`must-revalidate` 根本不会触发，非零 `max-age` 仍是浏览器不问源站的原因。
  - `no-store`：会让每次刷新重下完整 CSS/JS，失去 304 与缓存复用，故不选。
- **验收**：契约单测精确断言资产 `Cache-Control` 为 `no-cache`；带当前 ETag 的条件请求仍为 `304`、body 为空且保留 ETag；带旧 ETag 的请求返回 `200` 新内容。真实浏览器先正常加载并缓存资产，替换资产并重启后用普通刷新拿到新 CSS/JS；资产未变更时刷新为 `304`；`/` 与 `/api/*` 缓存策略不变，静态资产继续免鉴权。
- **边界**：只改 `Otonashi/internal/control/static.go`、`static_test.go`、本 ADR 与 `docs/README-Otonashi.md`；不改任何前端资产、Go 接口、鉴权、CSP、插件或既有 `no-store` / `no-cache` 语义。

### 5.25 阶段 AC：雾白 scrim 与 `--bg` 家族同步（只改 `mist`）

- **问题**：阶段 Z（`de03493`）把 `mist` 的 `--bg` 家族从旧近纯白压暗为 `#e8edf8` / `#e2e8f4` / `#ecf0fa` / `#efe9f8`，但盖在氛围层最上方的三个 scrim 仍在用阶段 Z 之前的字面量：`rgba(243,245,252,…)`（旧 `--bg #f3f5fc`）、`rgba(246,248,255,…)`（旧 `--bg-mid #f6f8ff`）与 `rgba(246,241,252,…)`（旧 `--bg-violet #f6f1fc`）。`--scrim-app` 左端 0.84 的旧色把已经压暗的页面底重新合成回近纯白，白色卡片与页面底边界再次变弱；登录页与横图同样受影响。根因不是 alpha 单独过大，而是 scrim 的**颜色**没有随 `--bg` 家族迁移。

- **方案选择（B：RGB 三元组 token）**：不采用 `color-mix(in srgb, var(--bg) 84%, transparent)`。控制面虽只跑本机现代浏览器，但 `color-mix` 的透明百分比语义容易在后续调 alpha 时被误读，且难以用简单单测锁定「token 与 `--bg` 完全同色」。改为新增三个与 `--bg` 家族一一对应的 RGB 三元组（仅 `mist` 块）：

  ```css
  --scrim-rgb-bg: 232, 237, 248;      /* = --bg #e8edf8 */
  --scrim-rgb-mid: 236, 240, 250;     /* = --bg-mid #ecf0fa */
  --scrim-rgb-violet: 239, 233, 248;  /* = --bg-violet #efe9f8 */
  ```

  三个 scrim 内统一改写为 `rgba(var(--scrim-rgb-*), alpha)`。`midnight` 的 `--scrim-*` 定义保持原样，不新增 token、不改任何变量。单测解析 `--bg` / `--bg-mid` / `--bg-violet` 十六进制并换算为 `r, g, b`，与三个三元组逐项比对；以后改 `--bg` 而漏改 scrim 会直接红灯。

- **三个 scrim 改前 → 改后**（只列颜色；alpha 见下一条）：

  | token | 改前颜色 | 改后颜色 |
  | --- | --- | --- |
  | `--scrim-login` 水平 0% / 44% / 100% | `243,245,252` / `243,245,252` / `246,241,252` | `var(--scrim-rgb-bg)` / `var(--scrim-rgb-bg)` / `var(--scrim-rgb-violet)` |
  | `--scrim-login` 垂直 0% / 100% | `243,245,252` / `243,245,252` | `var(--scrim-rgb-bg)` / `var(--scrim-rgb-bg)` |
  | `--scrim-app` 水平 0% / 24% / 48% / 72% / 100% | `243,245,252` / `243,245,252` / `243,245,252` / `246,241,252` / `246,241,252` | `bg` / `bg` / `mid` / `violet` / `violet` |
  | `--scrim-app` 垂直 0% / 20% / 54% / 100% | `243,245,252` / `246,248,255` / `246,248,255` / `243,245,252` | `bg` / `mid` / `mid` / `bg` |
  | `--scrim-landscape` 水平 0% / 26% / 56% / 100% | `243,245,252` / `243,245,252` / `246,241,252` / `246,241,252` | `bg` / `bg` / `violet` / `violet` |
  | `--scrim-landscape` 垂直 0% / 46% / 100% | `243,245,252` / `246,248,255` / `243,245,252` | `bg` / `mid` / `bg` |

- **alpha 调整与理由**：只把最需要透出立绘的应用竖图/横图左端各降 `0.02`（`0.84 → 0.82`），中段与右端小幅下调；登录页左端 `0.88 → 0.86`、44% `0.70 → 0.68`、100% `0.52 → 0.50`，垂直 `0.52 → 0.50`、`0.82` 保持。应用竖图最终取值为水平 `0.82 / 0.56 / 0.34 / 0.22 / 0.16`、垂直 `0.44 / 0.16 / 0.07 / 0.19`；横图为水平 `0.82 / 0.56 / 0.34 / 0.26`、垂直 `0.38 / 0.13 / 0.23`。左端不再大砍：按阶段 Z 同口径，`--dim #49537d` 在纯黑底图上的左下合成对比度从旧 `4.73:1` 降到 `4.56:1`，只留 `0.06` 余量；若继续降到 `0.80` 会跌到约 `4.36:1`，低于 4.5 口径。右端与中段降低 alpha 的位置没有直接落在背景上的 12px 正文（都被面板/卡片或玻璃控件承接），主要用于让立绘重新可辨。

- **对比度核算（WCAG，未计 sheen；纯黑底图是最坏情况）**：
  - 直接落在背景上的文字区：应用页左端 `--dim` 顶部 `5.07:1`、底部 `4.56:1`，`--muted` 顶部 `6.04:1`、底部 `5.42:1`；登录页左端（标题/说明区）`--dim` 顶部 `5.45:1`、底部 `6.02:1`，`--muted` 顶部 `6.48:1`、底部 `7.16:1`；横图左端 `--dim` 顶部 `4.95:1`、底部 `4.64:1`，`--muted` 顶部 `5.89:1`、底部 `5.52:1`。12px 次级文字均 ≥4.5:1。
  - 卡片内文字：`--panel` / `--card-bg` / `--sidebar-bg` / `--line*` / 投影 alpha 全部不动；卡片内的 `--dim` 仍由阶段 Z 的 `5.39:1`（纯黑）与 `5.61:1`（实际深靛）口径承接，本轮不重新调卡片。
  - 实际底色合成（1440×900 同位取色）：应用页左侧空白从改造前 `#E2E5F1` 变为 `#DBE1EF`，登录页右侧从 `#F3F4FC` 变为 `#E8EDF8`；白色卡片保持 `#FEFEFF`。应用页「背景 `#DBE1EF` vs 卡片 `#FEFEFF`」与登录页「背景 `#E8EDF8` vs 卡片 `#FEFEFF`」的明度分离都比改造前更清楚，立绘区从近纯白恢复为可辨认的冷雾蓝紫。实测 `--dim`：应用页背景 `5.69:1`、Hero 上沿 `6.08:1`、登录页背景 `6.35:1`、卡片内 `7.40:1`；`--muted` 分别为 `6.77 / 7.24 / 7.56 / 8.80:1`。真实截图取色与逐视口目视结果作为最终证据。

- **防漂移**：`ui_test.go` 新增 `TestMistScrimUsesBackgroundFamily`：读取 `:root, html[data-theme="mist"]` 块，解析三个 `--scrim-rgb-*` 与 `--bg*`，逐项断言 RGB 相等；同时断言 `--scrim-login` / `--scrim-app` / `--scrim-landscape` 只引用三元组 token，不含旧 `243, 245, 252` / `246, 248, 255` / `246, 241, 252` 字面量。`midnight` 块的 `--scrim-*` 不参与该测试。

- **不变量**：只改 `mist` 变量块；`midnight` 块零改动；`--bg` 本身、`index.html` 的 `theme-color`、`--panel` / `--panel-solid` / `--card-bg` / `--sidebar-bg` / `--line*` / `--panel-shadow` / `--sidebar-shadow`、立绘 `control-bg.webp`、`--portrait-opacity` / `--portrait-filter` 均不变；控制面全部 `.js` 仍零 `.style`、零内联 `style="..."`、零 `window.confirm`、零 `eval` / `new Function`；不给带 `backdrop-filter` 的组件加常驻全属性 color/background 过渡。

- **影响边界与验收**：只改 `Otonashi/internal/control/ui/assets/app.css`、`Otonashi/internal/control/ui/ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`。真实无头 Chromium 在 `mist` × `1440×900`、`1280×800`、`1280×760`、`1024×700`、`390×844` 下覆盖「应用竖图 / 应用横图 / 纯净氛围 / 登录页」四种场景，对比改造前后同位截图并逐张目视；`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出；`midnight` 不截图、不改动，仅由 `git diff` 证明块内零变化。

### 5.26 阶段 AD：雾白玻璃回落与档位收敛（只改 `mist`）

- **问题**：阶段 Z 为了在浅色背景上撑起卡片，把 `mist` 的 `--panel 0.80→0.86`、`--card-bg 0.76→0.84`、`--sidebar-bg 0.86→0.90`。阶段 AC 已把 scrim 与 `--bg` 家族对齐、页面底真正压暗，但玻璃仍按阶段 Z 的高不透明度运行：插件卡片实际合成近白（`0.84` 叠在 `0.86` 面板上约 `0.974`），立绘几乎透不出来；同时面板 `0.86`、卡片 `0.84`、单元格/行 `0.58`、标签 `0.62~0.66` 的原始 alpha 跨度仍有三档，"各透各的"。

- **方案：按"感知合成值"分三档，而不是按原始 alpha 分档**。卡片、单元格、行、标签都嵌在面板或卡片内，CSS alpha 会继续叠加。若直接给它们和面板相同的原始 alpha，合成后会明显比面板更白。因此本轮把**容器**设为 `0.80`，把嵌套表面按"叠在容器上之后的合成值"收敛到 `0.85~0.88`，标签再叠一层到 `0.90~0.91`；模态继续 `0.97~0.98`。这样同一页面上看到的是连续的三档，而不是原始值上的三档。

- **改动 token（仅 `mist`）**：

  | token | 改前 | 改后 | 感知位置 |
  | --- | --- | --- | --- |
  | `--panel` | `0.86` | `0.80` | 容器；纯黑/深靛上 `dim` `4.64 / 4.94` |
  | `--sidebar-bg` | `0.90` | `0.80` | 容器；与面板同档 |
  | `--system-group-bg` | `0.78` | `0.80` | 直接铺在页面上的容器；原 `0.78` 的 `dim` 仅 `4.41`（纯黑），本轮顺手抬到合规 |
  | `--card-bg` | `0.84` | `0.30` | 叠在面板 `0.80` 上，合成 `0.86` |
  | `--card-off-bg` | `0.60` | `0.24` | 叠面板后合成 `0.848` |
  | `--card-shared-bg` | `0.70` | `0.26` | 叠面板后合成 `0.852`，保留青绿语义 |
  | `--stat-cell-bg` | `0.58` | `0.34` | 叠面板后合成 `0.868` |
  | `--rule-bg` | `0.58` | `0.34` | 叠面板后合成 `0.868` |
  | `--toolbar-bg` | `0.72` | `0.40` | 叠面板后合成 `0.88` |
  | `--input-bg` | `0.72` | `0.40` | 叠面板后合成 `0.88` |
  | `--input-focus-bg` | `0.90` | `0.72` | 聚焦态单独保留更实一档，合成 `0.944` |
  | `--button-bg` | `0.62` | `0.34` | 叠面板后合成 `0.868` |
  | `--button-hover-bg` | `0.82` | `0.58` | 悬停态合成 `0.916` |
  | `--chip-bg` | `0.62` | `0.34` | 叠卡片/面板后合成约 `0.908` |
  | `--tag-bg` | `0.66` | `0.34` | 同上 |
  | `--topbar-pill-bg` | `0.74` | `0.72` | 叠 scrim；只轻降，保证 10.5px 胶囊文字不跌 |
  | `--topbar-icon-bg` | `0.70` | `0.68` | 无文字，跟随顶栏 |
  | `--login-card-bg` | `0.64` | `0.52` | 登录 scrim 更实，可单独更透 |

  未动：`--panel-soft 0.38`、`--seg-bg 0.58`、`--seg-active-bg 0.90`、`--rule-pattern-bg 0.88`、`--sheet-foot-bg 0.56`、`--hero-side-bg 0.26`；`--panel-solid 0.98`、`--sheet-bg 0.97`、`--toast-bg 0.97` 保持高不透明度，弹窗/Toast 仍能压住背景。

- **对比度核算**（阶段 Z 同口径：白色玻璃 alpha 合成到纯黑 `#000000` 与深靛 `#181d38`，不计 sheen；`--dim #49537d` 为 12px 次级，`--muted #3f486f` 为更深的辅助色）：

  | 表面 | 合成 alpha（黑/靛） | `--dim` | `--muted` |
  | --- | --- | --- | --- |
  | `--panel` / `--sidebar-bg` / `--system-group-bg` | `0.80` | `4.64 / 4.94` | `5.52 / 5.87` |
  | `--card-bg`（阶段 AE 实测：直接铺页面） | `0.30` + `backdrop-filter blur(16px)` | 实测最低 `4.82` | 实测最低 `5.51` |
  | `--card-off-bg` 叠面板 | `0.848` | `5.23 / 5.49` | `6.22 / 6.53` |
  | `--card-shared-bg` 叠面板 | `0.852` | `5.28 / 5.55` | `6.28 / 6.60` |
  | `--stat-cell-bg` / `--rule-bg` / `--button-bg` 叠面板 | `0.868` | `5.49 / 5.72` | `6.53 / 6.80` |
  | `--toolbar-bg` / `--input-bg` 叠面板 | `0.88` | `5.65 / 5.86` | `6.72 / 6.98` |
  | `--input-focus-bg` 叠面板 | `0.944` | `6.60 / 6.67` | `7.85 / 7.93` |
  | `--chip-bg` / `--tag-bg` 叠卡片/面板 | 约 `0.908` | `6.03 / 6.21` | `7.17 / 7.39` |
  | `--button-hover-bg` 叠面板 | `0.916` | `6.20 / 6.32` | `7.37 / 7.52` |
  | `--topbar-pill-bg` 叠最坏 scrim 右下 | `0.72` 叠 `0.32` scrim | `4.69 / 4.94` | `5.58 / 5.88` |
  | `--login-card-bg` 叠登录最浅角 | `0.52` 叠 `0.75` scrim | `5.31 / 5.48` | `6.32 / 6.52` |

  面板/单元格/标签的 12px 次级文字均 ≥4.5:1；最低值是直接铺在页面上的容器 `4.64`，其次是顶栏胶囊 `4.69`。`--topbar-pill-bg` 的 10.5px 文字不是 12px 口径，但仍保留 `0.72` 而不是更低，避免最坏 scrim 上跌到 4.5 以下。卡片上的实际次级文字是 8.5~10.5px，比 12px 更严格；阶段 AE 按真实渲染实测最低 `4.82`，见 §5.27。

- **被放弃的目标**：
  - 容器 `--panel` / `--sidebar-bg` / `--system-group-bg` **没有**降到 `0.72~0.78`。原 `--dim #49537d` 在 `0.78` 纯黑上仅 `4.41`，`0.74` 为 `3.97`，`0.72` 为 `3.76`；低于 4.5。按"达不到就保留原值"的口径，容器停在 `0.80`（`4.64` / `4.94`），只比阶段 Z 的 `0.86` 低 6 个百分点。视觉上的"更透"主要由卡片/单元格/标签从 `0.94~0.99` 合成值降到 `0.85~0.91` 完成，而不是继续压容器。
  - `--card-bg` 原始 `0.30` 的旧结论是错的：阶段 AD 误以为总览 `.pulse-card` 与插件 `.plugin-card` 仍嵌在 `.80` 面板内，按“叠面板合成 `.86`”算出了 `5.38 / 5.61`。实际这两类卡片是 `.panel` 的兄弟节点或独立 grid 子节点，直接铺页面背景；真实 Chromium 基线在 `mist` × 五视口 × 三场景 × 五页里 390 条卡片次级文字测量有 **16 条低于 4.5**，最低 **3.75**。阶段 AE 保留 `0.30`，只给两类卡片补 `backdrop-filter`，实测 **390/390 ≥4.5**、最低 **4.82**；详见 §5.27。若未来把卡片移出当前直接铺页面的结构，必须重新按新背景实测。
  - `--login-card-bg` 从 `0.64` 降到 `0.52` 后，登录卡在登录 scrim 最浅角仍为 `5.31`；没有再往 `0.44` 降，因为那会把登录卡上的 12px 说明压到 4.5 附近。

- **统一性证据**：改前感知合成值从侧栏 `0.90`、面板 `0.86`、卡片 `0.974`、单元格/行 `0.941`、标签 `0.99`，跨度约 `0.09`；改后为容器 `0.80`、卡片/单元格/行 `0.848~0.88`、标签/悬停 `0.908~0.916`，跨度约 `0.116` 但集中在 `0.80~0.91` 的连续三段，且卡片与单元格只差 `0.012~0.02`，不再出现"面板透、卡片实"的断层。`.system-group` 在 `0239bd4` 已有 `backdrop-filter: blur(var(--blur-panel)) saturate(1.06)`、`--panel-sheen` 与 `--panel-shadow`；本轮只把它的 alpha 从 `0.78` 对齐到 `0.80`，未新增/删除模糊。

- **不变量**：只改 `mist` 变量块；`midnight` 块零改动（单测锁定 `--panel` / `--sidebar-bg` / `--card-bg` / `--system-group-bg` / `--topbar-pill-bg` 原值；`--login-card-bg` 在阶段 AH 已退场，登录卡改由 §5.29 的 `--card-bg` / `--card-sheen` / `--blur-panel` 断言锁定）。scrim 三元组与三个 scrim、`--bg*`、`index.html` 的 `theme-color`、阶段 Z 的 `--line*` / `--panel-shadow` / `--sidebar-shadow`、`--portrait-opacity` / `--portrait-filter` / 立绘文件全部不变。全部 `.js` 零 `.style`、零内联 `style="..."`、零 `window.confirm`、零 `eval` / `new Function`；不给带 `backdrop-filter` 的 `.panel` / `.pulse-card` / `.sidebar` 加常驻全属性 color/background 过渡。

- **影响边界与验收**：只改 `Otonashi/internal/control/ui/assets/app.css`、`Otonashi/internal/control/ui/ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`。真实无头 Chromium 在 `mist` × `1440×900`、`1280×800`、`1280×760`、`1024×700`、`390×844` 下覆盖「应用竖图 / 应用横图 / 纯净氛围」× 总览/插件与配置/系统配置/运行日志/帮助五页 + 登录页，共 80 个 case；`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出。改造前后同位截图中，插件卡片与统计单元格已能明显透出立绘/花束，面板与卡片边界仍由 `--line` 与 sheen 保留；系统配置组仍可读，未有 1 项大白空洞。

### 5.27 阶段 AE：卡片直铺页面的真实对比度修正（只改 `mist`）

- **问题与错误前提**：阶段 AD 把 `--card-bg` 从 `0.84` 降到 `0.30`，并用“卡片叠在 `.80` 面板上、合成 `.86`”得出 `--dim 5.38 / 5.61`。这个前提与 DOM 不符：总览四张 `.pulse-card` 在 `.panel.hero` 结束后由 `.pulse-grid` 直接渲染，插件页 `.plugin-card` 在 `.panel.plugin-directory` 结束后由 `.plugin-list` 直接渲染；`.pulse-grid` / `.plugin-list` 都没有底色或 `backdrop-filter`。两类卡片自身也没有 `backdrop-filter`，所以 `0.30` 白卡是**直接叠页面背景与清晰立绘**，不是叠 `.80` 面板。阶段 AD 的 `5.38 / 5.61` 不适用于实际渲染。

- **实测方法**：真实无头 Chromium（`chromium-1243`）加载隔离静态服务，覆盖 `mist` × 五视口（`1440×900` / `1280×800` / `1280×760` / `1024×700` / `390×844`）× 三场景（`art-portrait` / `art-landscape` / `clean`）× 五页（总览 / 插件 / 帮助 / 系统 / 日志）。对每张 `.pulse-card` / `.plugin-card` 取实际渲染截图，再隐藏卡片文字后按每条次级文字的 `Range.getClientRects()` 区域逐像素采样，计算该区域**最暗像素**相对文字实际颜色的 WCAG 对比度；`backdrop-filter` 的效果包含在截图内。共 `195` 张卡片、`390` 条次级文字测量，包含最右列与深色立绘。卡片实际字号为 `8.5~10.5px`，比任务书的 12px 口径更严格。

- **基线实测（只保留最差样本，完整表在验收目录）**：

  | 场景 / 卡片 | 文字 | 实测最暗背景 | `--dim` 对比度 | 结果 |
  | --- | --- | --- | --- | --- |
  | `1280×760` art-portrait / 插件 card 2 | `立即生效` | `#b5b7c7` | `3.75` | 失败 |
  | `1280×760` art-portrait / 总览 pulse card 3 | `失败 0 · 拒绝 1 · 冷却 2` | `#b7bbc2` | `3.87` | 失败 |
  | `1024×700` art-portrait / 总览 pulse card 1 | `队列 0 · 已丢弃 0` | `#b6bad3` | `3.89` | 失败 |
  | `1440×900` art-portrait / 插件 card 7（最右列） | `立即生效` | `#b7bcd8` | `3.98` | 失败 |
  | `1280×800` art-portrait / 插件 card 2 | `立即生效` | `#bdbfc9` | `4.07` | 失败 |
  | `1280×760` art-portrait / 插件 card 5 | `stats` | `#c4c6d5` | `4.40` | 失败 |
  | `1440×900` art-portrait / 插件 card 7（最右列） | `临时停用` | `#b7b5d2` | `4.46` | 失败 |

  基线合计 **16 条失败 / 390 条**，最低 `3.75`；失败全部出现在 `art-portrait`，且包含最右列卡片。

- **方案选择**：
  - **A（采用）**：只给 `mist` 的 `.pulse-card` / `.plugin-card` 补 `backdrop-filter: blur(var(--blur-panel)) saturate(1.06)`，保持 `--card-bg 0.30`、`--card-off-bg 0.24`、`--card-shared-bg 0.26` 不变。模糊把立绘的高频明暗差抹平，最暗采样点从 `#b5b7c7` 抬到 `#cacfe5` 等更均匀的表面；实测 **390/390 ≥4.5**，`--dim` 最低 **4.82**、`--muted` 最低 **5.51**。视觉上仍是 `.30` 的透卡，改动最小。
  - **B（未采用）**：把 `--card-bg` 直接抬到 `0.40` 的 quick 对照在 `1440×900` 插件页仍有 `4.40` 的失败；要靠 alpha 达到 4.5 会回到接近阶段 Z 的实心感，和“更透”目标冲突。
  - **C（未采用）**：把 `.pulse-grid` / `.plugin-list` 包进 `.panel` 会让阶段 AD 的模型成立，但会新增整层大玻璃容器，改变布局与观感，超出用户要求。

- **修正后实测（与基线同 case 对照）**：

  | 场景 / 卡片 | 文字 | 修正后最暗背景 | `--dim` 对比度 |
  | --- | --- | --- | --- |
  | `1280×760` art-portrait / 插件 card 2 | `立即生效` | `#cbcfe5` | `4.83` |
  | `1280×760` art-portrait / 总览 pulse card 3 | `失败 0 · 拒绝 1 · 冷却 2` | `#d9dceb` | `5.46` |
  | `1024×700` art-portrait / 总览 pulse card 1 | `队列 0 · 已丢弃 0` | `#cccfe5` | `4.84` |
  | `1440×900` art-portrait / 插件 card 7（最右列） | `立即生效` | `#d5d8eb` | `5.27` |
  | `1280×800` art-portrait / 插件 card 2 | `立即生效` | `#d0d3e7` | `5.02` |
  | `1280×760` art-portrait / 插件 card 5 | `stats` | `#cacfe5` | `4.82` |
  | `1440×900` art-portrait / 插件 card 7（最右列） | `临时停用` | `#c5cbe4` | `5.51` |

  全量 `390` 条测量 `0` 失败；`--dim` 最低 `4.82`，`--muted` 最低 `5.51`。

- **帧率实测**：同机无头 Chromium（`--disable-gpu`，与验收矩阵同口径），`1440×900` 与 `1280×760` 各跑 3 轮，滚动 120 帧/轮、切页 5 次/轮。`scrollPlugins` 中位 `16.7 / 16.7ms`，p95 `16.7→16.8ms`（1440）与 `16.7 / 16.7ms`（1280）；`switchAll` p95 `33.4→33.4ms`（1440）与 `33.3→33.3ms`（1280）；`scrollOverview` 中位 `33.3 / 33.3ms`（1440）与 `16.7 / 16.7ms`（1280）。没有出现持续性帧率回退；单帧最大值两侧均有 `50ms` 级尖峰。未给卡片增加任何 `color` / `background` 全属性常驻过渡，`.plugin-card` 原有的 `border-color 160ms` / `background 160ms` 保持不变。落地后又在同刻做 no-blur/final 对照，宿主负载整体升高：1440 `scrollOverview` p95 `66.7 / 66.6ms`、`switchAll` `66.7 / 66.6ms`，1280 `scrollOverview` p95 `50.1 / 50.0ms`、`switchAll` `50.0 / 50.0ms`，未见 blur 专属回退；绝对中位较上一轮高是宿主负载所致，不是本规则引入。

- **最终取值**：
  - `--card-bg` / `--card-off-bg` / `--card-shared-bg` 仍为 `0.30` / `0.24` / `0.26`，不改原有 token。
  - 新增仅 `mist` 的作用规则：`html[data-theme="mist"] :is(.pulse-card, .plugin-card) { backdrop-filter: blur(var(--blur-panel)) saturate(1.06); -webkit-backdrop-filter: ... }`。`midnight` 不匹配该选择器。
  - §5.26 的“卡片叠面板 `.86`”表述已按本节修正，不再作为后续依据。

- **不变量**：只新增上述 `mist` 规则；`midnight` 零改动；scrim、`--bg*`、`index.html` 的 `theme-color`、阶段 Z 的 `--line*` / `--panel-shadow` / `--sidebar-shadow`、`--portrait-opacity` / `--portrait-filter` / 立绘文件均不变；不改 Go 后端、鉴权、配置写入、CSP、插件；全部 `.js` 仍零 `.style`、零内联 `style="..."`。

- **影响边界与验收**：只改 `Otonashi/internal/control/ui/assets/app.css`、`Otonashi/internal/control/ui/ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`。真实无头 Chromium 验收覆盖上述 75 个应用 case，`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`[style]=0`、无横向溢出；重点读图确认最右列深色立绘卡片、`1280×760` 插件页与 `1024×700` 总览的 `立即生效` / `stats` / `队列 0 · 已丢弃 0` 已可读，且卡片仍明显透出立绘。

### 5.28 阶段 AG：登录页并入共享环境层与低 alpha 玻璃（登录卡取值已由 §5.29 取代）

- **问题**：登录页此前是一套平行视觉。桌面 portrait 固定在左下 `top:45vh / left:-2vw`，使用独立的 `--login-portrait-opacity` / `--login-portrait-filter`、独立径向 mask 与 `--scrim-login`；`mist` 还在 `min-width:641px` 把 portrait 抬到 `z-index:2`、scrim 压到 `z-index:1`。应用页则是右侧贴边图 + 横向渐隐 + `--scrim-app`。同一张立绘在登录/应用两态位置、清晰度、遮罩均不同，登录卡又与主页卡不是一档：`--login-card-bg` 为 `mist 0.52` / `midnight 0.62`，sheen 起点 `0.78 / 0.08`；主页 `--card-bg` 只有 `0.30 / 0.32`。结果是登录页玻璃明显更实、底图纹理被挡死，视觉上像另一个产品。
- **共享环境层**：删除全部 `body[data-stage="login"] .ambient__portrait`、`body[data-stage="login"] .ambient::after` 与 mist 桌面 z-index 覆盖；把应用页选择器提升为 `body[data-stage]`：竖图、横图、mist 双 mask、`.is-switching`、`.ambient::after`、横图 scrim、移动端合并条全部由登录页与应用页共用。登录页现在直接继承 `--portrait-top/right/height/opacity/filter`、横向渐隐 mask、mist 顶部羽化 mask 与 `--scrim-app`；登录页不再拥有独立的 `data-stage="login"] .ambient` 规则，也不再有 `--login-portrait-opacity` / `--login-portrait-filter` 孤儿 token。
- **`--scrim-login` 的保留语义**：该 token 仍保留，但只作为 `body` 尚无 `data-stage` 的启动瞬间兜底（`.ambient::after` 默认值）；一旦进入登录或应用态，统一由 `body[data-stage] .ambient::after { background: var(--scrim-app) }` 接管。它不是登录专用层，不再参与登录构图。
- **登录卡玻璃对齐（阶段 AG 历史，已由 §5.29 取代）**：阶段 AG 当时用 `--login-card-bg` / `--login-card-sheen` / `--blur-login` 做一档独立玻璃（`mist 0.34 / sheen 0.28 / blur 14px`，`midnight 0.36 / 0.06 / 18px`）。自阶段 AH 起这四个登录专用 token 连同 `--login-shadow` 已删除，登录卡直接复用 `--card-bg` / `--card-sheen` / `--blur-panel`、15px 卡片圆角与 `--card-inset` 阴影；当前取值与验收见 §5.29。
- **阶段 AG 的局部 ink 兜底（历史基线）**：当时新增 `--login-eyebrow-ink` / `--login-choice-ink` / `--login-choice-active-ink` / `--login-bad-ink` 与更深的主按钮渐变，以保证低 alpha 卡上的小字可读。自阶段 AH 起 `--login-choice-ink` / `--login-choice-active-ink` / `--login-submit-shadow` 退场，`--login-eyebrow-ink` / `--login-bad-ink` / `--login-submit-gradient(-hover)` 以更严格的实测值保留；`.login-card__foot` 继续用 `--muted`。详见 §5.29。
- **验收数据（阶段 AG 历史）**：真实无头 Chromium（`chromium-1243`，隔离静态服务，mock `/api/auth/session`、`/api/overview`、`/api/host`、`/api/plugins`、`/api/system/config`、`/api/logs`、`/api/help/card`、`/api/background`），覆盖 `mist` / `midnight` × `1440×900` / `1280×800` / `1024×700` / `390×844`，登录页与应用页各截一张，共 16 个视觉 case。`portrait` 的 `top/right/bottom/left/width/height/opacity/filter/mask-image/mask-composite/z-index` 与 scrim `background-image/z-index` 在 8/8 个主题×视口组合中逐项相等；`256` 条登录卡文字按实际背景最暗点计算 WCAG，`0` 条低于阈值（普通 4.5、大字号/粗体 3）。`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`inlineStyles=0`、`scrollWidth===viewportWidth`。阶段 AH 以 §5.29 的 18+18 case 为准。
- **主页不回退（阶段 AG 历史）**：同一 harness 对应用页做改造前后对比，`mist` 四个视口截图 SHA256 与旧 CSS 完全一致；`midnight` 因文字抗锯齿/光栅非确定性，SHA 不同但逐像素差异仅 `51 / 1296000`（1440，最大通道差 8）、`123 / 1024000`（1280，8）、`492 / 716800`（1024，8）、`61 / 329160`（390，20），最大像素占比 `0.069%`。阶段 AH 改为同页同状态热切换 CSS 的 18/18 精确 SHA 证明，见 §5.29。
- **不变量**：不改 Go 后端 `/api/system`、只读/脱敏语义、鉴权、CSP；`app.js` 零 `.style`、零内联 `style="..."`；不改 `index.html`、立绘文件、`--portrait-*` 与 `--scrim-app` 数值；阶段 AG 当时 `midnight` 只改登录卡 token，不动应用页组件；无新增依赖、无远程字体/CDN。阶段 AH 继续只动登录舞台与登录卡，应用页零改动。
- **影响边界**：只改 `Otonashi/internal/control/ui/assets/app.css`、`Otonashi/internal/control/ui/ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`。

### 5.29 阶段 AH：登录舞台满宽与登录卡统一主页玻璃

- **用户反馈**：窗口最大化后，登录页左侧文案从贴左变成居中偏左；账号密码卡滑出立绘，玻璃有一半落在纯背景上；用户要求登录卡更透、能看见背后背景，并与主页组件统一。
- **根因**：`.login-stage` 原为 `width: min(1160px, 100%); margin: 0 auto`，但环境层立绘 `body[data-stage] .ambient__portrait` 继续贴视口右缘并按 `min(100vh, 1000px)` 高度放大。视口越宽，舞台越停在 1160px 居中，立绘越往右变宽，于是左侧文案内缩、右侧卡片相对左移。实测旧值：`1280×800` intro 左边缘 `96px`、卡片在立绘上 `100%`；`1536×800` `224px / 77.5%`；`1920×950` `416px / 58%`；`2560×1300` `736px / 0%`（卡片完全离开立绘）。
- **布局修正**：`.login-stage` 改为 `width: 100%`，保留 `margin: 0 auto`、`padding: 48px 36px`、两列 `minmax(0, 1fr) minmax(320px, 440px)` 与 `gap: clamp(36px, 7vw, 104px)`；`max-width: 900px` 的 `width: min(560px, 100%)` 与 `padding: 34px 20px` 断点保持不动。改后 ≥1024×700 的所有桌面视口 intro 左边缘均为 `36px`，卡片与立绘水平重叠均为卡片宽度 `100%`，`intro.right < portrait.left`；`2560×1300` 同样成立，`scrollWidth === innerWidth`。

  | 视口 | 旧 intro 左 | 新 intro 左 | 旧卡片在立绘上 | 新卡片在立绘上 | 新立绘被盖 |
  | --- | --- | --- | --- | --- | --- |
  | 1024×700 | 36 | 36 | 100% | 100% | 89.0% |
  | 1280×800 | 96 | 36 | 100% | 100% | 77.9% |
  | 1536×800 | 224 | 36 | 77.5% | 100% | 77.9% |
  | 1920×950 | 416 | 36 | 58.0% | 100% | 65.6% |
  | 2560×1300 | 736 | 36 | 0% | 100% | 62.3% |

- **登录卡统一主页玻璃**：`.login-card` 从独立 `--login-card-*` 改为 `background: var(--card-sheen), var(--card-bg)`、`backdrop-filter: blur(var(--blur-panel)) saturate(1.06)`（含 `-webkit-`），圆角改为 `var(--surface-radius-card, 15px)`，边框 `var(--line)`，阴影 `var(--card-inset)`；顶部高光线的透明度对齐 `.panel::before` 的 `0.6`。`mist` 玻璃为 `rgba(255,255,255,0.30)` / sheen `0.24` / blur `16px`，`midnight` 为 `rgba(18,22,44,0.32)` / sheen `0.05` / blur `12px`，不再抬高 alpha。
- **退场 token**：`--login-card-bg`、`--login-card-sheen`、`--blur-login`、`--login-shadow`、`--login-choice-ink`、`--login-choice-active-ink`、`--login-submit-shadow` 全部删除，不留孤儿 token；登录卡不再有独立 `--login-shadow`。
- **保留的最小 ink 兜底**：直接用 `--card-bg` 后，真实测量仍发现 `eyebrow`、偏好开关、错误提示、主按钮等跌破阈值；因此只保留以下实测必需项，不靠加 alpha：
  - `--login-eyebrow-ink`：`mist #3345b0` / `midnight #b8c4ff`；`--login-bad-ink`：`mist #8f2444` / `midnight #ffc0ce`。
  - `--login-submit-gradient` / `-hover`：`mist` 用 `#5266c9 → #4a5ec8 → #5548bd`（hover `#5b6fd6 → #5266c9 → #5f52c7`），`midnight` 用 `var(--primary-gradient)` / `var(--primary-gradient-hover)`；不再单独覆盖阴影，沿用 `--primary-shadow`。
  - `.login-card .form-note`、`.login-preferences .atmosphere-switch__label`、`.login-preferences .atmosphere-switch__btn` 统一用 `var(--muted)`；`.login-preferences .atmosphere-switch__btn.is-active` 用 `var(--text)`；`.login-card__foot` 继续 `var(--muted)`。
  - 这些规则只作用于 `.login-card` / `.login-preferences` / `.login-submit`，不改变应用页按钮、侧栏或任何非登录组件。
- **验收数据**：真实无头 Chromium（`chromium-1243`，隔离静态服务，mock `/api/auth/session`、`/api/overview`、`/api/host`、`/api/plugins`、`/api/system/config`、`/api/logs`、`/api/background`），覆盖 `mist` / `midnight` × `1024×700`、`1280×800`、`1440×900`、`1536×800`、`1536×864`、`1920×950`、`1920×1080`、`2560×1300`、`390×844`；登录页与应用页各一张，共 36 个视觉 case，登录文字 `566` 条。`0` 条低于阈值；常规最小 `4.55:1`（`midnight 1920×950` 的 `纯净` 偏好按钮），8.5–9.5px 小字最小值同为 `4.55:1`，`h1` 大字最小 `3.31:1`（阈值 3）。`consoleErrors=[]`、`pageErrors=[]`、`failedRequests=[]`、`inlineStyles=0`、`scrollWidth===viewportWidth`。
- **环境层与主页零回退**：18/18 主题×视口组合的 portrait/scrim 计算样式逐项相等；应用页采用“同一页面、同一状态热切换旧/新 CSS”的对比，18/18 截图 SHA256 完全一致。跨进程重开 Chromium 的应用截图仅有字体光栅差（最大 `0.028%`、最大通道差 13），不作为结构回退依据。
- **边界**：不改 `body[data-stage]` 共享环境层、`--scrim-app` / `--scrim-landscape` / `--portrait-*`、立绘素材与 `resetPortraitToLogin()`；不改 `/api/background` 鉴权、登录页除 `/api/auth/session` 外的 API 请求、Go 后端、鉴权、配置写入、插件与 CSP；预期零 JS 改动，所有 `.js` 仍零 `.style` / 内联 `style="..."`。不改应用页任何取值与规则；`memes.core` 运行时远程阻塞、启动脚本 Chrome 路径、Windows `TempDir RemoveAll` 清理竞态不在本轮范围。
- **影响边界**：只改 `Otonashi/internal/control/ui/assets/app.css`、`Otonashi/internal/control/ui/ui_test.go`、本 ADR 与 `docs/README-Otonashi.md`。

## 6. 共享资源配置命名空间

- 有些功能由多个卡片共享，但没有独立 `sdk.Plugin` 实例。当前唯一注册项是 `logier.illustration`：签到、运势、欢迎等卡片通过 `ConfigFor` 读取它的 `plugins.settings` 四层。它由 `internal/app` 在装配时显式注册，不允许前端或配置任意新增命名空间。
- 目录 API 把它标记为 `kind: "shared"`、`manageable_lifecycle: false`，并返回它自己的 Schema。它可以走与插件相同的 GET/PUT 四层读写；`POST /enable` 与 `POST /disable` 必须返回 `409 lifecycle_unmanaged`，绝不能调用 `Manager.Load/Unload`。
- Schema 只声明源码真实读取的键（`illustration_dir`、`sources`、`illustration_urls`、`remote_illustration_enabled`、`remote_enabled`、`allow_private_hosts`、`remote_batch_interval`、`avatar_enabled`、`avatar_source`），不做「看起来应该存在」的虚构字段。目录、图源与头像模板含本地路径或可携带凭据的 URL，按 §4 的 secret（含 secret list）回显掩码。
- **仍然禁止任意文件浏览器**：不提供目录列表、缩略图枚举、按路径读取或 `..` 解析端点。`illustration_dir` 只是提交给 `plugins/logier` 的配置字符串，实际读取仍由 `IllustrationProvider` 自己做绝对路径/深度/图片头校验；控制面不打开、不列举、不按路径代理该目录中的文件。
- **受鉴权的运势共享图床动态背景（`GET /api/background`）**：
  - 未登录的登录页继续只加载内嵌静态 `/assets/control-bg.webp`，绝不在未认证时读取图库或触发远程图源拉取；`GET /api/background` 必须经过 `authenticated` 中间件（未认证返回 401）且固定 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`。
  - 该端点不接受任何文件路径、索引或图源查询参数；它通过 `internal/app` 注入的只读回调向共享 `IllustrationProvider` 请求一张经过安全校验的原图（优先读取当前生效的 `logier.illustration` 全局/账号默认配置，`plugins.settings` 热修改保存后即生效），仅允许返回 `image/jpeg` / `image/png` / `image/webp` / `image/gif`。当未注入回调或图池为空/不可用时，直接降级返回内嵌 `control-bg.webp`，保证前端无 404 报错与破图。
  - 前端在已登录且「立绘」模式激活时请求 `/api/background`（刷新或点击「换一幅」时轮换），并根据图片自然宽高比在右侧竖图透出与横图全幅柔光铺底间自适应切换；「纯净」模式在 `mist` / `midnight` 下都完全隐藏背景且不主动请求新图，登出或 401 时复位 `/assets/control-bg.webp`。
- UI 在默认「按套件」视图中把该入口放在「洛琪插件」套件首位，标「共享配置」/「共享资源配置」但不提供临时启停；弹窗说明「签到、运势、欢迎等卡片会一起使用这里的设置；保存后立即生效」，并在套件子功能切换栏中保留独立 tab。切到「全部平铺」时它仍作为独立共享卡显示。这解决「网页看不到背景图池」的可发现性，同时不改变插件生命周期语义，也不再让共享项压住核心插件或重复渲染「共享/无生命周期」。

## 7. 环境体检

- 顶栏进入体检页或手动刷新时调用 `GET /api/diagnostics`。沿用控制面鉴权与 `no-store`，不轮询、不落盘。响应包含北京时间、耗时、六项检查和从同一组安全字段生成的纯文本摘要。有错误时整体为 `unhealthy`，仅有警告时为 `degraded`，其余为 `healthy`。
- OneBot 与运行时复用状态快照。只显示在线数量、连接模式与配置是否满足基线，不输出账号、令牌或事件。SQLite 只取主库与 WAL 文件大小，Redis 只报告后端类型。代理仅显示协议、主机和端口，NO_PROXY 只显示条目数与三个域名的匹配结果。
- 渲染探测只直连 HTTP 回环地址的 `/readyz`，不解析公网域名、不使用代理、不跟随重定向，限时 1.2 秒。可选字段 `webpage` 仅反映网页池，缺省显示未上报，不改变主渲染池的就绪判定。回环代理仅检查 TCP 连通性，每个不同端点限时 300 毫秒。
- 整体等待预算 2.4 秒，超过时返回 504。每个控制面最多同时处理 32 个诊断任务，满载返回 503。前端保留上次成功结果并标明刷新失败。

## 后果

- 默认部署零变化：`control` 缺省关闭，既有 `config.yaml` 不需要新增字段（`KnownFields` 只拒绝未知字段，不要求新字段出现）。
- 会话从进程内 opaque id 改为 HMAC 自包含凭证：正常重启不再强制重新登录，但 token 轮换仍是一键全员失效手段；撤销表只在进程内有界存在，不是服务端会话数据库。
- 私聊一次性登录码让主人不必翻 YAML：code 只在内存中存在 3 分钟且只能消费一次；群聊只得到私聊提示，code 与直达 URL 不进入群消息。代价是 code 依赖进程存活，重启即失效，需要重新发送指令。
- 控制面与 `/healthz`、`/status` 的安全边界清晰：前者有凭据与会话，后者继续只暴露计数与布尔量。
- `plugins.settings` 热生效路径与现有主人指令 `#重载配置` 共用 `config.Load` + `Registry.Replace`，不会出现「网页改一套、指令读另一套」。
- YAML 写回是整文档重新序列化，可能改变缩进/引号风格，但保留注释、键顺序与未修改的值；这是可接受的运维代价，换来可验证的原子写与备份。
- 插件 schema 是增量能力：未实现的插件仍可运行，只是不能在控制面编辑配置；`logier.illustration` 这类非插件配置命名空间只能通过显式注册的共享资源配置入口编辑（见 §6），不会自动获得任意 YAML 写权限。
- 运行时启停依赖插件 `Stop`/`Start` 可重入。控制面只保证调用 `Manager.Load`/`Unload`，把底层错误交给调用层记录；API 只返回稳定错误码与通用说明，不把可能含路径或内部细节的错误文本直接回显。插件自身若在 `Stop` 中释放不可重建的资源，重新启用会失败并留下日志，不会被静默吞掉。
- 停机顺序：控制服务在 `App.Run` 的「断接入」阶段（`cancel()` 之后、`dispatcher.WaitContext` 之前）关闭，先停止接受新的控制写操作，再排空分发器与插件；`App.Close` 兜底再关闭一次（幂等）。`stopControlServer` 必须把 `server.Close()` 返回的错误向上传递：`Run` 将其并入 `runErr`（`stop control plane: ...`），`Close` 将其并入 `closeErr`，不得静默丢弃。`App.Close` 进入关闭路径时在 `controlMu` 下置 `controlClosed`；若并发或晚到的 `startControlServer` 在 `control.Start` 返回后发现已关闭，必须立即关闭刚创建的监听并返回错误，防止控制面端口逃逸过 `Close`。单独测试调用 `startControlServer` → `stopControlServer` 不置 `controlClosed`，保持原有可重入语义。
- `GET /` 的响应从阶段 A 的 JSON 服务描述变为单页 HTML；依赖该 JSON 的脚本应改用 `/api/*`。这是阶段 B 唯一有意的根路由契约变化。
- 静态资源不需要登录即可读取，但它们只是公开的前端代码与样式，不含配置、凭据或运行态数据；需要鉴权的仍是全部 `/api/*`。严格 CSP 与 `frame-ancestors 'none'` 防止第三方脚本注入与点击劫持。
- 前端不改变 `plugins.settings` 的校验与落盘语义，但分群保存改为通过 `group_patches` 只提交当前 selector 并携带 `expected_revision`（不再整表回传 `groups`），全局保存同样携带 `expected_revision`；`groups` 整表替换仍作为向后兼容的机器接口保留。遇到版本冲突时服务端返回 `409 revision_conflict`，前端以内置 `confirmDialog` 引导「加载最新版本」或「保留草稿」，不会覆盖他人刚保存的改动；secret 留空/`***` 仍保留原值；`restart_required` 由服务端决定，UI 只展示。

## 备选方案

1. **继续只做 Named Pipe + Rust 桌面端**：跨平台成本高、需要额外安装包，且当前仓库没有 Rust 端。否决为唯一路径，保留为未来可选客户端。
2. **把控制 API 挂在 `/status` 上**：省一个端口，但会把免鉴权只读端点变成写入口，直接违背 §2。否决。
3. **控制面做成 `sdk.Plugin`**：插件边界禁止访问其他插件配置与生命周期，且 `DisableBuiltinPlugins` 会把它一起关掉。否决。
4. **直接整文件写回 `plugins.settings`（不保留注释/其他键）**：实现简单但会丢注释和手写结构，违背「尽量妥善处理」。否决。
5. **PUT 时把 `"***"` 当真实值写回**：会把真实凭据覆盖成掩码，是常见事故。否决；采用「掩码/空串保留原值」。
6. **允许未声明 schema 的插件任意写**：等于把 YAML 当任意 JSON 存储，无法校验类型与枚举，也容易写入插件读不懂的结构。否决。
