package rconsole

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	wbiCacheTTL      = 6 * time.Hour
	metadataCacheTTL = 10 * time.Minute
	// onlineTimeout is a soft budget: the online pill is optional, so a slow
	// player/online/total response must never delay the card screenshot.
	onlineTimeout = 800 * time.Millisecond
	// biliCoverDirectSuffix asks the CDN for the exact 640x360 JPEG the card
	// consumes. A matching response is passed through without a local decode,
	// resize or JPEG re-encode.
	biliCoverDirectSuffix = "@640w_360h_1c.jpg"
	// biliCoverResizeSuffix is the legacy fallback size used when the direct
	// variant is missing, oversized, or not a JPEG.
	biliCoverResizeSuffix  = "@672w_378h_1c.jpg"
	biliCoverDirectMaxSize = 128 << 10
	biliCoverDirectWidth   = 640
	biliCoverDirectHeight  = 360
	apiResponseLimit       = 8 << 20
	biliUserAgent          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

type biliClient struct {
	http    *http.Client
	apiBase *url.URL
	now     func() time.Time

	storeOnce     sync.Once
	wbi           *pluginkit.Loader
	metadataCache *pluginkit.Loader
}

type apiEnvelope[T any] struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type navData struct {
	WBI struct {
		ImgURL string `json:"img_url"`
		SubURL string `json:"sub_url"`
	} `json:"wbi_img"`
}

type wbiKeys struct {
	Img string `json:"img"`
	Sub string `json:"sub"`
}

type videoStat struct {
	View     int64 `json:"view"`
	Danmaku  int64 `json:"danmaku"`
	Reply    int64 `json:"reply"`
	Favorite int64 `json:"favorite"`
	Coin     int64 `json:"coin"`
	Share    int64 `json:"share"`
	Like     int64 `json:"like"`
}

type viewPage struct {
	CID  int64  `json:"cid"`
	Page int    `json:"page"`
	Part string `json:"part"`
}

type viewData struct {
	BVID     string `json:"bvid"`
	AID      int64  `json:"aid"`
	Title    string `json:"title"`
	Pic      string `json:"pic"`
	Desc     string `json:"desc"`
	Duration int64  `json:"duration"`
	PubDate  int64  `json:"pubdate"`
	Owner    struct {
		Name string `json:"name"`
	} `json:"owner"`
	Stat  videoStat  `json:"stat"`
	Pages []viewPage `json:"pages"`
}

type onlineData struct {
	Total json.RawMessage `json:"total"`
	Count json.RawMessage `json:"count"`
}

type onlineViewers struct {
	Total int64
	Count int64
}

type videoMeta struct {
	BVID     string
	AID      int64
	Title    string
	Owner    string
	Cover    string
	Desc     string
	Duration int64
	PubDate  int64
	Stats    videoStat
	CID      int64
	Page     int
	URL      string
	Online   *onlineViewers

	// coverURI and coverAttempted are populated by the message handler after it
	// prefetches the resized cover concurrently with the optional online count.
	// They stay unexported so cached metadata snapshots remain unchanged.
	coverURI       string
	coverAttempted bool
}

type playData struct {
	Durl []struct {
		URL  string `json:"url"`
		Size int64  `json:"size"`
	} `json:"durl"`
}

func newBiliClient(client *http.Client, apiBase string, now func() time.Time) (*biliClient, error) {
	if client == nil {
		client = pluginkit.HTTPClient()
	}
	if now == nil {
		now = time.Now
	}
	parsed, err := url.Parse(apiBase)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("rconsole: invalid Bilibili API base")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return &biliClient{http: client, apiBase: parsed, now: now}, nil
}

// newBiliHTTPClient builds the dedicated Bilibili pool. The short-link
// redirector, api.bilibili.com and the hdslb.com image CDN share this
// transport, so switching between them reuses HTTP/2 connections instead of
// paying a TLS handshake per request.
func newBiliHTTPClient() *http.Client {
	transport, _ := http.DefaultTransport.(*http.Transport)
	if transport != nil {
		transport = transport.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 16
	transport.IdleConnTimeout = 60 * time.Second
	transport.ForceAttemptHTTP2 = true
	// The short-link redirector is the only hop that answers with 302s, but the
	// same client also fetches the cover CDN, so the shared guard applies here:
	// five hops, http/https only, no credentials across a host change. The
	// transport keeps its own pool and ProxyFromEnvironment so a local proxy
	// (HTTP_PROXY=127.0.0.1:...) still works.
	return &http.Client{
		Transport:     transport,
		CheckRedirect: pluginkit.RedirectPolicy(pluginkit.DefaultMaxRedirects),
	}
}

// bindStore installs the plugin-scoped cache. It is safe to call from every
// handler; only the first call wins because the store handle is stable for a
// plugin generation.
func (b *biliClient) bindStore(store sdk.KVStore) {
	b.storeOnce.Do(func() {
		b.wbi = pluginkit.NewLoader(store, wbiCacheTTL)
		b.metadataCache = pluginkit.NewLoader(store, metadataCacheTTL)
	})
}

func (b *biliClient) metadata(ctx context.Context, accountID int64, ref videoRef) (videoMeta, error) {
	if ref.ID == "" {
		return videoMeta{}, errors.New("rconsole: video id is required")
	}
	b.bindStore(nil)
	page := ref.Page
	if page <= 0 {
		page = 1
	}
	key := fmt.Sprintf("rconsole:meta:v2:%d:%s:%d", accountID, ref.ID, page)
	raw, err := b.metadataCache.Load(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		meta, err := b.fetchView(loadCtx, ref)
		if err != nil {
			return nil, err
		}
		return json.Marshal(meta)
	})
	if err != nil {
		return videoMeta{}, err
	}
	var meta videoMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return videoMeta{}, errors.New("rconsole: cached metadata is malformed")
	}
	if meta.URL == "" {
		meta.URL = videoURLForPage(ref.ID, meta.Page)
	}
	return meta, nil
}

func (b *biliClient) fetchView(ctx context.Context, ref videoRef) (videoMeta, error) {
	params := make(url.Values, 4)
	if strings.HasPrefix(strings.ToLower(ref.ID), "av") {
		params.Set("aid", ref.ID[2:])
	} else {
		params.Set("bvid", ref.ID)
	}
	var response apiEnvelope[viewData]
	if err := b.getJSON(ctx, "/x/web-interface/view", params, &response); err != nil {
		return videoMeta{}, err
	}
	// Anonymous view is the normal path. WBI is only needed when Bilibili
	// rejects the unsigned request with a risk-control code; fetching the nav
	// keys up front made a cold metadata call pay an extra round trip even
	// though the unsigned view would have succeeded.
	if isBiliWBIRequiredCode(response.Code) {
		keys, err := b.wbiKeys(ctx)
		if err != nil {
			return videoMeta{}, fmt.Errorf("rconsole: view api code %d (WBI keys unavailable: %w)", response.Code, err)
		}
		params = signWBI(params, keys.Img, keys.Sub, b.now())
		response = apiEnvelope[viewData]{}
		if err := b.getJSON(ctx, "/x/web-interface/view", params, &response); err != nil {
			return videoMeta{}, err
		}
	}
	if response.Code != 0 {
		return videoMeta{}, fmt.Errorf("rconsole: view api code %d", response.Code)
	}
	if response.Data.BVID == "" {
		return videoMeta{}, errors.New("rconsole: view returned no bvid")
	}
	meta := videoMeta{
		BVID: response.Data.BVID, AID: response.Data.AID, Title: response.Data.Title,
		Owner: response.Data.Owner.Name, Cover: normalizeCoverURL(response.Data.Pic),
		Desc: response.Data.Desc, Duration: response.Data.Duration, PubDate: response.Data.PubDate,
		Stats: response.Data.Stat,
	}
	meta.Page = 1
	if page, ok := selectViewPage(response.Data.Pages, ref.Page); ok {
		meta.CID = page.CID
		if page.Page > 0 {
			meta.Page = page.Page
		} else if ref.Page > 0 {
			meta.Page = ref.Page
		}
	}
	meta.URL = videoURLForPage(meta.BVID, meta.Page)
	return meta, nil
}

func isBiliWBIRequiredCode(code int) bool {
	return code == -412 || code == -352
}

func selectViewPage(pages []viewPage, requested int) (viewPage, bool) {
	if len(pages) == 0 {
		return viewPage{}, false
	}
	if requested > 0 && requested <= len(pages) {
		return pages[requested-1], true
	}
	return pages[0], true
}

// biliCoverVariantURL appends a CDN processing suffix only to plain hdslb.com
// image URLs. URLs that already carry an @ suffix are left alone so a
// caller-provided crop is not overwritten.
func biliCoverVariantURL(raw, suffix string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return raw, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "hdslb.com" && !strings.HasSuffix(host, ".hdslb.com") {
		return raw, false
	}
	if strings.Contains(parsed.Path, "@") {
		return raw, false
	}
	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".jpg", ".png", ".webp":
	default:
		return raw, false
	}
	parsed.Path += suffix
	return parsed.String(), true
}

func biliCoverResizeURL(raw string) (string, bool) {
	return biliCoverVariantURL(raw, biliCoverResizeSuffix)
}

func biliCoverDirectURL(raw string) (string, bool) {
	return biliCoverVariantURL(raw, biliCoverDirectSuffix)
}

// coverDataURI prefers the CDN's 640x360 JPEG verbatim: if the response is
// already a reasonably sized JPEG it is base64-encoded without touching the
// pixels. Oversized, non-JPEG, or non-200 direct variants fall back to the
// legacy 672x378 + local resize path, then to the original URL once.
func (b *biliClient) coverDataURI(ctx context.Context, rawURL string, maxWidth int) (string, error) {
	if b == nil || b.http == nil {
		return "", errors.New("rconsole: Bilibili client is not initialized")
	}
	if directURL, ok := biliCoverDirectURL(rawURL); ok {
		directCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		uri, passthrough, err := b.directCoverDataURI(directCtx, directURL)
		cancel()
		if err == nil && passthrough {
			return uri, nil
		}
	}
	requestURL, resized := biliCoverResizeURL(rawURL)
	uri, err := pluginkit.CoverDataURI(ctx, b.http, requestURL, maxWidth)
	if err == nil || !resized {
		return uri, err
	}
	return pluginkit.CoverDataURI(ctx, b.http, rawURL, maxWidth)
}

func (b *biliClient) directCoverDataURI(ctx context.Context, rawURL string) (string, bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", false, errors.New("rconsole: build cover request")
	}
	request.Header.Set("User-Agent", biliUserAgent)
	request.Header.Set("Referer", "https://www.bilibili.com/")
	response, err := b.http.Do(request)
	if err != nil {
		return "", false, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", false, nil
	}
	if response.ContentLength > biliCoverDirectMaxSize {
		return "", false, nil
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, biliCoverDirectMaxSize+1))
	if err != nil {
		return "", false, err
	}
	if len(data) > biliCoverDirectMaxSize {
		return "", false, nil
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" {
		return "", false, nil
	}
	if config.Width != biliCoverDirectWidth || config.Height != biliCoverDirectHeight {
		return "", false, nil
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data), true, nil
}

func (b *biliClient) onlineTotal(ctx context.Context, bvid string, cid int64) (onlineViewers, error) {
	if bvid == "" || cid <= 0 {
		return onlineViewers{}, errors.New("rconsole: online total requires bvid and cid")
	}
	params := url.Values{
		"bvid": {bvid},
		"cid":  {strconv.FormatInt(cid, 10)},
	}
	var response apiEnvelope[onlineData]
	if err := b.getJSON(ctx, "/x/player/online/total", params, &response); err != nil {
		return onlineViewers{}, err
	}
	if response.Code != 0 {
		return onlineViewers{}, fmt.Errorf("rconsole: online total api code %d", response.Code)
	}
	total, err := parseOnlineCount(response.Data.Total)
	if err != nil {
		return onlineViewers{}, err
	}
	count, err := parseOnlineCount(response.Data.Count)
	if err != nil {
		return onlineViewers{}, err
	}
	if total <= 0 || count < 0 {
		return onlineViewers{}, errors.New("rconsole: online total returned empty data")
	}
	return onlineViewers{Total: total, Count: count}, nil
}

func parseOnlineCount(raw json.RawMessage) (int64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, errors.New("rconsole: online count is missing")
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		value, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err != nil {
			return 0, errors.New("rconsole: online count is malformed")
		}
		return value, nil
	}
	var number int64
	if err := json.Unmarshal(raw, &number); err == nil {
		return number, nil
	}
	return 0, errors.New("rconsole: online count is malformed")
}

func (b *biliClient) playURL(ctx context.Context, meta videoMeta) (string, int64, error) {
	if meta.BVID == "" || meta.CID <= 0 {
		return "", 0, errors.New("rconsole: playurl requires bvid and cid")
	}
	params := url.Values{
		"bvid":  {meta.BVID},
		"cid":   {strconv.FormatInt(meta.CID, 10)},
		"qn":    {"64"},
		"fnval": {"1"},
		"fourk": {"0"},
	}
	if keys, err := b.wbiKeys(ctx); err == nil {
		params = signWBI(params, keys.Img, keys.Sub, b.now())
	}
	var response apiEnvelope[playData]
	if err := b.getJSON(ctx, "/x/player/playurl", params, &response); err != nil {
		return "", 0, err
	}
	if response.Code != 0 {
		return "", 0, fmt.Errorf("rconsole: playurl api code %d", response.Code)
	}
	if len(response.Data.Durl) != 1 {
		return "", 0, errors.New("rconsole: no single progressive stream")
	}
	stream := response.Data.Durl[0]
	if err := validateStreamURL(stream.URL); err != nil {
		return "", 0, err
	}
	return stream.URL, stream.Size, nil
}

func (b *biliClient) wbiKeys(ctx context.Context) (wbiKeys, error) {
	b.bindStore(nil)
	raw, err := b.wbi.Load(ctx, "rconsole:wbi:v1", func(loadCtx context.Context) ([]byte, error) {
		keys, err := b.fetchWBIKeys(loadCtx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(keys)
	})
	if err != nil {
		return wbiKeys{}, err
	}
	var keys wbiKeys
	if err := json.Unmarshal(raw, &keys); err != nil || keys.Img == "" || keys.Sub == "" {
		return wbiKeys{}, errors.New("rconsole: cached WBI keys are malformed")
	}
	return keys, nil
}

func (b *biliClient) fetchWBIKeys(ctx context.Context) (wbiKeys, error) {
	var response apiEnvelope[navData]
	if err := b.getJSON(ctx, "/x/web-interface/nav", nil, &response); err != nil {
		return wbiKeys{}, err
	}
	img := keyFromURL(response.Data.WBI.ImgURL)
	sub := keyFromURL(response.Data.WBI.SubURL)
	if img == "" || sub == "" {
		return wbiKeys{}, errors.New("rconsole: nav returned no WBI keys")
	}
	return wbiKeys{Img: img, Sub: sub}, nil
}

func keyFromURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	name := path.Base(parsed.Path)
	return strings.TrimSuffix(name, path.Ext(name))
}

func (b *biliClient) getJSON(ctx context.Context, endpoint string, params url.Values, target any) error {
	if b == nil || b.http == nil || b.apiBase == nil {
		return errors.New("rconsole: Bilibili client is not initialized")
	}
	requestURL := *b.apiBase
	requestURL.Path = strings.TrimRight(b.apiBase.Path, "/") + endpoint
	if params != nil {
		requestURL.RawQuery = params.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return errors.New("rconsole: build API request")
	}
	request.Header.Set("User-Agent", biliUserAgent)
	request.Header.Set("Referer", "https://www.bilibili.com/")
	response, err := b.http.Do(request)
	if err != nil {
		return errors.New("rconsole: API request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("rconsole: API http status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, apiResponseLimit+1))
	if err != nil {
		return errors.New("rconsole: API read failed")
	}
	if len(data) > apiResponseLimit {
		return errors.New("rconsole: API response exceeds limit")
	}
	if err := json.Unmarshal(data, target); err != nil {
		return errors.New("rconsole: API response is malformed")
	}
	return nil
}

func validateStreamURL(raw string) error {
	if raw == "" || len(raw) > 16384 || strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("rconsole: invalid stream URL")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return errors.New("rconsole: invalid stream URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("rconsole: stream URL must be http or https")
	}
	if parsed.User != nil {
		return errors.New("rconsole: stream URL must not contain credentials")
	}
	return nil
}
