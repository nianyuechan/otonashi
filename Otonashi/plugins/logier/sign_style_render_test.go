package logier_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// staticSignIllustration pins one validated-looking picture so the captured
// request shows the exact box a configured 760 px wide source produces. The
// bytes are only used for geometry, never decoded by a test assertion.
type staticSignIllustration struct {
	image  []byte
	width  int
	height int
}

func (s staticSignIllustration) Illustration(context.Context, logier.IllustrationRequest) (logier.Illustration, error) {
	return logier.Illustration{Data: s.image, MIME: "image/png", Width: s.width, Height: s.height, Source: "local"}, nil
}

func signStylePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	fill := color.RGBA{R: 230, G: 140, B: 60, A: 255}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			canvas.SetRGBA(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// TestCaptureSignStyleRenderRequests exports the four sign-card states used for
// the 2026-11-17 original-style visual review. It is opt-in so the normal suite
// never depends on a browser; feed the JSON to the real go-render service.
func TestCaptureSignStyleRenderRequests(t *testing.T) {
	output := os.Getenv("SIGN_STYLE_RENDER_REQUESTS")
	if output == "" {
		t.Skip("set SIGN_STYLE_RENDER_REQUESTS to export sign style render requests")
	}
	fixedNow := func() time.Time { return time.Date(2026, 11, 17, 10, 0, 0, 0, time.Local) }
	cases := make([]logierRenderSmokeCase, 0, 13)
	appendCase := func(name string, request sdk.RenderRequest) {
		t.Helper()
		if strings.TrimSpace(request.HTML) == "" {
			t.Fatalf("%s produced empty HTML", name)
		}
		if request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s wait selector %q has no matching ready node", name, request.Options.WaitSelector)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
			t.Fatalf("%s HTML contains a public-network resource", name)
		}
		cases = append(cases, logierRenderSmokeCase{
			Name: name,
			Request: renderclient.Request{
				HTML: request.HTML,
				Options: renderclient.RenderOptions{
					Width:             request.Options.Width,
					Height:            request.Options.Height,
					DeviceScaleFactor: request.Options.DeviceScaleFactor,
					TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
					WaitUntil:         request.Options.WaitUntil,
					WaitSelector:      request.Options.WaitSelector,
				},
			},
		})
	}

	// Normal group check-in: one member, favor 4, rank 1.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-normal", renderer.last())
	}

	// Repeat on the same day: same favor/rank, explicit repeat line.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
		}, nil, renderer, true)
		for range 2 {
			if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
				t.Fatal(err)
			}
		}
		appendCase("sign-repeat", renderer.last())
	}

	// Private check-in: no group rank in the footer.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signPrivateEvent(40, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-private", renderer.last())
	}

	// A long group nickname must wrap without displacing the date, image or footer.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
		}, nil, renderer, true)
		event := signGroupEvent(21, "#签到")
		longNickname := strings.Repeat("超长昵称", 10)
		event.Sender.Nickname = longNickname
		event.Sender.Card = longNickname
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-long-nickname", renderer.last())
	}

	// A tall configured illustration must grow the card instead of pushing the
	// quote behind the fixed footer (the 2026-11-18 review case).
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
			Illustration: staticSignIllustration{image: signStylePNG(t, 760, 620), width: 760, height: 620},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-tall-image", renderer.last())
	}

	// A wide picture keeps its aspect ratio inside the 428..620 px band, so the
	// frame must not be cropped by object-fit:cover.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
			Illustration: staticSignIllustration{image: signStylePNG(t, 760, 500), width: 760, height: 500},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-wide-image", renderer.last())
	}

	// A long quote in the compact 14 px style must stay above the footer.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3),
			Quote: fixedQuote{text: strings.Repeat("长寄语需要自然换行，并且不能挤掉底部信息。", 8)},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-long-quote", renderer.last())
	}

	// Worst case: a tall picture, a wrapped nickname and a long quote together.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3),
			Quote:        fixedQuote{text: strings.Repeat("长寄语需要自然换行，并且不能挤掉底部信息。", 8)},
			Illustration: staticSignIllustration{image: signStylePNG(t, 760, 620), width: 760, height: 620},
		}, nil, renderer, true)
		event := signGroupEvent(21, "#签到")
		longNickname := strings.Repeat("超长昵称", 10)
		event.Sender.Nickname = longNickname
		event.Sender.Card = longNickname
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-tall-image-long-quote", renderer.last())
	}

	// 300 W in the compact 14 px style: the 2026-11-18 review measured the last
	// line 25.98 px behind the footer in an 800x795 viewport.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3),
			Quote: fixedQuote{text: strings.Repeat("W", 300)},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-wide-latin-quote", renderer.last())
	}

	// Chinese and wide Latin share one wrapped line; ASCII must not use the old
	// 0.6em estimate here either.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3),
			Quote: fixedQuote{text: "今晚的风很大，" + strings.Repeat("WWW", 60) + "，记得早点休息。"},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-mixed-latin-quote", renderer.last())
	}

	// Long Latin nickname plus long quote plus a tall picture: nickname wrapping
	// must use one em per W as well.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3),
			Quote:        fixedQuote{text: "今晚的风很大，" + strings.Repeat("WWW", 60) + "，记得早点休息。"},
			Illustration: staticSignIllustration{image: signStylePNG(t, 760, 620), width: 760, height: 620},
		}, nil, renderer, true)
		event := signGroupEvent(22, "#签到")
		longNickname := strings.Repeat("W", 40)
		event.Sender.Nickname = longNickname
		event.Sender.Card = longNickname
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-latin-nickname-worst", renderer.last())
	}

	// Pictures whose natural aspect maps outside the 428..620 px slot are
	// clamped and cropped by object-fit:cover. These cases make that crop
	// explicit instead of treating every in-band box as "never cropped".
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
			Illustration: staticSignIllustration{image: signStylePNG(t, 760, 100), width: 760, height: 100},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-ultrawide-image", renderer.last())
	}
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
			Illustration: staticSignIllustration{image: signStylePNG(t, 760, 1000), width: 760, height: 1000},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		appendCase("sign-ultratall-image", renderer.last())
	}

	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d sign style render requests at %s", len(cases), output)
}
