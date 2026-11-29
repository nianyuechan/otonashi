# Otonashi M1

> 归档说明：原路径为 `go-yunzai/README.md`。2026-11-17 主模块目录更名为 `Otonashi/`、module path 改为 `github.com/nianyuechan/otonashi/Otonashi`；以下“现行”源码路径相对于 `Otonashi/`，历史命令与输出保留当时的 `go-yunzai/...` 原文。

TRSS-Yunzai 原生 Go 重写的 M1 骨架。当前实现 **OneBot v11 正向 WS 离线闭环**、**go-render HTTP 客户端**和**插件运行时基础能力**：连接、鉴权、事件分发、echo/retcode、心跳、重连、PNG 图片发送，以及插件规则、权限、accept、会话、任务、动态启停、只读查询与安全 HTML 模板绑定。

- Module：`github.com/nianyuechan/otonashi/Otonashi`
- Go：实测 `go1.27.4 windows/amd64`
- 协议端目标：SnowLuma v1.14.17，`ws://127.0.0.1:3001/`，`array` / Universal
- 状态：**OneBot 离线 mock、go-render 真实联调、SnowLuma 真实 WebSocket 握手、真实出站和部分真实入站/回复已确认（2026-11-17：观察到私聊签到、私聊帮助、群早上好、群帮助两次；原计划六项中私聊早上好、私聊重复签到、群签到三项未观察到，不能记为全部通过；客户端实际展示尚未逐条确认）。旧受限实例的 render 指向死端口，只验证了文字降级；当前签到/帮助卡片已在离线环境用 Edge 157 与 Tabbit 真实渲染。`cmd/liveprobe` 已严格校验预检与回执，`cmd/livescope` 同时限制授权私聊与授权群；受限实例验证后已停止，临时配置、SQLite 与诊断工具已清理。**

蓝图的目录约定实际位于 §3.1，§7 是里程碑判据。本项目按 §3.1 建立 M1 所需目录，没有预建后续里程碑的空目录。

## 结构

```text
cmd/Otonashi/                 启动参数、信号与退出
internal/app/               组合根；先注册处理器，再接收流量
internal/config/            YAML 配置、默认值与校验
internal/adapter/onebotv11/ 事件解码、WS 客户端、echo/retcode、心跳与重连
internal/event/             canonical event 与处理器接口
internal/message/           array Segment、text/image/at/reply/face 段构造器、发送/撤回接口
internal/dispatch/          分区保序事件分发、有界队列与过载计数
internal/observability/     slog 日志
internal/render/            go-render HTTP 客户端、重试、并发限制、PNG 校验与降级
internal/plugin/            插件注册、规则、策略、会话、任务与生命周期
pkg/plugin/sdk/             公开插件契约、上下文、回复与任务接口
plugins/builtin/            私聊/群固定回复、#render 和 #session 调试命令
plugins/webpage/            显式网页命令、GitHub 预览与裸链接自动解析三切片（共享 SSRF/抓取核心）
config.example.yaml         仅含占位 token 的示例配置
```

## 配置与将来运行

```powershell
Copy-Item config.example.yaml config.yaml
# 编辑本地 config.yaml，替换 onebot.access_token；不要把真实 token 写入命令、日志或提交物。
& "F:\Work\音无\tools\go\bin\go.exe" run ./cmd/Otonashi -config config.yaml
```

只有获得真实联机授权并自行启动 SnowLuma 后才应执行上述运行命令。联调期间使用了临时配置文件，验证结束后已删除；项目不会提交真实 token。

本机联调可用 `scripts/start-otonashi.ps1`：默认前台启动并兼容原有 `start-otonashi.bat` 无参调用；`-Background` 让 go-render 与 Otonashi 脱离终端常驻，启动完成后打印两个 PID 以及时间戳日志路径，并轮询 `/healthz`、`/readyz`（状态端口已知时再轮询 `/status`）后才退出。日志默认写入 `<repoRoot>\logs`，stdout/stderr 分会话文件，默认保留最近 20 份；`-LogDirectory` 可改目录。`-StatusAddr 127.0.0.1:6061` 会校验回环后仅通过 `OTONASHI_STATUS_ADDR` 传给 Otonashi；未传时保持配置与既有环境变量不变。`-Config`、`-RenderAddr`、`-GoRenderBin`、`-OtonashiBin`、`-SkipBuild`、`-NoRender` 与原有网页开关均保留；启动前只检测本仓二进制同路径实例与 go-render 端口，报 PID 后退出，不静默强杀任何无关进程，也不打印代理/token。

配置项包括 WS 地址、token、日志级别、请求超时、WS ping 间隔、入站单帧读取上限（`onebot.read_limit`，默认 `16777216` 即 16 MiB，允许 1 B 至 64 MiB，避免库默认 32 KiB 下大图/合并转发断连）、重连初始/最大退避、调试开关（`debug.enabled`，默认 `false`）与回复文本，以及 `dispatch.max_concurrent`（默认 256，允许 1–4096）；`observability.status_addr` 控制只读状态端点（默认空串关闭，见下文）。默认请求超时为 30 秒（QQ 图片上传受外部 Highway 网络影响，10 秒会误报超时）；默认 ping 间隔 20 秒，重连退避为 500ms 至 30s。多群部署时并发上限可按压测结果调高。

`plugins` 配置包含 `masters`（机器人账号 ID → 主人用户 ID 列表）、`allowed_capabilities`、`allow_users/deny_users`、`allow_groups/deny_groups`、`cooldown` 与可选的 `emoji_library_root`/`emoji_library_roots`。默认为空列表、零冷却与空图库；空白名单表示不限制，黑名单优先。配置中账号与用户/群 ID 必须为正数，冷却不能为负数。能力包括 `messages`、`render`、`storage`、`webpage`；`sdk.Context.Store` 只有在插件声明 `storage` 时才注入，未声明时为 `nil`。限制能力时，内置插件必须逐项允许其声明的能力，缺少任一个会导致注册失败并报出插件 ID 与缺失能力：`builtin.system`、`logier.poke`、`logier.emojihub`、`logier.customapi`、`logier.exit`、`logier.hello` 需要 `messages`，`logier.cpmaker` 需要 `messages`、`storage`、`render`，`logier.welcome` 需要 `messages`、`storage`，`logier.jrys`/`logier.sign`/`logier.marry`/`logier.suangua`/`deer.core` 需要 `messages`、`storage`、`render`，`logier.tarot`/`logier.help` 需要 `messages`、`render`，`webpage` 与 `webpage.auto` 需要 `messages`、`webpage`，`webpage.github` 只需要 `messages`，`stats` 需要 `messages`、`render`（不声明 `storage`，只读消费中心采集的计数），`builtin.debug` 需要三者全部。`emoji_library_root` 是默认根，`emoji_library_roots` 把机器人账号 `SelfID` 映射到独立图库根（最多 16 条，键为规范正十进制 int64，值为 YAML 字符串绝对本地目录，唯一空串表示该账号明确无素材）；非空根只接受绝对本地目录（拒绝 UNC/设备路径与前后空格），只在启动且内置插件启用时读取一次，详见 `logier.emojihub` 小节。配置目前在启动时加载，不提供热更新。

### 网页检查三切片（`plugins/webpage`、`plugins/webpage.github` 与 `plugins/webpage.auto`）

`plugins.settings.webpage` 独立配置，默认 `enabled: false`、`master_only: true`。开启后注册三组命令：`#网页截图 <url>`、`#解析网页 <url>`、`#http状态` / `#http状态查询 <url>`。`#解析网页` 先走插件内标准库静态 HTTP 提取（2 MiB 响应上限、8 秒静态子超时、逐跳重定向校验、DNS 全地址校验与固定 IP 拨号），遇到 SPA 特征或静态请求失败再升级到 `go-render` 浏览器；`always_browser_on_parse: true` 可跳过静态路径。静态解析与纯 HTTP 状态在浏览器路径使用 `dom_content_loaded`，截图与 `both` 仍使用两阶段 `load`（先交互、再最多 5 秒等完整加载，超窗后等一帧抢拍），避免正文提取或慢资源被完整加载拖死。显式 `#网页截图` 保持“标题+链接+状态+尺寸”文字加图片，默认 PNG，不受自动切片的 JPEG 默认影响。截图与浏览器解析需要 go-render 启动参数 `-allow-webpage=true`，否则返回明确禁用提示。`allow_private_hosts` 只影响插件静态路径，浏览器路径始终受 go-render 公网 SSRF 策略约束；生产默认 `false`。截图沿用 8 MiB 上限，超限只回文字。`screenshot_timeout_seconds` 默认 15、`max_text_runes` 默认 1500。

`plugins.settings.webpage`、`["webpage.github"]` 与 `["webpage.auto"]` 均支持 `proxy_url`，默认空字符串关闭。需要经本机 Clash Verge 等本地 HTTP 代理出站时填 `http://127.0.0.1:7897`，并同步给 go-render 加 `-webpage-proxy http://127.0.0.1:7897`；插件静态路径复用该代理的受控 `http.Client`，仍逐跳校验域名、端口与内网主机名。畸形代理值 fail-closed，不退化直连。

`plugins.settings["webpage.auto"]` 是同一 webpage 包内的独立插件切片（`AutoPluginID = "webpage.auto"`、`AutoPriority = 5100`），默认 `enabled: false`；它与显式切片共享同一套 SSRF 策略、静态抓取、浏览器解析、格式化与截图尺寸校验，但拥有独立的生命周期、冷却和去重状态。开启后不需要命令前缀：从各 text 段拼接的整条消息中取首个 `http/https` 链接（只处理 text 段，忽略图片 JSON），按空白、ASCII `<>"'` 与中文全角标点划界，剥离 URL 尾部零散标点并按配平规则保留成对括号。`mode` 只接受 `extract` / `screenshot` / `both`，默认 `extract`；`screenshot_format` 默认 `jpeg`，仅接受 `jpeg` / `png`，`screenshot_quality` 默认 85 且限制 1..100，`include_text` 默认 `false`。`mode: screenshot` 默认只发 1 个 `image` 段（首屏 JPEG），不附标题、链接或状态文字；`include_text: true` 才恢复“文字+图片”。非 HTML、主文档 `status_code >= 400` 在自动截图分支视为失败，`reply_errors: false` 时静默。`cooldown_seconds` 默认 15（按账号+群+用户），`dedup_seconds` 默认 60（同群+规范化 URL，去 fragment，0 关闭），主人与普通成员共用去重。`reply_errors` 默认 `false`，网络失败、404/403、非 HTML、私网/域名拦截全部静默；开启后才对合法 URL 的超时、状态码或域名拦截发一句简短失败提示。域名、私网、大小、模式与截图格式/质量配置异常一律 fail-closed，不放行。

`plugins.settings["webpage.github"]` 是同一包内的 GitHub 裸链接切片（`GitHubPluginID = "webpage.github"`、`GitHubPriority = 4600`），默认 `enabled: false`、`master_only: true`，只声明 `messages`，因此不依赖 go-render 或 `webpage` 能力。它只从 text 段识别首个 `github.com/<owner>/<repo>`（支持 `https://`、裸域名、`.git` 后缀及 `/issues/<n>`、`/pull/<n>`），过滤 `topics`/`features` 等非仓库顶层路由；先按与自动切片相同的 SSRF、代理和冷却门控，再静态抓取页面，优先使用页面 `og:image`/`twitter:image:src`，缺失或非 GitHub 图片域时回退 `opengraph.githubassets.com`。图片下载只允许 `github.com`、`githubassets.com`、`githubusercontent.com` 根域及子域，仍叠加管理员 `blocked_domains`，不会拉取第三方或私网图片。成功获取预览图时**只发送 1 个 `image` 段**，不附带 `GitHub：`/`简介：`/`摘要：` 等文字；只有图片地址为空、超限、非 200 或解码失败时，才降级为纯文字摘要，`max_text_runes`（默认 260，0 表示只显示仓库名与简介）和 `include_url`（默认 `false`）仅作用于该降级路径。`dedup_seconds` 默认 60、`reply_errors` 默认 `false`；成功回复后才写群级去重，404/网络失败不占去重窗口。

显式 `#网页截图` / `#解析网页` / `#http状态`、`webpage.github`、`webpage.auto` 与 `rconsole` 的五个被动链接入口都通过公开 `CommandArbiter.ClaimsHigherPriority` 仲裁，不会双回复；`webpage`（37）先接管显式命令，`rconsole`（4500）先接管平台裸链接，GitHub 裸链接归 `webpage.github`（4600），其余普通网页裸链接才由 `webpage.auto`（5100）解析。详细契约与阻断集合见 ADR 0013。

QQ / NapCat 分享卡片的 `json` 段也进入同一条链路：`pluginkit.ExtractJSONCardURLs` / `ExtractCardURLsFromData` 按 `qqdocurl > jumpUrl > url > 标量兜底` 的有界提取（64 KiB payload、深度 16、节点 1024、单 URL 2048 B、最多 32 个候选），拒绝 userinfo、显式端口、非 HTTP(S) 与危险字符。`webpage.github` 与 `webpage.auto` 的 `Accept` 先检查是否含 `json` 段，再用 `ClaimsHigherPriority(eventText)` 让出显式命令；逐个候选 URL 再查 `ClaimsHigherPriority(cardURL)`，平台卡片让给 `rconsole`，GitHub 卡片让给 `webpage.github`，低优先级切片不会补位。候选仍复用原配置/域名/私网/冷却/去重/8 MiB 限制；只有实际回复成功才返回 `AcceptReturn`。原始卡片 JSON 不进入回复或日志。默认随两切片既有 `enabled` 开关生效，无新增必填键。

**三态语义（缺省 / 空值 / 显式 false 或 0）**：YAML 中 `debug.enabled` 缺省与显式 `enabled: false` 等价，都为 `false`；只有显式 `enabled: true` 才开启。整数字段缺省取默认值，显式 `0` 会覆盖默认值并由正数校验拒绝；字符串字段缺省与显式空串都为空，必填校验同样拒绝。`cmd/Otonashi-bench` 的 `-store` 是标准库 `flag.Bool`：标准库无法区分“未设置”与“显式 `-store=false`”，二者等价为 `false`，本实现不引入三态区分；若将来需要区分缺省与显式 false，必须改用指针型解析，而不是在现有 bool 上改变行为。

### 触发统计与指令排行（`plugins/stats`）

计数发生在调度中心，而不是插件里：`internal/plugin` 在规则执行后按三阶段记录结果（规则阶段 / Accept 接管 / 会话延续），成功判定为 `err == nil` 且返回 `sdk.Stop`（Accept 为 `sdk.AcceptReturn`）。只统计“已处理”的指令：`sdk.Next` 让行、权限拒绝、调度冷却、开启去重与配置关闭都不产生触发；权限拒绝与冷却分别进入独立的诊断计数器。事件先做内存聚合，由 30 秒周期任务与停机 Flush 合并进 `yzgo:stats:v1` 命名空间；群事件同时写全局桶与本群桶，私聊只写全局桶，日桶保留 90 天、月桶与累计桶永不过期。停机时在 `store.Close()` 之前完成最后一次 Flush，因此进程内已计数但尚未落盘的增量不会随正常退出丢失。

`plugins/stats` 是该数据的唯一展示面，只读消费 `Provider`，不写任何插件键、不声明 `storage`，因此它不会改变统计口径，也不会与采集链争抢写入。命令：

- `#指令排行`（群内，`PermissionAll`）：本群榜单卡片，可带窗口参数 `total`/`累计`、`month`/`本月`、`day`/`今日` 覆盖配置里的 `window`；`#今日指令排行`、`#本月指令排行`、`#触发排行`、`#功能排行` 是同一规则 ID 的别名，前缀形式直接锁定窗口，私聊使用会提示去群里看。
- `#全局指令统计`（`PermissionMaster`）：全账号累计 / 今日 / 本月与拦截异常（失败、拒绝、冷却），榜单默认今日；带 `累计`/`本月`/`今日` 参数时只切换榜单窗口，四格汇总仍固定展示三个窗口。
- `#指令统计 <关键词>`（`PermissionMaster`）：按插件 ID、插件显示名、规则 ID 与描述做不区分大小写的子串匹配，展示命中条目的窗口触发数与占本窗口比例（保留一位小数）；最多附带 6 条同关键词条目。

`stats` 的 `Priority` 是 `38`，落在显式指令区间：晚于内置文本命令（logier/webpage 的 34–37），早于 `bench`（50）与被动链接切片（`rconsole` 4500、`webpage.github` 4600、`webpage.auto` 5100），所以 `#指令统计 <关键词里带链接>` 会先被本切片接管，不会被 `webpage.auto` 抢走。

卡片版式按真实 Chromium 实测校准：纸张用 `display:flex`、内容区 `flex:1 0 auto`、页脚 `margin-top:auto`，页脚始终贴住纸张底边；高度由 `cardBaseHeight`（344）+ 行数 × `cardRowHeight`（68）拟合，空态与明细卡各有独立基准，`top_n=20` 也不裁切。全 0（累计与当前窗口都为 0）时直接回一句纯文本提示，不再渲染空白大图。

`plugins.settings["stats"]` 的 `enabled`/`master_only`/`top_n`（夹取 3–20，默认 10）/`window`（默认 `day`）/`cooldown_seconds`（默认 3，进程内节流，命中窗口内静默让行）/`show_footnotes` 只影响展示，不影响是否统计。无法渲染时回落到纯文本榜单，信息量按屏幕一屏裁剪。插件的 `cooldown_seconds` 走进程内节流，因此不会出现在引擎的 `cooldown_total` 诊断计数里；引擎侧冷却是调度中心自己的 `sdk.Rule.Cooldown`，两者语义不同。

### 卡片视觉：音无印象色

- 四套主题在 `pkg/plugin/pluginkit/theme.go` 收敛为同一角色体系：冰瓷雾白纸底 `#F6F8FF`/`#F3F5FF`，透白纸张 `rgba(255,255,255,.80)`，雾紫蓝强调 `#7D8FF7`、深字 `#4F5EC7`、淡熏衣紫 `#B8B3FB`，正文深柔靛 `#282E4A`、次级 `#6E779E`；深色系统一为静谧深夜雾靛 `#13162B → #20254A`，高光取星雾银紫 `#94A6FF`、淡熏衣紫 `#D2CBFF`、柔樱紫 `#EBB9DB`。
- `ThemeFreshLight`（`stats`、网易云点歌）、`ThemeMediaLight`（`rconsole` 媒体卡默认）、`ThemeWarmLight`（签到）、`ThemeMysticDark`（运势）只换色，不删变量键、不改布局与尺寸；`deer` 月历/榜单/好友名册、`logier` 老婆/CP/算卦/塔罗/帮助与 `builtin.debug` 的 `#render` 页面同步收拢，塔罗彩虹牌保留原有 `--hue` HSL 渐变。
- 角标 `JournalCornersHTML()` 从五角星改为柔角四瓣花＋微星芒线描，仍是 48×48 viewBox、透明底、零文字、四个 `journal-corner--tl/tr/bl/br`。
- 品牌水印 `OTONASHI` / `by Rukawa` 与 11 条 path 完整保留，仅内星中心 `#e6fff6 → #EEF2FF`；`CoverScrimCSS()` 的 700 px 卡片、20 px 圆角、`2×2`/`3×2` 统计与 `4×1` 页脚几何不变，只调冰瓷雾蓝底色。
- 角色立绘/插画（`help-main.png`、`help-bg.jpg`、`icon.png`、签到本地图库）零改动；`stats` 的 344/68/433/414/455/27 高度模型、`logier` 帮助 3 列/6 组/12 行/1500 px 分页、塔罗彩虹 HSL 与各卡字段契约均不变。

## 离线测试

默认单元测试只监听 `httptest` 分配的本地临时端口，不读取 SnowLuma 配置，也不连接 `127.0.0.1:3001` 或真实 renderer。只有显式设置 `RENDER_INTEGRATION_URL` 时才运行真实渲染联调。

从 `Otonashi` 目录执行统一验证脚本：

```powershell
& ..\scripts\Test-Go.ps1
```

脚本依次检查 `Otonashi`、`go-render`、`bench` 和 `bench/tools/sqlite-diag` 的格式、单元测试、构建与 `vet`，遇到失败立即退出。默认使用 `F:\Work\音无\tools\go\bin\go.exe`，本次运行的 `GOPATH`、`GOMODCACHE`、`GOCACHE`、`GOTMPDIR`、`TEMP/TMP` 均放在 `F:\Work\音无` 下，结束后恢复原有进程环境。可用 `-GoExecutable`、`-CacheRoot` 覆盖路径。系统和用户级 Go 配置未全局迁移，直接调用 Go 时需要自行设置路径。2026-11-17 起，`go build` 不再直接写源码目录，而是写到本轮独占的 `gotmp/build-output/build-<yyyyMMdd-HHmmss>-<8 位随机>`（`go build -o <目录>`，纯库模块自动退回普通 build）；`finally` 只回收这一个目录，校验目标必须是 `build-output` 的直接子目录且父/子级都不是重解析点，不遍历其他目录。回收失败会写入日志并以非零退出，但不会覆盖原生命令的失败码，也不会让失败轮显示 PASS。

2026-11-15，该脚本对四个验证目标的检查全部通过。门禁分两档：`Test-Go.ps1 -Level Fast` 只跑格式、构建与 `vet`（不跑 `go test`，本机热缓存三次实测 29.6s / 38.5s / 30.2s，贴线且受 ~30s 级 IO 停滞影响），用于提交前；不传 `-Level` 或 `-Level Full` 是原有行为（格式、测试、构建、`vet`），用于收口；`Fast` 不接受 `-Race`。需要留存 HEAD、时间和日志时，使用 `scripts/Verify-All.ps1 -Level <Fast|Full>`（默认 Full）；日志写入 `-LogDirectory`（默认 `bench/env/results`，整个目录已被 `.gitignore` 忽略）。`Verify-All.ps1` 独占日志文件，记录仓库绝对路径、完整 HEAD、分支、工作区状态、Level、并行度、Go 工具链、起止时间、耗时、退出码和唯一 PASS/FAIL；子脚本的 `Write-Host` 经 `*>&1` 合并后落盘，失败路径也会写完日志再退出。`scripts/Install-GitHooks.ps1` 会安装 `pre-commit` 与 `pre-push`：提交时检查暂存 Go 文件格式与空白，推送前运行 Fast。本机默认使用 `-Parallelism 1` 降低 Go 包级并行内存；可用参数覆盖。

48 张卡片离线验收使用独立入口（四组：logier 24、deer 12、普通帮助 7、账号帮助 5），导出真实处理器请求，用显式本地 Chromium 渲染，逐张完整解码 PNG、比对尺寸并检查 ≤8 MiB：

~~~powershell
$cardOutput = Join-Path 'F:\Work\音无\verification-logs' ('otonashi-cards-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
& 'F:\Work\音无\音无\scripts\Verify-CardRenders.ps1' -ChromiumPath 'D:\Program Files\Tabbit Browser\Application\Tabbit Browser.exe' -OutputDirectory $cardOutput -GoExecutable 'F:\Work\音无\tools\go\bin\go.exe' -CacheRoot 'F:\Work\音无'
~~~

输出目录必须为空或尚不存在。HEAD、分支、状态的 Git 查询分别检查退出码，HEAD/分支还必须有输出；查询失败立即退出并记录诊断。默认拒绝 dirty，开发用的 `-AllowDirty` 只放行成功查询到的 dirty 状态。此命令不连接 QQ/SnowLuma，也不发送消息。

验收工具的定向测试单独执行；`scripts/card-render-evidence` 没有 Go module，不在四模块 Full 的扫描范围内。直接运行 Go 前需按根 `AGENTS.md` 设置本机工具链与缓存环境：

~~~powershell
& 'F:\Work\音无\音无\scripts\Test-CardRenderGit.ps1' -ChromiumPath 'D:\Program Files\Tabbit Browser\Application\Tabbit Browser.exe' -OutputDirectory (Join-Path $cardOutput 'git-tests') -GoExecutable 'F:\Work\音无\tools\go\bin\go.exe' -CacheRoot 'F:\Work\音无'
Push-Location 'F:\Work\音无\音无\scripts\card-render-evidence'
try { & 'F:\Work\音无\tools\go\bin\go.exe' test -count=1 -p 1 -v main.go main_test.go } finally { Pop-Location }
~~~

Git 回归只向子进程注入故障环境，不修改真实 `.git`；CSV 回归覆盖最终 Flush 才失败以及 Close 失败的错误传播。

假 OneBot WS 服务端覆盖：

- 正确/错误 Bearer 握手；
- 私聊和群 array 消息进入后各产生一次 `send_msg`，目标与固定回复正确；
- 通知、请求、OneBot 心跳事件的最小解码，非消息事件不回复；
- 未知顶层字段容忍，未知消息段类型及 data 保留；string 消息格式被拒绝；
- 合成 echo、message_id、非零 retcode；
- 请求超时后的 pending echo 清理；
- 模拟突然断线后的 pending 清理、指数退避重连和重连后发送。

### 2026-11-13 实测

工作目录：`d:\Toshikoshi_chan\Agent\音无\go-yunzai`。

```powershell
& "G:\ALL WORK\音无\tools\go\bin\go.exe" version
# go version go1.27.4 windows/amd64
```

```powershell
& "G:\ALL WORK\音无\tools\go\bin\go.exe" fmt ./...
& "G:\ALL WORK\音无\tools\go\bin\go.exe" build ./...
& "G:\ALL WORK\音无\tools\go\bin\go.exe" test ./... -count=1
& "G:\ALL WORK\音无\tools\go\bin\go.exe" vet ./...
```

四条命令均退出码 0；`fmt`、`build`、`vet` 无标准输出。测试输出：

```text
?    github.com/trss-yunzai/go-yunzai/cmd/yunzai [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/adapter/onebotv11 0.867s
?    github.com/trss-yunzai/go-yunzai/internal/app [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/config 1.378s
?    github.com/trss-yunzai/go-yunzai/internal/dispatch [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/event [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/message [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/observability [no test files]
?    github.com/trss-yunzai/go-yunzai/plugins/builtin [no test files]
```

额外尝试的 `go test -race ./... -count=1` 未运行：当前环境返回 `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`。没有为此安装额外软件，也不将其记为通过。

默认 `proxy.golang.org` 首次拉取依赖超时；随后仅对命令设置 `$env:GOPROXY="https://goproxy.cn,direct"` 后 `go mod tidy` 成功，未修改全局 Go 环境。

## M1 最小设计约定

- 只实现 Universal WS 上的 `send_msg` 与 `delete_msg`，群和私聊共用 `send_msg`；尚未实现其他 OneBot API。
- 同时支持 WS ping 与 OneBot heartbeat 事件解码；蓝图未规定“连续丢失几次 heartbeat 后主动断开”，M1 未自行增加该策略。
- 重连使用无抖动指数退避；连接稳定达到最大退避时长后，下次退避重置为初始值。
- 单事件内按插件优先级和注册顺序调用规则，不同事件可并发；默认最多 256 个事件同时处理，超过后由适配器读取循环形成背压。`sdk.Stop` 只结束当前插件自己的规则遍历，不会截断后续插件——业务插件若配置了与内置命令相同的文字，必须自己做保留判定（见 `logier.customapi`），不能指望注册顺序或 priority 消除重复回复。
- 插件上下文提供账号、用户、群、消息 ID 和消息类型等统一运行时字段。
- 内置调试插件默认关闭，需在配置中设置 `debug.enabled: true` 才注册；`#render` 和 `#session` 仅主人可用，`#note` 按账号/会话/用户隔离且受 `note_max_bytes` 限制。
- 调试处理器回复固定文本，不回显用户正文；默认文本为 `[Otonashi] M1 调试回复`。
- 调试处理器启用渲染客户端后，主人发送独立的 `#render` 文本消息会渲染固定测试页面并发送 OneBot `image` 段；超过 8 MiB 的 PNG 不发送并回复提示。普通消息仍回复固定文本。
- 停止时先停止接收新事件，再在 `DefaultShutdownTimeout`（5 秒）内等待在途事件；超时后取消剩余处理器并丢弃，未完成的事件可能没有回复。
- `reportSelfMessage=false` 是 SnowLuma 侧配置。离线 fake 不上报自消息；真实配置与行为未在 M1 改动或验证。

## 真实 SnowLuma 验证（2026-11-14）

已确认 `G:\ALL WORK\SnowLuma` 正在监听 `ws://127.0.0.1:3001/`，配置为 Bearer、`array`、Universal。运行 `TestSnowLumaHandshake` 成功，记录为：

```text
真实 SnowLuma WS 握手成功：url=ws://127.0.0.1:3001/ authorization=Bearer *** message_format=array
```

随后通过 SnowLuma 控制台以账号 `2081344177` 调用 `send_private_msg`，向 `1486632609` 发送 `[go-yunzai] 真实联调测试`，返回 `status=ok`、`retcode=0`、`message_id=1077594689`。随后尝试通过控制台账号 `2406354517` 向 `2081344177` 发起入站验证，但该账号当前不在线，SnowLuma 返回 `404 account offline`，因此没有伪称入站通过。没有修改 SnowLuma 配置；临时 Go 联调配置已删除。联调用例仍默认跳过，只有显式提供 `YUNZAI_TEST_ONEBOT_URL` 和 `YUNZAI_TEST_ONEBOT_TOKEN` 才运行，错误输出会脱敏。

## 真实 SnowLuma 入站验证（2026-11-17）

在 2026-11-14 握手与出站基础上，本轮启动了一个受限 Otonashi 实例做真实入站联调：独立 YAML、独立 SQLite、`plugins.allow_users: [1486632609]`、`plugins.allow_groups: []`、`debug.enabled: false`、临时 render 指向不可用的 `127.0.0.1:8099`、只读状态端点 `127.0.0.1:6061`。注意 `allow_users` 只按用户过滤；`allow_groups` 为空表示不限制群，因此该实例并未同时限制授权群。实例 PID 19544，`/healthz` 返回 `{"status":"ok","onebot_connected":true}`，`/status` 显示 15 个插件在线且没有 `debug`；日志没有 `event handler failed`。验证结束后已停止进程（端口 6061 已关闭），并删除临时配置、SQLite、测试二进制与诊断工具。

协议端历史接口（`get_friend_msg_history` / `get_group_msg_history`，机器人 `2081344177`）确认的实际往返如下。时间是 2026-11-17，UTC+8。

私聊（`1486632609`）：

| 时间 | 方向 | message_id | 内容摘要 |
| --- | --- | --- | --- |
| 19:48:11 | 用户 | -1038400920 | `#签到` |
| 19:48:11 | bot | -1086832118 | 签到成功；今日好感 +5；累计好感 5；累计天数 1 天；私聊签到；结尾“（图片暂时不可用：渲染服务暂不可用，请稍后重试。）” |
| 19:48:20 | 用户 | -430016336 | `#logier帮助` |
| 19:48:20 | bot | 47395062 | 完整文字帮助菜单（含 `· #签到 / #打卡`、`· #表情包`、鹿、塔罗；本实例未配置图库素材，因此没有 `· #图片指令`，也没有图库只读快照提示；结尾为渲染降级提示） |

群聊（`975187093`）：

| 时间 | 方向 | message_id | 内容摘要 |
| --- | --- | --- | --- |
| 19:47:44 | 用户 | 1510698680 | `早上好` |
| 19:47:45 | bot | 284394743 | 离线问候 `早上好，吃过早餐再出发，今天也要顺利。` + `现在是晚上，记得按自己的作息来。` |
| 19:48:38 | 用户 | 724154071 | `#logier帮助` |
| 19:48:39 | bot | 1367127130 | 群聊帮助菜单（含 `marry / 今日老婆`、`今日CP`、`鹿榜 / 戒鹿榜`、`进退群通知`，与私聊菜单不同） |
| 19:52:03 | 用户 | -1539546477 | `#logier帮助` |
| 19:52:03 | bot | 1872763092 | 同一份群聊帮助菜单 |

同一窗口内，用户 `2447761484` 于 19:51:20 发送 `#logier帮助` 没有得到任何回复（19:51:20–19:52:03 无 bot 消息；19:52:03 的回复紧邻授权用户 `1486632609` 的 `#logier帮助`，不是对该负向控制的回复），符合 `allow_users` 只放行 `1486632609` 的配置。这条负向证据只说明群聊事件按用户过滤，不说明群被限制；`allow_groups` 为空时，同一授权用户在其他群仍可能触发回复。

渲染计数为 `requests_total=4`、`failures_total=4`、`fallbacks_total=4`，与“私聊签到 1 + 私聊帮助 1 + 群聊帮助 2”逐条吻合。三次帮助和一次签到都走了文字降级，回复带“图片暂时不可用：渲染服务暂不可用，请稍后重试。”的说明；该实例 render 指向死端口，go-render 没有在该实例启动，因此旧实例的图片卡片路径没有真实验证，只验证了失败降级。标准 Chrome/Edge 的 `Application` 路径在本机确实不存在，但 `C:\Program Files (x86)\Microsoft\EdgeCore\157.0.4341.46\msedge.exe` 与 `F:\Program Files\Tabbit Browser\Application\Tabbit Browser.exe` 可用；本轮收尾已用真实 Edge 157 与 Tabbit 离线渲染当前签到/帮助卡片（32 例 logier + 8 例 help，全部 PASS，证据 `verification-logs/liveprobe-fix-livescope-20261117/browser/`），但这不等于旧 SnowLuma 实例的在线图片链路通过。

签到持久化：只读查询临时 `live.sqlite` 的 `yzgo:logier.sign:v1`，只有一行 `sign:user:2081344177:1486632609 = {"favor":5,"days":1,"last_date":"2026-11-17","last_gain":5}`，没有 `sign:group:*` 行。它只能证明该实例内的首次私聊签到成功，不能证明真实重复签到通过；群聊没有可见的签到记录，但也不能据此断言群签到一定没有到达实例。真实重复签到必须在同一新测试实例、同一临时数据库中连续签到两次并观察第二次回复与存储值。

不一致登记：原计划六项是私聊首次 `#签到`、私聊 `早上好`、私聊重复 `#签到`、群 `早上好`、群 `#签到`、私聊 `#logier帮助`；协议端快照实际观察到私聊签到 1 次、私聊帮助 1 次、群早上好 1 次，以及两次计划外群帮助。未观察到的是私聊 `早上好`、私聊重复 `#签到`、群 `#签到` 三项，不是“只缺第六条”。渲染计数与观察到的五条命令吻合，但历史窗口、计数和单行存储都不能证明未观察项“一定没有到达实例”；正确结论是“本快照未检索到，不计为通过”。客户端实际展示仍未逐条截图确认：上表所有 message_id 只证明协议端已发送/已记录，不证明用户 QQ 客户端当时的渲染效果。

离线回归补充：新增 `internal/app/default_assembly_test.go`，以真实 `config.Load` → `app.New`、假 OneBot、临时 SQLite、受控 render 与临时素材夹具覆盖默认产品装配，包括问候与 `customapi` 重名不双发、账号素材隔离、帮助与可用命令一致、签到存储复用、渲染失败文本降级；全部用 `DeliveredCount` + `WaitContext` 做排空屏障，不使用固定 sleep，并用三例变异做负向验证。该测试不读取 SnowLuma 配置、不连接真实网络；真实发送入口 `cmd/liveprobe` 需要显式 `-enable-live-send` 和固定目标，`go test` 不会自动触发；该入口已在本轮修复：预检 `get_login_info` 的 `retcode=0` 与精确 `data.user_id`、`get_status` 的 `retcode=0` 与严格 `data.online=true` 任一失败即 exit=2 且发送 0 次，响应只接受与请求 echo 相同的帧，`data` 不再展平覆盖顶层，发送回执 `message_id` 缺失/畸形时标记 `incomplete` 且 exit=1、不伪造 0。另有 `cmd/livescope`（`-enable-live-scope` + 固定配置）在 dispatcher 层同时限制授权用户与授权群，其他用户、其他群、错误账号和 notice 不进入插件处理。

## 插件 SDK 基础阶段（2026-11-14）

新增 `pkg/plugin/sdk` 稳定契约和 `internal/plugin.Manager`。插件现在可以声明描述信息、优先级、事件规则、能力和生命周期；核心按优先级稳定执行规则，插件错误会被记录并隔离，启动失败会回滚已启动插件，停止按逆序执行。策略层支持能力白名单、用户/群黑白名单、全局冷却和规则级冷却覆盖，运行时上下文提供统一账号、用户、群和消息字段。内置调试处理器已通过 SDK 插件路径注册，原有 OneBot 离线闭环和 `#render` 图片闭环保持通过。

### 会话与回复

调用 `Manager.Start(ctx)` 成功后才接收事件；未启动、启动未完成或停止期间的事件会被忽略。`sdk.Context.Reply` 根据当前事件向私聊用户或群发送消息，校验目标，并返回发送结果或错误。

处理器可以调用 `c.Session.Set(timeout, handler)` 等待同一范围内的下一条消息，调用 `Clear()` 取消等待。范围包含插件、账号、用户、群和消息类型；每个范围最多保留一个等待回调，重复设置会替换原回调。超时必须大于零，到期后静默清除；收到下一条通过主体策略检查的消息时先取出回调，最多执行一次。所有会话先于 accept 和普通规则执行；会话返回 `sdk.Stop` 时跳过该插件本次事件的 accept 和普通规则，返回 `sdk.Next` 则继续，其他插件照常执行。会话回调出错时记录错误并继续后续阶段。

```go
err := c.Session.Set(30*time.Second, func(ctx context.Context, next *sdk.Context) (sdk.Result, error) {
    _, err := next.Reply(ctx, sdk.Segment{
        Type: "text", Data: map[string]any{"text": "已收到下一条消息"},
    })
    return sdk.Stop, err
})
```

会话仅存于内存，停止或重启会丢弃；停止后保存的旧会话对象调用 `Set` 返回 `sdk.ErrNotRunning`。内置 `#session` 命令会提示在 30 秒内发送下一条消息，成功后回复 `[Otonashi] 会话验证完成`；第三条消息恢复普通调试回复。私聊和群聊的完整对话已通过离线 WebSocket 测试。

### 消息段构造器与撤回（2026-11-15）

`internal/message` 与 `pkg/plugin/sdk` 对称提供 `At(userID)`、`AtAll()`、`Reply(messageID)`、`Face(id)`，按 OneBot v11 array 段把 `qq`/`id` 编成字符串；每次调用都新建 `Data` map，改一个段不会污染另一个。SDK 与内部实现的编码由 `TestSegmentConstructorsMatchCoreEncoding` 双向锁定。

撤回走新增的 `delete_msg`：适配器 `DeleteMessage` 复用统一 `call` 的 echo 配对、请求超时清理与 `*APIError` 分类，非正 `message_id` 在本地直接拒绝。插件侧用 `c.Recall(ctx, messageID)` 或 `c.Sender.DeleteMessage`。撤回是破坏性动作，插件必须声明 `messages` 能力，否则返回 `sdk.ErrCapabilityRequired`；插件停止/卸载后再调用返回 `sdk.ErrNotRunning`。`SendMessage` 同样受运行代次校验，但不做逐调用能力门控（保持既有插件行为），取舍记录在 ADR 0008。

### 只读查询与安全 HTML 模板（阶段七 Batch 3）

插件查询走独立的 `sdk.Querier`，而不是往 `sdk.Sender` 加方法：既有 `Sender` 实现者无需改动。`c.Query` 与 `task.Query` 始终非 nil，提供：

- `GetLoginInfo(ctx)` → `get_login_info`，返回 `sdk.LoginInfo{UserID, Nickname}`；
- `GetMessage(ctx, messageID)` → `get_msg`，返回 `sdk.MessageRecord{MessageID, MessageType, UserID, GroupID, Sender, Message []Segment, Time}`；`messageID` 必须为正；
- `GetGroupMemberInfo(ctx, groupID, userID)` → `get_group_member_info`，返回 `sdk.GroupMemberInfo{GroupID, UserID, Nickname, Card, Role}`；群号与用户号必须为正。

群成员列表是**可选扩展**，不修改 `sdk.Querier`（ADR 0011）：`sdk.GroupMemberLister` 提供 `GetGroupMemberList(ctx, groupID)` → `get_group_member_list`，返回 `[]sdk.GroupMemberInfo`。插件用公开 SDK 类型断言使用：

```go
if lister, ok := c.Query.(sdk.GroupMemberLister); ok {
    members, err := lister.GetGroupMemberList(ctx, groupID)
}
```

`c.Query` 与 `task.Query` 始终实现该扩展，所以断言不会因为后端不支持而失败；后端只实现原三个方法时调用返回 `sdk.ErrQueryUnavailable`。合法空数组返回非 nil 空切片 + nil 错误；缺失 `data`、`null`、非数组、字段类型错误分别给出不含成员内容的诊断。返回切片是副本，插件改写不会污染后端或下一次调用。

查询要求插件声明 `messages` 能力，未声明返回 `sdk.ErrCapabilityRequired`；插件停止/卸载后返回 `sdk.ErrNotRunning`；核心未注入查询后端时返回 `sdk.ErrQueryUnavailable`。门控顺序对可选列表同样生效，非正群号在本地拒绝、不发请求。`GetMessage` 的消息段在交给插件前已深拷贝。四个动作只做了离线 fake WS 往返，尚无真实账号端到端验证。

页面生成使用 `sdk.RenderHTMLTemplate(name, tmplText, data)`，强制走 `html/template` 的上下文自动转义；空模板名/内容被拒绝，缺字段报错而不是渲染 `<no value>`。`plugins/builtin/debug_plugin.go` 的纯 SDK `#render` 是模板绑定范例，`<script>alert(1)</script>` 会输出为 `&lt;script&gt;...`。模板本身仍视为可信代码，只有数据被转义；完整决策见 ADR 0009。

### 后台任务与停止

插件在 `Register` 中通过 `Router.Task` 注册任务，任务 ID 在同一插件中必须唯一，间隔不能为负数，处理函数不能为空。例如：

```go
func (p *ExamplePlugin) Register(r sdk.Router) error {
    return r.Task(sdk.Task{ID: "poll", Every: time.Minute},
        func(ctx context.Context, task *sdk.TaskContext) error {
            return p.poll(ctx)
        })
}
```

`Every == 0` 表示启动后在后台执行一次；大于零时首次执行等待一个间隔，之后按固定间隔串行执行，同一任务不会重叠。不同任务可以并发。任务只在所有插件启动成功后启动，重复 `Start` 不会重复启动任务。周期任务出错或 panic 会记录错误并等待后续执行；规则、会话和启动/停止回调中的 panic 也会被隔离，不输出 panic 内容。

`Stop` 先取消运行中的事件处理与任务、清除等待会话，等待工作结束后逆序调用插件停止回调。重复或并发停止共用同一次清理；没有传入期限时默认等待 5 秒。应用在 OneBot 停止后取消运行上下文，并为插件停止与事件分发排空共用 5 秒期限。

整体停止超时会返回错误，清理仍在后台继续；结束前禁止重新启动或注册插件，后续可再次 `Stop` 等待完成。处理器、任务和生命周期回调必须主动响应 context 取消，框架无法强制终止忽略取消的 Go 代码；生命周期变更串行执行，尚未返回的启动回调也会延迟并发停止。任务目前不支持 cron、持久化或停机期间的补偿执行。

新增测试覆盖会话替换/清除/过期/隔离/并发单次消费、后台任务取消与重启、周期任务失败和 panic 恢复、任务不重叠、启动失败回滚、停止超时与并发停止，以及私聊/群聊对话和应用退出。

### 角色权限与 accept

规则可设置 `Permission: sdk.PermissionMaster`、`PermissionOwner`、`PermissionAdmin` 或 `PermissionAll`，留空也表示允许所有主体。主人只由对应账号的 `plugins.masters` 配置授予，并绕过规则角色限制；群主和管理员来自协议事件的 `sender.role`，未知角色或身份不一致不会被提升权限。`c.Permissions` 提供 `IsMaster/IsOwner/IsAdmin`，群主也具有管理员标记。

拒绝时沿用旧核心的“暂无权限，只有主人/群主/管理员才能操作”文案，并结束当前事件。旧核心在私聊中不应用 `owner/admin` 限制，这里保留该行为；仅群可用的功能应匹配 `message.group`。`master` 在私聊和群中都检查。规则权限只作用于普通规则；accept 和会话回调如需限制，应自行检查 `c.Permissions`。

插件可在 `Register` 中调用一次 `r.Accept(func(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) { ... })`。事件先通过主体策略，再按优先级处理待定会话，之后进入 accept 阶段，最后匹配普通规则。`Descriptor.Events` 会过滤该插件收到的事件；未声明则接收全部类型。

| accept 返回值 | 后续行为 |
| --- | --- |
| `sdk.AcceptNextPlugin` | 执行下一个插件的 accept |
| `sdk.AcceptBreak` | 跳过剩余 accept，进入所有未跳过插件的普通规则 |
| `sdk.AcceptReturn` | 立即结束整个事件 |

accept 出错、panic 或返回非法值会记录错误并继续其他插件，不会终止进程。普通规则的 `sdk.Stop` 仍仅跳过当前插件剩余规则；与旧 JS 全事件短路的差异保留在后续兼容验证范围内。

规则与 `Descriptor.Events` 使用 `<post_type>` 或 `<post_type>.<sub_kind>` 事件串，可再加第三段 `<sub_type>`：消息为 `message.group` / `message.private`，非消息为 `notice.group_increase`、`request.friend`、`meta_event.heartbeat` 等（`sub_kind` 依次取 `notice_type` / `request_type` / `meta_event_type`）。空串匹配所有事件。`Rule.Pattern` 只对 message 事件生效，作用于文本段拼接结果；notice/request/meta_event 没有文本段，带 Pattern 的规则不会因空串而误命中。非消息事件不会消费 `Session` 会话，会话等待只由同一账号/用户/群的下一条 message 事件触发。

### 运行时加载和卸载

启动前使用 `Manager.Register`；应用运行后使用 `application.LoadPlugin(ctx, pluginInstance)`、`application.UnloadPlugin(ctx, pluginID)`，内部对应 `Manager.Load/Unload`。接口接收已构造的 Go 插件实例，提供进程内动态启停；尚不包含磁盘插件发现、原生动态库载入或 JS 宿主。

加载时执行描述和规则校验、能力策略及启动回调，成功后才参与事件处理并启动任务。加载请求结束后的 context 取消不会停止已成功加载的插件；其存活期归应用管理。加载失败不会影响已有插件，启动回调成功后发生取消会调用停止回调回滚；启动回调本身失败时应自行释放其部分初始化资源。

卸载先阻止新的回调，再取消该插件的处理器和任务、清除会话，等待正在执行的工作退出后调用一次停止回调，并清除冷却记录和注册项。卸载不存在的 ID 可重复执行。卸载超时后仍继续清理，同名 ID 在清理结束前不可重新加载，其他插件仍可处理事件或加载；旧事件快照和旧会话对象无法唤起已卸载的实例。整体停止会接管未完成的清理，停止回调不会重复执行。

生命周期接口应由应用控制路径调用；生命周期回调不能同步重入这些接口，处理器也不应同步等待自身卸载，避免等待自身退出。上述角色、accept、动态启停、失败回滚与并发停止路径均已纳入普通测试；`-race` 仍待 C 编译器环境具备后验证。

## go-render 接入

核心组合根创建、持有并关闭 `internal/render.Client`。默认连接 `http://127.0.0.1:8080`，调用 `POST /v1/render`，成功响应必须是可解码的 `image/png`。

- `render.timeout` 是单次 HTTP 尝试的超时；重试和退避时间另计，调用方可通过 context 限制总期限。请求未指定 `timeout_ms` 时由客户端超时推导。
- `render.max_retries` 是首次请求之外的额外重试次数。仅超时、连接失败、429 和 5xx 可重试，退避按 `retry_backoff` 指数增长；400/413 参数错误和坏 PNG 不重试。
- 默认最多 4 个并发调用，等待并发名额可被取消；PNG 响应上限为 32MiB。
- `render.auth_token` 可选；非空时每次 `POST /v1/render` 自动附带 `Authorization: Bearer <token>`，必须与服务端 `-auth-token` 一致。401 归为 `unauthorized`，不参与重试，降级文本提示检查 `auth_token` 配置。
- 错误分为 `timeout`、`unavailable`、`unauthorized`、`invalid_argument`、`invalid_image`，保留服务端 code、HTTP 状态、尝试次数和底层错误。
- `RenderWithFallback` 在失败时返回不含内部细节的可读中文文本，同时保留 `Err` 供调用方记录。
- 业务插件依赖 `render.Renderer` 最小接口；渲染成功的 PNG 通过 `base64://` 内联编码为 OneBot 图片段，失败时发送可读的降级文本。

假 HTTP 服务测试覆盖成功、客户端超时、服务端 504、重试后成功、持续 5xx、400 不重试、非法 PNG、服务未启动、并发上限、本地参数校验和文本降级。

### 真实 go-render 联调

使用本机已有 Chrome 启动隔离服务：

```powershell
$env:CHROMIUM_PATH="C:\Program Files\Google\Chrome\Application\chrome.exe"
& "G:\ALL WORK\音无\tools\go\bin\go.exe" run ./cmd/renderer -addr 127.0.0.1:18080 -concurrency 1 -queue-size 2 -max-timeout 30s
```

随后在 `go-yunzai` 执行：

```powershell
$env:RENDER_INTEGRATION_URL="http://127.0.0.1:18080"
& "G:\ALL WORK\音无\tools\go\bin\go.exe" test ./internal/render -run TestRenderIntegration -v -count=1 -timeout=60s
```

实际输出：

```text
=== RUN   TestRenderIntegration
    integration_test.go:48: real render succeeded: elapsed=564.5207ms elapsed_ms=564 bytes=5577 dimensions=640x400 sha256=1681A662C0C9C67B2840FE20B9D9F21DB5EDB4B78ADB400496059A87D73E0B34
--- PASS: TestRenderIntegration (0.56s)
PASS
ok      github.com/trss-yunzai/go-yunzai/internal/render 1.218s
```

服务端同次请求记录为 `status=200 duration_ms=557`。这是单次联调，不是 P50/P95 性能结论。联调后已停止本次后台服务，确认 `18080` 无剩余监听，也未发现本次 headless Chrome 进程残留。

### 渲染接入阶段验证

```powershell
& "G:\ALL WORK\音无\tools\go\bin\go.exe" fmt ./...
& "G:\ALL WORK\音无\tools\go\bin\go.exe" build ./...
& "G:\ALL WORK\音无\tools\go\bin\go.exe" test ./... -count=1
& "G:\ALL WORK\音无\tools\go\bin\go.exe" vet ./...
```

均退出码 0。完整测试输出（真实联调用例在未设置环境变量时跳过）：

```text
?    github.com/trss-yunzai/go-yunzai/cmd/yunzai [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/adapter/onebotv11 0.853s
ok   github.com/trss-yunzai/go-yunzai/internal/app 1.846s
ok   github.com/trss-yunzai/go-yunzai/internal/config 1.356s
?    github.com/trss-yunzai/go-yunzai/internal/dispatch [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/event [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/message [no test files]
?    github.com/trss-yunzai/go-yunzai/internal/observability [no test files]
ok   github.com/trss-yunzai/go-yunzai/internal/render 1.827s
?    github.com/trss-yunzai/go-yunzai/plugins/builtin [no test files]
```

## M4 B1：首批插件与回复目标（2026-11-16）

### SDK：notice 回复与引用目标

OneBot v11 的 `notice` 事件没有 `message_type`，只有 `group_id`/`user_id`。`sdk.Context.Reply` 现在在 `MessageType == ""` 时按 `GroupID > 0` 优先推断群聊、否则按 `UserID > 0` 推断私聊；两者皆无仍报错。显式的 `private`/`group` 校验和原有错误语义不变。`sdk.ReplyTargetID(evt)` 从首个 `reply` 段提取正整数消息 ID，兼容 `string`、`int`、`int64`、`float64` 与 `json.Number`，缺失、非正数、小数或非法字符串返回 `(0, false)`。该符号登记为 `stable`。

`get_msg` 的 `message` 先按 `json.RawMessage` 读取，去空白后必须以 `[` 开头；字符串、`null`、对象或缺失字段返回 `get_msg requires array message (got string|null|object|missing field)`，错误只描述形状，不回显消息正文。

`bench-gate` 在 `missing_replies` 之外新增 `missing_text_replies <= max_missing` 检查；`cmd/bench-gate` 拆出 `run(args, stdout, stderr) int`，退出码固定为 `0` 通过、`1` 门禁不达标、`2` 参数/文件/schema 错误，并覆盖阈值 flag 覆盖。归档 v2 证据仍为 PASS。

### `plugins/system`（`builtin.system`）

- `#撤回` / `撤回` 仅对 `message` 生效。规则不声明 `PermissionMaster`，避免框架向普通群员回“权限不足”；处理器内非主人直接 `sdk.Next` 静默放行。
- 主人触发时只处理**存在引用目标**的事件：先撤回被引用消息，再撤回命令消息本身；单发 `#撤回` 不删除任何消息，避免误删无关消息。两次撤回都会尝试，适配器报错时返回聚合错误由核心记录，不会崩溃。
- `#状态` / `#统计` 通过构造注入读取应用现有计数器（不 HTTP 自调、不扫存储）。主人收到 `—— Otonashi Status ——` 面板，包含运行时长、`runtime.Version` 与 `GOOS/GOARCH`、`HeapAlloc` MiB、OneBot 连接/断开计数、Dispatcher `delivered/dropped/queue_depth`、运行插件数。
- 非主人只收到 `Otonashi 在线；当前会话：群 <id>` 或 `Otonashi 在线；当前会话：私聊 <id>`，不暴露主机架构、内存或全局指标。
- 应用默认挂载；`app.Options.DisableBuiltinPlugins` 可排除 `builtin.system` 与全部 `logier.*` 业务插件（含 `logier.hello`、`logier.cpmaker`、`logier.help`、`logier.welcome`、`logier.exit`），`Otonashi-bench` 固定使用该开关保持基准规则集纯净。

### `plugins/logier`（`logier.poke`）

- 订阅 `notice.notify.poke`；仅当 `SelfID > 0` 且 `TargetID == SelfID` 时响应。群里 A 戳 B 会立即 `sdk.Next`，不误回复。
- `plugins.settings["logier.poke"]` 分层配置：`enabled`（默认 `true`）、`emoji_rate`（默认 `0.7`，越界钳制到 `[0,1]`）、`category`（默认 `default`）。每个事件读取新的 `ConfigView`，热更新在下一次戳一戳生效。
- 分支：未注入文本源、或 `Rand() < emoji_rate` 时走表情；否则走文本。文本源报错或返回空串自动回退表情；表情源失败回退固定短文本 `[logier] 戳一戳表情暂时不可用`。
- `Options.Rand` 默认使用并发安全的 `math/rand`；`Options.Emoji`/`Options.Text` 可注入 fake，测试不访问公网。默认表情源是确定性的 96×96 PNG 占位图（`base64://` 图片段），不下载外链。
- 普通 app 的图库装配有两层：仅 `plugins.emoji_library_root` 时，同一份只读 `EmojiLibrary` 快照注入 poke、emojihub 与 customapi；配置 `plugins.emoji_library_roots` 后，启动期构造账号表，每个事件按 `c.Event.SelfID` 只解析一次 provider（显式空映射返回权威“无素材”，未映射账号才回落默认根）。poke 按分层 `category`（默认 `default`）取图，缺少 `default` 或取图失败时回退固定文本，绝不把占位图冒充图库图片；customapi 只用当前账号快照里 `commands[].category` 指向的分类；整库加载失败会在协议流量前报错，不会带病启动。相同规范化根共享同一不可变快照；所有实际加载快照的原始图片字节合计 ≤64 MiB（默认根计入），更新素材需重启。
- `sendEmoji` 不再只检查段类型：provider 返回的段必须是最小 `base64://` 内联图片，并通过与 emojihub 相同的完整解码/8 MiB/单边 4096/8 Mi 像素/GIF 64 帧边界；文本段、远程 URL、`file://`、坏 base64、仅 PNG 头等一律回退 `[logier] 戳一戳表情暂时不可用`，不透传不可信来源。
- 群戳与私聊戳都依赖上面修复后的 `c.Reply` 送达；fake OneBot WebSocket 已覆盖两种会话与目标过滤。真实 GPT 与在线图源尚未接线；编译进二进制的默认占位图仍无真实素材，可选本地图库必须由运维显式配置。

## M4 B2：公开渲染契约与 logier 业务插件（2026-11-16）

新增或修改插件前先读 `docs/plugin-development.md`：声明/能力/生命周期、KV 键与配置分层、卡片与缓存预算、测试分层（含真实浏览器几何）、性能 harness 口径与提交证据规则都在那里；它与 ADR 0004/0010 冲突时以 ADR 为准。

### SDK：`Renderer` 与段构造器

- `sdk.Renderer` 只有两个方法：`Render(ctx, RenderRequest) (RenderImage, error)` 与 `RenderWithFallback(ctx, RenderRequest) RenderOutcome`。请求/结果只描述 HTML、视口、等待条件与 PNG 字节，HTTP URL、鉴权 token、重试与错误码全部留在 `internal/render`。新增 `ErrRenderUnavailable`、`ErrRenderImageTooLarge` 与上限 `MaxRenderImageBytes = 8 MiB`（base64 后约 11 MiB）。
- SDK 新增 `sdk.WaitDocumentStable`（精确等待字体、`<img>` 解码、CSS 背景图与双 rAF）与 `sdk.HTMLTemplate`/`ParseHTMLTemplate`/`Render`；`RenderHTMLTemplate` 保留为 parse+render 便捷函数，旧调用方不受影响。logier 用它预解析七个固定模板并切换卡片等待条件，见性能批次小节。
- `Context.Render` 与 `TaskContext.Render` 永远非 nil，调用前按固定顺序门控：运行代次失效 → `ErrNotRunning`；描述符未声明 `sdk.CapabilityRender` → `ErrCapabilityRequired`；核心未注入后端 → `ErrRenderUnavailable`。成功后 PNG 超过上限返回 `ErrRenderImageTooLarge`；返回的 `Data` 是副本，插件改写不会污染后端或下一次调用。
- 渲染失败是正常路径：`RenderWithFallback` 要么给图片，要么给可读中文文案（沿用渲染客户端的分类文案，门控失败时由 SDK 合成），插件只需判断 `outcome.Image != nil`。业务插件因此完全不 import `internal/*`。
- `internal/app` 的 `pluginRenderer` 把 `renderclient.Client` 桥接成 `sdk.Renderer`；`internal/plugin` 的 `scopedRenderer` 负责三层门控与上限判定。同类模板见 ADR 0010。
- `sdk.Text(string)` 与 `sdk.ImagePNG([]byte)` 与 `internal/message` 的同名构造器逐字段一致，`TestSegmentConstructorsMatchCoreEncoding` 互锁；`plugins/system`、`plugins/logier`（含默认占位与可选图库表情源）与核心权限拒绝回复都已改用它。

### `plugins/logier`（`logier.jrys`）

- 规则：`^#?(今日运势|运势)$` 抽签，`^#?(悔签|重新抽取运势)$` 悔签；只对 `message` 生效，声明 `messages`、`storage`、`render`。
- 状态按 `AccountID + UserID` 存于 `c.Store`（`fortune:<account>:<user>`，JSON 含 `date`/`index`/`re_drawn`），以 `Now()` 的本地日期 `YYYY-MM-DD` 为界：
  - 今日无记录（或记录跨日）→ 抽新签并保存，提示“今日运势已测算”（悔签首次则“今日首签已测算”）；
  - 今日已有记录 → 复用原签，提示“今日已测算，签文保持不变”；
  - 悔签在今日仅一次：`re_drawn=false` 时重抽并尽量避开原签，提示“异象骤生，运势已改”；`re_drawn=true` 时保留当前签，提示“今日已悔过签，签文保持不变”。
- 同账号同用户的读取、日期/额度判断、抽取与保存由引用计数按键锁串行化，跨群及群私聊并发不会重复首签或重复悔签；锁在最后一个等待者离开后回收，渲染和发送不持锁。
- `FortuneOptions.Now`/`Rand` 可注入；默认 `time.Now` 与并发安全的 `math/rand`。内置 11 条中文签文（吉凶等级、星级、宜、忌、签语），零外部文件与网络。
- 卡片用 `sdk.RenderHTMLTemplate` 绑定纯内联 CSS 模板（480×700、2x、`document_stable`），不引用任何外网字体或图片，图片只经 Go 校验后内联；昵称/群名片经上下文转义。群聊回复为 `At + 图片`，私聊只有图片。插画可选：`FortuneOptions.Illustration` 未注入时使用内置图，注入后按 `logier.illustration` 读取本地素材或已启用的远程图源，作为卡片最底层背景，详见 `docs/logier-illustration-2026-11-17.md`。
- 渲染不可用、超时、返回错误或 PNG 超限时自动降级为纯文本（含昵称、日期、状态、吉凶、星级、宜忌、签语与降级说明）；存储不可用返回“运势记录暂时不可用，请稍后重试。”，不崩溃。`plugins.settings["logier.jrys"].enabled` 默认 `true`，`false` 时静默 `sdk.Next`。

### `plugins/logier`（`logier.sign`）

- 签到在状态更新与寄语选择后并行准备插画和头像，收齐后出图；插画失败只保留主题渐变与手账边框，头像失败回退首字占位。默认仍不联网，注入 provider 需支持并发与取消，详见 `docs/logier-illustration-2026-11-17.md` §6/§7。
- 规则：`^#?(今日)?(签到|打卡)$`，只对 `message` 生效，声明 `messages`、`storage`、`render`。
- 个人状态按 `AccountID + UserID` 存于 `sign:user:<account>:<user>`（`favor`、`days`、`last_date`、`last_gain`）：当日首次 `gain = 1..10`，`favor += gain`、`days += 1`；当日重复不加分、不加天数，只提示“今日已签到”并回显当日已获得的增量。
- 群榜单按 `AccountID + GroupID` 存于 `sign:group:<account>:<group>`（`userID -> favor`），按 `favor` 降序、同分按 `userID` 升序稳定排序，名次确定可测。读-改-写由插件内互斥锁保护：直接并发调用也不会丢成员；私聊不读写群榜单，卡片显示“私聊签到”。
- `SignOptions.Now`/`RandIntn` 可注入；`QuoteProvider` 可选，返回 error 或空串时回退内置 11 条离线中文寄语，默认绝不访问 `hitokoto.cn` 等外网。时段问候按 `Now().Hour()` 分清晨（5–8）、上午（9–11）、中午（12–13）、下午（14–17）、夜晚（其余）。
- 卡片按原版 `Sign.js` 复刻：800 px 白底 12 px 圆角、135° `#f0f8ff`→`#cce7ff` 渐变头栏、80 px 圆形头像（默认首字占位；仅在 `logier.illustration` 同时启用 `remote_enabled` 与 `avatar_enabled` 时由 Go 校验并内联 QQ 头像，渲染器仍禁网）、19 px 蓝色问候/昵称、15 px 灰色签到行、居中 20 px `2026/11/17` 形式日期、760×428 圆角插画（默认内置，可选经 `logier.illustration` 配置本地/远程图源，见 `docs/logier-illustration-2026-11-17.md`）、灰色斜体引号寄语、`#f8f9fa` 底栏“当前好感度：X，当前群排名：第Y位”与蓝色数值。短昵称 720 CSS px、超过 20 rune 的长昵称 780 px 是内容放得下时的下限；`#ready{height:100vh;min-height:720px}`，页脚绝对贴底。**2026-11-18 起卡片高度按内容推导**（头栏行数 + 图片声明高度 + 寄语行数 + 底栏，不足时向上取整再加 8 px）：760×620 的图得到 920 px、长寄语 795 px、高图加长寄语加长昵称 1029 px。**第二轮把 ASCII 宽度从 0.6em 改为保守 1em**：300 个 `W` 的长寄语按 6 行计算、卡高 842 px，800×795 视口中底栏从被压 25.98 px 变为留 21.02 px；中英混排 4 行；默认中文卡与四张旧卡像素不变。图片盒高固定 428..620，源图比例超出时 `object-fit:cover` 会真实裁切，真实浏览器几何测试按声明高度与自然比例显式核算裁切比例，不把带内豁免写成“任意比例都不裁切”。重复签到、私聊只显示好感、长昵称换行均用真实数据，不硬编码参考图数值；超过 72 个字符的寄语使用紧凑排版并保留完整文字。渲染失败或超限降级为纯文本。群榜单读写失败均只隐藏名次（“群排名暂不可用”），个人签到仍然成功；存储恢复后的重复签到会补齐群榜，不重复增加好感或天数。
- `plugins.settings["logier.sign"].enabled` 默认 `true`，热更新在下一次事件生效。

### `plugins/logier`（`logier.marry`）

- 规则：`^(#|/)?(今日老婆|marry)$`，只对 `message` 生效，声明 `messages`、`storage`、`render`；私聊不查询、不读写状态，回复“今日老婆只能在群里使用哦~”。
- 状态按 `AccountID + GroupID + UserID` 存于 `marry:<account>:<group>:<user>`，JSON 只保存 `date`、`member_id`、`member_name`、`verse` 索引，不持久化整个群成员列表。以 `Now()` 的本地日期 `YYYY-MM-DD` 为界：同日有效记录直接复用（不再查询群成员，登记为相对原版的明确改善）；跨日重新抽取并覆盖旧记录；损坏或字段缺失的记录按“无记录”处理，下一次成功抽取会修复。
- 成员筛选：跳过非正 `user_id`、请求者本人与机器人账号，按 `user_id` 去重后升序排序，再由注入的 `Rand` 取值；不引入原版历史硬编码的 `2854196310` 排除规则。没有互斥配对、双方绑定或唯一性要求，多人可以选中同一成员。
- 同账号同群同请求者的读取、日期判断、群成员查询、抽取与保存由引用计数按键锁串行化；锁在最后一个等待者离开后回收，渲染和发送不持锁。并发请求只会产生一个当天结果，后续请求直接复用。
- 查询失败回复“群成员列表暂时不可用，请稍后重试。”；无候选回复“群里暂时没有可抽取的成员，晚点再试试吧。”；存储读写失败回复“今日老婆记录暂时不可用，请稍后重试。”。这三种失败都不会写入虚假成功记录；同日已有有效记录时，即使成员查询后端不可用也仍能复用。
- `MarryOptions.Now`/`Rand` 可注入；默认 `time.Now` 与并发安全的 `math/rand`。内置 12 条离线婚礼寄语，模板无公网资源、无 QQ 头像或远程字体。
- 卡片为纯内联样式（480×640、2x、`document_stable` + `#ready`），展示请求者、成员名称、`QQ` 身份标识、日期、状态与寄语；超过 12/30 个字符的名称使用紧凑字号并保留完整文字，页脚固定可见。群聊回复为 `At + 图片`。
- 渲染不可用、超时、返回错误或 PNG 超限时降级为包含全部字段的完整文本；`plugins.settings["logier.marry"].enabled` 默认 `true`，`false` 时静默 `sdk.Next`。

### `plugins/logier`（`logier.suangua`）

- 规则：`^#?(算一卦|算卦).*$` 与 `^#?(悔卦|逆天改命).*$`，只对 `message` 生效，声明 `messages`、`storage`、`render`，priority 34。
- 64 卦数据从原版 `data/suangua.json` 逐字节复制为 `plugins/logier/assets/suangua.json`（34966 字节，SHA-256 `F261006F...C3F`），用 `//go:embed` 随构建交付；启动时不依赖原版目录或绝对路径。字段保留 `guachi`/`name`/`Poetry`/`description`/`guayao`。
- 状态按 `AccountID + UserID` 存于 `c.Store`（`suangua:<account>:<user>`），同账号跨群与群私聊共享，与 `logier.jrys` 的 `fortune:<account>:<user>` 是独立命名空间。记录只存 `date`/`index`/`re_drawn`，**不保存问题正文**。
- 状态机（固定时钟可注入）：

| 命令与历史 | 抽取 | 写回 | 状态文案 |
|---|---|---|---|
| 普通算卦，无记录/损坏/跨日 | 抽 1 次 | 写新记录 `re_drawn=false` | 今日首卦 |
| 普通算卦，同日已有记录 | 不抽 | 不写 | 今日已算卦，卦象保持不变 |
| 悔卦，无记录/损坏 | 抽 1 次（原版先占位再重抽，共 2 次） | 写 `re_drawn=true` | 异象骤生，卦象重新推演 |
| 悔卦，同日未悔过 | 抽 1 次 | 写 `re_drawn=true` | 异象骤生，卦象重新推演 |
| 悔卦，同日已悔过 | 不抽 | 不写 | 今日已悔过卦，卦象保持不变 |
| 悔卦，跨日 | 抽 1 次 | 写新记录 `re_drawn=false` | 今日首卦 |

- 悔卦从完整 64 卦池随机，**允许抽到同一卦**，不套用运势的“排除当前签”规则；无历史首次悔卦按原版消耗当日额度。
- 同账号+用户的完整读—判—抽—写由引用计数按键锁保护，渲染与发送在锁外；锁在最后一个等待者离开后回收。8 路并发测试证明只消耗一次额度。
- 问题文本剥离 `算一卦`/`算卦`/`悔卦`/`逆天改命` 四种前缀（修复原版悔卦命令漏进“心中所念”）；超过 120 字符截断并加省略号。JS 与 Go 的 `$` 语义不同：`算卦\n` 在 JS 命中、Go 不命中，已登记并测试。
- 卡片使用 `sdk.RenderHTMLTemplate`：560×900 CSS、2x、纯内联样式、`#ready` 页脚，展示昵称、问题、卦次、卦名、卦爻、诗词、解释、日期与状态；长昵称/长问题用右侧留白避开印章，最长坤卦描述不挤出页脚。
- 渲染不可用、失败或 PNG 超 8 MiB 时回复完整卦象文本；存储失败回复“卦象记录暂时不可用，请稍后重试。”，不宣称已保存。`plugins.settings["logier.suangua"].enabled` 默认 `true`，`false` 时静默 `sdk.Next`。
- 与原版的差异：Go 单次卡片回复（无预备消息/10 秒撤回）、完整卦文卡片（原版实际只截随机装饰图）、四前缀剥离、120 字符截断、账号隔离键；详见源码对照。

### `plugins/logier`（`logier.tarot`）

- 规则逐字移植原版 `Tarot.js` 的三条：`^#?(塔罗牌|塔罗)(.*)$`（单牌）、`^#?(占卜)(.*)$`（三牌）、`^#?(彩虹塔罗牌)(.*)$`（大阿尔卡那），单个可选 `#`、无大小写折叠、无内部空格；只对 `message` 生效，声明 `messages`、`render`，priority 5000、版本 0.1.0，**不声明 storage**，也没有日期状态。
- 数据从原版 `data/tarot.json` 逐字节复制为 `plugins/logier/assets/tarot.json`（98,786 B，本机工作副本 SHA-256 `711167637582B280DEB40437F839ED734DA0D6A76544E7FB124D36B64B0320BD`，CRLF）。启动校验 `version == 1.2`、78 张、键 0..77 完整且不重复、0..21 必须 `MajorArcana`、22..77 必须 `Swords/Wands/Cups/Pentacles`，任一名称、牌义或描述为空即拒绝加载；内嵌数据损坏会在启动时 panic，而不是带病抽牌。Git index 以 LF 存 `tarot.json`（与既有 `suangua.json` 相同），跨平台检出的工作副本哈希会不同，NOTICE 已注明“本机工作副本哈希”。
- 单牌从 78 张中抽一张；彩虹只从 0..21 大阿尔卡那抽取；三牌对整副 78 张做三次部分 Fisher-Yates，**无放回**，再对每张独立掷正逆位。负数与 `math.MinInt` 的随机值用 `int64` 取模后纠正，不调用 `abs`；注入 0 时三牌固定走 0/1/2，不重试、不循环。
- 问题摘要取所有 text 段、剥掉四条命令前缀（最长前缀优先，`彩虹塔罗牌` 不会留下 `牌`）、用 `strings.Fields` 压成单行，超过 60 rune 截断并加省略号。问题只用于展示，不持久化、不发网络、不据此生成个性化解读。
- 卡片 640 CSS px、2x、纯内联 CSS/系统字体、`document_stable` + `#ready`，无水印外链、无 `<img>`/`<script>`/`@font-face`/Gitee 资源。单牌页眉 `离线塔罗 / OFFLINE TAROT`；三牌 `三牌占卜 / THREE CARD · n/3`，页脚标注 `第 n/3 张`，正文注记为普通用户文案“本次抽取三张不同的牌，每张分别解读。”，第一页问题卡注记“仅作展示，不据此生成个性化解读。”；离线说明统一为“离线静态牌义，仅供参考娱乐，不构成个性化解读。”。彩虹页眉 `彩虹塔罗 / RAINBOW · 0–21`，页眉标签为“第 N 位 · 大阿尔卡那 · 彩虹牌”，用 `(id*16+8)%360` 的内联 `--hue` 生成原创 HSL 深色渐变。牌义、描述、问题均 `pre-wrap` 且不设行钳/`overflow:hidden`；高度按描述估计行数加问题/注记，下限 780、上限 1200，测试证明 78×2 张与三牌注记均不触顶。
- 发送：群聊第一页 `At + 图片`，私聊只发图片；三牌发三条消息，第一页带 `At`、后两页只发图片。所有页面先全部渲染成功再发送，任一页失败就整段回退为包含三张完整字段的文本，不会先发半套图；无 renderer 或 PNG 超 8 MiB 同样回退全文，并把 SDK 的降级说明追加在末尾。`plugins.settings["logier.tarot"].enabled` 默认 `true`，每事件重读，`false` 时静默 `sdk.Next`。
- 与原版差异：原版依赖 Gitee 远程牌面、Puppeteer 截图、远程 HarmonyOS 字体与可选 GPT 解读，单牌/三牌还先发“正在为您抽牌…”预备消息并带 `recallMsg: 10`，三牌用 `common.makeForwardMsg` 合并转发；Go 切片不发预备消息、不撤回、不合并转发，三牌改为三张独立卡片依次发送。原版 `formations` 表在 `Tarot.js` 中未被使用，本切片也不宣称过去/现在/未来。Go 的 `$` 不匹配末尾换行，故 `塔罗\n`/`塔罗牌\n`/`占卜\n`/`彩虹塔罗牌\n` 不触发（JS 会触发），已用测试明文登记，未偷偷补第二条规则。
- 测试与证据：单元测试覆盖 78 张加载与 11 类损坏数据拒绝、`MinInt`/负数/大数取模、单牌两次独立随机、三牌三次无放回、全部 78×2 朝向逐字段配对、156 张高度不触顶、问题剥前缀/压平/60 rune、三模式页眉/分页/彩虹色相、三牌全文与任意页失败整段回退。fake OneBot + fake `/v1/render` 端到端跑通单牌群聊 `At+图`、三牌私聊三条图（第一页无 At、三张 ID 不重复）、彩虹群聊 `At+图`、>8 MiB 文本降级，以及默认 app 的私聊/群聊帮助卡都含三条塔罗且私聊不含群专属条目。真实 Edge `157.0.4341.46` 从实际处理器导出的 24 例 logier 中渲染 11 张塔罗 PNG：`tarot-single-up` 640×800/1280×1600/501973 B、`tarot-single-down` 640×780/1280×1560/477172 B、`tarot-long-all` 640×1100/1280×2200/742241 B、`tarot-three-1` 640×864/1280×1728/528809 B、`tarot-three-2/3` 各 640×780/1280×1560/471110/471265 B、`tarot-rainbow` 640×780/1280×1560/657863 B、`tarot-three-mixed-1` 640×1164/1280×2328/768088 B、`tarot-three-mixed-2/3` 各 640×780/1280×1560/459338/438241 B、`tarot-rainbow-zero` 640×800/1280×1600/686561 B；全部小于 8 MiB，截图在 `verification-logs/batch9-20261117/cards-batch3-final/`。混合三牌固定抽 13/5/40（逆/正/逆），第一页为死神逆位 + 60 rune 长问题；彩虹 0 号为愚者正位、hue 8、眉题不再重复“大阿尔卡那”。`TestTarotCardGeometry` 在真实 Edge DOM 逐张断言卡片在视口内、卡片无滚动溢出、描述/牌义/问题不裁切、正文早于说明、说明早于页脚、页脚在卡片内、无横向越界，并把“说明与页脚不得重叠”的界线从说明顶部收紧到说明底部（保留 0.5 px 小数容差）；11/11 PASS，实际间距全部 8.00 px，证据 `verification-logs/batch9-20261117/tarot-geometry-batch3-final.json`。以上均为 fake OneBot 与真实 Edge，**没有真实 QQ 账号证据**。

### `plugins/logier`（`logier.emojihub`）

- 规则：原版 `EmojiReg.json` 23 条按原顺序、原大小写、原别名移植为 Go 有序表，首个匹配优先；组合门正则为 `^(r1|...|r23)$`。只对 `message` 生效，只声明 `messages`，priority 35。
- 内嵌 `assets/emoji_index.json`（21 类、130296 字节，SHA-256 与源一致，首类 `3bk`、末类 `龙图`）。它只是**文件名索引，不是图片本身**；未配置图库时没有离线素材，也没有远程下载。
- 可选本地图库（`plugins.emoji_library_root` 默认根 + `plugins.emoji_library_roots` 账号映射，均默认空）：
  - 启动装配：`internal/app` 在协议流量前构造只读账号表，再把同一批不可变快照注入 `logier.emojihub`、`logier.poke` 与 `logier.customapi`。`emoji_library_root` 是默认根；`emoji_library_roots` 的键是机器人 `SelfID`，值是账号根。选择规则：正账号有显式映射时只用该项，非空根取该快照，空串表示该账号明确无素材；无映射账号才回落默认根；默认根也未配置则无素材；无效/非正账号在账号选择器中无素材，不借默认根。显式空是权威答案，不回退默认根、其他账号或 poke 占位图；未启用账号映射的旧配置保持原有单根行为（完全未配图库时 poke 仍用旧离线占位图）。
  - 键/值约束：映射最多 16 条（显式空值也计数），键必须是规范正十进制 int64（普通 YAML 的 `10` 与 `"10"` 都接受；拒绝 0、负数、`+10`、`01`、`1.0`、`1e1`、首尾空白、溢出与重复账号）；值必须是 YAML 字符串，唯一确切空串才是禁用，`null`/布尔/数字/数组/对象都拒绝，非空值禁首尾空白并沿用绝对本地目录、无网络/设备路径约束。`config.Load` 与程序化 `Config.Validate` 都执行这些检查。
  - 配置片段（无凭据；路径必须是绝对本地目录）：
    ```yaml
    plugins:
      emoji_library_root: "F:/path/to/emoji-library"
      emoji_library_roots:
        "10": "F:/path/to/library-a"
        "11": "F:/path/to/library-b"
        "12": ""
    ```
    ```json
    {"version":1,"categories":{"default":["images/reaction.png"],"阿夸":["images/aqua.jpg"],"自定义":["images/custom.gif"]}}
    ```
    完整占位示例见 `docs/emoji-library-manifest.example.json`；不含真实素材。
  - 根约束：只打开根下固定 `manifest.json` 与其列出的规范正斜杠相对路径；不递归扫描、不读取旧 `EmojiPath`、不从消息或 `ConfigView` 取路径。用 `os.OpenRoot` 的根约束打开，拒绝 `..`、绝对/盘符/UNC、`file/http/data/base64` 地址、Windows ADS/设备名/控制字符、非 canonical 路径；只接受普通文件，所有句柄逐个关闭。链接边界：根外 Windows junction 已实测被拒并返回 manifest 条目名；根内绝对 junction 也被 `os.Root` 拒绝（`path escapes from parent`），这是允许的限制、不放宽；符号链接越界因本机无创建权限 skip，报告只登记限制，不声称已验证逃逸。
  - 严格性：manifest 只允许一个 JSON 对象与 `version:1`、`categories`；未知字段、重复顶层字段/分类键、分类内重复文件、空分类、`null`/非字符串、尾部 JSON/垃圾、`"1"` 与 `1.0` 版本全部失败；未知版本、任何所列文件无效或空库导致**整份加载失败**，启动返回带相对文件/字段与配置项/账号的诊断错误，不会静默降级为占位图。
  - 预算：单库沿用 manifest ≤1 MiB、跨分类最多 256 个唯一文件、单图解码后 ≤8 MiB、单边 ≤4096、像素 ≤8 Mi、GIF ≤64 帧且总帧像素 ≤8 Mi；**所有实际加载的不同快照**聚合原始图片字节上限 64 MiB（`EmojiLibraryBudgetBytes`），默认根也计入。相同 `filepath.Clean` 根共享同一不可变快照，只读一次、只计一次；预算是随 stat/读取执行的硬上限，只能通过私有测试预算收窄，用户配置不能放大。物理别名若无法识别可保守另计，不能因此绕过预算。
  - 快照只保内存字节；加载后不再 stat/open/read，替换/删除源文件不改变当前快照，更新需重启，无 watcher/热重载/下载/目录扫描/远程 URL/配置写回。账号表也只在 `app.New` 建立一次；已有 settings 分层/热更新只影响业务配置，不改变启动图库快照。账号/群设置仍只控制 `enabled`、`emoji_rate`/`category`、`custom_rate` 与黑名单。
  - 帮助与用户文案按账号：配置账号映射时，`logier.help` 的 notice、emoji 描述和 `#图片指令` 可见性都按事件 `SelfID` 的素材状态选择；某账号无素材时使用账号级说明（“当前账号没有可用素材；命令只返回文字说明”/“当前账号没有可用素材；戳一戳只回复文字说明”），`#图片指令` 隐藏，不回落默认根、其他账号或离线占位图；不会因为别的账号有图就宣称全局可用，也不会把单个账号的无素材误写成整个构建无素材。未配置账号映射的旧部署保持进程级 `EmojiLibrary` 行为（零配置继续旧默认文案，旧单根继续图库文案）。
- 配置 `plugins.settings["logier.emojihub"]`：
  - `enabled`：默认 `true`；每事件重读，下一事件生效。
  - `custom_rate`：对应原版 `Config.CustomerRate`，钳制到 `[0,1]`，按 1/10000 分辨率比较；默认 `0`。
  - `blacklist`：对应原版 `BlackList`；条目为 `group`（群号或 `default`）+ `categories`（原 `Emojiindexs`）。群专属条目优先于 `default`，私聊只用 `default`；`categories` 为空的群条目会覆盖 `default`。旧 `Emojiindexs`、`CustomeEmoji`、`EmojiPath`、`SendPicRandom` 不读取。
- 路径：
  - 指定分类：命中规则后先查该群/默认黑名单，被禁回复“该表情分类已被禁用。”；否则调用 `EmojiProvider`。图库缺该分类回复“该表情分类暂无本地素材。”，不发送占位图。
  - 通用仓库：先排除禁用分类，再从有序索引随机；若 provider 实现可选 `EmojiCategoryLister`，候选与实际含图分类相交，避免有阿夸素材却抽到 20 个空分类；`default` 不混入原版 21 类池。旧无清单 provider 维持既有 21 类兼容行为。`custom_rate` 命中时走“自定义”，但**自定义也受黑名单约束**（修复原版 custom 绕过黑名单）；全部禁用/全部缺失分别回复“当前没有可用的表情分类。”/“该表情分类暂无本地素材。”。
  - 自定义：`#自定义表情包`/`#我的表情包`，素材不可用回复“自定义表情素材暂不可用。”。
- 未配置图库时不复用 poke 的占位图 provider，而是由 `emojiHubUnavailableProvider` 显式返回内部哨兵，用户看到“表情包素材暂不可用：当前构建未内置离线素材。”；poke 的 96×96 占位图与这是两条独立路径。
- 输出边界只接受 `base64://` 内联图片，支持标准库可完整解码的 PNG、JPEG、GIF；上限为解码后 8 MiB、单边 4096 像素、8 Mi 像素，GIF 最多 64 帧且所有帧像素总和不超过 8 Mi 像素。校验先限制 base64 文本长度，再限制解码字节数，随后用 `DecodeConfig` 检查尺寸/像素并通过完整解码（GIF 为结构扫描加 `DecodeAll`）证明图片完整；GIF 原字节保留，动画不丢失。
- 拒绝 `http(s)://`、`file://`、Windows/POSIX 磁盘路径、其他 scheme、空 `file`、非法 base64、四字节文件头、损坏或截断图片，且不打开、不下载、不解析这些来源。成功后只由已验证字节重建 `{type:"image", data:{file:"base64://…"}}`，provider 的 `url`/`summary` 等附加字段一律不透传；任何失败只回复“表情包获取失败，请稍后重试。”，不泄露 provider 错误、URL 或本机路径。取消语义保持不变。poke 使用同一段校验与重建规则。
- 默认构建仍无真实表情素材，也不能把注入 provider 或临时夹具的成功报告为真实图库已迁移。
- 测试：`emoji_library_internal_test.go` 用临时目录内程序生成的真实 PNG/JPEG/动画 GIF 覆盖成功、严格 manifest/路径拒绝表、预算、无效/截断图片、只读加载、源替换/删除后仍返回原字节、句柄释放、返回值隔离、取消与并发；`emojihub_test.go` 覆盖稀疏图库、缺分类/缺自定义/全空文本；`emoji_library_e2e_test.go` 用普通 YAML 配置 + 临时 manifest + fake OneBot 断言指定分类图片、仅一类时通用仓库成功、动画 GIF 字节不变、缺失分类/黑名单文本、poke 目标过滤与库图字节、帮助图库文案；`internal/config` 覆盖字段解析与相对/空白/UNC 拒绝，`internal/app` 覆盖无效库启动前报错与 bench 跳过。fake WS 断言 URL/`file://`/非法 base64/截断图片没有进入 `send_msg`。**这些只证明发送链路与离线快照，不证明真实表情库已迁移。**

### `plugins/logier`（`logier.customapi`）

- 规则：原版 `CustomApi.js` 由 `CustomApi.CustomApi[].FunctionName` 拼成正则、handler 用 `^keyword$`；Go **不读** `FunctionName`、不拼正则。`commands[].command` 是一条完整文字，匹配时与整条消息的文字精确比较（`a.b`、`A+B` 都按字面），只有 `message` 事件、只声明 `messages`，priority 5000（与旧 CustomApi.js 一致，排在其他 logier 切片之后）。priority 与注册顺序只决定执行次序，**不是冲突防护**：`sdk.Stop` 只结束当前插件的规则闭包，后面的插件仍会收到同一事件，所以“最后注册”不能避免前面的插件重复回复。保留命令 `#图片指令` 由本切片自己处理，不允许配置成普通命令。
- 冲突保留：装配层把 `plugins.MessagePatternClaims` 注入 `CustomAPIOptions.Reserved`。判定以**当前进程内已注册、Pattern 非空的 `message` 规则**为唯一事实源：完整文字按各插件自己的正则匹配，`message` 子类型（如 `message.private`）保守保留；无 Pattern 的 catch-all 不保留任何文字，`notice`/`request`/`meta` 规则不参与。命中时 handler 直接 `sdk.Next` 静默让行——不调 provider、也不再回复一条“冲突”文本。匹配在注册表读锁释放后用正则对象执行，动态 Load/Unload 在下一事件生效，且不承诺预测第三方之后才注册的动态 handler；customapi 自身用 `excludePluginID` 排除，避免自我保留。
- 配置 `plugins.settings["logier.customapi"]`，按 defaults/user/groups 分层浅覆盖，`commands` 是整字段替换：
  ```yaml
  plugins:
    settings:
      logier.customapi:
        defaults:
          enabled: true
          commands:
            - command: '#今日猫图'
              category: '猫图'
        groups:
          "100":
            commands:
              - command: '#群一狗图'
                category: '狗图'
          "200":
            commands: []   # 明确清空本层
  ```
  - `commands` 的原始 JSON ≤32 KiB、≤32 条；`command` 与 `category` 各 1..64 rune；首尾空白、控制字符、空字段、错误类型、重复命令、未知字段、重复字段、保留命令 `#图片指令`、trailing JSON 全部拒绝。`[]` 表示明确清空；任何一条不合规都会让**整份失效**：不调 provider、不回复、也不吞掉本可交给后续切片的消息。
  - `enabled` 只认 JSON boolean；畸形值保持默认 `true`；`null` 因 Go bool 零值语义为 `false`（已在代码注释与测试中登记，不静默改成 true）。
- 取图：命中后只读一次 `c.Config` 得到值快照，每个事件最多调用一次 provider；随后复用 `emojiImageVerifySegment` 重建最小 `base64://` image.file，provider 的 `summary`/`url`/`subType` 一律丢弃。分类没有可用图片时回复“该图片指令的素材分类暂无可用图片。”；provider 失败或输出非法回复“图片指令获取失败，请稍后重试。”；取消不发；发送错误原样返回、不重试。被保留的命令在 provider 之前就让行，不会额外发送失败文本。
- `#图片指令` 目录：只列**当前层真正可服务**的字面命令（≤32 行，`· <command>` 一行一条，末尾“共 N 条，素材仅来自本地图库”），不列分类名、文件名、路径或 URL，也不列因分类缺素材或与现有消息命令重名而发不出的命令；四种空态按原因分开：未配置 →“当前没有可用的图片指令。”，配置了但无素材 →“已配置的图片指令暂无可发送素材。”，配置了但全部与现有消息命令重名 →“已配置的图片指令与现有消息命令重名，未启用。”，两种原因都有 →“已配置的图片指令暂不可用：部分与现有消息命令重名，部分素材分类没有可用图片。”。固定 `#图片指令` 在任何保留判定之前处理，因此自身的 catch-all 也吞不掉目录。禁用层不回复。
- 帮助可见性：`logier.help` 的“表情包”组新增“#图片指令”条目；`internal/app/help_catalog.go` 对该切片用 `CustomAPIHelpVisible` 窄判定——必须同时满足“切片运行 + 当前账号/群 `enabled` + 至少一条既未被保留、又能取到素材的命令”，因此只丢进图库而没配命令、只有冲突命令的层都不会看到这条。默认无图库构建仍是 5 组 17 项 1 页 1278 px；条目可见时为 5 组 18 项/8 行/1278 px 单页。2026-11-17 原版样式重做后旧 640/1433 数字仅保留在历史 Batch 证据中。
- 装配：`internal/app` 把启动期账号表的 provider 注入 poke、emojihub 与 customapi 三处（未配置账号映射时仍注入旧单根快照），并把 `plugins.Manager.MessagePatternClaims` 以闭包注入 `customAPIOptions.Reserved` 与 `helpAvailability.customAPIReserved`，handler、目录、帮助共用同一个判定；配置 `emoji_library_roots` 后，帮助可见性改用当前账号的 provider 计算，账号 12 这类显式空项不会看到 `#图片指令`。`DisableBuiltinPlugins` 仍在其之前返回，不读图库也不注册本切片；`Otonashi-bench` 不加载也不注册。
- 测试：13 类配置边界（含保留命令、重复/未知字段、trailing JSON、整份失效不调 provider）、完整文字精确/近失配、分层整字段替换、单条消息只读一次快照、字节保真（PNG/JPEG/动画 GIF）、拒绝非内联 provider 输出、缺分类/失败文本、取消不发、发送错误返回、目录只列可服务命令/有界有序/拷贝隔离、handler+目录+帮助三方一致；保留判定另有 12 例表驱动（锚定/备选/拒绝长短文本/catch-all/notice/exclude/子类型/前缀边界/空文本）与动态 Load/Unload 边界，并用真实两个插件固化“`sdk.Stop` 不截断后续插件”；`customapi_e2e_test.go` 走 `config.Load`→`app.New`→fake OneBot + fake render，逐字节比对图片并覆盖 `11:100` 覆盖、其他群回退、`commands: []` 清空、`enabled: false`、未命中静默、私聊仅 base 层、启动后删/换源文件仍发原字节、poke default 分类、emojihub 稀疏文本与目录四场景；`customapi_reserved_e2e_test.go` 在同一普通装配下覆盖默认层/普通组/账号:组/私聊、仅冲突/混合/清空/禁用/缺分类、帮助 HTML 隐藏与重新可见，并断言冲突字面只有一条内置问候回复、无图片段。
- 与原版差异：旧 `FunctionName` 正则拼接与 `imageUrls`/远程图源**不迁移**；远程下载、监听、存图、运行期写文件都不在本切片内。临时图库夹具只证明快照与发送链路，不能报告为真实图库迁移完成。

### `plugins/logier`（`logier.cpmaker`）

- 规则：原版 `CPmaker.js` 的 `^#?(今日cp|今日CP|cp生成|CP生成)$` 逐字移植，priority 5000，只对 `message` 生效，声明 `messages`、`storage`、`render`；普通 app 默认装配。只接受群聊，私聊回复“今日CP只能在群里使用哦~”，不创建 `g0` 之类的伪群记录。
- 抽取：通过可选 `sdk.GroupMemberLister` 读取当前群成员，过滤非正 ID、明确标注为其他群的成员、机器人自身、请求者，按用户 ID 去重并排序；`group_id` 为 0 表示未标注、可接受。不携带原版硬编码的 `2854196310` 排除规则（与 `logier.marry` 的 Go 规范一致）。随机源可注入，负数与大数索引均归一化到候选范围。无候选、成员列表不可用、存储不可用分别有固定提示。
- 存储：键 `cpmaker:<account>:<group>:<user>`，值为 `{"version":1,"date":"YYYY-MM-DD","partner_id":<id>,"partner_name":"<name>"}`；同账号+群+请求者的读—判—抽—写由引用计数按键锁保护，渲染/发送在锁外。同一天有效记录直接复用且**不查询群成员**；跨日重新抽取；保存的是当日展示快照，对象后来退群或改名不会自动替换。写入成功但发送失败时，重试会复用已保存记录而不是重抽；损坏 JSON、未知版本或缺少 partner 的记录按无记录修复，读/写失败不伪造结果。仅承诺单进程锁，不声称跨进程原子。
- 名称：沿用原版白名单（ASCII、CJK 统一汉字、CJK 标点、全角字符保留，emoji/其他文字剔除），空结果回退原版 `七娃`，最多 6 个字符；群名片优先于昵称。请求者名称同样清洗，缺名称回退数字 ID。
- 离线卡片：480×640、2x、纯内联 CSS/系统字体，展示请求者、对象、对象 QQ、日期、首次/复用状态与说明，右上角 `#ready` 页脚；无远程图片、头像、字体或 `api.xingzhige.com` 调用。渲染失败或 PNG 超 8 MiB 时发送同字段完整文本。群聊 `At+卡片`，私聊不涉及卡片。
- 与原版差异：原版用 `e.group.getMemberMap()` 先查群成员再判断同日、只保存原版日期字符串、依赖公网 `cp_generate_2` 图片接口且只发图片；Go 同日复用先读记录、日期用本地 `YYYY-MM-DD`、离线卡片替代远程图片，并新增账号隔离、分层开关、损坏记录修复、并发锁与文本降级。详见源码对照 §6.4。
- 测试：规则别名/优先级、群成员首抽、同日不重查、跨日重抽、跨群成员过滤、无候选、查询失败、读/写失败、发送失败后重试复用、损坏与旧版本记录修复、私聊、关闭、畸形开关默认开、群层关闭、8 并发同用户只查一次、随机负数/大数边界、渲染失败文本、名称清洗/截断/回退、名片优先、卡片字段与 480×640 参数；fake OneBot WS 端到端另验证真实 `get_group_member_list`→`At+image` 发送、同日不二次查成员，以及可完整解码的 >8 MiB PNG 经真实 HTTP/解码后被 SDK 拒绝并发送同等字段完整文本；真实 Edge `cp-first`/`cp-repeat`/`cp-long-name` 三张 PNG（960×1280，732502/732724/735579 B），长名卡片六字截断后可读、页脚完整。

### `plugins/logier`（`logier.hello`）

- 规则：原版 `Hello.js` 的 `^(早上好|晚上好|早安|晚安|早|睡觉了|中午好|午安|上午好|下午好)$` 逐字移植，priority 4999，只对 `message` 生效，只声明 `messages`；无 `#` 前缀、无大小写折叠、无内部空格或尾随文本。处理器在正则命中后再次要求整条消息全部为 `text` 段且整串精确等于短语，图片、At 或其他段混入时不会借“拼接文本命中正则”通过。
- 过滤：群聊与私聊均可；账号（`self_id`）、用户必须为正，机器人自身消息跳过；群聊还要求 `group_id` 为正，缺群号不发送。
- 离线语料：`assets/hello.json` 五个时段各 4 条中文问候，`//go:embed` 随构建交付，全部为 Go 侧原创，**不是原版文本**。原版把消息交给 GPT，`GPTKey` 未配置时直接 `return false`，源码没有离线语料；本切片不读取任何 GPTKey，也不访问网络。随机源可注入，越界索引回退第 1 条。
- 时段：沿用原版 `getTimeOfDay()` 的四桶 0–5 凌晨、6–11 上午、12–17 下午、18–23 晚上。`morning` 对应上午，`noon` 接受上午/下午（原版四桶没有“中午”），`afternoon` 对应下午，`evening` 对应晚上，`night` 接受晚上/凌晨。短语与当前时段明显错位时，在问候语后追加 `\n现在是<period>，记得按自己的作息来。`；语料本身不改写。
- 开关：`plugins.settings["logier.hello"].enabled` 默认 `true`，走统一分层 `ConfigView`，每事件重读、下一事件生效；`false` 时静默 `sdk.Next`；缺失或畸形值按默认开启处理（与 `logier.help` 一致）。
- 回复：群聊 `At(发送者) + 文本`，私聊纯文本；无图片、QQ 头像、文件或公网资源。
- 测试：10 条短语逐条命中并断言群聊 `At` 目标、私聊无 `At`；10:00/23:30/02:00 三个时刻的上下午/凌晨提示，`noon` 在上午与下午均不提示；关闭、畸形开关默认开启、群层关闭而私聊仍开启；非精确短语、前后空格、图片混入、自身消息、缺群号均忽略；语料五时段非空、无链接、短语与时段全覆盖、`helloPeriod` 边界与越界随机回退；默认装配包含 `logier.hello`，帮助默认目录 17 条/7 行/1278 px 单页。
- 与原版差异：原版回复文本来自 GPT 且依赖在线配置，Go 使用自有用语库，不能宣称与原版文案或上下文行为对等；也未迁移 GPT 调用、模型选择与失败静默策略。详见源码对照与迁移清单。

### `plugins/logier`（`logier.help`）

- 规则：原版 `^#?(logier|鸢尾花|yuanweihua|iris|鸢尾|yuanwei)(帮助|help|指令|菜单|命令)$` 逐字移植，单个可选 `#`、无大小写折叠、无内部空格/尾随文本；只对 `message` 生效，声明 `messages`、`render`，priority 37。
- 菜单不是静态宣传页：`internal/app` 构造只读 `helpAvailability`，每次命令读取 `Manager.RunningPluginIDs()` 与 `pluginconfig.Snapshot().View(pluginID, AccountID, GroupID)`。只有**当前运行且对该账号/群 enabled** 的切片才出现；动态卸载立即消失，设置重载在下一事件生效。插件只依赖 `logier.HelpAvailability` 接口，不 import `internal/*`，也未新增通用 SDK 注册表接口。
- 目录只列已迁移的 Go 能力：今日运势、签到、今日老婆、算一卦、表情包仓库、离线问候、今日CP、有界自定义图片命令（仅在可用时出现）、戳一戳、deer.core（独立“鹿”组）、塔罗（`#塔罗牌 / #塔罗`、`#占卜`、`#彩虹塔罗牌`）与“进退群通知”（入群欢迎、退群文本）。天气、定时发图、保存/查看/删除表情包等未迁移功能不出现。文案是启动事实而非硬编码，按三种状态选择：未配置图库且无账号选择器时，`emojihub` 写旧默认“随机发送内置分类；默认构建无真实素材，只返回说明”、`poke` 写“戳机器人时回复离线占位表情；未接入真实 GPT 或图源”，底部说明“默认构建不含真实表情素材、GPT 或外部图源”；有图库（默认根或映射账号有素材）时，两条改为“随机发送本地图库分类；缺素材时明确说明”“从本地图库取表情；缺素材时回退文字”，底部说明“表情素材仅来自本地图库只读快照，不访问在线图源、GPT 或外部服务”；配置 `emoji_library_roots` 且选择器判定当前 `SelfID` 无素材时，两条写“当前账号没有可用素材；命令只返回文字说明”“当前账号没有可用素材；戳一戳只回复文字说明”，底部写“仅显示当前账号/群中已运行且已启用的功能；当前账号没有可用表情素材，相关表情命令只返回文字说明；进退群通知仅纯文本。”。账号级无素材状态覆盖旧 `EmojiLibrary` 布尔，不回退默认根、其他账号或离线占位图；选择器为 nil 的旧单根/零配置部署仍按进程级布尔显示旧默认或图库文案。`HelpOptions.EmojiMaterialForAccount` 让 notice、两条描述和 `#图片指令` 可见性按事件 `SelfID` 选择；`Catalog` 为 nil 时 `NewHelp` 同时构建有图库与账号无素材两份目录，帮助只接收窄的只读布尔函数，不接触路径或图片字节，也不会在 `NewHelp` 构造时固定某一个账号的状态。
- `#图片指令` 条目：在“表情包”组，说明“列出可用图片指令；素材仅来自本地图库”。它比其它条目多一道门：`internal/app/help_catalog.go` 对 `logier.customapi` 调 `CustomAPIHelpVisible(view, provider)`，要求切片运行、当前账号/群 `enabled` 且至少一条 `command` 能在当前图库快照里取到素材。只放图库没配命令、`commands: []`、`enabled: false`、分类缺素材都不显示；默认无图库构建因此仍是 5 组 17 项 1 页 1278 px。
- 场景过滤：`今日老婆`、`今日CP`、`鹿榜/戒鹿榜`、`新成员入群`、`成员退群` 仅群聊展示（默认目录显式 `GroupOnly`，私聊菜单不会宣传）；塔罗三条均群/私聊可见。主人专属条目（当前目录未提供，机制已实现）按 `c.Permissions.IsMaster` 过滤。目录最多 6 组、每组 10 条、总计 24 条；组名 20 字、标题 24 字、说明 34 字后截断。卡片按固定视口分页：每页最多 6 组、12 个三列网格行、1500 CSS px，分组不跨页，多页时页脚标注 `n/m`；默认目录（无图库、无自定义命令）5 组/17 条/7 行/1278 px 单页，`#图片指令` 可见时仍为 5 组/18 条/8 行/1278 px 单页，6 组/24 条上限按组拆成两页。空目录显示“当前没有已运行且启用的功能。”。
- 卡片为 825 CSS px、2x、纯内联 CSS/系统字体、`document_stable` + `#ready`；版式按原版 `resources/help`：`help-main.png`（原 `main.webp` 底部 alpha 渐隐）顶部角色图、`help-bg.jpg` 底纹、50 px 白字标题/16 px 副标题、15 px 圆角 `rgba(6,21,31,.5)` + blur(3px) 面板、`#ceb78b` 分组/命令、40 px `icon.png` sprite、三列 `table`、奇偶行半透明底、说明/页脚白字黑阴影。高度由 `296 + Σ(20 + 52 + 三列行高)` 估算，默认 5 组/17 条/7 行/1278 px；不引用 `http(s)`、`url(file:)`、远程主题图片或 QQ 头像。群聊回复 `At + 图片`，私聊只发图片；多页时第一页 `At + 图片`，其余页只发图片，且所有页面先全部渲染成功才发送，避免半份菜单已发出后才降级。
- 帮助图缓存：`help_image_cache.go` 只缓存渲染后的 PNG（4 条/16 MiB/15 min，LRU+TTL），key 为 `SHA256(完整 HTML + width/height/dpr/wait_until/wait_selector)`。每次请求仍实时计算可见菜单与分页；菜单、账号/群可见性或渲染参数变化都会产生新 key 并重新渲染；命中时直接复用 PNG，不缓存回复、At 目标、账号或菜单。测试覆盖 key 区分、TTL、LRU、超大不入、相同菜单只渲染一次、删插件后菜单变化必须重新渲染。
- 渲染不可用、失败或 PNG 超 8 MiB 时发送与卡片同内容的可读文本（标题、分组、命令、限制说明），并附截断到 34 字的渲染提示；`plugins.settings["logier.help"].enabled` 默认 `true`，每事件重读，`false` 时静默 `sdk.Next`。
- 测试：60 种合法别名组合与 6 类反例、禁用/分层账号群开关/设置重载、运行快照与动态卸载、空目录、长条目截断、模板转义、文本降级、fake renderer 的图片/文本分支；默认目录私聊不出现鹿榜/今日CP/进退群、塔罗三条在群聊和私聊都出现，分页覆盖 24 条且每页不超过 6 组/12 行/1500 px；`#图片指令` 的“可见时单页且守上限”“默认构建隐藏”均有断言；另有图库文案变体断言，确保全局默认表不被改写。**2026-11-17 原版样式重做**：`help.go` 改为 825 px 三列原版主题，素材 `help-main.png`/`help-bg.jpg`/`help-icon.png` 全部 `//go:embed` 为 `data:` URI；真实 `go-render` + Edge 157 `-allow-network=false` 渲染 7 张帮助 + 4 张签到 + 5 张账号 PNG（`verification-logs/style-20261117/cards/`），全部 200 且 < 8 MiB；正常/图库/空/长/上限两页/图库指令/账号三态逐张目视，默认 5 组/17 条/7 行/1278 px，长目录 2 页页脚 `n/m`，无裁切/溢出。帮助请求体约 3.11 MB，低于 go-render 默认 4 MiB。`TestSign|TestHelp`、`TestCaptureSignStyleRenderRequests`、`TestCaptureHelpRenderRequests`、`TestCaptureAccountHelpRenderRequests` 通过；`TestHelpCardGeometry` 已改用 `#ready`/`.container`/`.cont-box`/`.copyright` 选择器，并以新请求 JSON 在真实 Edge 下 7/7 PASS（2.39s，`help-geometry-current.json`/`.log`）。旧 batch10 的 640×1433 八图与 batch13 账号卡是历史版式证据，不能用于证明本轮 825 px 版式。
- 与原版差异：已复刻 `resources/help` 默认主题的版式、三列、图标 sprite、角色图与底纹，并把页脚替换为 Otonashi 真实项目/版本；仍未迁移 `HelpTheme.js` 的 DIY/实例 `helpCfg`/`helpList` 主题切换，菜单从静态 20 条改为真实运行快照，并新增空态、长条目边界与安全文本降级。原版商业字体 HYWH-65W/NZBZ、真实 QQ 头像与参考版“和服樱花”插画未内嵌，分别以系统粗体+阴影、昵称首字/本地默认插画替代。详见源码对照 §12。

### logier 卡片性能批次（2026-11-17）

- 先测量后优化：真实 `go-render` + 真实 Tabbit 1.21.21.0、`-allow-network=false`、n=10/并发 1、固定时钟/昵称/菜单/素材 fixture、每次运行临时目录内的真实 SQLite，基线 HEAD `a01b65e`；签到首图 1043.38 ms、重复签到 2066.67 ms、运势 883.78 ms、帮助 1855.54 ms、帮助翻页 3910.93 ms、同一帮助 HTML 重渲染 1708.00 ms。渲染占比均超过 98%，存储读写为 1 ms 量级。**2026-11-18 更正**：旧文本写的“内存 KVStore”不成立；`sign_repeat` 的 2066.67 ms 是每样本 2 个处理器之和，修正为只计 1 个处理器后约 0.55 s，详见 `docs/logier-performance-2026-11-17.md` §9。
- 第 1 轮 `43b91ff`：新增可配置插画 provider（本地素材/显式启用且校验通过的远程源/内置图），签到与运势接入；运势因此从 2.6 KB HTML/637 KB PNG 变为 56.5 KB HTML/852 KB PNG，属于产品要求的变化，不是性能回归。详见 `docs/logier-illustration-2026-11-17.md`。2026-11-18 策略收口：逐跳记录整条重定向路径、单 URL 池目标 3 张、1 分钟探测冷却、探测/退避活跃条目上限、`Close()` 等待补图退出；默认离线与本地/缓存优先顺序不变，见同文档 §10。
- 第 2 轮 `5685ad8`：所有 logier 卡片改用 `sdk.WaitDocumentStable`（`readyState=complete` → `document.fonts.ready` → 每个 `<img>.decode()` → CSS `background-image` 全部 load/error → 双 `requestAnimationFrame`）；七个固定模板用 `sync.OnceValue` 预解析；帮助 PNG 增加 4 条/16 MiB/15 min 的 LRU+TTL 缓存，key 含完整 HTML 与渲染参数；`rankOf` 改单次遍历计数，保持同分按更小 ID 在前的顺序。
- A/B 结果（同一机器、两个全新渲染器进程）：签到 -46.3%、重复签到 -46.3%（旧口径，两边同为 2 个处理器）、运势 -48.4%、帮助首次 -19.9%/分页首次 -22.1%、同一 HTML 重渲染 -26.7%；帮助缓存命中中位 20.37 ms（常规）/37.55 ms（两页），这是命中成本，不是单张完整卡片的成本。Go heap delta 从 46.89 MB 降到 23.76 MB，`total_alloc` 从 2.87 GB 降到 2.12 GB。
- 2026-11-18 同口径复测（`942ac53` vs 本轮修复，n=10/并发 1）：签到 553.98→557.57 ms、重复签到 550.88→552.12 ms、运势 522.35→511.95 ms、帮助命中 22.00→21.26 ms（p95 1451→1473 ms）、分页命中 37.64→38.13 ms（p95 3039→3042 ms）、同 HTML 重渲染 1242.72→1255.44 ms；六项修复无性能回退。四张旧签到卡 HTML 与 `942ac53` 逐字节相同，重渲染 PNG SHA-256 与 `round3/cards/` 完全一致。
- 2026-11-18 配图收口批次复测（`ba94bc5` vs 最终代码，同机/Tabbit/`go-render`/fixture，n=10、并发 1）：签到 545.24→549.56 ms、重复签到 539.55→532.57 ms、运势 510.83→511.34 ms、同 HTML 重渲染 1240.57→1221.00 ms；`help_normal` 纯命中 19.82→19.90 ms、`help_paginated` 36.92→39.44 ms（中位与 p95 方向相反，按小样本噪声读），新增 `help_first` 冷渲染 1392.57→1371.91 ms。插画本地假源冷取图中位 0.963→0.772 ms、warm 命中低于 1 µs、10 条命令/270 s 补图请求 1→3 且不同图片 1→3（单源轮换的预期收益）。`send_ms` 仍是 fake sender，真实上传未测。详见 `docs/logier-performance-2026-11-17.md` §10。
- 2026-11-18 帮助首次出图批次（`6c21203` vs 最终代码，同机/同一 Tabbit/`go-render`/fixture，n=10、并发 1）：阶段拆分显示 `screenshot` 915.92 ms、`document_stable` 52.51 ms，瓶颈是截图光栅与 PNG 编码，不是角色图解码。只改渲染器：请求 HTML ≥ 1 MiB 时用无损 `optimizeForSpeed` PNG，普通卡保持原编码；`help_first` 中位 1388.13→787.92 ms（−43.2%），p95 1411.86→812.77 ms。代价：帮助 PNG 2,398,945→3,179,684 B（+32.5%），缓存命中多约 1.2–6.5 ms；签到/运势 PNG 字节与耗时未变。12 页帮助/账号菜单与基线逐像素 0 差异，几何 7+5 页 PASS，菜单/分页/权限/文字降级均已验证；真实 QQ 上传未测。详见 `docs/logier-performance-2026-11-17.md` §11。
- 2026-11-19 签到/运势截图编码批次（基线 `b5fb74e`，同机/Tabbit/同一确定性 HTML/fake OneBot/DPR 2/两槽共享池，基线与候选交替各两轮）：截图阶段是单次回复主要开销（签到约占渲染执行 86–89%），模板约 1 ms、SQLite 与内置配图 <1 ms。只把快速无损 PNG 的 HTML 阈值从 1 MiB 降到 32 KiB：`#签到` 首签 588.7/587.6→297.2/284.7 ms、重复签到 558.9/586.5→293.4/261.6 ms，`#今日运势` 551.7/581.5→243.3/224.2 ms；帮助先发 +300 ms 混合负载中签到 −59.7%/−51.9%、运势 −52.6%/−51.9%，帮助页未回退。代价：签到 PNG 1,097,446→1,560,016 B（+42.2%）、运势 860,565→1,293,474 B（+50.3%），发送探针只多约 5–13 ms。6 组代表卡片解码像素 0 差异、尺寸不变；重复签到 10/10 样本状态不变，8 MiB 补拍与文字降级规则不变；真实 QQ 上传未测。数据与勘误见 `docs/sign-fortune-latency-2026-11-19.md`。
- 帮助首次仍是 1.44～1.46 s：3.11 MB HTML 内含 1.96 MB base64 角色图，模板预解析只省约 0.21 ms/512 次分配，主要成本在 Chromium 解析与图片解码；容量规划必须按首次成本，不能按缓存命中中位。
- 视觉：16 张签到/帮助 PNG 与本轮前 `style-20261117/cards` 的 SHA-256 逐字节相同（含长昵称、私聊、空菜单、长条目、两页上限、自定义指令、账号三态）；运势卡用旧 `network_idle` 与新 `document_stable` 各渲染同一 HTML，851527 B 逐字节相同。
- 完整数字、命令、证据路径与边界见 `docs/logier-performance-2026-11-17.md`。最终 Full 门禁在 `d3ad0c5` 干净工作区通过（四模块全部包 `ok`，exit 0，99.42 s；代码修复树 `5685ad8` 另有一份 99.26 s 的 Full 日志）；测量只覆盖签到/运势/帮助；`send_ms` 由 fake sender 记为 0，真实图片上传与 QQ 发送未计入。

### `plugins/logier`（`logier.welcome`）

- 事件：真实 OneBot `notice.group_increase`（不是 Node 的 `notice.group.increase`），priority 4999，只声明 `messages`、`storage`。普通 app 默认装配，`DisableBuiltinPlugins` 下隔离；`plugins.settings["logier.welcome"].enabled` 默认 `true`，走 `ConfigView` 分层，每事件重读、下一事件生效。
- 过滤：账号（`self_id`/`Runtime.AccountID`）、群、用户都必须为正；机器人自身入群（`user_id == self_id`）直接跳过；私聊消息、无关 notice、`group_increase` 但缺少群号/用户号的载荷都不当成群通知。
- 昵称：先取事件中 `sender.user_id` 与加入者一致的名称（`nickname` → `card`）；没有时调用 `GetGroupMemberInfo`，并再次校验返回的 `group_id`/`user_id`。查询失败、身份不一致或昵称为空都回退十进制数字 ID，绝不把别的成员名字写进欢迎语。
- 欢迎语：`assets/welcome.json` 从原版 `data/welcome.json` 逐字节复制（126 条、8444 字节，SHA-256 `C3A6731C...DFD59F`），`//go:embed` 随构建交付；随机源可注入，越界索引回退第 1 条；只替换第一条 `{0}`，保留原文本首尾空格。
- 冷却：KVStore 键 `welcome:<account>:<group>`，TTL 固定 30 秒；同一键的 Get→判→Set 由引用计数进程内锁保护，释放锁后才查询昵称并发送。并发同群只发一条，不同账号/群互不抑制。先成功写冷却再尝试发送，发送失败仍消耗本次冷却；存储不可用或读/写失败不发送并返回可诊断错误。**只保证单进程，不声称跨进程原子。**
- 回复：群内 `At(加入者) + 文本`，没有 QQ 头像、图片、文件或公网资源。与原版差异：原版先写 Redis 30s CD、再取 `welcome.json`、回复 At+`q1.qlogo.cn` 头像+文本；Go 去掉远程头像并增加账号隔离、存储失败显式错误与并发锁。详见源码对照 §6.2。

### `plugins/logier`（`logier.exit`）

- 事件：真实 OneBot `notice.group_decrease`，priority 显式 4999（原版构造器未写 priority），只声明 `messages`，无 storage、无冷却。普通 app 默认装配；`plugins.settings["logier.exit"].enabled` 默认 `true`，分层重读。
- 过滤：账号/群/用户必须为正；机器人自身退群跳过；私聊消息、无关 notice、缺群号/用户号不处理。
- 文案：身份一致的 `card_old` → `nickname` → `card` 可用时 `${name}(${id}) 永久的离开了我们`，否则 `${id} 永久的离开了我们`。`card_old` 来自可选 notice `member` 扩展且 `member.user_id` 必须等于事件 `user_id`；标准最小 notice 没有名称时直接回退数字 ID。**不查询已退出的成员**，未知 `sub_type` 不编造主动退出/被踢原因。
- 回复：仅群文本，无 At、无 QQ 头像/图片/文件，不访问公网。与原版差异：原版回复 QQ 头像+文本；Go 按离线规范去掉头像，并把名称来源限制为身份一致的现有事件字段。详见源码对照 §6.2。

### `plugins/deer`（`deer.core`）

- 本轮范围：个人月历（`鹿`/`🦌`、`补鹿N`/`补🦌N`、`戒鹿N`/`戒🦌N`、`看鹿`/`看🦌`）、当前群月榜（`鹿榜`/`🦌榜`/`戒鹿榜`/`戒🦌榜`）、持久好友管理（`添加鹿友`/`添加🦌友`、`绝交鹿友`/`绝交🦌友`、`我的鹿友`/`我的🦌友`）与帮鹿（`帮鹿`/`帮🦌`）。旧 Redis 数据迁移与真实账号接入仍不在范围。
- 规则：`^(?:🦌|鹿)$`、`^补(?:🦌|鹿)([0-9]+)$`、`^戒(?:🦌|鹿)([0-9]*)$`、`^看(?:🦌|鹿)$`、`^(?:🦌|鹿|戒🦌|戒鹿)榜$`、`^帮(?:🦌|鹿)(.*)$`、`^添加(?:🦌|鹿)友(.*)$`、`^绝交(?:🦌|鹿)友(.*)$`、`^我的(?:🦌|鹿)友$`。Priority 36，Events `message`，声明 `messages`/`storage`/`render`；普通 app 默认装配，`DisableBuiltinPlugins` 下仍隔离全部业务插件。
- 存储：月记录 `deer:month:<accountID>:<YYYY-MM>`，值为 `{"version":1,"month":"YYYY-MM","users":{"<uid>":{"days":{"<day>":<count>}}}}`；好友记录 `deer:friends:<accountID>:<ownerID>`，值为 `{"version":1,"owner":<id>,"trusted":[<ids>]}`，只保存规范正 ID、升序，不保存昵称。状态按机器人账号隔离，同账号同用户跨群与私聊共享；`YYYY-MM` 覆盖跨年。缺失、损坏与存储失败严格区分；损坏记录返回错误并**拒绝覆盖**。
- 状态语义：`鹿` 同日累计；`补鹿N` 仅 1..今天，空/零置 1、已有正次数保持不变；`戒鹿` 当天减一最低 0，`戒鹿N` 当天减一、过去清零；日期 0、未来、解析失败、单日溢出或月合计溢出均提示且不写；查看、榜单与好友列表只读；`戒鹿` 在空状态会持久化一条零记录（对应“有月记录且合计零可入榜”）。
- 好友：A 添加 B 表示 **B 可帮 A**（不是 A 可帮 B）；文案固定写明授权方向。每个 owner 独立键，添加/绝交只改发送者自己的列表；重复操作幂等且不重复写；精确 `int64` 集合，不使用字符串子串；损坏、缺失、Get/Set 失败分别处理。添加/绝交保存成功后昵称查询或渲染失败，仍保留“已成功”的事实。
- 帮鹿：只有目标明确授权当前发送者，才给目标当天 `+1`；每条有效命令一次；未授权不创建月记录、不写授权、不调用渲染；群聊目标必须属于当前群，查询失败/不存在不计数；私聊用明确目标与同样授权规则，不查询群成员，名称可回退 ID。源码没有每日帮助额度，Go 不新增额度；更新同一份单键月记录，月历与榜单立即一致。
- 目标解析：好友命令与帮鹿统一为“明确 At > 引用消息发送者 > 命令尾部数字 ID”。引用使用公开 SDK `ReplyTargetID` + `Query.GetMessage`，校验返回 `UserID`/`Sender` 与会话一致；高优先级目标无效或查询失败时明确拒绝，不回退低优先级。At 精确解析字符串/整数/JSON 数字，拒绝小数、NaN/Inf、溢出、非正数、未知类型、AtAll 与多目标。
- 并发：月记录完整读—判—改—写由可回收月份键锁保护；好友添加/绝交持 owner 好友键锁。帮鹿唯一双锁顺序为 **好友键锁 → 月份键锁**，授权读取在好友锁内，保存完成后昵称查询、渲染、发送在锁外；绝交只持好友锁，无反向路径。撤销在帮鹿持好友锁期间等待；撤销完成后才检查授权的帮鹿拒绝；撤销前已完成检查与保存的帮助成功。只承诺单进程同步。
- 计数与卡片：`int64`，赋值前检查单日与月合计 `MaxInt64`，拒绝且不写；展示端 `>99` 显示 `x99+`，真实值不截断。月历 700 CSS px、2x、`#ready`、`document_stable`；好友卡 700 CSS px、纯内联、名字 + ID 两列、群聊前 20 行并注明范围/总数；长名与长状态截断，避免撑破卡片。文本降级包含月份、用户、状态、合计、非零日期/榜单区间/好友范围。
- 查看与榜单：`看鹿` 查看自己；群聊明确 At 时用 `GetGroupMemberInfo`，失败再用 `GroupMemberList` 区分“成员不在本群”与“查询失败”；多目标、AtAll、非法 At、私聊 At 均有确定提示。榜单只读当前账号、当前月、当前群成员中已有月记录的用户；普通榜降序、戒鹿榜升序、同数 ID 升序；完整排序后取前 20，并注明总人数/区间；零合计可入榜，完全无记录成员不凭空创建。
- 与原版差异：补签不把已有多次覆盖为 1；非法日期改为明确提示；月份用 `YYYY-MM`；同分按用户 ID 确定性排序；榜单只展示前 20；好友授权改为精确集合并修复 `String(...).includes` 子串误授权；好友列表增加群查询失败区分、私聊全部 ID 与 20 人截断；帮鹿增加群成员校验与好友锁→月份锁语义；原版无每日额度，Go 也不设。详见 `docs/deer-source-comparison-2026-11-16.md`。
- 测试：状态表/边界/18 类损坏月记录/读写失败/锁回收、跨群与私聊共享、账号隔离、跨月跨年、单时钟快照、重复补签不减、月合计与单日溢出、At 精确解析、好友授权方向/账号隔离/跨群跨月/目标优先级/重复幂等/只读/并发/失败恢复、帮鹿精确防子串/群成员/双锁撤销竞争/20 并发/无额度、fake OneBot WS 全链路及超 8 MiB 文本降级；真实渲染请求由 `deer_render_smoke_test.go` 从实际处理器导出 12 例。

### 真实浏览器卡片（deer）

- `TestCaptureDeerRenderRequests` 通过 `DEER_RENDER_SMOKE_REQUESTS` 从真实处理器导出 12 个请求到 `F:\Work\音无\verification-logs\deer-render-requests-20261116-batch3.json`（74,555 字节）。`go-render/internal/renderer/browser_smoke_test.go` 的 `RENDER_SMOKE_DEER_REQUESTS` 期望 12 例，同批 logier 期望 24 例、help 期望 8 例（Batch 10 起，含自定义命令两页）；无 skipped 才 PASS。
- 使用本机 Edge `C:\Program Files (x86)\Microsoft\EdgeCore\157.0.4341.46\msedge.exe` 与真实 `go-render` 渲染到 `F:\Work\音无\verification-logs\deer-cards-20261116-batch3\`，deer 12/12、logier 10/10，22/22 子测试 PASS，纯 deer 18.68s、整体 18.793s、exit=0，日志 `browser-smoke-20261116-batch3.log`。
- 既有 8 张 deer 与上一轮尺寸/字节一致：普通 6 周 1400×1564/262,489 B；4 周 1400×1196/209,476 B；闰年二月 1400×1380/242,636 B；六周含 0/1/99/100 为 1400×1564/267,310 B；长名 1400×1564/270,072 B；普通榜 1400×940/187,564 B；戒鹿榜 1400×940/190,415 B；25 人截取 1400×2380/316,598 B。
- 新增 4 张：好友普通卡 700×302 CSS / 1400×604 PNG / 164,807 B；25 人长名好友卡 700×1130 / 1400×2260 / 261,252 B；帮助成功卡 700×782 / 1400×1564 / 265,285 B；长名帮助卡 700×782 / 1400×1564 / 274,739 B。全部小于 8 MiB。
- 目视确认：好友卡中文、授权方向副标题、ID 列、边框、页脚正常；25 人卡只显示 20 行，首行长名截断，范围/总数正确且无裁切；帮助成功卡日 16 ✓、状态含“帮助成功”、合计 1；长名帮助卡名称与状态均截断且不溢出。logier 十张字节与旧回归一致，证明共享渲染代码和 harness 未回归。
- 「四周闰年二月」在周一为首列下不可能（闰年 2 月 29 天＋偏移必 ≥5 行）；以 `2021-02`（4 周）与 `2028-02`（闰年 5 周）分别覆盖，作为已登记口径差异。

### 原版对照与边界（deer）

- 已只读核对 `apps/core.js`（物理 251 行，`helpLu` 209–251）、`apps/leaderboard.js`（物理 79 行）、`apps/friends.js`（物理 189 行，`add` 74–119、`del` 121–166、`my` 168–188）、`utils/core.js`、`utils/redis-util.js`、`utils/common.js`、`constants/core.js`、`model/leaderboard.js` 与 `leaderboard.html`。逐项结果见 `docs/deer-source-comparison-2026-11-16.md`，迁移状态与证据分级见 `docs/deer-migration-inventory-2026-11-16.md`。
- 一致：五个个人/帮助命令正则、四个好友命令正则、周一为首列、当天减一最低 0、过去日期清零、查看自己/明确 At、群成员过滤、普通榜降序与戒鹿榜升序、A 添加 B 表示 B 可帮 A。
- Go 增强/修复：`YYYY-MM` 账号隔离键、补签不减少已有次数、无效日期明确提示、At 精确解析、单日/月合计溢出前置拒绝、同分 ID 升序、榜单前 20、损坏记录不覆盖、按键锁并发、零记录可入榜、好友精确授权与 owner 独立键、群查询失败不等于没有好友、私聊 ID 回退、帮鹿群成员校验、好友锁→月份锁、离线内联卡片。
- 未迁移：旧 Redis `Yz:deer_pipe:core:sign` 与 `Yz:deer_pipe:core:friends` 的数据迁移；原版 PNG/MiSans 字体与 Puppeteer 流程；添加/绝交后立即附图的交互（Go 为文本确认 + 独立列表卡）。字体 8,073,152 B **小于 8 MiB**，继续不引入的理由是体积仍大且系统字体已满足离线契约。
- 证据边界：原版仅静态源码只读核对；fake OneBot WS 使用合成账号；真实 Edge 只证明卡片渲染；29 次脱敏聚合只用于排序。**不能宣布整个 deer、logier 或 B2 已完成。**

### 原版源码对照与旧数据边界

已只读核对仓内 `Jrys.js`、`Sign.js`、`marry.js`、`SuanGua.js`、`EmojiHub.js`、`help.js` 与 `Help/` 主题、`welcome.js`、`exit.js` 及 `data/welcome.json`（含 `utils/getdate.js`、`suangua.json`、`EmojiReg.json`、`EmojiIndex.json`），逐项记录见 `docs/logier-source-comparison-2026-11-16.md`。五个业务插件的命令正则一致，但完整行为并不对等：原版无历史记录首次悔签会消耗当日额度，Go 版首签不消耗；原版签到同分共享名次，Go 版按用户 ID 破同分；原版今日老婆在检查日期前总是先查群成员，Go 版同日复用不查；原版硬编码排除账号 `2854196310` 未带入；原版远程头像/字体与 Puppeteer 卡片改为离线 HTML + 文本降级。算卦方面，原版无历史首次悔卦先占位再重抽（2 次随机），Go 只抽 1 次但最终消耗额度；原版实际只截随机装饰图，Go 发完整卦文卡片；原版悔卦命令漏剥前缀，Go 剥离四种前缀；JS `$` 可匹配末尾换行而 Go 不匹配。表情包仓库方面，原版远程 `BASE_URL`/本地 resources 未接入，Go 默认只发“素材暂不可用”；原版 custom 概率可绕过黑名单，Go 先查黑名单。帮助菜单方面，原版静态 20 条与 DIY/主题资源未迁移，Go 只列当前运行且启用的切片。进退群方面，原版欢迎语带 `q1.qlogo.cn` 头像、Redis 30s CD 无账号维度；Go 内嵌 126 条欢迎语、At+文本、账号/群 30s KVStore 冷却、无头像；退群原版带头像和 `member` 名称，Go 仅身份一致的现有名称+纯文本、不查询已退成员。原版 Redis 键与当前 SDK 命名空间、JSON 字段及账号维度不同，当前没有旧数据迁移。累计天数、账号隔离、私聊跳过群榜、离线寄语、安全模板与文本降级属于既有 Go 规范，不因对照而撤销；是否迁移旧数据及是否调整未决兼容差异需要另行决策。16 个尚未迁移的 logier app 及观测口径见 `docs/logier-migration-inventory-2026-11-16.md`。

### 真实浏览器卡片与发送上限验证（2026-11-16，旧版式）

> 本节及 Batch 3/7/8/9/10 的 640/1433 帮助尺寸是 **2026-11-17 原版样式重做前** 的历史证据。当前 825/1278 版式的 16 张新截图与请求见 `verification-logs/style-20261117/`，不能把本节旧图当作本轮版式通过依据。

- `TestCaptureLogierRenderRequests` 从实际插件处理器导出普通运势、长昵称运势、重复签到、长寄语签到、今日老婆首次、同日重复和长新娘名七份原始 HTML；`go-render/internal/renderer` 的 `TestChromedpSmoke` 使用本机 Edge `157.0.4341.46` 和真实 `go-render` 渲染，未开放页面公网访问。
- 输出目录：`bench/env/results/logier-cards-20261116-marry-rerun/`。运势 CSS 480×700、缩放 2，PNG 为 960×1400；签到 CSS 480×620、缩放 2，PNG 为 960×1240（旧版式；2026-11-17 已改为 800×720/780）；今日老婆 CSS 480×640、缩放 2，PNG 为 960×1280。七张 PNG 均小于 8 MiB。已逐张目视检查中文字体、长昵称/长寄语/长新娘名换行、重复签到与同日复用文案、底部边框和页脚；最终版本无内容横向溢出或底部裁切。
- 冒烟同时修复了签到模板缺少 `#ready` 等待节点的问题；长寄语最初挤出页脚，后改为紧凑排版并重新生成确认。截图和请求 JSON 属于本机证据，不作为 fake WS 或真实账号证据。首次七例运行中 `marry-repeat` 单例耗时 28.4s、总耗时 38.41s；原样重跑为 0.96s、总耗时 13.35s，未改动任何检查项，按一次浏览器瞬时停顿记录。
- `jrys_e2e_test.go`、`sign_e2e_test.go` 与 `marry_e2e_test.go` 另用 **可完整解码的 2048×2048、超过 8 MiB 且低于 32 MiB 响应上限的 PNG**，经过真实渲染 HTTP 客户端、应用桥接、SDK 门面和插件回复，确认 fake OneBot WS 收到的是包含“渲染图片超过 8 MiB，已改为文字结果”的完整文本而非图片。`marry_e2e_test.go` 同时验证同日第二次命令不再发出 `get_group_member_list`。该用例是 fake WS 证据，不是浏览器或真实 QQ 证据。
- **2026-11-16 B2 收口扩展到十张**：导出入口新增 `suangua-first`、`suangua-exhausted`、`suangua-long-all`，`TestChromedpSmoke` 的期望数改为 10。使用真实 Edge `C:\Program Files (x86)\Microsoft\EdgeCore\157.0.4341.46\msedge.exe` 渲染，输出目录 `F:\Work\音无\verification-logs\logier-cards-20261116-171218`。七张既有卡片与基线 `logier-cards-20261116-153929` **逐字节相同**（656507/707992/586509/698125/698931/699962/720023 字节），证明模板未被本轮意外改动。三张算卦卡片为 560×900 CSS、2x、PNG 1120×1800：`suangua-first` 885486 字节、`suangua-exhausted` 907954 字节、`suangua-long-all` 991194 字节，均小于 8 MiB。长昵称/长问题最初与右上“卦”印章轻微重叠，给 `.requester` 与 `.question` 增加 `padding-right:84px` 后重导出并重渲染；最终十张全部 PASS（10.9s），目视确认中文、卦爻换行、正文、页脚、边框与无底部裁切。十份 HTML 均无 `http://`/`https://`/`src=`/`href=`/`@import`/`url(` 外部引用。
- 同批复跑浏览器出站回归：`TestChromedpEgressRealBrowser` 在 `AllowNetwork=false` 时 HTTP 0、WebSocket 握手 0；`true` 时 HTTP 1、WS 2；`TestChromedpInlineCardStillRenders` 4110 字节、320×200 通过。日志 `F:\Work\音无\verification-logs\browser-cards-20261116-171218.log` 与 `browser-regression-20261116-171300.log`。该回归只统计 HTTP/WS 到达次数，不等于完整 WS 会话，也不证明 WebRTC/Direct Sockets/QUIC 等非 HTTP 代理通道隔离。
- **2026-11-16 Batch 3 最终浏览器复跑**：真实 Edge `157.0.4341.46` + 真实 `go-render` 同批渲染 logier 10、deer 12、help 3，25/25 子测试 PASS，测试 20.77s、整体 20.885s，日志 `F:\Work\音无\verification-logs\browser-smoke-20261116-batch3-final.log`，输出 `F:\Work\音无\verification-logs\final-browser-20261116-batch3\`。logier 10 张与 deer 12 张和上一轮（`logier-cards-20261116-171218` / `deer-cards-20261116-batch3`）**逐字节相同**，证明帮助/通知改动未影响既有卡片。新帮助正常卡因新增“进退群通知”分组变为 640×806 CSS / 1280×1612 PNG / 390680 B；空态 1280×840 / 259673 B；长条目 1280×1120 / 327921 B，均 < 8 MiB。已目视确认新增分组、At/30 秒说明、退群纯文本说明、空态、截断与页脚；请求文件 `help-render-requests-20261116-batch3.json`。进退群本身只有文本，不制造“通知截图验证真实 QQ”的结论。
- **2026-11-16 Batch 3 最终回归（batch7）**：真实 Edge `157.0.4341.46` + 真实 `go-render` 同批渲染 logier 13（含 CP 首次/重复/长名）、deer 12、help 5，30/30 子测试 PASS，`TestChromedpSmoke` 24.91s、整体 27.805s、exit 0，日志 `F:\Work\音无\verification-logs\browser-smoke-20261116-batch7.log`，输出 `F:\Work\音无\verification-logs\browser-smoke-20261116-batch7\`。与 batch6 相比，既有 10 张 logier、2 张 CP 与 5 张 help 共 17 张**逐字节相同**；12 张 deer 与 `deer-cards-20261116-batch3` **逐字节相同**，22 张既有卡片零差异，证明 CP 跨群过滤、重试与长名用例未影响既有模板。新增 `cp-long-name` 960×1280、735579 B；`cp-first`/`cp-repeat` 仍为 732502/732724 B。三张 CP 均已目视：没有“请求者名片 的今日CP”重复文案，label 为“今日配对结果”，右下 `♡` 水印未被裁切，六字长名可读且页脚完整。同批 `TestHelpCardGeometry` 2.78s PASS，证据 `help-geometry-20261116-batch7.json`。
- **2026-11-16 Batch 8 塔罗与帮助回归**：真实 Edge `157.0.4341.46` + 真实 `go-render` 渲染 20 例 logier（原 13 例 + 新增 7 例塔罗）20/20 PASS、35.50s，输出 `F:\Work\音无\verification-logs\tarot-smoke-batch3\`；7 张塔罗 PNG 尺寸/字节见 `plugins/logier` 的 `logier.tarot` 小节，全部 < 8 MiB。随后渲染 help 5 例 + deer 12 例，17/17 PASS、43.06s，输出 `F:\Work\音无\verification-logs\smoke-help-deer-batch3\`；帮助五张 CSS 高度为 1433/420/560/1213/895，PNG 1280×2866/840/1120/2426/1790，均 < 8 MiB。`TestTarotCardGeometry` 7/7 PASS（38.87s，`tarot-geometry-20261116.json`），`TestHelpCardGeometry` 5/5 PASS（21.27s，`help-geometry-20261116-batch8.json`）。
- **2026-11-17 Batch 8 最终复跑**：用同一组请求一次渲染 37 张业务卡，37/37 PASS（测试 33.49s），日志 `F:\Work\音无\verification-logs\browser-smoke-20261117-batch8-final.log`，输出 `F:\Work\音无\verification-logs\batch8-final-20261117\`；37 张 PNG 与前述两目录及 batch7/deer 旧证据**逐字节相同**。`TestTarotCardGeometry` 7/7 PASS（11.89s，日志/JSON `tarot-geometry-20261117-final.log`/`.json`），`TestHelpCardGeometry` 5/5 PASS（4.85s，`help-geometry-20261117-final.log`/`.json`）。两轮均为真实浏览器 + 真实处理器请求导出，不是真实 QQ 账号证据。

- **2026-11-17 Batch 9 塔罗文案与可选本地图库**：Batch 1 `2f8e65a` 自然化塔罗三牌/问题/离线说明文案，彩虹眉题改为“彩虹牌”，新增混合正逆位三牌与彩虹 0 号真实 Edge 证据；Batch 2 `7f2853a` 新增有界只读本地图库快照（固定 manifest、根约束、1 MiB/256 文件/64 MiB 预算、完整解码、并发/取消、夹具测试）；Batch 3（本提交）新增 `plugins.emoji_library_root` 装配、同一快照注入 emojihub/poke、稀疏分类选择、poke 内联图片边界、普通 YAML + fake OneBot e2e 与帮助动态文案。最终真实 Edge `157.0.4341.46` 一次渲染 24 logier + 12 deer + 6 help = 42/42 PASS（35.47s，`verification-logs/batch9-20261117/browser-smoke-batch3-final.log`，输出 `cards-batch3-final/`）；30 张既有卡（13 非塔罗 logier、12 deer、5 旧 help）与 batch8 逐字节相同，7 张旧塔罗因文案/高度变化、4 张新塔罗与 1 张图库帮助卡新增，共 12 张变化件逐一有预期。塔罗几何 11/11、帮助几何 6/6 PASS（10.29s，`tarot-geometry-batch3-final.json`/`help-geometry-batch3-final.json`），间距分别 8.00/6.00 px，说明与页脚的重叠界线已收紧到说明底部；新图逐张目视。只有 fake OneBot、临时图库夹具与真实 Edge，仍无真实 QQ、旧 Redis、Node 黄金差分；符号链接越界用例因 Windows 权限 skip，不能报告为已验证通过。

- **2026-11-17 Batch 10 有界自定义图片命令**：Batch 1 `491d142` 新建 `plugins/logier/customapi.go` 与共享 `message_text.go`（把 `emojiHandlerEventText` 抽成 `messageText`），实现 `logier.customapi`（priority 5000、仅 messages、`commands` ≤32 KiB/≤32 条/字段 1..64 rune、保留命令 `#图片指令`、`[]` 清空、畸形整份失效、完整文字精确匹配、单次 provider 取图并重建最小内联图片）；Batch 2 `1d42f95` 在 `app.New` 注入同一 `emojiLibrary` 快照、加 `config.example.yaml` 段与 `customapi_e2e_test.go`（`config.Load`→`app.New`→fake OneBot 逐字节 PNG/JPEG/动画 GIF），并断言 bench 不注册；Batch 3（本提交）新增 `#图片指令` 有界目录、`CustomAPIHelpVisible` 与帮助“表情包”组条目、真实落盘图库夹具下的 app 可见性测试、目录/handler/help 三方一致性测试、Windows junction 边界测试与六份文档同步。真实 Edge 只重跑帮助 8 例（`help-render-requests-batch10.json`）：`TestChromedpSmoke` help 8/8 PASS（7.91s，输出 `cards-batch3/`），`TestHelpCardGeometry` 8/8 PASS（4.42s，`help-geometry-batch10.json`）；旧六张与 batch9 **逐字节相同**，新增 `help-customapi-1` 640×1376/1280×2752/477023 B 与 `help-customapi-2` 640×560/1280×1120/305326 B 已目视。logier/deer 请求本轮未重跑，仍以 batch9 的 24+12 为准。只有 fake OneBot、临时图库夹具与真实 Edge，仍无真实 QQ、旧 Redis。
- **2026-11-17 Batch 11 customapi 冲突保留与门禁产物隔离**：Batch 1 `a989336` 新增 `internal/plugin.MessagePatternClaims`（只读注册表、只认 Pattern 非空的 `message` 规则、catch-all/notice 不保留、动态 Load/Unload 即时生效）与 `CustomAPIReservedFunc`，customapi 命中保留字面时静默 `sdk.Next`，目录/帮助改走统一 `classifyCustomAPICommands`，空态扩为四种并区分“重名/缺素材/混合”；Batch 2 `94dafb5` 在 `app.New` 注入 `MessagePatternClaims` 闭包并补 `customapi_reserved_e2e_test.go`（真实 `config.Load`→`app.New`→fake OneBot + fake render，覆盖默认层/普通组/账号:组/私聊、仅冲突/混合/清空/禁用/缺分类，断言冲突字面只有一条内置问候且无图片、帮助 HTML 仅冲突时不含 `#图片指令`）；Batch 3（本提交）重写 `scripts/Test-Go.ps1` 的构建产物处理（每次运行独占 `gotmp/build-output/build-<时间>-<随机>`、`go build -o`、`finally` 只回收本次目录、重解析点与路径校验、回收失败如实记录且不覆盖原失败码），并用仓库外合成 fixture 验证成功/编译失败/测试失败/清理失败四条路径；六份文档同步。验证：`go test -count=1 -p 1 ./internal/plugin ./plugins/logier ./internal/app ./internal/config` 全 PASS，Batch 1/2/3 的 Fast 分别 34.17s/32.54s/PASS，最终 Full 见本轮唯一报告。帮助 8 例请求重新导出为 `help-render-requests-batch11.json`，46,898 B 与 batch10 **SHA-256 相同**，因此没有重跑 42 张图，继续引用 batch10 的 PNG/几何证据；仍无真实 QQ、旧 Redis 或真实 21 类素材。
- **2026-11-17 Batch 12 按机器人账号选择本地图库**：Batch 1 `30630ab` 新增 `plugins/logier/emoji_account.go`（`EmojiProviderForAccount` + 不可变 `emojiSelection`；selector nil 保持 legacy，非 nil 则答案权威，返回 nil 即该账号无素材、不回退默认根/占位图），poke/emojihub/customapi 在 enabled 检查后按 `c.Event.SelfID` 只选一次，分类列表/候选池/取图/目录共用该结果，并新增三条账号级无素材文案与按账号帮助 notice/描述/`#图片指令` 可见性；Batch 2 `29f3b6d` 新增 `internal/config/emoji_library_roots.go`（`plugins.emoji_library_roots` ≤16 条，键/值严格 YAML 校验、显式空串禁用、`null` probe、程序化表复查）与 `internal/app/emoji_accounts.go`（默认根优先、账号 ID 升序、同 `filepath.Clean` 根共享快照、聚合原始图片 ≤64 MiB、错误定位配置项/账号，`DisableBuiltinPlugins` 仍跳过），普通装配和帮助按账号注入；Batch 3（本提交）新增 `plugins/logier/account_library_e2e_test.go`（真实 `config.Load`→`app.New`→fake OneBot 双账号：默认根+10→A/11→B/12 显式空/13 未映射，覆盖同群同命令字节隔离、私聊、poke、emojihub 黑名单、customapi 目录/缺分类/混合文案、`早上好` 单条、帮助 HTML 按账号、启动后删 A 源仍发旧字节；无默认根时 10/11 正常、13 不借图），`help_render_smoke_test.go` 新增账号请求导出，`config.example.yaml` 与五份文档同步。验证：四包单测与 Fast 全 PASS，最终 Full 见本轮唯一报告；帮助 8 例请求 `help-render-requests-batch12.json`（46,898 B）与 batch11 **SHA-256 相同**，账号 4 例 `help-account-render-requests-batch12.json` 的 10/11/13 第 1 页与 batch10 `help-customapi-1`、12 与 `help-normal` **逐字节相同**，故未新渲 PNG/几何；本轮运行环境无 Edge，没有重跑真实浏览器。已知瑕疵：`29f3b6d` 正文误写 `ifp.Clean`（应为 `filepath.Clean`），按不 amend 保留。仍无真实 QQ/账号、旧 Redis、Node 黄金差分、真实 21 类素材。

- **2026-11-17 Batch 13 账号帮助三态收口**：Batch 1 `1933725` 在 `help.go` 增加第三态 `helpNoticeAccountNoMaterialText`（“当前账号没有可用表情素材，相关表情命令只返回文字说明”）与不可变 `noMaterialCatalog`；`NewHelp` 在 `Catalog` 为 nil 时同时构建有图库与账号无素材两份目录；`handle` 三分支：选择器为 nil 保留旧 `EmojiLibrary` 布尔，选择器判定当前账号无素材时使用账号级 notice/目录并覆盖旧布尔、不回落默认根/占位图，判定有素材时使用图库文案。账号级两条描述为“当前账号没有可用素材；命令只返回文字说明”“当前账号没有可用素材；戳一戳只回复文字说明”，`#图片指令` 仍由 availability 隐藏。测试覆盖旧默认 false、旧图库 true、选择器覆盖 `EmojiLibrary:true`、空菜单、并发分类、自定义 Catalog 双状态，并新增 `TestHelpNoMaterialAccountCopyIsIsolatedAndBounded`；`help_account_test.go` 账号 11/12、`help_render_smoke_test.go` 与 `account_library_e2e_test.go` 的旧断言改为账号级语义并禁止旧默认/占位图。Batch 2 `d8e69b4` 给共享 fake render 增加默认关闭的 `renderFail`，普通装配下逐页断言帮助 notice、真实 `send_msg` 目标与单段 text、账号 12 在 render 500 仍只发一条完整 At+text 菜单，并新增旧单根与零配置保持旧文案的回归。Batch 3（本提交）重写账号导出为 7 场景、同步六份文档并执行 `gotmp` 清理。验证：overlay 修前 FAIL、修后 PASS；定向 `TestHelp|TestAccountLibraries` PASS 8.796s；四包单测 PASS exit0 27.77s（Batch 1）/29.41s（Batch 2）；Fast PASS exit0 44.21s（`3dc6c5f`）/33.77s（`1933725`）；Batch 3 Fast 与最终 Full 见本轮唯一报告。迁移计数保持 13 个 Go 切片 / 12 个未迁移 app。本机无 Edge/Chrome，未声称真实浏览器验证账号无素材卡。

## M0 离线契约回放（2026-11-17）

`internal/contractreplay` 把已审阅的插件契约定为版本化离线门禁，而不是新增一套运行时。manifest 采用 `SchemaVersion = 1`、`SuiteName = "otonashi-m0-contract-replay"`，严格拒绝未知字段/尾随 JSON/重复 case/超限（4 MiB、64 case、256 KiB 单事件、64 action、32 error、128 store op 等）。规范事件把原始 OneBot 事件的全字段按 snake_case 输出，比较器逐项检查事件/解码错误、规则序列、动作与 wire echo/result、错误分类、存储 op/value/ttl/result；数字用 `big.Rat` 精确比较，`base64://` 只显示长度。`RunManifest` 每例 45s 超时，状态只有 `PASS`/`FAIL`/`NOT_RUN`/`ERROR`，只有 `PASS` 计成功。加载期还执行闭合 profile/transport/trace 校验、`synthetic-complete` 与 `missing_fields` 冲突拒绝、decoder 断言存在性检查；`unresolved` 差异固定为 `NOT_RUN` 并带理由，直接构造 `Case`/`RunCase` 也绕不过执行前复检。

三份清单当前共 37 例：`decoder-manifest.json` 6 例（真实 `onebotv11.DecodeEvent` + 2^53+1 ID、混合/未知段、空/非数组/缺 message、notice 身份回填）；`b1-core-manifest.json` 16 例（规则顺序/`Next`/`Stop`、accept 三种返回值、主人/群主/管理员与私聊绕过、分层配置、存储 6 类 op 与 seed、handler 错误、wire API 非零 retcode）；`b1-plugin-manifest.json` 15 例（`#撤回` 双重删除/静默/精确 int64、poke 自戳与阈值/失败回落/账号素材/禁用、system 与 poke 共存）。profile 为闭合注册表：`decoder.static`、`core.*`、`b1.system`、`b1.poke`、`b1.product`。

从 `Otonashi` 目录可复跑：

```powershell
& 'F:\Work\音无\tools\go\bin\go.exe' run ./cmd/contract-replay `
  -manifest internal/contractreplay/testdata/decoder-manifest.json `
  -manifest internal/contractreplay/testdata/b1-core-manifest.json `
  -manifest internal/contractreplay/testdata/b1-plugin-manifest.json
```

`-manifest` 可重复；stdout 是确定性 JSON 报告（suite/version、每例来源/coverage/runnable/status/reason/diffs、汇总），不写时间戳或随机数；stderr 是人类摘要；`-json` 可额外落盘 0600 文件；退出码 `0` 全 PASS、`1` 有 FAIL/ERROR/NOT_RUN、`2` 用法/IO/schema/suite 不一致/跨清单重复 case。`cmd/contract-replay/main_test.go` 现已把入口纳入标准 `go test`：在临时目录构建一次真实二进制，覆盖 37 例两次稳定、改错 expected 的 exit 1 与 `case_id`/路径、缺文件/坏 JSON 的 exit 2、四类元数据变异永不 PASS、以及额外期望 action 的负向比较。`internal/contractreplay/product_test.go` 复用同一 `b1/system/recall/master-wire` 清单例的事件、策略与 `expected.actions`，走 `config.Load → app.NewWith(DisableBuiltinPlugins + system) → 假 OneBot → dispatcher → plugin manager → system → wire` 薄装配，并以 `App.Run` 的 dispatcher drain 返回作为完成屏障，再用 `CompareObservation` 核对动作/echo/响应，而不是固定 sleep（只注册一个产品插件，不是全量插件回归）。关闭路径由 harness 明确拥有 cancel、客户端退出信号与 5s 有界 join，清理超时计 `ERROR`。

限制：本轮只启用 `synthetic` + `static-spec` + `synthetic-complete`；没有历史日志脱敏 manifest，也没有 Node 黄金差分，不能把 synthetic 回放当成原版运行时证据。真实 QQ、真实图库素材、除 `send_msg`/`delete_msg` 外的动作与完整 built-in 装配仍未覆盖；未执行例保持 `NOT_RUN` 并带原因。详见 `docs/contract-replay-m0.md`。

## 尚未覆盖

- 真实 SnowLuma 文字入站/回复已用受限实例确认部分用例（观察到私聊签到、私聊帮助、群早上好、两次计划外群帮助；原计划六项中三项未观察到，不能记为全部通过）；旧实例图片路径仍只验证文字降级，当前签到/帮助卡片已用 Edge 157/Tabbit 离线验证但未接入真实 SnowLuma 实例；客户端实际展示、角色数据与旧 2536 链路停用方式仍未验证；当前可见外部账号 `2406354517` 不在线。
- M0 历史日志脱敏 manifest 与 JS/Go 黄金差分；当前 `contract-replay` 只运行 `synthetic` + `static-spec` + `synthetic-complete`（decoder 6 / core 16 / B1 插件 15，共 37 例），详见 `docs/contract-replay-m0.md`。
- 磁盘插件发现、JS 宿主、更完整的账号模型、通配事件兼容及业务插件迁移；现有普通规则短路语义尚未完成 JS/Go 差分验证。M4 已落地 `builtin.system`、`logier.poke`、`logier.jrys`、`logier.sign`、`logier.marry`、`logier.suangua`、`logier.emojihub`、`logier.hello`、`logier.cpmaker`、`logier.customapi`、`logier.tarot`、`logier.help`、`logier.welcome`、`logier.exit`、`deer.core` 十五个切片；其中 `logier.poke` 的 GPT 服务未接线，`logier.poke`/`logier.emojihub`/`logier.customapi` 已支持 `emoji_library_root` 默认根与 `emoji_library_roots` 按账号覆盖的本地只读快照，但没有随包真实素材，也没有真实 21 类图库证据，`logier.customapi` 不迁移旧 `FunctionName` 正则与 `imageUrls` 远程图源，`logier.hello` 只有 Go 原创离线语料、不复刻 GPT 文案，`logier.cpmaker` 用离线卡片替代远程 CP 图片接口，`logier.tarot` 用离线三模式卡片替代 Gitee 牌面/Puppeteer/GPT，`logier.help` 已复刻原版默认主题版式、三列、图标 sprite、角色图与底纹，但未迁移 `HelpTheme.js` 的 DIY/实例主题切换；`logier.welcome`/`logier.exit` 使用离线纯文本且不迁移旧 Redis 冷却/头像，`deer.core` 的旧 Redis 迁移与真实账号接入尚未开始（好友与帮鹿已迁移）。
- 原版 `Jrys.js`/`Sign.js`/`marry.js`/`SuanGua.js`/`Tarot.js`/`EmojiHub.js`/`CustomApi.js`/`help.js`/`welcome.js`/`exit.js`/`CPmaker.js`/`Hello.js` 已完成静态源码级逐项对照，但 Node 核心及其他 12 个 logier app 尚未完成同等范围差分；本文对照不读取或迁移真实旧数据，也不构成原版运行时、真实 QQ 或完整行为对等证据。剩余功能与观测口径见 `docs/logier-migration-inventory-2026-11-16.md`；deer 已完成个人月历、群成员查看、当前群月榜、持久好友管理与帮鹿，但旧 Redis 数据迁移与真实账号接入仍未开始，不能视为 deer 全量迁移。
- 默认离线表情包仓库只有分类索引，没有图片字节；默认回复“素材暂不可用”。`plugins.emoji_library_root` 是可选默认根，`plugins.emoji_library_roots` 可把机器人账号映射到独立只读快照（显式空串表示该账号无素材）；但本仓库不随附真实 21 类素材，账号选择不等于真实图库迁移，旧 `BASE_URL`/`EmojiPath`/`SendPicRandom` 与在线下载仍未接入，不能报告为真实表情库已迁移。
- 算卦卡片与原版存在已登记差异：Go 单次完整卦文卡片，不复刻原版随机装饰图、预备消息与 10 秒撤回；JS/Go 正则对末尾换行的处理不同。
- 除 `send_msg`/`delete_msg` 外的动作，以及转发、合并转发等完整消息能力。
- Redis、持久化会话、LevelDB 兼容迁移、cron 调度、媒体 worker、灰度 owner 和回滚。
- `#render` 已改用 `sdk.RenderHTMLTemplate` 做安全模板绑定，但仍是固定测试页面；业务卡片模板已由 `logier.jrys`/`logier.sign`/`logier.marry`/`logier.suangua`/`logier.help` 示范，尚未迁移更多页面与权限规则。
- M2 及后续里程碑。

## 阶段六第一、二批：插件存储、配置快照与 Redis

`Otonashi` 现在提供插件专属的 `sdk.KVStore` 和 `sdk.ConfigView`。应用默认在 `storage.path` 指定的位置创建独立 SQLite 文件；示例配置使用 `data/plugin-state.sqlite`，不会打开或改写旧 Node 数据库。存储命名空间固定为 `yzgo:<plugin>:v1`，插件只能拿到自己的范围。

- `Get` 区分不存在/过期、存储不可用、存储已关闭和调用方取消；`Set` 支持零 TTL 永久保存、正 TTL 过期，负 TTL 拒绝；返回值会复制，删除幂等。
- 插件停止后旧 `KVStore` 句柄立即失效，重新加载同 ID 后可以读取已保存的数据；停止不会清空持久化数据。
- 配置快照先完整校验再发布，失败保留旧版本。配置字段采用旧核心的浅覆盖，群配置顺序为默认、账号默认、群、账号与群；同一事件的会话、accept 和规则共用一个版本，下一事件或下一次任务看到新版本。
- `App.ReloadPluginSettings` 只替换插件设置，核心连接、权限和数据库路径仍需重启变更；不会把 OneBot token 放进插件配置视图。
- 内置 `#note` 命令验证了私聊/群聊、账号和用户隔离、SQLite 重启保留、删除、配置限制以及存储故障提示。
- 新增可选 Redis 后端：将 `storage.backend` 设为 `redis` 并填写 `storage.redis.addr` 后，应用组合根会使用 Redis；默认仍为 SQLite。Redis 命令遵循调用方 context，连接/关闭错误转换为稳定存储错误，不会把 Redis 原始错误或密钥返回给插件。
- 新增显式 Redis legacy 适配器，保留旧核心的 `Yz:...` 原始键、JSON 字节、秒级 TTL 和 `INCR` 计数行为。它只对兼容/迁移代码开放；`Batch` 使用普通 pipeline，逐条返回结果，错误不会被包装成事务成功。`Inspect` 只读取指定键并返回大小、SHA-256、JSON 有效性和 TTL，不返回值也不写回。

本批新增 SQLite 持久化、Redis 适配、TTL、命名空间、并发写入、关闭/取消/损坏数据库错误、配置原子替换、插件卸载重载和 OneBot 重启对话测试。旧 LevelDB/SQLite 数据迁移、持久化会话和媒体 worker 仍在后续批次。

## 运维：可选 pprof 端点与事件并发上限

### pprof 剖析端点（默认关闭）

`cmd/Otonashi` 与 `cmd/Otonashi-bench` 支持可选的 pprof HTTP 端点，用于阶段零的 CPU/block/mutex/heap 剖析采集：

- 默认完全不监听。只有设置环境变量 `YZGO_PPROF_ADDR`（如 `127.0.0.1:6060`）才会启动；未设置或为空时不打开任何端口。
- **只允许 loopback**：地址解析后必须是 `127.0.0.0/8` 或 `::1`。`0.0.0.0`、`::`、空主机名（`":6060"`）以及解析到非回环地址的主机名一律拒绝并启动失败。测试覆盖了非回环地址被拒绝的用例。
- 路径：`/debug/pprof/`（heap/goroutine/block/mutex 等索引页）、`/debug/pprof/profile`（CPU 采样）、`/debug/pprof/trace`、`/debug/pprof/cmdline`、`/debug/pprof/symbol`。
- 采样开销：启用时 block 采样每 10µs 一次、mutex 采样 1/100。对空闲或低负载进程开销可忽略，但会带来额外的运行时记录成本；`stop`（进程退出）会把采样率归零。长期生产进程不要默认开启。
- **生产环境不要暴露 pprof 端点到本机之外**：它可以直接导出进程内存内容和全部 goroutine 栈。仅在单机剖析时使用 loopback 地址，用完后删除环境变量并重启进程。

### 只读健康/状态端点（默认关闭）

`cmd/Otonashi` 与 `cmd/Otonashi-bench` 通过 `observability.status_addr`（或环境变量 `OTONASHI_STATUS_ADDR`，优先于配置）启用只读状态服务：

- 默认空串：不监听任何额外端口。启用后由 `App.Run` 负责启动，进程返回前关闭监听。
- **只允许 loopback**：`127.0.0.0/8` 或 `::1`；`0.0.0.0`、`::`、空主机名（`:6061`）以及解析到非回环地址的主机名在配置校验和启动绑定两处都会被拒绝。
- `GET /healthz`：返回 `200 OK` JSON，给出进程存活与 OneBot 当前连接布尔态。
- `GET /status`：结构化 JSON，包含 OneBot 的 `connected`/`connect_total`/`disconnect_total`/`malformed_events_total`，Dispatcher 的 `delivered_total`/`dropped_total`/`queue_depth`，渲染客户端的 `requests_total`/`failures_total`/`fallbacks_total`，进程级 `trigger_stats`（`triggered_total`/`failed_total`/`denied_total`/`cooldown_total` 与按插件 ID 的 `plugins` 计数），以及运行中插件的 `running` 数量与排序后的 `ids`。
- 响应只包含计数、布尔量与插件 ID；不含 token、URL 凭据、数据库路径或任何消息正文。
- 示例：`observability.status_addr: "127.0.0.1:6061"`。

### `dispatch.max_concurrent` / `dispatch.queue_size`（事件并发与过载）

`dispatch.max_concurrent` 限制同时执行的事件数（配置范围 1–4096，默认 256），同时是 worker goroutine 的数量上限。事件按顺序域分区调度：同一 `(账号, 群)`、`(账号, 私聊用户)` 或 `(账号, 系统事件类型)` 内严格 FIFO 串行，不同分区可并行；新增顺序域只复用 worker 池，不会按分区数量派生 goroutine。worker 在调度队列为空时立即退出，空闲态不常驻。

`dispatch.queue_size` 限制"等待执行槽位"的事件数（配置范围 1–1048576，默认 1024）。事件只在被 worker 取走、真正开始执行时才释放该配额，因此 `QueueDepth()` 精确等于尚未开始执行的事件数，且无论存在多少个不同顺序域都不会越过上限。队列满时 `Dispatch` 立即拒绝该事件，不阻塞 OneBot 读循环，并累加 `DroppedCount()`（接受入队数见 `DeliveredCount()`），同时输出受控结构化告警（最多每秒一条，不记录消息正文）。事件在等待槽位期间若 `ctx` 已取消，worker 会跳过 handler，立即归还配额与 `Wait` 计数。关闭时 `Wait` / `WaitContext` 会先排空已入队事件。

- 默认值按 100 群/2 万发送者轮转的容量验证结果（221 eps、p99 0.47ms）有充足余量；见 `docs/capacity-100-groups-200rps.md`。
- 若要压更高消息速率或接入耗时较长的插件处理，建议先调 `max_concurrent` 到 512 并用基准复测 p95/p99，不要无依据地调大。

### 存储打开预算（60s）

应用启动时插件存储（默认 SQLite）的打开与建表有 60s 预算：

- 这不是正常路径耗时：正常打开在数百毫秒内完成。预算只为吸收本机已实测的机器级 IO 停滞（持续 ~30s、单次采证 30.23s）——停滞期间 modernc SQLite 的阻塞 IO 无法被 context 中断，ctx 只能在 IO 返回后生效，预算必须大于实测停滞才不会把"慢但能完成"的启动判死。
- 文件锁竞争在 `busy_timeout(2500)` 下最多等待 2.5s 后报错，不会占满预算；`busy_timeout` 只约束 SQLite 文件锁等待，`SetMaxOpenConns(1)` 的连接池排队与阻塞文件 IO 不受它限制。权限不足、目录不可写等损坏路径仍然立即报错。
- 若生产日志出现 `open plugin storage: context deadline exceeded`，说明停滞超过 60s 或存储路径有真实故障：先检查磁盘/杀毒/索引服务对数据目录的干扰，再查数据库文件本身。
