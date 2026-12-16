package profile

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/dmg"
)

type nativeLiangshiCaptureCase struct {
	Game      string         `json:"game"`
	Character string         `json:"character"`
	EnemyLv   int            `json:"enemyLv"`
	UID       string         `json:"uid"`
	DS        map[string]any `json:"ds"`
}

func TestCaptureNativeLiangshiDamageRequests(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	root := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	output := os.Getenv("MIAO_LIANGSHI_CAPTURE")
	if evidence == "" || root == "" || output == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE, MIAO_LIVE_RESOURCE_ROOT and MIAO_LIANGSHI_CAPTURE")
	}
	instance := New(Options{Provider: &profileTestProvider{}, ResourceRoot: root}).(*plugin)
	cases := []struct {
		name    string
		slug    string
		fixture string
	}{
		{"liangshi-hutao", "gs-minigg--10000046--胡桃", "gs-minigg--10000046--胡桃.json"},
		{"liangshi-firefly", "sr-mihomo--1310--流萤", "sr-mihomo--1310--流萤.json"},
	}
	if err := os.MkdirAll(output, 0o755); err != nil {
		t.Fatal(err)
	}
	summary := make(map[string]any, len(cases))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", tc.fixture))
			inputData, err := os.ReadFile(filepath.Join(evidence, "dmg", tc.slug+".input.json"))
			if err != nil {
				t.Fatal(err)
			}
			var in nativeLiangshiCaptureCase
			if err := json.Unmarshal(inputData, &in); err != nil {
				t.Fatal(err)
			}
			result, err := dmg.Calculate(dmg.Input{
				Game: in.Game, CharacterName: in.Character, EnemyLv: in.EnemyLv,
				Mode: "dmg", UID: in.UID, DS: in.DS, ResourceRoot: root, LiangshiCalc: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if result == nil {
				t.Fatal("liangshi calculation returned nil")
			}
			data["dmgCalc"] = result
			data["mode"] = "dmg"
			view, err := parseNativeProfileView(data, 0)
			if err != nil {
				t.Fatal(err)
			}
			view.Mode = "dmg"
			document, height, err := instance.renderNativeProfileDocument(view)
			if err != nil {
				t.Fatal(err)
			}
			htmlPath := filepath.Join(output, tc.name+".html")
			if err := os.WriteFile(htmlPath, []byte(document), 0o644); err != nil {
				t.Fatal(err)
			}
			cols, userIdx := 0, -1
			if view.DamageCfg != nil {
				cols, userIdx = len(view.DamageCfg.Attrs), view.DamageCfg.UserIdx
			}
			summary[tc.name] = map[string]any{
				"html": htmlPath, "height": height, "html_bytes": len(document),
				"damage_rows": len(view.Damage), "matrix_rows": len(view.DamageMatrix),
				"matrix_cols": cols, "user_idx": userIdx,
			}
			t.Logf("captured %s height=%d rows=%d matrix=%dx%d", tc.name, height, len(view.Damage), len(view.DamageMatrix), cols)
		})
	}
	encoded, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(output, "summary.json"), append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMeasureNativeLiangshiCardBudget(t *testing.T) {
	cards := os.Getenv("MIAO_LIANGSHI_CARDS")
	if cards == "" {
		t.Skip("set MIAO_LIANGSHI_CARDS to the rendered PNG directory")
	}
	for _, name := range []string{"liangshi-hutao", "liangshi-firefly"} {
		raw, err := os.ReadFile(filepath.Join(cards, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		picture, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		delivered, format := prepareProfileCardImage(raw, "dmg")
		jpegPath := filepath.Join(cards, name+".jpg")
		if err := os.WriteFile(jpegPath, delivered, 0o644); err != nil {
			t.Fatal(err)
		}
		if len(delivered) > profileCardDmgMaxBytes {
			t.Errorf("%s delivered %d bytes, over %d budget", name, len(delivered), profileCardDmgMaxBytes)
		}
		t.Logf("%s dimensions=%dx%d png=%d delivered=%d format=%s", name, picture.Bounds().Dx(), picture.Bounds().Dy(), len(raw), len(delivered), format)
	}
}
