# Otonashi（音无）

![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![OneBot v11](https://img.shields.io/badge/OneBot-v11-2F6FEB)
![License: MIT](https://img.shields.io/badge/License-MIT-brightgreen)
![Pure Go](https://img.shields.io/badge/Pure%20Go-no%20Node.js%20%2F%20Chromium-4B5563)

Otonashi（音无）是一个面向 **OneBot v11** 的纯 Go 原生 QQ 机器人框架与开箱即用发行版。它将原 TRSS-Yunzai / logier / deer / xianxin / yenai / rconsole 等生态中的高频能力以净室方式重写为 **50 个内置纯 Go 插件**，彻底脱离 Node.js 与原版 JS 宿主独立运行。

主程序负责协议接入、事件分发、插件生命周期、分层配置、Web 控制面与存储，复杂卡片渲染交由独立的 `go-render` 进程处理；不随仓库捆绑 Node.js 或 Chromium，直接复用本机已安装的 Edge / Chrome / Chromium。

## 核心特性

- **纯 Go 单二进制，开箱即用**：主程序与 SQLite 引擎（`modernc.org/sqlite`）均为纯 Go 实现，支持零 DLL 静态分发；Windows 提供开箱即用便携包，双击即可通过浏览器向导完成配置。
- **渲染物理隔离，失败自动降级**：`go-render` 为独立进程，仅通过 HTTP 与主程序通信；浏览器自动探测本机 Edge / Chrome，渲染失败或超时不阻塞消息链路，自动回退为纯文本回复。
- **50 个内置插件与分层热生效**：覆盖签到运势、游戏游艺、二游活动日历、平台与音乐卡片解析、米游社社区与百科、网页检查、水群统计、群聊词云与周报、椰奶助手与定时日报、Minecraft 互通、Pixiv 解析与 Phigros 音游工具；每个插件均声明 `ConfigSchema`，支持在 Web 控制面按全局 / 账号 / 群分层开关并热生效。
- **晶透玻璃卡片与统一现代字体栈**：卡片统一由共享 `pluginkit` 玻璃样式驱动（强模糊无重影底图、原画优先画框、纯内联零外链）；全站字体栈优先 HarmonyOS Sans SC / MiSans / Sarasa UI SC，等宽命令字体优先 JetBrains Mono / Cascadia Mono，缺失时逐级回退系统字体。
- **正/反向 WebSocket 与多账号隔离**：兼容 NapCat、Lagrange、SnowLuma 等 OneBot v11 协议端，支持正反向 WS 共存及多账号按 `self_id` 独立路由。
- **工程级并发与安全边界**：分区保序分发、队列满快速丢弃计数、handler 超时与停机排空；出站请求统一公网 IP 校验、域名白名单与重定向约束；SQLite 默认 WAL + 定时清理，可选 Redis 后端。

## 架构概览

```text
OneBot v11 协议端（NapCat / Lagrange / SnowLuma）
        │  正向 WS / 反向 WS
        ▼
┌─────────────────────────────────────────┐
│ Otonashi（纯 Go 主程序 · 50 个内置插件）  │
│ 接入 → 分发 → 插件 → 存储 → Web 控制面   │
└──────────────────┬──────────────────────┘
                   │ POST /v1/render（HTTP）
                   ▼
┌─────────────────────────────────────────┐
│ go-render（独立进程，便携版可自动托管）   │
│ 本机 Edge / Chrome 页面池 → PNG 卡片     │
└─────────────────────────────────────────┘
```

## 目录结构

```text
Otonashi/                 主程序：协议、分发、50 个内置插件、存储、Web 控制面与渲染客户端
go-render/                独立渲染服务：Chromium 页面池、网页检查池、健康探针与指标
bench/                    基准测试、压测与 SQLite 诊断工具
docs/                     设计文档与架构决策记录（docs/adr/）
scripts/                  构建、全量验证、Windows 便携版说明与一键启动脚本
```

## 快速开始

### 方式一：Windows 便携版（推荐，开箱即用）

前往 [GitHub 仓库](https://github.com/nianyuechan/otonashi) 的 Releases 页面下载最新的 `otonashi-v*-windows-amd64.zip`，包含 `otonashi.exe`、`go-render.exe`、`config.example.yaml`、`README.txt` 与 `LICENSE`：

1. **解压**压缩包到任意可写目录（建议路径不含空格与中文；升级时保留原有 `config.yaml` 与 `data\` 目录）。
2. **直接双击 `otonashi.exe`**：
   - 首次启动会自动在同目录生成 `config.yaml`，开启回环 Web 控制面（`127.0.0.1:6060`）与随机登录令牌，并自动用默认浏览器打开首次配置向导（`http://127.0.0.1:6060`；可通过 `OTONASHI_NO_BROWSER=1` 禁用自动弹窗）。
   - 当 `render.url` 指向本机回环地址且同目录存在 `go-render.exe` 时，主程序会自动在后台托管启动并回收 `go-render.exe`，自动探测本机 Edge / Chrome / Chromium（也可通过 `CHROMIUM_PATH` 手动指定）。
3. **在浏览器向导页填写 OneBot 连接**：输入协议端正向 WebSocket 地址（如 `ws://127.0.0.1:3001/`）与 Access Token，确认渲染地址后点击保存。
4. **关闭窗口并重新双击 `otonashi.exe`**，即可上线使用。

### 方式二：源码编译与开发启动

#### 环境要求

- Go `1.27.4` 或兼容版本（竞态测试 `-race` 需要可用的 CGO / GCC 工具链）。
- 本机已安装 Microsoft Edge、Google Chrome 或 Chromium。
- 一个 OneBot v11 协议端（如 NapCat、Lagrange、SnowLuma）。

#### 1. 编译

在仓库根目录执行：

```powershell
Set-Location .\Otonashi
go build -o ..\bin\otonashi.exe .\cmd\Otonashi

Set-Location ..\go-render
go build -o ..\bin\go-render.exe .\cmd\renderer

Set-Location ..
```

#### 2. 准备配置

首次运行且配置文件不存在时，Otonashi 会自动生成带中文注释的最小配置：

```powershell
Copy-Item .\Otonashi\config.example.yaml .\Otonashi\config.local.yaml
# 编辑 config.local.yaml：填写 onebot.access_token，并确保 render.url 与 go-render 监听地址一致
```

> 不要将真实 token 或 `config.local.yaml` 提交到仓库；`.gitignore` 已默认排除 `config.local.yaml`、`*.local.yaml`、运行数据与日志。

#### 3. 一键启动（Windows）

在仓库根目录使用 PowerShell 7（`pwsh`）或双击/运行 `start-otonashi.bat`（脚本为 UTF-8 无 BOM 含中文注释，**请勿使用 Windows PowerShell 5.1 的 `powershell.exe`**）：

```powershell
pwsh -NoLogo -NoProfile -ExecutionPolicy Bypass -File .\scripts\start-otonashi.ps1 `
  -Background -AllowWebpage -RenderAddr 127.0.0.1:18080 -StatusAddr 127.0.0.1:6061

# 或直接运行批处理（内部自动优先调用 pwsh）
.\scripts\start-otonashi.bat
```

脚本会先拉起 `bin\go-render.exe` 并等待 `/readyz` 就绪，再启动 `bin\otonashi.exe`，并内置以下开箱运维特性：

- **失效回环代理自动清理**：启动前自动探测继承的 `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY`，若指向不可达的本机回环端口则仅对本次子进程自动清除（传入 `-KeepEnvironmentProxy` 可跳过）。
- **国内站点默认直连（`NO_PROXY`）**：默认为子进程合并国内常用站点 `NO_PROXY` / `no_proxy` 清单（保留用户既有条目如 `*.ts.net`，覆盖 B 站 / 网易云 / 小黑盒 / 米游社 / QQ 等国内域名，不绕过 GitHub / Bangumi 等海外站点；传入 `-DisableDefaultCNNoProxy` 可关闭）。
- **常用开关**：
  - `-AllowWebpage`：为 `go-render` 启用独立网页检查池（`webpage*` 插件浏览器路径依赖此开关）。
  - `-RenderAddr <host:port>`：指定 `go-render` 回环地址（脚本默认 `127.0.0.1:18080`，手动启动 `go-render.exe` 默认 `127.0.0.1:8080`，需与配置中 `render.url` 保持一致）。
  - `-StatusAddr 127.0.0.1:6061`：覆盖 `observability.status_addr`，开启只读 `/healthz` 与 `/status`。
  - `-Background`：后台独立常驻（Windows 下优先通过 `CREATE_BREAKAWAY_FROM_JOB` 脱离宿主作业对象，受限时自动回退）。

#### 手动分步启动（跨平台 / 调试）

```powershell
# 1. 启动渲染服务（浏览器路径可省略，默认自动探测本机 Edge / Chrome）
.\bin\go-render.exe -addr 127.0.0.1:8080 -concurrency 2 -queue-size 16

# 2. 启动主程序
Set-Location .\Otonashi
..\bin\otonashi.exe -config .\config.local.yaml
```

## 配置说明

### OneBot 接入

```yaml
onebot:
  url: "ws://127.0.0.1:3001/"
  access_token: "replace-with-onebot-access-token"
  request_timeout: 30s
  heartbeat_interval: 20s
  read_limit: 16777216
```

- `request_timeout` 默认 **30s**，避免 QQ 图片上传走外部 Highway 链路时误报超时；`read_limit` 默认 **16 MiB**，适配大图与合并转发入站帧。
- 正向 WS 与反向 WS 可同时启用：

```yaml
onebot:
  reverse_ws:
    enabled: true
    listen: "127.0.0.1:3002"
    path: "/onebot/v11/ws"
    access_token: ""   # 留空时复用 onebot.access_token
```

协议端连接 `ws://127.0.0.1:3002/onebot/v11/ws` 时携带 `Authorization: Bearer <token>` 与 `X-Self-ID: <机器人账号>`。多账号部署可通过 `onebot.accounts` 按 `self_id` 独立配置（为空时保持单连接模式）：

```yaml
onebot:
  accounts:
    - self_id: 10001
      url: "ws://127.0.0.1:3001/"
      access_token: "replace-with-onebot-access-token"
    - self_id: 10002
      url: "ws://127.0.0.1:3003/"
      access_token: "replace-with-onebot-access-token"
  default_account: 10001
```

### 渲染、存储与权限

```yaml
render:
  url: "http://127.0.0.1:8080"
  timeout: 15s
  max_retries: 1
  max_concurrent: 4
  fallback_text: "图片暂时不可用"
  auth_token: ""   # 与 go-render 的 -auth-token 一致时启用 Bearer 鉴权

storage:
  backend: sqlite
  path: "data/plugin-state.sqlite"

plugins:
  masters:
    10001: [123456]
```

- 默认 SQLite 开启 WAL、`busy_timeout(5000)`、`synchronous(NORMAL)` 与分批 TTL 清理；跨请求读改写通过 `SetNX` / `CompareAndSwap` 保证原子性；也可切换为 `redis` 后端。
- `plugins.masters` 按机器人账号配置主人 QQ 号；`#撤回`、`#重载配置` 仅主人可用，`#状态` 对主人展示完整面板、对普通用户返回简洁回执。`#重载配置` 仅热重载插件配置，连接/存储/权限变更需重启生效。

## Web 控制面（ADR 0025）

```yaml
control:
  enabled: true
  listen: "127.0.0.1:6060"
  token: "replace-with-control-token"
  session_ttl: 8h
```

- **单二进制内嵌前端**：提供首次配置向导、插件套件聚合视图、子功能分层开关（`defaults` / `user` / `groups` 热生效）、只读运行日志与帮助卡预览。
- **一次性直达登录**：主人私聊机器人发送 `#音无登录` 即可获取一次性登录链接，前端自动兑换 HMAC 会话。
- **安全约束**：`control.listen` 强制仅允许回环地址，`control.token` 必填（支持 `OTONASHI_CONTROL_TOKEN` 覆盖），未鉴权的 `/api/*` 一律返回 `401`。

## 内置插件（50 个）

默认装配共运行 **50 个**纯 Go 插件（不含仅在 `debug.enabled: true` 时加载的 `builtin.debug`），分为三类：

- **基础与互动插件（16 个）**：`builtin.system`、`logier.*`（13 个）、`deer.core`、`speech`。
- **领域与社区插件（14 个）**：`memes.core`、`miao.profile`、`rconsole`、`xianxin`、`genshinhistory`、`webpage` / `webpage.github` / `webpage.auto`、`stats`、`yenai.assistant` / `yenai.state` / `yenai.nsfw`、`mcbridge`、`pixiv`。
- **扩展与游艺插件（20 个）**：`gomoku`、`texttools`、`textplay`、`reminder`、`idiom`、`minigames`、`rhythmsign`、`anime`、`notecard`、`daily`、`musiccard`、`gamecalendar`、`wordcloud`、`zzzpanel`、`bakery`、`party`、`p520`、`whoatme`、`gachasim`、`phigros`。

<details>
<summary>展开查看全部 50 个内置插件明细</summary>

### 基础与互动插件（16 个 + 可选 `builtin.debug`）

| 插件 | 功能 |
| --- | --- |
| `builtin.system` | 全局帮助、运行状态、引用撤回、插件配置热重载、Web 控制面一次性登录 |
| `logier.sign` | 每日签到/打卡与玻璃签到卡片 |
| `logier.jrys` | 今日运势、悔签 |
| `logier.marry` | 今日老婆 |
| `logier.suangua` | 算卦、悔卦 |
| `logier.tarot` | 塔罗牌、占卜、彩虹塔罗 |
| `logier.cpmaker` | 今日 CP 卡片（群聊） |
| `logier.hello` | 早安/午安/晚安等问候语 |
| `logier.emojihub` | 本地表情包仓库（需配置本地素材目录） |
| `logier.customapi` | 配置化字面量图片/文字命令 |
| `logier.help` | 鸢尾花兼容的卡片帮助菜单 |
| `logier.poke` | 戳一戳回应（事件触发） |
| `logier.welcome` / `logier.exit` | 入群欢迎 / 退群通知（事件触发） |
| `deer.core` | 鹿管、补鹿、戒鹿、鹿友与群榜 |
| `speech` | 群聊发言次数/字数日周月年与总榜、个人跨群报告、群/全局统计与分级成就 |
| `builtin.debug` | 仅 `debug.enabled: true` 时加载：`#note`、`#render`、`#session` 调试能力 |

### 领域与社区插件（14 个）

| 插件 | 功能 |
| --- | --- |
| `memes.core` | 土块表情包合成：内嵌词库、远程生成器客户端与本地 Python 生成服务托管（支持 `@target` 与 10 MiB 引图） |
| `miao.profile` | 喵喵角色面板兼容切片：`#<角色>面板`、`#<角色>伤害`、`#<角色>圣遗物`/`遗器`、`#面板列表`、`#更新面板` 等（需设置 `OTONASHI_MIAO_RESOURCE_ROOT`） |
| `rconsole` | 平台解析与点歌：B 站 / 抖音 / 小红书 / 小黑盒 / 米游社链接与 QQ 卡片自动解析，`#点歌` / `#播放` / `#听N` 网易云公开点歌，`#R帮助` 菜单卡 |
| `xianxin` | 米游社社区查询：cos/同人图片帖、热门话题、帖子详情、`#wiki` / `#攻略` 760px 玻璃卡与 `#大地图` 交互地图查询 |
| `genshinhistory` | 原史百科：`#原史 <关键词>` 查询米游社观测枢原神百科词条（支持玻璃卡与纯文本降级） |
| `webpage` / `webpage.github` / `webpage.auto` | 网页检查三切片：`#网页截图`、`#解析网页`、`#http状态`；GitHub 裸链预览；普通裸链自动解析（默认关闭，已默认忽略腾讯频道与音乐域名并带空白截图拦截；浏览器路径需 `go-render -allow-webpage`） |
| `stats` | 指令触发统计只读展示：`#指令排行`、`#全局指令统计`、`#指令统计 <关键词>` |
| `yenai.assistant` / `yenai.state` / `yenai.nsfw` | 椰奶插件组：事件通知、助手发送、申请登记、成员查询、引用撤回与 `#椰奶帮助`；`#椰奶状态` 状态卡；默认关闭的 NSFW 子组（白名单 + 显式开启双门禁） |
| `mcbridge` | Minecraft 服务器互通：`#mcping <地址>` 查询 Java 版服务器状态（纯 Go SLP）、`#mc状态` 实时状态与连接概览、`#mcst` / `#mcsa` 发送 Title / Actionbar、`/mc <命令>` 执行 RCON，并支持 QQ 群与游戏聊天双向同步（`#mc帮助` 晶透帮助卡） |
| `pixiv` | Pixiv 插画 / 漫画 / 小说解析与晶透卡片：`#pid <作品ID>`、`#pnid <小说ID>`、`#pns <系列ID>`、`#pixiv日榜` / `#p站周榜` / `#p站月榜`，pixiv.net 作品与小说链接自动解析（多页图片与小说分段发送，R-18 默认拦截） |

### 扩展与游艺插件（20 个）

仅依赖 `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与标准库；默认启用，控制面可按账号/群即时开关，关闭后指令静默且帮助目录同步隐藏。

| 插件 | 主要指令与功能 |
| --- | --- |
| `musiccard` | 音乐卡片自动解析：网易云音乐 / QQ 音乐 JSON 分享卡片与裸链自动解析，输出 760px 磨砂玻璃音乐卡 + 歌词摘录（失败自动降级纯文本） |
| `gamecalendar` | 免 Cookie 原神 / 星铁 / 绝区零活动与卡池日历：`#活动日历` / `#二游日历`、`#原神日历` / `#原神活动`、`#星铁日历` / `#星铁活动`、`#绝区零日历` / `#绝区零活动`、`#日历帮助`，输出 760px 玻璃卡（失败自动降级纯文本）；国服前瞻兑换码（`#兑换码`、`#原神兑换码` / `#星铁兑换码` / `#绝区零兑换码`）支持单条图文复制 |
| `zzzpanel` | 绝区零 Enka 公开展柜面板（免 Cookie），`#zzz绑定 UID` / `#zzz解绑` / `#zzz展柜` / `#zzz面板 星见雅` / `#zzz面板帮助`。建议私聊绑定，静态数值为估算。 |
| `wordcloud` | 纯 Go 群聊词云与周报，零新增第三方依赖。`#今日词云` / `#本周词云` / `#我的词云` / `#本周群报` / `#词云帮助`。按北京时间统计，周报展示近七天的阿基米德螺线 SVG 词云和 24 小时活跃时段图。词频保留 14 天，不保存聊天原文。 |
| `gomoku` | 群聊五子棋：`#五子棋`、`#落子 H8`、`#棋盘`、`#弃子` |
| `texttools` | 离线文字工具：`#文字工具`、`#进制转换`、`#URL编码/解码`、`#Unicode编码/解码`、`#ASCII编码/解码`、`#HEX编码/解码`、`#去空格` |
| `textplay` | 离线抽象文字转换：`#抽象` / `#cx`、`#还抽` / `#hc`、`#化学` / `#hx`、`#转拼` / `#zp`、`#抽象帮助` |
| `reminder` | 定时提醒：`#N后提醒 正文`、`#我的提醒`、`#取消提醒`、`#提醒帮助` |
| `idiom` | 表情猜成语 v2（236 题净室题库 + 60 秒连答 + 排行榜 + 玻璃卡）：`#猜成语`、`#表情猜成语`、`#成语答案`、`#跳过成语`、`#结束猜成语`、`#成语排行榜` |
| `minigames` | 群聊小游戏：`#小游戏帮助`、`#猜拳`、`#练习记忆力`、`#21点`、`#多人21点`、`#给我点颜色看看` |
| `rhythmsign` | 每日节奏签：`#pgr今日人品` / `/phi jrrp`（支持玻璃卡） |
| `anime` | 番剧日历：`#今日番剧` / `#番剧`（固定官方端点、零重定向） |
| `notecard` | 离线 Markdown 排版卡：`#md <正文>`（仅核心主人） |
| `daily` | 每日图文速报：`#摸鱼日历` / `#摸鱼`、`#60s日报` / `#今日新闻`，支持白名单群定时推送日报与今日番剧 |
| `bakery` | 面包店互动：`#面包帮助`、`#面包商店`、`#买面包`、`#啃面包`、`#面包记录`、`#面包排行` |
| `party` | 群聊派对游戏：`#派对帮助`、`#大话骰`、`#你说我猜`、`#一站到底`、`#故事接龙` |
| `p520` | 年度 520 限定卡池（每年 5 月 20 日开放）：`520卡池`、`咱俩试试？` |
| `whoatme` | 群聊艾特记录（保留最近 7 天）：`谁艾特我` / `谁@我` / `whoatme`、`清空艾特记录` |
| `gachasim` | 离线三池抽卡模拟器（含定轨命定值与 760px 玻璃卡）：`#单抽`、`#十连`、`#定轨`、`#抽卡保底` / `#我的抽卡`、`#领取纠缠之缘` |
| `phigros` | Phigros 音游工具（阶段 1–3，v1.2.0）：`#phi帮助` 晶透帮助卡、`#phi算分` / `#phi反推` RKS 计算、`#phi曲` 原画优先查曲卡、`#phi定数`、`#phi随机` 原画优先抽曲卡、`#phi绑定` / `#phi解绑` / `#phi更新` TapTap 云存档、`#phi b30` 晶透 B30 查分卡、`#phi单曲` 个人成绩卡、`#phi猜曲绘` 与 `#phi开字母` 小游戏（中文指令免空格、包裹符号清洗、5 分钟 TTL 自动续期） |

</details>

## 指令一览

`#` 在部分命令中可省略；实际可见菜单会按插件运行状态、账号/群启用状态与权限自动过滤。

### 全局指令

| 指令 | 权限 | 说明 |
| --- | --- | --- |
| `#帮助` / `#菜单` / `#help` | 所有人 | 自动汇总当前已加载插件的可用指令 |
| `#状态` / `#统计` | 所有人（主人显示完整面板） | 运行时长、账号在线、连接、分发与插件计数 |
| `#音无登录` | 主人（私聊） | 生成 Web 控制面一次性直达登录链接 |
| `#撤回` | 主人 | 引用一条消息后撤回目标与命令消息 |
| `#重载配置` | 主人 | 热重载插件分层配置，不重启连接与存储 |

<details>
<summary>展开查看常用插件指令速查表</summary>

| 插件 | 常用指令 |
| --- | --- |
| `logier.sign` | `#签到`、`#打卡`、`#今日签到` |
| `logier.jrys` | `#今日运势`、`#运势`、`#悔签`、`#重新抽取运势` |
| `logier.marry` | `#今日老婆`、`#marry`、`/今日老婆` |
| `logier.suangua` | `#算一卦<问题>`、`#算卦<问题>`、`#悔卦`、`#逆天改命` |
| `logier.tarot` | `#塔罗牌[问题]`、`#塔罗[问题]`、`#占卜[问题]`、`#彩虹塔罗牌[问题]` |
| `logier.cpmaker` | `#今日CP`、`#CP生成`（群聊） |
| `logier.hello` | `早安`、`午安`、`晚安` 等问候 |
| `logier.emojihub` | `#表情包`、`#<角色>表情包`（需配置本地图库） |
| `logier.customapi` | 配置的字面量命令；`#图片指令` 查看可用目录 |
| `logier.help` | `#logier帮助`、`#鸢尾花帮助`、`#iris帮助`、`#游艺帮助`、`#工具帮助` |
| `deer.core` | `鹿`、`补鹿N`、`戒鹿N`、`看鹿`、`鹿榜`、`戒鹿榜`、`帮鹿…`、`添加鹿友…`、`绝交鹿友…`、`我的鹿友` |
| `speech` | `#水群排行[日\|周\|月\|年\|总]`、`#水群总榜`、`#水群查询[@成员\|QQ号]`、`#水群群统计`、`#水群全局统计`、`#水群成就`、`#水群设置`、`#水群帮助` |
| `memes.core` | 直接发送土块表情包关键词/模板（支持 `@目标` 与引用图片）；`#土块表情开启/关闭`、`#土块表情列表` |
| `miao.profile` | `#<角色>面板`、`#<角色>伤害`、`#<角色>圣遗物`/`遗器`、`#面板列表`、`#更新面板`、`#面板帮助` |
| `rconsole` | B 站 / 抖音 / 小红书 / 小黑盒 / 米游社链接与 QQ 卡片自动解析；`#点歌 <歌名>`、`#播放 <歌名>`、`#听N`、`#R帮助` |
| `musiccard` | 网易云音乐 / QQ 音乐链接与分享卡片自动解析（默认启用，无需额外指令） |
| `gamecalendar` | `#活动日历` / `#二游日历`、`#原神日历` / `#原神活动`、`#星铁日历` / `#星铁活动`、`#绝区零日历` / `#绝区零活动`、`#日历帮助`（760px 玻璃卡，失败自动降级纯文本）；国服前瞻兑换码（`#兑换码`、`#原神兑换码` / `#星铁兑换码` / `#绝区零兑换码`）支持单条图文复制 |
| `zzzpanel` | 绝区零 Enka 公开展柜面板（免 Cookie），`#zzz绑定 UID` / `#zzz解绑` / `#zzz展柜` / `#zzz面板 星见雅` / `#zzz面板帮助`。建议私聊绑定，静态数值为估算。 |
| `wordcloud` | `#今日词云` / `#本周词云` / `#我的词云` / `#本周群报` / `#词云帮助`（仅群聊，个人词云也会发到当前群） |
| `xianxin` | 米游社 cos/同人图、热门话题、`#wiki <关键词>`、`#攻略 <关键词>`、`#大地图 <关键词>` |
| `genshinhistory` | `#原史 <关键词>`（支持角色、武器、圣遗物、书籍、地名等原神词条） |
| `webpage*` | `#网页截图 <url>`、`#解析网页 <url>`、`#http状态 <url>`；GitHub 与普通裸链自动解析（需在设置中开启） |
| `stats` | `#指令排行`（可带 `今日`/`本月`/`累计`）、`#全局指令统计`、`#指令统计 <关键词>` |
| `yenai.*` | `#椰奶` / `#椰奶帮助`、`#椰奶状态` / `#椰奶状态pro`、`#取直链`、`#取face`、`#看头像` / `#取群头像`、引用式 `#撤回`、`#查看原图` 等 |
| `daily` | `#摸鱼日历` / `#摸鱼`、`#60s日报` / `#今日新闻`（支持白名单群定时推送） |
| `whoatme` | `谁艾特我` / `谁@我`、`清空艾特记录` |
| `gachasim` | `#单抽[武器池\|常驻\|2]`、`#十连[武器池\|常驻\|2]`、`#定轨[1\|2\|取消]`、`#抽卡保底`、`#领取纠缠之缘` |
| `textplay` | `#抽象 <文本>`、`#还抽 <文本>`、`#化学 <文本>`、`#转拼 <文本>`、`#抽象帮助` |
| `idiom` | `#猜成语`、`#表情猜成语`、`#成语答案`、`#跳过成语`、`#结束猜成语`、`#成语排行榜` |
| `mcbridge` | `#mcping <地址>`、`#mc状态`、`#mc帮助`、`#mcst <主标题>`、`#mcsa <文本>`、`/mc <命令>`（RCON）；双向聊天互通按配置启用 |
| `pixiv` | `#pid <作品ID>` / `#pixiv <作品ID>`、`#pnid <小说ID>`、`#pns <系列ID>`、`#pixiv日榜` / `#p站周榜` / `#p站月榜`、Pixiv 作品与小说链接自动解析 |
| `phigros` | `#phi帮助`、`#phi算分 <定数> <ACC>`、`#phi反推 <定数> <目标RKS>`、`#phi曲 <关键词>`、`#phi定数 <定数或范围>`、`#phi随机 [定数或范围] [EZ\|HD\|IN\|AT]`、`#phi绑定 <sessionToken>` / `#phi解绑` / `#phi更新`、`#phi b30`、`#phi单曲 <曲名/别名/ID>`、`#phi猜曲绘` / `#phi开字母`、`#phi提示` / `#phi猜 <曲名>` / `#phi放弃` |

</details>

戳一戳回应（`logier.poke`）与入群/退群通知（`logier.welcome` / `logier.exit`）由 OneBot 通知事件自动触发。

## 更新日志

### v0.6.0

- **新增 `phigros` 音游工具插件（阶段 1–3，插件版本 1.2.0）**：晶透帮助卡、RKS 算分 / 反推、原画优先的查曲与随机抽曲卡（强模糊无重影底图）、定数表与随机抽曲；TapTap 云存档绑定（`#phi绑定` / `#phi解绑` / `#phi更新`），纯 Go 标准库二进制存档解码（兼容 v3.x 版本字节与 `.0` 曲目键、五档 Data 单位格式化）、Phi 3 + Best 27 总 RKS 计算与历史对比；低清缩略图优先的 760px 晶透 B30 查分卡；单曲个人成绩卡（EZ/HD/IN/AT）；满铺无框猜曲绘（540×405 / 760×428）与开字母小游戏（中文指令免空格、包裹符号清洗、5 分钟 TTL 互动自动续期）。
- **全站卡片字体栈升级（`pkg/plugin/pluginkit`）**：玻璃海报与媒体卡片统一优先使用 HarmonyOS Sans SC / MiSans / Sarasa UI SC / PingFang SC / Noto Sans CJK SC 主字体栈，等宽命令字体优先 JetBrains Mono / Cascadia Mono / Sarasa Mono SC，逐级回退系统字体；仓库不分发任何字体文件。
- **`pixiv` 与 `mcbridge` 修复**：`pixiv` 与 `mcbridge` 帮助卡接入共享晶透背景与标准海报几何；`pixiv` 补齐未配置代理时继承环境代理、不再向图片域名转发 Cookie、作品缺图时给出明确提示。
- 内置插件总数更新为 50 个，并同步补齐 `mcbridge` / `pixiv` / `phigros` 的文档与指令速查条目。

## 开发与验证

```powershell
# 全量门禁：四个 Go module 统一执行 gofmt + 单元测试 + build + vet
.\scripts\Verify-All.ps1 -Level Full -Parallelism 1

# 单模块测试与竞态检测（-race 需开启 CGO 并配置 GCC 工具链）
Set-Location .\Otonashi
go test ./... -count=1
go test -race ./... -count=1

Set-Location ..\go-render
go test ./... -count=1
go test -race ./... -count=1
```

完整验证覆盖四个 Go module：`Otonashi/`、`go-render/`、`bench/` 与 `bench/tools/sqlite-diag/`。离线测试仅监听临时回环端口，不连接真实 QQ；真实浏览器渲染联调需显式提供 `RENDER_INTEGRATION_URL`。

## 安全与发布规范

- 严禁提交 `config.local.yaml`、`*.local.yaml`、真实 token、运行 SQLite、日志或构建产物；公开仓库仅保留 `Otonashi/config.example.yaml` 占位模板。
- `data/`、`logs/`、`bin/`、`mysy2/`、`docs/evidence/`、`reference/` 与构建缓存均已由 `.gitignore` 排除。
- `miao.profile` 通过 `OTONASHI_MIAO_RESOURCE_ROOT`、`MIAO_LIVE_RESOURCE_ROOT` 等环境变量只读引用本机资源根；本仓库不包含 TRSS-Yunzai、miao-plugin 或 liangshi-calc 的上游 JS 源码。
- 反向 WS、Web 控制面与默认渲染服务均限定监听回环地址；对外暴露时必须配置鉴权 token 并限制网络入口。

## 第三方与许可证

本项目采用 [MIT License](./LICENSE)。

- `Otonashi/plugins/logier/assets/tarot.json` 为 logier-plugin 的静态数据副本（MIT，版权归 2024 logier），归属与边界说明见 `tarot.NOTICE.md`。
- Go 依赖版本以各模块 `go.mod` / `go.sum` 为准，按各自许可证分发；本仓库不 vendoring 第三方 Go 源码。
- 行为参照口径：原版 TRSS-Yunzai 为 GPLv3，logier-plugin 与 yunzai-plugin-deer-pipe 为 MIT。本项目仅参考功能行为与接口做纯 Go 净室重写，不复制上游 JavaScript 源码。
