# ADR 0015：卡片插画使用独立尺寸预算，不复用 emoji 校验上限

- 状态：已采纳（2026-11-30，插画供给修复）
- 相关代码：`Otonashi/plugins/logier/illustration.go`
- 相关测试：`Otonashi/plugins/logier/illustration_internal_test.go`、`Otonashi/plugins/logier/illustration_live_render_test.go`
- 相关文档：`docs/logier-illustration-2026-11-17.md`（第 5 节关于插画沿用 emoji 4096 / 8 Mi 像素的表述由本 ADR 取代；历史原文保留）
- 取代关系：仅取代插画校验的尺寸预算；ADR 0004 / 0010 的 SDK、渲染契约与 emoji 校验语义不变

## 背景

`plugins/logier` 的卡片插画与表情图库共用 `emojiImageValidateBytes`，因此插画继承了两个属于 emoji 输出边界的上限：

- 单边 `4096`；
- 单图像素 `8 << 20`（8,388,608）。

真实图源 `https://t.mwm.moe/mp` 仍可用，通常两跳 302 后到 `https://t.alcy.cc/pic/mp/*.webp`。2026-11-30 对 `/mp` 连抓 20 个样本，全部为 `302 → 302 → 200` 的 WebP，且全部可被 Go `x/image/webp` 完整解码；其中 2 个样本分别为 `2633×4096 = 10,784,768` 像素（body 237,868 B）与 `2896×4096 = 11,862,016` 像素（body 638,026 B）。它们都未超过 1 MiB body 上限，也能完整解码，但会被 emoji 的 8 Mi 像素上限拒绝，日志表现为 `card illustration source failed ... reason="invalid image"`，随后进入 30 秒退避。若本地图库为空，卡片只剩主题渐变与手账边框，用户看到的现象就是“背景图又没了”。

这不是裁切、URL 失效或 WebP 解码器问题，而是**插画错误地复用了 emoji 的尺寸预算**。同时，旧日志把“尺寸超预算”和“body 不是图像/解码失败”都压成同一个 `invalid image`，无法从日志区分下一次故障。

## 决定

### 1. 插画独立尺寸预算

`illustrationValidate` 不再调用 `emojiImageValidateBytes` 做插画校验，而是在 `illustration.go` 内使用插画专属预算：

| 维度 | emoji（不变） | 插画（本 ADR） |
| --- | ---: | ---: |
| 单边上限 | 4096 | 8192 |
| 像素上限 | 8,388,608 | 16,000,000 |
| 内联字节上限 | `sdk.MaxRenderImageBytes`（8 MiB） | 仍是 `illustrationMaxInlineBytes`（1 MiB） |
| 解码 | 全量解码 | 仍是全量解码 |
| GIF | 结构检查 + 64 帧上限 | 仍是结构检查 + 64 帧上限 |

- 保留全量 `image.Decode`，不能只信 `DecodeConfig` 头。
- 保留 GIF 块结构遍历、帧数上限、逐帧边长与累计像素检查；GIF 的累计像素也使用 16,000,000。
- `emojihub.go` 的 `emojiImageMaxSide = 4096`、`emojiImageMaxPixels = 8 << 20`、`emojiImageValidateBytes` 及其所有调用点一字不动。emoji 继续拒绝 12M 像素图。
- 插画的内联字节上限、下载 1 MiB 响应体上限、4 秒下载超时、2 跳重定向限制与地址策略均不变。

### 2. 失败原因拆分

`illustration.go` 增加独立的尺寸预算哨兵错误（例如 `errIllustrationDimensions`），`illustrationErrorReason` 映射为：

| 条件 | reason |
| --- | --- |
| 单边或像素超过插画预算 | `dimensions over budget` |
| body 不是图像、头不可读、全量解码失败、GIF 结构损坏 | `invalid image` |
| 响应/文件字节超过内联预算 | `too large`（保持原语义） |

日志继续只记录 `host` 与 `reason`，绝不输出完整 URL、路径、查询串、token 或图片内容。`logFailure` 的 host 提取逻辑不改。

### 3. 本地兜底图库的定位

`data/illustrations` 仍是部署者维护的本机素材目录，默认路径 `./data/illustrations`，已被 `.gitignore` 忽略。它用于远程源偶发失败时的真实图片兜底：

- 单路径最多 16 张、16 MiB；单图仍受 1 MiB 内联预算约束；
- 素材不进入公开仓库，不新增内置图、自绘 SVG 或内置插画池；
- 本次验证只在该忽略目录放 6–8 张从 `/mp`/`/pc` 取得的真实图片，逐张验证可解码且通过插画预算；不修改 `.gitignore`，不提交素材。

## 后果

- 12M 像素、单边不超过 8192 的真实 WebP/PNG/JPEG 可以进入插画链路；>16M 像素或单边 >8192 仍被拒绝。
- emoji 的 4096/8Mi 安全边界完全不变；共享 SDK、go-render、其他插件与海报排版不受影响。
- 真实图源的大图不再因为 emoji 预算被误判为“坏图”，减少 30 秒退避与空图库兜底的概率。
- 日志能区分“图太大”和“body 坏了”，下一次故障可直接定因。
- 本地兜底图库仍依赖部署者准备素材；公开仓库不携带图片，因此默认离线部署在远程失败且本地为空时仍会回落到主题渐变。这是既有产品边界，不是本次修复的回归。

## 备选方案与被否原因

- **直接把 emoji 上限改成 8192 / 16M**：会放宽所有 emoji 输出边界，破坏既有 emoji 安全契约，且用户明确要求 emoji 校验语义一字不动。
- **先缩小再校验**：无法在不信任头部的情况下安全分配解码内存，也改变了“原图字节必须可解码”的校验语义。
- **只依赖远程源，不做本地兜底**：真实图源偶发大图/网络失败时仍会出现空背景；本地真实图库是低成本的可用性兜底。
- **恢复自绘 SVG/内置图**：2026-11-25 工单 #011 已明确删除，不作为兜底。
- **把 4096 / 8Mi 继续写死为插画契约**：与真实图源的实际尺寸分布冲突，会把可解码的大图误判为坏图，正是本次故障根因。
