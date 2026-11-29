package app

import (
	"context"
	"errors"
	"fmt"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// pluginWebpage adapts the shared HTTP render client to the public SDK
// inspector. The endpoint and browser pool are independent; this adapter only
// translates wire types and error classification.
type pluginWebpage struct {
	client *renderclient.Client
}

var _ sdk.WebpageInspector = pluginWebpage{}

func (p pluginWebpage) Inspect(ctx context.Context, request sdk.WebpageRequest) (sdk.WebpageResult, error) {
	result, err := p.client.InspectWebpage(ctx, renderclient.WebpageRequest{
		URL:  request.URL,
		Mode: string(request.Mode),
		Options: renderclient.WebpageOptions{
			Width:          request.Options.Width,
			Height:         request.Options.Height,
			TimeoutMS:      timeoutMilliseconds(request.Options.Timeout),
			WaitUntil:      request.Options.WaitUntil,
			MaxTextRunes:   request.Options.MaxTextRunes,
			ImageFormat:    request.Options.ImageFormat,
			ImageQuality:   request.Options.ImageQuality,
			AllowedDomains: append([]string(nil), request.Options.AllowedDomains...),
			BlockedDomains: append([]string(nil), request.Options.BlockedDomains...),
		},
	})
	if err != nil {
		return sdk.WebpageResult{}, toWebpageSDKError(err)
	}
	return sdk.WebpageResult{
		URL:           result.URL,
		FinalURL:      result.FinalURL,
		Title:         result.Title,
		Description:   result.Description,
		Keywords:      result.Keywords,
		Text:          result.Text,
		TextTruncated: result.TextTruncated,
		StatusCode:    result.StatusCode,
		Redirects:     append([]string(nil), result.Redirects...),
		ContentType:   result.ContentType,
		Screenshot:    append([]byte(nil), result.Screenshot...),
	}, nil
}

func toWebpageSDKError(err error) error {
	var renderErr *renderclient.Error
	if !errors.As(err, &renderErr) {
		return fmt.Errorf("%w: %v", sdk.ErrWebpageUnavailable, err)
	}
	switch renderErr.Kind {
	case renderclient.ErrorWebpageDisabled:
		return fmt.Errorf("%w: %s", sdk.ErrWebpageDisabled, renderErr.Message)
	case renderclient.ErrorWebpageBlocked:
		return fmt.Errorf("%w: %s", sdk.ErrWebpageBlocked, renderErr.Message)
	case renderclient.ErrorWebpageTooLarge:
		return fmt.Errorf("%w: %s", sdk.ErrWebpageTooLarge, renderErr.Message)
	default:
		return fmt.Errorf("%w: %s", sdk.ErrWebpageUnavailable, renderErr.Message)
	}
}
