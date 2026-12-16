package profile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type nativeSmokeOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
	OmitBackground    bool    `json:"omit_background,omitempty"`
	CaptureSelector   string  `json:"capture_selector,omitempty"`
	ImageFormat       string  `json:"image_format,omitempty"`
	ImageQuality      int     `json:"image_quality,omitempty"`
}

type nativeSmokeCase struct {
	Name    string `json:"name"`
	Request struct {
		HTML    string             `json:"html"`
		Options nativeSmokeOptions `json:"options"`
	} `json:"request"`
}

func nativeSmokeRequest(name, document string, options sdk.RenderOptions) nativeSmokeCase {
	testCase := nativeSmokeCase{Name: name}
	testCase.Request.HTML = document
	testCase.Request.Options = nativeSmokeOptions{
		Width: options.Width, Height: options.Height, DeviceScaleFactor: options.DeviceScaleFactor,
		TimeoutMS: int(options.Timeout.Milliseconds()), WaitUntil: options.WaitUntil, WaitSelector: options.WaitSelector,
		OmitBackground: options.OmitBackground, CaptureSelector: options.CaptureSelector,
		ImageFormat: options.ImageFormat, ImageQuality: options.ImageQuality,
	}
	return testCase
}

// TestCaptureMiaoNativeGlassRequests exports the complete native visual suite.
// It uses only offline captured data and local character assets; no public API or
// QQ connection is started. Real UIDs remain inside verification-logs.
func TestCaptureMiaoNativeGlassRequests(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	resourceRoot := os.Getenv("MIAO_TRSS_ROOT")
	output := os.Getenv("MIAO_NATIVE_GLASS_REQUESTS")
	if evidence == "" || resourceRoot == "" || output == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE, MIAO_TRSS_ROOT and MIAO_NATIVE_GLASS_REQUESTS to export native glass cards")
	}
	instance := New(Options{Provider: &profileTestProvider{}, ResourceRoot: resourceRoot}).(*plugin)
	cases := make([]nativeSmokeCase, 0, 13)
	appendCase := func(name, document string, options sdk.RenderOptions) {
		t.Helper()
		assertNativeCardDocument(t, document, options.Height)
		cases = append(cases, nativeSmokeRequest(name, document, options))
	}
	for _, testCase := range []struct {
		name     string
		fixture  string
		mode     string
		dmgIndex int
	}{
		{name: "gs-profile-light", fixture: "gs-minigg--10000037--甘雨", mode: "profile"},
		{name: "gs-profile-dark", fixture: "gs-minigg--10000052--雷电将军", mode: "profile"},
		{name: "sr-profile", fixture: "sr-mihomo--1407--遐蝶", mode: "profile"},
		{name: "gs-damage", fixture: "gs-minigg--10000052--雷电将军", mode: "dmg", dmgIndex: 2},
		{name: "sr-damage", fixture: "sr-mihomo--1407--遐蝶", mode: "dmg"},
		{name: "gs-artis", fixture: "gs-minigg--10000037--甘雨", mode: "artis"},
		{name: "sr-artis", fixture: "sr-mihomo--1407--遐蝶", mode: "artis"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			data := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", testCase.fixture+".json"))
			view, err := parseNativeProfileView(data, testCase.dmgIndex)
			if err != nil {
				t.Fatal(err)
			}
			view.Mode = testCase.mode
			document, height, err := instance.renderNativeProfileDocument(view)
			if err != nil {
				t.Fatal(err)
			}
			appendCase(testCase.name, document, nativeCardRenderOptions(height))
		})
	}
	for _, testCase := range []struct {
		name    string
		fixture string
	}{
		{name: "gs-list", fixture: "gs-minigg-list.json"},
		{name: "sr-list-20", fixture: "sr-mihomo-list.json"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			data := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", testCase.fixture))
			view, err := parseNativeProfileListView(data)
			if err != nil {
				t.Fatal(err)
			}
			if testCase.name == "sr-list-20" {
				view.Characters[0].Name = "长长长长长长长长长长角色名"
			}
			document, height, err := instance.renderNativeProfileListDocument(view)
			if err != nil {
				t.Fatal(err)
			}
			appendCase(testCase.name, document, nativeCardRenderOptions(height))
		})
	}
	t.Run("empty-profile", func(t *testing.T) {
		view := nativeProfileView{UID: "100000001", Game: "gs", Mode: "profile", Name: "空数据角色"}
		document, height, err := instance.renderNativeProfileDocument(view)
		if err != nil {
			t.Fatal(err)
		}
		appendCase("empty-profile", document, nativeCardRenderOptions(height))
	})
	t.Run("empty-list", func(t *testing.T) {
		view := nativeProfileListView{UID: "100000001", ServiceName: "MiniGG-Api", Game: "gs"}
		document, height, err := instance.renderNativeProfileListDocument(view)
		if err != nil {
			t.Fatal(err)
		}
		appendCase("empty-list", document, nativeCardRenderOptions(height))
	})
	t.Run("uid-list", func(t *testing.T) {
		fixture := uidListBaselineFixture(t)
		view, err := fixture.instance.buildUIDListData(context.Background(), fixture.c)
		if err != nil {
			t.Fatal(err)
		}
		document, height, err := fixture.instance.renderNativeUIDListDocument(view)
		if err != nil {
			t.Fatal(err)
		}
		appendCase("uid-list", document, nativeCardRenderOptions(height))
	})
	t.Run("panel-help", func(t *testing.T) {
		parsed, err := parseProfileHelpTemplate()
		if err != nil {
			t.Fatal(err)
		}
		document, err := parsed.Render(profileHelpData())
		if err != nil {
			t.Fatal(err)
		}
		appendCase("panel-help", document, nativeCardRenderOptions(profileHelpHeight))
	})
	if len(cases) != 13 {
		t.Fatalf("exported %d native cards, want 13", len(cases))
	}
	encoded, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d native glass requests at %s", len(cases), output)
}
