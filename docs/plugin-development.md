# 插件开发规范

本文件是 Otonashi 内置业务插件与后续新插件的共同约定：怎么声明、怎么拿能力、怎么写状态与配置、卡片怎么渲染、测试与性能怎么量。它不替代 `docs/adr/0004-plugin-sdk-stability.md`（SDK 稳定性分级）和 `docs/adr/0010-plugin-renderer-contract-and-builtin-mounting.md`（渲染契约与内置装配），两者冲突时以 ADR 为准。

参考实现：`Otonashi/plugins/logier`（签到、运势、帮助、今日老婆、算卦、塔罗、今日CP、表情、戳一戳、进退群）。本文的每条规则都能在那里找到对应代码。

## 1. 硬约束

- 插件只 import `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与自己的包，不 import `Otonashi/internal/*`。`plugins/import_boundary_test.go` 已用 `go/parser` AST 扫描 `plugins` 下全部非测试生产文件，把这条从评审约定升级为自动门禁；`pluginInternalImportExemptions` 已为空 map，所有 `plugins/` 生产文件与 `pkg/plugin/pluginkit` 均由门禁强制零 `Otonashi/internal/*` 依赖，历史 `builtin/debug.go` 豁免不再存在。
- 默认离线：不发真实公网请求、不读真实账号配置、不连旧 Redis/真实 QQ。远程能力必须显式配置并由部署者打开。
- 能力缺失是注册失败，不是静默跳过；不要为了测试通过而放宽白名单。
- `sdk.Stop` 只停止当前插件的规则循环，`priority` 只决定顺序；两者都不是跨插件独占。
- 不新增第三方 Go 依赖，除非任务明确要求。

## 2. 目录与命名

| 位置 | 约定 |
|---|---|
| `Otonashi/plugins/<group>/` | 新增独立领域插件或产品组按领域建独立包；不要继续往 106 个文件的历史大杂烩目录 `plugins/logier/` 堆放新功能 |
| `Otonashi/plugins/<group>/<name>.go` | 一个插件一个文件放 `Descriptor`、`Register`、处理器；同组共用 `*_card.go`、`*_internal_test.go`；可参考 `plugins/webpage/` 的 `plugin.go` + `core.go`/`auto.go`/`github.go` 结构 |
| 插件 ID | `<group>.<name>`，如 `logier.sign`、`webpage.auto`；目录名与 `Descriptor.ID` 保持 `<group>` / `<group>.<name>` 对齐；KVStore 命名空间与配置键都用它 |
| 功能包文件名 | 优先省略与包目录同名的冗余文件前缀，例如 `webpage` 下叫 `core.go`/`auto.go`/`github.go`，而不是 `webpage_auto.go` |
| 模板 | 静态资产与模板放包内 `assets/` + `//go:embed` + `html/template`；统一 `sync.OnceValue` 解析，插件结构体持 `*sdk.HTMLTemplate`，渲染时只执行不重解析 |
| 素材 | `//go:embed` 进二进制，转 `data:` URI；不引用 `http(s)`、`file:`、远程字体 |
| 存量兼容 | 存量插件（`builtin.*`、`deer.core`、`logier.*`、`rconsole.*`、`webpage.*`）保留既有包路径与 ID，不做破坏兼容的目录迁移或更名；禁止重命名既有 `Descriptor.ID`、KVStore key 前缀或 YAML 配置键 |

## 3. Descriptor 与能力

```go
func (p *SignPlugin) Descriptor() sdk.Descriptor {
    return sdk.Descriptor{
        ID:           "logier.sign",
        Version:      "1",
        Priority:     40,
        Events:       []string{"message"},
        Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
    }
}
```

- `CapabilityStorage` 决定 `Context.Store`/`TaskContext.Store` 是否为 nil；没有声明就不要在处理器里取 Store。
- `CapabilityRender` 决定 `Render` 是否可用；`CapabilityMessages` 的检查分两种：普通 `SendMessage` 只有注册时的 `Policy.AllowedCapabilities` 门控（ADR 0008 §5 保留的发送历史例外，不做逐调用检查），撤回 `DeleteMessage` 才在 `scopedSender` 里逐调用检查 `CapabilityMessages`。
- 撤回（`Context.Recall`）只在声明 `messages` 且运行代次存活时才转发，否则返回包裹 `ErrCapabilityRequired`/`ErrNotRunning` 的错误。
- 只读展示面不要声明 `storage`：`plugins/stats` 通过注入的只读 `Provider` 消费调度中心采集的计数（ADR 0014），自身零 `internal/*` 导入、零插件键写入；需要跨切片共享只读数据时优先沿用这种「中心持有 + 构造时注入接口」的形状，而不是让展示插件自己去读别人的键空间。
- 可选能力一律用独立扩展接口，按需类型断言，不往稳定接口加方法：`sdk.Querier` 保持三方法（`GetLoginInfo`/`GetMessage`/`GetGroupMemberInfo`），群成员列表与群信息走 `sdk.GroupMemberLister`（`GetGroupMemberList`）与 `sdk.GroupInfoQuerier`（`GetGroupInfo`）；核心查询门面总是实现这两个可选接口，后端不支持时调用返回 `sdk.ErrQueryUnavailable`（ADR 0011 / 0031）。发送侧的可选扩展是 `sdk.ForwardSender` 与 `sdk.PokeSender`（ADR 0012）。核心主人列表只通过 `c.Permissions.Masters` 只读读取（本事件账号、升序去重、非 nil 空切片），不得日志、回显或发布（ADR 0029）。
- 共享服务注入：默认装配在 `internal/app`（`DisableBuiltinPlugins` 下所有内置业务插件都必须隔离，bench 依赖这一点）；`Options.ExtraPlugins` 是无依赖的外置插件入口。需要在 `cmd/Otonashi/main.go` 装配的外置插件（如 `yenai.*`、`speech`）使用通用 `Options.ExtraPluginsWithDeps`：`internal/app` 通过插件无关的 `ExtraPluginDeps` 提供共享插画 provider（`Illustration`）、只读状态快照（`Status`）与宿主采集快照（`Host`）；字段为 nil（例如 `DisableBuiltinPlugins` 下共享插画为 nil）时回调必须优雅降级，不能 panic。`internal/app` 不得出现按插件 ID/类型的特判。

## 4. 生命周期

- `Register(Router)` 只登记规则、accept 钩子与后台任务，不做 I/O。
- `Start(ctx)` 启动插件持有的后台循环（如有）；`Stop(ctx)` 必须让在途循环退出，且可重复调用。
- 插件持有的长生命周期资源（后台补图、共享缓存）要实现 `Close()`，并让 `Close()` 等待自己的后台工作退出，而不是只发取消信号。真实顺序分两段：`Run(ctx)` 在协议循环（`accounts.Run`）返回后 `cancel()`，先 `dispatcher.WaitContext(drainCtx)` 排空在途分发，再 `plugins.Stop(stopCtx)` 停止插件循环（各自独立的 `DefaultShutdownTimeout` 预算，前一段超时不得消耗后一段）；`App.Close()` 在 `Run` 返回后释放共享资源，先 `illustrationStop()`（停共享插画 provider 的后台补图与未认领下载），再 `renderer.Close()`，最后 `store.Close()`。不要写成 `Run` 里先关渲染器，也不要写成先停插件后排空分发器。
- 后台任务用 `Task{ID, Every}` 声明；`Every==0` 表示启动时跑一次。任务串行执行，必须在 ctx 取消时返回。
- 处理器内并发获取独立资源时，返回前必须取消并等待自己创建的任务，普通可选资源错误不应取消另一项。新 goroutine 的 panic 必须回到既有 handler 隔离边界，不能逃出进程或输出原始载荷；注入 provider 必须支持并发及取消，共享回调也需并发安全。签到的插画/头像准备是局部并发，不改变状态更新和寄语选择的顺序。
- 会话（`Context.Session`）用于一次性追问；超时必须为正，过期与关停时丢弃。
- **可重入插件的代际隔离（`rconsole` 约定）**：`Start(ctx)` 必须创建独立运行代并持有该代的 `context`/`cancel`、队列通道与 `WaitGroup`；worker、预取任务与 `Stop` 只能引用传入的当代句柄，不得跨代读写插件顶层的共享 `ctx`/`WaitGroup`/队列。`Stop(ctx)` 先在锁内摘除当前代并禁止新任务登记，再取消并等待；超时返回后旧代仍在后台收敛也只作用于孤立旧代，不得阻塞或污染下一次 `Start` 创建的新代。

## 5. 规则与事件

- `Rule.Event` 用 `<post_type>` 或 `<post_type>.<sub_kind>`（消息是 `message.group`/`message.private`；通知是 `notice.group_increase`），可再加 `<sub_type>` 第三段。空串匹配所有事件。
- `Pattern` 只对消息事件生效，匹配拼接后的文本段；不要用正则去解析图片/At 段。
- 返回 `sdk.Stop` 表示本插件后续规则不再评估，`sdk.Next` 继续；其他插件仍会收到事件。
- 过滤顺序固定：账号/群/用户合法性 → 机器人自身 → 类型/子类型 → 开关 → 业务。非法 ID 不查询、不渲染、不发送。

## 6. 存储与配置

- `KVStore` 是按插件命名空间（`yzgo:<pluginID>:v1`）隔离的键值存储，插件不能跨命名空间拼 key。
- 键必须带账号维度：`sign:user:<account>:<user>`、`fortune:<account>:<user>`、`welcome:<account>:<group>`。同账号跨群共享或按群隔离要写清楚，不要一处共享一处隔离。
- 缺失、损坏、读写失败要分开处理。**新存储格式**应让损坏记录返回错误并拒绝用空值覆盖，读失败隐藏可选信息（如群排名）但不阻断主流程，写失败决定是否继续发送。**旧插件状态恢复**沿用各自已发布的行为（例如签到/运势遇到无法解析的记录会按空状态重建）；不要为了对齐本文改旧数据语义，只有迁移或新格式才套用严格规则。
- 值用带 `version` 字段的 JSON 是**新格式建议**；旧插件已有记录照旧恢复，不因本文要求改旧数据行为。
- 配置命名空间 `plugins.settings["<pluginID>"]`，支持 `defaults`/`user`/`groups` 分层浅覆盖；数组字段整字段替换，不合并。每个事件重读配置，下一次生效。
- 插件在处理器/任务里通过 `sdk.ConfigView`（`Revision()` + `Get(key)` 返回 JSON 副本）读取本插件设置的不可变快照：同一事件的各阶段看到同一修订，任务每次调用拿新快照。Web 控制面（ADR 0025）的插件设置页通过 `SettingsService.LayersWithRevision`/`UpdateLayers`（兼容历史 `Save`）读写同一 `plugins.settings` 分层并热生效，下一次事件即见新值；系统配置端点（`GET /api/system/config`）只读，标记 `RestartRequired` 的项只读提示需重启，连接、权限策略与存储变更不在热生效范围内。
- 任何进程级缓存都要按“当前账号/群可见的来源集合”过滤，不能因为进程缓存里有图就发给没配置该来源的账号。

## 7. 卡片与渲染

- HTML 纯内联：CSS 写进 `<style>`，图片转 `data:` URI，字体用系统字体；请求体必须低于 go-render 的 4 MiB，PNG 必须低于 `sdk.MaxRenderImageBytes`（8 MiB）。
- 等待条件用 `sdk.WaitDocumentStable` + `#ready`（或等价的稳定根节点）：`readyState=complete` → `document.fonts.ready` → 每个 `<img>.decode()` → CSS `background-image` → 双 `rAF`。不要退回固定静默窗。
- 卡片高度必须由内容推导，而不是常量：头栏行数、图片声明高度、寄语行数、底栏高度都要计入，并留 8 px 余量。否则长昵称/高图/长寄语会把寄语和底栏挤出截图。
- 图片盒高用声明高度，不用源图自然高度撑开版面；源图比例超出图框时 `object-fit:cover` 会真实裁切，测试必须显式承认并核算裁切比例，不能把裁切当通过。
- 渲染失败、超时、超限一律降级为与卡片同内容的纯文本，并保留可诊断提示；不要发半张图或多页只发一半。
- **内联 `style` 分级**：静态几何一律用 class；只有随数据变化的几何（按封面宽高比推导的 hero 高度、按百分比推导的进度条宽度等）才允许内联 `style`，且每一处必须在测试中登记（例如 `plugins/stats` 的 `stats_card.html` 进度条由 `plugin_test.go` 断言渲染后 `style="` 恰好出现一次且匹配 `width:{{.Percent}}%`，rconsole 的米游社/小红书 hero 高度由各自既有测试断言）。卡片禁止 `<script>`，动态几何不得为规避规则改成脚本；玻璃卡家族（`minigames` / `party` / `bakery` / `rhythmsign` / `anime` / `yenai` 帮助卡）继续零内联 `style`。

## 8. 有界缓存与并发

- 缓存必须同时有条目上限、字节上限、TTL 与 LRU；三者都要在 `removeKey`/淘汰路径里一起清，避免“entries 删了、order 还在”的无界元数据。通用有界缓存的现成实现是 `pkg/plugin/pluginkit/ttl_lru_cache.go` 的 `TTLLRUCache`（`logier/help_image_cache.go` 与 `logier/lru_index.go` 已迁移）。
- 单路径预算与进程级预算分开：例如本地快照单路径 16 图/16 MiB，整个进程 8 路径/24 MiB。只做单路径预算会让多账号目录相加越界。
- 同一资源的并发获取用 single-flight；键要包含会影响结果的策略（网络策略、来源、渲染参数），否则一个调用者的权限会泄漏给另一个。
- 每个下载/渲染都要有独立超时；后台补图要有节流、单飞、可取消，并在 `Close` 时退出。
- 缓存只存结果字节，不存回复、At 目标、账号或菜单；命中后仍要重新计算可见性。
- 后台预取/回填若登记到运行代的 `WaitGroup`，必须与 `Stop` 摘代共用同一把锁（或在锁内检查未停止并完成 `Add(1)`），严禁在 `Stop` 已开始 `Wait` 后再 `Add`；跨代任务通过独立句柄收口，避免 `WaitGroup` 复用 panic 与跨代数据竞争。

## 9. 网络与安全

- HTTP 客户端按策略分区：允许私网与仅公网各一个 `Transport`，不共用空闲连接；每次成功响应要用 `httptrace` 的 `GotConn` 记录整条下载路径每一跳的对端地址，任一跳不是该策略允许的公网地址就把这批字节标成 `privateOnly`，不能只看最后一个 peer。
- `Proxy=nil`，自行解析并只拨号已校验 IP；重定向逐跳重校验；默认拒绝回环、私网、link-local、CGNAT、文档/保留网段。
- 只接受 `image/jpeg|png|gif`，必须完整解码并复用表情图库的尺寸/像素/GIF 帧限制；非 2xx、HTML、截断图片一律降级。
- 日志只打 host 与原因，不打完整 URL、路径或查询串。

## 10. 测试分层

| 层 | 要求 | 例子 |
|---|---|---|
| 包单测 | 纯逻辑、边界、错误分支；用可注入的 `Now`/`Rand`/fake store | `sign_layout_internal_test.go`、`lru_index_test.go`、`help_image_cache_test.go` |
| fake OneBot / fake render | 真实处理器 + 真实分发器 + fake 协议端；断言发送内容与渲染次数 | `*_e2e_test.go`、`illustration_internal_test.go` |
| 真实浏览器 | 只在设置 `RENDER_SMOKE_CHROMIUM` 时运行；断言语义几何而不是“看起来对” | `go-render/internal/renderer/browser_sign_geometry_test.go`、`browser_help_geometry_test.go` |
| 性能 | 真实 renderer 进程 + 真实 HTTP 客户端；首次渲染、缓存命中与插画冷/热/补图分开测 | `perf_baseline_test.go`、`perf_extended_test.go` |

几何断言至少覆盖：卡片在截图内、各区块不重叠、寄语底边不压底栏、无横向溢出、图片盒高等于 HTML 声明高度。图片的自然比例映射高度超出图框时必须 clamp（签到为 428..620 px），并在测试里显式断言实测裁切比例与 `object-fit:cover` 的算术一致；带内图片断言基本不裁切。不要把“声明高度在 428.5..619.5 就豁免裁切”写成“任意比例都不裁切”。不要用 `scrollHeight` 判断可见内容——默认卡有 13 px 的内边距溢出，属于设计而非缺陷。

## 11. 性能测量口径

- 一个样本只计一个处理器，`timed_handlers=1`；场景所需的前置状态（例如让第二次签到成为“重复”）在计时外准备。
- 每个场景声明 `ExpectRenderCalls`（期望固定次数）或 `NoRender`（缓存命中必须零渲染），样本次数不符即失败；这能挡住“一次样本跑两个处理器”混进数字。
- 首次渲染与缓存命中要分开：例如 `help_first` 每个样本用新的 help 实例（冷缓存），`help_normal`/`help_paginated` 在计时外预热后只测命中，且命中行必须 `NoRender`。插画冷取图/热命中/后台补图请求数单独测，不能把 fake sender 的返回时间算成真实上传延迟。
- 存储用真实后端：`os.MkdirTemp` 建临时目录 + SQLite 文件，跑完删除；不要用内存 KVStore 冒充。改存储口径必须另立场景名，不能与旧数据比较。
- 报告要写清 `store` 类型、样本数、并发、渲染器是否暖机；P95 在小样本上只是指示值。
- before/after 必须同机、同浏览器、同 fixture、同一份 harness；不同口径的数字不要放在同一张对比表里。

## 12. 提交与证据

- 按批次独立提交，提交前检查暂存内容只含本轮改动；不 push、不 amend、不改写历史。
- 每轮证据放 `verification-logs/<唯一目录>/`，报告唯一命名；不能覆盖旧日志。
- 明确区分包单测、fake 协议端、真实浏览器与真实账号证据；SKIP 不算 PASS。
- 最终 Full 在全部提交、工作区 clean 的 HEAD 上跑 `scripts/Verify-All.ps1 -Level Full -Parallelism 1`，日志写 `verification-logs`，不写仓库内 `bench/env/results`。Fast 不能代替单测或 Full。
- 收尾清理本轮临时产物（临时 exe、worktree、临时 SQLite、dump 目录），保留被报告引用的证据。

## 13. 新插件检查清单

- [ ] `Descriptor` 的 ID/Events/Capabilities 与实际行为一致，缺能力时注册失败
- [ ] 可选能力走独立扩展接口（`ForwardSender`/`PokeSender`/`GroupMemberLister`/`GroupInfoQuerier`），不往稳定 `Sender`/`Querier` 加方法；共享服务走 `ExtraPluginsWithDeps`，依赖为 nil 时优雅降级
- [ ] 处理器先过滤账号/群/用户/自身，再做 I/O
- [ ] 所有 KV 键带账号维度，损坏与失败分支有测试
- [ ] 配置走 `ConfigView` 分层，每事件重读；数组字段语义写明“替换”；控制面插件设置页热生效同一分层，`RestartRequired` 项只读提示
- [ ] 卡片内联、离线、低于 4 MiB/8 MiB 限制；高度由内容推导
- [ ] 缓存有 entries/bytes/TTL/LRU，元数据与数据同删；预算分单路径与进程级
- [ ] 网络请求按策略隔离，超时/重定向/类型/尺寸校验齐全
- [ ] 单测 + fake 端到端；改动版式时补真实浏览器几何
- [ ] 改性能相关代码时同口径复测，并在报告写清 store/样本/并发
- [ ] 文档：`docs/README-Otonashi.md` 对应小节、`docs/INDEX.md`、必要时 ADR
