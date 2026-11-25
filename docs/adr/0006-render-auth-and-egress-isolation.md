# ADR 0006：渲染服务可选 Bearer 鉴权与页面出站网络隔离

- 状态：已采纳（2026-11-15，M7 / P2-2 落地）
- 相关代码：`go-render/internal/httpapi/auth.go`（`authorized`、`requireAuth`）、`go-render/internal/httpapi/handler.go`（`Config.AuthToken`、401 映射）、`go-render/internal/renderer/egress.go`（`EgressPolicy`）、`go-render/internal/renderer/egress_sinkhole.go`（进程级 sinkhole 代理）、`go-render/internal/renderer/browser.go`（CDP `Fetch` 拦截、`Network.setBlockedURLs`、代理启动参数）、`go-render/cmd/renderer/config.go`（`-auth-token`、`-allow-network`）、`Otonashi/internal/render/client.go`（`Options.AuthToken`、`ErrorUnauthorized`）
- 相关测试：`go-render/internal/httpapi/auth_test.go`、`go-render/internal/renderer/egress_test.go`、`go-render/internal/renderer/egress_sinkhole_test.go`、`go-render/internal/renderer/browser_egress_smoke_test.go`、`Otonashi/internal/render/auth_test.go`、`go-render/cmd/renderer/config_test.go`
- 取代关系：闭合 `docs/engineering-quality-review-2026-11-15.md` P2-2 与兼容矩阵 §10.4；不改变 ADR 0002/0005 的 provider 接口

## 背景

`go-render` 原先没有任何 HTTP 鉴权，且被注入的 HTML 在 Chromium 内可以发起任意 `http(s)`、`file` 等请求：一个不可信模板就能抓取外网资源、探测本机/内网端口，或通过 `file:` 读取本地文件。默认监听 `127.0.0.1` 降低了暴露面，但本机其他进程与被注入内容仍可触发上述行为，渲染服务不构成安全边界。

M7 要求在不破坏离线单测默认零配置启动路径的前提下，提供可选鉴权与默认关闭的页面出站访问。

## 决定

### 1. 可选共享密钥鉴权

- `go-render` 新增 `-auth-token` / `OTONASHI_RENDER_AUTH_TOKEN`，默认空串表示不鉴权，行为与之前一致。
- 非空时 `POST /v1/render` 要求 `Authorization: Bearer <token>`；缺失、前缀不符或 token 不匹配返回 `401`，JSON `code=unauthorized`，并带 `WWW-Authenticate: Bearer realm="otonashi-render"`。
- token 比较使用 `crypto/subtle.ConstantTimeCompare`，避免按字节提前返回的时序侧信道；前缀判断只决定是否进入比较，不构成秘密信息。
- `GET /healthz` 与 `GET /metrics` **保持免鉴权**：它们不提供渲染能力，是探活与抓取入口；在文档与 README 参数表中写清。
- 启动日志与 HTTP 访问日志都不打印 token；配置校验拒绝首尾空白与换行，避免 header 注入和“看似配置、实际不匹配”。
- `Otonashi` 的 `render.auth_token` 非空时，客户端自动附带同一 Bearer 头；`401` 分类为 `ErrorUnauthorized`，不参与重试，降级文本提示检查 `auth_token`。URL 内嵌凭据仍被拒绝，凭据只从显式配置读取。

### 2. 页面出站网络隔离（默认拒绝）

- 每个 Chromium 页面在创建时启用 CDP `Fetch.enable`（`URLPattern: "*"`，请求阶段），所有页面子请求在发出前经过 `EgressPolicy.Allows`。
- 始终放行 `data:`、`about:`、`blob:`：它们不离开浏览器。
- `EgressPolicy` 零值阻止 `http`、`https`、`ws`、`wss`、`file`、`ftp` 及未知 scheme，返回 `BlockedByClient`。默认部署因此无法通过渲染抓取外网、扫描内网或读取本地文件。
- `-allow-network` / `OTONASHI_RENDER_ALLOW_NETWORK=1` 是显式放行开关：只允许 `http(s)`/`ws(s)`；`file:` 与未知 scheme 仍阻止，避免“放行网络”顺带打开本地文件读取。环境变量只认 `1/true/yes/on`，拼写错误按关闭处理（安全默认）。
- 拦截回调在独立 goroutine 中调用 CDP：Chromium 的命令响应由事件监听 goroutine 分发，若在监听回调内同步等待响应会自锁；这一实现细节写进 `browser.go` 注释。
- `ProviderConfig` 增加 `AllowNetwork` 字段并透传到 `NewChromedpBrowserWithPolicy`；旧 `NewChromedpBrowser` 保留为“默认全阻止”的兼容入口，既有调用与 smoke test 不受影响。

### 3. WebSocket 与 Worker 的出站拦截（2026-11-16 补口）

审查复现：`Fetch.enable(URLPattern: "*")` 只能看到页面子资源请求，**WebSocket 握手不经过 Fetch**。默认拒绝时，`AllowNetwork=false` 的页面仍可向本机服务完成一次 WebSocket 握手（服务端记录 1 次请求），而同一页面的图片 GET 被拦截。这是默认策略的真实缺口，不是纯函数断言问题。

修复分两层，且都在请求发出前生效：

- **页面级网络阻断**：页面创建时在 `Network.enable` 之后调用 `Network.setBlockedURLs`，模式为 `http://*:*/*` 与 `https://*:*/*`。Chromium 会用 URL 的 http(s) 形式匹配 ws(s) 握手，因此主框架 WebSocket 在打开 socket 之前就被拒绝；`ws://`、`wss://` 形式的 URLPattern 不被该匹配器接受（Edge 157 实测不生效）。`data:`、`about:`、`blob:` 不经过该阻断表，仍正常渲染。
- **进程级 sinkhole 代理**：默认拒绝时，`NewChromedpBrowserWithPolicy` 先在本机 `127.0.0.1:0` 建立一个只接受并立即关闭连接的监听器，再以 `--proxy-server=http://127.0.0.1:<port>` 与 `--proxy-bypass-list=<-loopback>` 启动 Chromium。代理是进程级设置，主框架与 dedicated worker 的 http(s)/ws(s) 都会先到该监听器，绝不转发到目标；`<-loopback>` 取消 Chromium 对 loopback 的隐式代理绕过，否则 `127.0.0.1` 仍会直连。
- 之所以不能只靠 `Network.setBlockedURLs`：页面可从 `blob:` 创建 Worker，Worker 内的 `new WebSocket` 属于 Worker target，页面级阻断表不覆盖；实测 `AllowNetwork=false` + 页面阻断时，Worker 的握手仍到达服务端 1 次。代理启动参数是进程级，才能闭合该路径。代理监听器生命周期与浏览器绑定，`Close` 时先取消浏览器再关闭监听器。

真实浏览器回归（`TestChromedpEgressRealBrowser`，Edge `157.0.4341.46`，本机 `httptest` 统计到达次数，服务统一返回 400，命中即出站证据）：

| 场景 | HTTP 图片 GET | WebSocket 握手（页面） | WebSocket 握手（Worker） |
|---|---|---|---|
| `AllowNetwork=false`（默认） | 0 | 0 | 0 |
| `AllowNetwork=true`（对照） | 1 | 1 | 1 |

测试先用页面完成标记 + 有界 5 秒等待确认探测结束，再取计数；不以截图完成当作没有出站。allow 对照必须关闭 Edge 的 `LocalNetworkAccessChecks` / `LocalNetworkAccessChecksWebSockets`，否则浏览器自身会拦住对本机 `httptest` 的访问，对照将失去意义。该 feature 关闭只存在于测试专用启动路径（`newChromedpBrowser` 的 `extra` 参数），生产默认启动参数不包含它。

## 后果

- 默认路径完全向后兼容：不配置 token 时仍免鉴权；不配置 `-allow-network` 时页面只能使用内联 `data:`/`about:`/`blob:`，纯本地 HTML 渲染不受影响。默认拒绝时浏览器会多一个本机代理监听器与两条启动参数，渲染结果与既有 PNG 尺寸契约不变。
- 离线单测不依赖真实 Chromium：鉴权、401 映射、token 透传、`EgressPolicy`、sinkhole 监听器均为纯函数/HTTP/本地 socket 测试；真实浏览器检查在 `RENDER_SMOKE_CHROMIUM` 显式启用时单独运行。
- **已覆盖的出站面**：页面子资源（`Fetch`，含 `http(s)`、`file`、`ftp` 与未知 scheme 的判定）、主框架 WebSocket 握手（`Network.setBlockedURLs`）、主框架与 dedicated worker 的 `http(s)`/`ws(s)`（进程级 sinkhole 代理）。`data:`、`about:`、`blob:` 不受影响。
- **残留边界一**：sinkhole 依赖 Chromium 遵守代理设置。WebRTC/STUN、Direct Sockets（TCP/UDP）、QUIC/WebTransport 等不走 HTTP 代理的通道未做验证，不能据此宣称“所有协议全部隔离”；需要进程/网络层隔离（防火墙、容器网络策略）才能形成完整边界。Chromium 自身的后台流量（组件更新、崩溃上报等）在默认拒绝时也会被代理挡住，但不属于页面策略的证明范围。
- **残留边界二**：开启 `-allow-network` 后，页面仍可访问本机与内网地址；该开关只应授予可信模板。没有做域名白名单，是因为当前没有可信域名清单，先保留“全放行/全阻止”两档，避免给出虚假的细粒度安全感。allow 对照还受浏览器 Local Network Access 检查影响，真实浏览器测试需在测试启动路径关闭该 feature。
- **残留边界三**：`/metrics` 免鉴权会暴露渲染计数与耗时；默认只监听 loopback。若改绑非回环地址，应同时配置 token 与网络层访问控制。
- 401 不重试避免了错误凭据下的请求风暴；恢复需要改配置并重启/重建客户端，不做运行时热更新。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 必填 token（无空值） | 会破坏离线单测与零配置启动路径；本机受信任调用是当前主要形态。 |
| 用 `Network.setBlockedURLs` 黑名单 | 只能按 URL 模式阻止，难以表达“允许 data/about/blob、其余全拒”，且新增 scheme 容易漏配；`Fetch` 在请求阶段逐条判定更可审计。 |
| 仅启动 Chromium 时加 `--host-resolver-rules` | 只能挡 DNS 解析，挡不住 `127.0.0.1` 直连、`file:` 与已解析地址；不是请求级策略。 |
| 域名白名单 + 通配 | 当前没有可信域名清单；白名单的解析/重定向/大小写边界需要额外设计，先做安全默认更稳。 |
| 在 `Service` 层做鉴权 | 鉴权属于 HTTP 传输边界，放在 `httpapi` 中间件最直接；`Service` 不应关心调用者身份。 |
| 在事件监听回调里同步 `ContinueRequest` | 会与 chromedp 的命令响应分发共用同一 goroutine，形成自锁；必须异步调用。 |
| 仅靠 `Fetch.enable` 拦截 WebSocket | CDP `Fetch` 只拦截页面子资源，WebSocket 握手完全不经过它；实测默认策略下握手仍到达服务端。 |
| 仅靠 `Network.setBlockedURLs` | 能挡主框架 WS，但 dedicated worker 的 WS 属于 Worker target，页面级阻断表不覆盖；实测 Worker 握手仍到达。 |
| 收到 WebSocket 握手事件后再关闭连接 | 事件到达时握手请求已发出，既不能证明“请求前阻止”，也给服务端留下了出站记录。 |
| 固定指向一个假定关闭的端口作为代理 | 依赖端口恰好未被占用，结果不确定；改为进程内绑定的 sinkhole 监听器，端口唯一且可控。 |

## 如果重来一次

会把 `EgressPolicy` 与 `ProviderConfig` 的字段一起设计进 ADR 0005 的 provider 契约，而不是等到 M7 再扩字段；同时会把“监听回调不得同步调用 CDP”写成 provider 实现的通用约束，因为它对所有基于事件拦截的后端都成立，而不只是 chromedp。更早地把“拦截”拆成“页面请求判定”和“进程网络边界”两层：`Fetch` 只适合前者，WebSocket/Worker 需要后者，这样第一次实现就会带上 sinkhole 代理与真实浏览器计数回归，而不是等审查复现后再补。
