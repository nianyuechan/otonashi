# ADR 0024：星铁 liangshi-calc calc_basic 全量兼容与开拓者命途映射

- 状态：已采纳（2026-12-04）
- 相关代码：`Otonashi/plugins/miao/profile/dmg/`、`docs/README-Otonashi.md`
- 相关契约：ADR 0016、0020、0021

## 背景

ADR 0021 已完成原神 `liangshi-gs` 的 `calc_basic.js` 全量兼容，但星铁仍只有零散角色样本。扫描外部只读目录
`plugins/liangshi-calc/damage/liangshi-sr/` 得到 65 个角色目录，全部只有 `calc_basic.js`。其中 62 个目录名与
`plugins/miao-plugin/resources/meta-sr/character/` 下角色目录一一同名；3 个开拓者目录使用规则侧名称：

| `liangshi-sr` 目录 | `meta-sr` 规范名 |
| --- | --- |
| `开拓者存护` | `星·存护` / `穹·存护` |
| `开拓者毁灭` | `星·毁灭` / `穹·毁灭` |
| `开拓者同谐` | `星·同谐` / `穹·同谐` |

`characterRuleName` 对星铁返回 `CharacterName`，而 `loadLiangshiCharacter` 原先直接用该名称同时定位规则目录与
`meta-sr` 的 `data.json`。因此开拓者会先找不存在的 `meta-sr/character/开拓者存护/data.json`，随后静默回落原生
`calc.js`；矩阵和伤害列表虽然能显示，却不是 `calc_basic.js` 实算结果。其余 `三月七·巡猎`、`丹恒•饮月`、
`托帕&账账`、`阮•梅` 等名称在两侧一致，不需要别名表。

`meta-sr` 另有 47 个没有对应 `liangshi-sr` 规则的角色（例如 `丹恒•腾荒`、`遐蝶`、`风堇`、`昔涟`、`Archer`），
以及 `星·记忆`/`星·欢愉` 等尚未提供规则的分支。它们不能伪造规则目录，也不应被全量测试误判为“应加载”。

## 决定

1. 保留 `characterRuleName` 的原神旅行者映射；星铁规范名继续使用 `meta-sr` 的 canonical name（`星·`/`穹·`
   前缀均合法）。
2. 新增纯函数 `liangshiRuleName(game, name)`，只在 `game == "sr"` 时把上述 6 个开拓者规范名映射到 3 个规则目录；
   其他名称原样返回。`loadLiangshiCharacter` 用映射后的名称查找 `calc_complete.js`/`calc_basic.js`，仍用原始
   canonical 名称读取 `meta-<game>/character/<name>/data.json`，保证规则目录与角色数据各自正确。
3. 全量星铁测试 `TestLiveLiangshiAllSRCharactersLoadWithoutFallback` 遍历 `liangshi-sr` 全部 65 个规则目录：
   - 断言 `loadLiangshiCharacter` 返回真实规则（`createdBy` 不是原生 `喵喵`）且 `details` 非空；
   - 由 `meta-sr` 的 `data.json` 构造合成 SR `DS`，覆盖属性、行迹树、天赋键和空武器，执行
     `Calculate(Game:"sr", Mode:"dmg", LiangshiCalc:true)`，断言 `ret`、`dmgCfg`、`dmgRet` 均非空；
   - 3 个开拓者目录额外用对应的 `穹·` 名称再执行一次，覆盖 `星·`/`穹·` 双前缀。
4. 证据测试 `TestLiveLiangshiSRCalcBasicRealEvidence` 扫描 `MIAO_LIVE_EVIDENCE/dmg/sr-*.input.json`：
   - 有对应规则的样本全部执行真实 `calc_basic.js` 实算，当前覆盖 9 个角色 × 2 个上游来源（18 个样本）；
   - 无规则的 meta-only 样本只记录跳过，不制造假失败；
   - 每个样本切到 `mode == "profile"` 后分别关闭/开启 `LiangshiCalc`，断言结果完全一致。
5. 不修改路径/写入沙箱、不复制任何上游 JS 到仓库、不改变 `OTONASHI_MIAO_LIANGSHI_CALC` 的 Go 源码默认关闭语义。
   本次未发现新的 `jsmini` 语法或内建 API 缺口，因此不扩大解释器能力。

## 验证

- 65/65 个 `liangshi-sr` 规则目录无回落加载，65 个主目标及 3 个 `穹·` 开拓者别名均完成 `Calculate` 实算。
- 18 个真实星铁证据样本（银狼、希儿、符玄、忘归人、阮•梅、花火、黄泉、流萤、缇宝）通过 `calc_basic.js`
  实算，且 `mode == "profile"` 结果不变。
- `go test -race -count=1 ./plugins/miao/profile/...`、`go-render`/`Otonashi` 相关测试和
  `scripts/Verify-All.ps1 -Level Full -Parallelism 1` 通过。
- 47 个 meta-only 角色因上游没有 `calc_basic.js` 而保留原生 `calc.js` 回落，作为明确排除项记录，不计入
  65 个规范目标。

## 后果

- 开启 `OTONASHI_MIAO_LIANGSHI_CALC=1` 后，星铁 65 个有 `calc_basic.js` 的角色均可走纯 Go 实算；开拓者
  `星·`/`穹·` 两个 canonical 名称都能命中同一命途规则。
- 没有上游规则的新角色仍按 ADR 0020 静默回落，不会因全量测试或映射表缺失而报错。
- 规则目录与 `meta-sr` 数据目录的职责保持分离；后续新增开拓者命途只需扩展 `liangshiRuleName` 与对应测试。
