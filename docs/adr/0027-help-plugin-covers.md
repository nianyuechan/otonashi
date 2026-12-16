# ADR 0027：帮助卡按插件解析封面与精灵图回落

- 状态：已采纳（2026-12-10）
- 相关代码：`Otonashi/plugins/logier/help.go`、`Otonashi/plugins/logier/help_covers.go`、`Otonashi/plugins/logier/assets_style.go`、`Otonashi/plugins/logier/assets/covers/`
- 相关测试：`Otonashi/plugins/logier/help_covers_internal_test.go`、`Otonashi/plugins/logier/help_internal_test.go`、`Otonashi/plugins/logier/help_image_cache_test.go`
- 相关文档：`docs/README-Otonashi.md`、`docs/INDEX.md`
- 取代关系：不取代 ADR 0018 的帮助 PNG 缓存与插画批次策略；只改变帮助条目图标的来源选择

## 背景

`logier.help` 的主菜单和三个目录页原本共用 `assets/help-icon.png`：一张 10×10、每格 32 CSS px 的共享精灵图。直接入口 `rconsole`、`memes.core`、`miao.profile`、`stats`、`webpage`，以及 `logier` 的 13 个目录条目都从这张图取格子。结果是不同插件显示同一灰发角色的不同姿势，格子上还印着 4/2/7/68/14 等索引号，无法表达“这是哪个插件”。

仓库当前只有 6 张帮助相关素材（背景、精灵图、三个 scope 图标与签到插画），没有任何按插件命名的封面。因此本轮必须先交付“可用的封面机制 + 无图时的完整回落”，不能假设素材已经存在。

## 决定

### 1. 三级来源，固定优先级

按 `PluginID` 解析 32 CSS px 的条目封面：

1. **配置覆盖**：`plugins.settings["logier.help"].plugin_covers` 中的 `pluginID -> 本地路径`，优先级最高；阶段 Z 起控制面以 `pluginID=路径` 的 list 形式编辑，解析器同时接受这一形式与旧 YAML map（见 ADR 0025 §5.22）；
2. **构建内嵌**：`Otonashi/plugins/logier/assets/covers/<pluginID>.<png|jpg|jpeg|webp|svg>`，构建时通过 `//go:embed` 读取并转成 `data:` URI；
3. **精灵图回落**：前两级都没有可用封面时，继续使用现有 `help-icon.png` 格子与 `Icon` 索引。

三个 scope 入口（鸢尾花 / 鹿管 / 群管）继续使用各自的 `IconURI`，不参与按插件封面解析。主菜单的 5 个直达入口与目录页的 13 个 `PluginID` 条目都走同一解析器；同一 `deer.core` 的四条目共用一张封面，这是按插件而非按行解析的预期结果。

### 2. V1 只支持内嵌与本地路径，不支持远程 URL

`plugin_covers` 的值可以是相对进程启动目录的路径或绝对路径。`http://`、`https://` 与其它 URL scheme 一律拒绝并回落，不新增 HTTP 客户端、代理、重定向或 SSRF 面。理由：

- 现有 18 个插件没有任何封面素材，远程源不是本轮的必要条件；
- ADR 0006 / 0013 已把网页与渲染出站隔离成独立能力，帮助卡不应为了 32 px 缩略图再开一条网络路径；
- 远程图片还会引入内容类型、截断、重定向、私网地址与逐跳校验的完整审计面，收益远小于把本地路径与内嵌两条路先做稳。

后续若要支持远程封面，必须单独补 ADR，并复用 `docs/plugin-development.md` §9 的策略分区、地址校验、逐跳 `GotConn` 记录与图片解码边界。

### 3. 本地封面有界校验与独立超时

配置覆盖的本地文件：

- 单文件上限 512 KiB；扩展名只接受 `.png` / `.jpg` / `.jpeg` / `.webp`；
- 必须通过 `image.DecodeConfig` 与完整 `image.Decode`，单边不超过 2048 px；
- 读取使用调用方 `context` 派生的 250 ms 预算；超时、缺失、非图片、超限、解码失败都回落，不返回空白格；
- 日志只写 `pluginID` 与固定原因，不写完整路径、查询串或图片内容；同一路径失败在缓存窗口内不重复告警。

内嵌文件在构建期校验，损坏或超限的文件直接跳过，不影响其它条目。封面本身始终以 `data:` URI 进入 HTML；禁止 `http(s)`、`file:` 或远程字体。

### 4. 模板只换 32 px 图标槽，不改高度模型

主菜单行与目录命令行都使用同一分支：

- 有封面：`<img class="icon-img" src="data:...">`，沿用已存在的 32 px、8 px 圆角、`object-fit:contain` 与白色半透明衬底；
- 无封面：保留原来的 `<span class="icon">` 精灵图背景与 `background-position`。

行的 `52 px` / 命令行的既有高度、分页上限、标题与说明排版均不变；`helpMainCardHeight`、`helpCardHeight`、`helpGroupHeight` 不增加封面项。

### 5. 缓存键保持内容寻址

`helpImageKey` 继续计算 `SHA256(完整 HTML + width/height/dpr/wait_until/wait_selector)`。封面以完整 `data:` URI 进入 HTML，因此：

- 替换内嵌文件或配置路径指向的字节后，HTML 改变，旧 PNG 不会被命中；
- 配置从“无封面”切到“有封面”或反向切换，HTML 也改变；
- 不需要额外的版本号，也不会出现“换图后仍返回旧卡”的缓存穿透。

测试必须锁定“封面字节变化 → `helpImageKey` 变化”，不能只测模板字符串。

### 6. 素材合规

本轮不新增任何封面素材。用户后续提供的图片必须是自绘、生成或已获授权的；不得从上游 `yenai-plugin`（GPL-3.0）或 `mysy2/` 的 TRSS 插件复制。`help-icon.png` 是既有迁移素材，保留为回落路径，不修改、不删除。`assets/covers/README.md` 只说明命名与授权要求，不是图片素材。

## 后果

- 没有封面时，18 个条目与当前版本逐像素一致：仍是精灵图格子、相同文字与相同卡片高度。
- 放入 `<pluginID>.png` 并重新构建后，对应条目显示自己的封面；其余条目继续回落。
- 写入 `plugin_covers` 后无需重新构建，下一次帮助卡渲染即可读取本地文件；文件变化按 HTML 哈希自动失效。
- 配置覆盖失败不会阻塞消息路径，也不会出现空白格、破图或半张卡；最坏情况是继续显示精灵图。
- 远程封面仍不支持，这是明确的 V1 边界，不是遗漏。

## 备选方案与被否原因

- **直接给 18 个条目各加一个静态字段**：无法支持用户后补素材，且会把素材路径写进目录表；当前按 `PluginID` 解析更小。
- **把 `plugin_covers` 做成控制面可编辑的结构化映射**：SDK 目前只有 string/int/float/bool/list/enum，没有 map 类型；为 18 个可选封面扩展通用 Schema 会扩大控制面与校验面。V1 保持 YAML-only，未知键由配置层原样保留。阶段 Z 改用以 `pluginID=路径` 表达的 list 字段（不新增 map kind），并由前端把旧 map 读成同样的标签，因此该否决只针对“新增 map 类型”，不再否决控制面可编辑性。
- **支持 `http(s)` 封面**：见 §2，网络与 SSRF 审计成本远超 32 px 缩略图的收益。
- **把封面转成 CSS `background-image`**：现有 `icon-img` 已经处理 32 px、圆角与 `object-fit`，复用 `<img>` 更简单，也能让 `alt=""` 明确表达装饰性。
- **为封面单独升缓存版本号**：HTML 已包含完整 data URI，内容哈希天然覆盖；额外版本号只会增加遗忘递增的风险。
