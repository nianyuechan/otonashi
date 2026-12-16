# miao.profile 全链路性能治理（2026-12-03）

## 1. 范围与结论

本批次只治理 `Otonashi/plugins/miao/profile/` 的读路径与发送路径，不改变角色属性、伤害、圣遗物评分、UID 绑定、账号/群隔离和 `/v1/render` 契约。

结论：

- 同一 UID 的 `profile` / `dmg` / `artis`、跨角色查询共享一份上游原始 JSON；同 key 的并发请求只允许一个 leader 访问外网。
- `#更新面板` 成功转换后推进世代并在新世代写入 raw，紧随其后的详情查询不再二次访问外网。
- 重复详情、列表、UID 查询命中最终发送字节缓存，不读上游、不计算、不进入 Chromium。
- 详情/列表/UID 的发送字节由 2x 透明 PNG（典型 2.4–3.5 MB）转为深靛底 JPEG q90（典型 0.16–0.47 MB），保留 2x 排版与文字清晰度。
- 公网单源预算 9 s，主源失败在固定 allowlist 内切备用源并冷却 45 s；显式 Source 不漂移。
- `dmg` 的 JSON/`calc.js` 与 profile 的 meta/alias/face 存在性检查走有界本地缓存，`Stop()` 全部清空。

## 2. 读路径设计

### 2.1 原始 JSON 缓存与世代

- 键：`profile-raw:v1:<generation>:<game>:<uid>`。
- 载荷：紧凑二进制头 `MPR1`，保存 source、game、raw；单份 raw ≤8 MiB；TTL 与派生缓存一致。
- provider 能力：`publicProvider` 实现可选 `rawProfileProvider`；`FetchProfileRaw` 返回实际命中的 source/game/raw，转换仍由同一 provider 的 `RenderProfileRaw` 完成。
- singleflight：按上面的键在进程内合并；leader 使用 `context.WithoutCancel` + `profileLoadTimeout`，调用方取消不拖垮等待者。等待者复用 leader 的编码结果，不重复转换。
- 派生缓存：`profile:v1:<generation>:<sha256(identity)>`，identity 含 game/uid/name/mode/damageIndex；raw 命中后本地转换并写入派生缓存。派生缓存 `Set` 失败返回错误，不静默吞掉。
- 失败不缓存：provider 失败、空响应、无法转换的 raw 不写 raw/派生缓存；raw 命中但角色未展示时返回真实错误或既有友好提示，不回退旧世代。

### 2.2 `#更新面板` 的顺序

1. 拉取并转换列表成功；
2. `invalidateProfileCache` 用 `SetNX`/`CompareAndSwap` 推进 `profile-gen:v1:<game>:<uid>`；
3. 在新世代写 raw（best-effort，raw 写失败不失败用户刷新）；
4. 在同一个新世代渲染 `#更新面板` 图片；
5. 再按既有 CAS 语义累计 `profile-list:v1:<game>:<uid>`。

因此刷新后的 `#角色面板` / `#伤害` / `#圣遗物` 可以直接从新 raw 派生；旧世代的派生缓存和旧 PNG 键都不会被命中。

### 2.3 最终图片缓存

使用 `pluginkit.CardPNGCache`，预算 24 条 / 48 MiB / 10 分钟；详情/列表/UID 共用，`Stop()` 清空。

| 卡型 | 键内容 |
| --- | --- |
| 详情 | `profileCardVersion`、generation、game、uid、name、mode、damageIndex；不含账号/群/用户，不含 heroURI |
| 列表 | `profileCardVersion`、generation、game、uid、serviceName、updated、实际角色字段（ID/Face/Name/Abbr/Star/Level/Cons/IsNew/顺序）、heroURI |
| UID | `profileCardVersion`、两组绑定、Main 序号、每个条目的 UID/Name/Level/Face/Current、heroURI |

列表和 UID 的看板娘按 `(accountID, groupID)` 在 30 分钟固定槽位内钉住；缓存命中仍写 `StoreCardOrigin`，`#查看原图` 不因跳过 Chromium 而丢失。详情卡保持原有“无共享看板娘背景”的行为。

## 3. 发送编码与素材

### 3.1 发送前处理

- 渲染仍是 700 px 宽、DPR 2、透明圆角 PNG、`document_stable` + `#ready`。
- 详情/列表/UID 在发送前把透明像素合成到 `#101828`，JPEG q90；超过 512 KiB 时按 2 的步长降到 q86；只有 JPEG 字节小于原 PNG 时才替换。`#面板帮助` 继续发送透明 PNG。
- 发送使用 `sdk.ImageJPEG` 或 `sdk.ImagePNG`，超过 `sdk.MaxRenderImageBytes` 时仍按 ADR 0016 走文本降级。

### 3.2 素材预处理

- `native_assets.go` 对最长边超过 1400 px 的 PNG/WebP 先 `DecodeConfig` 判尺寸，再按 Catmull-Rom 等比缩放到 1400；PNG 重编码保留 alpha。
- 仅当重编码字节小于原文件时采用；否则保留原始 WebP/PNG；解码失败、超像素预算保留原文件，不阻断卡片。
- 结果进入原有 64 项 / 24 MiB / 30 分钟 URI 缓存；`Stop()` 清空。

## 4. 公网容错与本地 IO

- 单源预算 `publicProfileTimeout=9s`，单源响应 ≤8 MiB，候选源固定在 ADR 允许的四个 endpoint。
- GS 按 UID 前缀选择 `mgg`/`enka` 首源，另一家为备用；SR 首源 `homo`、备用 `enkaHSR`。
- 429、5xx、超时和可重试网络错误使该源冷却 45 s；4xx（429 除外）不冷却但仍按候选顺序尝试。所有候选均在冷却时快速失败。
- `resolvePublicGame` 使用 provider 已持有的并发安全角色目录，不再每次 `newCharacterResolver`。
- `publicSourceError.Error()` 只输出 source/status/简短分类，不带含 UID 的 URL；`profile_timing.finish` 以 `cardBytes > 0` 判定 `ok`，避免 provider 失败但回复成功时误报。
- `profile_resource_cache.go` 缓存 meta/alias/face 文件字节与 `os.Stat`；`dmg/resources.go` 缓存 `data.json`、`calc.js`、武器/圣遗物 JSON，单文件/条目有界。`Stop()` 同时清空 profile 与 dmg 缓存。

## 5. 实测数据

### 5.1 Phase 0：发送格式

使用 12 份真实/合成请求，在真实 Chrome + go-render 下渲染，2x PNG 与合成 JPEG q90 对照：

| 卡型 | 2x PNG | JPEG q90 |
| --- | ---: | ---: |
| GS 详情（浅色） | 2,431,874 B | 371,918 B |
| GS 详情（深色） | 2,726,389 B | 381,327 B |
| GS 伤害 | 2,558,486 B | 357,208 B |
| GS 圣遗物 | 2,668,640 B | 382,283 B |
| SR 详情 | 3,473,218 B | 471,195 B |
| SR 圣遗物 | 3,494,697 B | 445,667 B |
| GS 列表 | 1,109,182 B | 189,744 B |
| SR 20 角色列表 | 1,709,191 B | 314,413 B |
| UID 列表 | 983,296 B | 163,643 B |

所有 12 张 JPEG 均 ≤512 KiB，因此本批样本实际都停在 q90。`#面板帮助` 仍为透明 PNG。

### 5.2 代码内行为验证

| 行为 | 测试 |
| --- | --- |
| 同一 UID 的 `profile`/`dmg`/另一角色只拉 raw 一次、转换三次 | `profile_raw_test.go` |
| `#更新面板` 推进世代写 raw，随后查询 0 外网 | `profile_raw_test.go` |
| provider 失败不写 raw/派生缓存 | `profile_raw_test.go` |
| 同一详情卡第二次查询只渲染 1 次 | `plugin_test.go` |
| 重复列表查询 0 次 Chromium、仍发图 | `profile_list_test.go` |
| 重复 UID 查询 0 次 Chromium、仍发图 | `uidlist_test.go`（env-gated） |
| 503 主源切备用源并冷却；显式 Source 不漂移 | `public_provider_test.go` |
| 计时字段脱敏、`ok` 语义 | `profile_timing_test.go` |
| 1800×1200 PNG 缩放到 1400 宽 | `native_card_view_test.go` |
| JSON/calc.js 缓存复用与清理 | `dmg/resources_cache_test.go` |
| Stop 清空成品图与资源缓存 | `profile_resource_cache_test.go` |
| 详情/列表/UID 键随世代、isNew、排序、绑定、Main、hero 变化 | `profile_card_cache_test.go` |

## 6. 验证记录

- `go test ./plugins/miao/profile/... -count=1`：通过（日志 `verification-logs/miao-profile-perf-20261203/profile-test-final2.log`）。
- `go test -race ./plugins/miao/profile/... -count=1`：通过（`profile-race-final.log`；profile 9.507s、dmg 2.330s、jsmini 2.519s）。
- `go vet ./plugins/miao/profile/...`：通过。
- `go vet ./...`：通过（`vet-all-final.log`）。
- 插件 import 边界：通过（`import-boundary-final.log`）。
- `go test -race ./pkg/plugin/pluginkit ./internal/app`：通过（`pluginkit-app-race-final.log`）。
- 真实 Chrome 渲染 54 张非 miao 卡：`PASS cards=54`（`card-render/manifest.json`）。
- miao 12 张后改请求导出与真实 Chrome 渲染：`after-render/`、`after-jpeg-q90/`、`requests-post.json`；代表卡目视检查了 GS 详情、GS 圣遗物、GS/SR 列表、UID 列表和帮助卡，圆角外衬、立绘清晰度、对比度和页脚无回归。
- env-gated UID 列表证据测试：`TestUIDListReplyUsesImageCard` 与 `TestUIDListRenderDataMatchesBaseline`，在 `MIAO_LIVE_EVIDENCE=...\miao-live-20261201`、真实 TRSS 资源根下通过。
- 重编隔离实例：go-render `/healthz` 返回 200，`/readyz` 返回 `ready=true`、`workers=1`；Otonashi `/healthz` 返回 200（`onebot_connected:false`），`/status` 返回 200（22 个插件运行）；服务日志无 ERROR，唯一 WARN 是 `memes` 远端生成器探测失败（与本批 miao 改动无关），未连接真实 OneBot，也未发送任何 QQ 消息。日志：`otonashi-service.err.log`、`go-render-service.err.log`。

## 7. 已知限制

- `verification-logs/miao-alias-glass-20261202-202716` 只有 `requests.json`，没有 `render-data/` 与 `raw/`，不能作为 `MIAO_LIVE_EVIDENCE`；本批 miao 12 张导出改用了 `miao-live-20261201`。
- 未向真实 QQ 群发送测试消息；发送体积与格式由本地渲染、JPEG 合成和单测证明。
- 透明圆角外衬在浅色聊天背景下会呈现深靛矩形，这是 JPEG 方案的已知视觉代价，已在 ADR 0019 记录。
- 本报告只覆盖 `miao.profile`；未迁移的 `rank-dmg` / `rank-mark` / 换配装 / mys 登录等仍按 ADR 0016 退让。

## 8. 变更文件

代码：

- `Otonashi/plugins/miao/profile/plugin.go`
- `Otonashi/plugins/miao/profile/profile_cache.go`
- `Otonashi/plugins/miao/profile/profile_card_cache.go`
- `Otonashi/plugins/miao/profile/profile_timing.go`
- `Otonashi/plugins/miao/profile/profile_resource_cache.go`
- `Otonashi/plugins/miao/profile/public_provider.go`
- `Otonashi/plugins/miao/profile/profile_list.go`
- `Otonashi/plugins/miao/profile/uidlist.go`
- `Otonashi/plugins/miao/profile/native_assets.go`
- `Otonashi/plugins/miao/profile/native_gs.go`
- `Otonashi/plugins/miao/profile/native_gs_meta.go`
- `Otonashi/plugins/miao/profile/native_sr.go`
- `Otonashi/plugins/miao/profile/dmg/resources.go`

测试：

- `profile_raw_test.go`
- `profile_timing_test.go`
- `profile_resource_cache_test.go`
- `profile_card_cache_test.go`
- `profile_list_test.go`
- `uidlist_test.go`
- `plugin_test.go`
- `public_provider_test.go`
- `native_card_view_test.go`
- `dmg/resources_cache_test.go`

文档：

- `docs/adr/0019-miao-profile-raw-and-card-delivery.md`
- `docs/adr/0016-miao-plugin-compatibility-rendering.md`
- `docs/README-Otonashi.md`
- `docs/miao-profile-performance-2026-12-03.md`

工具：

- `scripts/Test-Go.ps1`（gofmt 全仓调用分批，避免 Windows 32K 命令行上限阻断 Full 门禁）
