package phigros

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFindSongs(t *testing.T) {
	songs := cloneSongs(builtinSampleSongs)

	if got := findSongs(songs, ""); got != nil {
		t.Fatalf("empty query should return nil, got %v", got)
	}
	if got := findSongs(songs, "nonexistent-track-xyz"); len(got) != 0 {
		t.Fatalf("unknown query should return empty, got %v", got)
	}

	// Exact alias match (case-insensitive).
	got := findSongs(songs, "DF")
	if len(got) != 1 || got[0].ID != "distorted-fate" {
		t.Fatalf("expected distorted-fate for alias DF, got %+v", got)
	}

	// Exact ID match.
	got = findSongs(songs, "DESTRUCTION-321")
	if len(got) != 1 || got[0].Title != "Destruction 3,2,1" {
		t.Fatalf("expected Destruction 3,2,1 for ID match, got %+v", got)
	}

	// Exact match must rank ahead of substring match.
	custom := []Song{
		{ID: "alpha-remix", Title: "Alpha Remix", Charts: map[string]Chart{"IN": {Constant: 14.0}}},
		{ID: "beta", Title: "The Alpha", Charts: map[string]Chart{"IN": {Constant: 15.0}}},
		{ID: "alpha-exact", Title: "Alpha", Charts: map[string]Chart{"IN": {Constant: 13.0}}},
	}
	got = findSongs(custom, "alpha")
	if len(got) != 3 || got[0].ID != "alpha-exact" || got[1].ID != "alpha-remix" || got[2].ID != "beta" {
		t.Fatalf("unexpected ranking order: %+v", got)
	}

	// Fuzzy substring match on title.
	got = findSongs(songs, "chrono")
	if len(got) != 1 || got[0].ID != "chronostasis" {
		t.Fatalf("expected chronostasis for substring chrono, got %+v", got)
	}

	// Returned copy must not alias input slice.
	got[0].Title = "mutated"
	if songs[2].Title == "mutated" {
		t.Fatalf("findSongs returned aliased song data")
	}
}

func TestParseConstantRange(t *testing.T) {
	valid := []struct {
		raw   string
		min   float64
		max   float64
		exact bool
	}{
		{"15", 15.0, 15.0, true},
		{" 15.5 ", 15.5, 15.5, true},
		{"14.5-15.5", 14.5, 15.5, false},
		{"14.5 - 15.5", 14.5, 15.5, false},
		{"15.0-15.0", 15.0, 15.0, true},
		{"1.0-18.0", 1.0, 18.0, false},
	}
	for _, tc := range valid {
		got, err := parseConstantRange(tc.raw)
		if err != nil {
			t.Fatalf("parseConstantRange(%q) unexpected error: %v", tc.raw, err)
		}
		if got.Min != tc.min || got.Max != tc.max || got.Exact != tc.exact {
			t.Fatalf("parseConstantRange(%q) = %+v, want min=%v max=%v exact=%v", tc.raw, got, tc.min, tc.max, tc.exact)
		}
	}

	invalid := []string{"", " ", "abc", "0.9", "18.1", "15.5-14.5", "-1", "14-15-16", "14-", "-15", "NaN", "Inf", "+Inf"}
	for _, raw := range invalid {
		if got, err := parseConstantRange(raw); err == nil {
			t.Fatalf("parseConstantRange(%q) expected error, got %+v", raw, got)
		}
	}
}

func TestFilterChartsByConstant(t *testing.T) {
	songs := cloneSongs(builtinSampleSongs)

	// Range filter descending with truncation.
	rng, err := parseConstantRange("15.5-17.0")
	if err != nil {
		t.Fatal(err)
	}
	matches, remaining := filterChartsByConstant(songs, rng, 5)
	if len(matches) != 5 {
		t.Fatalf("expected 5 matches, got %d", len(matches))
	}
	if remaining != 5 {
		t.Fatalf("expected 5 remaining matches, got %d", remaining)
	}
	for i := 1; i < len(matches); i++ {
		if matches[i].Chart.Constant > matches[i-1].Chart.Constant {
			t.Fatalf("results not sorted descending: %+v before %+v", matches[i-1], matches[i])
		}
	}
	if matches[0].Song.ID != "distorted-fate" || matches[0].Difficulty != "AT" {
		t.Fatalf("expected distorted-fate AT first, got %+v", matches[0])
	}

	// Deterministic tie-break on identical constants (15.8: Destruction 3,2,1 vs Igallta).
	exact, err := parseConstantRange("15.8")
	if err != nil {
		t.Fatal(err)
	}
	tieMatches, tieRem := filterChartsByConstant(songs, exact, 10)
	if tieRem != 0 || len(tieMatches) != 2 {
		t.Fatalf("expected 2 matches for 15.8 with 0 remaining, got %d/%d", len(tieMatches), tieRem)
	}
	if tieMatches[0].Song.ID != "destruction-321" || tieMatches[1].Song.ID != "igallta" {
		t.Fatalf("unexpected tie-break order: %+v", tieMatches)
	}

	// Non-positive limit defaults to defaultMaxTableResults.
	allSongs := make([]Song, 0, defaultMaxTableResults+3)
	for i := range defaultMaxTableResults + 3 {
		allSongs = append(allSongs, Song{
			ID:     "song-" + string(rune('a'+i)),
			Title:  "Song " + string(rune('A'+i)),
			Charts: map[string]Chart{"IN": {Constant: 15.0}},
		})
	}
	r15 := constantRange{Min: 15.0, Max: 15.0, Exact: true}
	capped, capRem := filterChartsByConstant(allSongs, r15, 0)
	if len(capped) != defaultMaxTableResults || capRem != 3 {
		t.Fatalf("limit<=0 got len=%d remaining=%d, want %d/3", len(capped), capRem, defaultMaxTableResults)
	}
}

func TestPickRandomChartAndTip(t *testing.T) {
	songs := cloneSongs(builtinSampleSongs)

	// Filter by range and difficulty (case-insensitive).
	rngRange := constantRange{Min: 16.5, Max: 17.0}
	got, ok := pickRandomChart(songs, &rngRange, "at", func(n int) int { return 0 })
	if !ok {
		t.Fatal("expected matching AT chart in 16.5-17.0")
	}
	if got.Difficulty != "AT" || got.Chart.Constant < 16.5 || got.Chart.Constant > 17.0 {
		t.Fatalf("unexpected random chart: %+v", got)
	}

	// Invalid difficulty returns false.
	if _, ok := pickRandomChart(songs, nil, "SP", nil); ok {
		t.Fatal("expected invalid difficulty to return false")
	}

	// Empty result returns false.
	emptyRange := constantRange{Min: 17.5, Max: 18.0}
	if _, ok := pickRandomChart(songs, &emptyRange, "EZ", nil); ok {
		t.Fatal("expected no EZ chart in 17.5-18.0")
	}

	// Nil range and nil difficulty with nil rng works.
	if _, ok := pickRandomChart(songs, nil, "", nil); !ok {
		t.Fatal("expected pickRandomChart with nil filters to succeed")
	}

	// Tips are original non-empty strings and deterministic rng indexes cleanly.
	if tip := pickRandomTip(nil); strings.TrimSpace(tip) == "" {
		t.Fatal("expected non-empty tip")
	}
	first := pickRandomTip(func(int) int { return 0 })
	second := pickRandomTip(func(int) int { return 1 })
	if first == "" || second == "" || first == second {
		t.Fatalf("expected distinct non-empty tips, got %q and %q", first, second)
	}
}

func TestCatalogLoadEmptyURLUsesFallback(t *testing.T) {
	client := newCatalogClient(Options{})
	defer client.close()

	res := client.load(context.Background(), defaultConfig())
	if !res.FromFallback {
		t.Fatal("expected FromFallback=true when data_url is empty")
	}
	if len(res.Songs) < 6 || len(res.Songs) > 8 {
		t.Fatalf("expected 6-8 built-in sample songs, got %d", len(res.Songs))
	}
}

func TestCatalogLoadFetchSuccessAndCacheHit(t *testing.T) {
	var hits atomic.Int32
	payload, err := json.Marshal([]Song{
		{
			ID:       "remote-track",
			Title:    "Remote Track",
			Composer: "Test Artist",
			BPM:      "175",
			Charts:   map[string]Chart{"in": {Constant: 15.2, Notes: 999, Charter: "Tester"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	client := newCatalogClient(Options{
		Now: func() time.Time { return now },
	})
	defer client.close()

	cfg := defaultConfig()
	cfg.DataURL = srv.URL
	cfg.AllowPrivateURL = true
	cfg.CacheTTLMinutes = 10

	first := client.load(context.Background(), cfg)
	if first.FromFallback || len(first.Songs) != 1 || first.Songs[0].ID != "remote-track" {
		t.Fatalf("unexpected first load: %+v", first)
	}
	if _, ok := first.Songs[0].Charts["IN"]; !ok {
		t.Fatalf("expected difficulty key normalized to IN: %+v", first.Songs[0].Charts)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP hit, got %d", hits.Load())
	}

	// Second call within TTL hits cache.
	now = now.Add(5 * time.Minute)
	second := client.load(context.Background(), cfg)
	if second.FromFallback || len(second.Songs) != 1 {
		t.Fatalf("unexpected cached load: %+v", second)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected cache hit (still 1 HTTP hit), got %d", hits.Load())
	}

	// Advancing past TTL triggers re-fetch.
	now = now.Add(6 * time.Minute)
	third := client.load(context.Background(), cfg)
	if third.FromFallback || hits.Load() != 2 {
		t.Fatalf("expected refresh after TTL expiry (hits=2), got fallback=%v hits=%d", third.FromFallback, hits.Load())
	}
}

func TestCatalogLoadEnvelopeObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"songs":[{"id":"wrapped","title":"Wrapped Song","charts":{"AT":{"constant":16.1,"notes":1111,"charter":"C"}}}]}`))
	}))
	defer srv.Close()

	client := newCatalogClient(Options{})
	defer client.close()

	cfg := defaultConfig()
	cfg.DataURL = srv.URL
	cfg.AllowPrivateURL = true
	res := client.load(context.Background(), cfg)
	if res.FromFallback || len(res.Songs) != 1 || res.Songs[0].ID != "wrapped" {
		t.Fatalf("expected wrapped songs envelope to load, got %+v", res)
	}
}

func TestCatalogLoadPrivateURLBlockedAndCacheKeyIsolated(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"priv","title":"Private Song","charts":{"IN":{"constant":15.0,"notes":500,"charter":"T"}}}]`))
	}))
	defer srv.Close()

	client := newCatalogClient(Options{})
	defer client.close()

	// Blocked when allow_private_url=false.
	cfg := defaultConfig()
	cfg.DataURL = srv.URL
	cfg.AllowPrivateURL = false
	blocked := client.load(context.Background(), cfg)
	if !blocked.FromFallback || hits.Load() != 0 {
		t.Fatalf("expected loopback URL blocked with 0 hits, got fallback=%v hits=%d", blocked.FromFallback, hits.Load())
	}

	// Succeeds and caches when allow_private_url=true.
	cfg.AllowPrivateURL = true
	allowed := client.load(context.Background(), cfg)
	if allowed.FromFallback || hits.Load() != 1 || allowed.Songs[0].ID != "priv" {
		t.Fatalf("expected loopback URL allowed when configured, got %+v hits=%d", allowed, hits.Load())
	}

	// Toggling back to allow_private_url=false must NOT hit the cached private entry.
	cfg.AllowPrivateURL = false
	reblocked := client.load(context.Background(), cfg)
	if !reblocked.FromFallback || hits.Load() != 1 {
		t.Fatalf("expected private cache isolated after disabling allow_private_url, got fallback=%v hits=%d", reblocked.FromFallback, hits.Load())
	}
}

func TestCatalogLoadRejectsInvalidSchemesAndCredentials(t *testing.T) {
	client := newCatalogClient(Options{})
	defer client.close()

	badURLs := []string{
		"file:///etc/passwd",
		"ftp://example.com/songs.json",
		"javascript:alert(1)",
		"http://user:pass@127.0.0.1:8080/songs.json",
		"https://token@example.com/songs.json",
		"http://[::1",
		"http:///songs.json",
		"http://127.0.0.1:8080/bad url",
	}
	for _, raw := range badURLs {
		cfg := defaultConfig()
		cfg.DataURL = raw
		cfg.AllowPrivateURL = true
		res := client.load(context.Background(), cfg)
		if !res.FromFallback {
			t.Fatalf("expected invalid URL %q rejected even with allow_private_url=true", raw)
		}
	}
}

func TestCatalogLoadFallbackOnErrors(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(`[{"id":"redir","title":"Redirected","charts":{"IN":{"constant":15.0}}}]`))
	}))
	defer target.Close()

	oversize := make([]byte, maxCatalogBytes+1)
	for i := range oversize {
		oversize[i] = 'a'
	}

	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "http 500",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "boom", http.StatusInternalServerError)
			},
		},
		{
			name: "redirect not followed",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL, http.StatusFound)
			},
		},
		{
			name: "invalid json",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{not json`))
			},
		},
		{
			name: "empty catalog",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`[]`))
			},
		},
		{
			name: "no valid songs",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`[{"title":"bad","charts":{"IN":{"constant":99}}}]`))
			},
		},
		{
			name: "exceeds 4 MiB",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(oversize)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()

			client := newCatalogClient(Options{})
			defer client.close()

			cfg := defaultConfig()
			cfg.DataURL = srv.URL
			cfg.AllowPrivateURL = true
			res := client.load(context.Background(), cfg)
			if !res.FromFallback {
				t.Fatalf("%s: expected FromFallback=true", tc.name)
			}
			if len(res.Songs) != len(builtinSampleSongs) {
				t.Fatalf("%s: expected fallback catalog length %d, got %d", tc.name, len(builtinSampleSongs), len(res.Songs))
			}
		})
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target should never be requested, got %d hits", targetHits.Load())
	}
}

func TestIsBlockedIP(t *testing.T) {
	blocked := []string{
		"0.0.0.0",
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"192.0.0.1",
		"192.0.2.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"224.0.0.1",
		"240.0.0.1",
		"::",
		"::1",
		"::ffff:127.0.0.1",
		"fc00::1",
		"fe80::1",
		"2001:db8::1",
		"ff02::1",
	}
	for _, raw := range blocked {
		if !isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("expected %s to be blocked", raw)
		}
	}
	if !isBlockedIP(nil) {
		t.Fatal("expected nil IP to be blocked")
	}

	allowed := []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"}
	for _, raw := range allowed {
		if isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("expected public IP %s to be allowed", raw)
		}
	}
}

func TestCatalogClientClose(t *testing.T) {
	var nilClient *catalogClient
	nilClient.close()

	client := newCatalogClient(Options{})
	_ = client.clientFor(false)
	_ = client.clientFor(true)
	client.close()
}

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 100, G: 140, B: 235, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestWebP() []byte {
	// Minimal valid WebP RIFF header recognized by http.DetectContentType.
	return []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00\x30\x01\x00\x9d\x01\x2a\x01\x00\x01\x00\x00\x00\x00\x00")
}

func makeTestJPEG() []byte {
	return []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0xFF, 0xD9}
}

func writeSynthLocalCatalog(t *testing.T, dir string, infoCSV, diffCSV, nickYAML string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "info.csv"), []byte(infoCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "difficulty.csv"), []byte(diffCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	if nickYAML != "" {
		if err := os.WriteFile(filepath.Join(dir, "nicklist.yaml"), []byte(nickYAML), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadLocalCatalogCSVAndYAML(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "info")
	bom := "\xEF\xBB\xBF"
	infoCSV := bom + strings.Join([]string{
		"id,song,composer,illustrator,EZ,HD,IN,AT",
		"synth.one,Synth #1,Alpha,IllustA,CEZ,CHD,CIN,CAT",
		"synth.two,Second Song,Beta,IllustB,CEZ2,,CIN2,",
		"synth.empty,No Positive Chart,Gamma,IllustC,CEZ3,,,",
	}, "\n")
	diffCSV := bom + strings.Join([]string{
		"id,EZ,HD,IN,AT",
		"synth.one,5.5,10.2,14.8,16.1",
		"synth.two,6.0,0,15.3,-1.5",
		"synth.empty,0,,0,99.0",
	}, "\n")
	nickYAML := bom + strings.Join([]string{
		"# synthetic alias map",
		"",
		`"Synth #1": # inline comment`,
		`  - s1`,
		`  - "第一首"`,
		`  - 'S1'`,
		`Second Song:`,
		`  - "sec''song"`,
	}, "\n")
	writeSynthLocalCatalog(t, dir, infoCSV, diffCSV, nickYAML)

	client := newCatalogClient(Options{})
	defer client.close()

	cfg := defaultConfig()
	cfg.LocalDataDir = dir
	res := client.load(context.Background(), cfg)
	if res.FromFallback {
		t.Fatal("expected FromFallback=false for valid local CSV/YAML catalog")
	}
	if len(res.Songs) != 2 {
		t.Fatalf("expected 2 valid songs (empty/non-positive skipped), got %d: %+v", len(res.Songs), res.Songs)
	}
	first := res.Songs[0]
	if first.ID != "synth.one" || first.Title != "Synth #1" || first.Composer != "Alpha" || first.Illustrator != "IllustA" {
		t.Fatalf("unexpected first song metadata: %+v", first)
	}
	if first.Charts["AT"].Constant != 16.1 || first.Charts["AT"].Charter != "CAT" {
		t.Fatalf("unexpected AT chart: %+v", first.Charts)
	}
	if len(first.Aliases) != 2 {
		t.Fatalf("expected case-insensitive deduped aliases [s1 第一首], got %+v", first.Aliases)
	}
	second := res.Songs[1]
	if _, hasHD := second.Charts["HD"]; hasHD {
		t.Fatalf("expected HD=0 skipped: %+v", second.Charts)
	}
	if _, hasAT := second.Charts["AT"]; hasAT {
		t.Fatalf("expected AT=-1.5 skipped: %+v", second.Charts)
	}

	found := findSongs(res.Songs, "第一首")
	if len(found) != 1 || found[0].ID != "synth.one" {
		t.Fatalf("expected alias lookup to match synth.one, got %+v", found)
	}
}

func TestLoadLocalCatalogCacheAndMtimeRefresh(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "info")
	writeSynthLocalCatalog(t, dir,
		"id,song,composer,illustrator,EZ,HD,IN,AT\nsong.a,Song A,Comp,Ill,C1,C2,C3,\n",
		"id,EZ,HD,IN,AT\nsong.a,4.0,9.0,13.0,\n",
		"Song A:\n  - alpha\n",
	)
	client := newCatalogClient(Options{})
	defer client.close()

	cfg := defaultConfig()
	cfg.LocalDataDir = dir

	first := client.load(context.Background(), cfg)
	if first.FromFallback || len(first.Songs) != 1 || len(first.Songs[0].Aliases) != 1 {
		t.Fatalf("unexpected initial load: %+v", first)
	}

	// Second load hits in-memory cache with unchanged fingerprint.
	cached := client.load(context.Background(), cfg)
	if cached.FromFallback || len(cached.Songs) != 1 {
		t.Fatalf("unexpected cached load: %+v", cached)
	}

	// Update catalog files and bump mtime explicitly to guarantee refresh.
	writeSynthLocalCatalog(t, dir,
		"id,song,composer,illustrator,EZ,HD,IN,AT\nsong.a,Song A,Comp,Ill,C1,C2,C3,\nsong.b,Song B,Comp2,Ill2,D1,D2,D3,\n",
		"id,EZ,HD,IN,AT\nsong.a,4.0,9.0,13.0,\nsong.b,5.0,10.0,14.5,\n",
		"Song A:\n  - alpha\n  - updated\n",
	)
	future := time.Now().Add(5 * time.Second)
	for _, name := range []string{"info.csv", "difficulty.csv", "nicklist.yaml"} {
		if err := os.Chtimes(filepath.Join(dir, name), future, future); err != nil {
			t.Fatal(err)
		}
	}

	refreshed := client.load(context.Background(), cfg)
	if refreshed.FromFallback || len(refreshed.Songs) != 2 {
		t.Fatalf("expected refreshed local catalog with 2 songs, got fallback=%v len=%d", refreshed.FromFallback, len(refreshed.Songs))
	}
	if len(refreshed.Songs[0].Aliases) != 2 {
		t.Fatalf("expected refreshed aliases for song.a, got %+v", refreshed.Songs[0].Aliases)
	}
}

func TestCatalogLoadPriority(t *testing.T) {
	localDir := filepath.Join(t.TempDir(), "info")
	writeSynthLocalCatalog(t, localDir,
		"id,song,composer,illustrator,EZ,HD,IN,AT\nlocal.id,Local Song,LC,LI,C1,C2,C3,\n",
		"id,EZ,HD,IN,AT\nlocal.id,4.0,9.0,14.0,\n",
		"",
	)

	var failRemote atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failRemote.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`[{"id":"remote.id","title":"Remote Song","charts":{"IN":{"constant":15.0}}}]`))
	}))
	defer srv.Close()

	client := newCatalogClient(Options{})
	defer client.close()

	// Priority 1: valid remote data_url wins over local.
	cfg := defaultConfig()
	cfg.DataURL = srv.URL
	cfg.AllowPrivateURL = true
	cfg.LocalDataDir = localDir
	res := client.load(context.Background(), cfg)
	if res.FromFallback || len(res.Songs) != 1 || res.Songs[0].ID != "remote.id" {
		t.Fatalf("expected remote catalog to take priority, got %+v", res)
	}

	// Remote failure falls back to local (FromFallback=false).
	failRemote.Store(true)
	client.cache.Clear()
	res = client.load(context.Background(), cfg)
	if res.FromFallback || len(res.Songs) != 1 || res.Songs[0].ID != "local.id" {
		t.Fatalf("expected local catalog fallback without sample notice, got %+v", res)
	}

	// Empty data_url uses local catalog.
	cfg.DataURL = ""
	res = client.load(context.Background(), cfg)
	if res.FromFallback || len(res.Songs) != 1 || res.Songs[0].ID != "local.id" {
		t.Fatalf("expected local catalog when data_url empty, got %+v", res)
	}

	// Missing local_data_dir falls back to built-in sample catalog.
	cfg.LocalDataDir = filepath.Join(t.TempDir(), "missing")
	res = client.load(context.Background(), cfg)
	if !res.FromFallback || len(res.Songs) != len(builtinSampleSongs) {
		t.Fatalf("expected built-in sample fallback, got fallback=%v len=%d", res.FromFallback, len(res.Songs))
	}

	// Auto-probe data/phigros/info when LocalDataDir is empty.
	probeRoot := t.TempDir()
	writeSynthLocalCatalog(t, filepath.Join(probeRoot, "data", "phigros", "info"),
		"id,song,composer,illustrator,EZ,HD,IN,AT\nprobe.id,Probe Song,PC,PI,C1,C2,C3,\n",
		"id,EZ,HD,IN,AT\nprobe.id,5.0,10.0,14.2,\n",
		"",
	)
	t.Chdir(probeRoot)
	cfg.LocalDataDir = ""
	res = client.load(context.Background(), cfg)
	if res.FromFallback || len(res.Songs) != 1 || res.Songs[0].ID != "probe.id" {
		t.Fatalf("expected auto-probed local catalog, got %+v", res)
	}
}

func TestLoadCoverDataURILocalAndSecurity(t *testing.T) {
	root := t.TempDir()
	illDir := filepath.Join(root, "illLow")
	if err := os.MkdirAll(illDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeTestPNG(t)
	jpgBytes := makeTestJPEG()
	webpBytes := makeTestWebP()
	// Secret file in parent directory to verify traversal blocking.
	if err := os.WriteFile(filepath.Join(root, "secret.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(illDir, "song.png.id.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(illDir, "song_jpg.jpg"), jpgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(illDir, "song_webp.webp"), webpBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(illDir, "normalized_name.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(illDir, "fake.png"), []byte("<svg></svg>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(illDir, "illegal.txt"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	// A hi-res local illustration above the 4 MiB remote cap but within the
	// 8 MiB local cap must load; anything beyond maxLocalCoverBytes is blocked.
	hires := make([]byte, maxCoverBytes+1)
	copy(hires, pngBytes)
	if err := os.WriteFile(filepath.Join(illDir, "hires.png"), hires, 0o644); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, maxLocalCoverBytes+1)
	copy(big, pngBytes)
	if err := os.WriteFile(filepath.Join(illDir, "oversize.png"), big, 0o644); err != nil {
		t.Fatal(err)
	}

	client := newCatalogClient(Options{})
	defer client.close()

	cfg := defaultConfig()
	cfg.IllustrationDir = illDir

	check := func(id, wantPrefix string, wantBytes []byte) {
		t.Helper()
		got := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: id})
		if !strings.HasPrefix(got, wantPrefix) {
			t.Fatalf("id=%q: got %q, want prefix %q", id, got, wantPrefix)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got, wantPrefix))
		if err != nil || !bytes.Equal(raw, wantBytes) {
			t.Fatalf("id=%q: decoded bytes mismatch (err=%v)", id, err)
		}
	}
	check("song.png.id", "data:image/png;base64,", pngBytes)
	check("song_jpg", "data:image/jpeg;base64,", jpgBytes)
	check("song_webp", "data:image/webp;base64,", webpBytes)
	check("Normalized Name", "data:image/png;base64,", pngBytes)
	check("hires", "data:image/png;base64,", hires)

	blocked := []string{
		"",
		".",
		"..",
		"../secret",
		`..\secret`,
		"sub/secret",
		`C:\Windows\win.ini`,
		"/etc/passwd",
		"illegal.txt",
		"fake",
		"oversize",
		"missing",
	}
	for _, id := range blocked {
		if got := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: id}); got != "" {
			t.Fatalf("id=%q: expected empty data URI, got length %d", id, len(got))
		}
	}
}

func TestLoadCoverDataURIRemoteAndSSRF(t *testing.T) {
	pngBytes := makeTestPNG(t)
	var hits atomic.Int32
	var lastPath atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lastPath.Store(r.URL.EscapedPath())
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/ok.png", http.StatusFound)
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("not an image"))
		case "/big":
			big := make([]byte, maxCoverBytes+1)
			copy(big, pngBytes)
			_, _ = w.Write(big)
		case "/404":
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		}
	}))
	defer srv.Close()

	client := newCatalogClient(Options{})
	defer client.close()

	// Blocked when allow_private_url=false.
	cfg := defaultConfig()
	cfg.IllustrationDir = filepath.Join(t.TempDir(), "empty-ill")
	cfg.AllowPrivateURL = false
	if got := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "r1", CoverURL: srv.URL + "/ok.png"}); got != "" || hits.Load() != 0 {
		t.Fatalf("expected loopback CoverURL blocked, got len=%d hits=%d", len(got), hits.Load())
	}

	// Allowed and cached when allow_private_url=true.
	cfg.AllowPrivateURL = true
	got := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "r1", CoverURL: srv.URL + "/ok.png"})
	if !strings.HasPrefix(got, "data:image/png;base64,") || hits.Load() != 1 {
		t.Fatalf("expected remote CoverURL data URI (hits=1), got len=%d hits=%d", len(got), hits.Load())
	}
	cached := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "r1", CoverURL: srv.URL + "/ok.png"})
	if cached != got || hits.Load() != 1 {
		t.Fatalf("expected cached remote cover (hits=1), got hits=%d", hits.Load())
	}

	// Cache isolation when disabling allow_private_url.
	cfg.AllowPrivateURL = false
	if blocked := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "r1", CoverURL: srv.URL + "/ok.png"}); blocked != "" || hits.Load() != 1 {
		t.Fatalf("expected private remote cover cache isolated, got len=%d hits=%d", len(blocked), hits.Load())
	}

	// Template with {id} escapes path characters.
	cfg.AllowPrivateURL = true
	cfg.IllustrationURLTemplate = srv.URL + "/covers/{id}.png"
	if got := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "Song A/B"}); !strings.HasPrefix(got, "data:image/png;base64,") {
		t.Fatalf("expected template cover load to succeed, got %q", got)
	}
	if p, _ := lastPath.Load().(string); p != "/covers/Song%20A%2FB.png" {
		t.Fatalf("expected escaped template path /covers/Song%%20A%%2FB.png, got %q", p)
	}

	// Local illustration takes priority over remote CoverURL.
	localDir := filepath.Join(t.TempDir(), "illLow")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "localhit.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	beforeHits := hits.Load()
	cfgLocal := cfg
	cfgLocal.IllustrationDir = localDir
	if got := client.LoadCoverDataURI(context.Background(), cfgLocal, Song{ID: "localhit", CoverURL: srv.URL + "/ok.png"}); !strings.HasPrefix(got, "data:image/png;base64,") || hits.Load() != beforeHits {
		t.Fatalf("expected local illustration to bypass remote fetch, hits before=%d after=%d", beforeHits, hits.Load())
	}

	// Invalid scheme, redirect, non-image, 404, oversize all return empty silently when no template is configured.
	cfg.IllustrationURLTemplate = ""
	for _, bad := range []string{"file:///etc/passwd", srv.URL + "/redirect", srv.URL + "/text", srv.URL + "/big", srv.URL + "/404"} {
		if got := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "bad", CoverURL: bad}); got != "" {
			t.Fatalf("bad cover URL %q: expected empty string, got len=%d", bad, len(got))
		}
	}
	// Invalid scheme in template is also rejected.
	cfg.IllustrationURLTemplate = "file:///tmp/{id}.png"
	if got := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "bad"}); got != "" {
		t.Fatalf("bad cover template: expected empty string, got len=%d", len(got))
	}
}

func TestLoadLocalCatalogInfoListAndNotesInfo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "info")
	writeSynthLocalCatalog(t, dir,
		strings.Join([]string{
			"id,song,composer,illustrator,EZ,HD,IN,AT",
			"synth.one,Synth One,CompA,IllA,CE,CH,CI,CA",
			"synth.two,Synth Two,CompB,IllB,CE2,CH2,CI2,",
		}, "\n"),
		strings.Join([]string{
			"id,EZ,HD,IN,AT",
			"synth.one,5.0,10.0,14.5,16.0",
			"synth.two,4.0,9.0,13.5,",
		}, "\n"),
		"",
	)
	bom := "\xEF\xBB\xBF"
	infoList := bom + `{
		"synth.one": {"bpm": "172", "length": "2:15", "chapter": "Chapter 1"},
		"synth.two": {"bpm": "--", "length": "1:50", "chapter": "--"}
	}`
	notesInfo := bom + `{
		"synth.one": {
			"EZ": {"m": 140, "d": [], "t": [50, 40, 30, 20]},
			"HD": 520,
			"IN": {"tap": 400, "drag": 150, "hold": 80, "flick": 70},
			"AT": {"m": 172, "d": [], "t": [0, 0, 0, 0]}
		},
		"synth.two": {
			"IN": {"t": [200, 100, 50, 25]}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "infolist.json"), []byte(infoList), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notesInfo.json"), []byte(notesInfo), 0o644); err != nil {
		t.Fatal(err)
	}

	client := newCatalogClient(Options{})
	defer client.close()

	cfg := defaultConfig()
	cfg.LocalDataDir = dir
	res := client.load(context.Background(), cfg)
	if res.FromFallback || len(res.Songs) != 2 {
		t.Fatalf("unexpected load result: fallback=%v len=%d", res.FromFallback, len(res.Songs))
	}
	one := res.Songs[0]
	if one.BPM != "172" || one.Chapter != "Chapter 1" {
		t.Fatalf("synth.one extra metadata = bpm=%q chapter=%q, want 172 / Chapter 1", one.BPM, one.Chapter)
	}
	if one.Charts["EZ"].Notes != 140 || one.Charts["HD"].Notes != 520 || one.Charts["IN"].Notes != 700 || one.Charts["AT"].Notes != 0 {
		t.Fatalf("synth.one notes = %+v, want EZ=140 HD=520 IN=700 AT=0", one.Charts)
	}
	two := res.Songs[1]
	if two.BPM != "" || two.Chapter != "" {
		t.Fatalf("expected '--' normalized to empty, got bpm=%q chapter=%q", two.BPM, two.Chapter)
	}
	if two.Charts["IN"].Notes != 375 || two.Charts["EZ"].Notes != 0 {
		t.Fatalf("synth.two notes = %+v, want IN=375 EZ=0", two.Charts)
	}

	// Updating infolist.json / notesInfo.json bumps fingerprint and refreshes cache.
	future := time.Now().Add(5 * time.Second)
	updatedInfoList := `{"synth.one":{"bpm":"180","chapter":"Chapter X"},"synth.two":{"bpm":"150","chapter":"Side"}}`
	updatedNotesInfo := `{"synth.one":{"EZ":{"t":[60,40,30,20]}}}`
	if err := os.WriteFile(filepath.Join(dir, "infolist.json"), []byte(updatedInfoList), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notesInfo.json"), []byte(updatedNotesInfo), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"infolist.json", "notesInfo.json"} {
		if err := os.Chtimes(filepath.Join(dir, name), future, future); err != nil {
			t.Fatal(err)
		}
	}
	refreshed := client.load(context.Background(), cfg)
	if refreshed.FromFallback || refreshed.Songs[0].BPM != "180" || refreshed.Songs[0].Chapter != "Chapter X" || refreshed.Songs[0].Charts["EZ"].Notes != 150 {
		t.Fatalf("expected refreshed infolist/notesInfo values, got %+v", refreshed.Songs[0])
	}

	// Malformed optional JSON files are ignored gracefully without failing local catalog load.
	if err := os.WriteFile(filepath.Join(dir, "infolist.json"), []byte(`{broken`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notesInfo.json"), []byte(`{broken`), 0o644); err != nil {
		t.Fatal(err)
	}
	later := future.Add(5 * time.Second)
	for _, name := range []string{"infolist.json", "notesInfo.json"} {
		if err := os.Chtimes(filepath.Join(dir, name), later, later); err != nil {
			t.Fatal(err)
		}
	}
	resBad := client.load(context.Background(), cfg)
	if resBad.FromFallback || len(resBad.Songs) != 2 || resBad.Songs[0].BPM != "" || resBad.Songs[0].Charts["EZ"].Notes != 0 {
		t.Fatalf("expected graceful degradation on malformed optional JSON, got %+v", resBad)
	}
}
