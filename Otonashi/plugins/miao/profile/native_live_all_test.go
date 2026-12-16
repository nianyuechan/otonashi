package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type nativeLiveAllEntry struct {
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	UID       string `json:"uid"`
	Game      string `json:"game"`
	Source    string `json:"source"`
	Character string `json:"character"`
}

// nativeLiveAllReplay replays every character captured by the original runtime
// for each raw fixture, so the data-driven converters stay comparable on the
// whole owned roster and not only on the two first migrated characters.
func nativeLiveAllReplay(t *testing.T, fields []string) {
	t.Helper()
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	if evidence == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE to the captured miao-live evidence directory")
	}
	resourceRoot := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	if resourceRoot == "" {
		resourceRoot = os.Getenv("MIAO_TRSS_ROOT")
	}
	if resourceRoot == "" {
		resourceRoot = filepath.Join(evidence, "..", "..", "音无", "mysy2", "mysy2", "home", "SERVER2", "TRSS_AllBot", "TRSS-Yunzai")
	}
	resourceRoot = filepath.Clean(resourceRoot)
	if _, err := os.Stat(filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources")); err != nil {
		t.Skipf("live miao resources are unavailable: %v", err)
	}

	indexPath := filepath.Join(evidence, "render-data", "index-all.json")
	indexRaw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Skipf("all-character index is unavailable: %v", err)
	}
	var index []nativeLiveAllEntry
	if err := json.Unmarshal(indexRaw, &index); err != nil {
		t.Fatalf("decode %s: %v", indexPath, err)
	}

	restoreRandom := nativeGSRandomIndex
	t.Cleanup(func() { nativeGSRandomIndex = restoreRandom })

	for _, entry := range index {
		entry := entry
		t.Run(entry.Slug, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(evidence, "raw", entry.Name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			expected := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", entry.Slug+".json"))
			expectedData := nativeSRTestMap(t, expected["data"])
			updateTime, _ := expectedData["updateTime"].(string)
			now, err := time.ParseInLocation("01-02 15:04", updateTime, time.Local)
			if err != nil {
				t.Fatalf("parse expected updateTime %q: %v", updateTime, err)
			}

			var got map[string]any
			switch entry.Game {
			case "gs":
				nativeGSRandomIndex = nativeGSFixedSplashIndex(t, resourceRoot, expectedData)
				got, err = renderNativeGenshin(raw, entry.Source, Request{
					Name: entry.Character, UID: entry.UID, Mode: "profile", Game: "gs",
				}, resourceRoot, now)
			case "sr":
				got, err = renderNativeStarRail(raw, entry.Source, Request{
					Name: entry.Character, UID: entry.UID, Mode: "profile",
				}, resourceRoot, now)
			default:
				t.Fatalf("unknown game %q", entry.Game)
			}
			if err != nil {
				t.Fatalf("render native %s profile: %v", entry.Game, err)
			}
			got = nativeSRTestNormalizeJSON(t, got)
			for _, field := range fields {
				if diff := nativeSRTestDiff(field, expected[field], got[field]); diff != "" {
					t.Errorf("business field mismatch: %s", diff)
				}
			}
		})
	}
}

func TestRenderNativeLiveEvidenceAllCharacters(t *testing.T) {
	nativeLiveAllReplay(t, []string{
		"uid", "game", "data", "attr", "elem", "hsr_paths",
		"artisDetail", "artisKeyTitle", "bodyClass", "mode", "wCfg",
	})
}

func TestRenderNativeLiveEvidenceAllCharacterDamage(t *testing.T) {
	nativeLiveAllReplay(t, []string{"dmgCalc"})
}
