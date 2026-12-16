# logier 剩余功能迁移清单（2026-11-16）

- 基线：Batch 1 `df26e5e`、Batch 2 `411b5be`、B2 帮助 `5587e49`；本轮接续 HEAD `45494ec`，Batch 1 `56a2af8`、Batch 2 `5ee2ff2`，本文件随 Batch 3 提交。2026-11-17 Batch 9（`2f8e65a`、`7f2853a` 与本提交）增补可选本地图库入口、塔罗文案与 11 张/6 张浏览器证据，app 计数保持 12/13。2026-11-17 Batch 10（`491d142`、`1d42f95` 与 Batch 3 提交）新增 `logier.customapi`（有界自定义图片命令，素材仅来自本地图库），app 计数改为 13 个切片 / 12 个未迁移 app，帮助菜单增加“#图片指令”条目。2026-11-17 Batch 13（`1933725`、`d8e69b4` 与 Batch 3 提交）把账号帮助拆为旧默认/账号图库/账号无素材三态，计数保持 13 个切片 / 12 个未迁移 app。
- 原版只读根：`[workspace]\音无\音无\mysy2\mysy2\home\SERVER2\TRSS_AllBot\TRSS-Yunzai\plugins\logier-plugin`
- 盘点范围：`apps/` 下 25 个 `.js` app 文件与 `apps/Help/` 静态帮助主题；共享依赖 `utils/getdate.js`、`data/`、`config/`、`model/setting.js` 单独标注。
- 计数来源：`2026-11-13/go-rewrite-blueprint/work/usage-by-directory.json` 中 `logier-plugin` 的 790 条**普通规则完成记录**。
- 重要边界：本轮没有读取真实 `config/`、`.env`、账号、Redis 或运行日志，因此**所有 app 的真实启用状态均未确认**。聚合计数只覆盖普通规则完成，通知、定时任务、空正则被动监听不会出现在其中；**未命中日志不能作为退役依据**。计数也不证明业务成功，只用于 B2 排序。

## 1. 总览

| 分类 | 数量 | 说明 |
|---|---|---|
| 原版 app 文件 | 25 | 另有 `apps/Help/` 帮助主题目录 |
| 已有 Go 切片 | 13 | `logier.jrys`、`logier.sign`、`logier.marry`、`logier.poke`、`logier.suangua`、`logier.emojihub`、`logier.hello`、`logier.cpmaker`、`logier.customapi`、`logier.tarot`、`logier.help`、`logier.welcome`、`logier.exit` |
| 其中完整迁移 | 4 | 运势、签到、今日老婆、算卦；均保留已登记兼容差异 |
| 其中部分迁移 | 9 | 戳一戳 GPT/在线图源未接线（默认根与按账号本地图库已接线）；表情包仓库默认无随包离线素材（默认根/账号映射 manifest 快照已接线）；离线问候只有 Go 原创语料、GPT 文案未迁移；今日CP 用离线卡片替代远程图片接口；自定义图片命令改为有界字面命令 + 本地图库分类，旧 `FunctionName` 正则与 `imageUrls` 远程图源未迁移；塔罗用离线三模式卡片替代 GPT/远程牌面/Puppeteer，未复刻预备回复与撤回、三牌合并转发和彩虹本地插画；帮助菜单未迁移主题/DIY 配置；入群欢迎去掉远程头像并新增账号隔离；退群通知去掉远程头像、名称来源受限且不查询已退成员 |
| 尚未迁移 | 12 | 见 §2 |
| B2 本轮新增 | 4 | `logier.suangua`（priority 34，messages+storage+render）、`logier.emojihub`（priority 35，仅 messages）、`logier.hello`（priority 4999，仅 messages）、`logier.cpmaker`（priority 5000，messages+storage+render）；帮助/进退群按各自批次登记 |
| Batch 8 新增 | 1 | `logier.tarot`（priority 5000，messages+render，无 storage；单牌/三牌/彩虹三模式，离线三页/文本回退） |
| Batch 10 新增 | 1 | `logier.customapi`（priority 5000，仅 messages；`commands` ≤32 KiB/≤32 条、command/category 各 1..64 rune、保留命令 `#图片指令`、`[]` 清空、畸形整份失效；每条命中只取一次本地图库快照并重建最小内联图片；普通 app 的 `plugins.settings.logier.customapi` 段与 bench 纯路径都只注册一个切片）；Batch 11 起普通装配注入 `Manager.MessagePatternClaims`，配置字面若与现有已注册 `message` 命令重名则静默让行，目录/帮助同步过滤并把空态扩为四种 |

790 条完成记录的分布：戳一戳 600、今日运势 107、今日签到 43、今日老婆 35、算一卦 4、表情包仓库 1。没有其他 logier 方法名。

**不能由本清单得出的结论**：不能因为 `logier.hello`、`logier.cpmaker`、`logier.tarot`、`logier.help`、`logier.welcome`、`logier.exit`、`logier.customapi` 落地就宣布整个 logier 或整个 B2 完成；12 个 app 仍未迁移，多个切片仍缺真实素材或保留已登记差异。`logier.customapi` 只覆盖“字面命令 + 本地图库分类”这一离线子集，旧 `CustomApi.js` 的 `FunctionName` 正则拼接与 `imageUrls` 远程图源都未迁移。

## 2. 逐项清单

| 源码 | 规则/任务 | 依赖 | 观测证据 | 当前状态 | 后续建议 |
|---|---|---|---|---|---|
| `apps/Jrys.js` | `^#?(今日运势|运势)$`；`^#?(悔签|重新抽取运势)$` | Redis、签池 data、Puppeteer、远程 HarmonyOS 字体/图片 | 107；启用状态未确认 | 已迁移 `logier.jrys`；首次悔签额度、回复流程、旧键等差异已登记 | 兼容差异另行决策；补真实账号证据 |
| `apps/Sign.js` | `^#?(今日)?(签到|打卡)$` | `hitokoto.cn`、Redis、Puppeteer、QQ 头像 | 43；启用状态未确认 | 已迁移 `logier.sign`；同分排名与私聊群榜差异已登记 | 同上；旧数据迁移未决 |
| `apps/marry.js` | `^(#|/)?(今日老婆|marry)$`；`休妻/悔婚` 规则被注释 | Redis、群成员列表、QQ 头像、远程字体、Puppeteer | 35；启用状态未确认 | 已迁移 `logier.marry`；同日复用优先、不携带硬编码排除账号 | 是否复刻原版顺序/卡片另行决策 |
| `apps/Poke.js` | `notice.group.poke` 事件 | GPT、表情图源、`model/setting.js` | 600；启用状态未确认 | **部分迁移** `logier.poke`：目标过滤、文本/表情回退链、最小内联图片边界已落地；普通 app 用 `plugins.emoji_library_root` 默认根，`plugins.emoji_library_roots` 可按 `SelfID` 选账号只读快照，缺分类回退文本、显式空账号不回退占位图；Go 订阅 `notice.notify.poke`；GPT/在线图源未接线，默认离线占位图仍无真实素材 | 优先补真实账号证据与真实素材授权；不得把占位图/临时夹具报告为已完成 |
| `apps/SuanGua.js` | `^#?(算一卦|算卦).*$`；`^#?(悔卦|逆天改命).*$` | Redis、`suangua.json`、Puppeteer、远程字体/装饰图 | 4；启用状态未确认 | 已迁移 `logier.suangua`；完整卦象卡片、四前缀剥离、单次回复 | 仅剩卡片形态/文案等已登记差异，按需决策 |
| `apps/EmojiHub.js` | 23 条分类规则（`^#?(...)(表情包)?$` 等） | `EmojiReg.json`、`EmojiIndex.json`、本地 `resources/Emoji`、远程 `BASE_URL`、黑名单配置 | 1；启用状态未确认 | **部分迁移** `logier.emojihub`：规则/分类/黑名单/失败文本、本地图库快照（manifest/预算/根约束/完整解码）、稀疏分类相交与按账号选择已落地；默认无离线素材，旧 `BASE_URL`/`EmojiPath` 未接入；账号映射只指向本地只读目录 | 先确认真实素材授权与隔离方式；不得用占位图/临时夹具冒充真实图库 |
| `apps/Bangumi.js` | `^#?(今日番剧|番剧)$`；`cron: BangumiConfig.PushTime` | `api.bgm.tv`、Redis `itemDetails`、Puppeteer | 未命中；启用状态未确认 | 未迁移 | 需要外网 API + cron + 推送目标，后置 |
| `apps/CPmaker.js` | `^#?(今日cp|今日CP|cp生成|CP生成)$` | Redis CP 键、`api.xingzhige.com` 图片 API | 未命中；启用状态未确认 | **部分迁移** `logier.cpmaker`：4 别名、群成员抽取（过滤其他群/重复）、`cpmaker:<account>:<group>:<user>` 状态、同日复用/跨日重抽、发送失败重试复用、按键锁、名称清洗、离线卡片与文本降级已落地；远程图片接口未调用，旧 Redis 键不迁移 | 补真实账号证据；如确需原版图片效果另行设计，不启用外部接口 |
| `apps/CustomApi.js` | 由 `CustomApi.CustomApi[].FunctionName` 动态拼正则（原版 handler 用 `^keyword$`） | 配置中的 `imageUrls`、`getRandomUrl` | 未命中；启用状态未确认 | **部分迁移** `logier.customapi`：plugin ID `logier.customapi`、version `0.1.0`、priority 5000、仅 `message` 事件与 `CapabilityMessages`；`commands` 原始 JSON ≤32 KiB、≤32 条、`command`/`category` 各 1..64 rune，拒绝首尾空白/控制字符/空字段/错误类型/重复命令/未知或重复字段/保留命令 `#图片指令`/trailing JSON，`[]` 明确清空，畸形整份失效（不调 provider、不回复、不吞消息）；匹配改为完整文字精确比较（`a.b`、`A+B` 当字面）；命中后只取一次本地图库快照并复用 `emojiImageVerifySegment` 重建最小 `base64://` image.file，丢弃 provider 的 summary/url/subType；`enabled` 仅 JSON boolean 生效，畸形保持默认 true，`null` 为 false（已注释+测试）；保留的 `#图片指令` 回复有界目录（只列当前层可服务命令）；`plugins.settings.logier.customapi` 按 defaults/user/groups 浅覆盖 | 旧 `FunctionName` 正则与 `imageUrls`/远程图源**不迁移**；按账号配置与远程图源如确需另行评审；不得用临时夹具冒充真实图库迁移完成；Batch 11 起与内置消息命令重名的字面在装配层被保留判定静默让行（`MessagePatternClaims` 只认已注册非空 `message` Pattern，排除 catch-all/notice，动态 Load/Unload 生效），目录与帮助共用该判定、仅冲突时隐藏 |
| `apps/Customize.js` | 空正则被动监听；按 `CustomizeRate` 概率 | GPT Key、`getPersonality`、EmojiHub、延迟分段回复 | 未命中（被动监听）；启用状态未确认 | 未迁移 | 依赖 GPT、限流与延迟发送，需单独设计 |
| `apps/EmojiThief.js` | 空正则被动监听；按群概率 | 消息 `asface` URL、Redis 列表（每组 50 条）、EmojiHub | 未命中（被动监听）；启用状态未确认 | 未迁移 | 涉及内容采集、隐私与存储，须另行评审 |
| `apps/exit.js` | `notice.group.decrease` | QQ 头像 URL | 未命中（通知）；启用状态未确认 | **部分迁移** `logier.exit`：真实 OneBot 事件、身份一致名称/数字 ID、纯文本、无冷却已落地；远程头像未迁移，不查询已退成员 | 保留离线文本；旧通知数据不迁移 |
| `apps/Hello.js` | `^(早上好|晚上好|早安|晚安|早|睡觉了|中午好|午安|上午好|下午好)$` | GPT、`getPersonality`、时段判断、`model/setting.js` | 未命中；启用状态未确认 | **部分迁移** `logier.hello`：10 短语、priority 4999、五时段各 4 条 Go 原创离线语料、四时段提示、分层开关、群聊 At/私聊纯文本已落地；GPT 文案/模型/在线失败策略未迁移，语料**不是原版文本** | 补真实账号证据；如确需 GPT 版本另行设计，不复用原配置 |
| `apps/help.js` | `^#?(logier|鸢尾花|yuanweihua|iris|鸢尾|yuanwei)(帮助|help|指令|菜单|命令)$` | 渲染/主题组件、`lodash`、`apps/Help/` 静态资源 | 未命中；启用状态未确认 | **部分迁移** `logier.help`：命令别名、运行/启用快照、离线卡片与文本降级已落地；Batch 14 起按原版 `resources/help` 默认主题重做 825 px 三列（`main.webp`/`bg.jpg`/`icon.png` 转本地素材并 `//go:embed`），默认目录 5 组/17 项/1278 px；“表情包”组含“#图片指令”条目，仅当切片运行、当前层 `enabled` 且确有可服务命令/素材时展示；notice 与两条表情描述按旧默认/账号图库/账号无素材三态选择；`HelpTheme.js` 的 DIY/实例 `helpCfg`/`helpList` 主题切换未迁移 | 如确需主题定制另行设计；当前菜单只列真实 Go 切片 |
| `apps/mohou.js` | `^#?(60s日报|真寻日报)$`；`cron: newsConfig.PushTime` | 远程图片、cron 推送 | 未命中；启用状态未确认 | 未迁移 | 需要外网素材与 cron，后置 |
| `apps/PushMoyu.js` | `^#?(摸鱼日历|摸鱼)$`；`cron: moyuConfig.PushTime` | 远程图片、cron 推送 | 未命中；启用状态未确认 | 未迁移 | 同上 |
| `apps/PushNews.js` | `^#?(60s日报|今日新闻)$`；`cron: newsConfig.PushTime` | 远程图片、cron 推送 | 未命中；启用状态未确认 | 未迁移 | 同上；与 mohou 规则重叠需先去重 |
| `apps/R18.js` | `^#?(三次元)$` | `ap.atxrom.com/r18` 成人图片接口 | 未命中；启用状态未确认 | 未迁移 | **不建议迁移**；与离线、内容治理边界冲突 |
| `apps/SavePic.js` | `^#?(保)?(存表情)(包)?$`、`查看表情`、`删除表情`、`存涩图`、`查看涩图`、`删除涩图` | 本地文件系统、`https` 下载、`model/setting.js`、`common` | 未命中；启用状态未确认 | 未迁移 | 需要存储配额、内容治理与权限，另行设计；不建议照搬 |
| `apps/SendPic.js` | `^#?(定时发图|发图)$`；`cron: PushConfig.PushTime` | 本地图片素材、`Push` 配置、`lodash` | 未命中；启用状态未确认 | 未迁移 | 与 `setting.js`、`Push` 配置一起设计，后置 |
| `apps/setting.js` | `^#?鸢尾花(开启|关闭)(本群)?定时发图$` | 改写 `Push` 配置文件 | 未命中；启用状态未确认 | 未迁移 | 原版无权限检查；迁移前必须补主人/管理员门控 |
| `apps/Tarot.js` | `^#?(塔罗牌|塔罗)(.*)$`、`^#?(占卜)(.*)$`、`^#?(彩虹塔罗牌)(.*)$` | 原版：GPT、Gitee 远程 webp、Puppeteer、`model/setting.js`、`data/tarot.json`（98,786 B） | 未命中；启用状态未确认 | **部分迁移** `logier.tarot`（离线三模式）：三条规则逐字保留、priority 5000、78 张逐字节内嵌并校验、单牌/彩虹 0..21、三牌三次部分 Fisher-Yates 无放回 + 独立正逆位、60 rune 问题摘要、三种 640 px 内联 CSS 卡片、三牌三页仅首页 At、任一页失败/无 renderer/>8 MiB 整段文本回退；用户卡片已改为普通文案，formations/源码差异只留在对照；GPT、远程牌面、Puppeteer、远程字体、彩虹本地 webp、原版预备回复 + 10 秒撤回、三牌合并转发未迁移 | 保留离线三模式；如确需 GPT/牌面/撤回/合并转发另行设计，不启用外部接口；补真实账号证据 |
| `apps/update.js` | `^#?(鸢尾花)(插件)?(强制)?更新$`、`(插件)?版本`、`(插件)?更新日志` | `execSync('git reset --hard')`、旧更新框架 | 未命中；启用状态未确认 | 未迁移 | **不建议按原样迁移**；破坏性 git 操作，且与当前发布流程不符 |
| `apps/Weather.js` | `^#?(天气)\s.*$`；`cron: WeatherPushTime` | 和风天气 API Key、远程 CSS、Puppeteer | 未命中；启用状态未确认 | 未迁移 | 需要密钥、外网与 cron，后置 |
| `apps/welcome.js` | `notice.group.increase` | `welcome.json`、QQ 头像、Redis 30s CD | 未命中（通知）；启用状态未确认 | **部分迁移** `logier.welcome`：126 条欢迎语内嵌、身份一致昵称/查询回退 ID、At+文本、账号/群 30s KVStore 冷却、并发锁已落地；远程头像未迁移，旧 Redis 冷却不迁移 | 保留离线文本与账号隔离；真实账号证据未做 |
| `apps/Help/` | `help.js` 的主题/静态资源 | 文件系统、主题组件 | 不适用 | 随 `help.js` **部分迁移**：命令与菜单语义已吸收，`icon.png`/背景/主题 CSS 未迁移 | 保持离线内联，不复用原版静态资源 |
| `utils/getdate.js` | 共享工具：`getemoji`、`getRandomUrl`、`getAllImageFiles`、`getImageUrl`、`gpt`、`getPersonality`、`getTimeOfDay` | 本地 resources、远程 `BASE_URL`、HTTP/GPT、Redis（部分） | 不适用 | `getemoji` 的分类/黑名单语义被 `logier.emojihub` 吸收；`getTimeOfDay` 四时段被 `logier.hello` 吸收；GPT/`getPersonality`/图片下载等未迁移 | 按功能拆到 provider/配置，不整体照搬工具文件 |

## 3. 观测证据的口径

- 790 条是**普通规则完成记录**的聚合；`exit.js`/`welcome.js` 走 notice，`Bangumi.js`/`mohou.js`/`PushMoyu.js`/`PushNews.js`/`SendPic.js`/`Weather.js` 含 cron 任务，`Customize.js`/`EmojiThief.js` 是空正则被动监听，因此这些功能天然不会出现于该计数。`welcome.js`/`exit.js` 已迁移，但计数仍不能证明原版通知曾被实际触发。
- 未命中只表示“该脱敏聚合中没有对应方法完成记录”，不代表功能未启用、未被调用或不重要；**不能作为退役依据**。
- 计数不证明业务成功、不证明用户满意，也不证明当前生产配置启用了该功能。真实启用状态需要另行读取配置/日志，本轮明确未做。
- 已有 Go 切片的 fake WS、单测与真实浏览器证据，只证明 Go 侧行为；不等于原版 Node 行为或真实 QQ 行为。

## 4. 下一阶段建议

1. **先补齐九个“部分迁移”切片的真实边界**：`logier.poke` 的 GPT/在线图源与按账号素材策略、`logier.emojihub` 的真实素材授权/隔离（可选本地 manifest 快照已接线，但仍无随包真实 21 类素材）、`logier.hello` 的原创语料与 GPT 版本边界、`logier.cpmaker` 的离线卡片与原版图片效果边界、`logier.customapi` 的真实图库与按账号命令治理边界、`logier.tarot` 的 GPT/远程牌面/预备回复与撤回/三牌合并转发边界、`logier.help` 的主题/DIY（如确需）、`logier.welcome`/`logier.exit` 的远程头像是否保留（当前按离线规范不保留）。未接入前保留准确失败文本/离线差异，不用占位图或新头像冒充。
2. **低成本、无外网依赖的通知/文本切片**：`Hello.js` 已迁移为 Go 原创离线问候；`CPmaker.js` 已迁移为离线卡片；`welcome.js`/`exit.js` 已迁移为离线文本，仍需先确认原版真实启用状态与旧 Redis 数据是否需要迁移。
3. **需要外部 API/密钥/cron 的功能统一后置**：`Weather.js`、`Bangumi.js`、`PushNews.js`、`mohou.js`、`PushMoyu.js`、`SendPic.js`；迁移前先定义离线降级、缓存、超时与推送目标。`Tarot.js` 的离线三模式已完成，GPT/远程牌面按离线规范不迁移。
4. **不建议按原样迁移**：`update.js`（`git reset --hard`）、`R18.js`（成人外链）、`SavePic.js`（本地写入与内容治理）、`setting.js`（无权限配置写回）。如确需能力，另写安全边界。
5. **deer 已按独立清单/对照文档迁移**：本文件只统计 logier `apps`，不重复计算 deer。
6. **B2 完成判定**：本轮继续完成离线问候、今日CP、离线塔罗三模式、帮助菜单、进退群通知与有界自定义图片命令，但整个 logier、整个 B2 仍未完成；12 个 app 未迁移，旧 Redis、真实账号与真实 QQ 行为未验证。
