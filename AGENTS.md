# Otonashi 协作约定

本文件记录仓库长期有效的工作约定。当前用户指令和本轮交接文件决定具体任务；用户明确调整约定时，以其最新要求为准。不要把历史报告中的 HEAD、领先提交数、迁移数量或浏览器版本当作当前事实，也不要把阶段任务永久写入本文件。

## 项目与工作位置

Otonashi（音无）是 TRSS-Yunzai 的 Go 重写。优先建设可验证的核心契约和可用业务能力，避免增加只有占位回复的迁移壳，或为凑用例数量反复验证无关功能。

当前 Windows 工作布局：

| 用途 | 绝对路径 |
| --- | --- |
| 工作根 | D:\Toshikoshi_chan\Agent\音无 |
| Git 仓库 | D:\Toshikoshi_chan\Agent\音无\音无 |
| 主模块 | D:\Toshikoshi_chan\Agent\音无\音无\Otonashi |
| 渲染模块 | D:\Toshikoshi_chan\Agent\音无\音无\go-render |
| 基准模块 | D:\Toshikoshi_chan\Agent\音无\音无\bench |
| SQLite 诊断模块 | D:\Toshikoshi_chan\Agent\音无\音无\bench\tools\sqlite-diag |
| 验证脚本 | D:\Toshikoshi_chan\Agent\音无\音无\scripts |
| 本机报告与运行证据 | D:\Toshikoshi_chan\Agent\音无\verification-logs |
| Go 工具链 | D:\Toshikoshi_chan\Agent\音无\tools\go |

默认终端目录可能仍指向故障 G:。每条命令显式指定正确的 F: 工作目录，不访问故障 G:，不使用 C: 旧代码快照代替当前仓库验收。工作位置有变化时先核对，再更新本约定；不要猜测路径。

命名约定（2026-11-17 起）：项目名、主模块目录、启动入口与二进制统一用 `Otonashi` / `Otonashi-bench`，不再带 `go-` 前缀；主模块 Go module path 为 `github.com/nianyuechan/otonashi/Otonashi`。`go-render`、`bench`、`bench/tools/sqlite-diag` 三个模块的路径与名字不变。`bench/env/go-yunzai` 是保留的既有运行时环境目录（含历史证据与配置），不改名；`bench/configs/config-render.yaml` 的 `[go-yunzai]` 调试文本属于固定基准证据，不随更名改写。历史报告与日志中的旧路径/命令是当时原文，不伪造重写；上游 TRSS-Yunzai 与 JS 源名称不改。

## 开始与范围控制

- 先核对实际 HEAD、分支、工作区和适用的下级 AGENTS.md，再读当前交接提示词及其引用的报告。按需读相关源码、ADR 和文档，不全盘扫描。
- 保留用户和其他 agent 的在途修改，包括未跟踪文件及同文件内的其他改动。先记录归属，能独立开展的工作继续推进；只有实际冲突且无法安全区分时才请求澄清。
- 用户要求实施时，完成实现、必要验证和交付，不停在计划；已经授权的步骤无需反复确认。
- 只读评审不擅自修复业务代码。复现、Go overlay 和评审证据优先放仓库外的独立证据目录。
- 当前轮次的起点、任务、批次和验收要求放交接提示词。本文件只维护跨轮规则。

## 架构与行为约束

- 保持默认离线。外部依赖通过明确接口注入；用临时夹具和 fake provider 验证，不悄悄接入公网、真实账号或生产服务。
- 稳定 SDK、能力白名单、运行代次、权限和资源所有权属于契约。缺少所需能力按既有语义注册失败；不要为了测试通过改为静默跳过插件。
- 产品插件不得 import internal/*；核心内部装配器和模块内测试按现有边界复用组件。接口变更先核对稳定性约定及相关 ADR，避免破坏旧实现。
- 新增或修改插件先读 `docs/plugin-development.md`：声明与能力、生命周期、KV 键与配置分层、卡片高度与渲染、缓存预算、测试分层与性能 harness 口径都在那里；与 ADR 0004/0010 冲突时以 ADR 为准。
- sdk.Stop 只停止当前插件的规则循环，后续插件仍可收到事件；priority 只决定顺序。不要把二者写成跨插件独占语义。
- 保持 bench 的 DisableBuiltinPlugins 隔离及既有规则集，未经任务明确要求不改性能基线或缩减门禁。
- 复用真实解码器、分发器、存储与业务处理器，避免测试另写一套业务实现。预期值根据契约独立审阅，不由实际输出自动生成后自证正确。
- 默认不新增第三方 Go 依赖；未获用户明确要求时不运行 -race 或长时间压力测试。用户明确要求竞态门禁时，用 `scripts/Test-Go.ps1 -Level Full -Race`（或等价的 `go test -race ./...`）执行，不得以「默认不跑」为由跳过。
- 不读取真实账号配置、凭据、生产数据或旧 Redis，不启动真实 QQ/旧 Node；只有用户明确授权的具体范围才可例外。

## 协作与提交

- 用户允许按需派子代理。可分派独立实现、源码阅读或复核；主代理明确文件所有权，并负责检查实际 diff、整合、验证和最终交付。
- 不让多个 agent 同时修改同一文件、操作 Git 暂存/提交，或同时运行重门禁。后批编辑不要提前混入前批验收。
- 按当前任务约定独立提交各实施批次；先检查暂存内容，只提交本轮拥有的改动。无关在途文件不能顺手提交。
- 默认不 push、不 amend、不 reset、不改写历史、不执行 git clean；用户后续明确要求的操作按其授权范围执行。
- 文本与提交消息使用 UTF-8 无 BOM。补修和勘误用追加提交，历史失败日志保留。
- 单独的文档或评审任务不要为了满足实施批次流程而擅自提交他人改动。

## 环境与验证

本机直接运行 Go 时使用以下位置，避免落回故障盘或其他旧环境：

~~~powershell
$env:GOROOT='D:\Toshikoshi_chan\Agent\音无\tools\go'
$env:GOPATH='D:\Toshikoshi_chan\Agent\音无\gopath'
$env:GOMODCACHE='D:\Toshikoshi_chan\Agent\音无\gopath\pkg\mod'
$env:GOCACHE='D:\Toshikoshi_chan\Agent\音无\gocache'
$env:GOTMPDIR='D:\Toshikoshi_chan\Agent\音无\gotmp'
$env:TEMP=$env:GOTMPDIR
$env:TMP=$env:GOTMPDIR
$env:GOTOOLCHAIN='local'
~~~

- 受影响包测试使用 -count=1 -p 1；脚本使用 -Parallelism 1。
- Fast 只有 gofmt/build/vet，不运行单测，不能当作单测或 Full 的替代品。
- 实施批次完成后，按交接要求在全部提交、工作区 clean 的最终 HEAD 运行四模块 Full：

~~~powershell
& 'D:\Toshikoshi_chan\Agent\音无\音无\scripts\Verify-All.ps1' -GoExecutable 'D:\Toshikoshi_chan\Agent\音无\tools\go\bin\go.exe' -CacheRoot 'D:\Toshikoshi_chan\Agent\音无' -LogDirectory 'D:\Toshikoshi_chan\Agent\音无\verification-logs' -Level Full -Parallelism 1
~~~

- Fast 使用同一命令，仅将 Level 改为 Fast。不得削减四模块检查，也不要因任意 60 秒阈值中断正常 Full。
- 记录每次验证的真实 HEAD、dirty 状态、命令、退出码、耗时与日志路径。提交前 dirty 验证不能写成提交后的 clean HEAD 验证。
- 最终验收后又改变仓库内容时，按改动影响补做验证；声称“最终 clean HEAD Full”必须有该 HEAD 对应的完整证据。
- 纯文档/指令文件变更只需核对内容、路径、编码与空白，不为此启动无关测试；只读复核按需要执行定向测试，不重复无关门禁。
- 通过后不因焦虑重复相同测试。只有新修改、失败或未解决疑点才扩大验证范围。

## 证据与交付

- 每轮证据放 verification-logs 下唯一目录，报告唯一命名，不覆盖旧输出。正式、脱敏且需要入库的证据遵循 docs/evidence-conventions.md。
- 明确区分：包单测、fake provider、fake OneBot、真实浏览器、真实协议端，以及历史沿用证据。已有 Full 日志核对不等于独立重跑 Full。
- synthetic/static-spec 回放不等于 Node 运行时黄金差分；临时图库不等于真实素材迁移；浏览器截图不等于真实 QQ 展示。未执行、SKIP 和 unsupported 均不能计为 PASS。
- 业务 HTML 未变且请求哈希相同时，可以说明沿用历史视觉证据；新 HTML 不能冒用旧图。浏览器是否可用先检查，缺失时按当前任务处理，不擅自安装或下载。
- 兼容差异标明“保留/有意改变/未解决”及依据。原版未完整迁移、旧数据未迁移或真实链路未验证时，不宣称整个插件、阶段或项目完成。
- 交付先说明结果、验证与限制，再给绝对路径链接。维护相关 README、兼容矩阵、质量计划和 INDEX 的受影响段落，避免机械复制长报告。

## 临时与过时文件清理

用户要求实际清理，不只在报告中写“已注意”。先检查本轮执行产物和已知临时位置，确认用途、引用、进程占用及是否仍作为证据，再处理明确无用的文件。

- 删除或移动前核对解析后的绝对路径仍在预期范围；Windows 使用原生 PowerShell 和 LiteralPath，不跨 shell 拼接删除，不穿越 junction/reparse point。
- 优先回收站；接口不可用或挂起时不要无界重试。本轮拥有且确认无用的临时物可精确删除，并如实记录。
- 不删除 Git、工具链、共享模块/构建缓存、mysy2、bench/env、用户数据，或被报告引用的日志、fixture、PNG、哈希、性能/PGO证据。
- Test-Go.ps1 已使用独占 build-output 并自动回收。验收后检查其残留，以及相关源码目录的 exe/test 和本轮 SQLite 临时文件；不要清理用户的正式程序或数据库。
- 清单记录绝对路径、文件数/字节数、删除依据、动作及保留项。确实没有额外待删物就记录 0，不为凑清理删除有效证据。
