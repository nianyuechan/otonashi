package memes

// client.go owns the remote meme-generator protocol and every performance
// guard around it. Compared with the legacy JS implementation each generation
// gains four speed/stability mechanisms:
//
//  1. an LRU+TTL cache keyed by template, arguments, texts and image bytes, so
//     repeated identical memes never touch the network;
//  2. singleflight merging, so a burst of identical requests costs one call;
//  3. a non-blocking concurrency cap, so a slow generator fails fast instead of
//     stalling the dispatcher's handler timeout;
//  4. a pooled HTTP client with tight dial/header/total timeouts and bounded
//     response bodies.

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"sync"
	"time"
)

const (
	// DefaultMemeBaseURL is the same generator the JS 土块 plugin used.
	DefaultMemeBaseURL = "https://h.winterqkl.cn/memes/"

	defaultMemeTimeout       = 15 * time.Second
	defaultMemeMaxConcurrent = 8
	defaultMemeCacheTTL      = 10 * time.Minute
	defaultMemeCacheEntries  = 64
	defaultMemeCacheBytes    = 64 << 20
	// memeAvatarMaxBytes bounds avatar downloads.
	memeAvatarMaxBytes = 2 << 20
	// memeMessageImageMaxBytes bounds quoted and current-message image downloads.
	memeMessageImageMaxBytes = 10 << 20
)

var (
	errMemeBusy         = errors.New("memes: generator concurrency limit reached")
	errMemeUnavailable  = errors.New("memes: remote generator unavailable")
	errMemeInvalidImage = errors.New("memes: invalid generated image")
	// errMemeUnknownTemplate marks a 404 from the generator: the template does
	// not exist in this deployment, which is not a parameter-count problem.
	errMemeUnknownTemplate = errors.New("memes: unknown template")
)

// memeParamError marks a 4xx answer: the legacy bot replied with the template's
// minimum image/text requirements, which is more helpful than a generic error.
type memeParamError struct {
	Status int
}

func (e *memeParamError) Error() string {
	return fmt.Sprintf("memes: generator rejected parameters with status %d", e.Status)
}

// memeTemplateInfo is the generator's own parameter contract for a template.
// The bundled bq.json and the live generator can disagree (the official
// two-person templates need one image, not two), so the live value wins.
type memeTemplateInfo struct {
	MinImages int `json:"min_images"`
	MaxImages int `json:"max_images"`
	MinTexts  int `json:"min_texts"`
	MaxTexts  int `json:"max_texts"`
}

// templateInfo fetches /memes/{key}/info and treats both 404 and the official
// 531 "template does not exist" answer as errMemeUnknownTemplate.
func (c *memeClient) templateInfo(ctx context.Context, key string) (memeTemplateInfo, error) {
	endpoint := c.base.JoinPath(key, "info").String()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return memeTemplateInfo{}, fmt.Errorf("%w: build info request", errMemeUnavailable)
	}
	request.Header.Set("User-Agent", "Otonashi-memes/1.0")
	response, err := c.http.Do(request)
	if err != nil {
		return memeTemplateInfo{}, fmt.Errorf("%w: %v", errMemeUnavailable, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == 531 {
		return memeTemplateInfo{}, errMemeUnknownTemplate
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return memeTemplateInfo{}, fmt.Errorf("%w: info status %d", errMemeUnavailable, response.StatusCode)
	}
	var payload struct {
		ParamsType memeTemplateInfo `json:"params_type"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&payload); err != nil {
		return memeTemplateInfo{}, fmt.Errorf("%w: decode info", errMemeUnavailable)
	}
	return payload.ParamsType, nil
}

// availableKeys returns the set of templates the live generator can actually
// render. The accept index is filtered to this set so unsupported keywords never
// trigger a reply at all.
func (c *memeClient) availableKeys(ctx context.Context) (map[string]bool, error) {
	endpoint := c.base.JoinPath("keys").String()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build keys request", errMemeUnavailable)
	}
	request.Header.Set("User-Agent", "Otonashi-memes/1.0")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errMemeUnavailable, err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("%w: keys status %d", errMemeUnavailable, response.StatusCode)
	}
	var keys []string
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&keys); err != nil {
		return nil, fmt.Errorf("%w: decode keys", errMemeUnavailable)
	}
	available := make(map[string]bool, len(keys))
	for _, key := range keys {
		available[key] = true
	}
	return available, nil
}

// memeRequest is one generation request. Images are already-downloaded bytes;
// Texts and Arg come from the triggering message; UserName feeds user_infos.
type memeRequest struct {
	Entry    *memeEntry
	Images   [][]byte
	Texts    []string
	Arg      string
	UserName string
}

// memeClientOptions injects the network edge and cache budgets. Zero values
// fall back to the production defaults above.
type memeClientOptions struct {
	BaseURL       string
	HTTPClient    *http.Client
	MaxConcurrent int
	CacheTTL      time.Duration
	CacheEntries  int
	CacheBytes    int
	Now           func() time.Time
}

type memeClient struct {
	base  *url.URL
	http  *http.Client
	sem   chan struct{}
	cache *memeCache

	mu      sync.Mutex
	flights map[string]*memeFlight
}

type memeFlight struct {
	done chan struct{}
	data []byte
	err  error
}

func newMemeClient(opts memeClientOptions) *memeClient {
	base := opts.BaseURL
	if base == "" {
		base = DefaultMemeBaseURL
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		// base_url is operator input: an invalid override must not crash the
		// whole bot at assembly time. Fall back to the default generator.
		parsed, _ = url.Parse(DefaultMemeBaseURL)
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = defaultMemeHTTPClient()
	}
	maxConcurrent := opts.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMemeMaxConcurrent
	}
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = defaultMemeCacheTTL
	}
	entries := opts.CacheEntries
	if entries <= 0 {
		entries = defaultMemeCacheEntries
	}
	cacheBytes := opts.CacheBytes
	if cacheBytes <= 0 {
		cacheBytes = defaultMemeCacheBytes
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &memeClient{
		base:    parsed,
		http:    httpClient,
		sem:     make(chan struct{}, maxConcurrent),
		cache:   newMemeCache(entries, cacheBytes, ttl, now),
		flights: make(map[string]*memeFlight),
	}
}

func defaultMemeHTTPClient() *http.Client {
	transport := &http.Transport{
		// Honour HTTP(S)_PROXY/NO_PROXY: meme generation is an explicitly
		// configured external service, and many deployments can only reach it
		// through the system proxy. No per-request address policy exists here,
		// so a proxy cannot bypass one (unlike the illustration fetcher).
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		ForceAttemptHTTP2:     true,
	}
	// Only the redirect guard is shared. A loopback/private-IP dial policy must
	// NOT be added here: the managed meme-generator listens on 127.0.0.1:8000 in
	// production, and ProxyFromEnvironment means the peer can legitimately be a
	// local proxy.
	return &http.Client{
		Transport:     transport,
		Timeout:       defaultMemeTimeout,
		CheckRedirect: pluginkit.RedirectPolicy(pluginkit.DefaultMaxRedirects),
	}
}

// close releases pooled connections at plugin shutdown.
func (c *memeClient) close() {
	if transport, ok := c.http.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}

// Generate renders one meme, using the cache and singleflight before spending
// a remote call. The shared flight runs on a context detached from the first
// caller's cancellation: a caller that gives up mid-flight returns its own
// context error immediately, while the other waiters still receive the result
// and the flight entry is always removed when the generation finishes.
func (c *memeClient) Generate(ctx context.Context, req memeRequest) ([]byte, error) {
	if req.Entry == nil {
		return nil, errors.New("memes: generation requires a template")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := buildMemeArgs(req.Entry.Key, req.Arg, req.UserName)
	key := memeCacheKey(req, args)
	if data, ok := c.cache.Get(key); ok {
		return data, nil
	}

	c.mu.Lock()
	if flight, ok := c.flights[key]; ok {
		c.mu.Unlock()
		return waitMemeFlight(ctx, flight)
	}
	flight := &memeFlight{done: make(chan struct{})}
	c.flights[key] = flight
	c.mu.Unlock()

	timeout := defaultMemeTimeout
	if c.http != nil && c.http.Timeout > 0 {
		timeout = c.http.Timeout
	}
	flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	go func() {
		var (
			data []byte
			err  error
		)
		defer func() {
			if r := recover(); r != nil {
				data = nil
				err = fmt.Errorf("%w: generation panicked: %v", errMemeUnavailable, r)
			}
			cancel()
			c.mu.Lock()
			delete(c.flights, key)
			flight.data, flight.err = data, err
			close(flight.done)
			c.mu.Unlock()
		}()
		data, err = c.generate(flightCtx, req, args)
	}()
	return waitMemeFlight(ctx, flight)
}

func waitMemeFlight(ctx context.Context, flight *memeFlight) ([]byte, error) {
	select {
	case <-flight.done:
		return flight.data, flight.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *memeClient) generate(ctx context.Context, req memeRequest, args string) ([]byte, error) {
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	default:
		return nil, errMemeBusy
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for index, imageBytes := range req.Images {
		// The official meme-generator service decodes uploads by content type:
		// Go's CreateFormFile always sends application/octet-stream and gets
		// rejected with "cannot identify image file". Send the real image type.
		contentType := http.DetectContentType(imageBytes)
		extension := ".png"
		switch contentType {
		case "image/jpeg":
			extension = ".jpg"
		case "image/gif":
			extension = ".gif"
		}
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="images"; filename="image-%d%s"`, index, extension))
		header.Set("Content-Type", contentType)
		part, err := writer.CreatePart(header)
		if err != nil {
			return nil, fmt.Errorf("%w: build image part", errMemeUnavailable)
		}
		if _, err := part.Write(imageBytes); err != nil {
			return nil, fmt.Errorf("%w: write image part", errMemeUnavailable)
		}
	}
	for _, text := range req.Texts {
		if err := writer.WriteField("texts", text); err != nil {
			return nil, fmt.Errorf("%w: write text part", errMemeUnavailable)
		}
	}
	if err := writer.WriteField("args", args); err != nil {
		return nil, fmt.Errorf("%w: write args part", errMemeUnavailable)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("%w: close form", errMemeUnavailable)
	}

	endpoint := c.base.JoinPath(req.Entry.Key).String() + "/"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", errMemeUnavailable)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("User-Agent", "Otonashi-memes/1.0")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errMemeUnavailable, err)
	}
	defer response.Body.Close()

	switch {
	case response.StatusCode >= 200 && response.StatusCode <= 299:
		// continue below
	case response.StatusCode == http.StatusNotFound:
		return nil, errMemeUnknownTemplate
	case response.StatusCode >= 400 && response.StatusCode <= 499:
		return nil, &memeParamError{Status: response.StatusCode}
	default:
		return nil, fmt.Errorf("%w: status %d", errMemeUnavailable, response.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(response.Body, memeImageMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read body", errMemeUnavailable)
	}
	if err := validateMemeImage(data); err != nil {
		return nil, err
	}
	c.cache.Set(memeCacheKey(req, args), data)
	return data, nil
}

// memeImageError carries a sanitized failure category for image downloads so
// logs can classify failures without echoing URLs, query strings or tokens.
type memeImageError struct {
	kind   string
	status int
	limit  int64
	cause  error
}

func (e *memeImageError) Error() string {
	switch e.kind {
	case "invalid_url":
		return "memes: invalid image URL"
	case "credentials":
		return "memes: image URL must not carry credentials"
	case "request":
		return "memes: build image request"
	case "network":
		return "memes: image request failed"
	case "http_status":
		return fmt.Sprintf("memes: image fetch status %d", e.status)
	case "too_large":
		return fmt.Sprintf("memes: image exceeds %d bytes", e.limit)
	case "empty":
		return "memes: image is empty"
	case "read":
		return "memes: image read failed"
	default:
		return "memes: image fetch failed"
	}
}

func (e *memeImageError) Unwrap() error { return e.cause }

// fetchImage downloads an avatar with the 2 MiB avatar budget.
func (c *memeClient) fetchImage(ctx context.Context, rawURL string) ([]byte, error) {
	return c.fetchImageWithLimit(ctx, rawURL, memeAvatarMaxBytes)
}

// fetchImageWithLimit downloads one image with a hard byte budget enforced on
// both Content-Length and the streamed body (LimitReader maxBytes+1).
// Callers treat any failure as "fall back to the next image source".
func (c *memeClient) fetchImageWithLimit(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = memeAvatarMaxBytes
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, &memeImageError{kind: "invalid_url"}
	}
	// A URL carrying user:pass@ would put credentials into the request line,
	// the error text and any proxy log. Reject it instead of sending it.
	if parsed.User != nil {
		return nil, &memeImageError{kind: "credentials"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, &memeImageError{kind: "request", cause: err}
	}
	request.Header.Set("User-Agent", "Otonashi-memes/1.0")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, &memeImageError{kind: "network", cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, &memeImageError{kind: "http_status", status: response.StatusCode}
	}
	if response.ContentLength > maxBytes {
		return nil, &memeImageError{kind: "too_large", limit: maxBytes}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, &memeImageError{kind: "read", cause: err}
	}
	if len(data) == 0 {
		return nil, &memeImageError{kind: "empty"}
	}
	if int64(len(data)) > maxBytes {
		return nil, &memeImageError{kind: "too_large", limit: maxBytes}
	}
	return data, nil
}

// memeCacheKey binds the generated bytes to every input that can change them.
func memeCacheKey(req memeRequest, args string) string {
	hash := sha256.New()
	hash.Write([]byte(req.Entry.Key))
	hash.Write([]byte{0})
	hash.Write([]byte(args))
	hash.Write([]byte{0})
	for _, text := range req.Texts {
		hash.Write([]byte(text))
		hash.Write([]byte{0})
	}
	for _, imageBytes := range req.Images {
		hash.Write(imageBytes)
		hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// memeCache is a small LRU with TTL and both entry-count and byte budgets.
type memeCache struct {
	mu         sync.Mutex
	ll         *list.List
	items      map[string]*list.Element
	ttl        time.Duration
	maxEntries int
	maxBytes   int
	bytes      int
	now        func() time.Time
}

type memeCacheEntry struct {
	key     string
	data    []byte
	expires time.Time
}

func newMemeCache(maxEntries, maxBytes int, ttl time.Duration, now func() time.Time) *memeCache {
	return &memeCache{
		ll:         list.New(),
		items:      make(map[string]*list.Element),
		ttl:        ttl,
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		now:        now,
	}
}

func (c *memeCache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}
	entry := elem.Value.(*memeCacheEntry)
	if !c.now().Before(entry.expires) {
		c.removeLocked(elem)
		return nil, false
	}
	c.ll.MoveToFront(elem)
	return entry.data, true
}

func (c *memeCache) Set(key string, data []byte) {
	if len(data) == 0 || len(data) > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*memeCacheEntry)
		c.bytes += len(data) - len(entry.data)
		entry.data = data
		entry.expires = c.now().Add(c.ttl)
		c.ll.MoveToFront(elem)
	} else {
		elem := c.ll.PushFront(&memeCacheEntry{key: key, data: data, expires: c.now().Add(c.ttl)})
		c.items[key] = elem
		c.bytes += len(data)
	}
	for len(c.items) > c.maxEntries || c.bytes > c.maxBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.removeLocked(back)
	}
}

func (c *memeCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (c *memeCache) removeLocked(elem *list.Element) {
	entry := elem.Value.(*memeCacheEntry)
	c.bytes -= len(entry.data)
	delete(c.items, entry.key)
	c.ll.Remove(elem)
}
