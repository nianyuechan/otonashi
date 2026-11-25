package rconsole

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

const shortLinkMaxHops = 4

type shortResolver struct {
	client  *http.Client
	maxHops int
}

func newShortResolver(client *http.Client) *shortResolver {
	transport := http.DefaultTransport
	if client != nil && client.Transport != nil {
		transport = client.Transport
	}
	return &shortResolver{
		client: &http.Client{
			Transport: transport,
			Timeout:   10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxHops: shortLinkMaxHops,
	}
}

// resolve follows b23.tv / bili2233.cn redirects manually. Only Bilibili hosts
// are accepted as redirect targets, so a crafted short link cannot turn the
// bot into an open redirect follower. No response body is read.
func (r *shortResolver) resolve(ctx context.Context, ref videoRef) (videoRef, error) {
	if ref.ID != "" {
		return ref, nil
	}
	if !ref.isShort() {
		return videoRef{}, errors.New("rconsole: not a short link")
	}
	current := ref.URL
	for hop := 0; hop < r.maxHops; hop++ {
		if id := extractVideoID(current); id != "" {
			return videoRef{ID: id, URL: canonicalVideoURL(id)}, nil
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if err != nil {
			return videoRef{}, errors.New("rconsole: build short-link request")
		}
		request.Header.Set("Range", "bytes=0-0")
		request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Otonashi/1.0")
		response, err := r.client.Do(request)
		if err != nil {
			return videoRef{}, errors.New("rconsole: short-link request failed")
		}
		location := response.Header.Get("Location")
		_ = response.Body.Close()
		if response.StatusCode < 300 || response.StatusCode >= 400 || location == "" {
			break
		}
		base, err := url.Parse(current)
		if err != nil {
			return videoRef{}, errors.New("rconsole: malformed short link")
		}
		next, err := base.Parse(location)
		if err != nil || next.Host == "" {
			return videoRef{}, errors.New("rconsole: malformed redirect")
		}
		if next.Scheme != "http" && next.Scheme != "https" {
			return videoRef{}, errors.New("rconsole: redirect scheme rejected")
		}
		if next.User != nil {
			return videoRef{}, errors.New("rconsole: redirect credentials rejected")
		}
		if !isBilibiliHost(next.Host) {
			return videoRef{}, errors.New("rconsole: redirect host rejected")
		}
		if id := extractVideoID(next.String()); id != "" {
			return videoRef{ID: id, URL: canonicalVideoURL(id)}, nil
		}
		current = next.String()
	}
	return videoRef{}, errors.New("rconsole: short link did not resolve to a video")
}
