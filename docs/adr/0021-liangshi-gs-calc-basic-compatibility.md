# ADR 0021：liangshi-calc 原神 calc_basic 与全角色只读兼容扩展

- 状态：已采纳（2026-12-04）
- 相关代码：`Otonashi/plugins/miao/profile/jsmini/`、`Otonashi/plugins/miao/profile/dmg/`、`docs/adr/0020-miao-damage-matrix-and-liangshi-calc.md`、`docs/README-Otonashi.md`
- 相关契约：ADR 0004、0016、0020

## 背景

ADR 0020 落地后，启用 `OTONASHI_MIAO_LIANGSHI_CALC=1` 已可运行 26 个自带 `calc_complete.js` 且仅导入 `#liangshi` 与 `CalcBuff` 的原神角色，以及不依赖 `node:fs` 的星铁规则。但扫描外部 `plugins/liangshi-calc/damage/liangshi-gs/` 全量目录（共 116 个一级目录：105 个常规角色目录、`旅行者` 及其 6 个元素子目录与根规则、7 个旅行者中文别名目录，以及 `data`/`weapon`/`artifact`；其中 26 个目录带 `calc_complete.js`，另有 119 份 `calc_basic.js`）发现其余角色会回落到原生 `calc.js`，原因集中在这几处实际依赖：

1. 95 份 `calc_basic.js` 用相对路径 `../../../../../plugins/liangshi-calc/components/LSconfig.js` 或 `components/index.js` 导入配置而非 `#liangshi` 别名，落入磁盘上的 `LSconfig.js`（又依赖 `node:fs` 和 `yaml`）；5 处导入 `components/jsRecord.js`（写盘记录组队数据）。
2. 大多数 `calc_basic.js` 依赖 `../index.js`（`damage/liangshi-gs/index.js`），该入口导出 `TalentName.js`、`CalcData.js`、`defDmgKey.js`、`defParams.js`、`TeamJson.js` 及全体角色的 `TeamBuff.js`（共约 130 个模块）。这些文件实际使用了：
   - 只读 `node:fs` / `node:path`（读取 `plugins/miao-plugin/resources/meta-gs/character/*/data.json` 与 `plugins/liangshi-calc/` 下的 JSON 配置，缺失 `calc.json`/`ranking.json` 时从 `config/system/*_system.json` 复制并紧接着回读，缺失可选 `TeamData.json` 时依赖 `try/catch` 回落）；
   - `jsmini` 尚未支持的最小语法与内建 API：函数声明语句 `function Name(...)`、可选链 `?.`（含 `?.[...]` 与链式短路）、空值合并 `??`、`try { ... } catch [(err)] { ... } [finally { ... }]`、`for (const k in obj)`、`switch`/`case`/`default`、`typeof`、数组与对象字面量展开（`[...arr]` / `{...obj}`）、线性时间 RE2 正则字面量（如 `/队友武器/g`）与 `String.prototype.replace`、`Object.assign`、数组命名属性（如 `index.js` 在 `TeamBuff` 数组上挂载 `TeamBuff.TeamBuff_*`）、`Array.prototype.{some,every,sort}`、`Math.random`、`console`、`process.cwd()` 与 `Format.number`。
3. `dmg` 在词条收益矩阵重算与 `detailFactory` 上下文中未继续透传 `ds.artis`，导致 `EnergyCycle` 在矩阵阶段读取 `artis['追忆之注连']` 报错。
4. 现有 `dmgScriptCacheMaxItems = 32` 与 `dmgResourceCacheMaxItems = 64` 远小于 `damage/liangshi-gs/index.js` 的 ~130 个模块规模，且每次路径边界检查重复调用 `filepath.EvalSymlinks` 与解析 `package.json`，造成单次加载超过 1 秒。

## 决定

### 1. 受限 jsmini 扩展（严格服务实扫依赖，保持依赖零新增与 RE2 线性时间边界）

1. 语句与声明：
   - 支持顶层与块级函数声明 `function name(...) { ... }`（在当前作用域/模块顶层预绑定以兼容先调用后声明与 `export { Name }`）。
   - 支持 `try { ... } catch [(err)] { ... } [finally { ... }]`：仅捕获非控制流运行时错误（`return`/`break`/`continue` 信号不被 `catch` 吞掉，且为缺失文件错误附加 `.code = "ENOENT"`）；无 `eval`/`async`/任意宿主异常逃逸。
   - 支持 `for (decl/ident in expr)` 按对象插入序键名或数组下标（含数组附加命名属性键）迭代；支持 `switch (expr) { case ...: ... default: ... }`（`break` 仅跳出 `switch`，外层循环的 `continue`/`return` 正常穿透）。
2. 表达式与字面量：
   - 支持可选链 `?.`（属性访问、计算下标 `?.[...]` 与可选调用 `?.(...)`），遵循括号截断的可选链短路语义；支持空值合并 `??`（仅 `null`/`undefined` 触发右操作数，保留 `0`/`false`/`""`）。
   - 支持 `typeof` 一元运算符，以及数组/对象字面量中的 `...spread` 展开与计算属性名 `{[expr]: val}`。
   - 支持纯 Go RE2（`regexp` 包）正文字面量 `/pattern/flags`（仅支持单字符标志 `g`/`i`/`m`/`s`，拒绝非 RE2 回溯语法或未知标志，保证线性时间匹配），配合 `lexAll` 的上下文消歧与 `String.prototype.replace(substrOrRegExp, replacement)`。
   - 修复数组索引边界与命名属性语义：用规范非负整数索引判定区分数组元素与命名属性（`Array` 可选附带 `props *Object`，`NaN`/`-1`/字符串键不会越界 panic 或误写下标 `0`，稠密索引设 `1<<20` 上界）。
3. 内建与导入修复：
   - 新增 `Object.assign`、`Array.prototype.{some,every,sort}`、`Math.random`、`console.{log,info,warn,error,debug}`（安全 no-op）与默认 `process.cwd()`；
   - 修复 `import Def from '...'` 对 ES 模块显式 `"default"` 导出的解包（存在 `"default"` 键时取其值，否则回落整个模块对象以兼容宿主虚拟空间对象）。

### 2. 受限 liangshiLoader 沙箱、只读内存写覆盖与 dmg 上下文修复

1. 虚拟化相对 `components/` 导入与全局 `Format`：`resolve` 在通过 `safePath` 规范化并确认未逃逸出 `plugins/liangshi-calc` 后，将 `<base>/components/index.js`、`<base>/components/LSconfig.js` 与 `<base>/components/jsRecord.js` 拦截为与 `#liangshi` 同源的只读虚拟导出与 `recordData` 安全 no-op，不执行磁盘上的 `yaml` 或写盘代码。为 `#liangshi` 与沙箱全局 `Format` 补充 `Format.number(num, fix = 3)`。
2. 受限 `node:path` 与只读 `node:fs`（配合单次求值内存写覆盖与路径缓存）：
   - 允许加载 `node:path`（`join` / `resolve` / `dirname` / `basename`）与 `node:fs`（`existsSync` / `readFileSync` / `writeFileSync`），并注入绑定到 `resourceRoot` 相对视图的 `process.cwd()`（`"."`）。
   - 所有文件操作路径经 `Abs` + `Rel` + `EvalSymlinks` 校验，**严格限定在 `resourceRoot/plugins/liangshi-calc/` 与 `resourceRoot/plugins/miao-plugin/` 两个只读子树内**；任何 `..`、跨盘符或符号链接逃逸，以及指向 `config.local.yaml`、`data/*.sqlite` 等仓内/外部文件的路径一律拒绝。单个 `liangshiLoader` 预计算 `resolvedBase`/`resolvedMiaoBase`/`componentsDir` 与 `package.json` 映射，并按父目录记忆化 `os.Lstat` 路径解析（遇到符号链接或 8.3 短名时仍回退完整 `EvalSymlinks`），消除百余模块的重复系统调用开销。
   - **严禁落盘修改外部资源**：`fs.writeFileSync` 仅允许以 `plugins/liangshi-calc/` 内路径为键写入单次 `liangshiLoader` 实例的内存映射（总容量上限 `2 MiB`，随单次计算结束自动释放），后续同次求值内的 `existsSync` / `readFileSync` 优先读取该内存覆盖层，再回落只读 `readResourceFile`。
3. 角色目录回落、`artis` 透传与缓存预算：
   - `loadLiangshiCharacter` 在 `meta-<game>` 解析出的名称（含 `旅行者/<elem>`）下优先尝试 `calc_complete.js`，其次 `calc_basic.js`；若计算或加载失败，按 ADR 0020 保持静默回落原生 `calc.js`。
   - `dmg.go` 词条收益矩阵重算循环与 `resources.go` 的 `detailFactory` 均显式设置 `artis`，保持与普通明细计算一致。
   - 将 `dmgScriptCacheMaxItems` 与 `dmgResourceCacheMaxItems` 从 `32`/`64` 提升至 `512`（保留原有 `24 MiB` 字节上限与 `Stop()` / `ClearResourceCache()` 全量回收），避免 `damage/liangshi-gs/index.js` 的百余模块在并发或连续请求下反复淘汰重解析。

## 验证

- `jsmini` 单测覆盖新增全部语法（可选链短路与括号边界、`??` 对 `0`/`false`/`""` 保留、`try/catch/finally` 与控制流穿透、`for..in`、`switch` 嵌套循环、`typeof`、`[...arr]`/`{...obj}`、数组命名属性与下标保护、`some`/`every`/`sort`、`Math.random`、RE2 正则与 `String.replace`、`Object.assign`、`function` 声明提升与 `export default` 导入）。
- `dmg` 合成 fixture 单测覆盖相对 `components/LSconfig.js` / `jsRecord.js`、`Format.number`、缺失 `calc.json` 内存写覆盖、缺失可选 `TeamData.json` 回落、`node:fs` 越界拒绝且外部目录零落盘写入、`dmgScriptCache` 并发无竞态。
- 真实资源实测：`MIAO_LIVE_RESOURCE_ROOT` 下 `TestLiveLiangshiAllGSCharactersLoadWithoutFallback` 遍历 `damage/liangshi-gs/` 全部 112 项（105 个常规角色 + 6 个元素旅行者共 111 个规范实算目标无回落加载并通过全量 `dmg.Calculate` 矩阵计算，另有 `旅行者/null` 回落校验；旅行者中文别名目录 `风主`/`岩主` 等在 `meta-gs` 统一映射为 `旅行者/<elem>`）；结合 `MIAO_LIVE_EVIDENCE` 验证 `胡桃`/`流萤` 与典型 `calc_basic.js` 实证样本（`甘雨`/`雷电将军`/`夜兰`/`纳西妲`）计算完整且 `mode == "profile"` 不变，并通过 `go test -race` 与 `Verify-All.ps1 -Level Full`。

## 后果

- 开启 `OTONASHI_MIAO_LIANGSHI_CALC=1` 后，`#伤害` 可覆盖原神全部 `calc_complete.js` 与 `calc_basic.js` 角色；关闭开关时及 `mode == "profile"` / `"artis"` 的既有契约完全不变。
- 所有新增语法均有真实 `liangshi-gs` 脚本依赖与对应单测；正则表达式限定 Go RE2 线性子集且 `fs.writeFileSync` 不碰磁盘，安全边界与 ADR 0020 / `AGENTS.md` §7 一致。
