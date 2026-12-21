# TRSS-Yunzai 插件纯 Go 净室迁移收官总结

更新日期：2026-12-18（Asia/Shanghai）  
当前状态：**通用与高价值插件迁移已正式收官**（默认装配 **47 个**内置纯 Go 插件，另含可选 `builtin.debug`）。
合规范围：100% 纯 Go 净室重写（MIT 协议），仅参考公开功能行为与交互接口；不复制上游 JavaScript 源码、受限静态素材、字体/图片、账户数据或模板。

## 1. 最终结论

- 围绕高频群聊交互、游戏游艺、二游活动日历、平台/音乐卡片解析、米游社公共资料、水群统计、群聊词云与周报、椰奶助手与定时日报等高价值场景，TRSS-Yunzai 生态中适合纯 Go 净室迁移的通用插件已全部落地并接入主装配，默认共运行 **47 个**内置插件。
- 剩余未迁移的上游目录主要集中在：重型版权素材游戏插件、强依赖用户 Cookie / 私有账号凭据或付费 API 的插件、含远程脚本/插件热安装/宿主机管理的插件，以及许可证或风险边界不适合开源分发的插件；经盘点无高性价比遗漏，不再单开大规模迁移批次。
- 后续工作重心转向：稳定性维护、渲染卡片体验微调、文档与发行包完善。

## 2. 架构映射（Node.js Yunzai → 纯 Go Otonashi）

| Yunzai 模式 | Otonashi 纯 Go 落地方式 |
| --- | --- |
| Node 插件类、全局事件与正则优先级 | 独立 `Otonashi/plugins/<domain>/` Go 包，实现 `sdk.Plugin`；通过 `Descriptor` 声明事件、标准能力与优先级，指令冲突通过仲裁机制协商。 |
| Redis 哈希/列表、进程全局状态 | 通过注入的 `sdk.KVStore`（支持 SQLite / Redis 双后端），键按插件、账号、群/用户隔离；并发更新采用 `SetNX` / `CompareAndSwap`，缓存同时限制条目数、字节数与 TTL。 |
| Puppeteer 截图与随插件分发模板 | 统一通过独立 `go-render` 进程经 HTTP 渲染（复用本机 Edge / Chrome）；模板采用 `go:embed` + `html/template` 内联离线资源并压缩尺寸；渲染失败自动降级纯文本。 |
| 串行 HTTP、第三方 SDK 与爬虫 | 复用 `http.Client` 连接池、请求级超时、有限并发与响应体上限；热数据配合 TTL 内存缓存与 `singleflight` 去重；严格域名白名单、逐跳重定向校验与 socket 级公网 IP 校验（防 SSRF）；日志脱敏，不记录完整 URL 查询参数、Cookie 或凭据。 |
| `cron` / `setInterval` / 启动扫描文件 | 由插件 `Start(ctx)` 启动、`Stop` 取消并等待；限定频率与单轮预算，禁止无界后台 goroutine 与高频磁盘轮询。 |
| YAML / 环境变量配置与管理面 | 插件声明 `ConfigSchema`，支持在内置回环 Web 控制面（`127.0.0.1:6060`）按全局 / 账号 / 群分层配置并热生效。 |

## 3. 已落地内置插件总览（47 个）

### 基础与互动插件（16 个 + 可选 `builtin.debug`）

| 插件 | 对应能力 / 迁移来源 |
| --- | --- |
| `builtin.system` | 全局帮助、运行状态、引用撤回、配置热重载、Web 控制面 `#音无登录` |
| `logier.sign` | 每日签到 / 打卡与玻璃签到卡片（参考 logier-plugin） |
| `logier.jrys` | 今日运势、悔签 |
| `logier.marry` | 今日老婆 |
| `logier.suangua` | 算卦、悔卦 |
| `logier.tarot` | 塔罗牌、占卜、彩虹塔罗（随附 MIT 声明 `tarot.NOTICE.md`） |
| `logier.cpmaker` | 群聊今日 CP 卡片 |
| `logier.hello` | 早安 / 午安 / 晚安等问候语 |
| `logier.emojihub` | 本地表情包仓库（需显式配置本地素材目录） |
| `logier.customapi` | 配置化字面量图片 / 文字命令 |
| `logier.help` | 鸢尾花风格卡片帮助菜单 |
| `logier.poke` | 戳一戳回应（事件触发） |
| `logier.welcome` / `logier.exit` | 入群欢迎 / 退群通知（事件触发） |
| `deer.core` | 鹿管、补鹿、戒鹿、鹿友与群榜（参考 yunzai-plugin-deer-pipe） |
| `speech` | 群聊发言次数/字数日周月年与总榜、跨群报告、成就（覆盖 Speech-statistics-plugin） |
| `builtin.debug` | 仅 `debug.enabled: true` 时加载，不计入默认 47 个运行插件 |

### 领域与社区插件（12 个）

| 插件 | 对应能力 / 迁移来源 |
| --- | --- |
| `memes.core` | 土块表情包合成（内嵌词库、远程客户端与托管 Python 服务，`@target` 与 10 MiB 引图） |
| `miao.profile` | 角色面板兼容切片、伤害计算、圣遗物/遗器与列表刷新（参考 miao-plugin，资源外置只读） |
| `rconsole` | B 站 / 抖音 / 小红书 / 小黑盒 / 米游社链接与卡片解析、网易云公开点歌与脱敏错误分类日志 |
| `xianxin` | 米游社社区 cos/同人帖、热门话题、`#wiki` / `#攻略` 760px 玻璃卡与 `#大地图` |
| `genshinhistory` | `#原史 <关键词>` 查询米游社观测枢原神百科词条（玻璃卡 + 纯文本降级） |
| `webpage` / `webpage.github` / `webpage.auto` | `#网页截图`、`#解析网页`、`#http状态`；GitHub 预览；自动解析（默认忽略腾讯频道与音乐域名并拦截纯白截图） |
| `stats` | 指令触发统计只读展示（排行 / 全局 / 关键词） |
| `yenai.assistant` / `yenai.state` / `yenai.nsfw` | 事件通知、申请登记、成员查询、引用撤回、状态卡及默认关闭的双门禁 NSFW 子组 |

### 扩展与游艺插件（19 个）

仅依赖 `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与 Go 标准库，支持控制面按账号 / 群热开关。

| 插件 | 对应能力 / 迁移来源 |
| --- | --- |
| `musiccard` | 网易云音乐 / QQ 音乐 JSON 分享卡片与裸链自动解析 + 760px 磨砂玻璃卡 + 歌词摘录 + 纯文本降级 |
| `gamecalendar` | 免 Cookie 原神 / 星铁 / 绝区零活动与卡池日历（`#活动日历` / `#二游日历`、`#原神日历` / `#星铁日历` / `#绝区零日历`）+ 760px 玻璃卡 + 纯文本降级；国服前瞻兑换码（`#兑换码`、`#原神兑换码` / `#星铁兑换码` / `#绝区零兑换码`）支持单条图文复制 |
| `zzzpanel` | 绝区零 Enka 公开展柜面板（免 Cookie），`#zzz绑定 UID` / `#zzz解绑` / `#zzz展柜` / `#zzz面板 星见雅` / `#zzz面板帮助`。建议私聊绑定，静态数值为估算。 |
| `wordcloud` | 纯 Go 群聊词云与周报，零新增第三方依赖。`#今日词云` / `#本周词云` / `#我的词云` / `#本周群报` / `#词云帮助`。按北京时间统计，周报展示近七天的阿基米德螺线 SVG 词云和 24 小时活跃时段图。词频保留 14 天，不保存聊天原文。 |
| `gomoku` | 群聊五子棋对局（参考 xianxin-plugin） |
| `texttools` | 离线文本与进制 / 编码转换工具 |
| `textplay` | 离线抽象文字、化学元素谐音与拼音转换（净室实现） |
| `reminder` | 账号隔离 KV 定时提醒、CAS 租约与失败隔离 |
| `idiom` | 表情猜成语 v2（236 题净室题库 + 60 秒连答模式 + Top 10 排行榜 + 760px 玻璃卡） |
| `minigames` | 猜拳、记忆力、21 点、多人 21 点、找颜色等纯 Go 小游戏 |
| `rhythmsign` | 每日节奏签（支持玻璃卡） |
| `anime` | 番剧日历查询（固定官方端点、零重定向） |
| `notecard` | 离线 Markdown 排版卡（仅核心主人） |
| `daily` | 摸鱼日历、60s 日报与番剧定时推送（白名单 + socket 公网 IP 校验 + 去重） |
| `bakery` | 面包店收集、购买、啃食与群排行互动 |
| `party` | 大话骰、你说我猜、一站到底、故事接龙等群聊派对游戏 |
| `p520` | 年度 520 限定卡池（纯离线、同源概率公示） |
| `whoatme` | 群聊艾特记录（保留最近 7 天，支持清空） |
| `gachasim` | 离线三池抽卡模拟器（硬/软保底、定轨命定值、每日 4 点重置与 760px 玻璃卡） |

## 4. 已排除 / 跳过项与原因

| 类别 / 代表插件 | 处理结论与原因 |
| --- | --- |
| `Guoba-Plugin` | 无需迁移：Otonashi 已内置回环 Web 控制面（`127.0.0.1:6060`），提供向导、分层热配置与一次性 `#音无登录`。 |
| `TRSS-Plugin` / `xitian-plugin` / `other` / `Yunzai.TRSS.me` | 明确排除：含远程命令、任意脚本、宿主机重启、运行时热装删改插件等高危能力，违反最小权限边界。 |
| `StarRail-plugin` / `ZZZ-Plugin` / `waves-plugin` / `arknights-plugin` / `ark-plugin` / `mora-plugin` / `genshin` / `phi-plugin` / `Atlas` | 不再整包迁移：重度依赖用户 Cookie / AuthKey / 私有账号数据、数百 MB 受限版权素材或自带 Git 强制更新器，且部分能力已由 `miao.profile`、`xianxin`、`gamecalendar`、`gachasim`、`rhythmsign` 覆盖。 |
| `pixiv-plugin` / `nai-plugin` / `San-plugin` / `agent-plugin` / `y-tian-plugin` | 暂不迁移：强依赖付费 API / 账号密钥 / 登录 Cookie、代理抓取或含成人内容与较高 SSRF / 治理风险。 |
| `memz-plugin` / `flower-plugin`（治理部分） | 明确排除：群发、隐形拉黑、自动撤回禁言等超出群聊治理安全边界；抽卡玩法已由净室 `gachasim` 覆盖。 |
| `mc-plugin` | 低优搁置：用户面较窄，如未来需要应仅允许管理员配置固定目标地址。 |
| `echo` / `recruit` | 已跳过：`echo` 易截胡自然聊天；`recruit` 无充分保留理由，不再恢复。 |

## 5. 验证与说明

- 本仓库默认通过 `scripts/Verify-All.ps1` 对 `Otonashi/`、`go-render/`、`bench/` 与 `bench/tools/sqlite-diag/` 四个 Go module 执行 `gofmt`、单元测试、构建与 `vet` 校验，并配合 Windows / Linux `-race` 竞态检测保障并发安全。
- 所有离线单测仅使用本地临时回环端口（`httptest`），不连接真实 QQ、不依赖外网、不读取真实用户账号或凭据。
- 本总结替代早期根目录临时迁移账本，不包含任何仓外本机日志路径或环境私密信息。
