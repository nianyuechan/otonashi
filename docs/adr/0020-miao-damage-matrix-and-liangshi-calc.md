# ADR 0020：miao 伤害词条矩阵、文本伤害行与 liangshi-calc 只读兼容

- 状态：已采纳（2026-12-03）
- 相关代码：`Otonashi/plugins/miao/profile/`、`docs/README-Otonashi.md`
- 相关契约：ADR 0004、0010、0016、0019、0021（后续扩展见 ADR 0021：补充原神 `calc_basic.js` 依赖的可选链/空值合并/`node:fs`/`node:path`/只读内存覆盖）

## 背景

`miao.profile` 在 `mode == "dmg"` 时已经由 `dmg.go` 计算出三组结果，但视图层只消费了 `ret`：

1. `dmgCfg` 含默认推荐项 `userIdx`、标题、基准伤害与词条配置 `attr`；
2. `dmgRet` 是 N×N 词条收益矩阵，包含 `dmg` / `avg` / `val` / `type`；
3. `ret` 中部分行是 `type == "text"` 的固定文本（例如循环流畅度），没有 `avg`。

现有模板把每一行都硬套「暴击 / 期望」双标签，也没有矩阵区域和默认高亮，导致 `#伤害` 的信息量明显低于原版；高度模型按每行 46 px 估算，新增区域后若不重新建模会被裁切。

同时，部分角色在外部 `liangshi-calc` 中有更完整的 `calc_complete.js` / `calc_basic.js` 规则。该目录只允许作为本机只读资源挂载，不能把源码、JS 或注释复制进仓库，也不能启动外部 `node`。因此需要定义一条可关闭、可回落的纯 Go 兼容路径。

## 决定

### 1. 阶段一：伤害视图契约

1. `nativeProfileView` 增加 `dmgCfg`、`dmgRet`、`enemyLv`、`dmgMsg` 字段；`parseNativeProfileView` 从 `data["dmgCalc"]` 解码，字段缺失时保持零值，不报错，确保 `mode == "profile"` / `"artis"` 的既有数据仍可渲染。
2. `nativeDamageView` 增加 `Type` 字段。`type == "text"` 的行只显示标题与原始文本/固定值，不再渲染「暴击 / 期望」双标签；普通行继续显示 `dmg` / `avg`。
3. 默认高亮：`dmgCfg.userIdx` 是 `ret` 的 0-based 下标（`dmg.go` 在 `detailMap` 追加前写入 `userIdx = len(detailMap)`，首个详情为 0；真实 `胡桃` 的 55 对应第 56 行，与 `dmgCfg.title` / `basicRet` 一致）。用户显式输入 `#角色伤害N` 时仍以 `N`（1-based）为准；未显式输入（`IndexIsInput == false` 且未选定自定义 `DamageIndex`）时，高亮 `dmgCfg.userIdx`。`userIdx < 0` 或越界时不强加高亮。实现必须用数值存在性判断 `userIdx`，`0` 是合法下标，不得被 JS truthiness 吞掉；`defDmgIdx = 0` 同样保留，只有 `nil` / `false` / `""` 才回落 `-1`。既有 golden 中因旧逻辑记录 `userIdx=-1` 的零下标用例，由 `live_test.go` 的显式 `goldenZeroUserIdxSlugs` 矩阵覆盖，其余字段仍严格对比。
4. 词条矩阵：仅在 `mode == "dmg"` 且 `dmgRet` 非空时渲染。表头取 `dmgCfg.attr` 的 `title` / `text`（或 `value` 格式化值），矩阵对角线显示 `-`，正向增益与负向减益用不同色阶，同时显示百分比 `val` 与增减值 `dmg` / `avg`。`mode == "profile"` 不渲染矩阵，保持原布局。
5. `nativeProfileCardHeight` 必须显式计入矩阵标题、表头、N 行矩阵、文本行与边界留白；新增区域后以真实 Chromium 的 `scrollHeight == clientHeight` 和截图目视复核，不允许用固定行高猜测。
6. 详情卡模板版本递增，避免旧成品图缓存复用旧布局。

### 2. 阶段二：liangshi-calc 启用边界

1. 新增显式开关：环境变量 `OTONASHI_MIAO_LIANGSHI_CALC=1`（同时预留 `Options.LiangshiCalc` 字段供测试/嵌入方注入）。Go 二进制默认关闭，关闭时行为与现有 `miao-plugin/resources/meta-<game>/character/<name>/calc.js` 完全一致，既有 GS/SR golden 不受影响。本机 `scripts/start-otonashi.ps1` 在检测到 `resourceRoot/plugins/liangshi-calc/package.json` 且调用方未显式设置该变量时自动注入 `1`（显式 `0`/`false` 优先），只改变启动会话环境，不改变源码默认语义。
2. 开关只作用于 `mode == "dmg"`（`#伤害`）。`mode == "profile"`（`#面板`）继续使用轻量 `calc.js`，避免为面板渲染引入大量模块求值与图卡体积增长；`artis` 不变。
3. 规则解析顺序：`resourceRoot/plugins/liangshi-calc/damage/liangshi-<game>/<name>/calc_complete.js` → 同目录 `calc_basic.js` → 原生 `meta-<game>/character/<name>/calc.js`。文件不存在、解析失败、求值失败或超出只读沙箱时静默回落到下一候选，并输出脱敏的 `calc_source` / `calc_fallback` 计时字段。
4. 不读取 `liangshi-calc/components/LSstart.js` 的完整配置分支，也不写 `config/config.yaml`；只读取用户配置中的 `namemodel`、`rankingOnemodel`、`rankingTwomodel`、`rankingThreemodel`、`energymodel` 等只读展示/计算键。`LSconfig` 的写配置 API 在纯 Go 侧为安全 no-op 或返回只读快照。
5. 角色目录必须由 `resourceRoot` 规范化后拼接，任何 `..`、绝对路径、符号链接逃逸出 `plugins/liangshi-calc` 的读取一律拒绝；写文件一律拒绝。

### 3. 受限模块加载器与 jsmini 扩展

1. 模块加载器只服务 `mode == "dmg"` 的 liangshi 规则：支持相对路径 `import`、`package.json` 的 `imports` 别名（至少 `#liangshi`），以及宿主注入的虚拟 `#liangshi`（`Format`、`LSconfig`）。
2. `#liangshi` 的 `Format.percent` 由 Go 实现；`LSconfig.getConfig` 返回从只读 YAML 解析出的对象。`node:*`、网络、子进程、写文件模块直接拒绝。
3. `resources/FantasticalBlessings.js` 依赖 `new Date()`，超出当前 `jsmini` 语法；加载器对该模块返回虚拟导出 `CurrentImaginarium()` → 空数组，使 `ImaginariumBuff` 不激活，其余 `CalcBuff` 模块正常求值。该 shim 只影响幻想真境剧诗祝福，不影响常规伤害公式。
4. `jsmini` 增加 `JSON.parse` / `JSON.stringify`、`Object.keys` / `values` / `entries`、`Array.isArray` 及对应边缘用例。静态扫描本阶段实际加载的 `calc_complete.js` / `calc_basic.js` / `CalcBuff/*` 未发现 `?.` / `??`，因此不扩大可选链与空值合并语法；遇到时解析器给出带位置的明确错误并回落原生规则，避免静默算错。
5. 模块缓存只缓存不可变 `*jsmini.Program`（按规范化绝对路径），不缓存求值后的 `*jsmini.Module`。每次 `#伤害` 在独立 `Env` 中重新 `Run`，模块顶层变量（如 `a1Dmg`）不跨请求共享。循环依赖在加载阶段检测并报错回落；同一路径的并发读取由 `singleflight` 或等价互斥合并。
6. `dmgScriptCache` 同样改为缓存 `*jsmini.Program`；`loadCharacter` / `runScript` 每次返回新的 `Module`。所有缓存进入插件 `Stop()` 清理链。

### 4. buff 展平与紧凑伤害排版

1. `collectBuffs` 递归展平嵌套数组（如 `[characterBuffGs, enemyBuffGs, ImaginariumBuff, MasteryGs]`）与数组内的字符串/对象；遇到非数组、非对象值跳过并记录一次脱敏诊断，不让单个异常 buff 中断整张卡。
2. `mode == "dmg"` 的伤害行采用紧凑双栏/表格式行高，不再沿用 46 px 的详情卡行高；文本行单独高度。`mode == "profile"` 保持既有行高。按真实 Chromium 实测固定为：普通紧凑行 33 px（15 px 行高 + 6 px 上下 padding + 2 px border，CSS `min-height:32px` 只是下限）、文本行 28 px、行间隙 3 px；5 行矩阵 273 px（20 px 上下 padding + 34 px 标题 + 8 px 间距 + 38 px 表头 + 5×34 px 行 + 3 px border）。说明区在 `mode == "dmg"` 按 108 个半角单位估算换行（`profile` 仍为 106），胡桃 12 行=216 px、流萤 20 行=360 px，均与 Chromium `getBoundingClientRect()` 一致。
3. `nativeProfileCardHeight` 按实际行数、矩阵行数、文本行数和区块间距计算；真实 Chromium 渲染后校验 `scrollHeight == clientHeight`，并目视检查无重叠、无底部截断。
4. 图卡交付：`profile` / `artis` / 列表 / UID 继续 512 KiB 上限与 q90→q86；`mode == "dmg"` 上限为 2 MiB，优先 q90，超过则 q88/q86。实测 `胡桃` 59 行 + 5×5 矩阵在 1400×6870 PNG（7,574,131 B）下，q90 JPEG 为 1,458,901 B，低于 2 MiB，无需降质；继续压到 q86 以下会明显发糊，因此把 dmg 上限定为 2 MiB。若 q86 仍超过 2 MiB，保留 q86 并发送，`card_bytes` 计时字段会如实记录；不再继续降质。该分支只改变发送编码，不改变 Chromium 像素密度和布局。

## 验证

- 合成 fixture 覆盖：默认 `userIdx` 高亮、显式 `damageIndex` 覆盖、矩阵正负色阶/对角线、`type == "text"` 行、高度计算不截断、liangshi 开关关闭时 golden 不变。
- `go test -race ./plugins/miao/profile/...`，包含 `jsmini` 新内建、模块解析、并发隔离、`dmg` 嵌套 buff 与矩阵、`native_card_view`、`native_cards`。
- 真实 Chromium：GS `胡桃`（优先 `calc_complete`，59 行左右）、至少 1 名普通 GS、SR `流萤`，记录 `calc_ms` / `render_ms` / `card_bytes` / 像素尺寸，截图放仓外 `verification-logs` 并目视复核。
- 全仓 `scripts/Verify-All.ps1 -Level Full` 通过；不 push、不 amend、不重启生产服务、不向 QQ 发消息，除用户另有明确指示。

## 后果

- 默认路径完全不变；只有显式开启 `OTONASHI_MIAO_LIANGSHI_CALC=1` 且存在对应规则时，`#伤害` 才使用更完整的纯 Go 计算。
- 外部资源仍只读挂载，不进入仓库；加载失败时用户仍能看到原生 `calc.js` 的结果，不会因外部目录缺失而不可用。
- 矩阵和紧凑排版会增加 `#伤害` 的 HTML 高度，但高度模型与真实渲染门禁会阻止裁切；`#面板` 不承担这部分开销。
- `jsmini` 仍是受限解释器，不追求完整 ECMAScript；新增语法必须有实际文件依赖和测试证据，避免把外部脚本的任意特性带进主程序。
