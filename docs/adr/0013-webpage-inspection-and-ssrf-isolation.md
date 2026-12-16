# ADR 0013：通用网页截图/正文解析与独立 SSRF 隔离

- 状态：已采纳（2026-11-28，路线 1 Batch 0；2026-12-15 补充网页池请求取消与有界优雅关机，见 §3.3）
- 相关代码：`go-render/pkg/render/api/webpage.go`、`go-render/internal/renderer/ssrf.go`、`go-render/internal/renderer/webpage.go`、`go-render/internal/httpapi/handler.go`、`go-render/cmd/renderer/config.go`、`Otonashi/pkg/plugin/sdk/webpage.go`、`Otonashi/internal/render/client.go`、`Otonashi/internal/plugin/webpage.go`、`Otonashi/plugins/webpage/`
- 相关测试：`go-render/pkg/render/api/webpage_test.go`、`go-render/internal/renderer/ssrf_test.go`、`go-render/internal/renderer/webpage_service_test.go`、`go-render/internal/renderer/webpage_screenshot_test.go`、`go-render/internal/renderer/webpage_extract_test.go`、`go-render/internal/httpapi/handler_test.go`、`go-render/cmd/renderer/config_test.go`、`Otonashi/pkg/plugin/sdk/webpage_test.go`、`Otonashi/pkg/plugin/sdk/stability_test.go`、`Otonashi/internal/render/webpage_test.go`、`Otonashi/internal/plugin/webpage_test.go`、`Otonashi/internal/plugin/webpage_arbitration_test.go`、`Otonashi/plugins/webpage/*_test.go`
- 相关文档：`docs/plugin-development.md`、`docs/README-go-render.md`、`docs/README-Otonashi.md`
- 取代关系：不取代 ADR 0006；ADR 0006 的默认 `POST /v1/render` egress sinkhole 语义保持不变

## 背景

既有 `POST /v1/render` 只接收 HTML，并把网络出站默认锁在 `egressSinkhole`：这是本地卡片模板的安全默认，不能为了网页抓取而放宽。另一方面，用户需要 `#网页截图`、`#解析网页` 与 `#http状态`，这些能力必须访问任意公网 http/https 目标，天然带有 SSRF、DNS rebinding、30x 跳转内网、浏览器资源泄漏与超大图片等风险。若把网页抓取塞进 `POST /v1/render`，就会迫使卡片渲染池获得外网能力，破坏 ADR 0006 的隔离边界。

因此新增一条独立的网页检查链路：独立配置开关、独立端点、独立浏览器池与独立 SSRF 策略；SDK 也以新增能力与新增接口扩展，不修改稳定的 `sdk.Renderer`。

## 决定

### 1. 独立端点与默认关闭

- `go-render` 新增 `POST /v1/webpage`，始终接入既有 `h.requireAuth(...)` Bearer 鉴权中间件。未配置 `-auth-token` 时与现有部署一致为免鉴权；配置后该端点与 `/v1/render` 使用同一 token 校验。
- 新增 `-allow-webpage` / `OTONASHI_RENDER_ALLOW_WEBPAGE`，默认 `false`。为 `false` 时不创建外网浏览器实例、不启动网页代理；端点返回 `webpage_disabled`（HTTP 503），而不是 500。
- `POST /v1/render`、`-allow-network` 与 `egressSinkhole` 的默认策略一字不改。网页能力不使用卡片浏览器池，也不借用 `-allow-network`。
- `/healthz` 保持纯进程存活；`/readyz` 仍只报告卡片渲染池。网页池未开启或网页池单独不可用都不改变既有就绪语义，避免未启用网页功能的部署被探针误杀。

### 2. `POST /v1/webpage` 契约

请求：

```json
{
  "url": "https://example.com/article",
  "mode": "both",
  "options": {
    "width": 1280,
    "height": 900,
    "device_scale_factor": 1,
    "timeout_ms": 15000,
    "wait_until": "load",
    "max_text_runes": 6000,
    "image_format": "jpeg",
    "image_quality": 85,
    "allowed_domains": ["example.com"],
    "blocked_domains": ["ads.example.com"]
  }
}
```

- `mode`：`extract`（默认，只要正文/元信息）、`screenshot`、`both`。
- `url`：≤2048 字节；必须含 host；仅 `http`/`https`；禁止 URL 内嵌 `userinfo`；端口必须在部署白名单内（默认 `80,443`）。
- `width`：1–4096；`height`：1–4096（截图高度上限 4096）。默认 1280×900。
- `timeout_ms`：>0，且不超过服务端 `-max-timeout`；默认 15000。
- `wait_until`：`load`、`dom_content_loaded`、`network_idle` 三者之一；不支持卡片专用的 `document_stable`。
- `max_text_runes`：0 表示默认 6000，上限 20000；正文超限时截断并在响应中标记 `text_truncated=true`。
- `image_format`：可选，缺省空串等价 `png`；当前支持 `png`、`jpeg`，其他值在 `Validate` 阶段返回 `invalid_argument`。`jpeg` 使用 CDP JPEG 编码，默认质量 85；`png` 使用 `OptimizeForSpeed=true` 的快速 PNG。
- `image_quality`：可选 0–100，仅 `jpeg` 生效；0 表示默认 85。超出范围在 `Validate` 阶段返回 `invalid_argument`。响应新增 `content_type`，透传主文档响应头，用于 `webpage.auto` 判断非 HTML/下载页并跳过截图。
- `allowed_domains` / `blocked_domains`：可选字符串数组（`omitempty`，缺省为空，兼容旧客户端），单次请求最多 64 条、单条 ≤253 字节；服务端统一小写、去首尾空白与末尾 `.`，拒绝含 `/`、`*`、空白或非法标签的条目并返回 `invalid_argument`。匹配是严格完整域名或 `.` 前缀子域，`github.com` 不匹配 `evilgithub.com`。`blocked_domains` 优先于 `allowed_domains`；`allowed_domains` 为空表示不限制域名。
- 域名策略只作用于**主框架文档导航与其 30x 重定向**（`fetch.EventRequestPaused` 的 `ResourceTypeDocument` 且命中主 frame）；CSS/JS/图片/字体等子资源不套用域名白名单，避免严格白名单误杀 CDN 而破坏截图排版。被域名策略拦截的主文档请求以 `BlockedByClient` 失败，并映射为 `webpage_blocked`（HTTP 403）。

响应为 JSON，含 `url`、`final_url`、`title`、`description`、`keywords`、`text`、`text_truncated`、`status_code`、`redirects`、`content_type` 与可选 `screenshot`（PNG/JPEG 的 base64 JSON 字段）。错误码沿用 `api.Error`，新增 `webpage_disabled`、`webpage_blocked`、`webpage_too_large`。

### 3. 独立浏览器池与 SSRF 双层策略

`WebpageService` 只在 `-allow-webpage=true` 时创建；默认并发 1、队列 8，独立于卡片 `Service`。浏览器实例由独立进程参数启动，不复用卡片浏览器。

每次请求：

1. 先从浏览器进程级 HTTP/CONNECT 代理出站；代理对每个 HTTP 请求与 CONNECT 目标调用同一个 `NetworkPolicy`。
2. 解析域名后校验**所有**返回地址；只要有一个落在阻断集合就拒绝，防止“一个公网 A 记录 + 一个内网 A 记录”的混拨。
3. `net.Dialer` 只拨号已校验的具体 IP，而不是再次按域名解析，关闭 DNS rebinding 的时间窗；`Dialer.Control` 在真正建连时再次检查对端地址。
4. CDP `Fetch.enable` 的拦截范围按 `mode` 收窄：`extract` 拦截 `Document`、`Image`、`Font`、`Media` 以及非 HTTP(S) scheme；`screenshot` / `both` 只拦截 `Document`、`Media` 与非 HTTP(S) scheme，常规 HTTP(S) 图片/CSS/JS/字体直接经 Chromium 内核并发直连本地 `ssrfProxy`，不再逐请求做 Go 协程暂停—继续往返，避免几十上百个子资源请求成为截图主要耗时。主框架文档请求另做域名策略判断；子资源不套用域名白名单，避免严格白名单误杀 CDN。
5. 每次请求使用独立临时匿名 `BrowserContext`（`chromedp.WithNewBrowserContext`，`DisposeOnDetach`），`defer` 取消目标并释放上下文；请求结束不残留页面或 Cookie。
6. 302/301 等跳转由浏览器重新发起，因此每一跳都会经过代理与 DNS/端口校验；主框架跳转同时受域名策略约束。不存在“只校验首跳”的绕过。
7. 插件静态路径在初始 URL 与每一跳 `CheckRedirect` 都套用同一域名策略；浏览器路径拿到结果后再复核 `final_url` 与 `redirects`，形成插件侧的第二道域名断言。

阻断集合：非 `http`/`https`、userinfo、非白名单端口、loopback（`127.0.0.0/8`、`::1`）、RFC1918（`10/8`、`172.16/12`、`192.168/16`）、链路本地/云元数据（`169.254/16`、`fe80::/10`）、CGNAT（`100.64/10`）、ULA（`fc00::/7`）、组播（`224/4`、`ff00::/8`）、未指定地址（`0.0.0.0`、`::`），以及 IPv4-mapped IPv6 解包后的同一组地址。另拒绝文档/保留/基准网段（`192.0.2/24`、`198.51.100/24`、`203.0.113/24`、`198.18/15`、`240/4` 等），避免把测试网或保留地址当作公网目标。生产路径没有“允许私网”开关；仅测试构造函数可注入 `AllowPrivateForTests` 以访问 `httptest` 回环夹具。

### 3.1 可选上游 HTTP 代理（默认关闭）

为了绕过国内直连境外站点的丢包、慢握手与 DNS 污染，网页检查链路支持部署者显式配置一个受信任的上游 HTTP 代理（例如本机 Clash Verge `http://127.0.0.1:7897`）。该能力默认完全关闭，且只适用于独立网页链路。

- **配置入口**：`go-render` 的 `-webpage-proxy` / `OTONASHI_RENDER_WEBPAGE_PROXY`，以及 Otonashi `webpage` / `webpage.github` / `webpage.auto` 的 `proxy_url`。默认值均为空字符串；空串表示不启用上游代理。
- **默认行为不变**：未配置代理时，`ssrfProxy` 仍以 `Proxy: nil` 直连，保留全地址 DNS 校验、IP pinning 与 `Dialer.Control` 二次校验；浏览器仍只信任本地 `ssrfProxy`，插件静态抓取仍走原有 `clientOpen`/`clientLocal` 本地严校验路径。
- **显式配置后的信任边界**：远端域名解析与最终出站拨号交由部署者信任的上游代理完成，以避开本机直连的 DNS 污染和慢链路。但双端仍在上游代理之前完成前置拦截：
  - 仅允许 `http`/`https` 绝对 URL；目标 URL 仍禁止 userinfo，代理 URL 如携带 userinfo 只用于上游 `Proxy-Authorization: Basic` 认证，不会被拼进目标地址；端口仍限部署白名单（默认 `80,443`）；
  - 域名白/黑名单仍按原语义执行；`allowed_domains` 不会因为启用代理而放宽；
  - 字面量 loopback、RFC1918、链路本地/云元数据、CGNAT、ULA、组播、未指定及文档/保留/基准地址仍在 `ValidateURL` / `validateHostPort` 阶段拒绝；
  - `localhost`、`*.localhost`、`*.local`、`*.internal`、`*.localdomain` 等内网主机名在双端均 fail-closed 拒绝，不能借助本地代理探测本机或内网；
  - 每一跳 30x 重定向在插件侧重新校验；浏览器侧主框架跳转仍由本地 `ssrfProxy` 的 CONNECT/HTTP 校验与 CDP 域名策略覆盖。
- **浏览器拓扑不变**：Chromium 的 `--proxy-server` 始终指向本地 `ssrfProxy`，绝不直接指向外部上游代理。`handleHTTP` 通过 `http.Transport.Proxy` 级联到上游；`handleConnect` 在本地完成目标校验后再与上游建立 CONNECT 隧道，并处理上游返回的 `2xx` 响应与已有缓冲数据。上游代理只承担远端解析/拨号，不能绕过本地端口、域名与内网字面量检查。
- **配置失败即拒绝启动**：代理值必须是无首尾空白、无控制字符、无 `#fragment` 的绝对 `http`/`https` URL，主机名非空，显式端口在 `1..65535`；非法值在 `go-render` 启动校验阶段失败，在 Otonashi 插件中进入 `ProxyConfigErr` 并拒绝本次请求，绝不静默退化为无代理直连。
- **卡片渲染完全隔离**：`POST /v1/render`、`-allow-network` 与 `egressSinkhole` 的默认离线策略一字不改；`-webpage-proxy` 只在 `-allow-webpage=true` 的网页服务块内解析和传递，绝不注入卡片渲染 `Service`。
- 上游代理是部署者显式选择的信任边界；若上游代理本身被恶意控制，远端 DNS 解析结果可能被导向内网。因此本能力不承诺防御被攻陷的上游代理，只保证本地双端不会把私网/内网字面量与主机名送进该代理，也不会因启用代理而放宽任何既有 SSRF 规则。

### 3.2 截图性能与首屏抢拍

截图路径以“尽快拿到可用首屏”为优先级，但不得绕过任何 SSRF 或域名边界：

- `ModeScreenshot` 不再执行 `webpageExtractExpression` 的整页 DOM 递归与 `getComputedStyle` 遍历，只读取 `document.title`；正文/描述/关键词保持零值。`ModeExtract` / `ModeBoth` 保留原提取行为。
- PNG 使用 `OptimizeForSpeed=true` 的快速截屏；超过 8 MiB 时才回退常规 PNG 压缩重拍。JPEG 使用 CDP JPEG 编码，默认质量 85，并同样启用 `FromSurface` / `OptimizeForSpeed`；超过 8 MiB 时以质量 65 重试一次。
- 对 `ModeScreenshot` / `ModeBoth` 且 `wait_until=load` 的请求，先等待主文档离开 `loading`；随后只在有界窗口内等待 `complete`，上限不超过 `min(剩余预算 - 截图预留, 5s)`。窗口到期仍处于 `interactive` 时不报超时，等待一帧 `requestAnimationFrame` 后抓取当前已渲染首屏。
- 主文档 `StatusCode >= 400` 或明确非网页 `Content-Type`（非空且不是 `text/html`、`application/xhtml+xml`、`text/plain`）时，`ModeScreenshot` 在记录状态后提前返回，不进行光栅编码；上层按 `reply_errors=false` 静默跳过。
- `webpage.auto` 的 `mode=screenshot` 默认只发送单段图片，`screenshot_format` 默认 `jpeg`、`screenshot_quality` 默认 85、`include_text` 默认 `false`；仅显式 `include_text=true` 才附带标题/状态文字。

### 3.3 网页池请求取消与优雅关机（2026-12-15）

- **取消传播到页面上下文**：`webpageBrowser.Inspect(parent, request)` 入口将空 `parent` 兜底为 `context.Background()`；若 `parent` 无 deadline 且 `request.Options.TimeoutMS > 0`，派生 `context.WithTimeout(parent, TimeoutMS)` 并 `defer cancel()`，使直接调用 `Inspect` 也具备总超时兜底而非依赖无限轮询。在 `pageCtx, pageCancel := chromedp.NewContext(b.ctx, chromedp.WithNewBrowserContext())` 之后立即以 `stopCaller := context.AfterFunc(parent, pageCancel)` / `defer stopCaller()` 关联父上下文：单请求超时、调用方取消或服务停机信号都会传播为 `pageCtx` 取消，立即中断目标初始化、CDP 操作、`chromedp.Poll(..., WithPollingTimeout(0))`、截图加载等待与事件回调派生的 `fetch` 协程。`classifyWebpageError(parent, err)` 仍以 `parent.Err()` 为准，父上下文超时稳定映射为 `timeout`。
- **服务停止信号绑定 worker**：`WebpageService.worker()` 在 `job.ctx` 之上先建立 `jobCtx, cancelJob := context.WithCancel(job.ctx)` 与 `stopOnServiceClose := context.AfterFunc(s.ctx, cancelJob)`，再在 `jobCtx` 上叠加单请求超时 `runCtx`；`s.cancel()` 一触发即取消在途 `Inspect`，worker 无需等到 HTTP 客户端断开。
- **有界关闭 `CloseContext(ctx)`**：`WebpageService.CloseContext(ctx)` 在 `closeOnce` 内先置 `closed` / 清 `ready` / 调用 `s.cancel()`，再用独立 goroutine 等待 `s.workers.Wait()`；若 worker 在 `ctx` 到期前退出则 `s.closeBrowser()` 并返回其错误，若 `ctx` 先到期则强制 `s.closeBrowser()` 并返回 `ctx.Err()`，绝不死锁在 `workers.Wait()`。`s == nil` 返回 `nil`；`ctx == nil` 或 `Close()` 使用 10 秒有界兜底；`closeErr` 保存在服务实例上，重复调用返回同一结果。
- **浏览器优雅关闭零错误（P1-03）**：`(*webpageBrowser).Close()` 先判空边界（`b == nil`、`b.ctx == nil`、`b.allocCancel == nil`、`b.proxy == nil` 均安全），基于 `b.ctx` 派生 `context.WithTimeout(b.ctx, 5*time.Second)` 后调用 `chromedp.Cancel(ctx)`，而非脱离实例的 `context.Background()`（后者查不到 `*chromedp.Context` 必返 `chromedp.ErrInvalidContext`）；若 `b.ctx` 已经结束（浏览器早先崩溃或被停止）则跳过重复 `Cancel`，避免二次关闭报错。`allocCtx` 仍由 `context.Background()` 创建，使停机阶段先取消任务再执行 `Browser.close` 时 `b.ctx` 尚未被父上下文暴力取消。之后调用 `allocCancel` 与 `proxy.Close()`。
- **进程退出语义**：`cmd/renderer/main.go` 收到中断/终止信号后在同一个 `shutdownCtx`（`-shutdown-timeout`）内依次执行 `server.Shutdown(shutdownCtx)`、`webpageService.CloseContext(shutdownCtx)`（启用 `-allow-webpage` 时）与 `service.Close(shutdownCtx)`；正常关闭不再因 `ErrInvalidContext` 返回 `os.Exit(1)`，只有真实关闭超时或错误才非零退出。

### 4. SDK 与插件边界

- 新增 `sdk.CapabilityWebpage = "webpage"`、`sdk.WebpageInspector`、`WebpageRequest/Options/Result`、`WebpageMode` 与 `ErrWebpageUnavailable/Disabled/Blocked/TooLarge`。
- `sdk.Context.Webpage` 与 `sdk.TaskContext.Webpage` 始终为非 nil 门面，三层门控顺序为运行代次 → `CapabilityWebpage` → 后端注入；门面深拷贝截图字节，并复用 `sdk.MaxRenderImageBytes` 拒绝超限图片。
- 现有 `sdk.Renderer` 接口不新增方法、不改字段，所有既有插件继续编译；新能力不进入旧 `Renderer` 的语义。
- `Otonashi/plugins/webpage` 仅依赖标准库、`sdk` 与 `pluginkit`，不 import 任何 `internal/*`，不新增第三方 Go 依赖；静态提取使用标准库实现，浏览器路径只经 `WebpageInspector`。
- 插件配置 `plugins.settings["webpage"]` 的 `defaults`/`user`/`groups` 分层读取；`enabled=false`、`master_only=true` 是安全默认。新增 `allowed_domains`（默认 `[]`，空表示不限）、`blocked_domains`（默认 `[]`，优先级最高）与 `master_bypass_domains`（默认 `true`，主人只绕过白名单，不绕过黑名单）。畸形类型、非字符串数组项、通配符或非法域名会让该次配置冻结为错误状态，插件在命令入口明确拒绝，绝不静默退化为全放行。`app.go` 仅在通用内置插件尾部挂载，不写插件 ID 特判或专用字段。
- `plugins/rconsole` 的 B站/抖音/小红书/米游社/小黑盒五个被动链接入口统一通过 `sdk.CommandArbiter.ClaimsHigherPriority` 让行：显式 `#网页截图`/`#解析网页`/`#http状态` 由 `webpage` 接管时不双回复；平台裸链接仍由 `rconsole` 正常处理。
- `plugins/webpage` 包内新增第二个独立插件切片 `webpage.auto`（`AutoPluginID = "webpage.auto"`、`AutoPriority = 5100`），与显式切片共享同一套 SSRF 策略、静态抓取、浏览器解析、格式化与截图校验核心，但拥有独立插件 ID、生命周期、冷却和去重状态。它只按 text 段抽取首个 `http/https` 链接；先让行 `ClaimsHigherPriority`，再校验 URL/域名策略，最后才消耗用户冷却（默认 15 秒）与群级规范化 URL 去重（默认 60 秒、忽略 fragment）。`mode` 仅接受 `extract`/`screenshot`/`both`；`screenshot_format` 默认 `jpeg`、仅接受 `jpeg`/`png`，`screenshot_quality` 默认 85 且限制 1..100，`include_text` 默认 `false`；`mode=screenshot` 默认只发一个图片段。网络、404/403、非 HTML、私网/域名拦截默认静默，`reply_errors=true` 才回简短失败提示；畸形域名、mode、截图格式或质量配置 fail-closed。`plugins.settings["webpage.auto"]` 与显式切片使用相同的三层浅覆盖和主人域名绕过语义，默认 `enabled=false`，`app.go` 仍走通用内置插件装配，不写插件 ID 特判。
- `plugins/webpage` 包内新增 GitHub 裸链接切片 `webpage.github`（`GitHubPluginID = "webpage.github"`、`GitHubPriority = 4600`），只声明 `sdk.CapabilityMessages`，不依赖 `CapabilityWebpage`，因此静态抓取与图片下载在 go-render 未开启时仍可独立工作。它仅从 text 段识别首个 `github.com/<owner>/<repo>`（支持裸域名、`.git`、`/issues/<n>` 与 `/pull/<n>`），先经过 `ClaimsHigherPriority`（显式网页命令、rconsole、logier、自动切片不会被抢答）以及配置/域名/冷却门控，再抓取 GitHub 页面。页面 `og:image`/`twitter:image:src` 必须落在 `github.com`、`githubassets.com`、`githubusercontent.com` 根域或子域，否则回退 `https://opengraph.githubassets.com/otonashi/<owner>/<repo>[/issues|pull/<n>]`；图片请求复用静态代理客户端，并对每一跳叠加上述图片域白名单、SSRF 私网/内网主机名/端口检查和管理员 `blocked_domains`。成功获取图片时只回复一个 `sdk.ImagePNG`/`sdk.ImageJPEG` 图片段，不附带任何文字；只有图片地址为空、超过 4 MiB、非 200、无法解码或格式不支持时，才执行 `githubSummaryText`/`formatGitHubPreview` 并降级为纯文字摘要。页面和图片都失败时按 `reply_errors` 默认静默。`max_text_runes` 默认 260（0 表示只保留仓库名与简介），`dedup_seconds` 默认 60，成功回复后才写群级规范化 URL 去重，404/网络失败不占窗口；`include_url` 默认 `false`，且与 `max_text_runes` 一样仅作用于文字降级路径。`app.go` 仍只按内置列表常规追加，不写插件 ID 特判。

### 4.1 QQ JSON 分享卡片

QQ / NapCat 转发的分享卡片是 `json` 消息段，链接通常藏在 `Data["data"]` 的多层转义 JSON、`Data["content"]`、`Data["json"]` 或直接 `Data` 对象里，不能把卡片原文当作普通 text URL 抽取。识别统一走 `Otonashi/pkg/plugin/pluginkit` 的公开有界提取器 `ExtractJSONCardURLs` / `ExtractCardURLsFromData`，`rconsole` 与 `webpage` 不再各自维护一份遍历逻辑。

- 提取器只接受 `http/https`；上限为单段 payload 64 KiB、递归深度 16、访问节点 1024、单 URL 2048 字节、最多 32 个候选。支持外层 JSON 字符串二次解包、整体 percent-encode 重试、HTML entity 与 `\/`，拒绝 userinfo、显式端口、空白/控制字符、非 HTTP(S) 与超长 URL，并去除 fragment、host 转小写。
- 字段优先级固定为 `qqdocurl`（0）> `jumpUrl`/`jumpurl`（1）> `url`（2）> 其他字符串标量兜底（3）。键字段要求值本身以 `http(s)://` 开头，`mqqapi://...?url=https://...` 不会把内嵌 URL 误当成跳转目标；兜底只在没有有效键字段时启用。候选按 priority/path/field 稳定排序并按 URL 去重，`json` 段候选路径带 `json[i]` 前缀。
- `webpage.github`（4600）与 `webpage.auto`（5100）在 `Register` 中追加 `router.Accept`。两道守卫都不可省略：先看消息是否含 `json` 段，再用 `ClaimsHigherPriority(eventText)` 把带显式命令的混合消息让给后置 `Rule`；拿到候选 URL 后逐个再查 `ClaimsHigherPriority(cardURL)`，保证平台卡片永远让给 `rconsole`（4500），GitHub 卡片让给 `webpage.github`，即使高优先级插件因冷却/网络失败返回 `AcceptNextPlugin`，低优先级切片也不补位双回。
- 卡片候选复用与裸链接完全相同的配置/域名黑白名单/私网与 loopback/`file://` 拒绝/冷却/去重/`/v1/webpage`/GitHub 静态抓取/4xx/非 HTML/8 MiB 图片限制；策略拒绝的候选直接跳过，不能为“再试一个”而调用浏览器或放宽校验。只有实际 `c.Reply` 成功且回复非空才返回 `sdk.AcceptReturn`；未命中、拒绝、冷却、去重或渲染无回复一律 `sdk.AcceptNextPlugin`。原始 JSON 不进入群聊、日志或错误文案。
- 默认随既有 `webpage.github` / `webpage.auto` 的 `enabled` 开关生效，不新增必填配置键，不改任何插件 ID、KV 前缀或既有 YAML 键名。

## 后果

- 默认部署行为不变：不开启 `-allow-webpage` 时不会多一个浏览器进程，卡片渲染仍完全离线，网页端点明确返回禁用。
- 显式开启网页能力后，卡片池与网页池故障隔离：网页浏览器崩溃不影响卡片 `/readyz`；卡片池也不获得外网权限。
- `webpage.auto` 默认关闭；开启后普通网页裸链接由自动切片接管。推荐 `mode: screenshot` 时默认只发 1 张首屏图片（`screenshot_format: jpeg`、`screenshot_quality: 85`、`include_text: false`），不附带标题/状态/URL 文字；平台裸链接因 `rconsole` 更高优先级而继续走平台解析。自动切片对同一群同一规范化 URL 静默去重，不会因多个群员转发同一条链接刷屏。
- `webpage.github` 默认关闭且只依赖消息能力；开启后 GitHub 仓库/Issue/PR 裸链接由 4600 优先级接管，成功获取图片时只发送官方 OpenGraph 预览图，不附带文字，也不启动 Chromium；图片失败时才降级为精简文字摘要。普通网页仍归 5100 的 `webpage.auto`，显式网页命令与平台链接仍分别由 37/4500 的切片先接管。
- QQ JSON 分享卡片在 `Accept` 阶段与裸链接共用同一安全门禁和仲裁；平台卡片仍只由 `rconsole` 回复，GitHub 卡片只由 `webpage.github` 回复，普通卡片才由 `webpage.auto` 截图。任何被更高优先级插件声明的候选 URL 都不会被低优先级切片截胡。
- 截图性能优化不改变 `POST /v1/render`、`-allow-network`、`egressSinkhole`、`/healthz`、`/readyz` 的既有语义；网页池并发度只通过启动脚本参数调整，代码默认仍为 1。
- SSRF 策略在代理层统一执行，能覆盖主框架、子资源、重定向、Worker 普通 HTTP 请求；但 WebRTC/STUN、Direct Sockets、QUIC/WebTransport 等不走 HTTP 代理的通道仍不在证明范围，需网络层控制才能宣称全协议隔离。
- 网页截图为视口截图，不会自动拼接整页，最大高度 4096；PNG/JPEG 超过 8 MiB 时由 SDK 门面拒绝，插件文本降级。
- `#解析网页` 的 Go 静态路径与浏览器路径使用同一套阻断地址集合；`#http状态` 最多 5 跳，每跳重新校验，不发起 Chromium。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 复用 `POST /v1/render` 并打开 `-allow-network` | 直接把外网能力授予本地卡片模板，破坏 ADR 0006 的安全默认；无法区分“可信卡片”和“任意用户 URL”。 |
| 只在 Go 侧校验 URL 后让浏览器自由访问 | DNS rebinding 与 30x 跳转会在校验后再次解析；必须有连接层与代理层校验。 |
| 只靠 `Fetch` 拦截 | 主框架导航与部分 Worker 路径不经过页面级 Fetch；且无法锁定实际拨号 IP。 |
| 只在 HTTP 客户端 `CheckRedirect` 校验 | 浏览器自行跟随跳转，插件/服务拿不到每一跳；必须让所有出站都经代理。 |
| 每次请求新建整个浏览器进程 | 启动成本高、崩溃恢复复杂；独立浏览器进程复用 + 每请求临时 BrowserContext 已满足隔离与回收。 |
| 把网页方法加到 `sdk.Renderer` | 破坏既有接口实现者；新增能力不会自动获得，且会让所有渲染插件暴露网页网络语义。 |
| 允许生产配置打开私网 | 网页抓取的用户输入不可信，私网开关会成为内网探测入口；测试夹具走显式测试注入，不进入生产配置。 |
