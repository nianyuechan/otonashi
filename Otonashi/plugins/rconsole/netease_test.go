package rconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"image"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type neteaseRoundTripFunc func(*http.Request) (*http.Response, error)

func (function neteaseRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

func neteaseHTTPResponse(request *http.Request, status int, contentType string, body []byte) *http.Response {
	header := make(http.Header)
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	return &http.Response{
		StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header: header, Body: io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)), Request: request,
	}
}

func neteaseRedirectResponse(request *http.Request, location string) *http.Response {
	header := make(http.Header)
	header.Set("Location", location)
	return &http.Response{
		StatusCode: http.StatusFound, Status: "302 Found",
		Header: header, Body: http.NoBody, ContentLength: 0, Request: request,
	}
}

func neteaseSongDocument(songs ...map[string]any) []byte {
	payload, err := json.Marshal(map[string]any{
		"code": 200,
		"result": map[string]any{
			"songs": songs,
		},
	})
	if err != nil {
		panic(err)
	}
	return payload
}

func neteaseSong(id int64, name string, artists []string, album, cover string, durationMS int64, fee int) map[string]any {
	artistItems := make([]any, 0, len(artists))
	for _, name := range artists {
		artistItems = append(artistItems, map[string]any{"name": name})
	}
	return map[string]any{
		"id": id, "name": name, "fee": fee, "dt": durationMS,
		"ar": artistItems,
		"al": map[string]any{"name": album, "picUrl": cover},
	}
}

func newNeteaseTestPlugin(t *testing.T, client *http.Client, tempDir string) *plugin {
	t.Helper()
	if tempDir == "" {
		tempDir = t.TempDir()
	}
	instance := New(Options{
		HTTPClient: client, NeteaseAPIBase: "https://music.163.com",
		TempDir: tempDir, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Workers: 1, QueueSize: 8,
	})
	plugin, ok := instance.(*plugin)
	if !ok {
		t.Fatalf("New returned %T", instance)
	}
	return plugin
}

func newNeteaseContext(sender sdk.Sender, renderer sdk.Renderer, store sdk.KVStore, account, group, user int64, text string) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", SelfID: account,
			UserID: user, GroupID: group, Message: []sdk.Segment{sdk.Text(text)},
		},
		Sender: sender, Render: renderer, Store: store,
		Runtime: sdk.RuntimeContext{
			AccountID: account, UserID: user, GroupID: group, MessageType: "group",
		},
	}
}

type neteaseSender struct {
	mu          sync.Mutex
	ch          chan sdk.Outgoing
	recordPaths []string
}

func newNeteaseSender() *neteaseSender {
	return &neteaseSender{ch: make(chan sdk.Outgoing, 32)}
}

func (s *neteaseSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	for _, segment := range outgoing.Message {
		if segment.Type != "record" {
			continue
		}
		if path, ok := segment.Data["file"].(string); ok {
			s.recordPaths = append(s.recordPaths, path)
		}
	}
	s.mu.Unlock()
	s.ch <- outgoing
	return sdk.SendResult{MessageID: 1}, nil
}

func (s *neteaseSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *neteaseSender) next(t *testing.T) sdk.Outgoing {
	t.Helper()
	select {
	case outgoing := <-s.ch:
		return outgoing
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for netease outbound message")
		return sdk.Outgoing{}
	}
}

func (s *neteaseSender) records() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.recordPaths...)
}

func (s *neteaseSender) assertNoMessage(t *testing.T) {
	t.Helper()
	select {
	case outgoing := <-s.ch:
		t.Fatalf("unexpected extra outbound: %#v", outgoing.Message)
	default:
	}
}

func neteaseOutgoingText(outgoing sdk.Outgoing) string {
	var builder strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

func neteaseHasSegment(outgoing sdk.Outgoing, kind string) bool {
	for _, segment := range outgoing.Message {
		if segment.Type == kind {
			return true
		}
	}
	return false
}

func TestNeteaseCommandQueriesStripLeadingSeparators(t *testing.T) {
	tests := []struct {
		command string
		pattern interface {
			FindStringSubmatch(string) []string
		}
	}{
		{command: "#点歌", pattern: neteasePickPattern},
		{command: "#网易云点歌", pattern: neteasePickPattern},
		{command: "#播放", pattern: neteasePlayPattern},
	}
	for _, test := range tests {
		for _, separator := range []string{",", "，", ":", "：", "、"} {
			name := test.command + separator
			t.Run(name, func(t *testing.T) {
				match := test.pattern.FindStringSubmatch(test.command + separator + " 天之弱")
				if len(match) != 2 {
					t.Fatalf("command did not match: %#v", match)
				}
				if got := normalizeNeteaseQuery(match[1]); got != "天之弱" {
					t.Fatalf("normalized query = %q, want %q", got, "天之弱")
				}
			})
		}
	}
	if got := normalizeNeteaseQuery("  ，：、  "); got != "" {
		t.Fatalf("separator-only query = %q, want empty", got)
	}
	if got := normalizeNeteaseQuery("天之弱, Live"); got != "天之弱, Live" {
		t.Fatalf("inner punctuation changed: %q", got)
	}
}

func TestNeteasePickLeadingSeparatorUsesCanonicalSearchDisplayAndCache(t *testing.T) {
	var searches atomic.Int32
	payload := neteaseSongDocument(neteaseSong(101, "天之弱", []string{"164"}, "天之弱", "", 184000, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		searches.Add(1)
		if got := request.URL.Query().Get("s"); got != "天之弱" {
			t.Errorf("search keyword = %q, want %q", got, "天之弱")
		}
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	renderer := &recordingRenderer{image: testCardPNG(t)}
	sender := newNeteaseSender()
	store := newTestStore()
	for _, command := range []string{"#点歌, 天之弱", "#点歌 天之弱"} {
		cmdCtx := newNeteaseContext(sender, renderer, store, 10001, 20001, 30001, command)
		if result, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
			t.Fatalf("pick %q = %v, %v", command, result, err)
		}
		if outgoing := sender.next(t); !neteaseHasSegment(outgoing, "image") {
			t.Fatalf("pick %q outbound = %#v", command, outgoing.Message)
		}
	}
	if searches.Load() != 1 || renderer.calls.Load() != 1 {
		t.Fatalf("search=%d render=%d, want punctuation and plain queries to share caches", searches.Load(), renderer.calls.Load())
	}
	html := renderer.html()
	if !strings.Contains(html, `title="天之弱">「天之弱」</h1>`) || strings.Contains(html, "「, 天之弱」") {
		t.Fatalf("card title was not normalized: %s", html)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, ok := store.data[neteaseSearchCacheKey(10001, "天之弱")]; !ok {
		t.Fatal("canonical search cache key was not stored")
	}
	if _, ok := store.data[neteaseSearchCacheKey(10001, ", 天之弱")]; ok {
		t.Fatal("punctuated search cache key was stored")
	}
	var selection neteaseSelection
	if err := json.Unmarshal(store.data[neteaseSelectionKey(10001, "group:20001")], &selection); err != nil {
		t.Fatal(err)
	}
	if selection.Query != "天之弱" {
		t.Fatalf("selection query = %q, want %q", selection.Query, "天之弱")
	}
}

func TestNeteasePlayLeadingSeparatorUsesCanonicalSearch(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "天之弱", []string{"164"}, "天之弱", "", 184000, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch {
		case request.URL.Path == neteaseSearchPath:
			if got := request.URL.Query().Get("s"); got != "天之弱" {
				t.Errorf("search keyword = %q, want %q", got, "天之弱")
			}
			return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
		case request.URL.Path == neteaseOuterAudioPath:
			return neteaseRedirectResponse(request, "https://m701.music.126.net/audio/101.mp3"), nil
		case request.URL.Hostname() == "m701.music.126.net":
			return neteaseHTTPResponse(request, http.StatusOK, "audio/mpeg", []byte("ID3-audio")), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL.Redacted())
		}
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	sender := newNeteaseSender()
	cmdCtx := newNeteaseContext(sender, nil, newTestStore(), 10001, 20001, 30001, "#播放： 天之弱")
	if result, err := instance.handleNeteasePlay(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
		t.Fatalf("play = %v, %v", result, err)
	}
	if outgoing := sender.next(t); !neteaseHasSegment(outgoing, "record") {
		t.Fatalf("play outbound = %#v", outgoing.Message)
	}
}

func TestNeteaseSubtitleFiltersEmptyFields(t *testing.T) {
	tests := []struct {
		name    string
		artists string
		album   string
		want    string
	}{
		{name: "both", artists: "周杰伦", album: "叶惠美", want: "周杰伦 · 叶惠美"},
		{name: "empty artist", artists: "   ", album: "叶惠美", want: "叶惠美"},
		{name: "empty album", artists: "周杰伦", album: "", want: "周杰伦"},
		{name: "both empty", artists: "", album: " ", want: ""},
		{name: "hangul filler artist", artists: "\u3164", album: "枯萎的花", want: "枯萎的花"},
		{name: "braille blank artist", artists: "\u2800", album: "枯萎的花", want: "枯萎的花"},
		{name: "zero width artist", artists: "\u200b\ufeff", album: "枯萎的花", want: "枯萎的花"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := neteaseSubtitle(test.artists, test.album); got != test.want {
				t.Fatalf("subtitle = %q, want %q", got, test.want)
			}
		})
	}
	data := buildNeteaseCardData("枯萎的花", []neteaseTrack{{
		Name: "枯萎的花", Artists: "\u3164", Album: "枯萎的花", Duration: "04:30",
	}})
	if len(data.Songs) != 1 || data.Songs[0].Subtitle != "枯萎的花" {
		t.Fatalf("card subtitle = %#v", data.Songs)
	}
	if strings.HasPrefix(data.Songs[0].Subtitle, "·") || strings.Contains(data.Songs[0].Subtitle, " · ") {
		t.Fatalf("card subtitle has a stray separator: %q", data.Songs[0].Subtitle)
	}
}

func TestNeteaseCardHeaderRendersQueryAndCount(t *testing.T) {
	data := buildNeteaseCardData("枯萎的花", []neteaseTrack{
		{Name: "枯萎的花", Artists: "\u3164", Album: "枯萎的花", Duration: "04:30"},
		{Name: "另一首", Artists: "歌手", Album: "专辑", Duration: "03:20"},
	})
	parsed, err := sdk.ParseHTMLTemplate("rconsole.netease.header.test", string(neteaseCardHTML))
	if err != nil {
		t.Fatal(err)
	}
	markup, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="nt-pill nt-pill--brand"`,
		`NETEASE · 网易云点歌`,
		`class="nt-pill nt-pill--count"`,
		`共 2 首`,
		`<h1 class="nt-title" title="枯萎的花">「枯萎的花」</h1>`,
		`class="nt-hint"`,
		`发送 #听1 ~ #听2`,
	} {
		if !strings.Contains(markup, want) {
			t.Fatalf("header markup missing %q", want)
		}
	}
	for _, unwanted := range []string{"今晚，听点什么", "关键词 ·", `class="pill pill--accent nt-query"`, `class="nt-vinyl"`} {
		if strings.Contains(markup, unwanted) {
			t.Fatalf("header markup still contains %q", unwanted)
		}
	}
}

func neteaseCardFixtureTracks() []neteaseTrack {
	names := []string{"天之弱", "夜に駆ける", "群青", "アイドル", "たぶん", "ハルジオン", "祝福", "彗星"}
	tracks := make([]neteaseTrack, 0, len(names))
	for index, name := range names {
		tracks = append(tracks, neteaseTrack{
			SongID: int64(1001 + index), Name: name, Artists: "YOASOBI",
			Album: "THE BOOK", DurationMS: int64(184000 + index*1000),
			Duration: neteaseDurationLabel(int64(184000 + index*1000)),
		})
	}
	return tracks
}

func TestNeteaseCardUsesOnlyFirstCandidateCover(t *testing.T) {
	tracks := neteaseCardFixtureTracks()
	tracks[1].CoverURL = "https://p2.music.126.net/second.jpg"
	if cover := buildNeteaseCardData("天之弱", tracks).Cover; cover != "" {
		t.Fatalf("card used a later candidate cover %q when the first candidate had none", cover)
	}
	tracks[0].CoverURL = "https://p1.music.126.net/first.jpg"
	if cover := buildNeteaseCardData("天之弱", tracks).Cover; cover != template.URL(tracks[0].CoverURL) {
		t.Fatalf("card cover = %q, want first candidate cover", cover)
	}
}

func TestNeteaseCardUsesGlassBackdropAndFooter(t *testing.T) {
	data := buildNeteaseCardData("天之弱", neteaseCardFixtureTracks())
	data.Songs[0].Cover = template.URL("data:image/png;base64,QUFBQQ==")
	data.Cover = template.URL("data:image/png;base64,AAAA")
	parsed, err := sdk.ParseHTMLTemplate("rconsole.netease.glass.test", string(neteaseCardHTML))
	if err != nil {
		t.Fatal(err)
	}
	markup, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="ready"`,
		`width: 760px`,
		`border-radius: 28px`,
		`class="oto-glass-wash"`,
		`class="oto-motif"`,
		`opacity: 0.085`,
		`class="nt-backdrop"`,
		`class="nt-pill nt-pill--brand"`,
		`class="nt-pill nt-pill--count"`,
		`共 8 首`,
		`发送 #听1 ~ #听8`,
		`class="nt-index"`,
		`class="nt-cover"`,
		`class="nt-duration"`,
		`OTONASHI · 音无`,
		`NETEASE · MUSIC`,
	} {
		if !strings.Contains(markup, want) {
			t.Fatalf("glass card markup missing %q", want)
		}
	}
	if !strings.Contains(markup, `data:image/png;base64,AAAA`) {
		t.Fatal("backdrop data URI missing")
	}
	if !strings.Contains(markup, `data:image/png;base64,QUFBQQ==`) {
		t.Fatal("per-song album cover missing")
	}
	if count := strings.Count(markup, `data:image/png;base64,AAAA`); count != 1 {
		t.Fatalf("backdrop occurs %d times, want 1", count)
	}
	for _, unwanted := range []string{"by Rukawa", `linear-gradient(145deg,#090B1D`, `class="nt-vinyl"`, `class="nt-badge"`} {
		if strings.Contains(markup, unwanted) {
			t.Fatalf("glass card markup still contains %q", unwanted)
		}
	}

	data.Cover = ""
	data.Songs[0].Cover = ""
	withoutBackdrop, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(withoutBackdrop, `class="nt-backdrop"`) {
		t.Fatal("no-backdrop card must not render an empty backdrop image")
	}
	if !strings.Contains(withoutBackdrop, `class="nt-cover"`) || !strings.Contains(withoutBackdrop, `<svg viewBox="0 0 24 24"`) {
		t.Fatal("coverless song row lost its music-note placeholder")
	}
}

func TestNeteaseCardRendererUsesTransparentHighDensityStableViewport(t *testing.T) {
	instance := newNeteaseTestPlugin(t, nil, t.TempDir())
	renderer := &smokeRenderer{}
	data := buildNeteaseCardData("天之弱", neteaseCardFixtureTracks())
	card, err := instance.neteaseCardRenderer(renderer, neteaseCardHeight(len(data.Songs)))
	if err != nil {
		t.Fatal(err)
	}
	if result := card.Render(context.Background(), data, "fallback"); !result.Image {
		t.Fatalf("card render returned text: %#v", result)
	}
	options := renderer.request.Options
	if options.Width != 760 || options.Height != neteaseCardHeight(len(data.Songs)) {
		t.Fatalf("viewport = %dx%d", options.Width, options.Height)
	}
	if options.DeviceScaleFactor != 2 || options.WaitUntil != sdk.WaitDocumentStable ||
		options.WaitSelector != "#ready" || !options.OmitBackground {
		t.Fatalf("render options = %+v", options)
	}
	if !strings.Contains(renderer.request.HTML, `id="ready"`) {
		t.Fatal("render request HTML has no #ready root")
	}
}

func TestNeteasePickWithoutCoverUsesBackgroundAndCacheSeparatesIt(t *testing.T) {
	var searches atomic.Int32
	payload := neteaseSongDocument(neteaseSong(101, "天之弱", []string{"164"}, "天之弱", "", 184000, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		searches.Add(1)
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	backgrounds := []string{"data:image/png;base64,QUJD", "data:image/png;base64,QUJFRg=="}
	var backgroundCalls atomic.Int32
	store := newTestStore()
	instance := New(Options{
		HTTPClient: client, NeteaseAPIBase: "https://music.163.com", TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			if request.AccountID != 10001 || request.GroupID != 20001 || request.UserID != 30001 || request.Store != store {
				t.Errorf("background request = %+v", request)
			}
			index := int(backgroundCalls.Add(1)) - 1
			return BackgroundImage{URI: backgrounds[index]}
		},
	}).(*plugin)
	renderer := &recordingRenderer{image: testCardPNG(t)}
	sender := newNeteaseSender()
	for range 2 {
		cmdCtx := newNeteaseContext(sender, renderer, store, 10001, 20001, 30001, "#点歌 天之弱")
		if result, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
			t.Fatalf("pick = %v, %v", result, err)
		}
		if outgoing := sender.next(t); !neteaseHasSegment(outgoing, "image") {
			t.Fatalf("pick outbound = %#v", outgoing.Message)
		}
	}
	if searches.Load() != 1 || backgroundCalls.Load() != 2 || renderer.calls.Load() != 2 {
		t.Fatalf("search=%d background=%d render=%d, want cached search and background-specific cards",
			searches.Load(), backgroundCalls.Load(), renderer.calls.Load())
	}
	html := renderer.html()
	if !strings.Contains(html, `class="nt-backdrop"`) || strings.Count(html, backgrounds[1]) != 1 {
		t.Fatalf("latest background was not rendered as backdrop only: %s", html)
	}
	if strings.Contains(html, backgrounds[0]) {
		t.Fatal("stale background card was reused for a different backdrop")
	}
}

// TestNeteasePickWithCoverPrefersBackgroundWallpaperAndFallsBackToCover pins
// the backdrop priority: a resolved external wallpaper wins even when the
// first candidate has a cover, and an empty wallpaper falls back to that cover.
func TestNeteasePickWithCoverPrefersBackgroundWallpaperAndFallsBackToCover(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "天之弱", []string{"164"}, "天之弱", "https://p1.music.126.net/cover.jpg", 184000, 8))
	png := testCardPNG(t)
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host == "music.163.com" {
			return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
		}
		return neteaseHTTPResponse(request, http.StatusOK, "image/png", png), nil
	})}
	const wallpaper = "data:image/png;base64,V0FMTFBBUEVS"
	pick := func(t *testing.T, options Options) string {
		t.Helper()
		options.HTTPClient = client
		options.NeteaseAPIBase = "https://music.163.com"
		options.TempDir = t.TempDir()
		options.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
		options.Workers = 1
		options.QueueSize = 8
		renderer := &recordingRenderer{image: png}
		sender := newNeteaseSender()
		cmdCtx := newNeteaseContext(sender, renderer, newTestStore(), 10001, 20001, 30001, "#点歌 天之弱")
		instance, ok := New(options).(*plugin)
		if !ok {
			t.Fatal("New did not return *plugin")
		}
		if result, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
			t.Fatalf("pick = %v, %v", result, err)
		}
		if outgoing := sender.next(t); !neteaseHasSegment(outgoing, "image") {
			t.Fatalf("pick outbound = %#v", outgoing.Message)
		}
		return renderer.html()
	}

	var backgroundCalls atomic.Int32
	withWallpaper := pick(t, Options{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			backgroundCalls.Add(1)
			return BackgroundImage{URI: wallpaper}
		},
	})
	if backgroundCalls.Load() != 1 {
		t.Fatalf("background provider calls = %d, want 1 even with a first-song cover", backgroundCalls.Load())
	}
	if got := neteaseBackdropSrc(t, withWallpaper); got != wallpaper {
		t.Fatalf("backdrop src = %q, want the external wallpaper", got)
	}
	if strings.Count(withWallpaper, wallpaper) != 1 {
		t.Fatalf("wallpaper occurrences = %d, want 1 (backdrop only)", strings.Count(withWallpaper, wallpaper))
	}
	if !strings.Contains(withWallpaper, `class="nt-cover"`) || !strings.Contains(withWallpaper, "data:image/jpeg;base64,") {
		t.Fatal("song cover missing when the external wallpaper is used as backdrop")
	}

	withoutWallpaper := pick(t, Options{})
	backdrop := neteaseBackdropSrc(t, withoutWallpaper)
	if !strings.HasPrefix(backdrop, "data:image/jpeg;base64,") {
		t.Fatalf("fallback backdrop src = %q, want the first-song cover data URI", backdrop)
	}
	if count := strings.Count(withoutWallpaper, backdrop); count != 2 {
		t.Fatalf("first-song cover occurrences = %d, want 2 (backdrop + song row)", count)
	}
	if strings.Contains(withoutWallpaper, "p1.music.126.net") {
		t.Fatal("raw cover URL leaked into rendered HTML")
	}
}

func neteaseBackdropSrc(t *testing.T, html string) string {
	t.Helper()
	const marker = `class="nt-backdrop" src="`
	start := strings.Index(html, marker)
	if start < 0 {
		t.Fatalf("rendered HTML has no nt-backdrop image: %s", html)
	}
	rest := html[start+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		t.Fatalf("malformed nt-backdrop src attribute: %s", html)
	}
	return rest[:end]
}

func TestNeteasePickWithoutRendererDoesNotResolveBackground(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "天之弱", []string{"164"}, "天之弱", "", 184000, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	var backgroundCalls atomic.Int32
	instance := New(Options{
		HTTPClient: client, NeteaseAPIBase: "https://music.163.com", TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			backgroundCalls.Add(1)
			return BackgroundImage{URI: "data:image/png;base64,QUJD"}
		},
	}).(*plugin)
	sender := newNeteaseSender()
	cmdCtx := newNeteaseContext(sender, nil, newTestStore(), 10001, 20001, 30001, "#点歌 天之弱")
	if result, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
		t.Fatalf("pick = %v, %v", result, err)
	}
	if text := neteaseOutgoingText(sender.next(t)); !strings.Contains(text, "01. 天之弱") {
		t.Fatalf("text fallback = %q", text)
	}
	if backgroundCalls.Load() != 0 {
		t.Fatalf("background provider called %d times without a renderer", backgroundCalls.Load())
	}
}

func TestNeteaseBackgroundCardCacheIsolatesGroupVisibility(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "天之弱", []string{"164"}, "天之弱", "", 184000, 8))
	var searches atomic.Int32
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		searches.Add(1)
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	backgrounds := map[int64]string{
		20001: "data:image/png;base64,R1JPVVBB",
		20002: "data:image/png;base64,R1JPVVBC",
	}
	instance := New(Options{
		HTTPClient: client, NeteaseAPIBase: "https://music.163.com", TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			background, ok := backgrounds[request.GroupID]
			if !ok {
				t.Errorf("unexpected background group %d", request.GroupID)
			}
			return BackgroundImage{URI: background}
		},
	}).(*plugin)
	renderer := &recordingRenderer{image: testCardPNG(t)}
	sender := newNeteaseSender()
	store := newTestStore()
	for _, testCase := range []struct {
		group int64
		user  int64
		other int64
	}{
		{group: 20001, user: 30001, other: 20002},
		{group: 20002, user: 30002, other: 20001},
	} {
		cmdCtx := newNeteaseContext(sender, renderer, store, 10001, testCase.group, testCase.user, "#点歌 天之弱")
		if result, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
			t.Fatalf("group %d pick = %v, %v", testCase.group, result, err)
		}
		if outgoing := sender.next(t); !neteaseHasSegment(outgoing, "image") {
			t.Fatalf("group %d outbound = %#v", testCase.group, outgoing.Message)
		}
		html := renderer.html()
		if strings.Count(html, backgrounds[testCase.group]) != 1 || strings.Contains(html, backgrounds[testCase.other]) {
			t.Fatalf("group %d received another group's backdrop: %s", testCase.group, html)
		}
	}
	if searches.Load() != 1 || renderer.calls.Load() != 2 {
		t.Fatalf("search=%d render=%d, want shared search and isolated background cards", searches.Load(), renderer.calls.Load())
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	cardEntries := 0
	for key := range store.data {
		if strings.HasPrefix(key, "rconsole:netease:card:v6:10001:") {
			cardEntries++
		}
	}
	if cardEntries != 2 {
		t.Fatalf("persisted background cards = %d, want 2", cardEntries)
	}
}

func TestLiveGoRenderRendererForwardsNeteaseCardOptions(t *testing.T) {
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Options map[string]any `json:"options"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]any{
			"width": float64(760), "height": float64(neteaseCardHeight(8)),
			"device_scale_factor": float64(2), "wait_until": sdk.WaitDocumentStable,
			"wait_selector": "#ready", "omit_background": true,
			"timeout_ms": float64(12000),
		} {
			if got := payload.Options[key]; got != want {
				t.Errorf("forwarded option %s = %#v, want %#v", key, got, want)
			}
		}
		return neteaseHTTPResponse(request, http.StatusOK, "image/png", testCardPNG(t)), nil
	})}
	renderer := &liveGoRenderRenderer{base: "http://go-render.local", client: client}
	_, err := renderer.Render(context.Background(), sdk.RenderRequest{
		HTML: "<html></html>",
		Options: sdk.RenderOptions{
			Width: 760, Height: neteaseCardHeight(8), DeviceScaleFactor: 2,
			WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready", OmitBackground: true,
			Timeout: 12 * time.Second,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNeteaseSearchParsesCloudSearchAndCapsCandidates(t *testing.T) {
	var calls atomic.Int32
	songs := make([]map[string]any, 0, 9)
	songs = append(songs, neteaseSong(101, "晴天", []string{"周杰伦", "测试歌手"}, "叶惠美",
		"http://p1.music.126.net/album-cover.jpg", 270738, 8))
	for index := 2; index <= 9; index++ {
		songs = append(songs, neteaseSong(int64(100+index), fmt.Sprintf("候选 %d", index),
			[]string{"歌手"}, "专辑", "", 60000, 8))
	}
	payload := neteaseSongDocument(songs...)
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != neteaseSearchPath {
			t.Errorf("search path = %q", request.URL.Path)
		}
		if got := request.URL.Query().Get("s"); got != "晴天" {
			t.Errorf("search keyword = %q", got)
		}
		if got := request.URL.Query().Get("limit"); got != "8" {
			t.Errorf("search limit = %q", got)
		}
		if got := request.Header.Get("Referer"); got != neteaseReferer {
			t.Errorf("search Referer = %q", got)
		}
		if !strings.Contains(request.Header.Get("User-Agent"), "Mozilla/5.0") {
			t.Errorf("search User-Agent = %q", request.Header.Get("User-Agent"))
		}
		calls.Add(1)
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	tracks, err := instance.netease.search(context.Background(), "晴天")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || len(tracks) != neteaseMaxCandidates {
		t.Fatalf("tracks=%d calls=%d", len(tracks), calls.Load())
	}
	first := tracks[0]
	if first.SongID != 101 || first.Name != "晴天" || first.Artists != "周杰伦 / 测试歌手" ||
		first.Album != "叶惠美" || first.Duration != "04:30" || first.AuditionFee != 8 {
		t.Fatalf("first track = %+v", first)
	}
	if first.CoverURL != "https://p1.music.126.net/album-cover.jpg" {
		t.Fatalf("cover URL = %q", first.CoverURL)
	}
}

func TestNeteaseSearchDropsInvisibleArtistFillers(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "枯萎的花", []string{"\u3164"}, "枯萎的花", "", 60000, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	tracks, err := instance.netease.search(context.Background(), "枯萎的花")
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 1 || tracks[0].Artists != "" || tracks[0].Album != "枯萎的花" {
		t.Fatalf("cleaned track = %+v", tracks)
	}
	data := buildNeteaseCardData("枯萎的花", tracks)
	if len(data.Songs) != 1 || data.Songs[0].Subtitle != "枯萎的花" {
		t.Fatalf("card subtitle = %#v", data.Songs)
	}
}

func TestNeteaseSearchRejectsOversizedJSON(t *testing.T) {
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return neteaseHTTPResponse(request, http.StatusOK, "application/json",
			bytes.Repeat([]byte{'x'}, neteaseMaxJSONBytes+1)), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	if _, err := instance.netease.search(context.Background(), "晴天"); !errors.Is(err, errNeteaseSearchFailed) {
		t.Fatalf("oversized search error = %v", err)
	}
}

func TestNeteaseMediaHostValidation(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
		scheme  string
	}{
		{name: "main https", raw: "https://music.163.com/song/1", scheme: "https"},
		{name: "main http upgrades", raw: "http://music.163.com/song/1", scheme: "https"},
		{name: "cdn", raw: "https://m701.music.126.net/audio/1.mp3", scheme: "https"},
		{name: "cdn wildcard", raw: "https://edge.music.126.net/audio/1.mp3", scheme: "https"},
		{name: "userinfo rejected", raw: "https://music.163.com@evil.example/audio", wantErr: true},
		{name: "forged suffix rejected", raw: "https://music.163.com.evil.example/audio", wantErr: true},
		{name: "nonstandard port rejected", raw: "https://music.163.com:8443/audio", wantErr: true},
		{name: "http on https port rejected", raw: "http://music.163.com:443/audio", wantErr: true},
		{name: "other scheme rejected", raw: "ftp://music.163.com/audio", wantErr: true},
		{name: "plain evil rejected", raw: "https://evil.example/audio", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parsed, err := parseNeteaseMediaURL(test.raw)
			if test.wantErr {
				if !errors.Is(err, errNeteaseUnsafeMedia) {
					t.Fatalf("err = %v, want unsafe media", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Scheme != test.scheme || !neteaseMediaHostAllowed(parsed.Hostname()) {
				t.Fatalf("parsed = %s", parsed.String())
			}
		})
	}
}

func TestNeteasePickCachesSearchPerAccountAndStoresSelectionForFiveMinutes(t *testing.T) {
	var calls atomic.Int32
	payload := neteaseSongDocument(neteaseSong(101, "晴天", []string{"周杰伦"}, "叶惠美", "", 270738, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != neteaseSearchPath {
			return nil, errors.New("unexpected search path")
		}
		calls.Add(1)
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	sender := newNeteaseSender()
	store := newTestStore()
	first := newNeteaseContext(sender, nil, store, 10001, 20001, 30001, "#点歌 晴天")
	if result, err := instance.handleNeteasePick(context.Background(), first); err != nil || result != sdk.Stop {
		t.Fatalf("first pick = %v, %v", result, err)
	}
	if text := neteaseOutgoingText(sender.next(t)); !strings.Contains(text, "01. 晴天") {
		t.Fatalf("first fallback = %q", text)
	}
	second := newNeteaseContext(sender, nil, store, 10001, 20001, 30001, "#点歌 晴天")
	if _, err := instance.handleNeteasePick(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	sender.next(t)
	if calls.Load() != 1 {
		t.Fatalf("same-account search calls = %d, want cache hit", calls.Load())
	}
	otherAccount := newNeteaseContext(sender, nil, store, 10002, 20001, 30002, "#点歌 晴天")
	if _, err := instance.handleNeteasePick(context.Background(), otherAccount); err != nil {
		t.Fatal(err)
	}
	sender.next(t)
	if calls.Load() != 2 {
		t.Fatalf("other-account search calls = %d, want isolated cache", calls.Load())
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	for _, key := range []string{
		"rconsole:netease:picks:v1:10001:group:20001",
		"rconsole:netease:picks:v1:10002:group:20001",
	} {
		if ttl := store.ttls[key]; ttl != neteaseSelectionTTL {
			t.Fatalf("selection %s ttl = %s, want %s", key, ttl, neteaseSelectionTTL)
		}
		if _, ok := store.data[key]; !ok {
			t.Fatalf("selection %s was not stored", key)
		}
	}
	if _, ok := store.data[neteaseSearchCacheKey(10001, "晴天")]; !ok {
		t.Fatal("search cache was not stored")
	}
}

func TestNeteaseCacheKeysUseExpectedVersions(t *testing.T) {
	if got := neteaseSearchCacheKey(10001, "晴天"); !strings.HasPrefix(got, "rconsole:netease:search:v2:") {
		t.Fatalf("search cache key = %q, want v2 prefix", got)
	}
	if got := neteaseCardCacheKey(10001, "晴天"); !strings.HasPrefix(got, "rconsole:netease:card:v6:") {
		t.Fatalf("card cache key = %q, want v6 prefix", got)
	}
}

func TestNeteasePickDoesNotCacheSearchFailure(t *testing.T) {
	var attempts atomic.Int32
	payload := neteaseSongDocument(neteaseSong(101, "晴天", []string{"周杰伦"}, "叶惠美", "", 270738, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		attempt := attempts.Add(1)
		if attempt == 1 {
			return neteaseHTTPResponse(request, http.StatusBadGateway, "application/json", []byte(`{"code":502}`)), nil
		}
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	sender := newNeteaseSender()
	store := newTestStore()
	first := newNeteaseContext(sender, nil, store, 10001, 20001, 30001, "#点歌 晴天")
	if _, err := instance.handleNeteasePick(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if text := neteaseOutgoingText(sender.next(t)); !strings.Contains(text, "暂时不可用") {
		t.Fatalf("failure text = %q", text)
	}
	store.mu.Lock()
	for key := range store.data {
		if strings.HasPrefix(key, "rconsole:netease:search:v2:") {
			store.mu.Unlock()
			t.Fatalf("failed search was cached at %s", key)
		}
	}
	store.mu.Unlock()
	second := newNeteaseContext(sender, nil, store, 10001, 20001, 30001, "#点歌 晴天")
	if _, err := instance.handleNeteasePick(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if text := neteaseOutgoingText(sender.next(t)); !strings.Contains(text, "01. 晴天") {
		t.Fatalf("retry text = %q", text)
	}
	if attempts.Load() != 2 {
		t.Fatalf("search attempts = %d, want 2", attempts.Load())
	}
}

func neteaseSessionFixture(t *testing.T) (*plugin, *neteaseSender, *testStore, string) {
	t.Helper()
	tracks := map[string]map[string]any{
		"alpha": neteaseSong(101, "Alpha", []string{"歌手甲"}, "专辑甲", "", 61000, 8),
		"beta":  neteaseSong(102, "Beta", []string{"歌手乙"}, "专辑乙", "", 62000, 8),
	}
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch {
		case request.URL.Path == neteaseSearchPath:
			keyword := request.URL.Query().Get("s")
			song, ok := tracks[keyword]
			if !ok {
				return neteaseHTTPResponse(request, http.StatusOK, "application/json", neteaseSongDocument()), nil
			}
			return neteaseHTTPResponse(request, http.StatusOK, "application/json", neteaseSongDocument(song)), nil
		case request.URL.Path == neteaseOuterAudioPath:
			id := strings.TrimSuffix(request.URL.Query().Get("id"), ".mp3")
			return neteaseRedirectResponse(request, "https://m701.music.126.net/audio/"+id+".mp3"), nil
		case request.URL.Hostname() == "m701.music.126.net":
			body := []byte("ID3\x04\x00\x00\x00\x00\x00\x00" + request.URL.Path)
			return neteaseHTTPResponse(request, http.StatusOK, "audio/mpeg", body), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL.Redacted())
		}
	})}
	tempDir := t.TempDir()
	instance := newNeteaseTestPlugin(t, client, tempDir)
	return instance, newNeteaseSender(), newTestStore(), tempDir
}

func TestNeteaseListenIsolatesSessionsAndRemovesTempFiles(t *testing.T) {
	instance, sender, store, tempDir := neteaseSessionFixture(t)
	alpha := newNeteaseContext(sender, nil, store, 10001, 20001, 30001, "#点歌 alpha")
	beta := newNeteaseContext(sender, nil, store, 10001, 20002, 30002, "#点歌 beta")
	if _, err := instance.handleNeteasePick(context.Background(), alpha); err != nil {
		t.Fatal(err)
	}
	sender.next(t)
	if _, err := instance.handleNeteasePick(context.Background(), beta); err != nil {
		t.Fatal(err)
	}
	sender.next(t)

	alpha.Event.Message = []sdk.Segment{sdk.Text("#听1")}
	if result, err := instance.handleNeteaseListen(context.Background(), alpha); err != nil || result != sdk.Stop {
		t.Fatalf("alpha listen = %v, %v", result, err)
	}
	alphaOutgoing := sender.next(t)
	if text := neteaseOutgoingText(alphaOutgoing); !strings.Contains(text, "Alpha - 歌手甲 · 专辑甲") ||
		!neteaseHasSegment(alphaOutgoing, "record") {
		t.Fatalf("alpha outbound = %#v", alphaOutgoing.Message)
	}
	alphaPaths := sender.records()
	if len(alphaPaths) != 1 || !filepath.IsAbs(alphaPaths[0]) {
		t.Fatalf("alpha record paths = %#v", alphaPaths)
	}
	if _, err := os.Stat(alphaPaths[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("alpha temp file still exists: %v", err)
	}

	beta.Event.Message = []sdk.Segment{sdk.Text("#听1")}
	if result, err := instance.handleNeteaseListen(context.Background(), beta); err != nil || result != sdk.Stop {
		t.Fatalf("beta listen = %v, %v", result, err)
	}
	betaOutgoing := sender.next(t)
	if text := neteaseOutgoingText(betaOutgoing); !strings.Contains(text, "Beta - 歌手乙 · 专辑乙") ||
		!neteaseHasSegment(betaOutgoing, "record") {
		t.Fatalf("beta outbound = %#v", betaOutgoing.Message)
	}
	betaPaths := sender.records()
	if len(betaPaths) != 2 {
		t.Fatalf("beta record paths = %#v", betaPaths)
	}
	if _, err := os.Stat(betaPaths[1]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("beta temp file still exists: %v", err)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp dir still holds %d entries", len(entries))
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	for _, key := range []string{
		"rconsole:netease:picks:v1:10001:group:20001",
		"rconsole:netease:picks:v1:10001:group:20002",
	} {
		if _, ok := store.data[key]; !ok {
			t.Fatalf("selection %s missing", key)
		}
	}
}

func TestNeteaseListenOutOfRangeAndExpired(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "晴天", []string{"周杰伦"}, "叶惠美", "", 270738, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	sender := newNeteaseSender()
	store := newTestStore()
	cmdCtx := newNeteaseContext(sender, nil, store, 10001, 20001, 30001, "#点歌 晴天")
	if _, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil {
		t.Fatal(err)
	}
	sender.next(t)

	cmdCtx.Event.Message = []sdk.Segment{sdk.Text("#听2")}
	if _, err := instance.handleNeteaseListen(context.Background(), cmdCtx); err != nil {
		t.Fatal(err)
	}
	if text := neteaseOutgoingText(sender.next(t)); !strings.Contains(text, "序号超出范围") {
		t.Fatalf("out-of-range text = %q", text)
	}
	if err := store.Delete(context.Background(), "rconsole:netease:picks:v1:10001:group:20001"); err != nil {
		t.Fatal(err)
	}
	cmdCtx.Event.Message = []sdk.Segment{sdk.Text("#听1")}
	if _, err := instance.handleNeteaseListen(context.Background(), cmdCtx); err != nil {
		t.Fatal(err)
	}
	if text := neteaseOutgoingText(sender.next(t)); !strings.Contains(text, "过期") {
		t.Fatalf("expired text = %q", text)
	}
	if len(sender.records()) != 0 {
		t.Fatalf("out-of-range/expired path emitted audio: %#v", sender.records())
	}
}

func TestNeteasePlaySkipsVIPAndPlaysFirstAvailable(t *testing.T) {
	payload := neteaseSongDocument(
		neteaseSong(102, "VIP", []string{"VIP 歌手"}, "VIP 专辑", "", 60000, 1),
		neteaseSong(101, "Free", []string{"免费歌手"}, "免费专辑", "", 61000, 8),
	)
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch {
		case request.URL.Path == neteaseSearchPath:
			return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
		case request.URL.Path == neteaseOuterAudioPath:
			id := strings.TrimSuffix(request.URL.Query().Get("id"), ".mp3")
			if id == "102" {
				return neteaseRedirectResponse(request, "https://music.163.com/404"), nil
			}
			return neteaseRedirectResponse(request, "https://m701.music.126.net/audio/"+id+".mp3"), nil
		case request.URL.Hostname() == "m701.music.126.net":
			return neteaseHTTPResponse(request, http.StatusOK, "audio/mpeg", []byte("ID3-audio")), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL.Redacted())
		}
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	sender := newNeteaseSender()
	cmdCtx := newNeteaseContext(sender, nil, newTestStore(), 10001, 20001, 30001, "#播放 晴天")
	if result, err := instance.handleNeteasePlay(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
		t.Fatalf("play = %v, %v", result, err)
	}
	outgoing := sender.next(t)
	if text := neteaseOutgoingText(outgoing); !strings.Contains(text, "Free - 免费歌手 · 免费专辑") ||
		!neteaseHasSegment(outgoing, "record") {
		t.Fatalf("play outbound = %#v", outgoing.Message)
	}
	paths := sender.records()
	if len(paths) != 1 {
		t.Fatalf("record paths = %#v", paths)
	}
	if _, err := os.Stat(paths[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp file still exists: %v", err)
	}
}

func TestNeteasePlayReportsVIPAndForeignMediaHost(t *testing.T) {
	tests := []struct {
		name     string
		songID   int64
		location string
		want     string
	}{
		{name: "vip", songID: 102, location: "https://music.163.com/404", want: "VIP"},
		{name: "foreign host", songID: 103, location: "https://evil.example/audio.mp3", want: "域名校验"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload := neteaseSongDocument(neteaseSong(test.songID, "不可试听", []string{"歌手"}, "专辑", "", 60000, 1))
			sender := newNeteaseSender()
			client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch {
				case request.URL.Path == neteaseSearchPath:
					return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
				case request.URL.Path == neteaseOuterAudioPath:
					return neteaseRedirectResponse(request, test.location), nil
				default:
					t.Fatalf("foreign audio host was requested: %s", request.URL.Redacted())
					return nil, errors.New("unexpected request")
				}
			})}
			tempDir := t.TempDir()
			instance := newNeteaseTestPlugin(t, client, tempDir)
			cmdCtx := newNeteaseContext(sender, nil, newTestStore(), 10001, 20001, 30001, "#播放 不可试听")
			if _, err := instance.handleNeteasePlay(context.Background(), cmdCtx); err != nil {
				t.Fatal(err)
			}
			if text := neteaseOutgoingText(sender.next(t)); !strings.Contains(text, test.want) {
				t.Fatalf("friendly text = %q, want %q", text, test.want)
			}
			if len(sender.records()) != 0 {
				t.Fatalf("unavailable stream emitted audio: %#v", sender.records())
			}
			entries, err := os.ReadDir(tempDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("unavailable stream left %d temp entries", len(entries))
			}
		})
	}
}

type neteaseGeneratedAudio struct {
	remaining int64
}

func (reader *neteaseGeneratedAudio) Read(buffer []byte) (int, error) {
	if reader.remaining <= 0 {
		return 0, io.EOF
	}
	length := int64(len(buffer))
	if length > reader.remaining {
		length = reader.remaining
	}
	for index := int64(0); index < length; index++ {
		buffer[index] = 'A'
	}
	reader.remaining -= length
	return int(length), nil
}

func TestNeteaseAudioDownloadEnforcesThirtyMiBLimitAndCleansTempFile(t *testing.T) {
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		header := make(http.Header)
		header.Set("Content-Type", "audio/mpeg")
		return &http.Response{
			StatusCode: http.StatusOK, Status: "200 OK", Header: header,
			Body:          io.NopCloser(&neteaseGeneratedAudio{remaining: neteaseMaxAudioBytes + 1}),
			ContentLength: -1, Request: request,
		}, nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	tempDir := t.TempDir()
	if _, err := instance.netease.downloadAudio(context.Background(),
		"https://m701.music.126.net/oversize.mp3", tempDir); !errors.Is(err, errNeteaseAudioTooLarge) {
		t.Fatalf("oversize download error = %v", err)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("oversize download left %d temp entries", len(entries))
	}
}

func TestNeteasePickFallsBackToTextWhenRendererFails(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "晴天", []string{"周杰伦"}, "叶惠美", "", 270738, 8))
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	sender := newNeteaseSender()
	cmdCtx := newNeteaseContext(sender, neteaseFailingRenderer{}, newTestStore(), 10001, 20001, 30001, "#点歌 晴天")
	if _, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.next(t)
	if neteaseHasSegment(outgoing, "image") {
		t.Fatalf("fallback unexpectedly carried an image: %#v", outgoing.Message)
	}
	text := neteaseOutgoingText(outgoing)
	if !strings.Contains(text, "01. 晴天 - 周杰伦 · 叶惠美") || !strings.Contains(text, "发送 #听1 ~ #听1") {
		t.Fatalf("fallback text = %q", text)
	}
}

func TestNeteasePickSendsCardWithoutDuplicateTextHintAndCachesCard(t *testing.T) {
	payload := neteaseSongDocument(neteaseSong(101, "晴天", []string{"周杰伦"}, "叶惠美", "", 270738, 8))
	var searches atomic.Int32
	client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		searches.Add(1)
		return neteaseHTTPResponse(request, http.StatusOK, "application/json", payload), nil
	})}
	instance := newNeteaseTestPlugin(t, client, t.TempDir())
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	sender := newNeteaseSender()
	store := newTestStore()
	cmdCtx := newNeteaseContext(sender, renderer, store, 10001, 20001, 30001, "#点歌 晴天")
	if _, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil {
		t.Fatal(err)
	}
	if first := sender.next(t); !neteaseHasSegment(first, "image") {
		t.Fatalf("first outbound = %#v", first.Message)
	}
	sender.assertNoMessage(t)
	cmdCtx.Event.Message = []sdk.Segment{sdk.Text("#点歌 晴天")}
	if _, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil {
		t.Fatal(err)
	}
	if first := sender.next(t); !neteaseHasSegment(first, "image") {
		t.Fatalf("cached card outbound = %#v", first.Message)
	}
	sender.assertNoMessage(t)
	if searches.Load() != 1 || renderer.calls.Load() != 1 {
		t.Fatalf("search=%d render=%d, want cached search and card", searches.Load(), renderer.calls.Load())
	}
}

type neteaseFailingRenderer struct{}

func (neteaseFailingRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, sdk.ErrRenderUnavailable
}

func (neteaseFailingRenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	return sdk.RenderOutcome{Err: sdk.ErrRenderUnavailable}
}

func TestNeteaseHelpListsCommands(t *testing.T) {
	for _, command := range []string{"#点歌", "#听N", "#播放"} {
		if !strings.Contains(helpText, command) {
			t.Fatalf("help text does not mention %s", command)
		}
	}
}

func TestNeteaseLivePublicSearch(t *testing.T) {
	if os.Getenv("OTONASHI_NETEASE_LIVE") != "1" {
		t.Skip("set OTONASHI_NETEASE_LIVE=1 to exercise the public NetEase endpoints")
	}
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	tracks, err := instance.netease.search(ctx, "晴天")
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) == 0 {
		t.Fatal("live search returned no tracks")
	}
	chosen := tracks[0]
	for _, track := range tracks {
		if track.AuditionFee == 8 && track.CoverURL != "" {
			chosen = track
			break
		}
	}
	audio, err := instance.netease.audioURL(ctx, chosen.SongID)
	if err != nil {
		t.Fatalf("live audio URL for %q: %v", chosen.Name, err)
	}
	parsedAudio, err := url.Parse(audio)
	if err != nil || parsedAudio.Host == "" {
		t.Fatalf("live audio URL is malformed: %v", err)
	}
	coverURI := ""
	if chosen.CoverURL != "" {
		coverURI, err = pluginkit.CoverDataURI(ctx, instance.netease.cloneWithMediaRedirects(), chosen.CoverURL, 96)
		if err != nil {
			t.Fatalf("live cover for %q: %v", chosen.Name, err)
		}
		if !strings.HasPrefix(coverURI, "data:image/jpeg;base64,") {
			t.Fatal("live cover URI is not a jpeg data URI")
		}
	}
	path, err := instance.netease.downloadAudio(ctx, audio, t.TempDir())
	if err != nil {
		t.Fatalf("live audio download for %q: %v", chosen.Name, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("live audio temp file still exists: %v", err)
	}
	t.Logf("live netease: tracks=%d chosen=%q audio_host=%s audio_bytes=%d cover_uri_bytes=%d",
		len(tracks), chosen.Name, parsedAudio.Hostname(), info.Size(), len(coverURI))
}

func TestNeteaseLiveCardRender(t *testing.T) {
	if os.Getenv("OTONASHI_NETEASE_LIVE") != "1" {
		t.Skip("set OTONASHI_NETEASE_LIVE=1 to render a card with a real NetEase cover")
	}
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	renderer := newLiveGoRenderRenderer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	tracks, err := instance.netease.search(ctx, "晴天")
	if err != nil {
		t.Fatal(err)
	}
	data := buildNeteaseCardData("周杰伦 晴天", tracks)
	for _, track := range tracks {
		if track.CoverURL == "" {
			continue
		}
		uri, coverErr := pluginkit.CoverDataURI(ctx, instance.netease.cloneWithMediaRedirects(), track.CoverURL, 96)
		if coverErr != nil {
			continue
		}
		data.Cover = template.URL(uri)
		break
	}
	if data.Cover == "" {
		t.Fatal("live tracks produced no usable cover")
	}
	card, err := instance.neteaseCardRenderer(renderer, neteaseCardHeight(len(data.Songs)))
	if err != nil {
		t.Fatal(err)
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if warm := card.Render(ctx, data, "fallback"); !warm.Image {
			t.Fatalf("warm live card returned text: %#v", warm)
		}
	}
	start := time.Now()
	result := card.Render(ctx, data, "fallback")
	elapsed := time.Since(start)
	if !result.Image {
		t.Fatalf("live card returned text: %#v", result)
	}
	bytesOut, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		t.Fatal(err)
	}
	if len(bytesOut) >= 256<<10 || elapsed >= 200*time.Millisecond {
		t.Fatalf("live card: %d bytes, %s", len(bytesOut), elapsed)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(bytesOut))
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(os.TempDir(), "otonashi-card-render-check")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	extension := "png"
	if format == "jpeg" {
		extension = "jpg"
	}
	path := filepath.Join(directory, "netease-live-card."+extension)
	if err := os.WriteFile(path, bytesOut, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("live netease card: %dx%d, format=%s, outbound=%d bytes (%.1f KiB), render=%s, file=%s",
		config.Width, config.Height, format, len(bytesOut), float64(len(bytesOut))/1024, elapsed, path)
}

func TestNeteaseCardLiveRender(t *testing.T) {
	if raceInstrumented {
		t.Log("timing assertion is skipped in the -race build; functional render assertions still run")
	}
	renderer := newLiveGoRenderRenderer(t)
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	tracks := make([]neteaseTrack, 0, neteaseMaxCandidates)
	names := []string{
		"晴天", "夜曲", "稻香", "七里香", "告白气球", "一路向北", "简单爱", "屋顶",
	}
	for index, name := range names {
		tracks = append(tracks, neteaseTrack{
			SongID: int64(1000 + index), Name: name, Artists: "周杰伦",
			Album: "叶惠美", DurationMS: int64(240000 + index*1000),
			Duration: neteaseDurationLabel(int64(240000 + index*1000)),
		})
	}
	data := buildNeteaseCardData("周杰伦 晴天", tracks)
	uri, err := pluginkit.ImageDataURI(testCardPNG(t), 96)
	if err != nil {
		t.Fatal(err)
	}
	data.Cover = template.URL(uri)
	height := neteaseCardHeight(len(data.Songs))
	card, err := instance.neteaseCardRenderer(renderer, height)
	if err != nil {
		t.Fatal(err)
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if warm := card.Render(context.Background(), data, "fallback"); !warm.Image {
			t.Fatalf("warm render returned text: %#v", warm)
		}
	}
	start := time.Now()
	result := card.Render(context.Background(), data, "fallback")
	elapsed := time.Since(start)
	if !result.Image {
		t.Fatalf("live render returned text: %#v", result)
	}
	bytesOut, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		t.Fatal(err)
	}
	if len(bytesOut) >= 256<<10 {
		t.Fatalf("outbound card = %d bytes, want < 256 KiB", len(bytesOut))
	}
	// DPR2 与全幅虚化背景替代了旧 DPR1 的轻量版式；保留 2 秒失控预算，
	// 不再把旧 200ms 耗时当成新版式的功能验收条件。
	if !raceInstrumented && elapsed >= 2*time.Second {
		t.Fatalf("live render = %s, want < 2s", elapsed)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(bytesOut))
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != 1520 || config.Height != height*2 {
		t.Fatalf("card dimensions = %dx%d, want 1520x%d at DPR2", config.Width, config.Height, height*2)
	}
	directory := filepath.Join(os.TempDir(), "otonashi-card-render-check")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	extension := "png"
	if format == "jpeg" {
		extension = "jpg"
	}
	path := filepath.Join(directory, "netease-card."+extension)
	if err := os.WriteFile(path, bytesOut, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("netease card: %dx%d, format=%s, outbound=%d bytes (%.1f KiB), render=%s, file=%s",
		config.Width, config.Height, format, len(bytesOut), float64(len(bytesOut))/1024, elapsed, path)
}
