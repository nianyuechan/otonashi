package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// errRenderOutcomeEmpty reports a backend that returned neither an image nor
// an error. It is a contract violation rather than a deployment condition, so
// plugins still get readable text instead of an empty card.
var errRenderOutcomeEmpty = errors.New("render backend returned neither an image nor an error")

// scopedRenderer 把核心渲染后端绑定到某个插件的一次运行代次，判据顺序与
// scopedQuerier 一致：
//   - 插件停止、卸载或管理器关闭后返回 sdk.ErrNotRunning；
//   - 插件描述符未声明 CapabilityRender 时返回包装 sdk.ErrCapabilityRequired；
//   - 核心未注入渲染后端时返回 sdk.ErrRenderUnavailable；
//   - 渲染成功但 PNG 超过 sdk.MaxRenderImageBytes 时返回
//     sdk.ErrRenderImageTooLarge。
//
// 返回的 Image.Data 是副本：插件改写自己拿到的字节不会污染后端缓存，也不
// 会影响同一插件下一次渲染。
type scopedRenderer struct {
	backend  sdk.Renderer
	run      *pluginRun
	pluginID string
	render   bool
}

func (r scopedRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	if err := r.prepare(); err != nil {
		return sdk.RenderImage{}, err
	}
	ctx, cancel, err := r.requestContext(ctx)
	if err != nil {
		return sdk.RenderImage{}, err
	}
	defer cancel()
	image, err := r.backend.Render(ctx, request)
	if err != nil {
		return sdk.RenderImage{}, err
	}
	if len(image.Data) > sdk.MaxRenderImageBytes {
		return sdk.RenderImage{}, fmt.Errorf("%w: %d bytes exceeds %d",
			sdk.ErrRenderImageTooLarge, len(image.Data), sdk.MaxRenderImageBytes)
	}
	return cloneRenderImage(image), nil
}

func (r scopedRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	if err := r.prepare(); err != nil {
		return sdk.RenderOutcome{Text: renderFallbackText(err), Err: err}
	}
	ctx, cancel, err := r.requestContext(ctx)
	if err != nil {
		return sdk.RenderOutcome{Text: renderFallbackText(err), Err: err}
	}
	defer cancel()
	outcome := r.backend.RenderWithFallback(ctx, request)
	if outcome.Image != nil {
		if len(outcome.Image.Data) > sdk.MaxRenderImageBytes {
			return sdk.RenderOutcome{Text: renderFallbackText(sdk.ErrRenderImageTooLarge), Err: sdk.ErrRenderImageTooLarge}
		}
		image := cloneRenderImage(*outcome.Image)
		return sdk.RenderOutcome{Image: &image, Err: outcome.Err}
	}
	// 后端给出了可读文案就沿用它（分类留在 internal/render），否则由 SDK
	// 合成一条不暴露内部细节的说明，插件不必重复写错误分类。
	text := strings.TrimSpace(outcome.Text)
	if text == "" {
		text = renderFallbackText(outcome.Err)
	}
	if outcome.Err == nil {
		outcome.Err = errRenderOutcomeEmpty
	}
	return sdk.RenderOutcome{Text: text, Err: outcome.Err}
}

// requestContext binds a render request to the plugin generation lifetime. A
// plugin that passes context.Background() still sees the request canceled when
// its Stop/Unload starts, so a shared Render client cannot outlive the plugin
// generation that owns the request.
func (r scopedRenderer) requestContext(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if r.run == nil || r.run.ctx.Err() != nil {
		return nil, nil, sdk.ErrNotRunning
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.run.ctx, cancel)
	if r.run.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}, nil
}

func (r scopedRenderer) prepare() error {
	if r.run == nil || r.run.ctx.Err() != nil {
		return sdk.ErrNotRunning
	}
	if !r.render {
		return fmt.Errorf("%w: plugin %q must declare the %s capability to render images",
			sdk.ErrCapabilityRequired, r.pluginID, sdk.CapabilityRender)
	}
	if r.backend == nil {
		return sdk.ErrRenderUnavailable
	}
	return nil
}

// renderFallbackText 给出与门控错误对应的可读中文说明。它只描述能力状态，
// 不回显后端 URL、鉴权配置或底层错误文本。
func renderFallbackText(err error) string {
	switch {
	case errors.Is(err, sdk.ErrNotRunning):
		return "插件已停止运行，无法生成图片。"
	case errors.Is(err, sdk.ErrCapabilityRequired):
		return "插件未声明渲染能力，已改为文字结果。"
	case errors.Is(err, sdk.ErrRenderUnavailable):
		return "渲染服务未配置，已改为文字结果。"
	case errors.Is(err, sdk.ErrRenderImageTooLarge):
		return fmt.Sprintf("渲染图片超过 %d MiB，已改为文字结果。", sdk.MaxRenderImageBytes>>20)
	default:
		return "渲染失败，已改为文字结果。"
	}
}

func cloneRenderImage(image sdk.RenderImage) sdk.RenderImage {
	return sdk.RenderImage{
		Data:   append([]byte(nil), image.Data...),
		Width:  image.Width,
		Height: image.Height,
		Format: image.Format,
	}
}

// rendererFor 为一次插件代次构造渲染门面；render 来自插件描述符的能力声明。
func (m *Manager) rendererFor(run *pluginRun, plugin *registeredPlugin) scopedRenderer {
	return scopedRenderer{
		backend: m.renderer, run: run, pluginID: plugin.descriptor.ID,
		render: declaresCapability(plugin.descriptor.Capabilities, sdk.CapabilityRender),
	}
}
