package logier_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type artworkConfigView map[string]json.RawMessage

func (artworkConfigView) Revision() uint64 { return 1 }
func (v artworkConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v[key]
	return append(json.RawMessage(nil), raw...), ok
}

func newArtworkConfigView(t *testing.T, fields map[string]any) sdk.ConfigView {
	t.Helper()
	view := artworkConfigView{}
	for key, value := range fields {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		view[key] = raw
	}
	return view
}

type artworkHTTPTrace struct {
	Asset   string `json:"asset"`
	StartNS int64  `json:"start_unix_ns"`
	EndNS   int64  `json:"end_unix_ns"`
}

type artworkMeasurementRow struct {
	Sample              int                `json:"sample"`
	Scenario            string             `json:"scenario"`
	Repeat              bool               `json:"repeat"`
	StartNS             int64              `json:"start_unix_ns"`
	EndNS               int64              `json:"end_unix_ns"`
	TotalMS             float64            `json:"total_ms"`
	HTMLSHA256          string             `json:"html_sha256"`
	HTMLBytes           int                `json:"html_bytes"`
	RenderCalls         int                `json:"render_calls"`
	ReplyCount          int                `json:"reply_count"`
	Requests            []artworkHTTPTrace `json:"timed_http_requests"`
	PreparationRequests []artworkHTTPTrace `json:"preparation_http_requests"`
	Request             *sdk.RenderRequest `json:"render_request,omitempty"`
}

// TestMeasureSignArtwork deliberately uses a fake renderer and sender: it
// measures card preparation plus the real SQLite/handler path, not browser or
// QQ latency. Every HTTP source is a controlled loopback server.
func TestMeasureSignArtwork(t *testing.T) {
	out := os.Getenv("OTONASHI_SIGN_ARTWORK_OUT")
	if out == "" {
		t.Skip("set OTONASHI_SIGN_ARTWORK_OUT to run the controlled artwork measurement")
	}
	n := 10
	if raw := os.Getenv("OTONASHI_SIGN_ARTWORK_SAMPLES"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			t.Fatal("OTONASHI_SIGN_ARTWORK_SAMPLES must be in [1,100]")
		}
		n = parsed
	}
	fixedNow := time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local)
	artwork := logier.Illustration{Data: signStylePNG(t, 20, 10), MIME: "image/png", Width: 20, Height: 10}
	portrait := logier.Illustration{Data: signStylePNG(t, 8, 8), MIME: "image/png", Width: 8, Height: 8}
	type scenario struct {
		name                                   string
		warmIllustration, warmAvatar, disabled bool
	}
	scenarios := []scenario{
		{name: "default_avatar_disabled", disabled: true},
		{name: "both_cold"},
		{name: "avatar_cold", warmIllustration: true},
		{name: "illustration_cold", warmAvatar: true},
		{name: "both_warm", warmIllustration: true, warmAvatar: true},
	}
	var rows []artworkMeasurementRow
	for _, sc := range scenarios {
		for _, repeat := range []bool{false, true} {
			for sample := 0; sample < n; sample++ {
				func() {
					var traceMu sync.Mutex
					var traces []artworkHTTPTrace
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						entry := artworkHTTPTrace{Asset: "illustration", StartNS: time.Now().UnixNano()}
						image, delay := artwork, 80*time.Millisecond
						if r.URL.Path == "/avatar/20.png" {
							entry.Asset, image, delay = "avatar", portrait, 120*time.Millisecond
						} else if r.URL.Path != "/illustration.png" {
							http.NotFound(w, r)
							return
						}
						timer := time.NewTimer(delay)
						defer timer.Stop()
						select {
						case <-timer.C:
							w.Header().Set("Content-Type", "image/png")
							_, _ = w.Write(image.Data)
						case <-r.Context().Done():
						}
						entry.EndNS = time.Now().UnixNano()
						traceMu.Lock()
						traces = append(traces, entry)
						traceMu.Unlock()
					}))
					defer server.Close()
					view := newArtworkConfigView(t, map[string]any{
						"remote_enabled": !sc.disabled, "avatar_enabled": !sc.disabled,
						"allow_private_hosts": true, "sources": []string{server.URL + "/illustration.png"},
						"avatar_source": server.URL + "/avatar/{user_id}.png",
					})
					provider := logier.NewIllustrationProvider(logier.IllustrationOptions{
						ConfigFor: func(int64, int64) sdk.ConfigView { return view }, Default: artwork,
						Now: func() time.Time { return fixedNow }, RandIntn: fixedGain(0),
					})
					defer provider.(interface{ Close() error }).Close()
					avatarProvider := provider.(logier.AvatarProvider)
					backend, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "sign-artwork.db"))
					if err != nil {
						t.Fatal(err)
					}
					defer backend.Close()
					newManager := func(illustration logier.IllustrationProvider, avatar logier.AvatarProvider, renderer *fakePluginRenderer, sender *captureSender) *pluginmanager.Manager {
						manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Stores: backend, Render: renderer})
						if err := manager.Register(logier.NewSign(logier.SignOptions{
							Now: func() time.Time { return fixedNow }, RandIntn: fixedGain(3),
							Quote: fixedQuote{text: "固定寄语"}, Illustration: illustration, Avatar: avatar,
						})); err != nil {
							t.Fatal(err)
						}
						if err := manager.Start(context.Background()); err != nil {
							t.Fatal(err)
						}
						return manager
					}
					if repeat {
						// Prepare the first sign with fixed providers; its state and all
						// setup are outside timing, without warming the measured cache.
						prepared := newManager(artworkIllustrationFunc(func(context.Context, logier.IllustrationRequest) (logier.Illustration, error) { return artwork, nil }), fixedAvatar{image: portrait}, &fakePluginRenderer{image: []byte{1}}, &captureSender{})
						if err := prepared.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
							t.Fatal(err)
						}
						if err := prepared.Stop(context.Background()); err != nil {
							t.Fatal(err)
						}
					}
					if sc.warmIllustration {
						if _, err := provider.Illustration(context.Background(), logier.IllustrationRequest{Kind: "sign", AccountID: 10, GroupID: 100}); err != nil {
							t.Fatal(err)
						}
					}
					if sc.warmAvatar {
						if _, err := avatarProvider.Avatar(context.Background(), logier.AvatarRequest{AccountID: 10, GroupID: 100, UserID: 20}); err != nil {
							t.Fatal(err)
						}
					}
					traceMu.Lock()
					preparation := append([]artworkHTTPTrace{}, traces...)
					traces = nil
					traceMu.Unlock()
					renderer, sender := &fakePluginRenderer{image: []byte{1}}, &captureSender{}
					manager := newManager(provider, avatarProvider, renderer, sender)
					started := time.Now()
					err = manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到"))
					ended := time.Now()
					if err != nil {
						t.Fatal(err)
					}
					if err := manager.Stop(context.Background()); err != nil {
						t.Fatal(err)
					}
					html := renderer.last().HTML
					if renderer.count() != 1 || len(sender.snapshot()) != 1 {
						t.Fatal("measurement must render and reply exactly once")
					}
					if got := signHighlights(html); len(got) != 2 || got[0] != "4" {
						t.Fatalf("favor must remain 4: %v", got)
					}
					wantLine := "好感度+4"
					if repeat {
						wantLine = "今日已签到，今日已获得 +4 好感"
					}
					if got := signDivText(html, "sign-line"); got != wantLine {
						t.Fatalf("sign line = %q, want %q", got, wantLine)
					}
					traceMu.Lock()
					timed := append([]artworkHTTPTrace{}, traces...)
					traceMu.Unlock()
					wantCalls := 0
					if !sc.disabled {
						if !sc.warmIllustration {
							wantCalls++
						}
						if !sc.warmAvatar {
							wantCalls++
						}
					}
					if len(timed) != wantCalls {
						t.Fatalf("%s measured HTTP requests = %d, want %d", sc.name, len(timed), wantCalls)
					}
					sum := sha256.Sum256([]byte(html))
					row := artworkMeasurementRow{Sample: sample, Scenario: sc.name, Repeat: repeat, StartNS: started.UnixNano(), EndNS: ended.UnixNano(), TotalMS: float64(ended.Sub(started)) / float64(time.Millisecond), HTMLSHA256: hex.EncodeToString(sum[:]), HTMLBytes: len(html), RenderCalls: renderer.count(), ReplyCount: len(sender.snapshot()), Requests: timed, PreparationRequests: preparation}
					if sample == 0 {
						request := renderer.last()
						row.Request = &request
					}
					rows = append(rows, row)
				}()
			}
		}
	}
	report := struct {
		Label       string                  `json:"label"`
		Head        string                  `json:"head"`
		GoVersion   string                  `json:"go_version"`
		Samples     int                     `json:"samples_per_scenario"`
		Concurrency int                     `json:"concurrency"`
		Scope       string                  `json:"scope"`
		Notes       []string                `json:"notes"`
		Rows        []artworkMeasurementRow `json:"rows"`
	}{Label: os.Getenv("OTONASHI_SIGN_ARTWORK_LABEL"), Head: os.Getenv("OTONASHI_SIGN_ARTWORK_HEAD"), GoVersion: runtime.Version(), Samples: n, Concurrency: 1, Scope: "Real plugin manager and temporary SQLite; controlled local HTTP; fake renderer and sender; no browser or QQ latency.", Notes: []string{"Preparation, cache warmup, manager construction and first-sign state preparation are outside the timer.", "Illustration endpoint delay: 80 ms; avatar endpoint delay: 120 ms; both return fixed validated PNG bytes.", "Default scenario has a non-nil shared provider but remote/avatar disabled, as normal assembly does."}, Rows: rows}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	t.Log(fmt.Sprintf("wrote %d samples to %s", len(rows), out))
}

type artworkIllustrationFunc func(context.Context, logier.IllustrationRequest) (logier.Illustration, error)

func (f artworkIllustrationFunc) Illustration(ctx context.Context, request logier.IllustrationRequest) (logier.Illustration, error) {
	return f(ctx, request)
}
