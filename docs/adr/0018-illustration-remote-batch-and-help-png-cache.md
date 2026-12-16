# ADR 0018：插画远端批次缓存与帮助卡成品 PNG 缓存

- 状态：已采纳（2026-12-03，帮助卡冷启动延迟治理）
- 相关代码：`Otonashi/plugins/logier/illustration.go`、`Otonashi/pkg/plugin/pluginkit/card_png_cache.go`、`Otonashi/plugins/miao/profile/help_card.go`、`Otonashi/plugins/miao/profile/help_hero.go`、`Otonashi/plugins/rconsole/help_card.go`、`Otonashi/plugins/rconsole/help_hero.go`
- 相关测试：`Otonashi/plugins/logier/illustration_internal_test.go`、`Otonashi/plugins/logier/origin_e2e_test.go`、`Otonashi/plugins/miao/profile/help_card_test.go`、`Otonashi/plugins/rconsole/plugin_test.go`、`Otonashi/pkg/plugin/pluginkit/card_png_cache_test.go`
- 相关文档：`docs/logier-illustration-2026-11-17.md` §11
- 取代关系：不取代 ADR 0015 的尺寸/字节预算，也不改变 ADR 0004 / 0010 的 SDK 与渲染契约；只改变“何时下载”与“何时重新渲染”

## 背景

2026-12-02 的现网日志显示，开启 `remote_illustration_enabled` 后，`#帮助`、`#R帮助`、`#面板帮助` 多次卡在 10–11.5 秒。`logier` 的 `RemoteFirst` 策略在每次冷缓存或补池时同步请求 `t.mwm.moe`，单次超时 4 秒，多次重试叠加就超过了帮助卡的整卡预算。即使本地 `data/illustrations/*.webp` 有可用图片，请求路径仍先等远端。

同一时段，`#音无帮助` 已经有“30 分钟固定槽位底图 + 成品 PNG 内存缓存”，而 `#面板帮助` 与 `#R帮助` 仍然每次重新取背景并完整走 Chromium。两者在同一个进程里，用户感知却是“有的帮助快、有的帮助慢”。

## 决定

### 1. 远端优先模式改为“本地批缓存优先，远端后台换批”

`Illustration()` 在 `remote_illustration_enabled` + `illustration_urls` 模式下：

1. 合并手工图库（`illustration_dir`）与本策略已校验落盘的远端批次，按用户避重随机直接返回；
2. 仅在合并池与内存验证缓存都为空时，才做一次受调用方 `ctx` 约束的同步兜底拉取；
3. 批次刷新永远在请求路径之外执行，卡片不等待网络。

同步下载仍使用既有的 SSRF 地址校验、1 MiB 响应体、4 秒超时、2 跳重定向、8192 边 / 16M 像素与插画重编码边界。ADR 0015 的预算不变。

### 2. 批次目录按策略分区，禁止跨账号串用

批次位于 `<localDir>/.remote-batch/<policy-key>/`：

- `<policy-key>` = SHA-256(有效远程 `sources` 列表 + 每项是否来自 `illustration_urls` + `allow_private_hosts`)，取前 32 个十六进制字符；
- 目录是隐藏子目录，`loadIllustrationPath` 的通用递归扫描显式跳过 `.` 开头的子目录；批次只由匹配当前设置的 `localPool` 合并；
- 绝不在批次刷新、清理或切换时修改/删除 `data/illustrations/` 的手工图片。

因此“允许内网源”的账号取得的字节只落在自己的 bucket，公网账号的目录键不同，通用图库扫描也不会把隐藏 bucket 带进别的账号。

### 3. 隔日换批、原子切换、失败保留旧批

| 维度 | 值 |
| --- | --- |
| 默认刷新间隔 | 48 小时（`remote_batch_interval` 可覆盖） |
| 间隔保护 | 最短 1 小时，最长 30 天；非法值回落 48 小时 |
| 失败重试 | 15 分钟；期间旧批次继续服务 |
| 单批目标 | 10 张；多固定源时不超过源数；上限 12 张 |
| 单桶磁盘上限 | 24 MiB |
| 单张预算 | 与内联插画一致（≤1 MiB，宽度 ≤700，JPEG 重编码） |

刷新流程：隐藏 staging 目录下载 → 逐张过 SSRF/字节/像素/解码校验 → 归一化为 JPEG → 至少 1 张写盘成功 → 目录重命名 → `state.json` 临时文件 + 原子重命名发布 → 删除旧批次。任何一步失败都删除 staging，旧 `state.json` 与其文件保持不变。

`state.json` 是唯一指针，保存版本、policy、更新时间、批次目录名与文件列表；读取时校验 policy、批次名与文件名不含路径分隔符，防止目录穿越。进程重启后从 manifest 的 `updated` 继续判断 48 小时窗口，不需要额外定时器。

### 4. 生命周期

批次刷新是单飞后台任务，挂在 `illustrationProvider` 的 `bgCtx` 与 `bgWork` 上：

- `Close()` 先取消 `bgCtx`，再等待 `refillExit` 与 `bgWork`，最后关闭 `closeDone`；
- `bgWork.Add` 与 `Close` 的 `closed` 发布共用 `refillMu`，避免 `WaitGroup.Add` 与 `Wait` 竞态；
- 下载请求继承 `bgCtx`，取消后立即结束；不产生游离 goroutine；
- 插件注册失败等 `NewWith` 错误路径也在关闭 renderer/store 之前先停止共享插画 provider，避免初始化失败留下批次协程。

这满足 `AGENTS.md §3.2`：`app.go` 的 `illustrationStop` 阶段可以安全排空。

### 5. 帮助卡成品 PNG 缓存

新增 `pluginkit.CardPNGCache`（稳定 API，内存有界）：

- 键 = `CardPNGKey(cardType, version, heroURI)`，其中 `heroURI` 只以 SHA-256 摘要进入键；
- 每个帮助入口使用自己的 `cardType` 与模板版本常量；模板改版必须递增版本；
- 默认 4 条 / 16 MiB / 30 分钟，命中返回副本，`Stop()` 调用 `Clear()`。

`#面板帮助` 与 `#R帮助` 增加 30 分钟固定槽位底图（按 account+group 单飞），同一槽位内底图 URI 稳定，因此重复菜单命中直接返回 PNG。命中路径仍执行 `StoreCardOrigin`，`#查看原图` 不因跳过 Chromium 而失效。

## 后果

- 2026-12-15 补记：`logier/help` 新增的动态聚合作用域 `#游艺帮助`/`#工具帮助` 与全扩展挂载态 `#音无帮助`（11 行 `1027 px`）沿用同一 700 px 海报模板、HTML 内容哈希缓存键与 1500 px 分页阈值，不新增缓存层；`helpScopeGames`/`helpScopeTools` 仅在组内存在活跃扩展时进入主目录。
- 有本地图库或已落盘批次时，帮助卡不再等待 `t.mwm.moe`；批次刷新在后台完成，48 小时后下一批生效。
- 没有本地目录且没有内存验证图时，首次仍可能付一次 4 秒兜底下载；这是“全新安装仍要出图”的显式取舍。
- 远端全失败时旧批次继续服务，手工图库不受影响；不会出现空图或无限增长的磁盘。
- 帮助卡在槽位内只渲染一次；命中缓存仍保留原图回执。
- 进程内存新增：批次 24 MiB 上限 + 每个帮助入口 16 MiB 上限；均为有界 LRU，`Stop()` 释放。

## 备选方案与被否原因

- **每次请求仍先同步拉远端，只缩短超时**：4 秒超时仍会叠加到卡片预算，且无法保证成功；不能消除 10 秒级尾延迟。
- **把批次放进程临时目录**：部署重启后丢失，且脱离 `<localDir>` 的所有权边界；不满足“受控子目录”的要求。
- **全局一个批次目录**：不同 `allow_private_hosts` 与不同源列表会串用字节，重演 2026-11-18 的跨策略审计红线。
- **直接缓存整张卡片 PNG 而不钉底图**：底图每次随机时缓存键变化，命中率接近零；必须先钉槽位。
- **在内存缓存 PNG 但不保留原图回执**：`#查看原图` 会从命中缓存的卡片上消失，违背既有产品契约。
- **为帮助卡单独再写一套 LRU**：两个插件会重复实现淘汰与副本语义；共享 `pluginkit.CardPNGCache` 更小且可测试。
