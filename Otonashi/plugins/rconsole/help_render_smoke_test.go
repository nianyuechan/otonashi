package rconsole

// help_render_smoke_test.go exports real #R帮助 and NetEase card requests for
// the evidence harness. NetEase fixtures cover album art, the deep-space
// fallback and an injected illustration, all without public-network access.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type rconsoleSmokeCase struct {
	Name    string               `json:"name"`
	Request renderclient.Request `json:"request"`
}

// smokeRenderer records the last render request for export.
type smokeRenderer struct {
	request sdk.RenderRequest
	calls   int
}

func (r *smokeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.request = request
	r.calls++
	return sdk.RenderImage{Data: []byte{0x89, 'P', 'N', 'G'}, Width: 4, Height: 4}, nil
}

func (r *smokeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, err := r.Render(context.Background(), request)
	return sdk.RenderOutcome{Image: &image, Err: err}
}

func TestCaptureRConsoleHelpRenderRequests(t *testing.T) {
	output := os.Getenv("RCONSOLE_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set RCONSOLE_RENDER_SMOKE_REQUESTS to export real rconsole help render requests")
	}
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	background := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testCardPNG(t))
	cases := make([]rconsoleSmokeCase, 0, 2)
	for _, testCase := range []struct {
		name       string
		background string
	}{
		{"rconsole-help", background},
		{"rconsole-help-gradient", ""},
	} {
		instance := New(Options{
			HTTPClient: server.Client(), APIBase: server.URL, TempDir: t.TempDir(),
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
			BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
				if testCase.background == "" {
					return BackgroundImage{}
				}
				return BackgroundImage{URI: testCase.background, Original: []byte("original"), OriginalMIME: "image/png"}
			},
		})
		plugin, ok := instance.(*plugin)
		if !ok {
			t.Fatalf("New returned %T", instance)
		}
		renderer := &smokeRenderer{}
		eventContext := testContext(newCaptureSender(), &captureRenderer{}, nil)
		eventContext.Render = renderer
		eventContext.Event.Message = []sdk.Segment{sdk.Text("#R帮助")}
		if result, err := plugin.handleHelp(context.Background(), eventContext); err != nil || result != sdk.Stop {
			t.Fatalf("%s handleHelp = %v, %v", testCase.name, result, err)
		}
		request := renderer.request
		if strings.TrimSpace(request.HTML) == "" {
			t.Fatalf("%s produced empty HTML", testCase.name)
		}
		if request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s wait selector %q has no matching ready node", testCase.name, request.Options.WaitSelector)
		}
		if !request.Options.OmitBackground {
			t.Fatalf("%s render options lost OmitBackground", testCase.name)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
			strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "url(../") ||
			strings.Contains(request.HTML, "url(/") {
			t.Fatalf("%s HTML contains a public-network resource", testCase.name)
		}
		want := `url("` + background + `")`
		if testCase.background == "" {
			want = "linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),none,linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)"
		}
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("%s backdrop = %q missing", testCase.name, want)
		}
		cases = append(cases, rconsoleSmokeCase{
			Name: testCase.name,
			Request: renderclient.Request{
				HTML: request.HTML,
				Options: renderclient.RenderOptions{
					Width:             request.Options.Width,
					Height:            request.Options.Height,
					DeviceScaleFactor: request.Options.DeviceScaleFactor,
					TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
					WaitUntil:         request.Options.WaitUntil,
					WaitSelector:      request.Options.WaitSelector,
					OmitBackground:    request.Options.OmitBackground,
				},
			},
		})
	}
	writeRconsoleSmokeCases(t, output, cases)
}

func TestCaptureNeteaseRenderRequests(t *testing.T) {
	output := os.Getenv("RCONSOLE_NETEASE_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set RCONSOLE_NETEASE_RENDER_SMOKE_REQUESTS to export real NetEase render requests")
	}
	illustration, err := os.ReadFile(filepath.Join("..", "logier", "assets", "sign-illustration.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	background := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(illustration)
	cases := make([]rconsoleSmokeCase, 0, 3)
	for _, testCase := range []struct {
		name       string
		cover      bool
		background string
	}{
		{name: "rconsole-netease-cover", cover: true},
		{name: "rconsole-netease-gradient"},
		{name: "rconsole-netease-illustration", background: background},
	} {
		tracks := neteaseCardFixtureTracks()
		songs := make([]map[string]any, 0, len(tracks))
		for index, track := range tracks {
			coverURL := ""
			if testCase.cover && index == 0 {
				coverURL = "https://p1.music.126.net/album-cover.jpg"
			}
			songs = append(songs, neteaseSong(track.SongID, track.Name, []string{track.Artists},
				track.Album, coverURL, track.DurationMS, 8))
		}
		document := neteaseSongDocument(songs...)
		client := &http.Client{Transport: neteaseRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			switch {
			case request.URL.Path == neteaseSearchPath:
				return neteaseHTTPResponse(request, http.StatusOK, "application/json", document), nil
			case testCase.cover && request.URL.Hostname() == "p1.music.126.net":
				return neteaseHTTPResponse(request, http.StatusOK, "image/png", testCardPNG(t)), nil
			default:
				return nil, fmt.Errorf("unexpected NetEase fixture request %s", request.URL.Redacted())
			}
		})}
		var backgroundFor func(context.Context, BackgroundImageRequest) BackgroundImage
		if testCase.background != "" {
			backgroundFor = func(context.Context, BackgroundImageRequest) BackgroundImage {
				return BackgroundImage{URI: testCase.background}
			}
		}
		instance := New(Options{
			HTTPClient: client, NeteaseAPIBase: "https://music.163.com", TempDir: t.TempDir(),
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
			BackgroundImageWithOrigin: backgroundFor,
		}).(*plugin)
		renderer := &smokeRenderer{}
		sender := newNeteaseSender()
		cmdCtx := newNeteaseContext(sender, renderer, newTestStore(), 10001, 20001, 30001, "#点歌 天之弱")
		if result, err := instance.handleNeteasePick(context.Background(), cmdCtx); err != nil || result != sdk.Stop {
			t.Fatalf("%s handleNeteasePick = %v, %v", testCase.name, result, err)
		}
		if outgoing := sender.next(t); !neteaseHasSegment(outgoing, "image") {
			t.Fatalf("%s outbound = %#v", testCase.name, outgoing.Message)
		}
		request := renderer.request
		if strings.TrimSpace(request.HTML) == "" || !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s produced empty HTML or no #ready root", testCase.name)
		}
		options := request.Options
		if options.Width != 760 || options.DeviceScaleFactor != 2 ||
			options.WaitUntil != sdk.WaitDocumentStable || options.WaitSelector != "#ready" || !options.OmitBackground {
			t.Fatalf("%s render options = %+v", testCase.name, options)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
			strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "url(../") ||
			strings.Contains(request.HTML, "url(/") {
			t.Fatalf("%s HTML contains a public-network resource", testCase.name)
		}
		hasBackdrop := strings.Contains(request.HTML, `class="backdrop"`)
		if testCase.cover && !hasBackdrop {
			t.Fatalf("%s did not render the album cover backdrop", testCase.name)
		}
		if testCase.background == "" && !testCase.cover && hasBackdrop {
			t.Fatalf("%s unexpectedly rendered an empty backdrop", testCase.name)
		}
		backgroundOccurrences := strings.Count(stdhtml.UnescapeString(request.HTML), testCase.background)
		if testCase.background != "" && (!hasBackdrop || backgroundOccurrences != 1) {
			t.Fatalf("%s did not render the illustration as backdrop only: backdrop=%v occurrences=%d",
				testCase.name, hasBackdrop, backgroundOccurrences)
		}
		if strings.Contains(request.HTML, "by Rukawa") || !strings.Contains(request.HTML, "OTONASHI · 音无") {
			t.Fatalf("%s footer does not match the NetEase brand contract", testCase.name)
		}
		cases = append(cases, rconsoleSmokeCase{
			Name: testCase.name,
			Request: renderclient.Request{
				HTML: request.HTML,
				Options: renderclient.RenderOptions{
					Width:             request.Options.Width,
					Height:            request.Options.Height,
					DeviceScaleFactor: request.Options.DeviceScaleFactor,
					TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
					WaitUntil:         request.Options.WaitUntil,
					WaitSelector:      request.Options.WaitSelector,
					OmitBackground:    request.Options.OmitBackground,
				},
			},
		})
	}
	writeRconsoleSmokeCases(t, output, cases)
}

func writeRconsoleSmokeCases(t *testing.T, output string, cases []rconsoleSmokeCase) {
	t.Helper()
	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d real rconsole render requests at %s", len(cases), output)
}
