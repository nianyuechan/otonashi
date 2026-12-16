package anime

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const endpoint = "https://api.bgm.tv/calendar"
const maxBody = 2 << 20

// calendarClient builds the dedicated calendar client. The request target is
// the compile-time constant endpoint above with no user-controlled URL and no
// per-request address policy, so honouring the environment proxy cannot bypass
// an SSRF policy. It keeps local proxy and TUN/Fake-IP deployments working
// (HTTP(S)_PROXY / NO_PROXY) and forbids every redirect.
func calendarClient() *http.Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           2,
		MaxConnsPerHost:        2,
		MaxIdleConnsPerHost:    2,
		IdleConnTimeout:        60 * time.Second,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  6 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
	}
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: pluginkit.RedirectPolicy(0),
		Transport:     transport,
	}
}

func fetchErrorKind(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "network"
}

func warnFetch(kind string, status int) {
	attrs := []any{"plugin", PluginID, "stage", "fetch", "err_kind", kind}
	if status != 0 {
		attrs = append(attrs, "status", status)
	}
	slog.Warn("anime calendar fetch failed", attrs...)
}

func (p *plugin) fetch(ctx context.Context, now time.Time) (calendarData, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		warnFetch("network", 0)
		return calendarData{}, unavailable
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Otonashi/1.0 (calendar; github.com/nianyuechan/otonashi)")
	resp, err := p.client.Do(req)
	if err != nil {
		warnFetch(fetchErrorKind(err), 0)
		return calendarData{}, unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		warnFetch("http_status", resp.StatusCode)
		return calendarData{}, unavailable
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if media != "application/json" {
		warnFetch("content_type", 0)
		return calendarData{}, unavailable
	}
	if resp.ContentLength > maxBody {
		warnFetch("body_limit", 0)
		return calendarData{}, unavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		warnFetch(fetchErrorKind(err), 0)
		return calendarData{}, unavailable
	}
	if len(raw) > maxBody {
		warnFetch("body_limit", 0)
		return calendarData{}, unavailable
	}
	text, err := parseCalendar(raw, now)
	if err != nil {
		warnFetch("decode", 0)
		return calendarData{}, unavailable
	}
	return text, nil
}
