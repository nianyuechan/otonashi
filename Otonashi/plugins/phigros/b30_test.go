package phigros

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func buildB30SongFixtures(count int) []Song {
	songs := make([]Song, 0, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("b30.song.%02d", i)
		constant := 10.0 + float64(i%8)*0.75
		songs = append(songs, Song{
			ID:       id,
			Title:    fmt.Sprintf("Song %02d", i),
			Charts:   map[string]Chart{"IN": {Constant: constant, Notes: 500, Charter: "Charter"}},
			Composer: "Composer",
		})
	}
	return songs
}

func recordMap(entries map[string][saveLevelCount]saveChartRecord) map[string]*[saveLevelCount]saveChartRecord {
	out := make(map[string]*[saveLevelCount]saveChartRecord, len(entries))
	for id, slots := range entries {
		copySlots := slots
		out[id] = &copySlots
	}
	return out
}

func TestComputeB30RankingAndBoundaries(t *testing.T) {
	t.Run("full 27 plus phi 3", func(t *testing.T) {
		songs := buildB30SongFixtures(40)
		entries := map[string][saveLevelCount]saveChartRecord{}
		wantCharts := make([]expectedChart, 0, 40)
		for i, song := range songs {
			constant := song.Charts["IN"].Constant
			acc := 71.0 + float64(i%20) // 71..90，不产生 100% ACC
			switch {
			case i < 4:
				acc = 100.0 // 四张 100%：Phi 只取定数最高的三张
			case i == 5:
				acc = 65.0 // ACC < 70%：单曲 RKS 为 0
			}
			var slots [saveLevelCount]saveChartRecord
			slots[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 900000, Acc: acc, FC: acc >= 100}
			entries[song.ID] = slots
			wantCharts = append(wantCharts, expectedChart{constant: constant, acc: acc})
		}
		result := computeB30(recordMap(entries), songs)
		wantTotal, wantP3, wantB27 := expectedB30(wantCharts)
		if math.Abs(result.TotalRKS-wantTotal) > 1e-9 || math.Abs(result.P3Mean-wantP3) > 1e-9 || math.Abs(result.B27Mean-wantB27) > 1e-9 {
			t.Fatalf("rks = %.10f/%.10f/%.10f, want %.10f/%.10f/%.10f", result.TotalRKS, result.P3Mean, result.B27Mean, wantTotal, wantP3, wantB27)
		}
		if len(result.Phi) != 3 || len(result.Best) != 27 || result.RecordCount != 40 {
			t.Fatalf("sizes phi=%d best=%d count=%d", len(result.Phi), len(result.Best), result.RecordCount)
		}
		// Phi: top 3 by constant among the 4 full-acc charts (10.75/11.5/12.25).
		if result.Phi[0].Constant != 12.25 || result.Phi[1].Constant != 11.5 || result.Phi[2].Constant != 10.75 {
			t.Fatalf("phi constants = %v/%v/%v", result.Phi[0].Constant, result.Phi[1].Constant, result.Phi[2].Constant)
		}
		for i := 1; i < len(result.Best); i++ {
			if result.Best[i].RKS > result.Best[i-1].RKS+1e-12 {
				t.Fatalf("best not sorted at %d: %v > %v", i, result.Best[i].RKS, result.Best[i-1].RKS)
			}
		}
		zero := saveChartRecord{Level: saveLevelIN, Score: 900000, Acc: 65.0}
		if rks := expectedChartRKS(expectedChart{constant: songs[5].Charts["IN"].Constant, acc: zero.Acc}); rks != 0 {
			t.Fatalf("acc<70 expected rks 0, got %v", rks)
		}
		for _, entry := range result.Best {
			if entry.Acc < minScoreACC && entry.RKS != 0 {
				t.Fatalf("acc<70 entry must have rks 0: %+v", entry)
			}
		}
	})

	t.Run("insufficient phi and records", func(t *testing.T) {
		songs := []Song{
			{ID: "s1", Title: "Song 1", Charts: map[string]Chart{"IN": {Constant: 15.0}}},
			{ID: "s2", Title: "Song 2", Charts: map[string]Chart{"IN": {Constant: 12.0}}},
			{ID: "s3", Title: "Song 3", Charts: map[string]Chart{"IN": {Constant: 10.0}}},
			{ID: "s4", Title: "Song 4", Charts: map[string]Chart{"IN": {Constant: 9.0}}},
			{ID: "s5", Title: "Song 5", Charts: map[string]Chart{"IN": {Constant: 8.0}}},
		}
		var slots1, slots2, slots3, slots4, slots5 [saveLevelCount]saveChartRecord
		slots1[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 1000000, Acc: 100.0, FC: true}
		slots2[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 990000, Acc: 99.0}
		slots3[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 950000, Acc: 95.0}
		slots4[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 600000, Acc: 60.0}
		slots5[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 800000, Acc: 80.0}
		entries := map[string]*[saveLevelCount]saveChartRecord{
			"s1": &slots1, "s2": &slots2, "s3": &slots3, "s4": &slots4, "s5": &slots5,
		}
		result := computeB30(entries, songs)
		if len(result.Phi) != 1 || result.Phi[0].Constant != 15.0 || result.Phi[0].Grade != "φ" || !result.Phi[0].FC {
			t.Fatalf("phi = %+v", result.Phi)
		}
		if len(result.Best) != 5 || result.RecordCount != 5 {
			t.Fatalf("best=%d count=%d", len(result.Best), result.RecordCount)
		}
		rks2 := 12.0 * ((99.0 - 55.0) / 45.0) * ((99.0 - 55.0) / 45.0)
		rks3 := 10.0 * ((95.0 - 55.0) / 45.0) * ((95.0 - 55.0) / 45.0)
		rks5 := 8.0 * ((80.0 - 55.0) / 45.0) * ((80.0 - 55.0) / 45.0)
		sumPhi := 15.0
		sumBest := 15.0 + rks2 + rks3 + 0.0 + rks5
		// 分母固定为 30 / 3 / 27：缺失槽位计 0。
		if math.Abs(result.P3Mean-sumPhi/3.0) > 1e-9 || math.Abs(result.B27Mean-sumBest/27.0) > 1e-9 {
			t.Fatalf("means = %v/%v, want %v/%v", result.P3Mean, result.B27Mean, sumPhi/3.0, sumBest/27.0)
		}
		if math.Abs(result.TotalRKS-(sumPhi+sumBest)/30.0) > 1e-9 {
			t.Fatalf("total = %v, want %v", result.TotalRKS, (sumPhi+sumBest)/30.0)
		}
		// ACC < 70% sorts last with rks 0 and grade F.
		last := result.Best[len(result.Best)-1]
		if last.SongID != "s4" || last.RKS != 0 || last.Grade != "F" {
			t.Fatalf("lowest entry = %+v", last)
		}
	})

	t.Run("unknown song and deterministic tie-break", func(t *testing.T) {
		songs := []Song{
			{ID: "tie.b", Title: "Tie B", Charts: map[string]Chart{"HD": {Constant: 12.0}}},
			{ID: "tie.a", Title: "Tie A", Charts: map[string]Chart{"HD": {Constant: 12.0}}},
		}
		var tieA, tieB, ghost, emptyScore [saveLevelCount]saveChartRecord
		tieA[saveLevelHD] = saveChartRecord{Level: saveLevelHD, Score: 980000, Acc: 98.0}
		tieB[saveLevelHD] = saveChartRecord{Level: saveLevelHD, Score: 980000, Acc: 98.0}
		ghost[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 900000, Acc: 90.0}
		emptyScore[saveLevelAT] = saveChartRecord{Level: saveLevelAT, Score: 0, Acc: 0}
		entries := map[string]*[saveLevelCount]saveChartRecord{
			"tie.a": &tieA, "tie.b": &tieB, "ghost.song": &ghost, "zero.score": &emptyScore,
		}
		result := computeB30(entries, songs)
		if len(result.Best) != 3 || result.RecordCount != 3 {
			t.Fatalf("best=%d count=%d (zero-score slots must be ignored)", len(result.Best), result.RecordCount)
		}
		if result.Best[0].SongID != "tie.a" || result.Best[1].SongID != "tie.b" {
			t.Fatalf("tie-break order = %s, %s", result.Best[0].SongID, result.Best[1].SongID)
		}
		if result.Best[0].Title != "Tie A" {
			t.Fatalf("catalog title not applied: %+v", result.Best[0])
		}
		ghostEntry := result.Best[2]
		if ghostEntry.SongID != "ghost.song" || ghostEntry.Title != "ghost.song" || ghostEntry.RKS != 0 || ghostEntry.Constant != 0 {
			t.Fatalf("unknown song entry = %+v", ghostEntry)
		}
	})
}

func TestChallengeModeRankFormatting(t *testing.T) {
	cases := map[int]string{
		0:   "未挑战",
		101: "绿 1",
		205: "蓝 5",
		345: "红 45",
		451: "金 51",
		551: "彩 51",
		651: "段位 651",
	}
	for rank, want := range cases {
		if got := formatChallengeModeRank(rank); got != want {
			t.Fatalf("rank %d = %q, want %q", rank, got, want)
		}
	}
}

func TestLowResCoverPrefersIllLowAndSongCardStaysHiRes(t *testing.T) {
	root := t.TempDir()
	lowDir := filepath.Join(root, "data", "phigros", "illLow")
	highDir := filepath.Join(root, "data", "phigros", "ill")
	for _, dir := range []string{lowDir, highDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	lowPNG := testPNG(t)
	highPNG := makeTestPNG(t)
	if err := os.WriteFile(filepath.Join(lowDir, "both.song.png"), lowPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(highDir, "both.song.png"), highPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(highDir, "hi.only.png"), highPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	client := newCatalogClient(Options{})
	defer client.close()
	cfg := defaultConfig()

	low := client.LoadLowResCoverDataURI(cfg, "both.song")
	if !strings.HasPrefix(low, "data:image/png;base64,") {
		t.Fatalf("low-res cover = %q", low)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(low, "data:image/png;base64,"))
	if err != nil || string(decoded) != string(lowPNG) {
		t.Fatalf("expected illLow bytes for B30, got %d bytes (err=%v)", len(decoded), err)
	}
	fallback := client.LoadLowResCoverDataURI(cfg, "hi.only")
	decodedFallback, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(fallback, "data:image/png;base64,"))
	if err != nil || string(decodedFallback) != string(highPNG) {
		t.Fatalf("expected hi-res fallback when illLow misses, got %d bytes (err=%v)", len(decodedFallback), err)
	}
	if missing := client.LoadLowResCoverDataURI(cfg, "missing.song"); missing != "" {
		t.Fatalf("missing song should return empty, got %q", missing)
	}

	// song_card / rand_card still prefer the hi-res ill/ directory.
	hi := client.LoadCoverDataURI(context.Background(), cfg, Song{ID: "both.song"})
	decodedHi, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(hi, "data:image/png;base64,"))
	if err != nil || string(decodedHi) != string(highPNG) {
		t.Fatalf("song card must keep hi-res ill priority, got %d bytes (err=%v)", len(decodedHi), err)
	}
}

func TestB30CardTemplateContract(t *testing.T) {
	raw := b30CardHTMLRaw
	assertGlassCardTemplateContract(t, "b30_card.html", raw)
	for _, required := range []string{
		"overflow: hidden;",
		"filter: blur(22px) saturate(1.12);",
		"transform: scale(1.08);",
		"rgba(14, 18, 42, .56) 0%, rgba(12, 16, 38, .62) 55%, rgba(14, 18, 42, .68) 100%",
		"grid-template-columns: repeat(3, minmax(0, 1fr));",
		`<img class="entry-img" src="{{.CoverURI}}" alt="{{.Title}}" />`,
		"PHI 3",
		"BEST 27",
		"PHIGROS · B30",
		`class="footer" id="ready"`,
		`{{if .Placeholder}}`,
		"{{range .Phi}}",
		"{{range .Best}}",
		".footer span { transform: none; }",
	} {
		if !strings.Contains(raw, required) {
			t.Fatalf("b30_card.html missing %q", required)
		}
	}
	for _, banned := range []string{"<script", "<link", "http://", "https://", "ZgotmplZ", "oto-card"} {
		if strings.Contains(raw, banned) {
			t.Fatalf("b30_card.html contains forbidden %q", banned)
		}
	}
}

// b30TestRig spins up a fake cloud server plus a plugin bound to dataset A.
type b30TestRig struct {
	instance *plugin
	renderer *fakeRenderer
	server   *fakeCloudServer
	store    *memoryKVStore
	cfg      staticConfig
}

func newB30Rig(t *testing.T, renderer *fakeRenderer) *b30TestRig {
	t.Helper()
	server, ts := newFakeCloudServer(t)
	server.sessionToken = testSessionToken
	server.setSave(datasetSaveA(t), buildTestSummaryBase64(2, 345, 2.8, "avatar.png"), "2026-12-20T12:00:00.000Z")
	options := Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Now:           func() time.Time { return fixedSaveNow },
	}
	if renderer != nil {
		options.Renderer = renderer
	}
	instance := NewWithOptions(options).(*plugin)
	store := newMemoryKVStore()
	cfg := newSaveTestCatalogConfig(t)
	if res, err := instance.handle(context.Background(), newSaveTestContext(&fakeSender{}, renderer, cfg, store, "#phi绑定 "+testSessionToken)); err != nil || res != sdk.Stop {
		t.Fatalf("rig bind res=%v err=%v", res, err)
	}
	return &b30TestRig{instance: instance, renderer: renderer, server: server, store: store, cfg: cfg}
}

func datasetAExpectedCharts() []expectedChart {
	return []expectedChart{
		{15.0, 100.0}, {16.0, 99.0}, {15.0, 100.0}, {15.6, 99.0}, {12.0, 95.0}, {11.0, 60.0},
	}
}

func TestB30CardRenderAndCovers(t *testing.T) {
	// Provide low-res covers for two songs in the current working directory.
	root := t.TempDir()
	coverDir := filepath.Join(root, "data", "phigros", "illLow")
	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"t.alpha.png", "t.beta.png"} {
		if err := os.WriteFile(filepath.Join(coverDir, name), testPNG(t), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)

	renderer := newFakeRenderer(t)
	rig := newB30Rig(t, renderer)
	wantTotal, wantP3, wantB27 := expectedB30(datasetAExpectedCharts())

	sender := &fakeSender{}
	if res, err := rig.instance.handle(context.Background(), newSaveTestContext(sender, nil, rig.cfg, rig.store, "#phi b30")); err != nil || res != sdk.Stop {
		t.Fatalf("b30 res=%v err=%v", res, err)
	}
	if renderer.callCount() != 1 || sender.imageCount() != 1 || len(sender.texts()) != 0 {
		t.Fatalf("b30 render calls=%d images=%d texts=%v", renderer.callCount(), sender.imageCount(), sender.texts())
	}
	req := renderer.lastRequest()
	if req.Options.CaptureSelector != ".poster-frame" || req.Options.WaitSelector != "#ready" || !req.Options.OmitBackground || req.Options.Width != 760 || req.Options.DeviceScaleFactor != 2 {
		t.Fatalf("b30 render options = %+v", req.Options)
	}
	html := req.HTML
	for _, banned := range []string{"{{.PosterCSS}}", "{{.BackgroundCSS}}", "http://", "https://", "<link", "<script", "ZgotmplZ", "oto-card"} {
		if strings.Contains(html, banned) {
			t.Fatalf("b30 HTML contains forbidden %q", banned)
		}
	}
	for _, want := range []string{
		"Test Player",
		fmt.Sprintf("%.4f", wantTotal),
		fmt.Sprintf("%.4f", wantP3),
		fmt.Sprintf("%.4f", wantB27),
		"红 45",
		"Data 12345 KB",
		"2026-12-20",
		"PHIGROS · B30",
		"PHI 3",
		"BEST 27",
		">φ1<", ">φ2<", ">φ3<",
		">B1<", ">B6<",
		`<img class="entry-img" src="data:image/png;base64,`,
		"NO ART",
		"Alpha Track",
		"100.00%",
		"99.00%",
		"60.00%",
		"grade-badge grade-phi",
		"grade-badge grade-f",
		"diff-chip diff-in",
		"diff-chip diff-at",
		"fc-tag",
		"PHIGROS · B30</span>",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("b30 HTML missing %q", want)
		}
	}
	if strings.Contains(html, ">φ4<") || strings.Contains(html, ">B7<") {
		t.Fatal("b30 HTML rendered slots beyond the available data")
	}
	if strings.Contains(html, ">φ3<") && !strings.Contains(html, "暂无 100% ACC 成绩") {
		t.Fatal("third phi slot should render the empty placeholder")
	}
}

func TestB30FallbackPlainTextAndAliases(t *testing.T) {
	wantTotal, wantP3, wantB27 := expectedB30(datasetAExpectedCharts())

	for _, alias := range []string{"#phi b30", "#phi b19", "#phi查分", "#phi rks"} {
		t.Run(alias+" nil renderer", func(t *testing.T) {
			rig := newB30Rig(t, nil)
			sender := &fakeSender{}
			if res, err := rig.instance.handle(context.Background(), newSaveTestContext(sender, nil, rig.cfg, rig.store, alias)); err != nil || res != sdk.Stop {
				t.Fatalf("res=%v err=%v", res, err)
			}
			if sender.imageCount() != 0 || len(sender.texts()) != 1 {
				t.Fatalf("fallback images=%d texts=%v", sender.imageCount(), sender.texts())
			}
			plain := sender.texts()[0]
			for _, want := range []string{
				"Phigros B30 查分",
				fmt.Sprintf("总 RKS：%.4f", wantTotal),
				fmt.Sprintf("P3 均值：%.4f · B27 均值：%.4f", wantP3, wantB27),
				"红 45",
				"Data：12345 KB",
				"φ1. [IN 15.0] Alpha Track — 100.00% · 15.0000（φ/FC）",
				"B1. [AT 16.0] Alpha Track — 99.00% · 15.2968（V）",
				"B5. [IN 12.0] Delta Track — 95.00% · 9.4815（S/FC）",
				"B6. [IN 11.0] Omega Track — 60.00% · 0.0000（F）",
				"前 6 条，共 6 条",
			} {
				if !strings.Contains(plain, want) {
					t.Fatalf("fallback text missing %q:\n%s", want, plain)
				}
			}
		})
	}

	// Render error also degrades to plain text.
	failRenderer := newFakeRenderer(t)
	failRenderer.err = errors.New("render boom")
	rig := newB30Rig(t, failRenderer)
	sender := &fakeSender{}
	if res, err := rig.instance.handle(context.Background(), newSaveTestContext(sender, nil, rig.cfg, rig.store, "#phi b30")); err != nil || res != sdk.Stop {
		t.Fatalf("render-error res=%v err=%v", res, err)
	}
	if sender.imageCount() != 0 || len(sender.texts()) != 1 || !strings.Contains(sender.texts()[0], "Phigros B30 查分") {
		t.Fatalf("render-error fallback images=%d texts=%v", sender.imageCount(), sender.texts())
	}
}

func TestB30PlainTextLimitsTopTen(t *testing.T) {
	// 5 catalog songs x EZ/HD/IN/AT -> 12 scored records across songs.
	spec := testSaveSpec{ChallengeRank: 0, Data: 100, Songs: []testSongSpec{
		{ID: "t.alpha", Charts: []testChart{
			{Level: saveLevelEZ, Score: 900000, Acc: 90.0},
			{Level: saveLevelHD, Score: 920000, Acc: 92.0},
			{Level: saveLevelIN, Score: 1000000, Acc: 100.0, FC: true},
			{Level: saveLevelAT, Score: 990000, Acc: 99.0},
		}},
		{ID: "t.beta", Charts: []testChart{
			{Level: saveLevelEZ, Score: 900000, Acc: 90.0},
			{Level: saveLevelHD, Score: 920000, Acc: 92.0},
			{Level: saveLevelIN, Score: 980000, Acc: 98.0},
			{Level: saveLevelAT, Score: 950000, Acc: 95.0},
		}},
		{ID: "t.gamma", Charts: []testChart{
			{Level: saveLevelEZ, Score: 900000, Acc: 90.0},
			{Level: saveLevelIN, Score: 960000, Acc: 96.0},
			{Level: saveLevelAT, Score: 940000, Acc: 94.0},
		}},
		{ID: "t.delta", Charts: []testChart{
			{Level: saveLevelIN, Score: 900000, Acc: 88.0},
		}},
	}}
	server, ts := newFakeCloudServer(t)
	server.sessionToken = testSessionToken
	server.setSave(buildTestSaveZip(t, spec), buildTestSummaryBase64(2, 0, 1.0, "a.png"), "2026-12-20T12:00:00.000Z")
	instance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	store := newMemoryKVStore()
	cfg := newSaveTestCatalogConfig(t)
	if res, err := instance.handle(context.Background(), newSaveTestContext(&fakeSender{}, nil, cfg, store, "#phi绑定 "+testSessionToken)); err != nil || res != sdk.Stop {
		t.Fatalf("bind res=%v err=%v", res, err)
	}
	sender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender, nil, cfg, store, "#phi b30")); err != nil || res != sdk.Stop {
		t.Fatalf("b30 res=%v err=%v", res, err)
	}
	plain := sender.texts()[0]
	if !strings.Contains(plain, "前 10 条，共 12 条") {
		t.Fatalf("plain text should cap at top 10: %q", plain)
	}
	if !strings.Contains(plain, "B1. ") || !strings.Contains(plain, "B10. ") || strings.Contains(plain, "B11. ") {
		t.Fatalf("plain text top-10 boundary wrong:\n%s", plain)
	}
	if !strings.Contains(plain, "挑战模式：未挑战") {
		t.Fatalf("challenge rank 0 should display 未挑战: %q", plain)
	}
}

func TestB30RequiresBindingAndStore(t *testing.T) {
	cfg := newSaveTestCatalogConfig(t)
	instance := NewWithOptions(Options{}).(*plugin)

	// Store missing.
	sender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender, nil, cfg, nil, "#phi b30")); err != nil || res != sdk.Stop {
		t.Fatalf("nil store res=%v err=%v", res, err)
	}
	if !strings.Contains(sender.texts()[0], "存储") {
		t.Fatalf("nil store reply = %q", sender.texts()[0])
	}

	// Store present but no binding.
	store := newMemoryKVStore()
	sender2 := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender2, nil, cfg, store, "#phi b30")); err != nil || res != sdk.Stop {
		t.Fatalf("unbound res=%v err=%v", res, err)
	}
	if !strings.Contains(sender2.texts()[0], "尚未绑定") {
		t.Fatalf("unbound reply = %q", sender2.texts()[0])
	}

	// Store error surfaces a friendly message.
	store.delErr = errors.New("disk full")
	sender3 := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender3, nil, cfg, store, "#phi解绑")); err != nil || res != sdk.Stop {
		t.Fatalf("store error res=%v err=%v", res, err)
	}
	if !strings.Contains(sender3.texts()[0], "解绑失败") {
		t.Fatalf("store error reply = %q", sender3.texts()[0])
	}
}

func TestHelpMentionsPhase2Commands(t *testing.T) {
	for _, want := range []string{"#phi绑定", "#phi解绑", "#phi更新", "#phi b30", "阶段 3", "#phi单曲", "#phi猜曲绘", "#phi开字母"} {
		if !strings.Contains(helpText, want) {
			t.Fatalf("helpText missing %q", want)
		}
	}
	data := newHelpCardData("")
	commands := map[string]bool{}
	for _, group := range data.Groups {
		for _, item := range group.Items {
			commands[item.Command] = true
		}
	}
	if len(data.Groups) < 3 || data.Subtitle == "" || data.Height <= 0 {
		t.Fatalf("help card data = groups %d subtitle %q height %d", len(data.Groups), data.Subtitle, data.Height)
	}
	for _, wantCommand := range []string{
		"#phi绑定 <sessionToken> / #phi bind <sessionToken>",
		"#phi解绑 / #phi unbind",
		"#phi更新 / #phi update",
		"#phi b30 / #phi b19 / #phi查分 / #phi rks",
	} {
		if !commands[wantCommand] {
			t.Fatalf("help card missing command row %q", wantCommand)
		}
	}
	if _, err := json.Marshal(data); err != nil {
		t.Fatalf("help card data not serialisable: %v", err)
	}
}

func TestB30ZeroSuffixSongKeysMatchCatalogAndCover(t *testing.T) {
	root := t.TempDir()
	coverDir := filepath.Join(root, "data", "phigros", "illLow")
	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coverDir, "t.alpha.png"), testPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	// computeB30 normalizes raw ".0"-suffixed keys defensively.
	var slots [saveLevelCount]saveChartRecord
	slots[saveLevelIN] = saveChartRecord{Level: saveLevelIN, Score: 1000000, Acc: 100.0, FC: true}
	songs := []Song{{ID: "t.alpha", Title: "Alpha Track", Charts: map[string]Chart{"IN": {Constant: 15.0}}}}
	result := computeB30(map[string]*[saveLevelCount]saveChartRecord{"t.alpha.0": &slots}, songs)
	if len(result.Phi) != 1 || result.Phi[0].SongID != "t.alpha" || result.Phi[0].Title != "Alpha Track" || result.Phi[0].Constant != 15.0 {
		t.Fatalf("computeB30 .0 normalization = %+v", result.Phi)
	}
	if math.Abs(result.TotalRKS-(15.0+15.0)/30.0) > 1e-9 {
		t.Fatalf("total = %v, want %v", result.TotalRKS, (15.0+15.0)/30.0)
	}

	// Full command flow: real-style ".0" keys resolve catalog titles,
	// constants and the illLow cover.
	zipBytes := buildTestSaveZip(t, testSaveSpec{
		ChallengeRank: 205,
		Data:          0,
		Songs: []testSongSpec{
			{ID: "t.alpha.0", Charts: []testChart{
				{Level: saveLevelIN, Score: 1000000, Acc: 100.0, FC: true},
				{Level: saveLevelAT, Score: 990000, Acc: 99.0},
			}},
			{ID: "t.beta.0", Charts: []testChart{{Level: saveLevelAT, Score: 990000, Acc: 98.0}}},
		},
	})
	server, ts := newFakeCloudServer(t)
	server.sessionToken = testSessionToken
	server.setSave(zipBytes, buildTestSummaryBase64(2, 205, 4.0, "a.png"), "2026-12-20T12:00:00.000Z")
	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Renderer:      renderer,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	store := newMemoryKVStore()
	cfg := newSaveTestCatalogConfig(t)
	if res, err := instance.handle(context.Background(), newSaveTestContext(&fakeSender{}, renderer, cfg, store, "#phi绑定 "+testSessionToken)); err != nil || res != sdk.Stop {
		t.Fatalf("bind res=%v err=%v", res, err)
	}
	sender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender, nil, cfg, store, "#phi b30")); err != nil || res != sdk.Stop {
		t.Fatalf("b30 res=%v err=%v", res, err)
	}
	html := renderer.lastRequest().HTML
	for _, want := range []string{
		"Alpha Track",
		"Beta Track",
		"IN 15.0",
		`<img class="entry-img" src="data:image/png;base64,`,
		"蓝 5",
		"Data 0 KB",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("b30 HTML missing %q (title/constant/cover from .0 key mapping)", want)
		}
	}
	if strings.Contains(html, "t.alpha.0") || strings.Contains(html, "t.beta.0") {
		t.Fatal("b30 HTML leaked raw .0 song keys")
	}
}
