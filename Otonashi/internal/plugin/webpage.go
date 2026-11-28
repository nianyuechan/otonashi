package plugin

import (
	"context"
	"fmt"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// scopedWebpage binds the optional webpage backend to one plugin generation.
// The gate order is generation -> capability -> backend, matching Renderer.
type scopedWebpage struct {
	backend  sdk.WebpageInspector
	run      *pluginRun
	pluginID string
	webpage  bool
}

func (w scopedWebpage) Inspect(ctx context.Context, request sdk.WebpageRequest) (sdk.WebpageResult, error) {
	if err := w.prepare(); err != nil {
		return sdk.WebpageResult{}, err
	}
	ctx, cancel, err := w.requestContext(ctx)
	if err != nil {
		return sdk.WebpageResult{}, err
	}
	defer cancel()
	result, err := w.backend.Inspect(ctx, request)
	if err != nil {
		return sdk.WebpageResult{}, err
	}
	if len(result.Screenshot) > sdk.MaxRenderImageBytes {
		return sdk.WebpageResult{}, fmt.Errorf("%w: %d bytes exceeds %d",
			sdk.ErrWebpageTooLarge, len(result.Screenshot), sdk.MaxRenderImageBytes)
	}
	return cloneWebpageResult(result), nil
}

func (w scopedWebpage) requestContext(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if w.run == nil || w.run.ctx.Err() != nil {
		return nil, nil, sdk.ErrNotRunning
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(w.run.ctx, cancel)
	if w.run.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}, nil
}

func (w scopedWebpage) prepare() error {
	if w.run == nil || w.run.ctx.Err() != nil {
		return sdk.ErrNotRunning
	}
	if !w.webpage {
		return fmt.Errorf("%w: plugin %q must declare the %s capability to inspect webpages",
			sdk.ErrCapabilityRequired, w.pluginID, sdk.CapabilityWebpage)
	}
	if w.backend == nil {
		return sdk.ErrWebpageUnavailable
	}
	return nil
}

func cloneWebpageResult(result sdk.WebpageResult) sdk.WebpageResult {
	clone := result
	clone.Screenshot = append([]byte(nil), result.Screenshot...)
	clone.Redirects = append([]string(nil), result.Redirects...)
	return clone
}

func (m *Manager) webpageFor(run *pluginRun, plugin *registeredPlugin) scopedWebpage {
	return scopedWebpage{
		backend: m.webpage, run: run, pluginID: plugin.descriptor.ID,
		webpage: declaresCapability(plugin.descriptor.Capabilities, sdk.CapabilityWebpage),
	}
}
