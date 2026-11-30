# ADR 0010：插件渲染契约与内置业务插件的默认装配

- 状态：已采纳（2026-11-16，M4 B2 前置批次）
- 相关代码：`Otonashi/pkg/plugin/sdk`（`render.go`、`segment.go`、`Context.Render`、`TaskContext.Render`、`stability.go`）、`Otonashi/internal/plugin`（`render.go` 的 `scopedRenderer`、`manager.go`、`dispatch.go`、`lifecycle.go`）、`Otonashi/internal/app`（`render_bridge.go`、`app.go`）、`Otonashi/internal/render/client.go`
- 关联决策：ADR 0004（SDK 稳定性分级）、ADR 0008（插件动作与段构造器）、ADR 0009（`Querier` 与安全模板绑定）

## 背景

M4 B2 要迁移的两个 logier 业务插件（今日运势、每日签到）都是"状态 + 图像"业务：读 `KVStore` 维护跨日状态，再把一张卡片渲染成 PNG 发到群里。迁移前有两条互相牵制的硬约束：

1. **插件不该依赖 `internal/*`。** 业务插件位于 `Otonashi/plugins/`，可以直接 import `internal/render`，但那样插件就把 HTTP 请求体、Bearer token、错误分类、重试策略一起绑进了自己的编译单元。`internal/render` 是核心实现，随时可以内部重构（ADR 0002/0005/0006 已经改过三轮）。ADR 0009 的结论同样适用：把"能力"放进 SDK、把"实现"留在内部。
2. **`go-render` 在 M7 默认阻止一切非 `data:`/`about:`/`blob:` 子请求。** 任何引用外网字体/图片的 HTML 卡片在默认部署下都会渲染失败或被拦截，插件的卡片必须是纯内联的；这条约束属于模板作者，但契约本身应把"渲染可能整体失败"当作正常路径。

同时还有一个装配问题：`builtin.system` 与 `logier.poke` 已经由 `app.NewWith` 默认注册，`Otonashi-bench` 用 `Options.DisableBuiltinPlugins` 把它们排除，以保持基准规则集与阶段零完全一致。新增两个默认业务插件必须沿用同一开关，否则压测规则集会被悄悄改变，历史结果将不可比。

## 决定

### 1. 公开 `sdk.Renderer`，把 HTTP 细节留在 compositon root

```go
type Renderer interface {
    Render(context.Context, RenderRequest) (RenderImage, error)
    RenderWithFallback(context.Context, RenderRequest) RenderOutcome
}
```

- `RenderRequest{HTML, Options}`、`RenderOptions{Width, Height, DeviceScaleFactor, Timeout, WaitUntil, WaitSelector, OmitBackground}`、`RenderImage{Data, Width, Height}` 只描述"要渲染什么、拿到了什么"，不含 URL、鉴权、重试或 `code`/`status` 字段；
- `OmitBackground` 是默认关闭的增量选项；开启时对应线格式 `omit_background: true`，go-render 将 Chromium 默认背景设为透明并继续输出无损 PNG，供圆角卡片保留外圈 alpha。未开启的既有卡片仍使用原默认背景，行为不变。
- `Render` 返回成功图片或已分类的后端错误；`RenderWithFallback` 保证"要么图片、要么可读中文文案"，把错误分类文案的重复劳动从每个插件收回核心；
- 新增 `ErrRenderUnavailable`（核心未注入后端）与 `ErrRenderImageTooLarge`（超过单次发送上限），与既有的 `ErrNotRunning`、`ErrCapabilityRequired` 组成四个可区分状态；
- `MaxRenderImageBytes = 8 << 20`：8 MiB 的 PNG 经 `base64://` 后约 11 MiB，是"一张卡片不独占一次发送预算"的经验上限。超限不截断、不压缩，直接降级为文本。

`internal/app` 新增 `pluginRenderer` 适配器，把 `renderclient.Client` 桥接成 `sdk.Renderer`；`internal/plugin` 只持有 `sdk.Renderer`，不 import `internal/render`。SDK 侧因此保持"零 `internal/*` 依赖"，插件作者也不需要理解 `/v1/render`。

### 2. `Context.Render` / `TaskContext.Render` 是三层门控的非 nil 门面

`internal/plugin.scopedRenderer` 按固定顺序判断，与 `scopedQuerier`（ADR 0009）逐条对齐：

1. `run == nil || run.ctx.Err() != nil` → `sdk.ErrNotRunning`（插件停止/卸载/管理器关闭后，闭包里的渲染器立即失效）；
2. 描述符未声明 `sdk.CapabilityRender` → 包装 `sdk.ErrCapabilityRequired`（渲染是资源型能力，与只读查询同属"需要显式声明"的一类）；
3. `Options.Render == nil` → `sdk.ErrRenderUnavailable`（部署没接渲染服务，插件应降级而不是 panic）。

成功路径额外做两件事：**字节拷贝**（`Data` 是副本，插件改写不会污染后端或下一次调用）与**上限判定**（超过 `MaxRenderImageBytes` 返回 `ErrRenderImageTooLarge`）。`RenderWithFallback` 在门控失败时自己合成文案，在门控通过时沿用后端文案；后端返回"既无图片也无错误"这种违约结果时，也给出可读文案并把 `Err` 置为内部哨兵，插件永远不会拿到空卡片。

### 3. 段构造器补齐 `Text` / `ImagePNG`

`sdk.Text(string)` 与 `sdk.ImagePNG([]byte)` 与 `internal/message.Text` / `ImagePNG` 逐字段一致，`TestSegmentConstructorsMatchCoreEncoding` 增加两条互锁用例，`Data` map 每次新建。动机很直接：迁移插件时若继续手写 `map[string]any{"text": ...}` 和 `"base64://" + base64.StdEncoding...`，每个插件都会复制一份编码细节，任一处写错都只能在线上暴露。现有 `plugins/system`、`plugins/logier`（含占位表情源）与核心权限拒绝回复已改用构造器。

### 4. 默认装配沿用 `DisableBuiltinPlugins`

`app.NewWith` 在 `!opts.DisableBuiltinPlugins` 分支内注册内置业务插件（本轮起包括 `logier.jrys` 与 `logier.sign`）；`cmd/Otonashi-bench` 固定传 `DisableBuiltinPlugins: true`。渲染后端与插件的注入是两件独立的事：无论是否禁用业务插件，`Options.Render` 都注入，`#render` 调试命令与自定义 `ExtraPlugins` 仍然可用。

## 后果

- 业务插件只依赖 `pkg/plugin/sdk`，`internal/render` 的内部重构（provider 注册表、鉴权、出站隔离）不再波及插件；
- 插件必须声明 `render` 能力；未声明时连"渲染一次试试"都拿不到，避免能力白名单部署被静默绕过；
- 渲染失败是**正常路径**：`RenderWithFallback` 永远给出可读文本，插件只需判断 `outcome.Image != nil`；
- `MaxRenderImageBytes` 是建议上限而非协议限制：插件若绕过 SDK 直接构造图片段仍可发送更大图片，但默认链路会在超限时降级；
- 渲染是同步 HTTP 往返，一次卡片渲染会占用事件处理的时间预算；高频命令应在插件侧做冷却或改为任务异步生成（本轮两个插件都只在用户主动触发时渲染）；
- `scopedRenderer` 每次调用都做一次 `run.ctx` 检查与一次字节拷贝，开销与 `scopedQuerier` 同量级，可忽略；
- 验证边界更新（2026-11-16）：四份实际插件 HTML 已经真实 `go-render` + Edge 渲染并逐张目视检查，CSS 与 2x PNG 尺寸、中文字体、换行及底部显示均已记录；有效超 8 MiB PNG 也已经真实 HTTP 客户端解码、SDK 门面和插件文本降级链路。上述分别属于真实浏览器与 fake WS 证据，真实 QQ 展示仍未验证。`RenderOptions` 未暴露 `provider` 选择，因为 M7 只有 chromedp 一个生产实现（ADR 0005）。

## 备选方案与被否原因

| 方案 | 为什么不用 |
|---|---|
| 让插件直接 import `internal/render` | 插件编译单元绑死核心 HTTP 实现；ADR 0002/0006 已多次调整该包，插件会被动跟着改；SDK 的"零 internal 依赖"承诺也破掉。 |
| 把 `render.Request`/`render.Image` 原样搬进 SDK | 会把 URL、鉴权 token、服务端 `code`/`status` 暴露给插件，错误分类也留在插件侧，等于把内部协议升格为公开契约。 |
| 只在 `Context` 上加 `Render *render.Client` | 类型是具体实现，无法注入 fake；`internal/*` 出现在公开字段类型上，第三方插件无法构造。 |
| 不做 `RenderWithFallback`，让插件自己写降级文案 | 每个插件都会重复一遍 timeout/unavailable/invalid_image 的中文措辞，且很容易把内部错误直接发给用户。 |
| 超限时自动压缩或裁剪图片 | 压缩需要图像库与质量取舍，会引入新依赖；裁剪会破坏卡片布局。降级文本更可控。 |
| 新增 `CapabilityRenderImage` 之类的细分能力 | 现有 `CapabilityRender` 已经表达"可以使用渲染资源"，细分只会让能力白名单多一个必配项。 |
| 新插件不受 `DisableBuiltinPlugins` 控制 | `Otonashi-bench` 的规则集会变化，历史基准结果失去可比性；这是硬约束。 |

## 如果重来一次

会在 ADR 0008 阶段就把"发送/撤回/查询/渲染"四类动作一次性列成能力矩阵，并同步定义 SDK 侧的窄接口与门控顺序，而不是每轮迁移补一个字段。当前选择仍然成立：渲染与查询都是"资源型能力"，门控三层（代次/能力/后端）完全同构，后续新增能力可以直接复用这一模式；真正需要提前的是把"哪些动作属于破坏性、哪些属于资源型、哪些属于只读"写成表，而不是每次加动作时重新讨论。
