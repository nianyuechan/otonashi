# logier 卡片插画 provider（2026-11-17）

本文件记录 `plugins/logier` 新增的可复用插画 provider：选择链、配置、缓存预算、失效规则与验证边界。它服务于 `logier.sign` 与 `logier.jrys` 的卡片插画，后续卡片可直接复用同一个 provider。

> 2026-11-25（工单 #011）更新：自绘 SVG、内置 JPEG 与内置插画池已全部删除，不再作为任何兜底。当前只有两种真实图源：`illustration_dir` 本地图库（默认 `./data/illustrations`，按账号+用户轮换），以及 `remote_illustration_enabled: true` + `illustration_urls` 的远程随机图接口（远程优先，失败降级本地真实图库）。两处都没有可用图片时，卡片顶部只保留主题渐变与手账边框。下文涉及“内置图/内置池/SVG”的历史描述均以此为准。
>
> 2026-12-03 更新：远端优先模式的请求路径不再同步等待远端。手工图库 + 已校验落盘的 `.remote-batch` 批次直接服务，远端每 48 小时在后台换一批；只有合并池与内存验证缓存都为空时才做一次兜底下载。详见 §11 与 ADR 0018。

## 1. 为什么要有这一层

原版 `logier-plugin` 的签到/运势卡片会从 `defSet/Urls.yaml` 的 `image_urls` 里按功能随机取一张图，取不到就回退内置图。迁移到 Go 后卡片最初只带一张内置图，缺少“素材不足时仍保持随机配图”的保底路径。本 provider 保留原版的随机体验，同时把每个图源都变成**显式配置**：

1. 配置的本地素材，或仍有效的已校验图片缓存；
2. 上一步没有可用图片时，才尝试**明确启用**的远程随机图源；
3. 下载失败、超时、类型不符或图片无效，回退随构建内置的默认图。

未配置远程源时不会发起任何网络请求，默认构建继续离线运行。远程图片由 Go 下载并校验后转成内联 `data:` URI，交给 go-render；渲染器保持 `allow-network=false`。

## 2. 配置

命名空间：`plugins.settings["logier.illustration"]`，按普通 defaults / users / groups 分层浅覆盖。

| 键 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `sources` | 字符串列表 | 空 | 本地绝对路径（文件或目录）或 `http(s)://` URL；最多 4 条本地 + 8 条远程，超出部分忽略 |
| `remote_enabled` | 布尔或 `true/false/yes/no/on/off/1/0` 字符串 | `false` | 远程源总开关；为 `false` 时只读本地素材与缓存 |
| `allow_private_hosts` | 同上 | `false` | 允许回环/私网/link-local 等非公网地址；仅供本机假服务与受控内网使用 |
| `remote_batch_interval` | 时长字符串或秒数 | `48h` | 后台批次刷新间隔；`"36h"` 或 `129600` 均可，钳制在 1 小时–30 天，非法/非正值回落 48 小时 |
| `avatar_enabled` | 同上 | `false` | 签到 QQ 头像开关；必须与 `remote_enabled: true` 同时开启，否则不请求网络 |
| `avatar_source` | 字符串 | `https://q1.qlogo.cn/g?b=qq&nk={user_id}&s=640` | 头像 URL 模板；必须且只能含一个 `{user_id}`，实际账号只替换该占位符 |

示例（不含凭据）：

```yaml
plugins:
  settings:
    logier.illustration:
      defaults:
        sources:
          - "F:/pictures/logier/cards"
          - "F:/pictures/logier/sign"
        remote_enabled: false
```

```yaml
plugins:
  settings:
    logier.illustration:
      defaults:
        sources:
          - "F:/pictures/logier/cards"
          - "https://example.invalid/logier/sign-{n}.jpg"  # 仅示例，不保证可用
        remote_enabled: true
```

只启用签到 QQ 头像、插画仍使用本地或内置素材时，保持 `sources: []`：

```yaml
plugins:
  settings:
    logier.illustration:
      defaults:
        sources: []
        remote_enabled: true
        avatar_enabled: true
        # 缺省即 q1.qlogo.cn；仅在受控环境需要替换时设置：
        # avatar_source: "https://example.invalid/avatar/{user_id}.png"
```

头像请求会把消息发送者的 QQ 号替换进 URL 模板，因此属于显式启用的第三方公网请求；默认配置不会发出。下载完成后只把校验过的图片字节内联到签到 HTML，远程 URL 不会进入渲染器。获取失败、超时、配置关闭或用户 ID 非法时仍使用昵称首字占位，不会把整张签到卡降级为文字。

分层语义沿用插件设置注册表：`groups["100"]` 或 `users["200"]` 只需写要覆盖的键，`sources` 是整字段替换；未写 `remote_enabled` 的层继承上一层。一个账号/群的 `sources` 只影响该账号/群，缓存命中也会再次核对当前层配置的来源集合，不能借用另一个账号的图。

## 3. 选择链与随机性

- 本地素材与缓存合并成一个候选池，**每次取图独立随机**，不是“每人每天固定一张”。
- 本地目录最多递归 3 层、取前 16 个普通文件；单图 ≤1 MiB、单路径 ≤16 MiB；跳过符号链接与非普通文件；非图片文件逐条跳过而不使整目录失败。
- 本地快照 5 分钟重扫一次，便于替换素材而无需重启；快照存活期间只读共享。
- 远程源顺序每次从随机偏移开始遍历，第一个源失败不会永远固定第二个源。
- 远程源失败后进入 30 秒退避，期间该源不再拖慢命令；成功即清除退避。
- 远程侧维持一个有界候选池（目标 3 张）：多源时每源最多一张、总池不超过源数；只有一个随机图 URL 时，同源允许产出 3 张不同图片。由后台补图补齐，命中缓存时不下载。
- 前台下载、后台补图、并发合并、退避与探测记录都按“来源集合 + 网络策略”分区；同一 URL 在仅公网账号被拒绝，不会让允许该来源的另一个账号跟着退避。

## 4. 缓存预算与失效

| 维度 | 值 |
|---|---|
| 条目上限 | 8 |
| 总字节上限 | 16 MiB |
| 有效期 | 10 分钟 |
| 键 | 图片内容 SHA-256 |
| 来源过滤 | 远程源 URL 的 SHA-256，按当前账号/群配置集合过滤 |
| 来源归属 | 每张图最多保留 8 条来源记录，每条记录整条下载路径是否经过非公网地址 |
| 远端候选池 | 目标 3 张：多源时 `min(远程源数, 3)`；单源时允许同源 3 张 |

- 缓存只保存**已校验的插画字节**，不保存渲染后的整张卡片、昵称、签到数据或聊天内容。
- 命中后仍会按当前配置的 `sources` 过滤：账号 B 没有配置账号 A 的来源时，即使进程内缓存里有那张图也不会发给 B。
- 内容相同但来源不同的图不会互相覆盖来源归属：A、B 两个来源返回同一张图时合并为一条缓存，两个来源都可继续命中。
- 来源标记了“整条下载路径经过非公网地址”时，只有 `allow_private_hosts: true` 的账号能命中；缓存、并发合并与连接池都按这个策略分区。重定向的第一跳是私网、最后一跳是公网时，仍按私网来源处理。
- `sources` 改变后，旧来源的缓存不再被选中；新来源重新下载。缓存过期或超过条目/字节上限时按 LRU 淘汰。
- 同一来源、同一网络策略的并发补图请求合并为一次下载；合并只覆盖“取图”这一步，业务处理、渲染与回复仍各自执行。
- 下载使用脱离调用者的 4 秒上下文（另加 1 秒收尾）：一个调用者取消不会取消其他等待者仍需要的下载，但已取消的调用者立即返回 `context` 错误，不再继续取图或降级出图。后台补图由同一个上下文约束；`Close()` 会先取消、再等待当前补图 goroutine 退出，第二次 `Close()` 也会等到同一个 `closeDone` 关闭才返回。

## 5. 下载与校验边界

- 连接池按网络策略分为两个：允许私网与仅公网各一个 `http.Transport`，互不复用空闲连接；同一策略内仍复用连接。`Proxy=nil`，自行解析域名并只拨号已校验的 IP，重定向后重新校验目标地址。
- 每次成功响应都用 `httptrace.GotConn` 记录整条下载路径每一跳的对端地址；任一跳不是该策略允许的公网地址，就把这批字节标成 `privateOnly`。连接复用（没有重新拨号）时也保留首次拨号时记录的 peer，策略不会因此被绕过。
- 默认拒绝回环、私网、link-local、CGNAT、文档/保留网段与 IPv6 非公网地址；`allow_private_hosts` 才放行。
- 重定向最多 2 次；TLS 使用默认校验；禁止 `file://`、相对路径、UNC 与设备路径。
- 连接超时 2 秒，整次下载 4 秒；响应体上限 1 MiB（HTML 文档整体仍受 go-render 4 MiB 请求预算约束）。
- 只接受 `image/jpeg`、`image/png`、`image/gif`；必须通过 `DecodeConfig` 与完整解码，沿用表情图库的 4096 边、8 Mi 像素、GIF 64 帧限制。
- 非 2xx、HTML 响应、截断/损坏图片、超限与不支持的类型一律降级为内置图。
- 日志只记录来源 host 与失败原因，不输出完整 URL、路径或查询参数。

## 6. 卡片接入

- `logier.sign`：`SignOptions.Illustration` 可选；卡片数据新增 `Illustration` 与 `IllustrationHeight`，模板以 `<img style="height:...px">` 内联展示，宽度固定 760 px。2026-11-19 起另有 `SignOptions.Avatar`，复用同一 provider 的显式头像配置、缓存、下载校验与生命周期；头像获取失败只回退首字，不影响卡片图片回复。
- `logier.jrys`：`FortuneOptions.Illustration` 可选；图片作为 `.card` 最底层背景（`url("data:...")` 加两层半透明渐变覆盖），保持原版版式与 480×700 尺寸。
- 两个插件都不强依赖 provider：未注入时继续使用内置图，行为与接入前一致；头像未注入时继续使用首字占位。
- `internal/app` 在内置插件注册前创建共享 provider，按事件 `AccountID`/`GroupID` 读取 `logier.illustration` 视图，因此两个卡片及签到头像共用同一份有界缓存与退避状态。

2026-11-20 起，签到在完成状态更新和寄语选择后，并行准备插画与头像，两个结果收齐后才生成卡片。普通错误分别使用内置插画或首字头像，不取消另一项；取消与任一 provider panic 时取消并等待同伴退出，panic 仍交回既有 handler 隔离边界。未注入头像 provider 时沿用原同步路径。注入的 provider 必须支持并发并及时响应上下文取消；共享 provider 的 `ConfigFor`、`Now`、`RandIntn` 回调也必须并发安全。独立取图的随机调用顺序不保证，签到增益与寄语的原调用顺序保持不变。

## 7. 验证

- `illustration_internal_test.go`：本地绝对路径、目录随机、多图随机、本地优先且不触发远程、远程下载与缓存 TTL、并发合并、取消传播、无效载荷降级与退避、HTML 类型拒绝、重定向 2/3 跳、默认拒绝私网、超限、缓存条目/字节/TTL、跨账号来源隔离、地址策略、源顺序覆盖；以及本轮新增的逐跳来源、单 URL 轮换、跨策略退避隔离、活跃元数据上限、探测冷却和 `Close` 等待补图退出。
- `illustration_e2e_test.go`：普通 YAML → `config.Load` → `app.New` → fake OneBot + fake render，断言签到卡内联了 YAML 配置的远程 PNG 与发送者头像、运势卡把配置的插画用作背景，且没有回退内置 JPEG 或把远程 URL 泄漏给渲染器。这是“配置确实注入 provider”的端到端证据。
- `avatar_internal_test.go`：头像默认/私网拒绝、URL 模板校验、并发 single-flight 与缓存命中；`sign_test.go` 另覆盖有效头像、获取错误与空头像时的卡片内图片回复和首字兜底。
- `sign_artwork_lifecycle_test.go`：用屏障验证插画/头像重叠，覆盖普通错误独立回退、取消排空、两侧 panic 隔离与 join、返回前释放子 context、未注入头像时直传原 context，以及寄语先于取图。`sign_artwork_test.go` 的 `TestMeasureSignArtwork` 需显式设置输出路径；它用真实临时 SQLite、本机 HTTP 图源和 fake renderer/sender 分开测首签/复签及默认/双冷/单冷/双暖，不代表浏览器或 QQ 延迟。
- 所有 HTTP 单元用例都使用本机 `httptest`，没有访问真实公网图源；本文件不声称任何外部图源长期可用。真实 QQ/SnowLuma 的在线结果单独写入当次验收报告。

2026-11-20 本机受控对照：同一 harness、真实临时 SQLite、并发 1，每场景首签/复签各 10 样本，三轮 before/after；第三轮反序运行，基线以 Go overlay 使用原 `sign.go`。本机插画延迟 80 ms、头像 120 ms 时，双冷首签中位 213.3–214.2 → 132.4–132.5 ms，复签 202.7–204.0 → 121.9–122.3 ms；候选 60/60 双冷样本的 HTTP 区间重叠。六轮共 600 个 HTML 哈希及 60 份完整导出请求按场景与首/复签逐项一致，每样本恰好处理、渲染、回复各一次。单冷没有相应收益；默认禁用与双暖复签仍有约 0.06–0.41 ms 的轮次差异，首签含 SQLite 落盘波动，不声称零开销或暖路径提速。渲染器和发送器均为 fake，上述数字只衡量卡片准备阶段，不能换算真实浏览器或 QQ 整链路提升。

## 8. 已知边界

- 本地素材路径是**启动后可读的本机路径**，不复制进仓库；不同部署需要各自准备素材。
- 远程图源的可用性、授权与内容合规由部署者负责；本 provider 只做传输与图片安全校验，不做内容审核。
- 缓存是进程内的，重启后清空；多进程部署各自持有一份。
- 没有“每人每天固定一张”策略；若未来需要，应作为显式配置新增，而不是改变现有随机语义。

## 9. 2026-11-18 复核修正

复核发现四处与“随机配图、按账号隔离”直接冲突的实现问题，均已修复并补了回归测试。

| 问题 | 原实现 | 现在 |
|---|---|---|
| 跨账号私网绕过 | 全体共用一个 `http.Transport`；账号 A 允许私网并下载后，账号 B 同主机的下一跳直接复用空闲连接，不触发拨号，也就跳过了地址检查 | 连接池、并发合并键、缓存可用范围都按 `allow_private_hosts` 分区；缓存条目按来源记录对端是否非公网，公网策略不能命中私网取得的字节 |
| 远程池钉一张图 | 缓存命中即返回；首次下载后 10 分钟内只有这一张，随机配图退化成固定图 | 有界候选池（目标 3 张）+ 后台补图；补图单飞、可被 `Close` 取消、同一来源 1 分钟内不重复探测；命中不下载 |
| 内容去重丢来源 | 一个内容条目只记一个 `sourceKey`，另一来源写入同一内容时覆盖归属，原账号随后失配 | 条目保留最多 8 条来源归属，合并而不覆盖；每个来源各自记录是否私网取得 |
| 本地快照无总预算 | 只有单路径 16 MiB/16 图；多账号多目录的过期快照不会回收 | 每次取图先清理全部过期快照；整个进程共享 8 路径 / 24 MiB 预算，超限按最近使用淘汰 |

预算口径要分清：`illustrationMaxLocalImages`/`illustrationMaxLocalBytes` 约束**单条配置路径**，`illustrationLocalCachePaths`/`illustrationLocalCacheBytes` 约束**整个进程的本地快照缓存**。前者防一个目录吃满内存，后者防多个账号的目录相加越界。

验证补充：

- `TestIllustrationDoesNotReuseAnotherAccountsPrivateConnection`：A 允许私网、B 不允许且配置同一主机的不同 URL；B 必须回退内置图且不产生第二次请求。
- `TestIllustrationDoesNotMergeFetchesAcrossNetworkPolicies`：同主机同 URL、并发两个策略，公网调用者不能加入私网下载。
- `TestIllustrationRotatesBoundedRemotePool`：12 次连续取图至少出现 2 张（实测 3 张）不同图，且总下载次数等于池目标；随后 12 次命中不再下载。
- `TestIllustrationRefillIsCoalescedAndCancellable`、`TestIllustrationCacheKeepsPrivateProvenance`、`TestIllustrationCacheSharesContentWithoutLosingSources`、`TestIllustrationCacheMetadataStaysBounded`。
- `TestIllustrationLocalCacheExpiryReclaimsSharedBudget`、`TestIllustrationLocalCacheHonoursTotalBudget`。

## 10. 2026-11-18 Batch 1 补强

上一轮集中修了连接池与缓存归属；本轮复核又发现策略记录、单源轮换、探测键和 `Close` 语义仍有反例，均已在 `67f1118` 修复。

| 反例 | 原行为 | 现在 |
|---|---|---|
| 私网首跳 → 公网末跳 | 只记最后一个 peer，整条路径被当成公网，公网账号能命中私网字节 | `GotConn` 逐跳收集 `RemoteAddr`；任一跳非公网或无 peer 即 `privateOnly` |
| 跨账号策略退避串扰 | 失败/探测记录只按来源键，账号 B 对同一 URL 的拒绝让账号 A 也退避 | 下载、补图、single-flight、退避、探测全部用 `(sourceKey, allowPrivate)` 作为 flight key |
| 单 URL 十分钟一张 | 池目标按源数封顶，单源永远只补 1 张 | `illustrationPoolTarget` 单源为 3；`nextRefillSource` 先补“本策略无图”的源，再在 1 分钟后重探已有图的源 |
| 故障源 31 秒探测两次 | 前台与后台用不同键写探测记录，冷却被绕过 | 统一 `probes.mark(policy)`；前台成功/失败也记，1 分钟内同一策略同一来源只探测一次 |
| 活跃元数据无上限 | 只清过期项，活跃的失败/探测条目可无限增长 | `illustrationAttempts` 上限 64，`illustrationFailures` 上限 `2*maxSources+4`；超限按最旧淘汰 |
| `Close()` 不等待 | 只标记 closed/cancel，补图 goroutine 可能仍在跑 | `Close()` 取消后等待 `refillExit` 关闭，并用 `closeDone` 让第二次 `Close()` 同步等待 |

对应回归测试：`TestIllustrationRedirectProvenanceKeepsAllHops`、`TestIllustrationSingleRandomURLRotatesWithinTTL`（15 次选图/9m20s，3 张不同图/3 次 HTTP，之后 5 次暖调用不再下载）、`TestIllustrationFailureBackoffDoesNotCrossPolicy`、`TestIllustrationPublicProvenanceIsReused`（合法公网 peer 字节跨账号复用）、`TestIllustrationActiveMetadataStaysBounded`、`TestIllustrationRefillRespectsProbeInterval`（31 秒内失败源只探测 1 次）、`TestIllustrationCloseWaitsForRefillExit`。

默认离线与来源优先级未变：本地素材或有效缓存优先，冷缺失才尝试显式启用的远程源，失败回退内置图；账号/群配置隔离与图片预算保持不变。网络用例仍全部使用本机 `httptest`。

## 11. 2026-12-03 本地批缓存优先与隔日换批

### 11.1 问题

现网日志（2026-12-02）显示开启 `remote_illustration_enabled` 后，`#帮助`、`#R帮助`、`#面板帮助` 多次落在 10–11.5 秒；单次 `t.mwm.moe` 请求要等满 4 秒超时才回退本地。`data/illustrations/` 明明有 `01..08.webp`，请求路径却仍先同步访问远端，导致“有图也慢”。

### 11.2 请求路径

`Illustration()` 的远端优先分支改为：

1. 调用 `maybeBatchRefresh`，只判断是否需要后台换批，**不做任何网络 IO**；
2. `localPool` 合并手工图库与当前策略的已落盘批次，有图立即按用户避重返回；
3. 合并池为空时先查内存验证缓存（10 分钟 TTL），命中直接返回；
4. 仍为空才做一次继承调用方 `ctx` 的同步兜底下载；
5. 兜底也失败，返回 `errIllustrationUnavailable`，卡片走纯渐变。

因此只要本地有任意一张可用图，`#帮助` 不再承担远端超时；只有“全新安装、无本地目录、首次冷启动”才付一次兜底下载。

### 11.3 批次布局与策略隔离

```
<illustration_dir>/
  01.webp ... 08.webp            # 手工图库，provider 只读，绝不修改/删除
  .remote-batch/
    <policy-key>/
      state.json                  # {"version":1,"policy":...,"updated":...,"batch":"batch-<ns>","files":[...]}
      batch-<unixnano>/001.jpg ... 010.jpg
      .staging-<unixnano>/        # 仅在刷新期间存在
```

- `<policy-key>` = `sha256("otonashi.illustration.batch.v1\n" + allow_private + 每个有效 source 的 `pluginkit:`/`source:` 标记与 URL)[:32]`。源列表或 `allow_private_hosts` 任一变化都会得到新桶，内网源与公网源不共享目录、不共享字节。
- 批次目录是隐藏子目录；`loadIllustrationPath` 的递归扫描只对**根目录**放行隐藏文件，非根隐藏目录一律跳过。批次只由 `localPool` 按当前设置读取，不会被别的账号的通用图库扫描带出。
- 读取清单时校验 policy、批次目录名必须是 `batch-` 前缀的 basename、文件名必须是 `.jpg` basename；`Lstat` 拒绝符号链接。任何不合法条目静默跳过，不影响手工图库。

### 11.4 刷新与原子切换

| 维度 | 值 |
|---|---|
| 默认间隔 | 48 小时 |
| 间隔解析 | `remote_batch_interval`；Go duration 字符串或秒数；clamp 1h–30d；0/非法回落 48h |
| 失败退避 | 15 分钟 |
| 目标/上限 | 10 张；多固定源时不超过源数；绝对上限 12 张 |
| 单桶磁盘上限 | 24 MiB |
| 单张处理 | 现有 SSRF 地址检查 → 1 MiB 字节上限 → 8192 边 / 16M 像素解码校验 → `normalizeIllustrationJPEG`（宽 ≤700，JPEG，≤1 MiB） |

流程：`.staging-<ns>` 下载 → 至少 1 张成功 → 重命名为 `batch-<ns>` → 临时文件写 `state.json` 并原子重命名 → 清理旧 `batch-*`。远端全失败、全部图片无效或 `state.json` 写入失败时，staging 删除，旧批次与手工图库原样保留；失败只推进退避时间，不影响服务。

进程启动后第一次读取设置即从 `state.json.updated` 判断窗口；不到 48 小时不会重复请求。清单存在但批次目录丢失时视为未成功，立刻允许修复，避免整个窗口无图。

### 11.5 生命周期

批次刷新是单飞后台任务，绑定 `illustrationProvider.bgCtx` 与 `bgWork`：

- `Illustration()` 只调度，不等待；
- `Close()` 先 `bgCancel()` 取消请求，再等 `bgWork.Wait()` 排空，最后关闭 `closeDone`；`refillMu` 同时保护 `closed` 与 `bgWork.Add`，避免 `WaitGroup.Add` 与 `Wait` 竞态；
- 旧的内存补图 `refillExit` 仍在 `bgWork` 之前等待，`app.go` 的 `illustrationStop` 顺序不变。

### 11.6 回归测试

- `TestIllustrationRemoteModeServesLocalWithoutBlockingAndLocalModeStaysOffline`：有本地图时 500 ms 内返回本地；后台批次随后探测远端；`.remote-batch` 建立；手工 `local.png` 字节不变；关闭远端的账号看不到批次图。
- `TestIllustrationRequestsDoNotWaitForBlockedRemoteBatch`：远端 handler 阻塞到请求 ctx 取消，连续 3 次取图均 <500 ms。
- `TestIllustrationBatchRotatesEveryIntervalAndSurvivesFailures`：首次 10 张；47 小时不刷新；48 小时后换批且旧目录删除；远端全 503 时旧批与手工 `01..08.webp` 完好。
- `TestIllustrationBatchPoliciesOwnSeparateBuckets`：public / private / 不同 URL 三个 bucket 互不相同；private 批次对 public 桶与通用扫描均不可见。
- `TestIllustrationBatchIntervalClampsAndParses`：0→48h、5m→1h、60d→30d、`"36h"`、`7200`→2h、非法→0。
- `TestIllustrationCloseCancelsBlockedBatchFetch`：`Close` 在 2 秒内取消阻塞拉取并 join，`batchBusy=false`、`closeDone` 已关闭。

### 11.7 帮助卡成品 PNG 缓存

同一批次还为 `#面板帮助`（`plugins/miao/profile`）与 `#R帮助`（`plugins/rconsole`）补了成品 PNG 缓存，细节见 ADR 0018：

- 底图按 `(account, group)` 在 30 分钟固定槽位内钉住，单飞加载；加载失败不落槽；
- 最终 PNG 以 `pluginkit.CardPNGKey(cardType, version, heroURI)` 为键，4 条 / 16 MiB / 30 分钟，有界 LRU；
- 命中直接回复缓存字节，仍调用 `StoreCardOrigin` 写入原图回执，`#查看原图` 不受影响；
- `Stop()` 同时停止槽位与 PNG 缓存，不跨代泄漏。
