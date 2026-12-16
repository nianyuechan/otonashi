# ADR 0028：启动脚本显式参数引用与 memes 可用性探测异步化

- 状态：已采纳（2026-12-11）
- 相关代码：`scripts/start-otonashi.ps1`、`Otonashi/plugins/memes/plugin.go`
- 相关测试：`Otonashi/plugins/memes/plugin_test.go`、`Otonashi/plugins/import_boundary_test.go`
- 相关文档：`docs/plugin-development.md` §1/§4、`docs/README-Otonashi.md`、`docs/INDEX.md`
- 取代关系：不取代 ADR 0010 的插件装配契约；只改变启动脚本的参数拼接方式与 `memes.core` 的启动期探测调度

## 背景

### 1. 启动脚本的 Chrome 路径

`scripts/start-otonashi.ps1` 把 go-render 参数放进 `string[]`，其中 Chrome 路径和 `-render-file-root` 由调用方额外包了一层双引号，再交给 `Start-Process -ArgumentList $Arguments`。上一轮实际启动时 go-render 报：

```text
renderer startup failed: create browser page 1: start browser: chrome failed to start:
```

任务书据此判断“含空格的 Chrome 路径被数组参数截断”。但最小复现并不支持这个结论：

- 用 `argdump.exe` 打印真实 `os.Args`；
- PowerShell 7.6.11 与 Windows PowerShell 5.1 下，`@('-chromium', '"C:\Program Files\Google\Chrome\Application\chrome.exe"')` 都还原为单个参数 `C:\Program Files\Google\Chrome\Application\chrome.exe`；
- 只有**不加内层引号**的 `@('-chromium', 'C:\Program Files\Google\Chrome\Application\chrome.exe')` 才会在空格处分裂成两个参数；
- 直接把带字面双引号的路径传给 go-render，报错是 `exec: "C:\\Program": executable file not found`，与上轮日志中的 `chrome failed to start` 不同。

因此，上轮日志只能证明 Chromium 进程没有起来，不能证明 argv 被截断；更可能是旧 Chrome 子进程/配置目录的瞬态问题。无论根因是哪一种，脚本继续依赖 `Start-Process` 对 `string[]` 的隐式 join 与内嵌引号处理都不够确定，本轮把参数拼接改成显式、可验证的 Windows 命令行引用。

### 2. `memes.core` 启动期同步打公网

`plugin.Start` 在 `p.server.start(ctx)` 之后同步调用 `p.refreshAvailableTemplates(ctx)`，后者通过 `availableKeys` 发 `GET {base}/keys`。HTTP 客户端总超时 15s，拨号 5s、TLS 握手 5s；网络不可达时失败虽然回落到全量语料，但 `Start` 会一直等到请求超时或 ctx 取消。上一轮 Full 门禁因此出现：

```text
WARN meme availability lookup failed ... context canceled
FAIL TestRunStopsControlPlaneOnCancellation: control plane did not start with Run
FAIL TestReverseWSServesEventsAndOutboundActions: application Run() error = start plugin "memes.core": context canceled
```

这也违反 `docs/plugin-development.md` §1「默认离线：不发真实公网请求；远程能力必须显式配置并由部署者打开」：`Start()` 当前是无条件发请求。`OTONASHI_MEMES_EMBED_SERVER=0` 只让本地 Python supervisor 变成 no-op，并不会跳过这次探测。

## 决定

### 1. 启动脚本：每个参数显式引用，拼成一条命令行

`start-otonashi.ps1` 新增两个纯函数：

- `ConvertTo-ProcessArgument`：按 Windows 命令行规则给单个参数加引号，处理空格、内嵌双引号、参数末尾反斜杠；
- `Join-ProcessArguments`：把 `string[]` 逐项引用后用空格拼成一条命令行。

`Start-LoggedProcess` 只把这条**单个字符串**交给 `Start-Process -ArgumentList`；调用方传原始值，不再自己包 `"`。这样：

- Chrome / Edge / Tabbit / 自定义 `CHROMIUM_PATH` 只要路径含空格，都由同一规则处理；
- `-config`、`-render-file-root` 等路径不再依赖调用方是否记得加引号；
- 不改变 `-SkipBuild` / `-NoRender` / `-KeepLogFiles` / 日志重定向 / 环境变量保留 / `-Background` 语义。

最小复现与修后 argv 验收见 `verification-logs/<本轮目录>/`（启动脚本证据与 `argdump` 输出）。

### 2. `memes.core`：把可用性刷新改成一次性 SDK Task

`Register` 新增：

```go
router.Task(sdk.Task{ID: "memes.availability", Every: 0}, p.refreshAvailableTemplatesTask)
```

`Start` 只保留 `p.server.start(ctx)`，不再发任何网络请求。任务在 `Run` 全部插件 `Start` 成功后由插件管理器启动，流程为：

1. 从任务 ctx 派生 **3s** 预算（`memeAvailabilityTimeout`）；
2. 调 `availableKeys`；
3. 成功则 `indexPtr.Store(currentIndex().filter(available))`；
4. 失败/超时/取消则记录 warn，保留当前全量语料。

3s 小于 `pluginmanager.DefaultShutdownTimeout`（5s），保证 Stop 阶段取消任务后能在管理器预算内退出；HTTP 请求本身使用 `NewRequestWithContext`，取消会中断拨号/TLS/响应读取。

### 3. 生命周期与停机顺序

任务不使用插件自己创建的 goroutine。插件管理器在 `beginStop` 中先 `quiesce`（取消 `run.ctx`），等待 `run.wg` 与每个插件的 `run.wg`，然后才按逆序调用各插件 `Stop`。因此：

- 探测任务在 `Stop` 钩子之前已经收到取消并结束；
- `Stop` 里的 `p.client.close()` 不会与在途探测并发关闭连接池；
- 任务 panic 由 `callTask` 的 recover 转为错误日志，不会逃出 handler 隔离边界；
- 任务只跑一次（`Every: 0`），不做周期重试，不改变既有“失败保留全量”的语义。

### 4. 语义保持

- 探测成功时仍按 live `/keys` 过滤 accept 索引，`TestStartFiltersUnavailableTemplates` 的过滤结果不变；
- 探测失败时仍保留 768 条全量语料，`TestStartKeepsCorpusWhenKeysUnavailable` 的语义不变；
- 远程生成、匹配、语料、卡片版式、配置键、`Descriptor.ID`、KV 前缀均不变；
- 远程探测不进入任何消息处理路径；普通聊天仍然只走 trie。

### 5. 2026-12-15 补遗：监督探针可取消与按代不重叠（P2-08）

- `probe` 拆为带 `context` 的 `probeContext`（`http.NewRequestWithContext`）；`waitHealthy` 改为 `waitHealthyContext`，用计时器与 `ctx.Done()` 立即响应取消，同时保留 `probe()` / `waitHealthy(timeout)` 兼容既有测试与调用。
- 每次 `start(ctx)` 为 `watch` 创建独立监督代（`watchCtx`/`cancel`、`stopCh`、`doneCh`），不再复写上一代通道；若上一次 `stop(ctx)` 超时留下未退出的监督协程，`start` 必须先取消并等待其 `doneCh`（或等待 `ctx.Done()` 返回错误），绝不产生两个并行 `watch`。
- `stop(ctx)` 返回收口结果：向当前代发停止信号并取消其 `watchCtx`，在 `ctx.Done()` 与 `memeProcessKillTimeout` 较早者等待 `doneCh` 后清理 owned 子进程；超时返回 `ctx.Err()` 或 `memes supervisor stop timed out`。`plugin.Stop(ctx)` 先调用 `server.stop(ctx)`，无论是否出错都执行 `client.close()`，最后把错误返回给管理器，不再吞错。

## 后果

- 网络完全不可达时，`Start()` 不再被 `/keys` 阻塞。单测用阻塞 `/keys` 的 fixture 实测 `Start` 在 `0 ns` 返回（低于计时器分辨率，即 <1µs）；实际冷启动把 `OTONASHI_MEMES_BASE_URL` 指向拒绝连接的本地端口后，控制面在 `15:32:10.180` 开始监听、可用性探测在 `.183` 记录 `keeping full corpus`、OneBot 在 `.192` 连接，探测只晚于控制面 3ms，没有阻塞启动。
- 控制面、反向 WS 与 Full 门禁不再因为 `memes.core` 的启动期请求出现 `context canceled` / `did not start` / `did not bind` 级联。
- 探测在后台完成前，不支持的模板可能短暂仍可命中；探测成功后自动收敛。失败时维持全量语料，这是既有行为，不是新回归。
- 启动脚本对含空格路径的行为从“依赖隐式数组 join”变为“显式命令行引用”，可由 `argdump` 和实际 `-Background` 冷启动双重验证。实际冷启动使用指向 Chrome 安装目录的含空格目录 junction 作为自定义 `CHROMIUM_PATH`，go-render `/readyz` 返回 `browser_alive=true`、`browser_generation=1`，`6060` / `6061` / `18080` 均监听。
- 若未来需要真正“默认关闭远程能力”，还需单独设计配置开关；本轮不新增配置键，避免改变 `memes.core` 的既有配置面。

## 备选方案与被否原因

- **只把 `refreshAvailableTemplates` 包成 `go func()`，在插件内自建 WaitGroup**：可行，但会把任务生命周期、panic 隔离和 Stop 等待复制到插件里；SDK 已有 `Task{ID, Every}` 与管理器统一 drain，重复实现更容易漏掉 Stop 顺序。
- **只给 `availableKeys` 加 2s 超时，仍同步调用**：`Start` 仍会阻塞最多 2s，网络不可达时多个 E2E/插件实例叠加仍可能拖慢启动；且没有回答“默认离线”的结构性问题。
- **新增配置开关，默认关闭探测**：默认部署就永远不做可用性过滤，`/keys` 的 live 语义失效；还需要新增 YAML 键、控制面 Schema 与迁移说明，收益小于一次性 Task。
- **继续依赖 `Start-Process -ArgumentList` 的数组隐式 join**：最小复现显示当前版本可用，但行为依赖 PowerShell 版本与调用方是否预加引号；显式拼接更容易审计和测试。
- **用 `ProcessStartInfo.ArgumentList` + 手工异步重定向**：.NET 的逐参数 API 最稳，但需要自己管理 stdout/stderr 的异步复制与进程生命周期；本轮脚本已有 `Start-Process` 的重定向与日志约定，单命令行方案改动更小。
