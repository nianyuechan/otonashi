# ADR 0017：本地静态文件（file://）渲染路径

## 状态

已接受（2026-12-01）

## 背景

miao uid-list 卡片需要与原版 TRSS-Yunzai 的 Puppeteer 截图**逐像素一致**。原版用 `file://` 打开**相对路径引用资源**的静态 HTML；go-render 的既有契约是 `POST /v1/render` 接收 HTML 字符串并 `setContent` 渲染（资源内联为 data URI）。

实测发现：**同一最终 DOM**在「相对路径 + file://」与「data URI + setContent」两种加载方式下，文本抗锯齿存在可重复的像素级差异（约 12% 采样点），而「相对路径 + file://」与 Go 生成的 bootstrap 不内联资源时用 file:// 打开则**逐像素相同**。因此要与原版零像素对齐，必须提供与原版一致的加载方式，而不能只改 HTML 内容。

## 决策

1. `api.Request` 新增可选 `file_path` 字段：提供时 go-render 用 `file://` 打开该静态 HTML 文件，**不**走 `setContent`。未提供时保持既有 inline-HTML 契约不变。
2. **默认禁用**：只有启动时显式传入 `-render-file-root <dir>`（或 `OTONASHI_RENDER_FILE_ROOT`）才接受 `file_path`；未配置时返回 `invalid_argument`。
3. **白名单校验**：`file_path` 必须是绝对 `.html` 路径、规范化后位于该根目录内、且为已存在的普通文件；穿越、非 html、不存在一律拒绝。服务端把该根目录写入 `api.Request.FileRoot`（`json:"-"`，不上线），渲染器据此**只放行根目录内的 file:// 子资源**，其余协议维持默认离线（`data:`/`about:`/`blob:` 放行，http(s) 仍由既有 egress 策略控制）。生产把该根设为 **TRSS 资源根目录**（而非 `temp/html`），使 `temp/html` 下的静态文档与 `plugins/` 下的模板、CSS、图片、字体子资源都落在同一白名单内；这与原版的资源布局一致。
4. 主程序 `internal/render.Request` 与 `pkg/plugin/sdk.RenderRequest` 增加同名可选字段；`FileRoot` 仅作线契约镜像，不序列化。`/healthz`、`/readyz`、`/metrics` 与鉴权中间件语义不变。
5. **历史兼容路径**：首个 miao 纵向切片曾通过 `OTONASHI_MIAO_FILE_RENDER=1` 显式启用 file://，覆盖旧 `profile-detail`、`profile-list` 与 `uid-list`，并在原版对应的 `temp/html` 深度目录写唯一临时文档。2026-12-02 起，ADR 0016 所列五张 miao 原生玻璃卡改用轻量自包含内联 HTML，不再写这些临时文档；本条的 file:// 能力、安全校验和其他调用方保持不变。启动脚本既有 `-body-limit 33554432` 配置可继续兼容其他大文档，但原生 miao 卡必须独立满足默认 4 MiB 请求预算。主程序继续区分 413 与 400，渲染回落记录受控 Warn 日志。

## 影响

- go-render：`pkg/render/api/types.go`、`internal/httpapi/handler.go`、`internal/renderer/browser.go`、`cmd/renderer/{config.go,main.go}`，新增 `handler_file_test.go`、`types_file_test.go`；`docs/README-go-render.md` 参数表同步（`TestConfigMatchesREADME` 锚点）。
- 主程序：`internal/render/client.go`、`internal/app/render_bridge.go`、`pkg/plugin/sdk/render.go`、`plugins/miao/profile/{legacy_render.go,profile_list.go,plugin.go,uidlist.go}`；`internal/render` 线契约测试镜像通过。
- 安全：file:// 仅在显式配置的根目录内可用，不构成任意本地文件读取；不改变探针、鉴权与网页检查（`POST /v1/webpage` 仍禁止 file:// 协议）。

## 验收

- go-render 全包测试、`TestConfigMatchesREADME`、主程序 `internal/render` 线契约测试通过。
- 同一 bootstrap 不内联资源、以 file:// 打开时，与原版 file:// 静态 HTML 的 PNG/JPEG 字节完全相同（零像素差）；生产 go-render 以 `file_path` 渲染的 uid-list 与原版基线 JPEG 的 SHA-256 完全相同（`207BAFB3D4EFDC25CDF52FA2FE37A692B02B8F964AB5466CAAB7546F1E509EE5`）。
