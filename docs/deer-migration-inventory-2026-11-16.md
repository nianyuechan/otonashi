# deer 迁移清单（2026-11-16）

- 原版：`mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/yunzai-plugin-deer-pipe/`
- Go：`Otonashi/plugins/deer`（插件 ID `deer.core`，Version `0.1.0`，Priority 36，Events `message`，Capabilities `messages`/`storage`/`render`）
- 本轮定位：三批增量迁移（边界修复、好友管理、帮鹿与证据），不是 deer 全量迁移。
- 既有脱敏聚合：29 次普通规则完成（`lu` 28、`leaderboard` 1）。**只用于排序，不证明启用状态，也不证明真实业务成功；未命中日志不作为退役依据。**

## 1. 原版文件清单

| 文件 | 物理行数 | 内容 | 本轮状态 |
|---|---:|---|---|
| `apps/core.js` | 251 | 鹿/补鹿/戒鹿/看鹿/帮鹿；Redis 状态读写；日历图片 | 五个命令全部迁移；`helpLu` 209–251 |
| `apps/leaderboard.js` | 79 | 当前群月榜 | 已迁移（前 20 名截断） |
| `apps/friends.js` | 189 | 添加鹿友/绝交鹿友/我的鹿友 | 已迁移；`add` 74–119、`del` 121–166、`my` 168–188 |
| `utils/core.js` | 139 | `generateImage`、月历网格、月份工具 | 未复制；Go 重写为 HTML 模板 |
| `utils/redis-util.js` | 127 | Redis 存在性读取与写入 | 未复制；改用 SDK `KVStore` |
| `utils/common.js` | 5 | `isNumeric` | 未复制；Go 统一精确 ID 解析 |
| `constants/core.js` | 15 | Redis 键与素材路径 | 键未迁移；素材未复制 |
| `model/leaderboard.js` | 18 | 榜单模板数据 | Go 内联结构 |
| `resources/html/leaderboard/leaderboard.html` | — | Puppeteer 榜单模板 | 未复制；Go 内联 CSS |
| `assets/check@96x100.png` | 3,175 B | 单次完成标记 | **未引入** |
| `assets/deerpipe@100x82.png` | 13,987 B | 标题装饰 | **未引入** |
| `assets/MiSans-Regular.ttf` | 8,073,152 B | 中文字体（**小于 8 MiB**） | **继续不引入**；体积仍大，系统字体已满足 |

行数为物理行（含空行）。旧版文档的 233/181 是非空行计数，本轮已修正为 251/189；`leaderboard.js` 物理 79 行（非空 70）。

## 2. 功能迁移状态

| 原版能力 | 原版规则/入口 | Go 状态 | Go 入口 | 说明 |
|---|---|---|---|---|
| 鹿 | `^(🦌\|鹿)$` | 已实现 / 已测试 | `deer.go` 规则、`state.go` | 同日累计 |
| 补鹿 | `^补(🦌\|鹿)[0-9]+$` | 已实现 / 已测试 | 同上 | 1..今天；已有正次数不覆盖 |
| 戒鹿 | `^戒(🦌\|鹿)[0-9]*$` | 已实现 / 已测试 | 同上 | 当天减一；过去清零；最低 0 |
| 看鹿（自己） | `^看(🦌\|鹿)$` | 已实现 / 已测试 | `deer_view.go` | 私聊/群聊均可 |
| 看鹿（At 成员） | 同上 | 已实现 / 已测试 | `deer_view.go` | 仅群聊；明确 At；多目标/全体/非法/成员不存在/查询失败分别提示 |
| 鹿榜 | `^(🦌\|鹿)榜$` | 已实现 / 已测试 | `deer_board.go` | 降序；同数 ID 升序；前 20 |
| 戒鹿榜 | `^(戒🦌\|戒鹿)榜$` | 已实现 / 已测试 | `deer_board.go` | 升序；同数 ID 升序；前 20 |
| 帮鹿 | `^帮(🦌\|鹿)` | 已实现 / 已测试 | `deer_help.go` | 精确授权；群目标成员校验；无每日额度 |
| 添加鹿友 | `^添加(🦌\|鹿)友(.*)` | 已实现 / 已测试 | `deer_friends.go` | 持久授权；幂等；授权方向提示 |
| 绝交鹿友 | `^绝交(🦌\|鹿)友(.*)` | 已实现 / 已测试 | `deer_friends.go` | 持久撤销；幂等 |
| 我的鹿友 | `^我的(🦌\|鹿)友$` | 已实现 / 已测试 | `deer_friends.go`、`deer_friends_card.go` | 群过滤 + 20 人截断；私聊全部 ID |
| 帮助菜单 | `helpLu` 文本 | 不适用 | — | 原版 `helpLu` 本身就是命令处理，没有独立“菜单”源码；旧文档此项无依据 |
| 旧 Redis 数据 | `Yz:deer_pipe:core:sign` / `…:friends` | **未迁移** | — | 账号维度、JSON 结构、键均不同；未读取真实数据 |
| 原版素材/字体 | `assets/*` | **未引入** | — | 改用内联 CSS/SVG；字体 8,073,152 B < 8 MiB，但体积仍大，继续不引入 |
| Puppeteer 截图 | `puppeteer.screenshot` | **未复刻** | — | 改用 SDK `RenderHTMLTemplate` |

## 3. 存储与并发设计

### 3.1 月记录

- 单键：`deer:month:<accountID>:<YYYY-MM>`，避免“个人索引 + 排名索引”两份数据部分失败后不一致。
- JSON：`{"version":1,"month":"YYYY-MM","users":{"<uid>":{"days":{"<day>":<count>}}}}`；严格校验必需字段、对象容器、规范用户/日期键、非负计数、重复键、尾随 JSON。
- 缺失键 = 无记录；损坏 = 明确错误并拒绝覆盖，原字节不变。原版无此区分。
- 写路径统一“完整读—判—改—写”；锁键就是月份键，覆盖该月所有用户；引用计数归零删除，锁表不随用户数无限增长。
- 渲染、成员查询、发送在锁外；渲染使用锁内复制的独立快照（`deerView` 持有新的 `Days` map），避免锁释放后 map 被并发修改。
- 计数 `int64`；加法前检查单日与**月合计** `MaxInt64`，拒绝时不写入；展示端 `>99` 显示 `x99+`，不改真实值。

### 3.2 好友记录

- 单 owner 单键：`deer:friends:<accountID>:<ownerID>`。
- JSON：`{"version":1,"owner":<ownerID>,"trusted":[<ids>]}`；只保存规范正 ID，升序，不保存昵称/群名片。
- 严格校验 `version`、`owner` 与键一致、`trusted` 数组、正 ID、重复项、规范数字与尾随 JSON；缺失、损坏、Get/Set 失败分开。
- `trusted` 精确集合：A 添加 B 表示 B 可帮 A；不使用字符串子串。
- 添加/绝交持 owner 好友键锁完成完整读改写；重复添加/撤销不 Set；损坏不覆盖。
- 同一账号跨群、私聊、跨月共享；不同账号隔离；不同 owner 并发隔离。

### 3.3 帮鹿双锁

- 唯一双锁顺序：**好友键锁 → 月份键锁**。
- 帮鹿在好友锁内完成授权读取，再获取目标月份锁并 `+1`；昵称查询、渲染、发送在锁外。
- 绝交只持好友锁，不获取月份锁，因此不存在反向锁序。
- 撤销在帮鹿持有好友锁期间等待；撤销完成后才检查授权的帮鹿拒绝；撤销前已完成检查与保存的帮助成功。
- 只承诺**单进程同步**，不宣称解决跨进程写竞争或跨进程事务。

## 4. 测试覆盖

| 文件 | 覆盖 |
|---|---|
| `deer_internal_test.go` | 锁回收、计数标签、4/5/6 周与闰年二月/周日开头、模板 `&lt;script&gt;` 转义、日期解析、单日/月合计溢出、18 种损坏月记录、At 精确 9 合法/15 非法、跨月/跨年/闰日单时钟快照、帮鹿单快照与锁表归零 |
| `deer_test.go` | 累计、重复补签不减、撤销边界、无效日期不写、跨群/私聊共享、账号隔离、跨月跨年、查看不建记录、损坏不覆盖（seed 后字节不变）、Get/Set 失败统一提示且不发图、descriptor/capabilities、`enabled=false` 静默 |
| `deer_concurrency_test.go` | 20 goroutine × 10 次同用户（精确 200）；8 用户 × 25 次共用月份键（每用户精确 25） |
| `deer_board_test.go` | At 查看、私聊 At 拒绝、多目标、AtAll、非法 At、成员不存在/信息查询失败/列表不可用、排序（含同分、零记录、非成员）、25 人截取前 20、私聊不查询、空成员/无记录、查看与榜单不修改存储（raw 逐字节比对）、跨群/私聊累计后当前群榜正确出现 |
| `deer_friends_test.go` | 授权方向、账号隔离、跨月保留、自加、At/reply/tail 优先级及拒绝、无效 At/AtAll/多目标、reply 查询失败/跨群/跨会话/身份矛盾、私聊目标、群过滤、20 人截断、同名 ID 区分、只读不改存储、损坏/缺失/Set 失败、昵称查询失败保留成功事实、渲染失败文本降级、并发添加与跨 owner 隔离 |
| `deer_help_test.go` | 授权方向、反向授权、精确 ID 防子串（有 1234 不代表 23 获授权）、账号隔离、跨月、自帮、缺失授权、群目标不在本群、群查询失败、私聊不查群、月记录损坏不覆盖、好友记录损坏不覆盖、月合计/单日溢出不写、月 Set 失败不改好友且可重试、渲染失败保留成功事实、阻塞 Set 验证“帮鹿持好友锁跨月写入时撤销等待”、撤销完成后拒绝、20 个并发帮助不丢、本人鹿与多人帮助共用月键、两个目标共享月记录、无每日额度 |
| `deer_e2e_test.go` | fake OneBot WS 全链路：默认装配响应、累计与查看、成员过滤、正反排名、成员后端失败、好友添加/列表图片、反向帮助拒绝、子串拒绝、帮助成功、看鹿合计、榜单、绝交后拒绝、渲染 500 文本降级、真实可解码 2048×2048 >8 MiB PNG 文本降级 |
| `deer_render_smoke_test.go` | 从真实处理器导出 12 个渲染请求到 `DEER_RENDER_SMOKE_REQUESTS`，供 `go-render` 真实浏览器测试使用 |

真实浏览器测试在 `go-render/internal/renderer/browser_smoke_test.go`：`RENDER_SMOKE_DEER_REQUESTS` 期望 12 例；同批 logier 期望 10 例；无 skipped 才 PASS。

## 5. 验证记录

| 批次 | 提交 | 单测 | Fast | 日志 |
|---|---|---|---|---|
| Batch 1（边界修复） | `2e9df20` | `go test -p 1 ./plugins/deer ./internal/app -count=1` 通过（deer 0.376s、app 2.052s） | 31.07s PASS | `verify-f80e144-20261116-195235-fast.log` |
| Batch 2（好友管理） | `cc2dc6c` | 同上通过 | 30.67s PASS | `verify-2e9df20-20261116-200034-fast.log` |
| Batch 3（帮鹿/卡片/文档） | 本文档所在提交 | `go test -p 1 ./plugins/deer ./internal/app -count=1` 通过（deer 0.570s、app 1.923s） | 见最终报告；最终 HEAD 另跑 Full | `browser-smoke-20261116-batch3.log`（真实 Edge） |

Batch 1 提交信息：`fix(deer): enforce one time snapshot and strict month records`。Batch 2：`feat(deer): migrate persistent friend management`。Batch 3 将把帮鹿、好友/帮鹿回归、12 例卡片证据与 6 份文档一起独立提交。

## 6. 真实浏览器证据

- 请求：`[workspace]\音无\verification-logs\deer-render-requests-20261116-batch3.json`（74,555 B，12 例，由真实处理器导出）。
- 输出：`[workspace]\音无\verification-logs\deer-cards-20261116-batch3\`（12 张 deer PNG + 10 张 logier PNG，2x）。
- 浏览器：本机 Edge `[program-files] (x86)\Microsoft\EdgeCore\157.0.4341.46\msedge.exe`。
- 结果：deer 12/12、logier 10/10，22/22 子测试 PASS，无 skipped；纯 deer 12 例 18.68s，整体 18.793s，exit=0；日志 `browser-smoke-20261116-batch3.log`。
- 覆盖：普通 6 周月历、4 周二月、闰年二月、六周含 0/1/99/100、长群名片、普通榜、戒鹿榜、25 人截取 + 长成员名、普通好友列表、25 人长名好友列表、帮助成功、长名帮助成功。
- 「四周闰年二月」在周一为首列时数学上不可能（29 天 + 偏移 ≥5 行）；以 `2021-02`（4 周）与 `2028-02`（闰年 5 周）分别覆盖，已在报告登记。
- 既有 8 张 deer 尺寸/字节与上一轮一致；logier 十张字节与旧回归一致，证明共享渲染代码和测试 harness 未引入回归。
- 目视：中文、ID 列、授权方向副标题、长名截断、页脚、边框与裁切均正常；25 人好友卡只显示 20 行并注明范围/总数；帮助成功卡日 16 ✓、合计 1；长名帮助卡名称与状态均截断且不溢出。

## 7. 剩余工作与边界

1. 旧 Redis 键 `Yz:deer_pipe:core:sign`、`Yz:deer_pipe:core:friends` 的数据迁移与账号映射；本轮未读取任何真实数据。
2. 真实 QQ 账号接入、真实协议端展示、账号侧字体效果。
3. 原版 Puppeteer 截图流程与“添加/绝交后立即附图”的交互；Go 目前为文本确认 + 独立列表卡。
4. Node 原版运行时黄金差分；当前只有静态源码对照。
5. 原版素材/字体未引入；如后续需要原版视觉，需另行评估许可与体积（字体 8,073,152 B 低于 8 MiB，但并非必须引入）。

**不能宣布整个 deer、logier 或 B2 已完成。**

## 8. 证据分级

| 证据 | 证明什么 | 不能证明什么 |
|---|---|---|
| 原版静态源码只读 | 命令正则、状态机、授权方向、子串缺陷、素材与旧键位置 | 原版运行时行为、真实数据 |
| Go 单元/并发测试 | 状态表、边界、锁、损坏、失败路径、撤销竞争 | 真实 QQ / 真实浏览器 |
| fake OneBot WS | 默认装配、协议出站、好友/帮鹿闭环、渲染降级文本 | 真实账号、真实协议端 |
| 真实 Edge 渲染 | HTML/CSS/中文字体/尺寸/字节/目视布局 | 真实账号侧展示 |
| 脱敏聚合 29 次 | 规则热度排序 | 启用状态、成功率、退役依据 |
