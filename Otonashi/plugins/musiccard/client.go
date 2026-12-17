package musiccard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	defaultRequestTimeout = 8 * time.Second
	maxJSONBytes          = 1 << 20
	maxCoverBytes         = 5 << 20
	maxRedirects          = 3
	maxShortLinkHops      = 4
	maxLyricLines         = 4

	browserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Otonashi/1.0"
	apiUserAgent     = "Otonashi/1.0 (musiccard; github.com/nianyuechan/otonashi)"

	neteaseDetailEndpoint = "https://music.163.com/api/song/detail/"
	neteaseLyricEndpoint  = "https://music.163.com/api/song/lyric"
)

var (
	errURLNotAllowed       = errors.New("musiccard: URL is not allowlisted")
	errURLInsecure         = errors.New("musiccard: URL must use https")
	errURLPrivate          = errors.New("musiccard: URL host is private or loopback")
	errTooManyHops         = errors.New("musiccard: too many redirects")
	errHTTPStatus          = errors.New("musiccard: upstream returned non-200 status")
	errBodyTooLarge        = errors.New("musiccard: response exceeds size limit")
	errNotJSON             = errors.New("musiccard: response is not valid JSON")
	errNotImage            = errors.New("musiccard: response is not an allowed image")
	errShortLinkUnresolved = errors.New("musiccard: short link did not resolve")
	errNoMetadata          = errors.New("musiccard: music metadata is missing")

	lyricTimestampPattern = regexp.MustCompile(`\[[0-9]{1,3}:[0-9]{2}(?:[.:][0-9]{1,3})?\]`)
	lyricCreditKeywords   = []string{
		"作词", "作曲", "编曲", "制作人", "监制", "混音", "母带", "和声", "录音", "出品", "发行",
		"词：", "曲：", "词:", "曲:",
		"lyricist", "composer", "arranger", "producer", "mixed by", "mastered by", "written by",
	}
)

type imagePayload struct {
	ContentType string
	Data        []byte
}

type urlValidator func(string) (*url.URL, error)

type musicClient struct {
	transport http.RoundTripper
	timeout   time.Duration
	logger    *slog.Logger
}

func newMusicClient(options Options, logger *slog.Logger) *musicClient {
	transport := http.RoundTripper(nil)
	if options.HTTPClient != nil {
		transport = options.HTTPClient.Transport
	}
	if transport == nil {
		transport = newSecureTransport()
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &musicClient{transport: transport, timeout: timeout, logger: logger}
}

func (c *musicClient) warn(platform, stage string, err error) {
	if c == nil || c.logger == nil || err == nil || errors.Is(err, context.Canceled) {
		return
	}
	c.logger.Warn("musiccard upstream failed",
		"plugin", PluginID,
		"platform", platform,
		"stage", stage,
		"reason", upstreamFailureReason(err),
	)
}

func upstreamFailureReason(err error) string {
	switch {
	case err == nil:
		return "unknown"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errURLNotAllowed), errors.Is(err, errURLInsecure), errors.Is(err, errURLPrivate):
		return "policy"
	case errors.Is(err, errTooManyHops):
		return "redirect_limit"
	case errors.Is(err, errShortLinkUnresolved):
		return "short_link"
	case errors.Is(err, errHTTPStatus):
		return "http_status"
	case errors.Is(err, errBodyTooLarge):
		return "body_limit"
	case errors.Is(err, errNotJSON), errors.Is(err, errNoMetadata):
		return "decode"
	case errors.Is(err, errNotImage):
		return "content_type"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "network"
}

func platformHosts(platform string) map[string]struct{} {
	switch platform {
	case PlatformNetEase:
		return map[string]struct{}{
			"music.163.com": {}, "y.music.163.com": {}, "163cn.tv": {},
		}
	case PlatformQQ:
		return map[string]struct{}{
			"y.qq.com": {}, "c6.y.qq.com": {},
		}
	default:
		return map[string]struct{}{}
	}
}

func imageHosts() map[string]struct{} {
	return map[string]struct{}{
		"p1.music.126.net": {}, "p2.music.126.net": {}, "p3.music.126.net": {}, "p4.music.126.net": {},
		"y.gtimg.cn": {},
	}
}

func validatePlatformURL(platform string) urlValidator {
	hosts := platformHosts(platform)
	return func(raw string) (*url.URL, error) {
		return validateHTTPSURL(raw, hosts)
	}
}

func validateImageURL(raw string) (*url.URL, error) {
	return validateHTTPSURL(raw, imageHosts())
}

func validateHTTPSURL(raw string, hosts map[string]struct{}) (*url.URL, error) {
	if raw == "" || len(raw) > 4096 || strings.ContainsAny(raw, " \t\r\n\x00") {
		return nil, errURLNotAllowed
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil {
		return nil, errURLNotAllowed
	}
	if parsed.Scheme != "https" {
		return nil, errURLInsecure
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, errURLNotAllowed
	}
	host := normalizeHost(parsed.Hostname())
	if _, ok := hosts[host]; !ok {
		return nil, errURLNotAllowed
	}
	if isPrivateOrLoopbackHost(host) {
		return nil, errURLPrivate
	}
	return parsed, nil
}

func isPrivateOrLoopbackHost(host string) bool {
	host = normalizeHost(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return !isPublicIP(ip)
	}
	return false
}

func (c *musicClient) clientFor(validate urlValidator, follow bool) *http.Client {
	client := &http.Client{Transport: c.transport, Timeout: c.timeout}
	if !follow {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		return client
	}
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return errTooManyHops
		}
		if request == nil || request.URL == nil {
			return errURLNotAllowed
		}
		_, err := validate(request.URL.String())
		return err
	}
	return client
}

func (c *musicClient) getJSON(ctx context.Context, rawURL string, validate urlValidator, target any) error {
	parsed, err := validate(rawURL)
	if err != nil {
		return err
	}
	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return errURLNotAllowed
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("User-Agent", apiUserAgent)
	request.Header.Set("Referer", "https://music.163.com/")
	response, err := c.clientFor(validate, true).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errHTTPStatus
	}
	if response.ContentLength > maxJSONBytes {
		return errBodyTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxJSONBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxJSONBytes {
		return errBodyTooLarge
	}
	if err := json.Unmarshal(body, target); err != nil {
		return errNotJSON
	}
	return nil
}

func (c *musicClient) fetchCover(ctx context.Context, rawURL string) (imagePayload, error) {
	parsed, err := validateImageURL(rawURL)
	if err != nil {
		return imagePayload{}, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return imagePayload{}, errURLNotAllowed
	}
	request.Header.Set("Accept", "image/png,image/jpeg,image/webp")
	request.Header.Set("User-Agent", browserUserAgent)
	response, err := c.clientFor(validateImageURL, true).Do(request)
	if err != nil {
		return imagePayload{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return imagePayload{}, errHTTPStatus
	}
	if response.ContentLength > maxCoverBytes {
		return imagePayload{}, errBodyTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxCoverBytes+1))
	if err != nil {
		return imagePayload{}, err
	}
	if len(body) > maxCoverBytes {
		return imagePayload{}, errBodyTooLarge
	}
	media := sniffImageMedia(body)
	if media == "" {
		return imagePayload{}, errNotImage
	}
	return imagePayload{ContentType: media, Data: body}, nil
}

func sniffImageMedia(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}

func (c *musicClient) expandShortLink(ctx context.Context, ref songRef) (songRef, error) {
	if !ref.Short || ref.hasTrackID() {
		return ref, nil
	}
	if ctx.Err() != nil {
		return songRef{}, ctx.Err()
	}
	validate := validatePlatformURL(ref.Platform)
	chainCtx, cancelChain := context.WithTimeout(ctx, c.timeout)
	defer cancelChain()
	current := ref.URL
	for hop := 0; hop < maxShortLinkHops; hop++ {
		if chainCtx.Err() != nil {
			return songRef{}, chainCtx.Err()
		}
		parsed, err := validate(current)
		if err != nil {
			return songRef{}, err
		}
		requestCtx, cancel := context.WithTimeout(chainCtx, c.timeout)
		request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
		if err != nil {
			cancel()
			return songRef{}, errURLNotAllowed
		}
		request.Header.Set("Range", "bytes=0-0")
		request.Header.Set("User-Agent", browserUserAgent)
		response, err := c.clientFor(validate, false).Do(request)
		if err != nil {
			cancel()
			return songRef{}, err
		}
		location := strings.TrimSpace(response.Header.Get("Location"))
		status := response.StatusCode
		_ = response.Body.Close()
		cancel()
		if status < 300 || status >= 400 || location == "" {
			break
		}
		nextURL, err := parsed.Parse(location)
		if err != nil {
			return songRef{}, errURLNotAllowed
		}
		validated, err := validate(nextURL.String())
		if err != nil {
			return songRef{}, err
		}
		if nextRef, ok := parseMusicRefFromURL(validated.String()); ok &&
			nextRef.Platform == ref.Platform && nextRef.hasTrackID() {
			nextRef.CardTitle = ref.CardTitle
			nextRef.CardArtist = ref.CardArtist
			nextRef.CardAlbum = ref.CardAlbum
			nextRef.CardCover = ref.CardCover
			nextRef.CardJumpURL = nextRef.URL
			return nextRef, nil
		}
		current = validated.String()
	}
	return songRef{}, errShortLinkUnresolved
}

type neteaseDetail struct {
	Title      string
	Artist     string
	Album      string
	DurationMS int64
	CoverURL   string
}

type neteaseArtist struct {
	Name string `json:"name"`
}

type neteaseAlbum struct {
	Name   string `json:"name"`
	PicURL string `json:"picUrl"`
}

type neteaseSong struct {
	ID       int64           `json:"id"`
	Name     string          `json:"name"`
	Ar       []neteaseArtist `json:"ar"`
	Artists  []neteaseArtist `json:"artists"`
	Al       neteaseAlbum    `json:"al"`
	Album    neteaseAlbum    `json:"album"`
	Dt       int64           `json:"dt"`
	Duration int64           `json:"duration"`
}

func (c *musicClient) fetchNeteaseDetail(ctx context.Context, id string) (neteaseDetail, error) {
	values := url.Values{}
	values.Set("id", id)
	values.Set("ids", "["+id+"]")
	var payload struct {
		Code  int           `json:"code"`
		Songs []neteaseSong `json:"songs"`
	}
	if err := c.getJSON(ctx, neteaseDetailEndpoint+"?"+values.Encode(), validatePlatformURL(PlatformNetEase), &payload); err != nil {
		return neteaseDetail{}, err
	}
	if payload.Code != 0 && payload.Code != 200 {
		return neteaseDetail{}, errNoMetadata
	}
	if len(payload.Songs) == 0 {
		return neteaseDetail{}, errNoMetadata
	}
	song := payload.Songs[0]
	artists := song.Ar
	if len(artists) == 0 {
		artists = song.Artists
	}
	names := make([]string, 0, len(artists))
	for _, artist := range artists {
		if name := cleanCardText(artist.Name); name != "" {
			names = append(names, name)
		}
	}
	album := song.Al
	if album.Name == "" && album.PicURL == "" {
		album = song.Album
	}
	duration := song.Dt
	if duration <= 0 {
		duration = song.Duration
	}
	cover, _ := normalizeImageURL(album.PicURL)
	return neteaseDetail{
		Title:      cleanCardText(song.Name),
		Artist:     strings.Join(names, " / "),
		Album:      cleanCardText(album.Name),
		DurationMS: duration,
		CoverURL:   cover,
	}, nil
}

func (c *musicClient) fetchNeteaseLyric(ctx context.Context, id string) ([]string, error) {
	values := url.Values{}
	values.Set("id", id)
	values.Set("lv", "1")
	values.Set("kv", "1")
	values.Set("tv", "-1")
	var payload struct {
		Code int `json:"code"`
		Lrc  struct {
			Lyric string `json:"lyric"`
		} `json:"lrc"`
	}
	if err := c.getJSON(ctx, neteaseLyricEndpoint+"?"+values.Encode(), validatePlatformURL(PlatformNetEase), &payload); err != nil {
		return nil, err
	}
	if payload.Code != 0 && payload.Code != 200 {
		return nil, errNoMetadata
	}
	return cleanLyricLines(payload.Lrc.Lyric, maxLyricLines), nil
}

func cleanLyricLines(raw string, maxLines int) []string {
	if strings.TrimSpace(raw) == "" || maxLines <= 0 {
		return nil
	}
	result := make([]string, 0, maxLines)
	seen := make(map[string]struct{}, maxLines)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		line = lyricTimestampPattern.ReplaceAllString(line, "")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			continue
		}
		lower := strings.ToLower(line)
		if isLyricCreditLine(lower) {
			continue
		}
		runes := []rune(line)
		if len(runes) > 100 {
			line = string(runes[:100]) + "…"
		}
		key := strings.ToLower(line)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, line)
		if len(result) >= maxLines {
			break
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func isLyricCreditLine(lower string) bool {
	for _, keyword := range lyricCreditKeywords {
		if strings.Contains(lower, keyword) {
			return true
		}
	}
	return false
}

func newSecureTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		MaxConnsPerHost:       2,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

func safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if parsed := net.ParseIP(host); parsed != nil {
		if !isPublicIP(parsed) {
			return nil, errURLPrivate
		}
		ips = []net.IP{parsed}
	} else {
		addresses, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if len(addresses) == 0 {
			return nil, errURLPrivate
		}
		for _, entry := range addresses {
			if !isPublicIP(entry.IP) {
				return nil, errURLPrivate
			}
			ips = append(ips, entry.IP)
		}
	}
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, target string, _ syscall.RawConn) error {
			targetHost, _, splitErr := net.SplitHostPort(target)
			if splitErr != nil {
				return splitErr
			}
			ip := net.ParseIP(targetHost)
			if ip == nil || !isPublicIP(ip) {
				return errURLPrivate
			}
			return nil
		},
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errURLPrivate
	}
	return nil, lastErr
}

func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 0:
			return false
		case v4[0] == 10:
			return false
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return false
		case v4[0] == 127:
			return false
		case v4[0] == 169 && v4[1] == 254:
			return false
		case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
			return false
		case v4[0] == 192 && v4[1] == 0 && (v4[2] == 0 || v4[2] == 2):
			return false
		case v4[0] == 192 && v4[1] == 88 && v4[2] == 99:
			return false
		case v4[0] == 192 && v4[1] == 168:
			return false
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return false
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100:
			return false
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113:
			return false
		case v4[0] >= 240:
			return false
		default:
			return true
		}
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	if len(ip) >= 4 && ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
		return false
	}
	return ip.IsGlobalUnicast()
}
