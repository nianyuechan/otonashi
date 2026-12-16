package logier

// welcome_avatar.go fetches the newcomer's QQ avatar for the group-increase
// notice. The shared pluginkit avatar is a 128 px thumbnail made for card
// frames; the welcome message shows the picture on its own, so the original
// 640 px bytes are sent with a 100 px fallback. Every response is size-bounded
// and decode-validated, and any failure degrades the notice to At+text.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	welcomeAvatarPrimarySize  = 640
	welcomeAvatarFallbackSize = 100
	welcomeAvatarMaxBytes     = 2 << 20
	welcomeAvatarTimeout      = 5 * time.Second
)

var errWelcomeAvatarUnavailable = errors.New("logier.welcome: avatar unavailable")

// defaultWelcomeAvatar is the production Avatar implementation: the qlogo
// endpoint over the shared pooled HTTP client.
func defaultWelcomeAvatar(ctx context.Context, userID int64) ([]byte, error) {
	return fetchWelcomeAvatar(ctx, pluginkit.HTTPClient(), welcomeAvatarEndpoint, userID)
}

func welcomeAvatarEndpoint(userID int64, size int) string {
	return fmt.Sprintf("https://q1.qlogo.cn/g?b=qq&nk=%d&s=%d", userID, size)
}

// fetchWelcomeAvatar tries the primary size first and the fallback size once.
// The client and endpoint are injected so tests can use a local server.
func fetchWelcomeAvatar(ctx context.Context, client *http.Client, endpoint func(userID int64, size int) string, userID int64) ([]byte, error) {
	if userID <= 0 {
		return nil, errWelcomeAvatarUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The per-attempt timeout is detached from the caller so a short-lived event
	// budget cannot truncate the download, but an event that is already gone must
	// not start one at all.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var lastErr error
	for _, size := range []int{welcomeAvatarPrimarySize, welcomeAvatarFallbackSize} {
		requestCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), welcomeAvatarTimeout)
		data, err := downloadWelcomeAvatar(requestCtx, client, endpoint(userID, size))
		ctxErr := requestCtx.Err()
		cancel()
		if err == nil {
			return data, nil
		}
		lastErr = err
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return nil, ctxErr
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = errWelcomeAvatarUnavailable
	}
	return nil, lastErr
}

func downloadWelcomeAvatar(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errWelcomeAvatarUnavailable
	}
	request.Header.Set("Accept", "image/jpeg,image/png")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Otonashi/1.0")
	response, err := client.Do(request)
	if err != nil {
		return nil, errWelcomeAvatarUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: http status %d", errWelcomeAvatarUnavailable, response.StatusCode)
	}
	if response.ContentLength > welcomeAvatarMaxBytes {
		return nil, errWelcomeAvatarUnavailable
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, welcomeAvatarMaxBytes+1))
	if err != nil || len(payload) == 0 || len(payload) > welcomeAvatarMaxBytes {
		return nil, errWelcomeAvatarUnavailable
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil || config.Width <= 0 || config.Height <= 0 || (format != "jpeg" && format != "png") {
		return nil, errWelcomeAvatarUnavailable
	}
	return payload, nil
}
