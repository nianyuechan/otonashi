package rconsole

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	shortLinkMaxHops  = 4
	shortLinkCacheTTL = 24 * time.Hour
	// shortLinkTotalTimeout caps the whole redirect chain. Each hop already has
	// a 10s client timeout, so four hops could otherwise spend 40s and blow the
	// dispatcher's handler timeout on one short link.
	shortLinkTotalTimeout = 8 * time.Second
)

type shortResolver struct {
	client    *http.Client
	maxHops   int
	storeOnce sync.Once
	cache     *pluginkit.Loader
	// totalTimeout is a test seam; zero uses shortLinkTotalTimeout.
	totalTimeout time.Duration
}

type shortLinkCacheEntry struct {
	ID  string `json:"id"`
	URL string `json:"url"`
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

// budget returns the whole-chain deadline, honouring the test override.
func (r *shortResolver) budget() time.Duration {
	if r.totalTimeout > 0 {
		return r.totalTimeout
	}
	return shortLinkTotalTimeout
}

// bindStore installs the short-link cache. Only the first call wins because the
// store handle is stable for a plugin generation.
func (r *shortResolver) bindStore(store sdk.KVStore) {
	r.storeOnce.Do(func() {
		r.cache = pluginkit.NewLoader(store, shortLinkCacheTTL)
	})
}

func shortLinkCacheKey(normalizedURL string) string {
	sum := sha256.Sum256([]byte(normalizedURL))
	return fmt.Sprintf("rconsole:short:v1:%x", sum)
}

// resolve follows b23.tv / bili2233.cn redirects manually. Only Bilibili hosts
// are accepted as redirect targets, so a crafted short link cannot turn the
// bot into an open redirect follower. No response body is read.
func (r *shortResolver) resolve(ctx context.Context, ref videoRef) (videoRef, error) {
	if ref.ID != "" {
		return ref, nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.budget())
	defer cancel()
	if !ref.isShort() {
		return videoRef{}, errors.New("rconsole: not a short link")
	}
	parsed, err := url.Parse(ref.URL)
	if err != nil || parsed.Host == "" {
		return videoRef{}, errors.New("rconsole: malformed short link")
	}
	// Only the two official short-link hosts share a stable URL space across
	// requests. Test servers and other hosts keep the uncached path.
	if r.cache == nil || !isShortHost(parsed.Host) {
		return r.resolveUncached(ctx, ref)
	}
	normalized := normalizeShortURL(ref.URL)
	if normalized == "" {
		return videoRef{}, errors.New("rconsole: malformed short link")
	}
	ref.URL = normalized
	key := shortLinkCacheKey(normalized)
	payload, err := r.cache.Load(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		resolved, err := r.resolveUncached(loadCtx, ref)
		if err != nil {
			return nil, err
		}
		return json.Marshal(shortLinkCacheEntry{ID: resolved.ID, URL: resolved.URL})
	})
	if err != nil {
		return videoRef{}, err
	}
	var entry shortLinkCacheEntry
	if err := json.Unmarshal(payload, &entry); err != nil || entry.ID == "" {
		return r.resolveUncached(ctx, ref)
	}
	if entry.URL == "" {
		entry.URL = canonicalVideoURL(entry.ID)
	}
	return videoRef{ID: entry.ID, URL: entry.URL}, nil
}

func (r *shortResolver) resolveUncached(ctx context.Context, ref videoRef) (videoRef, error) {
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
			return videoRef{}, fmt.Errorf("rconsole: short-link request failed: %s", requestFailureReason(err))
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
