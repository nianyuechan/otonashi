package webpage

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func encodeScreenshot(t *testing.T, picture image.Image, format string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	switch format {
	case "png":
		if err := png.Encode(&buffer, picture); err != nil {
			t.Fatal(err)
		}
	case "jpeg":
		if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 85}); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unsupported format %q", format)
	}
	return buffer.Bytes()
}

func solidScreenshot(t *testing.T, width, height int, fill color.Color, format string) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.Set(x, y, fill)
		}
	}
	return encodeScreenshot(t, picture, format)
}

func TestAutoSettingsDefaultBlockedDomains(t *testing.T) {
	defaults := loadAutoSettings(configMap{})
	if defaults.DomainPolicyErr != nil {
		t.Fatal(defaults.DomainPolicyErr)
	}
	wantDefaults := []string{"pd.qq.com", "qun.qq.com", "music.163.com", "y.music.163.com", "163cn.tv", "y.qq.com", "c6.y.qq.com"}
	for _, want := range wantDefaults {
		found := false
		for _, domain := range defaults.BlockedDomains {
			if domain == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("auto default blocked domains = %#v, missing %q", defaults.BlockedDomains, want)
		}
	}

	configured := loadAutoSettings(configMap{
		"blocked_domains": []any{"ADS.Example.COM.", "pd.qq.com"},
	})
	if configured.DomainPolicyErr != nil {
		t.Fatal(configured.DomainPolicyErr)
	}
	want := []string{"ads.example.com", "pd.qq.com", "qun.qq.com", "music.163.com", "y.music.163.com", "163cn.tv", "y.qq.com", "c6.y.qq.com"}
	if len(configured.BlockedDomains) != len(want) {
		t.Fatalf("merged blocked domains = %#v, want %#v", configured.BlockedDomains, want)
	}
	for index := range want {
		if configured.BlockedDomains[index] != want[index] {
			t.Fatalf("merged blocked domains = %#v, want %#v", configured.BlockedDomains, want)
		}
	}

	explicit := loadSettings(configMap{})
	if explicit.DomainPolicyErr != nil || len(explicit.BlockedDomains) != 0 {
		t.Fatalf("explicit command settings gained auto defaults: %+v", explicit)
	}
}

func TestAutoPluginIgnoresTencentChannelsByDefault(t *testing.T) {
	base := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
		"mode": "screenshot", "screenshot_format": "jpeg", "screenshot_quality": 85,
	}
	for _, rawURL := range []string{
		"https://pd.qq.com/s/abc123",
		"https://share.pd.qq.com/s/def456",
		"https://qun.qq.com/qunpro/abc",
	} {
		t.Run(rawURL, func(t *testing.T) {
			p := NewAuto(Options{}).(*autoPlugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{}
			c := testContext(sender, base, inspector)
			c.Event.Message = []sdk.Segment{sdk.Text("看看 " + rawURL)}
			result, err := p.handleMessage(context.Background(), c)
			if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 0 {
				t.Fatalf("result=%v err=%v replies=%d browser=%d", result, err, sender.count(), inspector.count())
			}
		})
	}

	t.Run("json card", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{}
		c := testContext(sender, base, inspector)
		c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{
			"data": `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{` +
				`"qqdocurl":"https:\/\/pd.qq.com\/s\/abc123"}}}`,
		}}}
		decision, err := p.acceptJSONCard(context.Background(), c)
		if err != nil || decision != sdk.AcceptNextPlugin || sender.count() != 0 || inspector.count() != 0 {
			t.Fatalf("decision=%v err=%v replies=%d browser=%d", decision, err, sender.count(), inspector.count())
		}
	})
}

func TestAutoPluginIgnoresMusicDomainsByDefault(t *testing.T) {
	base := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
		"mode": "screenshot", "screenshot_format": "jpeg", "screenshot_quality": 85,
	}
	musicURLs := []string{
		"https://music.163.com/song?id=123456",
		"https://y.music.163.com/m/song?id=123456",
		"https://163cn.tv/abc123",
		"https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV",
		"https://c6.y.qq.com/base/fcgi-bin/u?__=abc123",
	}
	for _, rawURL := range musicURLs {
		t.Run(rawURL, func(t *testing.T) {
			p := NewAuto(Options{}).(*autoPlugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{}
			c := testContext(sender, base, inspector)
			c.Event.Message = []sdk.Segment{sdk.Text("分享音乐 " + rawURL)}
			result, err := p.handleMessage(context.Background(), c)
			if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 0 {
				t.Fatalf("result=%v err=%v replies=%d browser=%d", result, err, sender.count(), inspector.count())
			}
		})
	}

	for _, cardPayload := range []string{
		`{"app":"com.tencent.structmsg","meta":{"music":{` +
			`"jumpUrl":"https:\/\/music.163.com\/song?id=123456","title":"歌名"}}}`,
		`{"app":"com.tencent.miniapp_01","meta":{"detail_1":{` +
			`"qqdocurl":"https:\/\/163cn.tv\/abc123"}}}`,
		`{"app":"com.tencent.structmsg","meta":{"news":{` +
			`"jumpUrl":"https:\/\/y.qq.com\/n\/ryqq\/songDetail\/0039MnYb0qxYhV"}}}`,
		`{"app":"com.tencent.structmsg","meta":{"music":{` +
			`"jumpUrl":"https:\/\/c6.y.qq.com\/base\/fcgi-bin\/u?__=abc123"}}}`,
	} {
		t.Run("card "+cardPayload[:24], func(t *testing.T) {
			p := NewAuto(Options{}).(*autoPlugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{}
			c := testContext(sender, base, inspector)
			c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{"data": cardPayload}}}
			decision, err := p.acceptJSONCard(context.Background(), c)
			if err != nil || decision != sdk.AcceptNextPlugin || sender.count() != 0 || inspector.count() != 0 {
				t.Fatalf("decision=%v err=%v replies=%d browser=%d", decision, err, sender.count(), inspector.count())
			}
		})
	}
}

func TestScreenshotDimensionsRejectsBlankImages(t *testing.T) {
	white := solidScreenshot(t, 20, 10, color.NRGBA{R: 255, G: 255, B: 255, A: 255}, "png")
	if _, _, _, err := screenshotDimensions(white); !errors.Is(err, errScreenshotBlank) {
		t.Fatalf("pure white PNG error = %v, want blank", err)
	}
	lightGray := solidScreenshot(t, 20, 10, color.NRGBA{R: 242, G: 242, B: 242, A: 255}, "jpeg")
	if _, _, _, err := screenshotDimensions(lightGray); !errors.Is(err, errScreenshotBlank) {
		t.Fatalf("light gray JPEG error = %v, want blank", err)
	}

	content := image.NewRGBA(image.Rect(0, 0, 20, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 20; x++ {
			if x < 4 {
				content.Set(x, y, color.NRGBA{R: 30, G: 30, B: 30, A: 255})
			} else {
				content.Set(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}
	width, height, format, err := screenshotDimensions(encodeScreenshot(t, content, "png"))
	if err != nil || width != 20 || height != 10 || format != "png" {
		t.Fatalf("content screenshot = %dx%d %q, err=%v", width, height, format, err)
	}
	if _, _, _, err := screenshotDimensions(testPNG(t)); err != nil {
		t.Fatalf("transparent legacy fixture rejected: %v", err)
	}
	if text := screenshotErrorText(errScreenshotBlank); !strings.Contains(text, "空白图") {
		t.Fatalf("screenshotErrorText = %q", text)
	}
}

func TestAutoPluginSkipsBlankScreenshot(t *testing.T) {
	blank := solidScreenshot(t, 20, 10, color.NRGBA{R: 255, G: 255, B: 255, A: 255}, "png")
	t.Run("screenshot mode", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/", FinalURL: "https://example.com/", Title: "空白页",
			StatusCode: 200, ContentType: "text/html", Screenshot: blank,
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "screenshot", "reply_errors": true,
		}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
		result, err := p.handleMessage(context.Background(), c)
		if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 1 {
			t.Fatalf("result=%v err=%v replies=%d browser=%d", result, err, sender.count(), inspector.count())
		}
	})

	t.Run("both mode keeps text", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/", FinalURL: "https://example.com/", Title: "双模页",
			Text: "双模正文", StatusCode: 200, ContentType: "text/html", Screenshot: blank,
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "both",
		}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
		result, err := p.handleMessage(context.Background(), c)
		if err != nil || result != sdk.Stop || sender.count() != 1 {
			t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
		}
		outgoing := sender.lastOutgoing()
		if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "text" || !strings.Contains(sender.lastText(), "双模正文") {
			t.Fatalf("outgoing = %+v, text = %q", outgoing, sender.lastText())
		}
	})
}

func TestPluginExplicitScreenshotRejectsBlankImage(t *testing.T) {
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://example.com/", Title: "空白页",
		StatusCode: 200, Screenshot: solidScreenshot(t, 20, 10, color.NRGBA{R: 255, G: 255, B: 255, A: 255}, "png"),
	}}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "cooldown_seconds": 0}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#网页截图 https://example.com/")}
	result, err := p.handleScreenshot(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
	}
	outgoing := sender.lastOutgoing()
	if len(outgoing.Message) != 1 || !strings.Contains(sender.lastText(), "空白图") {
		t.Fatalf("outgoing = %+v, text = %q", outgoing, sender.lastText())
	}
}
