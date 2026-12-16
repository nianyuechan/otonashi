# Otonashi（音无）

[![CI](https://github.com/nianyuechan/otonashi/actions/workflows/ci.yml/badge.svg)](https://github.com/nianyuechan/otonashi/actions/workflows/ci.yml)
![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![OneBot v11](https://img.shields.io/badge/OneBot-v11-2F6FEB)
![License: MIT](https://img.shields.io/badge/License-MIT-brightgreen)
![Pure Go](https://img.shields.io/badge/Pure%20Go-no%20Node.js%20%2F%20Chromium-4B5563)

Otonashi 是一个面向 **OneBot v11** 的 Go 原生机器人框架，定位为可直接二次开发的“开源 1.0 框架底座”。它把原 TRSS-Yunzai / logier / deer 生态中的常用能力重写为 Go 插件，但**不是** JavaScript 插件宿主的逐行替代：主程序负责协议接入、事件分发、插件生命周期、存储与权限，复杂卡片交给独立的 `go-render` 进程。交付形态是一个**纯 Go 单二进制**：不捆绑 Node.js 或 Chromium，页面渲染直接复用本机已安装的 Edge / Chrome。

## 项目定位

- **主程序纯 Go**：不依赖 Node.js，不在主进程内编译或拉起 Chromium。
- **渲染物理隔离**：`go-render` 是独立二进制、独立进程，只通过 HTTP 与主程序通信；渲染失败不会阻塞消息链路，自动降级为文本。浏览器不随仓库捆绑，复用本机已安装的 Edge / Chrome（由 `-chromium` 或 `CHROMIUM_PATH` 指定）。
- **面向二次开发**：稳定的插件 SDK、能力声明、规则仲裁、会话/任务、SQLite/Redis KV 与可选发送扩展。
- **可单机部署**：默认 SQLite，本地图片素材只读快照，状态端点默认关闭，适合从个人机器人到多账号小规模部署。

## 架构亮点

```text
OneBot v11 协议端
        │  正向 WS / 反向 WS
        ▼
┌─────────────────────────────┐
│ Otonashi（纯 Go 主程序）     │
│ 接入 → 分发 → 插件 → 存储    │
└──────────────┬──────────────┘
               │ POST /v1/render（HTTP）
               ▼
┌─────────────────────────────┐
│ go-render（独立进程）        │
│ Chromium 页面池 → PNG        │
└─────────────────────────────┘
```

- **正/反向 WebSocket**：既可作为客户端连接 NapCat / Lagrange / SnowLuma 等协议端，也可开启反向 WS 服务端，让协议端主动连入。
- **多账号**：`onebot.accounts` 按 `self_id` 建立独立连接；入站事件绑定来源账号，出站可按事件账号或显式 `AccountID` 路由。
- **插件化**：内置系统、签到、运势、老婆、算卦、塔罗、表情包、CP、鹿管、网页检查、椰奶、水群统计、平台解析、土块表情包等切片；插件声明能力后由核心注入消息、渲染与存储。
- **并发与可观测性**：分区保序分发、队列满快速丢弃并计数、handler 超时、插件停止排空、可选只读 `/status` 端点。
- **存储并发**：SQLite 默认 WAL + `busy_timeout`；跨请求读改写使用 `SetNX` / `CompareAndSwap` 原子原语；可选 Redis 后端。
- **渲染契约**：`go-render` 提供 `POST /v1/render`、`GET /healthz`、`GET /readyz`、`GET /metrics`；渲染请求可启用 Bearer 鉴权，页面默认禁止外部网络。
- **网页检查（可选）**：`go-render` 另有默认关闭的 `POST /v1/webpage`，使用独立浏览器池与进程级 SSRF 代理处理外网截图/正文；`plugins/webpage` 提供 `#网页截图`、`#解析网页`、`#http状态`，静态 HTTP 路径不依赖浏览器。
- **发送扩展**：稳定的 `Sender` 之外，按需提供合并转发 `ForwardSender` 与主动戳一戳 `PokeSender`，不破坏既有插件。

## 目录结构

```text
Otonashi/                 主程序：协议、分发、插件、存储、渲染客户端
go-render/                独立渲染服务：Chromium 页面池、探针、指标
bench/                    基准与压测
docs/adr/                 架构决策记录
scripts/                  构建、验证与启动脚本
```

## 快速开始

### 环境要求

- Go `1.27.4` 或兼容版本；竞态测试需要可用的 CGO 工具链。
- Chromium、Chrome 或 Edge 的可执行文件路径。
- 一个 OneBot v11 协议端，例如 NapCat、Lagrange 或 SnowLuma。

### 1. 编译

在代码根目录执行：

```powershell
Set-Location .\Otonashi
go build -o ..\bin\otonashi.exe .\cmd\Otonashi

Set-Location ..\go-render
go build -o ..\bin\go-render.exe .\cmd\renderer

# 回到代码根目录
Set-Location ..
```

### 2. 启动渲染服务

```powershell
.\bin\go-render.exe `
  -addr 127.0.0.1:8080 `
  -chromium "<chromium-path>" `
  -concurrency 2 `
  -queue-size 16
```

`go-render` 的 `-addr` 必须与 Otonashi 配置中的 `render.url` 一致。没有 Chromium 时可通过 `CHROMIUM_PATH` 指定路径。`config.example.yaml` 与 `go-render -addr` 的默认端口均为 `8080`；一键脚本 `scripts/start-otonashi.ps1` 默认以 `-RenderAddr 127.0.0.1:18080` 启动，使用脚本时请通过 `-RenderAddr` 或 `render.url` 把两边保持一致即可。

### 3. 准备配置

首次运行且配置文件不存在时，Otonashi 会生成一份带中文注释的模板并退出：

```powershell
Set-Location .\Otonashi
..\bin\otonashi.exe -config .\config.yaml
# 编辑 config.yaml，填入 onebot.access_token 后重新启动
```

也可以直接复制示例：

```powershell
Copy-Item .\Otonashi\config.example.yaml .\Otonashi\config.local.yaml
# 编辑 config.local.yaml：至少填写 onebot.access_token，
# 并把 render.url 改成当前 go-render 的地址。
```

不要把真实 token 提交到仓库；`.gitignore` 已忽略 `config.local.yaml`、`*.local.yaml`、运行数据与日志。

### 4. 启动 Otonashi

```powershell
Set-Location .\Otonashi
..\bin\otonashi.exe -config .\config.local.yaml
```

Windows 下也可以在代码根目录使用一键脚本。脚本是 UTF-8 无 BOM 且含中文注释，**必须用 PowerShell 7（`pwsh`）或 `start-otonashi.bat`**；Windows PowerShell 5.1 的 `powershell.exe` 会按 GBK 解码并直接报语法错误：

```powershell
pwsh -NoLogo -NoProfile -ExecutionPolicy Bypass -File .\scripts\start-otonashi.ps1 -Background -AllowWebpage -StatusAddr 127.0.0.1:6061
# 或（内部自动优先 pwsh）
.\scripts\start-otonashi.bat
```

脚本会先启动 `bin\go-render.exe` 并等待 `/readyz`，再启动 `bin\otonashi.exe`；退出时清理本次启动的渲染进程。

- `-AllowWebpage`：为 `go-render` 启用独立网页池，默认关闭的 `webpage*` 插件需要它，否则相关切片不可用。
- `-StatusAddr 127.0.0.1:6061`：覆盖 `observability.status_addr`，打开只读 `/healthz`、`/status`；不带则不监听，状态只能看控制面或日志。
- `-Background`：启动后退出终端，两个进程独立常驻；Windows 下优先以 `CREATE_BREAKAWAY_FROM_JOB` 脱离宿主作业对象，受限时自动回退到常规启动方式。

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

- `request_timeout` 默认 **30s**：QQ 图片上传经外部 Highway 网络，可能明显慢于普通文本发送；30s 可避免 109 KB 级卡片在 10s 处误报超时。
- `read_limit` 默认 16 MiB，用于大图与合并转发入站帧。
- 正向连接与反向连接可以同时存在。

反向 WS：

```yaml
onebot:
  reverse_ws:
    enabled: true
    listen: "127.0.0.1:3002"
    path: "/onebot/v11/ws"
    access_token: ""   # 留空时复用 onebot.access_token
```

协议端连接 `ws://127.0.0.1:3002/onebot/v11/ws`，并携带：

```text
Authorization: Bearer <token>
X-Self-ID: <机器人账号>
```

多账号：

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

`accounts` 为空时保持原有单连接模式；`self_id` 必须为正数，事件按来源账号隔离。

### 渲染

```yaml
render:
  url: "http://127.0.0.1:8080"
  timeout: 15s
  max_retries: 1
  max_concurrent: 4
  fallback_text: "图片暂时不可用"
  auth_token: ""   # 与 go-render 的 -auth-token 保持一致时启用
```

渲染不可用、超时或请求失败时，插件会收到可读的文本降级结果，不会阻塞事件分发。示例使用默认端口 `8080`；若由 `scripts/start-otonashi.ps1` 按默认 `-RenderAddr 127.0.0.1:18080` 启动，请把 `render.url` 改为对应地址（或显式传 `-RenderAddr 127.0.0.1:8080`）。

### 存储与权限

```yaml
storage:
  backend: sqlite
  path: "data/plugin-state.sqlite"

plugins:
  masters:
    10001: [123456]
```

- 默认 SQLite 使用 WAL、`busy_timeout(5000)` 与 `synchronous(NORMAL)`。
- `plugins.masters` 按机器人账号配置主人用户 ID；`#撤回`、`#重载配置` 仅主人可用，`#状态` 对主人显示完整面板、对其他用户只回会话回执。
- `#重载配置` 只重载插件配置；连接、权限策略与存储变更仍需重启。

## 内置插件

默认装配加载的插件分三类：

- **业务插件**：`builtin.system`、`builtin.debug`（`debug.enabled: true` 时加载）、`logier.*`、`deer.core`、`speech`。
- **领域插件**：`memes.core`、`miao.profile`、`rconsole`、`webpage` / `webpage.github` / `webpage.auto`、`stats`、`yenai.assistant` / `yenai.state` / `yenai.nsfw`。
- **扩展插件（11 个）**：`gomoku`、`texttools`、`reminder`、`idiom`、`minigames`、`rhythmsign`、`anime`、`notecard`、`bakery`、`party`、`p520`。

完整明细见下方折叠表。

<details>
<summary>内置插件明细表（业务插件、领域插件与 11 个扩展插件）</summary>

默认装配加载以下业务插件（`builtin.debug` 仅在 `debug.enabled: true` 时加载）：

| 插件 | 功能 |
| --- | --- |
| `builtin.system` | 全局帮助、状态、撤回、配置重载 |
| `logier.sign` | 每日签到/打卡与签到卡片 |
| `logier.jrys` | 今日运势、悔签 |
| `logier.marry` | 今日老婆 |
| `logier.suangua` | 算卦、悔卦 |
| `logier.tarot` | 塔罗牌、占卜、彩虹塔罗 |
| `logier.cpmaker` | 今日 CP 卡片（群聊） |
| `logier.hello` | 早安/午安/晚安等问候语 |
| `logier.emojihub` | 本地表情包仓库（需配置素材） |
| `logier.customapi` | 配置化字面量图片/文字命令 |
| `logier.help` | 鸢尾花兼容的卡片帮助菜单 |
| `logier.poke` | 戳一戳回应 |
| `logier.welcome` / `logier.exit` | 入群欢迎 / 退群通知 |
| `deer.core` | 鹿管、补鹿、戒鹿、鹿友与群榜 |
| `speech` | 群聊发言次数/字数日周月年与总榜、个人跨群报告、群/全局统计与分级成就 |
| `builtin.debug` | `#note`、`#render`、`#session` 调试能力 |

默认装配还会加载以下领域插件：`memes.core`、`miao.profile`、`rconsole`、`webpage` / `webpage.github` / `webpage.auto`、`stats`（`miao.profile` 未设置 `OTONASHI_MIAO_RESOURCE_ROOT` 时休眠，`webpage*` 与 `yenai.nsfw` 默认关闭），以及通过 `cmd/Otonashi/main.go` 的 `ExtraPluginsWithDeps` 注入共享服务的 `yenai.assistant` / `yenai.state` / `yenai.nsfw`（`speech` 见上表）：

| 插件 | 功能 |
| --- | --- |
| `memes.core` | 土块表情包合成：内嵌词库、远程生成器客户端与本地生成服务托管（优先级 38，`Accept` 钩子参与匹配） |
| `miao.profile` | 喵喵角色面板兼容切片：`#<角色>面板`、`#<角色>伤害`、`#<角色>圣遗物`/`遗器`、`#面板列表`、`#更新面板`、`#面板帮助` 等（需资源根环境变量） |
| `rconsole` | 平台解析与点歌：B 站/抖音/小红书/小黑盒/米游社链接与 QQ 卡片解析，`#点歌`/`#播放`/`#听N` 网易云公开点歌，`#R帮助` 菜单卡 |
| `webpage` / `webpage.github` / `webpage.auto` | 网页检查三切片：`#网页截图`、`#解析网页`、`#http状态`；GitHub 裸链接预览；普通裸链接自动解析（默认关闭，浏览器路径需 go-render `-allow-webpage`） |
| `stats` | 插件与指令触发统计的只读展示面：`#指令排行`、`#全局指令统计`、`#指令统计 <关键词>` |
| `yenai.assistant` / `yenai.state` / `yenai.nsfw` | 椰奶插件组：事件通知、助手发送、申请登记、只读成员查询、引用式 `#撤回` 分级与 `#椰奶帮助`；`#椰奶状态` 状态卡；默认关闭的 NSFW 子组（白名单 + 显式开启双门禁） |

### 扩展插件（11 个）

由 `cmd/Otonashi/main.go` 的 `extensionPluginsWith` 装配，只依赖 `pkg/plugin/sdk`、`pkg/plugin/pluginkit` 与标准库；各自用 `ConfigSchema()` 声明 `enabled`（默认 `true`），控制面可按账号/群单独关闭，关闭后指令即时静默、帮助目录即时消失。

| 插件 | 主要指令与功能 |
| --- | --- |
| `gomoku` | 群聊五子棋：`#五子棋`、`#落子 H8`、`#棋盘`、`#弃子` |
| `texttools` | 离线文字工具：`#文字工具`、`#进制转换`、`#URL编码/解码`、`#Unicode编码/解码`、`#ASCII编码/解码`、`#HEX编码/解码`、`#去空格` |
| `reminder` | 定时提醒：`#N后提醒 正文`、`#我的提醒`、`#取消提醒`、`#提醒帮助` |
| `idiom` | 表情猜成语：`#猜成语`、`#表情猜成语`、`#成语答案` |
| `minigames` | `#小游戏帮助`、`#猜拳`、`#练习记忆力`、`#21点`、`#多人21点`、`#给我点颜色看看` |
| `rhythmsign` | `#pgr今日人品` / `/phi jrrp` 每日节奏签（图片卡可关） |
| `anime` | `#今日番剧` / `#番剧`（固定端点、零重定向） |
| `notecard` | `#md <正文>` 离线 Markdown 排版卡（仅核心主人） |
| `bakery` | `#面包帮助`、`#面包商店`、`#买面包`、`#啃面包`、`#面包记录`、`#面包排行` |
| `party` | `#派对帮助`、`#大话骰`、`#你说我猜`、`#一站到底`、`#故事接龙` |
| `p520` | 年度 520 卡池：`520卡池`、`咱俩试试？` |

</details>

## Web 控制面（ADR 0025）

最小配置（参数名与 `Otonashi/config.example.yaml` 一致）：

```yaml
control:
  enabled: true
  listen: "127.0.0.1:6060"
  token: "replace-with-control-token"
  session_ttl: 8h
```

- **插件套件开关与分层热生效**：插件套件聚合视图与弹窗内子功能切换；`plugins.settings` 的 `defaults`/`user`/`groups` 分层配置热生效。
- **只读运行日志**：单二进制内嵌前端，提供只读运行日志与帮助卡。
- **一次性直达登录**：机器人私聊发送 `#音无登录` 可获得一次性直达链接，前端自动兑换 HMAC 会话。

`control.listen` 必须为回环地址，`control.token` 必填（环境变量 `OTONASHI_CONTROL_TOKEN` 可覆盖），`control.session_ttl` 默认 8h（1m–168h）。未启用时不监听端口、不启动协程；未鉴权的 `/api/*` 一律 401。

## 指令一览

`#` 在部分命令中可省略；实际可见菜单会按插件运行状态、账号/群启用状态与权限过滤。

### 全局指令

| 指令 | 权限 | 说明 |
| --- | --- | --- |
| `#帮助` / `#菜单` / `#help` | 所有人 | 自动汇总当前已加载插件的可用指令 |
| `#状态` / `#统计` | 所有人；主人显示完整面板 | 运行时长、账号在线、连接、分发与插件计数 |
| `#撤回` | 主人 | 引用一条消息后撤回目标与命令消息 |
| `#重载配置` | 主人 | 重载插件配置，不重启连接与存储 |

### 常用插件指令

<details>
<summary>常用插件指令速查表</summary>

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
| `logier.customapi` | 配置的字面量命令；`#图片指令` 查看当前可用目录 |
| `logier.help` | `#logier帮助`、`#鸢尾花帮助`、`#iris帮助` 等兼容别名 |
| `deer.core` | `鹿`、`补鹿N`、`戒鹿N`、`看鹿`、`鹿榜`、`戒鹿榜`、`帮鹿…`、`添加鹿友…`、`绝交鹿友…`、`我的鹿友` |
| `speech` | `#水群排行[日\\|周\\|月\\|年\\|总]`、`#水群总榜`、`#水群查询[@成员\\|QQ号]`、`#水群查询群列表`、`#水群群统计`、`#水群全局统计`、`#水群成就`、`#水群专属成就`、`#水群设置`、`#水群帮助`；主人可用 `#水群设置 <项> <值>`、`#水群设置重置`、`#水群清除统计` |
| `builtin.debug` | `debug.enabled: true` 后可用 `#note`、`#render`、`#session` |
| `memes.core` | 直接发送土块表情包关键词/模板（如 `抱` 等内嵌语料）；`#土块表情开启/关闭`、`#土块表情列表` |
| `miao.profile` | `#<角色>面板`、`#<角色>伤害`、`#<角色>圣遗物`/`遗器`、`#面板列表`、`#更新面板`、`#面板帮助` |
| `rconsole` | 平台链接/分享卡片自动解析；`#点歌 <歌名>`、`#播放 <歌名>`、`#听N`、`#R帮助` |
| `webpage` / `webpage.github` / `webpage.auto` | `#网页截图 <url>`、`#解析网页 <url>`、`#http状态 <url>`；GitHub 与普通裸链接自动解析（需在设置中开启） |
| `stats` | `#指令排行`（群内，可带 `今日`/`本月`/`累计`）、`#全局指令统计`、`#指令统计 <关键词>` |
| `yenai.assistant` / `yenai.state` | `#椰奶` / `#椰奶帮助`、`#椰奶状态` / `#椰奶状态pro`、`#取直链`、`#取face`、`#看头像`/`#取群头像`、引用式 `#撤回`、`#查看原图` 等（详见帮助卡与 ADR 0026） |

</details>

戳一戳回应（`logier.poke`）由 `notice.notify.poke` 事件触发；入群/退群通知由群通知事件自动触发，不是文字命令。

## 验证

```powershell
# 收口门禁：四个 Go module 统一 gofmt + 单元测试 + build + vet
.\scripts\Verify-All.ps1 -Level Full -Parallelism 1

# 也可在单个模块内直接跑测试
Set-Location .\Otonashi
go test ./... -count=1
go test -race ./... -count=1

Set-Location ..\go-render
go test ./... -count=1
go test -race ./... -count=1
```

完整验证实际覆盖四个 Go module：主模块 `Otonashi/`、渲染服务 `go-render/`、压测 `bench/` 与 SQLite 诊断 `bench/tools/sqlite-diag/`。收口统一使用 `scripts/Verify-All.ps1 -Level Full -Parallelism 1`：它通过 `scripts/Test-Go.ps1` 依次对四个模块执行 gofmt、`go test`、`go build` 与 `go vet`，并把带完整 HEAD 与耗时的日志写入 `-LogDirectory`（默认 `bench/env/results`）；`-Level Fast` 只做格式、构建与 `vet`，不能替代 Full。`-race` 需要启用 CGO；本机可先准备可用的 gcc 工具链。离线测试只监听临时端口，不会连接真实 QQ；真实渲染联调需显式提供 `RENDER_INTEGRATION_URL`。

## 安全与发布

- 不要提交 `config.local.yaml`、`*.local.yaml`、真实 token、运行 SQLite、日志或构建产物；公开仓库只保留 `Otonashi/config.example.yaml` 这类占位示例。
- `data/`、`logs/`、`bin/`、`mysy2/`、`docs/evidence/`、`reference/` 与构建缓存均由 `.gitignore` 排除，不会随公开仓库分发。
- miao 的 `liangshi-calc` / 角色元数据通过 `OTONASHI_MIAO_RESOURCE_ROOT`、`MIAO_LIVE_RESOURCE_ROOT` 等环境变量引用本机只读资源根；仓库不包含 TRSS-Yunzai、miao-plugin 或 liangshi-calc 的上游 JS 源码。
- 反向 WS 默认监听回环地址；对外暴露时必须配置 token 并限制网络入口。
- `/healthz` 与 `/metrics` 有意免鉴权且不暴露敏感信息；`/v1/render` 可启用 Bearer 鉴权。

## 第三方与许可证

本项目采用 [MIT License](./LICENSE)。

- `Otonashi/plugins/logier/assets/tarot.json` 为 logier-plugin 的静态数据副本，MIT，版权归 2024 logier；归属、文件哈希与素材边界见 `tarot.NOTICE.md`。
- Go 依赖版本以四个模块的 `go.mod` / `go.sum` 为准，各依赖按其自身许可证分发；本仓库不 vendoring 第三方 Go 源码。
- 行为参照口径：原版 TRSS-Yunzai 为 GPLv3，logier-plugin 与 yunzai-plugin-deer-pipe 为 MIT。本项目只参考行为与接口做纯 Go 重写，不直接复制上游 JavaScript 源码；如后续引入上游代码或素材，必须在对应目录补充版权与许可证声明。
