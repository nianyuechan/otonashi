# logier 今日运势、签到、今日老婆、算卦、表情包仓库、帮助与进退群通知：原版源码对照

- 对照日期：2026-11-16
- Go 对照基线：`5587e49`（Batch 2 提交后）；Batch 3 在提交时补入本文的 welcome/exit 与帮助截图增量
- 结论边界：八份指定原版 app、`Help/` 主题/默认帮助表与 `welcome.json` 已找到并逐行只读核对；**命令正则一致不等于完整行为对等**。本轮不读取、不迁移真实旧数据，也不撤销已有 Go 规范。

## 1. 证据范围

原版源码（只读）：

- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/Jrys.js`
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/Sign.js`
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/marry.js`
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/SuanGua.js`（237 行）
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/EmojiHub.js`（37 行）
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/CustomApi.js`（`FunctionName` 正则与 `imageUrls` 远程图源）
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/help.js`、`apps/Help/Helptheme.js`、`config/system/help_system.js`、`resources/help`
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/apps/welcome.js`（53 行）、`apps/exit.js`（27 行）、`data/welcome.json`（126 条、8444 字节）
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/utils/getdate.js`（`getemoji` 164–205 行、`getRandomUrl`/`getAllImageFiles` 293–332 行）
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/data/suangua.json`、`data/EmojiReg.json`、`data/EmojiIndex.json`
- `mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/config/EmojiHub.yaml`、`config/Config.yaml`

Go 实现与测试：

- `Otonashi/plugins/logier/jrys.go`、`jrys_card.go`、`jrys_test.go`、`jrys_concurrency_test.go`
- `Otonashi/plugins/logier/sign.go`、`sign_card.go`、`sign_test.go`、`sign_failover_test.go`
- `Otonashi/plugins/logier/marry.go`、`marry_card.go`、`marry_test.go`、`marry_lock_test.go`、`marry_e2e_test.go`
- `Otonashi/plugins/logier/suangua.go`、`suangua_card.go`、`assets/suangua.json`、`suangua_test.go`、`suangua_internal_test.go`、`suangua_e2e_test.go`
- `Otonashi/plugins/logier/emojihub.go`、`assets/emoji_index.json`、`emojihub_test.go`、`emojihub_internal_test.go`、`emojihub_e2e_test.go`；复用 `poke.go` 的 `EmojiProvider`
- `Otonashi/plugins/logier/help.go`、`help_test.go`、`help_internal_test.go`、`help_render_smoke_test.go`；`internal/app/help_catalog.go`
- `Otonashi/plugins/logier/customapi.go`、`message_text.go`、`customapi_internal_test.go`、`customapi_e2e_test.go`、`customapi_reserved_e2e_test.go`；`internal/plugin/message_reservation.go`、`message_reservation_test.go`、`dispatch_scope_test.go`；`internal/app/app.go`、`internal/app/help_catalog.go`、`config.example.yaml`
- `Otonashi/plugins/logier/welcome.go`、`exit.go`、`assets/welcome.json`、`notice_test.go`、`notice_internal_test.go`、`notice_e2e_test.go`；事件字段 `internal/adapter/onebotv11/event.go`

本文是静态源码对照，不是 Node 运行时差分，也不是旧 Redis 数据或真实账号证据。Node 核心及其他插件没有因此被视为已经完成源码级对照。真实浏览器卡片、fake OneBot WS 与真实账号证据在 §11 分开登记。

## 2. 今日运势逐项对照

| 项目 | 原版 `Jrys.js` | 当前 Go 版 | 判定 |
|---|---|---|---|
| 命令 | `^#?(今日运势|运势)$`；`^#?(悔签|重新抽取运势)$`（13–19 行） | 正则逐项相同（`Register`） | 一致 |
| 日期边界 | `new Date().toLocaleDateString('zh-CN')`，按运行环境本地日历日比较（26、64 行） | 注入 `Now()` 的本地日期，持久化为 `YYYY-MM-DD` | 跨日语义相近；存储与展示格式不同 |
| 普通首签 | 无记录时创建 `fortune/time/isRe=false`；随后因日期相等进入“今日已抽取”分支（30–54 行） | 抽新签，状态为“今日运势已测算” | 核心抽签相近；回复不同 |
| 同日普通抽签 | 复用记录，跨日重置 `isRe=false`（41–51 行） | 同日复用，跨日新抽并清零悔签标记 | 核心一致 |
| **无历史记录时首次悔签** | 先补 `time=now,isRe=false`，随后进入 `else` 重抽并写入 `isRe=true`，**立即消耗当日悔签额度**（67–99 行） | 建立 `re_drawn=false` 的首签，回复“今日首签已测算”，**不消耗悔签额度** | **明确差异，兼容策略未决** |
| 跨日后首次悔签 | 跨日分支只生成新签，`isRe=false`，不再进入同日悔签分支（78–96 行） | 按新日首签处理，`re_drawn=false` | 核心一致 |
| 每日悔签额度 | 同日 `isRe=true` 后不再重抽（85–95 行） | 同日 `re_drawn=true` 后不再重抽 | 有今日记录时一致 |
| 重抽结果 | 从整个签池随机，可能再次抽中同一签 | 尽量排除当前签 | Go 版既有明确行为，不撤销 |
| 个人与群状态 | `Yunzai:logier-plugin:<user_id>_jrys`；无账号维度，无群状态（27、54、64、99、113 行） | SDK 插件命名空间内 `fortune:<account>:<user>`；跨群/群私聊共用同账号同用户记录，无群状态 | 命名空间与账号隔离不同 |
| 并发 | 读、判断、写之间无同步 | 同账号同用户完整读-判-抽-写由有界按键锁保护；渲染与发送在锁外 | Go 版新增确定性保护 |
| 回复 | 先 `e.reply(..., true, { recallMsg: 10 })` 发预备文案，再读回记录并发卡片；渲染失败另发 At+文本（53、98、113、213–216 行） | 单次卡片回复，失败时单次文本回复，无预备消息与 10 秒撤回 | 回复流程与文案不同 |
| 模板与资源 | 字符串插值 HTML；远程 HarmonyOS 字体、图片 URL；Puppeteer 截图（116–216 行） | `html/template` 安全绑定、纯内联 CSS、内置离线签文与文本降级 | Go 版既有安全与离线规范 |
| 存储失败 | Redis/JSON/签池读取错误没有局部恢复分支 | 个人记录读写失败回复“运势记录暂时不可用，请稍后重试。” | Go 版既有失败降级规范 |

## 3. 每日签到逐项对照

| 项目 | 原版 `Sign.js` | 当前 Go 版 | 判定 |
|---|---|---|---|
| 命令 | `^#?(今日)?(签到|打卡)$`（13–17 行） | 正则相同（`Register`） | 一致 |
| 日期边界 | `toLocaleDateString('zh-CN')`（24–25 行） | 注入 `Now()` 的本地 `YYYY-MM-DD` | 跨日语义相近；格式不同 |
| 首签与重复 | 随机 `1..10`；新记录或跨日增加好感，同日不增加（33–45 行） | 新记录或跨日增加 `1..10`，同日不增加，并回显 `last_gain` | 核心一致 |
| 累计天数 | 个人记录只有 `favor/time`，无累计天数 | 另有 `days/last_gain` | Go 版新增能力 |
| 个人状态键 | `Yunzai:logier-plugin:<user_id>_sign`，无账号维度（33、45–46 行） | SDK 命名空间内 `sign:user:<account>:<user>` | 命名空间与账号隔离不同 |
| 群状态键 | `Yunzai:logier-plugin:group<group_id>_sign`，无账号维度（48–51 行） | `sign:group:<account>:<group>` | 命名空间与账号隔离不同 |
| 私聊群榜 | 仍使用 `e.group_id` 拼键并计算群排名；未对私聊分支（48–56 行） | 私聊不读写群榜，显示“私聊签到” | Go 版既有明确行为 |
| **同分排名** | 好感值降序后用 `indexOf(data.favor)+1`，**同分共享名次**（53–56 行） | 好感降序、用户 ID 升序，**同分仍按用户 ID 排出不同名次** | **明确差异；Go 确定性规则已有文档与测试，不擅自撤销** |
| 寄语 | 状态变更前先请求 `https://v1.hitokoto.cn`（27–29 行） | 状态保存后查询可选 provider，失败或空串回退内置离线寄语 | Go 版新增离线保障 |
| 回复与卡片 | 远程头像、背景图和寄语；Puppeteer 元素截图；渲染异常只记录日志，不发送文本替代（60–189 行） | 安全模板、纯内联 CSS，失败或超限发送完整文本卡片 | Go 版既有安全与文本降级规范 |
| 个人/群存储失败 | Redis 异常没有局部恢复分支；群榜失败会中断后续回复 | 个人记录读写失败仍提示存储不可用；群榜读写失败仅显示“群排名暂不可用”，保留签到成功，恢复后重试补齐排名且不重复加分/天数 | Go 版既有失败降级规范，Batch 1 补齐群榜读失败与恢复测试 |
| 并发 | 个人与群榜读改写均无同步 | 个人与群榜读改写由插件内互斥锁保护 | Go 版新增确定性保护 |

## 4. 今日老婆逐项对照

| 项目 | 原版 `marry.js` | 当前 Go 版 | 判定 |
|---|---|---|---|
| 命令 | `^(#\|/)?(今日老婆\|marry)$`（12 行） | 正则逐项相同（`Register`） | 一致 |
| 日期边界 | `formatDate(new Date())` 本地 `YYYY-MM-DD`（24、124–129 行） | 注入 `Now()` 的本地 `YYYY-MM-DD` | 格式一致 |
| 同日检查顺序 | 先 `getRandomWife(e)` 取群成员，再判断 `lastmarryDate == date_time`（27–29、42–46 行） | 先读同日有效记录并直接复用；只有需要重抽时才查询群成员 | **Go 版明确改善：群成员后端失败不影响同日复用** |
| 同日回复 | “今天已经迎娶【nickname】了哦~”，仍渲染当天所选成员头像 | 复用同日快照，卡片状态“今天已经迎娶过了”，成员/QQ/日期/寄语不变 | 文案与卡片形态不同，核心复用语义一致 |
| 跨日与首次 | 删除旧键，写 `lastmarryDate` + `lastmarry` 完整成员对象 + `isRemarry=false`（56–59、131–148 行） | 新抽成员，保存 `date`/`member_id`/`member_name`/`verse` 必要快照并覆盖旧记录 | 核心一致；Go 不持久化完整成员对象 |
| 成员选择 | 群成员 map 转数组，排除 `self_id`、请求者、硬编码 `2854196310`；`Math.random()` 取一个（150–159 行） | 跳过非正 ID/请求者/机器人，按用户 ID 去重并升序排序，再由注入 `Rand` 取值 | 核心一致；**不引入历史硬编码账号**，Go 增加去重与确定性排序 |
| 无候选 | `filteredArrMember` 为空时 `randomWife` 为 `undefined`，随后访问 `.nickname`/`.user_id` 抛异常 | 回复“群里暂时没有可抽取的成员，晚点再试试吧。”，不写记录 | Go 版友好失败；原版无处理 |
| 私聊 | 仍用 `e.group_id` 拼键；`getMemberMap()` 依赖群上下文 | 私聊直接回复“今日老婆只能在群里使用哦~”，不查询、不读写 | Go 版明确行为 |
| 存储键 | `Yunzai:logier-plugin:${group_id}_${user_id}_marry`，无账号维度（25、57、141 行） | SDK 命名空间内 `marry:<account>:<group>:<user>` | 命名空间与账号隔离不同 |
| 并发 | 读、判断、抽成员、写之间无同步；并发可各自写一条覆盖 | 同账号+群+请求者完整读-判-查-抽-写由引用计数按键锁保护；渲染与发送在锁外；并发只产生一个当天结果 | Go 版新增确定性保护 |
| 互斥配对/唯一性 | 无；只有单人记录，注释中的 CP/悔婚逻辑未生效（15–21、26、48–59、70–121 行） | 同样不实现互斥配对、双方绑定或唯一性；多人可选中同一成员 | 一致 |
| 悔婚/休妻/续 CP | 规则与 `悔婚`/`recp` 代码均被注释，不生效 | 未迁移，仅保留命令正则 `今日老婆\|marry` | 一致：本轮不迁移注释功能 |
| 模板与资源 | 字符串插值 HTML；远程 `q1.qlogo.cn` 头像、`dd.atxrom.com` HarmonyOS 字体；Puppeteer 全页截图（39–46、188–277 行） | `html/template` 安全绑定、纯内联 CSS、无头像/远程字体、内置 12 条离线寄语 | Go 版既有安全与离线规范 |
| 渲染失败 | `e.reply` 在 try 内、截图之后；异常仅 `logger.info`，用户收不到文本替代（294–303 行） | `RenderWithFallback` 失败或 PNG 超 8 MiB 时发送包含成员/QQ/日期/状态/寄语的完整文本 | Go 版既有失败降级规范 |
| 卡片字段 | 竖排诗词 + 右侧头像，无成员名/QQ/日期文本 | 成员名、`QQ：<id>`、日期、状态、寄语；长名称分级字号且页脚固定 | Go 版按本批需求新增可读字段 |
| 存储失败 | Redis 异常无局部恢复分支 | 读失败或写失败均回复“今日老婆记录暂时不可用，请稍后重试。”，不写虚假记录 | Go 版既有失败降级规范 |

## 5. 算卦与悔卦逐项对照

原版文件 237 行；`data/suangua.json` 为 64 项、34966 字节。Go 侧以 `//go:embed` 内嵌同一文件，SHA-256 为 `F261006F9A106B8E18E2C22512DFFBE91DA7F7F68EE43FC429FF448C8BBF9C3F`，与源文件逐字节一致。

| 项目 | 原版 `SuanGua.js` | 当前 Go 版 | 判定 |
|---|---|---|---|
| 命令 | `^#?(算一卦|算卦).*$`、`^#?(悔卦|逆天改命).*$`（13、17 行） | 同一对正则，`message` 事件 | 一致 |
| 正则边界 | JS `$` 在无 `m` 标志时也可匹配末尾换行，`算卦\n` 会命中 | Go RE2 的 `$` 只匹配文本末尾，`算卦\n` 不命中；已在测试登记 | **明确差异**，不宣称逐字节等价 |
| 日期边界 | `new Date().toLocaleDateString('zh-CN')`（26 行） | 注入 `Now()` 的本地 `YYYY-MM-DD` | 跨日语义相近；格式与展示不同 |
| 首次普通算卦 | 无记录先抽一卦（34–38 行），随后因同日进入 41–43 行，回复“今日已算卦” | 抽一卦，状态“今日首卦” | 最终卦象/额度等价；文案不同 |
| 同日普通算卦 | 复用记录（41–43 行），但仍 `redis.set` 同值（54 行） | 复用，不抽取、不写回 | 最终状态契约一致；写入次数不同 |
| 无历史首次悔卦 | 先抽第 1 卦作占位（70–76 行），再进入同日重抽分支抽第 2 卦并写 `isRe=true`（88–95 行），即 **抽 2 次、取第 2 次** | 只抽 1 次，直接写 `re_drawn=true`，状态“异象骤生，卦象重新推演” | **最终契约等价**；随机调用次数与原版不同 |
| 同日已悔卦 | 不再抽取，回复“今天已经悔过卦了……”（85–87 行） | 不再抽取，状态“今日已悔过卦，卦象保持不变” | 核心一致；文案不同 |
| 跨日悔卦 | 进入新日分支抽 1 卦、`isRe=false`，不消耗额度（78–84 行） | 新日首卦，`re_drawn=false`，不消耗额度 | 一致 |
| 悔卦重抽池 | 整个 64 卦池随机，可能抽到同一卦 | 同样整个池随机，**不套用运势的排除当前签规则** | 一致 |
| 状态键 | `Yunzai:logier-plugin:<user_id>_suangua`，无账号维度（27、64、111 行） | SDK 命名空间内 `suangua:<account>:<user>`；同账号跨群与群私聊共享 | 命名空间与账号隔离不同 |
| 状态字段 | `fortune` 完整对象、`time`、`isRe`（34–38、46–50、91–95 行） | `date`、`index`、`re_drawn`；不保存完整对象 | Go 只存必要索引，数据源为内嵌 64 卦 |
| 并发 | 读、判、抽、写无同步 | 同账号+用户完整读—判—抽—写由引用计数按键锁保护；渲染/发送在锁外；锁可回收 | Go 版新增确定性保护 |
| 问题文本 | `e.msg.replace(/^#?(算一卦|算卦)/, '')` 只剥离算卦前缀（117 行）；悔卦命令会漏进“心中所念” | 剥离 `算一卦/算卦/悔卦/逆天改命` 四种前缀；去除首尾空白 | **修复原版悔卦漏剥**；属有意 Go 行为 |
| 长问题 | 不截断，直接插值 | 超过 120 字符截断并加省略号；不持久化问题正文 | Go 版展示与隐私策略 |
| 卡片字段 | HTML 有卦爻、卦次、卦名、诗词、解释（196–206 行），但截图目标只是 `.tu img` 随机装饰图（225–228 行），**用户实际收不到卦文卡片** | 560×900 CSS、2x PNG，完整展示卦次、卦名、卦爻、诗词、解释、日期、状态；`#ready` 页脚 | **有意修复原版截图错误** |
| 资源与模板 | 远程 HarmonyOS 字体（126–128 行）、随机装饰图（191 行）、字符串插值 HTML | `html/template` 自动转义、纯内联 CSS、零公网资源；`//go:embed` 数据 | Go 安全与离线规范 |
| 渲染失败 | 仅 `logger.info('图片渲染失败')`，无用户可见结果（229–231 行） | 渲染不可用/失败/超 8 MiB 时回复完整卦象文本 | Go 失败降级规范 |
| 回复流程 | 先发预备文案并 `recallMsg: 10`（53、98 行），再发图片 | 单次卡片回复；失败单次文本；无预备消息与 10 秒撤回 | 流程差异已登记 |
| 存储失败 | Redis 异常无局部恢复分支 | 回复“卦象记录暂时不可用，请稍后重试。”，不宣称已保存 | Go 失败降级规范 |

JS 与 Go 正则的具体差异：Go 侧用例覆盖 `算卦`、`#算一卦 明日面试`、中文、换行、近似命令和超长问题；`算卦\n` 被明确断言为不命中，对应原版 JS 会命中。该差异不通过改写正则掩盖。

## 6. 表情包仓库逐项对照

原版 `EmojiHub.js` 仅 37 行，核心材料获取在 `utils/getdate.js` 的 `getemoji`。`EmojiReg.json` 为 23 条规则（1550 字节），`EmojiIndex.json` 为 21 个分类（130296 字节，SHA-256 `7B805072AE5BBBED2B8401683A5F8A1FEF6874E2F465ED3C62A9354A4B019A22`）。Go 侧原样内嵌索引，规则以有序切片保留原顺序、大小写和别名。

| 项目 | 原版 `EmojiHub.js` / `getemoji` | 当前 Go 版 | 判定 |
|---|---|---|---|
| 命令组合 | `^(${createRules()})$`（18 行），由 `EmojiReg.json` 23 条规则拼成 | 23 条独立锚定正则按原顺序组成有序表，再合成为同一门正则 | 规则集合一致；匹配实现不同 |
| 规则顺序 | `createRules` 按 JSON/对象顺序拼接，`find` 首个命中（26 行） | 显式有序切片，首个命中优先；避免 Go map 随机遍历 | 语义一致且确定 |
| 大小写/别名 | 原样列出，如 `aqua`/`Aqua`、`chaiq`、`nacho`/`Nacho`、`atri`/`ATRI`、`ba`/`BA` | 逐条照抄；不做大小写折叠，不新增别名 | 一致 |
| 分类索引 | `EmojiIndex.json` 的 `Object.keys`（172 行），21 类 | 内嵌同一文件并按原顺序解析，首类 `3bk`、末类 `龙图` | 一致 |
| 通用仓库随机 | 在分类 map 中循环随机起点，跳过黑名单直到找到可用分类（176–198 行） | 先构造“排除禁用分类”的有序候选，再按注入随机源取一个；全禁时明确回复 | 策略等价；随机调用次数不同 |
| 自定义概率 | `Config.CustomerRate` 命中后走“自定义”（182–191 行） | `custom_rate` 钳制到 `[0,1]`，按 1/10000 分辨率比较；**自定义也先检查黑名单** | 修复原版 custom 绕过黑名单 |
| 指定分类 | 直接返回该分类（193–197 行） | 先检查该群/默认黑名单，再走 provider | 黑名单优先，明确行为 |
| 群/私聊黑名单 | `BlackList` 先按群号匹配，再 `default`（167–170 行）；私聊未单独分支 | 群专属条目优先于 `default`；私聊只用 `default`；空 `categories` 的群条目覆盖 `default` | 语义明确化 |
| 素材来源 | `getemoji` 从本地 `resources/Emoji` 读文件名，图片基址为远程 `BASE_URL`（165 行）；未命中返回 `undefined` | 复用 `EmojiProvider` 接口；默认 provider 明确返回内部哨兵，不访问公网、不生成占位图；`plugins.emoji_library_root` 默认根与 `plugins.emoji_library_roots` 账号映射都只从绝对本地根加载只读快照 | **默认构建无离线素材**；可选图库不是原版图库迁移 |
| 可选本地图库 | 原版按实例 `EmojiPath`/resources 读文件并可拼远程 URL；无 manifest/预算契约 | 固定 `manifest.json`、version 1、严格 JSON、根约束（`os.OpenRoot`）、1 MiB/256 唯一文件/单图 8 MiB/4096/8Mi/GIF 64 帧完整解码、所有实际加载快照聚合 ≤64 MiB；加载后不读盘，更新需重启；任一无效整份失败；配置 `emoji_library_roots` 后按 `SelfID` 选择账号快照，同规范化根共享 | Go 新增的可选离线入口；fixture 不等于真实素材迁移 |
| 素材失败 | 调用方 `try/catch` 捕获，异常只记日志，用户可能收不到回复（201–204 行） | provider 错误/空段/非图片/空 `file` 统一回复“表情包获取失败，请稍后重试。”；不泄露内部错误、不发损坏段 | Go 失败降级规范 |
| 无分类可用 | 原版循环可能取到 `undefined`，后续无用户提示 | “当前没有可用的表情分类。” | Go 明确失败 |
| 禁用分类 | 原版仅在通用随机时跳过 | 指定分类被禁回复“该表情分类已被禁用。”；通用随机先排除 | Go 明确行为 |
| 自定义空素材 | 原版返回 `undefined` 或异常 | “自定义表情素材暂不可用。” | Go 明确行为 |
| 配置字段 | `Config.CustomerRate`、`EmojiHub.BlackList[].Emojiindexs` | `custom_rate`、`blacklist[].categories`；`enabled` 为 Go 新增 | 字段映射；不读取旧实例配置 |
| 未迁移字段 | `Config.CustomeEmoji`、`EmojiPath`、`SendPicRandom`、`Config.Emojiindexs` | 由 `EmojiProvider` 取代；Go 不读取上述旧字段 | 明确保留限制 |
| 发送校验 | `e.reply([segment.image(url)])`，远程 URL 交给协议端 | 只接受 `image` 段且 `file` 非空；通过 SDK `Reply` 发送 | Go 不把远程 URL 作为隐式联网路径 |
| 状态 | 无持久状态 | 无状态；配置每事件重读，下一事件生效 | 一致 |

默认装配传入 `logier.NewEmojiHub(logier.EmojiHubOptions{})`，没有注入真实素材 provider，因此默认行为是准确的“表情包素材暂不可用：当前构建未内置离线素材。”。普通 app 配置 `plugins.emoji_library_root` 后，同一份只读快照注入 emojihub 与 poke；配置 `plugins.emoji_library_roots` 后，启动期账号表按事件 `SelfID` 选择快照（显式空账号明确无素材、未映射账号回落默认根），同一事件内分类列表、通用仓库候选与取图共用同一个 provider。缺分类回复“该表情分类暂无本地素材。”，通用仓库只在实际含图分类中随机，`default` 不混入 21 类池。fake provider/临时夹具成功只证明发送链路与离线快照，不证明真实表情库已经迁移。

## 6.1 帮助菜单逐项对照

原版 `apps/help.js` 第 15 行规则为 `^#?(logier|鸢尾花|yuanweihua|iris|鸢尾|yuanwei)(帮助|help|指令|菜单|命令)$`；第 31–34 行按 DIY/实例/系统配置合并 `helpCfg`/`helpList`，第 50–56 行用 `Help/Helptheme.js` 读取主题图片与 `resources/help/index.html`、`index.css`、`icon.png` 渲染。默认 `config/system/help_system.js` 的 6 组 20 条包含大量未迁移功能（天气、定时发图、保存表情包等；其中塔罗与 CP 已随后续批次迁移）。

| 项目 | 原版 `help.js` / `Help` 主题 | 当前 Go 版 | 判定 |
|---|---|---|---|
| 命令 | 上述 6 前缀 × 5 后缀，单个可选 `#`，无 `i` 标志 | 同一正则逐字移植；60 种合法组合与大小写/空格/双 `#`/尾随文本反例均有测试 | 一致 |
| 配置来源 | `diyCfg.helpCfg` / `custom.helpCfg` / `sysCfg.helpCfg`，`lodash.defaults` 合并 | `plugins.settings["logier.help"].enabled` 走统一分层 `ConfigView`；每事件重读，下一事件生效 | 仅迁移启用开关；不读取 DIY/主题配置 |
| 菜单内容 | 静态 20 条，与实际运行插件无关 | 只列当前 Go 已提供的 jrys/sign/marry/suangua/tarot/emojihub/poke/cpmaker/customapi/help、deer 切片及“进退群通知”；由 app 注入的只读快照确认“运行中 + 当前账号/群 enabled”；`customapi` 另需至少一条既未被保留、又能取到素材的命令 | 从“静态宣传页”改为“真实能力目录” |
| 未迁移功能 | 天气、定时发图、保存/查看/删除表情包、潜伏等 | 全部不出现；未配置图库且无账号选择器时 emojihub 标注默认构建无真实素材、poke 标注离线占位；有图库时切换为“本地图库分类/缺素材说明”；按账号选择器判定当前账号无素材时改用“当前账号没有可用素材；命令只返回文字说明”等账号级文案，不回落默认根/占位图，也不再宣称永远无素材 | 不把未实现功能列成可用命令，也不把账号无素材误写成整构建无素材 |
| 场景隔离 | 无 | 群聊专属条目（今日老婆）私聊隐藏；主人专属条目（若未来加入）按 `Permissions.IsMaster` 过滤 | Go 新增 |
| 目录边界 | 无上限 | 最多 6 组、每组 10 条、总计 24 条；组名 20 字、标题 24 字、说明 34 字后截断；每页最多 6 组/12 个三列行/1500 px | Go 新增有界输出；三列按原版 `colCount:3` |
| 主题资源 | 本地 `resources/help` 图片 + QQ/主题背景，依赖文件系统与静态服务器 | 已复刻 `resources/help` 默认主题：`help-main.png`（原 `main.webp` 底部 alpha 渐隐）、`help-bg.jpg`（原 `bg.jpg` 顶裁）、`help-icon.png`（原 `icon.png` 500×500）全部 `//go:embed` 为 `data:` URI；825 px、三列、金色分组、深色半透明面板、白字说明；系统字体；无 `http(s)`/`url(file:)`/远程主题 | 离线安全 HTML 复用原版素材，不开放页面公网访问 |
| 空目录 | 静态列表非空，无空态 | 无任何运行且启用的功能时显示“当前没有已运行且启用的功能。”，文本降级同样说明 | Go 新增 |
| 渲染失败 | 原版直接抛给框架 | 渲染不可用/失败/超 8 MiB 时发送同一份功能与限制的可读文本，并附渲染提示（截断 34 字） | Go 降级规范 |
| 场景快照 | 无 | `internal/app` 的 `helpAvailability` 读 `Manager.RunningPluginIDs()` 与 `pluginconfig.Snapshot().View`；动态卸载立即消失，设置重载下一事件生效；不向插件暴露 internal，也不新增通用 SDK 注册表接口 | Go 架构约束 |
| 验证 | 无自动化 | 单元测试覆盖 60 别名、反例、禁用/分层开关、空目录、长条目、转义、文本降级、图库文案变体隔离；默认目录（无图库）5 组/17 条/7 行/1278 px，`#图片指令` 可见时 5 组/18 条/8 行/1278 px 单页，6 组/24 条上限分两页且每页守 6 组/12 行/1500 px；真实 go-render + Edge 157 `-allow-network=false` 渲染 7 帮助 + 5 账号 + 4 签到共 16 张 PNG（`style-20261117/cards/`），全部 200 且 < 8 MiB；正常/图库/空/长/两页/图库指令/账号三态逐张目视面板、三列、页脚、裁切，无内容溢出；`TestSign|TestHelp`、三个请求导出测试通过；`TestHelpCardGeometry` 已适配新选择器并在真实 Edge 下 7/7 PASS（2.39s，`help-geometry-current.json`） | Go 验证闭环；旧 batch10 640/1433 八图与 batch13 账号卡是历史版式，不能证明本轮 825 px 版式 |

默认装配传入 `logier.NewHelp(logier.HelpOptions{Active: ...})`；`HelpOptions{Active: nil}` 渲染空菜单而不是猜测能力。浏览器截图只证明离线模板在真实 Edge 中的布局，不证明未列出的旧功能已迁移。

## 6.2 进退群通知逐项对照

原版 `apps/welcome.js` 不含 `enabled` 检查，`notice.group.increase`、priority 4999；`apps/exit.js` 使用 `notice.group.decrease` 且构造器未写 priority。OneBot v11 标准事件名为下划线形式 `notice.group_increase` / `notice.group_decrease`，Go 按标准事件注册，不照搬 Node 点分名称。

| 项目 | 原版 `welcome.js` / `exit.js` | 当前 Go 版 | 判定 |
|---|---|---|---|
| 事件与优先级 | welcome `notice.group.increase`, 4999；exit `notice.group.decrease`, 未写 | welcome `notice.group_increase`, priority 4999；exit `notice.group_decrease`, priority 显式 4999 | 标准事件名一致；exit 的显式优先级是 Go 代码规范，行为不受影响 |
| 过滤 | welcome 只跳过 `user_id === bot.uin`；exit 只跳过 `self_id`；均未校验正账号/群/用户 | 两者都要求账号（`self_id`/运行时账号）、群、用户为正；跳过 `user_id == self_id`/账号；私聊、无关 notice、缺群号/用户号不处理 | Go 明确边界；不把私聊或无关 notice 当群事件 |
| 欢迎冷却 | Redis `Yz:newcomers:${group_id}`，30s，无账号维度；先 `get`，存在即 return；再 `set`，之后才读欢迎语/发送 | KVStore `welcome:<account>:<group>`，TTL 30s；同键 Get→判→Set 由引用计数进程内锁保护，释放后才查询/发送 | 保留群级 30s 语义并增加账号隔离与并发保护；键与命名空间不同 |
| 冷却失败 | Redis get/set 异常直接抛出；没有“存储不可用”分支 | 读/写失败都不发送，返回含 `read cooldown`/`write cooldown`/`cooldown unavailable` 的可诊断错误；manager 记录插件错误 | Go 显式失败语义；绝不把失败当成“没有记录” |
| 发送失败 | 先写冷却再 `reply`；发送异常向上抛出，冷却已消耗 | 先成功 `Set` 再 `Reply`；发送失败仍消耗本次冷却，返回 `send notice` 错误 | 顺序与冷却消耗一致 |
| 昵称 | `e.nickname` → `e.sender.card` → `getMemberMap().get(id).nickname` → `''` | 身份一致的 `sender.nickname` → `sender.card` → `GetGroupMemberInfo`（再次校验 group/user）→ 数字 ID；查询失败/身份不符昵称空均回退 ID | 语义相近；Go 不信任错身份名称，并保证回退数字 ID |
| 欢迎语 | `data/welcome.json` 运行时读取；`Math.random()`；`replace('{0}', nickname)` 只替换首个 | `assets/welcome.json` 逐字节内嵌（126 条、8444 字节、SHA-256 `C3A6731C...DFD59F`）；注入随机源；首个 `{0}` 替换；越界索引回退首条；保留首尾空格 | 数据一致；随机实现与越界保护为 Go 规范 |
| 欢迎回复 | `At + q1.qlogo.cn 头像图片 + 文本` | `At + 文本`，无图片、文件、公网资源 | **明确离线差异**：不访问远程 QQ 头像 |
| 退群名称 | `member.card_old || member.nickname || member.card`；无则 ID | 同优先级，但只使用身份一致的现有事件/可选 `member` 扩展字段；标准最小 notice 无名称则 ID；**不查询已退成员** | 名称优先级保留；名称来源受限，不查询已退成员 |
| 退群文案 | 有名称 `${name}(${id}) 永久的离开了我们`，否则 `${id} 永久的离开了我们`；先 `logger.mark` 再回复 | 同一文案；无日志副作用、无冷却；未知 subtype 不编造原因 | 文案语义一致 |
| 退群回复 | `q1.qlogo.cn 头像 + 文本` | 仅文本，无 At/头像/图片/公网资源 | **明确离线差异**：不访问远程 QQ 头像 |
| 账号隔离 | 无；同一群冷却跨账号共享 | 键含运行时账号；不同账号同群互不抑制 | Go 新增 |
| 并发 | Redis get/set 与发送无同步 | 单进程按键锁；同群并发只一条欢迎；锁对象引用计数回收 | Go 新增；只承诺单进程，不声称跨进程原子 |
| `enabled` | 原版两个 app 都没有显式 `enabled` 检查 | `plugins.settings["logier.welcome"/"logier.exit"].enabled` 默认 true，走 `ConfigView` 分层，每事件重读 | Go 新增统一开关 |
| 测试 | 无自动化 | 126 条 SHA/首尾空格、随机 0/末条/越界、锁回收；身份名称/查询成功/查询失败/错身份、自身/私聊/无关 notice、TTL 29s/30s 边界、账号/群隔离、8 并发一条、读/写/发送失败、分层开关；exit 名称优先级/最小载荷/自身/无冷却/开关；fake WS 断言 At、群号、纯文本、无图片及退群不查询 | Go 验证闭环 |

默认 app 装配 `logier.NewWelcome(logier.WelcomeOptions{})` 与 `logier.NewExit(logier.ExitOptions{})`；`welcome` 声明 `messages`/`storage`，`exit` 只声明 `messages`。fake WS 与真实浏览器证据只证明 Go 侧发送/布局，不证明真实 QQ 或旧 Redis 数据已兼容。

## 6.3 离线问候逐项对照

原版 `apps/Hello.js` 是 10 短语的 `message` 规则，priority 4999；命中后先检查 `GPTconfig.GPTKey`，未配置只记录“未配置GPTKey”并 `return false`，配置后把 `getTimeOfDay()` 与用户原话作为 system/user 消息交给 GPT，再用 `e.reply(content, true)` 回复。`utils/getdate.js` 的 `getTimeOfDay()` 只返回四个时段：0–5 凌晨、6–11 上午、12–17 下午、18–23 晚上。原版没有离线语料，也没有 `enabled` 开关。

| 项目 | 原版 `Hello.js` | 当前 Go 版 `logier.hello` | 判定 |
|---|---|---|---|
| 事件与优先级 | `message`, priority 4999 | `message`, priority 4999 | 一致 |
| 命令正则 | `^(早上好\|晚上好\|早安\|晚安\|早\|睡觉了\|中午好\|午安\|上午好\|下午好)$` | 逐字移植同一锚定 alternation | 一致；无 `#`、无大小写折叠、无尾随文本 |
| 消息结构 | `e.msg` 含 CQ 码，图片/At 混入时整串不命中 | 正则只拼接 text 段，故处理器再次要求整条消息全部为 text 段并整串等于短语 | Go 显式收紧，避免图片/At 借拼接文本命中 |
| 触发条件 | 只检查 GPTKey；未校验账号/群/用户 | 群聊/私聊；账号、用户为正；跳过自身；群聊要求群号为正 | Go 明确边界 |
| 回复内容 | GPT 生成，prompt 带当前时段与用户原话 | 五时段各 4 条原创中文语料，按短语所属时段选择；**不是原版文本** | 离线替代，不能宣称与原版文案/上下文对等 |
| 时段 | 四桶 0–5/6–11/12–17/18–23 | 同一四桶；`noon` 接受上午/下午（原版无中午桶），其余一时段；错位追加“现在是<period>，记得按自己的作息来。” | 时段定义一致；`noon` 容忍与提示为 Go 明示差异 |
| 随机 | GPT 输出，无本地随机 | 注入随机源；越界回退首条 | Go 规范 |
| 回复形态 | `e.reply(content, true)`（引用回复） | 群聊 `At+文本`，私聊纯文本；无图片/头像/网络 | **明确形态差异**：不迁移引用回复；At 为 Go 群聊约定 |
| 失败处理 | GPTKey 缺失静默 `return false`；GPT 请求异常返回 `true` 后静默；内容可能为空 | 无 GPT 调用，无网络失败路径；发送失败返回可诊断错误 | 原版在线失败策略未迁移 |
| 开关 | 无 | `plugins.settings["logier.hello"].enabled` 默认 true，分层每事件重读；缺失/畸形按开启 | Go 新增统一开关 |
| 测试 | 无自动化 | 10 短语、At/私聊、三时刻与 noon、关闭/畸形/群层、非精确/混合段/自身/缺群号、语料与 period 边界、越界随机 | Go 验证闭环 |

默认 app 装配 `logier.NewHello(logier.HelloOptions{})`；只声明 `messages`。这些测试与默认装配只证明 Go 侧规则、语料与发送段，不证明真实 QQ 行为，也不证明与 GPT 版本文案对等。

## 6.4 今日CP逐项对照

原版 `apps/CPmaker.js` 是 4 个别名的 `message` 规则，priority 5000；命中后先取 `new Date().toLocaleDateString('zh-CN')`，从 Redis `Yunzai:logier-plugin:g<group>:<user>_cp` 读状态，再调用 `getRandomWife(e)`（`e.group.getMemberMap()`，排除机器人、请求者与硬编码 `2854196310`，`Math.random()` 抽取）。状态为 `marry/time/isRe`；同日复用，跨日重抽；写出后再读一次。两个名字按 `[^\x00-\x7F\u4e00-\u9fa5\u3000-\u303F\uff00-\uffef]` 清洗、空值 `七娃`、截 6 字符，最后拼接 `https://api.xingzhige.com/API/cp_generate_2/?name1=...&name2=...&data=img` 并只回复远程图片。异常统一记录日志后 `return false`。

| 项目 | 原版 `CPmaker.js` | 当前 Go 版 `logier.cpmaker` | 判定 |
|---|---|---|---|
| 事件与优先级 | `message`, priority 5000 | `message`, priority 5000 | 一致 |
| 命令正则 | `^#?(今日cp\|今日CP\|cp生成\|CP生成)$` | 逐字移植同一锚定 alternation | 一致；可选一个 `#`，两种大小写别名 |
| 场景 | 依赖 `e.group`；私聊实际无法取群成员 | 只处理群聊；私聊固定提示“今日CP只能在群里使用哦~”，不写伪群键 | Go 明确私聊边界 |
| 抽取 | `getMemberMap()`，排除机器人、请求者、硬编码 `2854196310`；`Math.random()` | `GroupMemberLister`，排除机器人/请求者、明确其他群成员、按 ID 去重排序、可注入随机并归一化负数/大数；不携带硬编码排除账号 | 候选过滤与既有 Go 老婆规范一致；不声称候选集合逐项相同 |
| 状态键 | Redis `Yunzai:logier-plugin:g<group>:<user>_cp`，无账号维度 | KVStore `cpmaker:<account>:<group>:<user>` | 键与命名空间不兼容旧数据；账号隔离为 Go 新增 |
| 状态字段 | `marry`（成员对象）、`time`、`isRe` | `version`、`date`、`partner_id`、`partner_name`；只存当日展示快照，对象退群/改名不自动替换 | 只保存卡片所需快照；发送失败重试复用；不迁移旧 Redis 数据 |
| 日期 | `toLocaleDateString('zh-CN')`，如 `2026/11/16` | 本地 `YYYY-MM-DD` | 表达不同，仍是本地日历日；跨日重抽已测试 |
| 同日顺序 | 先查群成员，再比较日期；同日仍会查成员 | 先读同日记录，有效即复用，不查成员 | Go 明确改善；原版查询失败无法复用当天结果 |
| 损坏记录 | 字段缺失/JSON 错误抛异常，捕获后静默 | JSON/未知版本/缺 partner 按无记录修复；存储读写错误分别返回可诊断失败 | Go 更严格区分“无记录”与“存储失败”，并允许修复 |
| 名称清洗 | 白名单 ASCII/CJK/CJK 标点/全角；空值 `七娃`；`slice(0,6)` | 同白名单、同回退、同 6 字符上限；空白也回退；群名片优先 | 语义一致；按 rune 截断与空白回退是 Go 明确细节 |
| 输出 | 远程 `api.xingzhige.com` 图片，只发图片 | 480×640 纯内联 CSS 卡片，群聊 `At+图片`，渲染失败/超 8 MiB 转完整文本 | **明确离线差异**：不调用外部图片接口，不声称图片效果对等 |
| 并发 | 无锁；读—判—查—写与发送无同步 | 账号+群+请求者按键锁覆盖读—判—抽—写，渲染/发送在锁外；引用计数回收 | Go 新增；只承诺单进程，不声称跨进程原子 |
| 开关 | 无 | `plugins.settings["logier.cpmaker"].enabled` 默认 true，分层每事件重读，缺失/畸形按开启 | Go 新增统一开关 |
| 测试 | 无自动化 | 首抽、同日不重查、跨日重抽、跨群成员过滤、无候选、查询失败、读/写失败、发送失败重试复用、损坏/旧版本修复、私聊、关闭/畸形/群层、8 并发只查一次、随机负数/大数、渲染失败文本、名称清洗与卡片字段；fake OneBot WS 图片发送与 >8 MiB 文本降级；真实 Edge `cp-first`/`cp-repeat`/`cp-long-name` 三张 PNG | Go 验证闭环；旧 Redis 与真实 QQ 未验证 |

默认 app 装配 `logier.NewCPMaker(logier.CPMakerOptions{})`；声明 `messages`/`storage`/`render`。浏览器截图与 fake renderer 只证明离线卡片布局和 Go 发送段，不是真实账号证据。batch7 同批复跑 13 张 logier、12 张 deer、5 张 help 共 30/30 PASS；既有 22 张逐字节相同，三张 CP 为 960×1280、732502/732724/735579 B。

## 6.5 塔罗逐项对照

原版 `apps/Tarot.js` 物理 275 行，规则在第 13–26 行：`^#?(塔罗牌|塔罗)(.*)$`、`^#?(占卜)(.*)$`、`^#?(彩虹塔罗牌)(.*)$`，`priority: 5000`、`event: 'message'`，无 `enabled` 配置。第 78 行顶层 `await readAndParseJSON('../data/tarot.json')`；单牌与三牌分别在第 80–219、221–274 行，彩虹在第 60–75 行。`data/tarot.json` 为 98,786 B、CRLF、SHA-256 `711167637582B280DEB40437F839ED734DA0D6A76544E7FB124D36B64B0320BD`，含 78 张、`version` 1.2。

| 项目 | 原版 `Tarot.js` | 当前 Go `logier.tarot` | 判定 |
|---|---|---|---|
| 命令与优先级 | 上述三条规则、`priority 5000`、仅 `message` | `tarot_single`/`tarot_three`/`tarot_rainbow` 三条规则逐字移植，`priority 5000`，仅 message | 一致 |
| 单牌抽取 | `Object.keys` 取全部 78 键，`Math.floor(Math.random()*keys.length)` 一次；再 `Math.random()` 二选一正/逆 | `drawOne(78)` 一次有界随机，再独立一次 0/1 定朝向；负数/大数归一化，不取 `abs` | 同语义；Go 显式两次随机步骤 |
| 三牌抽取 | `do…while (randomCards.includes(randomCard))` 循环重抽直到三张对象不重复；三张各自 `Math.random()<0.5` 定朝向 | 三次部分 Fisher-Yates，从 78 张中无放回取 0/1/2，再逐张独立 0/1；固定 6 次随机调用、不重试 | **有意替换重抽循环**：结果同样无重复，但随机调用次数与顺序不同；不宣称逐调用一致 |
| 彩虹抽取 | 过滤键 `0..21`，随机取一；消息里同时给正/逆两段文本 | 只从 0..21 抽，正/逆独立定；卡片按 `(id*16+8)%360` 生成 HSL 深色渐变 | 牌池一致；Go 新增色相视觉编码 |
| 牌面数据 | 78 张 `name_cn`/`name_en`/`type`/`pic`/`meaning.up/down`/`info.description/reverseDescription` | 逐字节内嵌同一份 `assets/tarot.json`；加载时校验版本、键完整、0..21 大阿尔卡那、22..77 四花色、十类必填字段 | 数据一致；Go 增加损坏表拒绝 |
| 问题文本 | 单牌/三牌把 `e.msg` 去掉前缀后的内容交给 GPT；未配置 GPTKey 时只提示“配置后可用 AI 占卜”，仍抽牌 | 剥四条前缀、压平空白、取 60 rune 摘要，仅展示；不调用 GPT | GPT 未迁移；Go 明确本地摘要边界 |
| 预备回复与撤回 | 单牌、三牌先 `e.reply(..., true, { recallMsg: 10 })` 发“正在为您抽塔罗牌/正在为您抽三张塔罗牌…”，配置 GPTKey 时改发“大占卜家正在为您占卜…”；彩虹不发预备消息 | 不发预备回复、不撤回，直接渲染并发送结果 | **明确未迁移**；不为复刻撤回扩充 SDK |
| 单牌输出 | 远程 Gitee 牌面 + 远程 HarmonyOS 字体 + Puppeteer，竖排 `.content` 与右侧图片，`fullPage` 截图 | 640 px 纯内联 CSS 卡片，系统字体，无图片/远程字体/脚本；描述、牌义、问题、页脚同页 | **明确离线差异**；不宣称牌面或排版对等 |
| 三牌输出 | `common.makeForwardMsg` 合并三条图文（每条含远程牌面），标题 `<昵称>的<问题>占卜` | 三张独立 640 px 卡片依次发送；每页 `n/3`，正文附普通用户文案“本次抽取三张不同的牌，每张分别解读”，formations/迁移说明只留在源码对照 | 交付形态有意不同；不复刻合并转发，不把开发说明写进卡片 |
| 彩虹输出 | 一条文本 + `resources/nijitarot/<id>.webp` 本地图片 | 单张彩虹卡片（大阿尔卡那 0–21、Hue 色相）或完整文本回退 | 本地 webp 未核验、未使用 |
| 远程依赖 | `gitee.com/logier/logier-plugin/.../*.webp`、`dd.atxrom.com/.../HarmonyOS.woff2`、Puppeteer、可选 GPT | 全部未迁移；无 `http(s)`、无 `url()`、无外部字体、无浏览器依赖 | 离线规范；原版 22 张 webp 未核验 |
| `formations` | `Tarot.js` 全文未引用 `formations`；三牌没有“过去/现在/未来”定名 | 不读取该表，不宣称牌阵 | 三向结论：数据表存在但未被原版使用 |
| 正则边界 | JS `$` 允许 `塔罗\n`/`塔罗牌\n`/`占卜\n`/`彩虹塔罗牌\n` 命中 | RE2 `$` 不匹配末尾换行；已测试登记，不加第二规则掩盖 | 明示差异 |
| 渲染失败 | `try/catch` 只 `logger.error`，不回复；三牌合并转发失败也抛出 | 先渲染全部页，任一页无 renderer/失败/>8 MiB 时整段文本回退；群聊仅第一页 At，私聊无 At | Go 新增完整降级，不发送半套图 |
| 卡片数据校验 | 无 | `tarotPageData` 三种页型；`tarotPageHeight` 含 46 px 注记与注记行高；几何断言卡片在视口内、无滚动溢出、字段不裁切、正文早于说明、说明早于页脚 | Go 验证闭环 |
| 验证边界 | 无自动化；依赖在线服务 | 78×2 朝向配对、三牌无放回/固定 6 次随机/独立朝向、彩虹 0..21、三页发送、任意页失败整段回退、fake OneBot + fake `/v1/render`、真实 Edge 11 张塔罗 PNG 与 11/11 几何（含混合正逆位与彩虹 0）；无真实 QQ 证据 | fake WS + 真实浏览器，不是真实账号 |

Go/JS 末尾换行差异同样适用于塔罗四条命令：`塔罗\n`、`塔罗牌\n`、`占卜\n`、`彩虹塔罗牌\n` 在 Go 不触发。测试用多空格压平问题文本，不使用末尾换行夹具。

## 6.6 自定义图片命令逐项对照

原版 `apps/CustomApi.js` 的 `FunctionName` 是配置里的字符串，插件把它拼成正则、handler 用 `^keyword$` 整条匹配；每次命中再从 `imageUrls` 经 `utils/getdate.js` 的 `getRandomUrl` 取一张远程图。Go 的 `logier.customapi` 不读这两项配置，只接受“字面命令 + 本地图库分类”，因此对照结论是**部分迁移**，不是等价替换。

| 项目 | 原版 `CustomApi.js` | 当前 Go `logier.customapi` | 判定 |
|---|---|---|---|
| 命令来源 | 配置 `CustomApi.CustomApi[].FunctionName`，拼成正则 | 配置 `commands[].command`，不拼正则，按完整文字精确比较 | 有意收窄：正则元字符不再有特殊含义 |
| 匹配 | `^keyword$`；关键字本身可含正则元字符 | 整条消息文字与 `command` 相等；`a.b`/`A+B` 当字面；前后空格/尾随文本/大小写差异都不命中 | 语义从“配置即正则”改为“字面命令” |
| 素材 | `imageUrls` + `getRandomUrl`，远程 HTTP 图 | `category` → 本地图库快照随机取一张，重建最小 `base64://` image | **明确离线差异**；远程图源/下载器未迁移 |
| 配置边界 | 无预算/字段校验 | 原始 JSON ≤32 KiB、≤32 条、command/category 各 1..64 rune；拒绝首尾空白/控制字符/空字段/错误类型/重复命令/未知或重复字段/保留命令 `#图片指令`/trailing JSON；`[]` 清空；任一不合规整份失效 | Go 新增加固 |
| 分层与开关 | 实例级配置；无 Go 侧 `enabled` | `plugins.settings.logier.customapi` defaults/user/groups 浅覆盖，`commands` 整字段替换；`enabled` 仅 JSON boolean 生效，畸形保持默认 true，`null` 为 false | 分层与其它切片一致；`null` 语义已测试登记 |
| 与内置命令重名 | 原版无此概念：同一文字被多个插件规则命中时会各自回复 | 普通装配注入 `Manager.MessagePatternClaims`，以已注册、Pattern 非空的 `message` 规则判定；命中则 `sdk.Next` 静默让行，不调 provider、不额外回“冲突”；`#图片指令` 自身固定在判定之前 | Go 新增；`priority 5000`/注册顺序只排序，`sdk.Stop` 只停当前插件，都不能防重复回复 |
| 单条消息的读取次数 | 每次命中读实例配置并取一次图 | 每条消息只读一次 `c.Config` 得到值快照，每个事件最多一次 provider 调用 | Go 明确单次快照语义 |
| 输出边界 | 直接把远程 URL 交给协议端 | 只接受内联 `base64://`，完整解码后重建仅含 `file` 的图片段 | 与 emojihub/poke 同一套边界 |
| 失败语义 | 远程失败时依赖框架默认行为 | 缺分类“该图片指令的素材分类暂无可用图片。”；provider 失败/非法“图片指令获取失败，请稍后重试。”；取消不发；发送错误原样返回 | Go 固定可诊断文本 |
| 目录 | 无 | 保留 `#图片指令`，回复只列当前层可服务命令（≤32 行）与“共 N 条”，四种空态分开（无配置/无素材/全部重名/重名+缺素材混合），不泄露路径/分类名/文件名；固定目录命令在保留判定之前处理 | Go 新增 |
| 帮助 | 原版帮助是静态 20 条，不含自定义命令 | “表情包”组新增条目，仅当切片运行、当前层 enabled 且确有可服务命令时展示 | Go 新增窄判定 |
| 验证边界 | 无自动化 | 13 类配置边界、精确/近失配、分层整字段替换、单条只读一次、字节保真、非内联拒绝、缺分类/失败/取消/发送错误、目录有界有序与三方一致；普通 YAML→app.New→fake OneBot 逐字节；真实 Edge 帮助 8/8 | fake WS + 真实 Edge，不是真实账号 |

## 7. 旧 Redis 键与迁移事实

原版键为：

- `Yunzai:logier-plugin:<user_id>_jrys`
- `Yunzai:logier-plugin:<user_id>_sign`
- `Yunzai:logier-plugin:group<group_id>_sign`
- `Yunzai:logier-plugin:<group_id>_<user_id>_marry`
- `Yunzai:logier-plugin:<user_id>_suangua`
- `Yz:newcomers:<group_id>`（welcome 30s 冷却；无账号维度）

当前 Go 版经 `KVStore` 再套 `yzgo:<plugin>:v1` 插件命名空间，插件内键为：

- `fortune:<account>:<user>`
- `sign:user:<account>:<user>`
- `sign:group:<account>:<group>`
- `marry:<account>:<group>:<user>`
- `suangua:<account>:<user>`
- `welcome:<account>:<group>`（TTL 30s）

两者的键、JSON 字段和账号维度均不同。**当前没有旧数据迁移，也不会自动读取上述原版键。** 是否迁移、如何确定 `<account>`、何时切换与如何回滚均尚未决定；本轮没有读取或修改真实旧数据。表情包仓库与 exit 无持久状态，旧键不在迁移范围；welcome 的 `Yz:newcomers:*` 旧冷却也不读取。

## 8. 既有明确 Go 规范（本轮保留）

以下行为已经由此前需求、实现文档或测试明确固定，不能因“命令一致”而宣称与原版完全对等，也不能在本轮静默撤销：

1. 账号隔离；同账号同用户跨群与群私聊共享运势/签到/算卦个人状态，私聊不写群榜；今日老婆按账号+群+请求者隔离，私聊不读写。
2. 签到累计天数、当日增量回显；确定性同分排序（好感降序、用户 ID 升序）。
3. 悔签尽量避开当前签；同账号同用户状态变更互斥，锁对象有界回收；今日老婆同账号+群+请求者状态变更互斥，锁对象有界回收；算卦同账号+用户完整读—判—抽—写互斥，锁对象有界回收。
4. 内置离线签文/寄语/婚礼诗词/64 卦数据、模板无公网资源、`html/template` 安全绑定、渲染失败与超限文本降级；今日老婆默认不请求 QQ 头像或远程字体；算卦默认不请求远程装饰图或 HarmonyOS 字体。
5. 个人记录失败仍报告存储不可用；群榜读写失败降级为“群排名暂不可用”，恢复重试幂等；今日老婆查询/存储失败与损坏状态均有友好提示且不写虚假成功记录；算卦存储失败不宣称已保存。
6. 同日今日老婆记录优先复用，不依赖群成员查询成功；这是相对原版的明确改善。
7. 默认业务插件与 `DisableBuiltinPlugins` 隔离基准规则集，以及能力白名单“缺能力即注册失败”。
8. 表情包仓库只发送 provider 返回的合法 `base64://` 内联图片；默认无素材时明确回复“素材暂不可用”，不用占位图冒充已迁移图库；显式配置 `plugins.emoji_library_root` 时使用本地只读快照，配置 `emoji_library_roots` 后按账号选择快照且显式空账号不借图，缺分类有专门文本；自定义路径同样受黑名单约束；不把远程 URL 直接交给协议端。
9. 算卦问题文本正确剥离四种命令前缀，超过 120 字符截断，不持久化问题正文；卡片必须完整展示卦象与状态，不能只发装饰图。
10. 自定义图片命令是“字面命令 + 本地图库分类”，不是配置即正则：整条消息精确比较，`commands` 有字节/条数/字段预算，畸形配置整份失效而不是部分生效，命中后只取一次 provider 图并重建最小内联段，`#图片指令` 目录与帮助可见性都只列真的可服务命令。
11. 自定义图片命令与现有内置消息命令重名时，由普通装配注入的 `MessagePatternClaims` 让 customapi 静默 `sdk.Next`：同一消息只保留内置回复，不调 provider、不发第二条“冲突”说明；目录与帮助同步过滤，并且不把 `priority 5000` 或注册顺序当作防冲突手段。

## 9. 三向结论

### 9.1 与原版一致的行为

- 今日运势、签到、今日老婆、算卦的命令正则与指定原版文件逐项一致；算卦仅登记 JS/Go 末尾换行差异。
- 算卦 64 卦数据逐字节一致（34966 字节、SHA-256 相同），保留卦次、名称、卦爻、诗词、解释字段。
- 算卦同日复用、悔卦每日一次、无历史首次悔卦消耗额度、跨日悔卦按新日且不消耗、悔卦可抽到同一卦的最终状态契约与原版一致。
- 表情包仓库 23 条规则的顺序、别名、大小写与首个匹配优先一致；`EmojiIndex.json` 21 个分类顺序与内容一致（首 `3bk`、末 `龙图`）。
- 表情包群专属黑名单优先于 `default`、私聊使用 `default`、指定分类/通用仓库/自定义三条路径与原版对应；通用随机排除禁用分类。

### 9.2 有意采用的 Go 行为

- 算卦状态按账号+用户隔离，键名、JSON 字段与旧 Redis 不同；只存 `date`/`index`/`re_drawn`，不保存问题正文。
- 无历史首次悔卦 Go 只抽 1 次（原版先占位再重抽 2 次），最终“新卦 + 已消耗额度”等价；同日普通算卦不重写同值记录。
- 算卦剥离四种命令前缀（修复原版悔卦漏剥）、长问题 120 字符截断、完整卦象卡片（修复原版只截随机装饰图）、渲染失败/超 8 MiB 全文降级、单次回复无预备消息与 10 秒撤回。
- 表情包仓库默认 provider 不访问公网、不生成占位图；自定义路径先检查黑名单（修复原版绕过）；provider 错误/空段/非图片/空 `file` 统一友好文本；配置每事件重读。可选本地图库的 manifest、预算、根约束与重启语义由 Go 定义，原版无对应契约；账号映射在 `app.New` 一次装配、每事件只按 `SelfID` 选择，显式空账号得到权威无素材文本。
- 表情包仓库的通用仓库在稀疏 provider 下与实际含图分类相交，`default` 不混入原版 21 类池；旧无清单 provider 保持 21 类兼容行为。
- 自定义图片命令把原版“配置字符串拼正则 + 远程 `imageUrls`”改为“有界字面命令 + 本地图库分类”，并新增 `#图片指令` 目录、帮助可见性窄判定与固定失败文本；这些是 Go 规范，不是原版行为。
- 既有的账号隔离、确定性签到排名、今日老婆同日复用优先、离线资源、安全模板、并发保护与失败降级继续保留。

### 9.3 仍未实现或验证的行为

- 没有运行原版 Node 插件做输入/输出黄金差分；Node 核心与其他 logier app 未完成同等源码对照。
- 没有读取或迁移真实旧 Redis；没有确定账号映射、切换、校验与回滚方案。
- 表情包仓库没有随附真实离线图片素材，也没有接入远程 `BASE_URL`/`EmojiPath`；默认只发“素材暂不可用”。`plugins.emoji_library_root` 与 `plugins.emoji_library_roots` 只提供本地只读快照入口，fixture/fake provider 成功不等于真实 21 类图库迁移，也没有“真实账号 + 真实素材”的证据；双账号隔离仅由临时库 A/B 证明。
- 原版 `Config.CustomeEmoji`、`EmojiPath`、`SendPicRandom`、`Emojiindexs` 未迁移；不读取旧实例配置。
- 自定义图片命令不读取旧 `FunctionName`/`imageUrls`，也没有远程图源、下载器或运行期写文件；目录与帮助只证明 Go 侧输出，不证明旧 QQ 群实际能看到什么。
- 真实 QQ 的卡片展示、发送结果、消息撤回表现与账号侧字体效果没有证据。
- 浏览器出站回归只统计 HTTP/WS 握手到达次数，不等于完整 WS 会话；未验证 WebRTC/Direct Sockets/QUIC/WebTransport 等非 HTTP 代理通道，不能宣称全协议网络隔离。
- 原版的预备回复、10 秒撤回、`toLocaleDateString('zh-CN')` 展示格式与随机装饰图未复刻，属于已登记差异而非本轮缺陷。

## 10. 尚未决定的兼容差异

以下事项需要另行明确决策，本轮只登记，不改行为：

1. 无历史记录首次悔签是否继续保留 Go 版“不消耗额度”，还是改为原版“立即消耗额度”。
2. 是否提供旧 Redis 数据迁移，以及账号映射、切换、校验和回滚方案。
3. 是否复刻原版预备回复、10 秒撤回、逐字文案与 `toLocaleDateString('zh-CN')` 展示格式。
4. 若未来要求严格原版排名，应另行决定是否提供兼容模式；当前按用户 ID 破同分是既有明确规范，不作为本轮缺陷回滚。
5. 今日老婆是否复刻原版历史排除账号 `2854196310`，以及是否恢复“先查群成员再判断同日”的原版顺序；当前明确选择“同日复用优先、不携带历史账号规则”。
6. 今日老婆是否恢复远程头像/字体与竖排诗词卡片；当前按离线、安全模板和可读字段规范实现。
7. 算卦是否复刻原版“只截随机装饰图”的卡片形态；当前明确选择完整卦象卡片，不复刻原版截图目标错误。
8. 算卦是否恢复预备消息与 10 秒撤回、是否改用原版“今日已算卦”文案；当前为单次回复与“今日首卦/今日已算卦，卦象保持不变”等状态文案。
9. 表情包仓库是否随附/迁移真实 21 类素材或恢复远程 `BASE_URL`；当前只提供可选本地 manifest 快照，默认无素材。若接入真实素材，必须另行定义授权、来源、按账号隔离与更新流程，不能把远程 URL 直接交给协议端，也不能把临时夹具写成已迁移。
10. 表情包仓库是否恢复旧字段 `Emojiindexs`/`CustomeEmoji`/`EmojiPath`/`SendPicRandom` 的读取；当前明确不读取旧实例配置，只使用 `custom_rate`/`blacklist[].categories`/`enabled`。
11. 自定义图片命令是否恢复 `FunctionName` 正则语义与 `imageUrls` 远程图源；当前只做字面命令 + 本地图库分类，且不读取旧 `FunctionName`/`imageUrls`。
12. 入群欢迎是否恢复远程 QQ 头像或旧 `Yz:newcomers:*` 冷却；当前离线文本、账号隔离 KVStore 冷却，且不读取旧键。
13. 退群通知是否恢复远程 QQ 头像、是否直接从已退成员查询名称；当前纯文本，只用身份一致的现有 notice/可选 `member` 字段，标准最小载荷回退数字 ID。

## 11. 仍未由本文证明的事项

本文只做静态源码核对。证据必须分级，不能互相替代：

- **静态源码核对**：本文九份原版 app（含 `CustomApi.js`）、`help.js`/`Help` 主题、`getdate.js` 与四份数据文件（含 `welcome.json`）；证明规则/字段/分支的来源，不证明运行时行为。
- **fake OneBot WS**：`suangua_e2e_test.go`、`emojihub_e2e_test.go`、`customapi_e2e_test.go`、`notice_e2e_test.go` 等证明插件回复与失败文本；不是真实 QQ 证据。
- **真实浏览器**：`TestCaptureLogierRenderRequests` 从实际插件处理器导出十份 HTML，`TestCaptureHelpRenderRequests` 导出八份帮助 HTML；`TestChromedpSmoke` 用真实 `go-render` + 本机 Edge 生成 PNG（Batch 9 为 logier 24 + deer 12 + help 6 = 42/42；Batch 10 只重跑 help 8/8）；证明页面渲染与尺寸，不是真实账号证据。Batch 13 重新导出旧 8 例与账号 7 场景请求（`help-render-requests-batch13.json`、`help-account-render-requests-batch13.json`），但本机六处 Edge/Chrome 路径全部缺失，未新增账号无素材 PNG/几何，不能把旧 `help-normal` 图当作修复后证据。
- **真实账号**：没有。

具体未证明项：

- 没有运行原版 Node 插件做输入/输出黄金差分。
- 没有读取真实 Redis、账号配置、日志、缓存或密钥，也没有操作真实账号与生产数据。
- 真实 QQ 的卡片展示、消息撤回表现与发送结果不属于本文证据。
- 浏览器出站测试的 HTTP/WS 到达计数不等于完整协议会话；现有出站测试不证明全协议网络隔离。

## 12. 2026-11-17 签到卡与帮助菜单原版样式还原

本轮按用户提供的两张原插件截图重做 Go 侧模板，优先复用原版 `resources` 素材；用户明确解除了旧的“不重做主题”限制，允许修改签到/帮助模板、CSS 与本地资源。以下坐标与尺寸来自原版 `apps/Sign.js`、`resources/help/index.html`、`index.css`、`theme/default/config.js`、`HelpTheme.js` 与本机素材实测。

### 12.1 签到卡

| 项目 | 原版依据 | 当前 Go 版 |
| --- | --- | --- |
| 卡面 | `#main` 800 px、白色、12 px 圆角、`0 4 12 rgba(0,0,0,.1)` 阴影、`overflow:hidden` | `sign_card.go`：800 px、同圆角/阴影、白底、纵向 flex |
| 头栏 | 135° `#f0f8ff`→`#cce7ff` 渐变、20 px 内边距、80 px 圆形头像、`margin-right:20px` | 同渐变/内边距/80 px 圆形头像；头像为昵称首字本地占位，不请求 `q1.qlogo.cn` |
| 问候与昵称 | `getTimeOfDay()+"好！"`、昵称，1.2 rem/19 px 粗体 `#0078d7`；签运行 1rem `#555` | `signGreeting` 五时段问候 + 蓝色粗体昵称；首签“好感度+N”，重复“今日已签到，今日已获得 +N 好感” |
| 日期 | 居中 20 px 粗体 `toLocaleDateString('zh-CN')` | 居中 20 px 粗体 `2006/01/02`，与参考图 `2026/11/17` 形式一致 |
| 插画 | 100% 宽、10 px 圆角、`margin:10px 0`；原版走 11 个远程随机图源 | 760×428、10 px 圆角，`//go:embed assets/sign-illustration.jpg`（原版本地 `gallery/114388636.webp` 转码）；不再有远程图源 |
| 寄语 | 居中、斜体、`#777`、15 px 上边距；原版请求 `v1.hitokoto.cn` | 居中灰色斜体，CSS 伪元素加引号；使用内置离线寄语池 |
| 底栏 | `#f8f9fa`、20 px 内边距、1 px `#eee` 上边框、居中 `#555`；数值 `bold #0078d7` | 同底栏；`当前好感度：X`，群聊追加 `，当前群排名：第Y位`；私聊/排名不可用只显示好感 |
| 高度 | Puppeteer 截 `#main` 元素，高度随内容 | 短昵称 720 CSS px、超过 20 rune 的长昵称 780 px；`#ready{height:100vh;min-height:720px}`，页脚绝对贴底，不靠 1433 px 旧断言挤压版式 |

重复签到、私聊无群排名、长昵称换行都沿用真实业务数据；没有把参考图里的数值写死。截图中的头像首字、日期、好感/排名均来自 fixture 的真实 `signRecord`/`signBoard`。

### 12.2 帮助菜单

| 项目 | 原版依据 | 当前 Go 版 |
| --- | --- | --- |
| 宽度 | `body` 830 px；3 列 × 265 px + 30 = 825 px（`min(2500,max(800,...))`） | 825 px |
| 背景 | `body` 背景 `theme/default/bg.jpg`；`.container` 背景 `theme/default/main-01.png`，top、`100% auto` | `help-bg.jpg`（825×1400，原图浅蓝冰面顶部裁切）铺满 `body`；`help-main.png`（825×1167，原 `main.webp` 底部 267 px alpha 渐隐）作为 `.container` 顶部图，`background-size:100% auto`；底部另有 120 px 渐变收口，避免角色图与底纹硬接缝 |
| 标题 | `.head-box` margin 60 px 0 0、title 50 px、label 16 px、白字黑阴影 | 同 margin/字号/阴影；标题使用当前项目 `音无帮助`，副标题 `Otonashi · 离线功能菜单` |
| 面板 | `.cont-box` 15 px 圆角、`rgba(6,21,31,.5)`、`blur(3px)`、`0 5px 10px rgba(0,0,0,.15)`、`overflow:hidden` | 同圆角/底色/模糊/阴影/裁切 |
| 分组头 | `.help-group` 18 px 粗体 `#ceb78b`、`padding:15px 15px 10px 20px`、`rgba(6,21,31,.4)` | 同字号/颜色/内边距/底色 |
| 表格 | `.help-table` 白字、`table-layout:fixed`；`td` 14 px、`padding:12px 0 12px 50px`、奇偶行 `.2`/`.35`、1 px 内阴影分隔 | 三列 `table` 布局，同内边距/奇偶行/分隔线；标题 16 px/24 px `#ceb78b`，说明 13 px/18 px `#eee`，各两行截断 |
| 图标 | `icon.png` sprite 500 px、40×40、`left:6 top:12`、`scale(.85)`；x=`(n-1)%10`、y=`(n-1)/10`、位置 `-x*50/-y*50` | `//go:embed assets/help-icon.png`（原 1000×1100 sprite 顶部 1000×1000 裁切后 500×500），同 sprite 公式与 `50px` 单元 |
| 列数 | 默认 `colCount 3`、`colWidth 265`；每 `colCount` 换行并补空 td | 固定三列，三列行高由 `helpRowHeight` 按标题 12 字/行、说明 15 字/行、2 行截断估算；空位补空 td |
| 分页 | 原版按 JSON 静态条目一次渲染，主题无分页 | Go 保持有界分页：每页最多 6 组、12 个三列行、1500 CSS px；组不拆分；页脚 `n/m`。默认 5 组/17 项/7 行、1278 px 单页 |
| 页脚 | 原版 `QQ群...` + `Yunzai-Bot v3.1.3 & 鸢尾花插件 1.2.2` 白字 | `Otonashi · 音无` + `Otonashi v0.1.0 · n/m`；保留白字、居中、背景透出与黑色文字阴影 |

帮助内容仍由实际注册且当前账号/群可用的插件生成：`HelpAvailability.Active` 按运行状态和分层 `enabled` 过滤；`GroupOnly`（今日老婆、今日CP、鹿榜/戒鹿榜、入群、退群）在私聊不显示；`#图片指令` 只在 customapi 运行、当前层启用、确有可服务命令且未与内置命令冲突时显示；未迁移的天气/定时图/保存表情包不出现。账号图库三态（无默认素材、本地图库、当前账号显式无素材）文案继续由 `EmojiMaterialForAccount` 逐事件选择。

### 12.3 素材与离线边界

- 内嵌素材：`sign-illustration.jpg`（760×428，40,248 B）、`help-main.png`（825×1167，1,960,295 B，alpha 渐隐）、`help-bg.jpg`（825×1400，64,113 B）、`help-icon.png`（500×500，303,504 B）。
- 四张素材全部 `//go:embed` 后转成 `data:` URI：签到插画走 `template.URL`，帮助的三处背景/图标走 `template.CSS`；`html/template` 不会再把 `data:` 改写成 `#ZgotmplZ`。
- 生成 HTML 不含 `http://`/`https://`/`url(file:)`/`url(../)`/`url(/`；go-render 仍以 `-allow-network=false` 启动。没有新增远程 GPT、远程字体、远程图片或页面公网访问。
- 帮助请求体（含三张 data URI）约 3.11 MB，低于 go-render 默认 4 MiB 请求上限；单张输出 PNG 均 < 8 MiB。

### 12.4 真实浏览器验证与仍存差异

- 真实 `go-render`（本机 Edge 157.0.4341.46，`127.0.0.1:18081`，`-allow-network=false`）逐例 `POST /v1/render` 全部 200：签到 4 张（正常/重复/私聊/长昵称，800×720/780 CSS，2x PNG），帮助 7 张（正常/图库/空/长/上限两页/图库指令），账号帮助 5 张（10/11 图库、12 显式空、13 无默认未映射、12 空菜单）。输出目录 `[workspace]\音无\verification-logs\style-20261117\cards`。
- 逐张目视：签到头栏、头像、蓝色问候/昵称、日期、插画圆角、斜体寄语、浅灰底栏与数值蓝色均完整；重复行、私聊只显示好感、长昵称两行均未裁切。帮助标题/副标题、深色面板、金色分组与命令、白色说明、40 px 图标、三列、页脚 `n/m` 均在卡内；长目录第 2 页页脚完整。
- **缺项**：参考签到图的“两名和服少女红伞樱花”插画未在原版本地 `resources` 找到；原版该位置走 11 个远程随机图源，本地 `gallery` 只有三张图（`114388636.webp`、`92095127.webp`、`Vmake-1708332702.jpg`），本轮使用原版默认 `114388636.webp`，不能宣称与参考插画完全一致。
- **缺项**：参考头像为真实 QQ 头像，本轮不请求 `q1.qlogo.cn`，用昵称首字圆形占位；这是离线边界下的明确替代。
- **缺项**：原版商业字体 HYWH-65W / NZBZ 未内嵌（体积与许可未决），标题/昵称用系统粗体 + 阴影近似。
- **差异**：帮助角色图用原版 `main.webp` 转 PNG 并做底部 alpha 渐隐，原版主题的渐隐/裁切细节无法从 webp 完全还原；页脚白字在浅色区域仍依赖较强文字阴影，对比度低于深色面板。
- **未迁移**：原版 `HelpTheme.js` 的 DIY/实例 `helpCfg`/`helpList`、主题切换与远程头像仍不在 Go 版；当前只迁移默认主题的版式与本地素材。
- 浏览器截图只证明离线模板在本机 Edge 中的布局，不是真实 QQ 客户端展示证据；本轮没有向 QQ 发送新版卡片。
