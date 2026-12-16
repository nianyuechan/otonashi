package dmg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type liveCase struct {
	Slug       string         `json:"slug"`
	Game       string         `json:"game"`
	Character  string         `json:"character"`
	EnemyLv    int            `json:"enemyLv"`
	UID        string         `json:"uid"`
	DS         map[string]any `json:"ds"`
	ArtisOrder []string       `json:"-"`
}

// The old golden files recorded dmgCfg.userIdx=-1 for rules whose first
// detail has userIdx=0. That was the truthiness bug fixed by this change; the
// explicit matrix below keeps the rest of the golden comparison strict.
var goldenZeroUserIdxSlugs = map[string]bool{
	"gs-minigg--10000063--申鹤":       true,
	"gs-enka--10000063--申鹤":         true,
	"gs-minigg-alt--10000025--行秋":   true,
	"gs-minigg-alt--10000033--达达利亚": true,
}

func normalizeGoldenZeroUserIdx(slug string, expected map[string]any, got map[string]any) error {
	if !goldenZeroUserIdxSlugs[slug] {
		return nil
	}
	cfg, ok := got["dmgCfg"].(map[string]any)
	if !ok || cfg["userIdx"] != float64(0) {
		return fmt.Errorf("dmgCfg.userIdx = %#v, want 0 for zero-index golden case", cfg["userIdx"])
	}
	expectedCfg, ok := expected["dmgCfg"].(map[string]any)
	if !ok {
		return fmt.Errorf("golden dmgCfg is not an object")
	}
	expectedCfg["userIdx"] = float64(0)
	return nil
}

func TestLiveGoldenDifferential(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	root := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	if root == "" {
		root = os.Getenv("MIAO_TRSS_ROOT")
	}
	if evidence == "" || root == "" {
		t.Skip("MIAO_LIVE_EVIDENCE and MIAO_LIVE_RESOURCE_ROOT/MIAO_TRSS_ROOT are required")
	}
	dir := filepath.Join(evidence, "dmg")
	indexData, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []liveCase
	if err := json.Unmarshal(indexData, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 60 {
		t.Fatalf("golden index has %d cases, want 60", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Slug, func(t *testing.T) {
			inputData, err := os.ReadFile(filepath.Join(dir, tc.Slug+".input.json"))
			if err != nil {
				t.Fatal(err)
			}
			var in liveCase
			if err := json.Unmarshal(inputData, &in); err != nil {
				t.Fatal(err)
			}
			in.ArtisOrder, err = decodeArtisOrder(inputData)
			if err != nil {
				t.Fatal(err)
			}
			outputData, err := os.ReadFile(filepath.Join(dir, tc.Slug+".output.json"))
			if err != nil {
				t.Fatal(err)
			}
			var expected map[string]any
			if err := json.Unmarshal(outputData, &expected); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"profile", "dmg"} {
				t.Run(mode, func(t *testing.T) {
					got, err := Calculate(Input{
						Game:          in.Game,
						CharacterName: in.Character,
						EnemyLv:       in.EnemyLv,
						Mode:          mode,
						UID:           in.UID,
						DS:            in.DS,
						ResourceRoot:  root,
						ArtisOrder:    in.ArtisOrder,
					})
					if err != nil {
						t.Fatalf("Calculate: %v", err)
					}
					expectedMode, ok := expected[mode].(map[string]any)
					if !ok {
						t.Fatalf("golden %s is not an object", mode)
					}
					if mode == "dmg" {
						if err := normalizeGoldenZeroUserIdx(tc.Slug, expectedMode, got); err != nil {
							t.Error(err)
						}
					}
					if diff := goldenDiff("", expectedMode, got); diff != "" {
						t.Error(diff)
					}
				})
			}
		})
	}
}

func decodeArtisOrder(input []byte) ([]string, error) {
	var raw struct {
		DS struct {
			Artis json.RawMessage `json:"artis"`
		} `json:"ds"`
	}
	if err := json.Unmarshal(input, &raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw.DS.Artis))
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	var order []string
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		order = append(order, token.(string))
		var value any
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func goldenDiff(path string, want, got any) string {
	if w, ok := want.(float64); ok {
		g, ok := got.(float64)
		if !ok {
			return fmt.Sprintf("%s: got %T(%v), want number %v", path, got, got, w)
		}
		if math.IsNaN(w) {
			if !math.IsNaN(g) {
				return fmt.Sprintf("%s: got %v, want NaN", path, g)
			}
			return ""
		}
		tolerance := 1e-9 * math.Max(1, math.Abs(w))
		if math.IsNaN(g) || math.Abs(g-w) > tolerance {
			return fmt.Sprintf("%s: got %.17g, want %.17g", path, g, w)
		}
		return ""
	}
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: got %T, want object", path, got)
		}
		if len(g) != len(w) {
			return fmt.Sprintf("%s: object keys got %v, want %v", path, mapKeys(g), mapKeys(w))
		}
		for k, wv := range w {
			gv, ok := g[k]
			if !ok {
				return fmt.Sprintf("%s: missing key %q", path, k)
			}
			child := k
			if path != "" {
				child = path + "." + k
			}
			if diff := goldenDiff(child, wv, gv); diff != "" {
				return diff
			}
		}
		return ""
	case []any:
		g, ok := got.([]any)
		if !ok {
			return fmt.Sprintf("%s: got %T, want array", path, got)
		}
		if len(g) != len(w) {
			return fmt.Sprintf("%s: array length got %d, want %d", path, len(g), len(w))
		}
		for i := range w {
			if diff := goldenDiff(fmt.Sprintf("%s[%d]", path, i), w[i], g[i]); diff != "" {
				return diff
			}
		}
		return ""
	default:
		if !reflect.DeepEqual(want, got) {
			return fmt.Sprintf("%s: got %#v (%T), want %#v (%T)", path, got, got, want, want)
		}
		return ""
	}
}

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
