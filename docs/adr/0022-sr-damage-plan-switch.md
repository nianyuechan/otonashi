# ADR 0022：星铁 `#伤害` 多方案交互（原生卡片方案切换条与文本兜底）

- 状态：已采纳（2026-12-04）
- 相关代码：`Otonashi/plugins/miao/profile/`（`native_card_view.go`、`native_cards.go`、`profile_card_cache.go`）、`go-render/internal/renderer/browser_miao_geometry_test.go`
- 相关契约：ADR 0004、0010、0016、0019、0020、0021

## 背景

`docs/README-Otonashi.md` 把「星铁 `dmgCfg` 的多方案交互渲染」列为未迁移差异。逐文件对照本机 `miao-plugin@2.3.3`（只读参考，未拷贝）后确认：

1. 上游 `models/ProfileDmg.js` 的 `calcData` 只返回**一个** `dmgCfg`（当前方案），`resources/character/profile-detail.html` 也是单方案渲染（词条矩阵 + Buff 列表 + 页脚提示「使用 `#<角色>伤害+序号` 切换」）。上游不存在「多方案 `dmgCfg`」数据结构。
2. 上游所谓「交互」由两部分组成：命令 `#<角色>伤害N`（星铁前缀为 `*`）切换方案，以及回复末尾追加的 OneBot 按钮段 `Button(e).profile()`。
3. Otonashi 现状：`#伤害` 已支持显式序号与 `dmgCfg.userIdx` 默认高亮、渲染全部伤害行、词条矩阵与 Buff 列表；但完全没有按钮段能力（`sdk.Sender` 只有 forward / poke 可选扩展），卡片里也没有「当前方案 + 如何切换」的显式入口，文本兜底同样缺少这部分。

因此本 ADR 把「多方案交互」定义为**多方案的可发现与切换闭环**：卡片内方案切换条 + 文本兜底 + 正确的游戏前缀提示；按钮段继续记为未迁移项。

## 决定

### 1. 数据：视图层派生，不改 `dmg` 包

1. 方案列表完全由视图层从 `dmgCalc.ret` 与激活下标派生：`nativeDamagePlanView{Index, Title, Text, Active}`。不新增 `dmg` 包字段、不改 60 例 GS/SR golden、不新增 KV 键。
2. 激活下标规则不变：显式 `DamageIndex`（`#角色伤害N`）优先，否则 `dmgCfg.userIdx`；`< 0` 或越界时不高亮。
3. 方案条最多渲染前 `8` 个序号胶囊，其余用 `+N` 溢出计数表示；完整方案标题仍在伤害列表中。

### 2. 渲染：单行方案切换条

1. 仅当 `mode == "dmg"` 且方案数 `> 1` 时，在伤害列表与词条矩阵之间渲染**单行**「方案切换」条：标签 + 序号胶囊（当前方案 `active`、文本行 `text`、溢出 `more`）+ 当前方案标题（省略号截断）+ 切换命令提示。
2. 切换命令提示按游戏给前缀：星铁 `*<角色>伤害N`，原神 `#<角色>伤害N`，与上游 `Button` 前缀一致。
3. 单行、`flex-wrap: nowrap`、可变部分 `min-width: 0` + `text-overflow: ellipsis`，保证零横向溢出；所有文案仍由 `html/template` 转义。

### 3. 高度与几何

1. `nativeProfileCardHeight` 在上述条件下增加固定常量 `nativeDamagePlanSwitchHeight`（含上边距），取值以真实 Chromium 实测为准，不允许估算。
2. `native_glass_capture_test.go` 增加 `sr-damage` 用例（12 → 13），go-render `TestMiaoNativeGlassGeometry` 同步计数，并把 `.plan-switch` 纳入重叠检测选择器；继续断言 `scrollHeight <= viewport + 1`、零横向溢出、零文字裁切/重叠与页脚间距。

### 4. 缓存隔离、仲裁与降级

1. 方案条是模板派生内容：不写 `profile-raw` / `profile` KV，不新增键空间；成品卡键已含模板版本、世代、game、uid、name、mode、damageIndex、liangshi，模板变化必须递增 `profileCardVersion`（`3` → `4`）。
2. 规则入口继续先看 `sdk.CommandArbiter.ClaimsHigherPriority`，只解析事件纯文本；`#伤害` / `*伤害` 序号越界沿用 `dmg.Calculate` 的既有错误文案。
3. 渲染不可用/失败/超限时，文本兜底追加「【方案切换】当前 #N 标题；发送 `<前缀><角色>伤害N` 切换」，不丢真实数值。

## 验证

- 离线单测：方案派生（激活优先级、文本行、8 个上限与溢出计数）、SR/GS 前缀、模板结构（`plan-switch` / `plan-chip active`）、高度模型增量、文本兜底与 XSS 转义。
- 真实 Chromium：capture 导出 13 张卡，几何测试全绿；实测常量写入代码并在注释标注来源。
- `go test -race ./plugins/miao/profile/...` 与 `scripts/Verify-All.ps1 -Level Full -Parallelism 1`。

## 后果

- 多方案在卡片与文本两侧都可发现、可切换，且切换命令前缀与上游一致。
- 上游按钮段（`Button` 行）仍是未迁移项：需要协议端支持证据与可选发送扩展，且本轮禁止向 QQ 发消息，另立 ADR 处理。
- 不改 `dmg` 包与 golden、不新增 KV；仅模板、视图派生字段与高度常量变化，旧成品图缓存因模板版本递增自然失效。

## 备选方案与被否原因

- **新增 OneBot 按钮发送扩展**：`sdk.Sender` 不得直接加方法，需要协议端证据与离线不可验证的发送路径；另立 ADR。
- **在 `dmg` 包输出多方案字段**：改动 golden 对比面且收益为零，视图层已可派生。
- **多行完整方案标题列表**：高度随方案数变化、几何回归成本高，并与既有伤害列表重复。
