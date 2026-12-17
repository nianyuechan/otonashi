package rconsole

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	neteaseAPIBase          = "https://music.163.com"
	neteaseUserAgent        = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	neteaseReferer          = "https://music.163.com/"
	neteaseSearchPath       = "/api/cloudsearch/pc"
	neteaseOuterAudioPath   = "/song/media/outer/url"
	neteaseSearchTimeout    = 8 * time.Second
	neteaseAudioURLTimeout  = 8 * time.Second
	neteaseAudioReadTimeout = 18 * time.Second
	neteaseMaxCandidates    = 8
	neteaseMaxJSONBytes     = 2 << 20
	neteaseMaxAudioBytes    = 30 << 20
	neteaseMaxRedirects     = 4
)

var (
	// The client returns fixed domain errors instead of wrapping url.Error:
	// signed CDN query strings must never reach logs or user-visible replies.
	errNeteaseSearchFailed  = errors.New("netease: public search failed")
	errNeteaseNoResults     = errors.New("netease: no matching songs")
	errNeteaseStreamMissing = errors.New("netease: public stream is unavailable")
	errNeteaseUnsafeMedia   = errors.New("netease: media host is not trusted")
	errNeteaseAudioTooLarge = errors.New("netease: audio exceeds 30 MiB")
	errNeteaseInvalidSong   = errors.New("netease: invalid song id")
)

// neteaseTrack is the only candidate shape that crosses cache or template
// boundaries. Duration is stored both as milliseconds and as the already
// formatted mm:ss label so a cached result renders identically after restart.
type neteaseTrack struct {
	SongID      int64  `json:"song_id"`
	Name        string `json:"name"`
	Artists     string `json:"artists"`
	Album       string `json:"album"`
	DurationMS  int64  `json:"duration_ms"`
	Duration    string `json:"duration"`
	CoverURL    string `json:"cover_url,omitempty"`
	AuditionFee int    `json:"fee,omitempty"`
}

type neteaseClient struct {
	http    *http.Client
	apiBase *url.URL
	now     func() time.Time
}

type neteaseSearchEnvelope struct {
	Code   int `json:"code"`
	Result struct {
		Songs []neteaseSearchSong `json:"songs"`
	} `json:"result"`
}

type neteaseSearchSong struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Fee      int    `json:"fee"`
	Duration int64  `json:"dt"`
	Artists  []struct {
		Name string `json:"name"`
	} `json:"ar"`
	Album struct {
		Name   string `json:"name"`
		PicURL string `json:"picUrl"`
	} `json:"al"`
}

func newNeteaseClient(httpClient *http.Client, base string, now func() time.Time) (*neteaseClient, error) {
	if httpClient == nil {
		return nil, errors.New("rconsole: netease requires an HTTP client")
	}
	parsed, err := parseNeteaseAPIBase(base)
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	return &neteaseClient{http: httpClient, apiBase: parsed, now: now}, nil
}

func parseNeteaseAPIBase(raw string) (*url.URL, error) {
	base := strings.TrimSpace(raw)
	if base == "" {
		base = neteaseAPIBase
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" {
		return nil, errors.New("rconsole: invalid netease API base")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("rconsole: netease API base must be http(s)")
	}
	if parsed.User != nil {
		return nil, errors.New("rconsole: netease API base must not carry userinfo")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed, nil
}

// search uses the public cloudsearch endpoint, which already carries album
// artwork, artist arrays and millisecond duration. It deliberately does not
// request song detail a second time.
func (c *neteaseClient) search(ctx context.Context, keyword string) ([]neteaseTrack, error) {
	query := normalizeNeteaseQuery(keyword)
	if query == "" {
		return nil, errNeteaseSearchFailed
	}
	searchCtx, cancel := context.WithTimeout(ctx, neteaseSearchTimeout)
	defer cancel()

	endpoint := c.apiURL(neteaseSearchPath, url.Values{
		"s":      []string{query},
		"type":   []string{"1"},
		"limit":  []string{strconv.Itoa(neteaseMaxCandidates)},
		"offset": []string{"0"},
	})
	request, err := http.NewRequestWithContext(searchCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errNeteaseSearchFailed
	}
	request.Header.Set("User-Agent", neteaseUserAgent)
	request.Header.Set("Referer", neteaseReferer)
	request.Header.Set("Accept", "application/json")

	// The search endpoint is not expected to redirect. Refusing redirects
	// keeps a compromised or misconfigured API base from turning this request
	// into an SSRF pivot.
	client := c.cloneWithoutRedirects()
	response, err := client.Do(request)
	if err != nil {
		return nil, errNeteaseSearchFailed
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errNeteaseSearchFailed
	}
	body, err := readNeteaseLimited(response.Body, neteaseMaxJSONBytes)
	if err != nil {
		return nil, errNeteaseSearchFailed
	}
	var envelope neteaseSearchEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errNeteaseSearchFailed
	}
	if envelope.Code != 0 && envelope.Code != 200 {
		return nil, errNeteaseSearchFailed
	}
	tracks := make([]neteaseTrack, 0, neteaseMaxCandidates)
	for _, song := range envelope.Result.Songs {
		if len(tracks) >= neteaseMaxCandidates {
			break
		}
		if song.ID <= 0 {
			continue
		}
		artists := make([]string, 0, len(song.Artists))
		for _, artist := range song.Artists {
			if name := cleanNeteaseField(artist.Name); name != "" {
				artists = append(artists, name)
			}
		}
		tracks = append(tracks, neteaseTrack{
			SongID:      song.ID,
			Name:        fallbackNeteaseText(song.Name, "未命名歌曲"),
			Artists:     strings.Join(artists, " / "),
			Album:       cleanNeteaseField(song.Album.Name),
			DurationMS:  song.Duration,
			Duration:    neteaseDurationLabel(song.Duration),
			CoverURL:    normalizeNeteaseMediaURL(song.Album.PicURL),
			AuditionFee: song.Fee,
		})
	}
	if len(tracks) == 0 {
		return nil, errNeteaseNoResults
	}
	return tracks, nil
}

// audioURL asks the official outer-url service for a public audition stream.
// A free track answers 302 to *.music.126.net; a VIP or otherwise unavailable
// track answers 302 to /404. The signed final URL is validated but never logged.
func (c *neteaseClient) audioURL(ctx context.Context, songID int64) (string, error) {
	if songID <= 0 {
		return "", errNeteaseInvalidSong
	}
	resolveCtx, cancel := context.WithTimeout(ctx, neteaseAudioURLTimeout)
	defer cancel()

	endpoint := c.apiURL(neteaseOuterAudioPath, url.Values{
		"id": []string{strconv.FormatInt(songID, 10) + ".mp3"},
	})
	request, err := http.NewRequestWithContext(resolveCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errNeteaseStreamMissing
	}
	request.Header.Set("User-Agent", neteaseUserAgent)
	request.Header.Set("Referer", neteaseReferer)
	request.Header.Set("Accept", "audio/mpeg,audio/*;q=0.9,*/*;q=0.5")

	response, err := c.cloneWithoutRedirects().Do(request)
	if err != nil {
		return "", errNeteaseStreamMissing
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location := strings.TrimSpace(response.Header.Get("Location"))
		if location == "" {
			return "", errNeteaseStreamMissing
		}
		target, parseErr := url.Parse(location)
		if parseErr != nil {
			return "", errNeteaseStreamMissing
		}
		if !target.IsAbs() {
			target = c.apiBase.ResolveReference(target)
		}
		if strings.EqualFold(target.Path, "/404") || strings.HasSuffix(strings.ToLower(target.Path), "/404") {
			return "", errNeteaseStreamMissing
		}
		safe, safeErr := parseNeteaseMediaURL(target.String())
		if safeErr != nil {
			return "", safeErr
		}
		return safe.String(), nil
	case http.StatusOK:
		// Some deployments answer with the audio bytes directly. Preserve that
		// URL only when it is an official media host, and reject HTML blocks.
		safe, safeErr := parseNeteaseMediaURL(endpoint)
		if safeErr != nil {
			return "", safeErr
		}
		contentType := strings.ToLower(response.Header.Get("Content-Type"))
		if strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, "json") ||
			strings.Contains(contentType, "html") {
			return "", errNeteaseStreamMissing
		}
		return safe.String(), nil
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return "", errNeteaseStreamMissing
	default:
		return "", errNeteaseStreamMissing
	}
}

// downloadAudio streams an already validated public stream into a unique file
// under tempDir. Every failure path closes and removes the file; the caller owns
// the returned absolute path and must defer os.Remove.
func (c *neteaseClient) downloadAudio(ctx context.Context, rawURL, tempDir string) (string, error) {
	safe, err := parseNeteaseMediaURL(rawURL)
	if err != nil {
		return "", err
	}
	readCtx, cancel := context.WithTimeout(ctx, neteaseAudioReadTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(readCtx, http.MethodGet, safe.String(), nil)
	if err != nil {
		return "", errNeteaseStreamMissing
	}
	request.Header.Set("User-Agent", neteaseUserAgent)
	request.Header.Set("Referer", neteaseReferer)
	request.Header.Set("Accept", "audio/mpeg,audio/*;q=0.9,application/octet-stream;q=0.5")

	client := c.cloneWithMediaRedirects()
	response, err := client.Do(request)
	if err != nil {
		return "", errNeteaseStreamMissing
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return "", errNeteaseStreamMissing
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	if strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, "json") ||
		strings.Contains(contentType, "html") {
		return "", errNeteaseStreamMissing
	}
	if response.ContentLength > neteaseMaxAudioBytes {
		return "", errNeteaseAudioTooLarge
	}
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	file, err := os.CreateTemp(tempDir, "otonashi-netease-*.mp3")
	if err != nil {
		return "", errNeteaseStreamMissing
	}
	path := file.Name()
	success := false
	defer func() {
		if !success {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()

	written, copyErr := io.Copy(file, io.LimitReader(response.Body, neteaseMaxAudioBytes+1))
	if copyErr != nil {
		return "", errNeteaseStreamMissing
	}
	if written <= 0 {
		return "", errNeteaseStreamMissing
	}
	if written > neteaseMaxAudioBytes {
		return "", errNeteaseAudioTooLarge
	}
	if err := file.Close(); err != nil {
		return "", errNeteaseStreamMissing
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", errNeteaseStreamMissing
	}
	success = true
	return absolute, nil
}

func (c *neteaseClient) cloneWithoutRedirects() *http.Client {
	clone := *c.http
	clone.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &clone
}

func (c *neteaseClient) cloneWithMediaRedirects() *http.Client {
	clone := *c.http
	clone.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= neteaseMaxRedirects {
			return errors.New("rconsole: too many netease media redirects")
		}
		safe, err := parseNeteaseMediaURL(request.URL.String())
		if err != nil {
			return err
		}
		request.URL = safe
		request.Header.Set("User-Agent", neteaseUserAgent)
		request.Header.Set("Referer", neteaseReferer)
		return nil
	}
	return &clone
}

func (c *neteaseClient) apiURL(path string, values url.Values) string {
	target := *c.apiBase
	target.Path = strings.TrimRight(c.apiBase.Path, "/") + path
	target.RawPath = ""
	target.RawQuery = values.Encode()
	return target.String()
}

func readNeteaseLimited(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("rconsole: netease response exceeds limit")
	}
	return data, nil
}

func normalizeNeteaseQuery(raw string) string {
	clean := cleanNeteaseText(raw)
	clean = strings.TrimLeftFunc(clean, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",，:：、", r)
	})
	runes := []rune(clean)
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return string(runes)
}

func cleanNeteaseText(raw string) string {
	raw = strings.TrimSpace(raw)
	mapped := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, raw)
	return strings.Join(strings.Fields(mapped), " ")
}

// cleanNeteaseField removes invisible padding commonly embedded in NetEase
// artist and album fields. Normal inter-word spaces are preserved as one
// space; zero-width format characters and wide fillers are dropped so an
// artist consisting only of fillers becomes empty rather than a fake label.
func cleanNeteaseField(raw string) string {
	mapped := strings.Map(func(r rune) rune {
		if r == '\u3164' || r == '\uffa0' || r == '\u2800' || r == '\u3000' ||
			unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, raw)
	return strings.Join(strings.Fields(mapped), " ")
}

func fallbackNeteaseText(raw, fallback string) string {
	clean := cleanNeteaseText(raw)
	if clean == "" {
		return fallback
	}
	runes := []rune(clean)
	if len(runes) > 100 {
		runes = runes[:100]
	}
	return string(runes)
}

// neteaseSubtitle joins artist and album, skipping blank fields so an empty
// artist never produces a leading separator in a card or audio receipt.
func neteaseSubtitle(artists, album string) string {
	parts := make([]string, 0, 2)
	if value := cleanNeteaseField(artists); value != "" {
		parts = append(parts, value)
	}
	if value := cleanNeteaseField(album); value != "" {
		parts = append(parts, value)
	}
	return strings.Join(parts, " · ")
}

func neteaseDurationLabel(milliseconds int64) string {
	seconds := milliseconds / 1000
	if seconds < 0 {
		seconds = 0
	}
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	remain := seconds % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, remain)
	}
	return fmt.Sprintf("%02d:%02d", minutes, remain)
}

// parseNeteaseMediaURL accepts only official NetEase media hosts, strips an
// explicit default port, upgrades http to https and rejects userinfo or any
// non-default port. This exact function gates covers, redirects and audio.
func parseNeteaseMediaURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errNeteaseUnsafeMedia
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil, errNeteaseUnsafeMedia
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errNeteaseUnsafeMedia
	}
	if parsed.User != nil {
		return nil, errNeteaseUnsafeMedia
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !neteaseMediaHostAllowed(host) {
		return nil, errNeteaseUnsafeMedia
	}
	port := parsed.Port()
	switch {
	case parsed.Scheme == "https" && (port == "" || port == "443"):
	case parsed.Scheme == "http" && (port == "" || port == "80"):
	default:
		return nil, errNeteaseUnsafeMedia
	}
	// Force TLS and canonicalize the host:port pair. The CDN signs the path and
	// query, not the scheme; HTTPS is verified against the same host.
	parsed.Scheme = "https"
	if host != parsed.Hostname() || port != "" {
		parsed.Host = net.JoinHostPort(host, "443")
	}
	parsed.Fragment = ""
	return parsed, nil
}

func neteaseMediaHostAllowed(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "music.163.com" || strings.HasSuffix(host, ".music.163.com") ||
		host == "music.126.net" || strings.HasSuffix(host, ".music.126.net")
}

func normalizeNeteaseMediaURL(raw string) string {
	parsed, err := parseNeteaseMediaURL(raw)
	if err != nil {
		return ""
	}
	return parsed.String()
}

// netease_card geometry: netease_card.html uses the shared 760 px
// crystal-glass card (28 px radius, 1 px card border, 20/18 px body padding,
// 72 px header, 58 px frosted song rows with an 8 px gap, an 18 px hint line
// and the unframed 27 px footer). The fixed part before the first row is
// neteaseCardBase and each row advances 58+8 = 66 px, which is exactly
// neteaseTrackHeight.
const neteaseCardMaxRows = 10

func neteaseCardLayoutHeight(count int) int {
	if count < 1 {
		count = 1
	}
	return neteaseCardBase + count*neteaseTrackHeight
}
