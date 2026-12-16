# ADR 0023：`miao.profile` 模拟换配装（`换` / `变` / `改`）兼容切片

- 状态：已采纳（2026-12-04）
- 相关代码：`Otonashi/plugins/miao/profile/`（`command.go`、`plugin.go`、`native_gs.go`、`native_sr.go`、新增 `change*.go`）
- 相关契约：ADR 0004、0010、0016、0019、0020、0021、0022

## 背景

`docs/README-Otonashi.md` 把「换配装 / 换面板（`换` / `变` / `改` 分支）」列为未迁移差异。上游 `apps/profile/ProfileChange.js` 的 `matchMsg` 先解析「目标角色 + 可选模式 + UID + 变更串」，再由 `getProfile` 基于目标 UID 的原始面板构造一个 `Avatar`，覆盖等级、命座、天赋、武器、圣遗物套装/单件后重新 `calcAttr`，最后走同一套 `ProfileDetail` 渲染。原版的核心语义是「模拟面板」，不是写回游戏数据。

Otonashi 现状：`parseProfileCommand` 已把换配装标记为 `swap`，但 `handleProfile` 不接受该模式，规则主动退让；`native_*` 转换器也没有变更层。因此需要在不污染真实面板缓存的前提下，补一个可验证的同角色换配装切片。

## 决定

### 1. 交互语法

入口仍由 `miao.profile.detail` 规则承接，支持 `#` 与 `*` 前缀、可选 `星铁` / `原神`、可选 9–10 位 UID。语法：

```text
#<角色>[详细|详情|面板|面版|圣遗物|遗器|伤害N]<换|变|改><指令>[<换|变|改><指令>...]
*<角色>... （星铁）
```

`<指令>` 支持：

| 指令 | 示例 | 语义 |
| --- | --- | --- |
| 武器 / 光锥 | `换护摩`、`换90级护摩`、`换护摩精2`、`换叠影3星海巡航` | 按名称或别名替换；可带等级与精炼/叠影 |
| 圣遗物 / 遗器套装 | `换魔女`、`换绝缘套`、`换快枪手` | 按套装名或别名替换当前全部部位，保留主词条/副词条/等级/星级 |
| 命座 / 星魂 | `换2命`、`换满命`、`换二魂` | 0–6，`满` = 6 |
| 天赋 / 技能 / 行迹 | `换天赋10 10 10`（GS）、`换行迹8 8 8 8`（SR） | GS 顺序 `a/e/q`；SR 顺序 `a/e/t/q` |
| 角色等级 | `换90级`、`换等级80` | 1–100（GS）/ 1–80（SR），按等级重算突破 |
| 满行迹 | `换满行迹` | 仅 SR，点亮全部行迹树节点 |

多条指令可连续追加，例如 `#胡桃换护摩换魔女换2命`。`变`、`改` 与 `换` 等价；解析后统一归一化。

**明确不迁移**（命中时返回文本说明，不查上游、不写缓存）：

- 跨角色 / 跨 UID 取装备（`换胡桃的圣遗物`、`换123456789的武器`）；
- 单部位替换（`换攻击沙`、`换火伤杯`、`换量子球`）；
- 换角色本体（`换雷电将军`）；
- 多套装 `2+2` / `4+2` 组合、默认武器（仅写「武器」）；
- 改名、换面板背景、任何写回游戏数据的操作。

### 2. 数据流

1. `parseProfileChangeCommand` 只解析事件纯文本，产出目标角色、UID、模式与 `ProfileChange`；不改 `parseProfileCommand` 的普通面板语义。
2. `Request` 增加只读 `Change *ProfileChange`。普通面板不设置该字段，缓存键与既有行为完全不变。
3. 公开 provider 仍按 `profile` / `dmg` / `artis` 拉取目标 UID 的原始 JSON；`native` 转换器在解析出目标角色的 typed profile 后、计算属性/伤害前应用变更：
   - GS：重算等级/突破、命座、天赋，替换武器，按位置替换套装名与图片，再 `nativeGSCalculateAttrs`；
   - SR：重算等级/突破、星魂、天赋/行迹，替换光锥，按 1–6 位置替换遗器套装，重建套装计数后 `calcAttr`。
4. 变更后的 `data.dataSource` 固定为 `面板变换`；顶层 `changeProfile` 写入人类可读摘要。原生卡片继续复用现有模板，不新增布局节点。
5. 卡片消息与文本兜底都带「模拟换配装」摘要，明确这是非游戏实际数据。

### 3. 缓存隔离

1. 成品卡使用独立前缀 `miao.profile.change`，键包含：`profileCardVersion`、世代、game、uid、name、mode、damageIndex、liangshi 与 `ProfileChange` 的 SHA-256。常规卡继续使用 `miao.profile.detail`，两者不可能互相命中。
2. 换配装请求**不写入** `profile:v1`（普通派生 JSON 缓存），避免把模拟数据当成真实面板。
3. `profile-raw` 只允许保存目标 UID 的**原始**上游响应；模拟结果只在内存中派生，绝不写回 raw。读取 raw 缓存可复用，但 raw 键不包含任何变更字段。
4. 同一变更串的重复查询命中独立成品卡缓存；不同变更串、普通面板、伤害面板互不覆盖。

### 4. 仲裁与降级

1. 入口继续先检查 `sdk.CommandArbiter.ClaimsHigherPriority`；更高优先级命令直接 `sdk.Next`，不解析、不查 provider。
2. 未知角色、插件未启动或无 provider 时沿用普通面板的 `sdk.Next` / 启动错误语义。
3. 语法命中但属于未迁移子项、名称无法解析、武器类型不匹配、数值越界时，返回明确中文文本并 `sdk.Stop`，不把变更串当角色名查询。
4. 渲染不可用、渲染失败或图片超限时，文本兜底包含「【模拟换配装】摘要」和原有面板文本，不丢数值。

### 5. 卡片与几何

本轮不修改 `native_card_view.go` / `native_cards.go` 的 DOM、CSS 或高度模型；仅在既有 `dataSource` 文本槽显示更短的「面板变换」。因此不新增 Chrome 几何断言，继续复用既有 `native_glass_capture_test.go` 与 `go-render` 几何门禁。若后续把变更摘要做成卡片内新行，必须按 ADR 0019/0020 的高度与几何流程补真实 Chromium 回归。

## 验证

- 解析：`#` / `*`、`星铁` / `原神`、UID 前置/后置、`详细|面板|圣遗物|遗器|伤害N`、`换|变|改`、多指令、全角/半角空格、非法/未迁移子项。
- GS：武器替换后的 `atkBase`/武器名、套装替换后的 `Set`/`setCounts`、等级/突破、命座、天赋对 `attr` 与 `dmgCalc` 的影响；文本兜底含「模拟换配装」。
- SR：光锥替换、遗器套装替换后的 `setOrder`/`setCounts`、等级/突破、星魂、天赋、满行迹对 `attr` 与 `dmgCalc` 的影响。
- 缓存：普通卡键与换配装卡键不同；不同变更串不同；换配装不写 `profile:v1`；原始 raw 键不含变更字段；并发下键稳定。
- 仲裁：`ClaimsHigherPriority=true` 时 `sdk.Next` 且 provider 零调用；未迁移子项只发文本。
- `go test -race ./plugins/miao/profile/...` 与 `scripts/Verify-All.ps1 -Level Full -Parallelism 1`。

## 后果

- 用户可以在不修改游戏数据的情况下查看换武器/套装/命座/天赋/等级后的模拟面板与伤害。
- 跨角色/跨 UID 取装备仍是未迁移项；它需要额外的 provider 读取与来源选择，另立切片，不在本轮伪装成已兼容。
- 因为复用原生模板，只有数据与缓存键变化；常规 `profile-raw`、`profile:v1` 与 `miao.profile.detail` 卡缓存保持原语义。
