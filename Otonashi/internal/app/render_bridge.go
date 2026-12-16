package app

import (
	"context"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// pluginRenderer adapts the application's render client to the public plugin
// contract. It exists so internal/render stays out of the SDK: plugins see only
// sdk.Renderer, while HTTP request shaping and error classification remain in
// the composition root and the render client (ADR 0010).
type pluginRenderer struct {
	client *renderclient.Client
}

var _ sdk.Renderer = pluginRenderer{}

func (r pluginRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	image, err := r.client.Render(ctx, toRenderRequest(request))
	if err != nil {
		return sdk.RenderImage{}, err
	}
	return sdk.RenderImage{Data: append([]byte(nil), image.Data...), Width: image.Width, Height: image.Height, Format: image.Format}, nil
}

func (r pluginRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	outcome := r.client.RenderWithFallback(ctx, toRenderRequest(request))
	if outcome.Image != nil {
		image := sdk.RenderImage{
			Data:   append([]byte(nil), outcome.Image.Data...),
			Width:  outcome.Image.Width,
			Height: outcome.Image.Height,
			Format: outcome.Image.Format,
		}
		return sdk.RenderOutcome{Image: &image, Err: outcome.Err}
	}
	return sdk.RenderOutcome{Text: outcome.Text, Err: outcome.Err}
}

func toRenderRequest(request sdk.RenderRequest) renderclient.Request {
	return renderclient.Request{
		HTML:     request.HTML,
		FilePath: request.FilePath,
		Options: renderclient.RenderOptions{
			Width:             request.Options.Width,
			Height:            request.Options.Height,
			DeviceScaleFactor: request.Options.DeviceScaleFactor,
			TimeoutMS:         timeoutMilliseconds(request.Options.Timeout),
			WaitUntil:         request.Options.WaitUntil,
			WaitSelector:      request.Options.WaitSelector,
			OmitBackground:    request.Options.OmitBackground,
			CaptureSelector:   request.Options.CaptureSelector,
			ImageFormat:       request.Options.ImageFormat,
			ImageQuality:      request.Options.ImageQuality,
		},
	}
}

// timeoutMilliseconds keeps zero as "use the deployment default" and passes a
// negative value through as -1 so the render client rejects it as an invalid
// argument instead of silently falling back.
func timeoutMilliseconds(timeout time.Duration) int {
	switch {
	case timeout < 0:
		return -1
	case timeout == 0:
		return 0
	}
	if ms := int(timeout / time.Millisecond); ms > 0 {
		return ms
	}
	return 1
}
