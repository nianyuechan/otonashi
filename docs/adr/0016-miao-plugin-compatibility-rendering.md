# ADR 0016：miao-plugin 行为兼容与原生界面渲染

- 状态：已采纳（2026-12-01，首个纵向切片；2026-12-02 修订界面契约；2026-12-03 修订发送编码与缓存，见 ADR 0019）
- 相关代码：`Otonashi/plugins/miao/profile/`、`go-render/internal/renderer/`
- 相关契约：ADR 0004、0006、0010、0015、0017

## 背景

将本机 `miao-plugin@2.3.3` 重构为音无 Go 插件时，首个纵向切片曾要求同一输入、同一配置、同一素材下回复行为和卡片输出与原 TRSS 一致，并用原 art-template DOM 与零像素差验证渲染链。

2026-12-02 用户明确确认摆脱 TRSS-Yunzai 旧皮。数据、指令和计算仍须保持原版行为；`profile-detail`、`profile-list`、`uid-list`、新增 `artis` 评分卡与 `#面板帮助` 则正式升级为音无原生界面，不再以原 art-template DOM 或截图像素一致为验收目标。

## 决定

### 1. 保持不变的数据与指令契约

1. 公开 API（MiniGG/Enka、Mihomo/EnkaHSR）只访问原版固定 endpoint，保留原 UA、默认源选择和 9 秒单源请求预算；单源响应限制为 8 MiB。UID、游戏和来源在选择前校验，不允许请求 URL 由用户文本拼接成任意地址。首选源遇到 429/5xx/超时可在固定候选内切到备用源并进入短时冷却；显式配置的来源不漂移（ADR 0019）。
2. Enka/MiniGG、Mihomo/EnkaHSR 的 schema 转换、面板数值、`artisDetail` 圣遗物评分和 `dmg/` 伤害计算继续在 Go 内完成，不调用 Node 或原 JS，既有黄金测试不得因界面改版削弱或删除。
3. UID 绑定、SetNX/CAS 并发、跨群共享缓存与 `#更新面板` 的 per-`<game>:<uid>` 世代失效机制保持不变。`profile`、`dmg`、`artis` 以 `Mode` 分别缓存，共用同一世代。
   - **（2026-12-15 补充：多 UID 删除保序与损坏记录保护）** 删除 UID 列表中的非当前项时按 UID 值重新定位原选中项的新下标，当前实际使用的 UID 不因删除前置项而漂移（例如 `[A, B*, C]` 删除 `A` 后仍选中 `B`）；删除的正是当前选中项时 `Main` 归零落到剩余第一项，空列表归一化为 `0`。
   - `#uid<n>` 与 `#删除uid<n>` 先由当前快照校验 1-based 序号并锁定目标 UID 值，再在 `mutateBinding` 的每次 CAS 重试回调内按 UID 值重新查找其最新下标（`indexOf`）：并发删除其它项或重排不会让陈旧下标误切换/误删顺位替补的其它 UID；若目标 UID 在并发期间已从列表消失，返回哨兵错误 `errBindingTargetChanged` 且不写盘，处理器回复 `该 UID 绑定已变更，请先发送 #uid 查看最新列表。`。
   - **损坏绑定记录不静默覆盖**：`parseProfileBinding(raw) (profileBinding, error)` 仅在存储键不存在（`sdk.ErrKeyNotFound`）时视作空初始状态；键存在但内容为空白、JSON `null`、非法 JSON、非预期形状、含不合法 UID 项或非合法数字裸 UID 的任意文本均返回固定脱敏哨兵 `errCorruptBinding`（文案不含 UID 原文或原始 JSON 片段）。`mutateBinding` 读到损坏记录立即中止，绝不执行 `SetNX` / `CompareAndSwap` 覆盖原字节；读路径如实传播受控错误并友好降级，兼容旧版裸数字 UID 绑定值。
4. 已迁移指令保留原解析、错误回复、排序和数值格式化；未迁移的 `swap`、`rank-dmg`、`rank-mark` 继续 `sdk.Next` 退让，不能吞命令。所有规则入口继续执行 `ClaimsHigherPriority` 仲裁。
5. 角色查找统一使用只读、并发安全的懒加载目录，合并 `data.json` 的 id / 标准名 / `abbr` 与 `alias.js` 的逗号分隔别名；查询经过去空白和小写归一化，标准名优先于别名。指定游戏时按上游 `Meta.matchGame` 先查目标游戏再回退另一款，未指定时按 `gs`、`sr`；处理器将匹配到的标准名和实际游戏写回请求与缓存键。未知名称的闲聊式匹配静默 `sdk.Next`，直接调用公开 Provider 仍返回 `unknown character`；已知角色的公开源拉取失败或未上橱窗时回复简短提示。
6. 真实 UID、原始响应、renderData 和比较图仅进入内部 `verification-logs`；公共测试使用脱敏合成 fixture。

### 2. 音无原生界面契约

- `profile-detail`（`profile`/`dmg`）、`profile-list`、`uid-list`、`artis` 和 `#面板帮助` 使用强类型 Go 视图模型与 `html/template`（经 `sdk.HTMLTemplate`），不依赖 art-template、旧布局模板或旧字体。
- 卡片采用音无通透玻璃海报语言，宽度 700、透明圆角外衬、`OmitBackground: true`、`DeviceScaleFactor: 2`、`WaitDocumentStable` + `#ready`、PNG 输出。高度由实际内容行数、网格行数和固定区块高度推导。渲染请求与 Chromium 输出保持该契约；详情/列表/UID 在发送前可把透明像素合成到深靛底并转 JPEG，以控制 OneBot 上传体积，`#面板帮助` 仍发透明 PNG（ADR 0019）。
- 页脚统一为 `OTONASHI · 音无`，不再出现 `Created By TRSS-Yunzai ... & Miao-Plugin ...`。`#面板帮助` 与 `#音无帮助`、插件子菜单保持同一视觉体系，并提供返回主菜单提示。
- `profile-detail` 与 `artis` 以本地角色立绘铺底；`profile-list`、`uid-list` 和 `#面板帮助` 可注入账号/群可见的共享看板娘插画，无图或测试环境保留深夜雾靛渐层。插画与立绘上的渐变遮罩、玻璃底层和文字阴影必须保证浅色高光与深色背景上的文字均可读；非立绘卡片玻璃遮罩保持轻量，使用说明与页脚之间保留 14px 间距。
- `profile` 同时展示圣遗物简评与核心伤害摘要；`dmg` 展示完整 `dmgCalc` 并高亮当前 `DamageIndex`；`artis` 展示总分、评级、套装及 GS 5 件 / SR 6 件装备的主副词条和单件评分。
- 渲染失败、超时或图片超过 `sdk.MaxRenderImageBytes` 时，降级为含真实 UID、角色、核心属性/评分/伤害等关键数值的可读纯文本，不允许只回复“图片暂时不可用”。

### 3. 本地资源与请求预算

- 原生卡片只内联本卡所需的角色立绘、头像、武器和装备图标，使用 `data:image/webp;base64,...` 或 `data:image/png;base64,...`；HTML 不引用 `http(s)`、`file:`、相对路径子资源或远程字体。
- 本地图片读取限制在 `resourceRoot/plugins/miao-plugin/resources` 内，规范化后拒绝 `..`、越界和非 `.webp`/`.png` 文件。读取器具有单文件尺寸/字节预算、单卡 HTML 预算和有界进程内缓存，插件 `Stop()` 清空缓存。
- 单份 HTML 必须远低于 go-render 默认 4 MiB 请求上限，单张渲染 PNG 必须低于 8 MiB；不再依赖 32 MiB body-limit 或 file:// 回落来规避旧字体和整页素材膨胀。详情/列表/UID 的发送字节目标为 ≤512 KiB（JPEG q90，超过时降至 q86），但仅在 JPEG 小于原 PNG 时替换（ADR 0019）。
- ADR 0017 的 `file://` 基础能力和既有 `/v1/render` 字段保持不变，但上述五张原生卡默认走轻量内联 HTML，不再写 TRSS 临时文档。
- 普通 `/v1/render` 已有的 `capture_selector`、`image_format`、`image_quality` 契约不变：空 `capture_selector` 为 viewport 截图，非空时按首个匹配元素截图；显式 JPEG 未填质量时使用 90，HTTP `Content-Type` 与主程序解码均按实际格式处理。既有插件不传这些字段时行为不变。

### 4. 启动、测试与验收

- `Start()` 继续校验 `meta-gs` / `meta-sr` 角色元数据，但不得因缺少 `temp/html`、`common/layout/elem.html`、`profile-detail.html`、`profile-list.html` 或旧 `uid-list.html` 而失败或退回旧文本。
- 原生界面以模板结构、零外链、XSS 转义、文本降级、精确高度模型和真实 Chromium DOM 几何为自动门禁；不再断言旧 art-template DOM 或与原 TRSS 截图零像素一致。
- 真机验收覆盖 GS/SR 列表、详情、伤害、圣遗物、UID 和帮助卡，至少包含浅色高光立绘、深色立绘、长名字与 20 角色列表。逐图检查透明圆角、文字对比度、词条对齐、溢出、页脚和体积；DOM 必须满足 `scrollHeight <= viewportHeight + 1`、`footer.Bottom <= viewportHeight + 0.5`、零水平溢出与零文字裁切/重叠。

## 后果

- 数据黄金测试继续证明计算兼容，界面则通过原生模板和真实浏览器几何独立演进，问题定位维度保持清晰。
- 原生卡请求体由旧版的几十 MB 降到只含必要素材的轻量内联文档，从默认路径消除 413 风险。
- `file://` 渲染仍可供其他明确需要的受信静态文档使用，不撤回既有安全边界；miao 原生卡不再依赖 TRSS 资源目录中的旧 HTML。
- 本次修订只覆盖已列出的界面，不代表 miao-plugin 其余未迁移模块或命令已经完成。

## 备选方案与被否原因

- **继续维护 art-template 旧皮**：与用户明确选择相悖，并持续承担旧模板执行、巨大内联请求和 413 回落复杂度。
- **把全部素材嵌入二进制或一次发送**：增加二进制、内存和浏览器解析压力，违反资源预算。
- **只改 CSS 而保留 `map[string]any` 模板输入**：缺失键和缓存 JSON 数字类型容易形成运行时异常，强类型视图模型是原生界面的必要边界。
