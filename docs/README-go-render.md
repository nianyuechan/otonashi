# Go Render

> 归档说明：原路径为 `go-render/README.md`；以下源码路径仍相对于 `go-render/`。

独立的 Chromium HTML 渲染服务。核心进程只通过 HTTP 提交 HTML 和渲染选项；本服务独占浏览器与页面生命周期，不依赖 Node.js，也不会下载浏览器内核。

## 已实现

- 单浏览器进程复用，固定数量的工作页面池。
- 并发上限、有界请求队列、排队与渲染统一超时。
- `load`、`dom_content_loaded`、`network_idle`、`document_stable` 和 CSS 选择器等待。
- PNG 输出，支持视口尺寸与设备像素比。
- 区分参数非法、超时、页面崩溃、浏览器不可用、队列满和服务关闭。
- 崩溃页面自动替换；浏览器断连后作废旧代页面，后续请求自动创建新浏览器与页面。
- `slog` JSON 结构化日志、Prometheus 指标、健康检查。
- HTTP 与浏览器/page 的优雅关闭；超过关闭期限后强制取消剩余渲染；独立网页检查池同样支持请求取消传播与 `CloseContext(ctx)` 有界关闭（2026-12-15）。

## 环境要求

- Go 1.27.4。
- 一个**已经安装**的 Chromium、Chrome 或 Edge 可执行文件。
- Windows 已验证；代码只使用 Go 与 Chromium/CDP。

本次使用：

```text
go version go1.27.4 windows/amd64
[program-files]\Google\Chrome\Application\chrome.exe
```

旧终端若找不到 `go`，可重开终端，或使用：

```text
[home]\AppData\Local\Programs\go\bin\go.exe
```

## 启动

在项目目录执行：

```powershell
$env:CHROMIUM_PATH = "[program-files]\Google\Chrome\Application\chrome.exe"
go run ./cmd/renderer -addr 127.0.0.1:8080 -concurrency 2 -queue-size 16
```

也可以先构建：

```powershell
go build -o renderer.exe ./cmd/renderer
.\renderer.exe -chromium "[program-files]\Google\Chrome\Application\chrome.exe"
```

启动时即创建浏览器和全部工作页面；浏览器不可用时进程启动失败并输出结构化错误日志。仓库内的 `scripts/start-otonashi.ps1` 在带 `-AllowWebpage` 启动时会默认追加 `-webpage-concurrency 2`，可用 `-WebpageConcurrency` 覆盖；独立运行 `go-render` 时该参数仍默认 1。

### 配置项

> 下表是 `cmd/renderer/config.go`（`Config` / `Defaults` / `Validate`）的快照；flag 名、类型、默认值与校验规则以代码为单一事实源。`cmd/renderer` 包的 `TestConfigMatchesREADME` 会在本表与代码漂移时直接失败；改默认值必须先改代码。

| 参数 | 默认值 | 含义 |
|---|---:|---|
| `-addr` | `127.0.0.1:8080` | HTTP 监听地址 |
| `-pprof-addr` | 环境变量 `OTONASHI_RENDER_PPROF_ADDR`（默认空，关闭） | 可选回环 pprof/goroutine 快照监听地址（仅允许 `127.0.0.0/8` 或 `::1`） |
| `-provider` | `chromedp` | 渲染后端名字；当前只注册了 `chromedp`，写错会报错并列出可用名字 |
| `-chromium` | 环境变量 `CHROMIUM_PATH` | 现有浏览器可执行文件路径；必填 |
| `-concurrency` | `2` | 工作页面数，也是最大同时渲染数；必须大于 0 |
| `-queue-size` | `16` | 等待页面的最大请求数；0 表示不缓冲排队 |
| `-max-timeout` | `30s` | 单请求排队加渲染的超时上限 |
| `-browser-start-timeout` | `20s` | 每次浏览器或页面创建/恢复的超时 |
| `-body-limit` | `4194304` | JSON 请求体上限，单位字节 |
| `-shutdown-timeout` | `15s` | HTTP 与渲染服务优雅关闭总期限 |
| `-auth-token` | 环境变量 `OTONASHI_RENDER_AUTH_TOKEN`（默认空，关闭） | 可选的共享 Bearer token；设置后 `POST /v1/render` 与 `POST /v1/webpage` 都要求 `Authorization: Bearer <token>`，`/healthz` 与 `/metrics` 保持免鉴权 |
| `-allow-network` | `false`（或环境变量 `OTONASHI_RENDER_ALLOW_NETWORK`） | 允许页面子资源访问 `http(s)`/`ws(s)`；默认关闭。`data:`/`about:`/`blob:` 始终放行，`file:` 与其他 scheme 始终阻止；不适用于 `POST /v1/webpage` |
| `-allow-webpage` | `false`（或环境变量 `OTONASHI_RENDER_ALLOW_WEBPAGE`） | 显式开启独立的 `POST /v1/webpage` 网页检查池与外网访问；关闭时不启动网页浏览器，端点返回 503 `webpage_disabled`。与 `-allow-network` 相互独立 |
| `-webpage-concurrency` | `1` | 网页检查池的并发数，必须大于 0；与卡片渲染池的 `-concurrency` 完全独立 |
| `-webpage-queue-size` | `8` | 网页检查的等待队列上限；0 表示不缓冲排队 |
| `-webpage-allow-ports` | `80,443` | 网页导航允许的目标端口，逗号分隔；仅允许 1–65535，默认拒绝非标端口 |
| `-webpage-proxy` | 环境变量 `OTONASHI_RENDER_WEBPAGE_PROXY`（默认空，关闭） | 可选的网页链路上游 HTTP(S) 代理，例如 `http://127.0.0.1:7897`；仅用于 `POST /v1/webpage`，不影响 `POST /v1/render`、`-allow-network` 或卡片渲染池。配置后 Chromium 仍只连本地 SSRF 代理，由它级联到上游代理，并先拦截私网字面量 IP、内网主机名、非白名单端口与域名策略。非法值启动即失败 |
| `-render-file-root` | 环境变量 `OTONASHI_RENDER_FILE_ROOT`（默认空，禁用） | 允许 `file_path` 渲染的本地 HTML 文件白名单根目录。仅当显式配置该目录时才接受 `file_path` 请求：路径必须是绝对 `.html` 文件且位于该目录内，拒绝路径穿越与任意本地文件读取；子资源同样只允许该目录内的文件。默认空时禁用 file:// 渲染，保持纯内联 HTML 契约。用于与原版 TRSS Puppeteer 完全一致的静态文件渲染（像素级对齐） |

### 网页检查可选上游代理

`-allow-webpage=true` 时，网页检查链路可选地经部署者信任的上游 HTTP(S) 代理出站（典型为本机 Clash Verge `http://127.0.0.1:7897`）。该能力默认关闭：不配置 `-webpage-proxy` / `OTONASHI_RENDER_WEBPAGE_PROXY` 时，网页代理仍以 `Proxy: nil` 直连，保留完整的本地 DNS 校验、IP pinning 与连接时二次校验。

配置上游代理后，Chromium 的 `--proxy-server` 仍然只指向本机 `ssrfProxy`，不会直连外部代理。`ssrfProxy` 对每个 HTTP 请求与 CONNECT 目标先执行同一套 `NetworkPolicy`，再把 HTTP 请求经 `http.Transport.Proxy` 转发、或把已校验的 CONNECT 隧道级联到上游。`localhost`、`*.localhost`、`*.local`、`*.internal`、`*.localdomain`、私网/保留字面量 IP、目标 URL 的 userinfo 与非白名单端口仍会在进入上游代理前被拒绝；代理 URL 的 userinfo 仅用于上游 Basic 认证。上游代理只承担远端域名解析与拨号，不能绕过本地校验。

该代理是部署者显式选择的信任边界；若上游代理自身被攻陷，远端 DNS 解析结果可能被导向内网，因此不能把不受控代理当作安全边界。`POST /v1/render`、`-allow-network` 与 `egressSinkhole` 的离线语义不受本开关影响。

### 并发、排队与超时语义

1. 最多只有 `concurrency` 个请求占用页面执行 CDP 渲染。
2. 页面占满后，请求进入最多 `queue-size` 个位置的有界队列；队列满时不阻塞，立即返回 `429 queue_full`。
3. 请求的 `timeout_ms` 从调用渲染服务时开始计算，**包含排队和实际渲染**，不能超过 `-max-timeout`。
4. 超时返回 `504 timeout`。已超时但仍在队列中的任务会在取到页面之前被丢弃，不再执行渲染。
5. 当前请求发生页面或浏览器崩溃时直接返回错误，不透明重试。后续请求触发页面替换或浏览器重建，避免调用方看到重复结果。
6. 收到 Ctrl+C、SIGTERM 或 Windows Ctrl+Break 后停止接收新 HTTP 请求，等待已开始/已排队请求完成；超过 `-shutdown-timeout` 时，`Service.Close` 会立即触发强制取消上下文并关闭底层浏览器、禁止后续浏览器重建后按期限返回 `ctx.Err()`，若有未响应取消的滞留 worker，其持有的 `Page` 所有权归该 worker 自身，待其解除阻塞退出循环时由 worker `defer` 自动调用 `Page.Close()` 回收，调用方也可通过 `WaitWorkers` 观测滞留 worker 彻底退出。
7. 网页检查池（`POST /v1/webpage`，2026-12-15，ADR 0013 §3.3）：worker 通过 `context.AfterFunc(s.ctx, cancelJob)` 把服务停止信号转发给在途 `Inspect`；`webpageBrowser.Inspect` 以 `context.AfterFunc(parent, pageCancel)` 将单请求超时、调用方取消与停机传播到 `pageCtx`，立即中断等待中的 CDP 操作、`chromedp.Poll`、截图加载等待与事件回调协程，`parent == nil` 或 `parent` 无 deadline 且有 `TimeoutMS` 时自动派生总超时。停机阶段 `main` 在同一个 `-shutdown-timeout` 预算内依次执行 `server.Shutdown(shutdownCtx)`、`webpageService.CloseContext(shutdownCtx)` 与 `service.Close(shutdownCtx)`：`CloseContext` 等待 worker 退出后关闭浏览器，若 `ctx` 先到期则强制关闭浏览器并返回 `ctx.Err()`（绝不死锁在 `workers.Wait()`）；`Close()` 为 10 秒有界兼容包装。`(*webpageBrowser).Close()` 基于 `b.ctx` 调 `chromedp.Cancel`（`b.ctx` 已结束时跳过重复关闭，避免 `ErrInvalidContext`），因此 `-allow-webpage` 正常停机不再以错误码退出。

## HTTP 接口

### `POST /v1/render`

鉴权：当 `-auth-token` / `OTONASHI_RENDER_AUTH_TOKEN` 非空时，该端点要求
`Authorization: Bearer <token>`，缺失或不匹配返回 `401`（`code=unauthorized`，
并带 `WWW-Authenticate: Bearer`）。token 比较使用 `crypto/subtle.ConstantTimeCompare`。
`GET /healthz` 与 `GET /metrics` 不要求鉴权，便于本机探活与抓取；它们不提供渲染能力。

请求体：

```json
{
  "html": "<!doctype html><html><body><div id=\"ready\">Hello</div></body></html>",
  "options": {
    "width": 320,
    "height": 200,
    "device_scale_factor": 2,
    "timeout_ms": 15000,
    "wait_until": "network_idle",
    "wait_selector": "#ready"
  }
}
```

字段规则：

| 字段 | 默认值 | 规则 |
|---|---:|---|
| `html` | 无 | 必填，非空白 HTML 字符串 |
| `width` | `800` | 1–8192 CSS 像素 |
| `height` | `600` | 1–8192 CSS 像素 |
| `device_scale_factor` | `1` | 0.1–4；输出像素尺寸为视口尺寸乘以该值 |
| `timeout_ms` | `10000` | 大于 0，且不超过服务端 `-max-timeout` |
| `wait_until` | `load` | `load`、`dom_content_loaded`、`network_idle` 或 `document_stable` |
| `wait_selector` | 空 | 可选 CSS 选择器，最长 2048 字节 |

等待条件：

- `dom_content_loaded`：等待 `document.readyState !== "loading"`。
- `load`：等待 `document.readyState === "complete"`，并等待页面字体加载完成。
- `network_idle`：在满足 `load` 后，再等待连续 500ms 没有在途网络请求；`data:` URL 不计入在途请求。
- `document_stable`：在 `load` 后等待 `document.fonts.ready`，对每个 `<img>` 调用 `decode()`（解码失败也继续），再加载全部 CSS `background-image` 的 `url(...)`，最后等两次 `requestAnimationFrame`。用于“资源全是 `data:` URI、`network_idle` 只能空等 500ms”的内联卡片；图片损坏不会挂死，仍受 `timeout_ms` 约束。
- `wait_selector`：在上述条件后继续等待对应 CSS 节点就绪。

成功时返回 `200 OK`，`Content-Type: image/png`，响应体为 PNG 二进制。

PowerShell 示例：

```powershell
$payload = @{
  html = '<html><body><div id="ready">Hello</div></body></html>'
  options = @{
    width = 320
    height = 200
    device_scale_factor = 2
    timeout_ms = 15000
    wait_until = 'load'
    wait_selector = '#ready'
  }
} | ConvertTo-Json -Depth 5 -Compress

$response = Invoke-WebRequest `
  -Uri 'http://127.0.0.1:8080/v1/render' `
  -Method Post `
  -ContentType 'application/json' `
  -Headers @{ Authorization = 'Bearer <token>' } `
  -Body $payload `
  -OutFile "$env:TEMP\render.png" `
  -PassThru
$response.StatusCode
```

`-Headers` 只在服务端配置了 `-auth-token` 时需要；未配置鉴权时可省略。

错误响应统一为 JSON：

```json
{
  "error": {
    "code": "timeout",
    "message": "render exceeded its deadline"
  }
}
```

| 错误码 | HTTP 状态 | 含义 |
|---|---:|---|
| `unauthorized` | 401 | 配置了鉴权但请求缺少或携带错误的 Bearer token |
| `invalid_argument` | 400 | JSON、HTML 或渲染选项非法 |
| `invalid_argument` | 413 | 请求体超过 `-body-limit` |
| `timeout` | 504 | 排队或渲染超过请求期限 |
| `page_crashed` | 502 | 当前页面崩溃或 Target 关闭 |
| `browser_unavailable` | 502 | 浏览器崩溃、断连或恢复失败 |
| `queue_full` | 429 | 页面和队列均已满 |
| `unavailable` | 503 | 服务未启动、正在关闭或任务被取消 |
| `internal` | 500 | 其他渲染错误；内部细节只写日志 |

### `POST /v1/webpage`

鉴权与错误响应形状同 `POST /v1/render`，但这是独立的网页检查池：只有 `-allow-webpage=true` 时启动浏览器，否则返回 503 `webpage_disabled`。请求体示例：

```json
{
  "url": "https://example.com/",
  "mode": "screenshot",
  "options": {
    "width": 1280,
    "height": 900,
    "timeout_ms": 15000,
    "wait_until": "load",
    "image_format": "jpeg",
    "image_quality": 85
  }
}
```

| 字段 | 默认值 | 规则 |
|---|---:|---|
| `url` | 无 | 必填，绝对 `http/https` 公网地址，拒绝 userinfo 与非白名单端口 |
| `mode` | `extract` | `extract`、`screenshot` 或 `both` |
| `width` / `height` | `1280` / `900` | 1–4096 CSS 像素 |
| `device_scale_factor` | `1` | 0.1–4 |
| `timeout_ms` | `15000` | 包含排队与渲染，不能超过 `-max-timeout` |
| `wait_until` | `load` | `load`、`dom_content_loaded` 或 `network_idle` |
| `max_text_runes` | `6000` | 0–20000 |
| `image_format` | `png` | 空串等价 `png`；支持 `png` / `jpeg`，非法值 `invalid_argument` |
| `image_quality` | `0` → `85` | 0–100，仅 JPEG 生效 |
| `allowed_domains` / `blocked_domains` | 空 | 只约束主文档与每一跳重定向；子资源不按此列表过滤 |

响应除 `url`、`final_url`、`title`、`description`、`keywords`、`text`、`text_truncated`、`status_code`、`redirects` 外，还返回 `content_type`（主文档 Content-Type）与 `screenshot`（JSON base64；截图超过 8 MiB 由 SDK 门面拒绝）。

`extract` 会在 CDP `Fetch` 中拦住 Document / Image / Font / Media 与非 HTTP scheme，避免正文模式解码图片；`screenshot` / `both` 只拦 Document / Media 与非 HTTP scheme，普通 http(s) 图片、CSS、JS 与字体由 Chromium 内核并发经 `ssrfProxy` 加载。截图模式不执行整页 DOM 提取，只用 `(document.title || '').trim()` 取标题。

截图性能约定：PNG 使用 `optimizeForSpeed`，超过 8 MiB 改为常规 PNG 再拍一次；JPEG 使用 `CaptureScreenshotFormatJpeg`、默认质量 85、`fromSurface` 与 `optimizeForSpeed`，超过 8 MiB 以质量 65 重试。`load` 等待对截图/双模改为两阶段：先等 `readyState !== 'loading'`，再有界等待 `complete`（上限 5 秒，并预留约 3 秒给截图），超窗口仍交互则等一帧 `requestAnimationFrame` 后抢拍，不把慢资源误报为超时。主文档 `status_code >= 400` 或 Content-Type 明确不是 HTML/`text/plain`（如 PDF/ZIP/octet-stream/image/video）时，`screenshot` 直接返回元信息并跳过截图。

### 出站网络隔离（默认开启）

渲染 HTML 被视为不可信输入。默认拒绝时有三层，且都在请求发出前生效：

1. **页面子资源**：每个页面创建时启用 CDP `Fetch` 请求拦截，所有子请求在发出前逐个判定：
   - 始终放行：`data:`、`about:`、`blob:`（不离开浏览器）。
   - 默认阻止：`http`、`https`、`ws`、`wss`、`file`、`ftp` 及其他 scheme，返回 `BlockedByClient`。
   - `-allow-network` / `OTONASHI_RENDER_ALLOW_NETWORK=1` 只放行 `http(s)`/`ws(s)`；`file:` 与未知 scheme 仍被阻止，避免借渲染读取本机文件。
2. **主框架 WebSocket**：`Fetch` 看不到 WebSocket 握手，页面创建时额外用 `Network.setBlockedURLs` 阻断 `http://*:*/*` 与 `https://*:*/*`；Chromium 会以 URL 的 http(s) 形式匹配 ws(s) 握手，因此在 socket 打开之前拒绝。`ws://`/`wss://` 形式的 pattern 不被匹配器接受，不能用来表达这条规则。
3. **进程级 sinkhole 代理**：默认拒绝时，浏览器以本机 `127.0.0.1:0` 的只关不转监听器作为 `--proxy-server` 启动，并加 `--proxy-bypass-list=<-loopback>`。代理是进程级设置，因此 dedicated worker 内的 `new WebSocket`（页面级阻断表覆盖不到）也会被挡在监听器上，不会到达目标。

真实浏览器回归 `TestChromedpEgressRealBrowser` 用本机 `httptest` 统计“请求到达服务端”的次数（服务返回 400；命中即出站证据，不代表 WebSocket 连接建立）：

| 场景 | HTTP 图片 GET | WebSocket 握手（页面） | WebSocket 握手（Worker） |
|---|---|---|---|
| 默认拒绝 | 0 | 0 | 0 |
| `-allow-network` 对照 | 1 | 1 | 1 |

allow 对照需要关闭 Edge 的 Local Network Access 检查（测试启动路径专用，生产默认参数不含）。测试等待页面完成标记且有界超时，不以截图完成代替出站检查。

已知边界：放行 `http(s)` 后，页面仍可访问本机与内网地址；该开关只应授予可信模板。WebRTC/STUN、Direct Sockets、QUIC/WebTransport 等不走 HTTP 代理的通道未验证，不能宣称全部协议隔离；完整边界仍需进程/网络层控制。真实 Chromium 下的检查通过 `RENDER_SMOKE_CHROMIUM` 显式启用（本机浏览器路径不可用时自动跳过）。

### 健康检查与指标

- `GET /healthz`：返回 `{"status":"ok"}`。
- `GET /metrics`：Prometheus 文本格式。

主要指标：

| 指标 | 类型 | 含义 |
|---|---|---|
| `render_active_requests` | Gauge | 当前占用页面的渲染数 |
| `render_queue_length` | Gauge | 当前排队长度 |
| `render_duration_seconds` | Histogram | 含排队的端到端耗时分布，按结果分类 |
| `render_queue_wait_seconds` | Histogram | 请求在队列中的等待时长，按结果分类；用于区分排队与页面执行 |
| `render_requests_total` | Counter | 各结果请求数 |
| `render_browser_starts_total` | Counter | 浏览器启动次数，包含崩溃恢复 |

日志为 JSON Lines，包含请求 ID、方法、路径、状态和耗时；不会记录 HTML 请求体。

### 截图编码策略与阶段计时（2026-11-18，阈值 2026-11-19 更新）

- 请求 HTML ≥ 32 KiB 时，截图使用 Chromium 的 `optimizeForSpeed` PNG 编码；只有很小的文档保持默认编码。两者都是无损 PNG，解码后的像素相同，只有压缩力度和文件大小不同。2026-11-18 时阈值是 1 MiB、只有帮助卡（约 3.1 MB 内联素材）触发；2026-11-19 的端到端对照把签到（58,960 B HTML）与运势（56,500 B）也纳入快速编码，策略常量和选择函数在 `internal/renderer/screenshot.go`，由 `TestFastPNGOnlyForLargeDocuments` 固定边界。
- 快速编码只用于首拍。首拍超过 8 MiB（与 `sdk.MaxRenderImageBytes` 同值）时，渲染器在同一已就绪页面、同一请求上下文中改用默认编码补拍一次；补拍仍超限则原样返回，由 SDK 按 `MaxRenderImageBytes` 降级为文字。8 MiB 只决定是否补拍，渲染器本身不因超限报错，独立客户端仍能拿到超限 PNG。默认 2x 帮助卡的快速 PNG 约 3.18 MB，签到/运势的快速 PNG 约 1.29–1.57 MB，都低于上限，仍只截图一次。`TestCaptureScreenshotBudgetFallback` 覆盖预算内、恰好等于上限、补拍达标、两种编码均超限、截图失败与取消，并断言实际截图次数；`TestCaptureScreenshotFallbackKeepsOriginalDeadlineContext` 固定补拍沿用原请求的取消与截止时间。
- 2026-11-18 的帮助测量：`screenshot` 阶段 915.92 ms → 314.37 ms，`help_first` 端到端中位 1,388.13 → 787.92 ms；代价是帮助 PNG 增大 32–34%，缓存命中多约 1.2–6.5 ms。像素对比 12/12 页为 0 差异。完整数据见 `docs/logier-performance-2026-11-17.md` §11。
- 2026-11-19 的签到/运势测量（固定日期与随机源、同一 HTML、同一浏览器、两槽共享池、DPR 2、回环 fake OneBot，基线与候选交替各两轮）：`#签到` 首签首帧 588.7/587.6 → 297.2/284.7 ms，重复签到 558.9/586.5 → 293.4/261.6 ms，`#今日运势` 551.7/581.5 → 243.3/224.2 ms；截图阶段约 427–465 → 105–140 ms。代价是签到 PNG 1,097,446 → 1,560,016 B、运势 860,565 → 1,293,474 B，OneBot 帧约 1.46 → 2.08 MB，发送探针只多约 5–13 ms。帮助先发、签到/运势 +300 ms 的混合负载中，签到 805.1/660.0 → 324.2/317.3 ms、运势 578.1/596.4 → 273.8/287.0 ms，帮助页本身没有回退。6 组代表卡片解码像素全部一致、尺寸保持 1600×1440 与 960×1400；重复签到 10/10 样本状态不变，渲染次数、图片回复与文字降级契约不变。完整数据与勘误见 `docs/sign-fortune-latency-2026-11-19.md`。
- 需要复现各阶段耗时时，用 `go build -tags renderstage ./cmd/renderer` 构建，并设置 `OTONASHI_RENDER_STAGE_TIMING=1`；服务会把 `content_set`、`content_ready`、`selector`、`document_stable`、`screenshot`、`total` 逐行写到 stderr。默认构建不编译该文件，`stageStart`/`stageEnd` 为空操作，不改变生产行为。

## 测试

### 无浏览器单元测试

桩测试覆盖参数校验、HTTP 状态和错误码、并发上限、队列满、排队超时、页面替换、浏览器重建、优雅关闭以及指标标签：

```powershell
go test ./... -count=1 -timeout=60s
```

### 真实 Chromium 冒烟

设置现有浏览器路径后执行；未设置时该测试自动跳过：

```powershell
$env:RENDER_SMOKE_CHROMIUM = "[program-files]\Google\Chrome\Application\chrome.exe"
go test ./internal/renderer -run TestChromedpSmoke -v -count=1 -timeout=60s
go test ./internal/renderer -run 'TestChromedpDocumentStableWaitsForInlineAssets' -v -count=1 -timeout=60s
go test ./internal/renderer -run 'TestChromedpEgressRealBrowser|TestChromedpInlineCardStillRenders' -v -count=1 -timeout=120s
```

该测试启动隔离服务与浏览器，验证 `network_idle`、`document_stable`、选择器等待、PNG 解码及 DPR 后的尺寸，并关闭浏览器。`TestChromedpDocumentStableWaitsForInlineAssets` 用内联 `<img>` 与 CSS 背景色双资源采样像素，证明 `document_stable` 在截图前完成了解码与背景图加载。

## 本次实际验证记录

验证日期：2026-11-13。以下均为本机实际输出，不是性能推算。

### 格式化、单元测试和构建

```text
> go fmt ./...
（无文件被重新格式化）

> go test ./... -count=1 -timeout=60s
?    go-render/cmd/renderer [no test files]
ok   go-render/internal/httpapi 0.805s
ok   go-render/internal/renderer 0.978s
ok   go-render/pkg/render/api 0.382s

> go build ./...
（无输出，退出码 0）

> go vet ./...
（无输出，退出码 0）
```

额外的 `go test -race ./...` 未记为通过：当前环境 `CGO_ENABLED=0`，Go 返回 `-race requires cgo`；未为此安装额外软件。

### 真实浏览器 Go 冒烟

```text
=== RUN   TestChromedpSmoke
    browser_smoke_test.go:65: smoke render succeeded: duration=543.6194ms bytes=5989 dimensions=640x400
--- PASS: TestChromedpSmoke (1.20s)
PASS
ok   go-render/internal/renderer 2.039s
```

### 独立进程 HTTP 冒烟与优雅关闭

使用构建出的 `cmd/renderer`、本机 Chrome、2 个页面和容量 4 的队列，真实请求 `/v1/render`：

```text
renderer_pid=157668
health=ok status=200 content_type=image/png elapsed_ms=556 bytes=7675 dimensions=640x400 sha256=A8FB333B524782A48CB446CA7C9973D639EEFD534C43D66B548F9BBC854934F5
metric=render_active_requests 0
metric=render_duration_seconds_count{result="success"} 1
metric=render_queue_length 0
metric=render_requests_total{result="success"} 1
service_graceful_exit=true service_exit_code=0
renderer_child_chrome_processes=0
```

服务日志依次确认 `renderer started`、`HTTP server listening`、三个 200 请求、`shutdown signal received` 和 `renderer stopped`；标准错误为空。

这些结果是**单次冒烟**，只证明隔离服务可用，不能当作 P50/P95 性能结论，也未与历史 puppeteer 样本做统计 benchmark。

## 目录结构

```text
cmd/renderer          独立进程入口、配置、HTTP/信号生命周期
internal/httpapi      JSON API、错误映射、访问日志、健康与指标端点
internal/renderer     页面池、队列、崩溃恢复、chromedp/CDP、指标
pkg/render/api        可复用的渲染请求、选项和公共错误契约
```

## 部署边界

默认只监听 loopback。鉴权默认关闭（`-auth-token` 为空），页面出站网络默认阻止，适用于受信任的本机核心调用。若服务改绑到非回环地址，应同时配置 `-auth-token` 与传输层保护；只有在模板完全可信时才考虑 `-allow-network`。鉴权与出站隔离都不替代进程/网络层边界：被放行的 HTTP 请求仍可访问本机与内网服务。

本次验证只启动了隔离的 renderer/Chromium，没有启动 SnowLuma、没有操作 WSL；对 `mysy2` 仅做了只读路径调查，未修改其中任何文件。
