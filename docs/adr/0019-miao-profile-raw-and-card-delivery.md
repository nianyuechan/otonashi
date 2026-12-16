# ADR 0019：miao 面板原始数据、成品图片与发送体积治理

- 状态：已采纳（2026-12-03）
- 相关代码：`Otonashi/plugins/miao/profile/`、`Otonashi/pkg/plugin/pluginkit/card_png_cache.go`
- 相关契约：ADR 0004、0010、0016、0018

## 背景

生产日志显示 `miao.profile` 的冷查询为 7.36–13.37 s，其中上游 Enka/MiniGG/Mihomo 占 3.9–8.8 s、go-render Chromium 占 0.47–1.03 s、OneBot 发送占 2.77–4.05 s。热查询即使命中 SQLite 的单角色派生缓存，仍需 3.38–4.20 s：本地读取、伤害计算和 HTML 拼装只有约 120–180 ms，约 500 ms 重复进入 Chromium，2.77–3.49 s 卡在发送 2.4–3.5 MB 的无损 PNG。

同一台机器上 `rconsole` / `logier.sign` 的 62–93 KB JPEG 卡片 `send_ms` 约为 1.0–2.1 s，证明发送体积是主要差异。仅扩大派生缓存不能解决跨角色、跨模式、刷新后连续查询和重复成品卡片的开销，因此需要同时治理原始上游数据、成品图片、素材体积和公网容错。

## 决定

### 1. 原始上游 JSON 按世代缓存

1. `publicProvider` 增加可选的 raw provider 能力：拉取时返回实际命中的 `source`（`mgg` / `enka` / `homo` / `enkaHSR`）、`game` 和原始 `raw []byte`；转换仍由同一 provider 从 raw 完成。`Source` 只在固定 allowlist 内选择，UID/游戏先校验，URL 不含用户自由文本。
2. 插件以 `profile-raw:v1:<generation>:<game>:<uid>` 缓存 raw，载荷使用紧凑二进制头保存 `source`、`game`、`raw`，单份 raw 不超过 8 MiB。TTL 与派生缓存一致（默认 10 分钟）。键不含账号、群、用户或角色名，同一 UID 的角色/模式共享。
3. 同 `generation:game:uid` 的上游拉取在进程内 singleflight；leader 使用 `context.WithoutCancel(ctx)` 加 `profileLoadTimeout`，调用方取消不拖垮其他等待者。失败、空响应或无法转换的响应不写 raw 缓存。
4. 派生缓存仍为 `profile:v1:<generation>:<sha256(identity)>`，identity 含 game/uid/name/mode/damageIndex。raw 命中后本地转换并写派生缓存；raw 命中但角色未展示时返回真实错误或友好提示，不回退旧世代派生数据。
5. `#更新面板` 成功转换后递增 `profile-gen:v1:<game>:<uid>`，并在新世代写入刚拿到的 `(source, raw)`，随后才写累计列表。紧随其后的 `#角色面板` / `#伤害` / `#圣遗物` 可直接从新 raw 派生，不进行第二次外网请求。
6. `source` 随 raw 一起保存，派生 `dataSource`（`MiniGG-Api` / `Enka.Network` / `Mihomo` / `EnkaHSR`）和 `servName` 不因缓存而改变。

### 2. 成品图片缓存

1. 详情卡（`profile` / `dmg` / `artis`）在进入数据加载前检查成品图片缓存。键覆盖模板 `Version`、`generation`、`game`、`uid`、`name`、`mode`、`damageIndex`，不含 account/group/user；同一 UID 跨群共享。命中时不读上游、不计算、不进入 Chromium。
2. `#面板列表` 与 `#uid` 也缓存成品图片。列表键覆盖模板 `Version`、`generation`、`game`、`uid`、`heroURI`，以及实际角色字段（ID/Face/Name/Abbr/Star/Level/Cons/IsNew/排序结果）的摘要；`#uid` 键覆盖两个绑定列表、`Main` 序号、每个绑定的 `playerInfo` Name/Level/Face 和 `heroURI`。任何绑定、切换、删除、解绑或刷新导致的可见状态变化都必须产生新键。
3. 成品图片缓存使用 `pluginkit.CardPNGCache`，预算 24 条 / 48 MiB / 10 分钟，进程内存储，插件 `Stop()` 清空。缓存保存最终发送字节（PNG 或 JPEG），不再区分“PNG 缓存”。
4. 列表与 UID 卡的共享看板娘按 `(accountID, groupID)` 使用 30 分钟固定槽位，复用 `profileHelpHeroCache`；取图失败不钉空图。缓存命中仍写 `StoreCardOrigin`，`#查看原图` 回执不得因跳过 Chromium 而丢失。
5. 模板或发送编码变化必须递增详情/列表/UID 共用的卡片版本常量，避免旧图复用。

### 3. 渲染契约与发送格式

1. `/v1/render` 请求保持 ADR 0016 的视觉契约：`Width=700`、`DeviceScaleFactor=2`、`OmitBackground=true`、`ImageFormat=png`、`WaitDocumentStable` + `#ready`。渲染服务协议和透明圆角 PNG 输出不变。
2. 插件在渲染成功后执行发送前处理：把透明像素合成到深靛背景 `#101828`，以 JPEG Quality 90 编码；若结果超过 512 KiB，按 2 的步长降到 Quality 86。JPEG 仅在字节数小于原 PNG 时采用，否则继续发送 PNG。详情/列表/UID 使用该策略；`#面板帮助` 保持现有透明 PNG 缓存。
3. 该处理只改变对外发送的编码，不改变 Chromium 的 2x 像素密度、排版、高度或数据。深靛背景用于避免透明 PNG 转 JPEG 后出现黑边，并与卡片深色玻璃边缘衔接。
4. 发送使用 `sdk.ImageJPEG` 或 `sdk.ImagePNG`，按实际格式选择；图片超过 `sdk.MaxRenderImageBytes` 时仍按 ADR 0016 文本降级。

### 4. 本地素材预处理

1. `native_assets.go` 对宽或高超过 1400 px 的 `.png` / `.webp` 先解码，使用 Catmull-Rom 等比缩放到最长边 1400 px，再以 PNG 重编码；保留 alpha。仅当重编码结果小于原文件字节时使用，否则保留原始 WebP/PNG。解码失败时保留原文件，不阻断卡片。
2. 仍执行原有符号链接解析、资源根边界、扩展名 allowlist、单文件 ≤2 MiB 和 `Stop()` 清空。重编码结果进入现有 64 项 / 24 MiB / 30 分钟 URI 缓存。

### 5. 公网容错与本地 IO

1. 单源请求预算从 20 s 收紧到 9 s。GS 首选源按原 UID 前缀规则选择，备用源为另一家；SR 首选 `homo`，备用 `enkaHSR`。显式指定 `PublicProviderOptions.Source` 时只使用该源，不漂移。
2. HTTP 429、5xx、超时和可重试网络错误触发该源 45 s 进程内冷却；冷却期间优先尝试未冷却的备用源。4xx（429 除外）不冷却，但是否切源仍由候选顺序决定。所有候选均冷却时快速失败，避免放大故障。
3. `resolvePublicGame` 使用 provider 已持有的并发安全角色目录，不再每次 `newCharacterResolver`。
4. `dmg` 的只读 `data.json` / `calc.js` / 武器 / 圣遗物 JSON、以及列表渲染读取的 `meta-*/character/.../data.json`、`alias.js` 和 `face-q.webp` 存在性检查进入有界进程内缓存；插件 `Stop()` 同时清空 profile 与 dmg 缓存。
5. `detail` / `list` / `refresh` 各输出一条 INFO 计时日志，字段为 `game`、`mode`、`source`、`raw_cache_hit`、`img_cache_hit`、`fetch_ms`、`calc_ms`、`render_ms`、`send_ms`、`card_bytes`、`card_fmt`、`total_ms`（可附 `ok`）。日志禁止 UID 原文、玩家名、账号敏感信息、Token 和本地绝对路径。

## Phase 0 测量（2026-12-03）

使用 `miao-alias-glass-20261202-202716/requests.json` 的 12 份真实/合成请求，在真实 Chrome + go-render 下渲染。

| 卡型 | 基线 2x PNG | DSF 1.5 + 预缩放 PNG | 2x 合成 JPEG q90 | Chromium 基线 |
| --- | ---: | ---: | ---: | ---: |
| GS 详情（浅色立绘） | 2,431,991 B | 1,579,577 B | 372,384 B | 0.48 s |
| GS 伤害 | 2,558,486 B | 1,644,515 B | 357,208 B | 0.47 s |
| GS 圣遗物 | 2,670,035 B | 1,734,526 B | 382,704 B | 0.48 s |
| SR 详情 | 3,473,218 B | 2,216,010 B | 471,195 B | 0.64 s |
| SR 圣遗物 | 3,494,697 B | 2,225,162 B | 445,667 B | 0.70 s |
| GS 列表 | 1,109,182 B | 743,344 B | 189,744 B | 0.22 s |
| SR 20 角色列表 | 1,709,191 B | 1,129,045 B | 314,413 B | 0.35 s |
| UID 列表 | 983,296 B | 655,588 B | 163,643 B | 0.21 s |

HTML 侧，GS 浅色详情原始 HTML 2,833,301 B（内嵌 base64 2,817,632 B）；立绘最长边超过 1400 px，预缩放后 HTML 1,340,592 B。SR 的 WebP 立绘本身已比同尺寸 PNG 小，重编码不采用，保持原始素材。结论是 DSF 1.5 仍无法把典型卡压到 1 MiB 以下，采用 2x 渲染 + 深靛底 JPEG q90；实测详情/圣遗物 372–471 KB，列表 164–314 KB，达到发送预算且保留 2x 文字清晰度。

原始数据、PNG/JPEG 图片、渲染日志与逐素材尺寸均在 `verification-logs/miao-profile-perf-20261203/`。

## 后果

- 同 UID 跨角色、跨模式、刷新后连续查询和重复详情/列表/UID 查询不再重复拉外网或进入 Chromium；热详情可以在 10 分钟内直接复用最终图片。
- 发送体积从 2.4–3.5 MB 降到约 0.16–0.47 MB，保留 2x 像素，代价是透明圆角外衬被合成到深靛底，浅色聊天背景下会看到深色卡片矩形。
- 缓存键只含公共面板身份或内容摘要，不含账号/群/用户；绑定变化会通过 UID 视图摘要自然失效。
- 原始 JSON 缓存包含上游玩家数据，仍放在插件自己的 KV 命名空间，TTL 与派生缓存一致，不跨插件共享。

## 备选方案与被否原因

- **只缓存派生 map**：跨角色/跨模式仍要二次外网，刷新后连续查询无法共享 raw。
- **把 raw 放进程内 map**：重启后失效，不能兑现跨重启的 10 分钟缓存；SQLite KV 已有命名空间和 TTL。
- **继续透明 PNG 只做缩放**：DSF 1.5 仍 1.58–2.23 MB，发送仍是主要瓶颈。
- **直接请求 JPEG 且 `OmitBackground:false`**：会把透明外衬变成纯黑且依赖 go-render 改协议；插件侧合成保持 `/v1/render` 契约不变。
- **为 JPEG 改 `ImageFormat` 或新增渲染字段**：当前 `RenderImage` 解码固定 PNG，改协议会牵连所有插件，收益与风险不匹配。
