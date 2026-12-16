package party

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type partySmokeOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
	OmitBackground    bool    `json:"omit_background,omitempty"`
	CaptureSelector   string  `json:"capture_selector,omitempty"`
}

type partySmokeRequest struct {
	HTML    string            `json:"html"`
	Options partySmokeOptions `json:"options"`
}

type partyRenderSmokeCase struct {
	Name    string            `json:"name"`
	Request partySmokeRequest `json:"request"`
}

func partySampleIllustration(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "logier", "assets", "help-main.png"))
	if err != nil || len(data) == 0 {
		t.Fatalf("read sample illustration: %v (%d bytes)", err, len(data))
	}
	return data
}

func partyPaleIllustration(t *testing.T, source []byte) []byte {
	t.Helper()
	decoded, _, err := image.Decode(bytes.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	bounds := decoded.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := decoded.At(x, y).RGBA()
			whiten := func(channel uint32) uint8 {
				value := int(channel>>8)*18/100 + 255*82/100
				if value > 255 {
					value = 255
				}
				return uint8(value)
			}
			out.SetNRGBA(x-bounds.Min.X, y-bounds.Min.Y, color.NRGBA{R: whiten(r), G: whiten(g), B: whiten(b), A: uint8(a >> 8)})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, out); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func partyDataURI(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

func partySmokeFixtureTexts() []string {
	return []string{
		"清晨的海风把窗帘吹得轻轻摆动，Alice opened the old wooden box and found a folded map inside. 地图上画着一座从未见过的灯塔，旁边写着 2026 年的日期。",
		"A paper boat drifted past the quiet harbor while 小满蹲在码头边数着浪花，一下、两下、三下，直到远处的钟楼敲响七下。",
		"星尘落在旧地图上，Map of stars 闪闪发亮，他们沿着溪流走进山谷，听见时钟滴答声 tick tock 从不远处传来。",
		"会说话的猫推开门，purring softly 示意大家跟上它的尾巴，门后是一条铺满萤火虫的森林小径，空气里有淡淡的松木香。",
		"Night fell quickly and the lanterns began to glow 像一串温暖的星星，旅人们围坐在火堆旁交换各自的秘密和干粮。",
		"地下室里摆满了会发光的贝壳，Shells sang a soft song 和着水声，孩子们踮起脚尖，看见墙上映出整片海洋的影子。",
		"他们发现了一台旧唱片机，music floated through the corridor 飘向远方，唱片转得很慢，像在讲述一个被遗忘很久的夏天。",
		"窗外的雨停了，彩虹横跨海面 A rainbow stretched across the bay 美得让人屏息，有人轻声说这一定是灯塔在给他们指路。",
		"时间胶囊里装着一封信，letter to the future 写满了勇气与约定，大家轮流在落款处写下名字，还画了一只歪歪扭扭的小船。",
		"Finally they sealed the map and promised to meet again 明年今天再见，灯塔的光穿过薄雾照在每个人脸上，故事在这里画上逗号。",
	}
}

func buildPartySmokeCases(t *testing.T) []partyRenderSmokeCase {
	t.Helper()
	h := newHarness(t)
	realImage := partySampleIllustration(t)
	heroURI := partyDataURI(realImage)
	paleURI := partyDataURI(partyPaleIllustration(t, realImage))

	capture := func(name, kind string, view cardView, background BackgroundImage) partyRenderSmokeCase {
		t.Helper()
		page, height, ok := h.p.renderCardPage(kind, view, background)
		if !ok || height <= 0 {
			t.Fatalf("%s: renderCardPage failed", name)
		}
		if strings.Contains(page, `style="`) || strings.Contains(page, "<script") {
			t.Fatalf("%s: rendered HTML contains inline style or script", name)
		}
		if strings.Contains(page, "http://") || strings.Contains(page, "https://") || strings.Contains(page, "url(file:") {
			t.Fatalf("%s: rendered HTML contains a network or file URL", name)
		}
		return partyRenderSmokeCase{
			Name: name,
			Request: partySmokeRequest{
				HTML: page,
				Options: partySmokeOptions{
					Width:             cardWidth,
					Height:            height,
					DeviceScaleFactor: cardScale,
					WaitUntil:         sdk.WaitDocumentStable,
					WaitSelector:      "#ready",
					OmitBackground:    true,
					CaptureSelector:   ".card",
				},
			},
		}
	}

	helpView := buildHelpCardView(configFor(nil))
	helpHero := capture("help-hero", "help", helpView, BackgroundImage{URI: heroURI})
	// The view object is reused by the two captures; renderCardPage stamps
	// chrome fields per call, so re-render sequentially is safe.
	helpNoHero := capture("help-nohero", "help", helpView, BackgroundImage{})

	diceNames := []string{"阿甲", "阿乙", "长名字玩家测试", "小丁", "Alice", "张三丰"}
	diceGameFixture := diceGame{Players: []dicePlayer{
		{UserID: 10001, Name: diceNames[0], Dice: [5]int{1, 2, 5, 5, 6}},
		{UserID: 10002, Name: diceNames[1], Dice: [5]int{5, 1, 3, 4, 5}},
		{UserID: 10003, Name: diceNames[2], Dice: [5]int{5, 5, 1, 2, 2}},
		{UserID: 10004, Name: diceNames[3], Dice: [5]int{5, 6, 6, 1, 4}},
		{UserID: 10005, Name: diceNames[4], Dice: [5]int{1, 3, 5, 5, 6}},
		{UserID: 10006, Name: diceNames[5], Dice: [5]int{1, 1, 2, 5, 6}},
	}}
	diceBidFixture := diceBid{Player: 10001, Name: diceNames[0], Count: 8, Face: 5, Pure: true}
	hits, _ := diceHits(diceGameFixture, diceBidFixture)
	bidderWon := hits >= diceBidFixture.Count
	winnerID := int64(10002)
	winnerName := diceNames[1]
	if bidderWon {
		winnerID = 10001
		winnerName = diceNames[0]
	}
	diceView := buildDiceResultView(diceGameFixture, diceBidFixture, hits, bidderWon, winnerID, winnerName, 10002)
	diceCase := capture("dice-6", "dice", diceView, BackgroundImage{URI: heroURI})

	guessScorePlayers := []guessPlayer{
		{UserID: 10001, Name: "阿甲", Score: 7, Correct: 3, Assist: 4},
		{UserID: 10002, Name: "阿乙", Score: 6, Correct: 3, Assist: 3},
		{UserID: 10003, Name: "阿丙", Score: 5, Correct: 2, Assist: 3},
		{UserID: 10004, Name: "超长昵称测试玩家四个字", Score: 4, Correct: 2, Assist: 2},
		{UserID: 10005, Name: "小戊", Score: 3, Correct: 1, Assist: 2},
		{UserID: 10006, Name: "小己", Score: 2, Correct: 1, Assist: 1},
		{UserID: 10007, Name: "小庚", Score: 1, Correct: 0, Assist: 1},
		{UserID: 10008, Name: "小辛", Score: 0, Correct: 0, Assist: 0},
	}
	guessScoreView := buildScoreCardView("你说我猜 · 积分榜", "GUESS PARTY", "完场", "全部题目已完成，看看大家的默契分数。", guessScoreRows(guessGame{Players: guessScorePlayers}))
	guessCase := capture("score-guess", "score", guessScoreView, BackgroundImage{URI: heroURI})

	triviaPlayers := []triviaPlayer{
		{UserID: 10001, Name: "阿甲", Correct: 6},
		{UserID: 10002, Name: "阿乙", Correct: 5},
		{UserID: 10003, Name: "阿丙", Correct: 4, Eliminated: true},
		{UserID: 10004, Name: "阿丁", Correct: 3, Eliminated: true},
		{UserID: 10005, Name: "阿戊", Correct: 3, Eliminated: true},
		{UserID: 10006, Name: "阿己", Correct: 2, Eliminated: true},
		{UserID: 10007, Name: "阿庚", Correct: 2, Eliminated: true},
		{UserID: 10008, Name: "阿辛", Correct: 1, Eliminated: true},
		{UserID: 10009, Name: "阿壬", Correct: 1, Eliminated: true},
		{UserID: 10010, Name: "阿癸", Correct: 0, Eliminated: true},
	}
	triviaGameFixture := triviaGame{Players: triviaPlayers}
	winners := map[int64]bool{10001: true}
	triviaView := buildScoreCardView("一站到底 · 站神战绩", "TRIVIA KING", "站神诞生", "站神：阿甲", triviaResultRows(triviaGameFixture, winners))
	triviaCase := capture("score-trivia", "score", triviaView, BackgroundImage{URI: heroURI})

	storyPlayers := []storyPlayer{
		{UserID: 10001, Name: "阿甲"}, {UserID: 10002, Name: "阿乙"}, {UserID: 10003, Name: "阿丙"},
		{UserID: 10004, Name: "小丁"}, {UserID: 10005, Name: "Alice"}, {UserID: 10006, Name: "张三丰"},
	}
	texts := partySmokeFixtureTexts()
	segments := make([]storySegment, 0, len(texts))
	for index, text := range texts {
		segments = append(segments, storySegment{
			Round: index/len(storyPlayers) + 1, Author: storyPlayers[index%len(storyPlayers)].UserID,
			Name: storyPlayers[index%len(storyPlayers)].Name, Keyword: storyKeywords[index%len(storyKeywords)], Text: text,
		})
	}
	storyGameFixture := storyGame{
		Opening: "雨点敲在车站的玻璃顶上，一只湿漉漉的小狗叼着一封没有署名的信跑了进来。",
		Players: storyPlayers, Segments: segments,
		Keywords: []string{"雨夜车站", "纸飞机", "星尘沙漏", "会说话的猫", "时光邮局", "记忆修理铺", "云端列车", "玻璃瓶里的信", "音乐盒的旋律", "雨后的彩虹"},
	}
	storyView := buildStoryCardView(storyGameFixture)
	storyPale := capture("story-10-pale", "story", storyView, BackgroundImage{URI: paleURI})
	storyNoHero := capture("story-10-nohero", "story", storyView, BackgroundImage{})

	return []partyRenderSmokeCase{helpHero, helpNoHero, diceCase, guessCase, triviaCase, storyPale, storyNoHero}
}

// TestCaptureRenderRequests exports seven deterministic party card requests for
// offline Chromium rendering and geometry measurement. Set
// PARTY_RENDER_SMOKE_REQUESTS to the output JSON path.
func TestCaptureRenderRequests(t *testing.T) {
	output := os.Getenv("PARTY_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set PARTY_RENDER_SMOKE_REQUESTS to export party card render requests")
	}
	cases := buildPartySmokeCases(t)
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
	t.Logf("captured %d party card render requests at %s", len(cases), output)
}

// TestCompressRenderedEvidenceCards validates the outbound 256 KiB cap against
// PNGs rendered by the env-gated Chromium geometry test. Set
// PARTY_CARD_RENDERED_DIR to the directory holding the rendered PNG files.
func TestCompressRenderedEvidenceCards(t *testing.T) {
	dir := os.Getenv("PARTY_CARD_RENDERED_DIR")
	if dir == "" {
		t.Skip("set PARTY_CARD_RENDERED_DIR to compress rendered party card PNGs")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".png") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		segment, err := pluginkit.CompressCardTo(data, pluginkit.MaxCardBytes)
		if err != nil {
			t.Fatalf("%s: CompressCardTo: %v", entry.Name(), err)
		}
		decoded, format, err := pluginkit.DecodeCardBytes(segment)
		if err != nil {
			t.Fatalf("%s: DecodeCardBytes: %v", entry.Name(), err)
		}
		if len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("%s: outbound %d bytes > %d", entry.Name(), len(decoded), pluginkit.MaxCardBytes)
		}
		if format != "png" && format != "jpeg" {
			t.Fatalf("%s: outbound format = %q", entry.Name(), format)
		}
		checked++
		t.Logf("%s raw=%d outbound=%d format=%s", entry.Name(), len(data), len(decoded), format)
	}
	if checked == 0 {
		t.Fatalf("no rendered PNG files found in %s", dir)
	}
}

func TestSmokeFixtureTextBounds(t *testing.T) {
	for index, text := range partySmokeFixtureTexts() {
		if _, ok := sanitizeStoryText(text); !ok {
			t.Fatalf("smoke story text %d is not a valid 4..160 rune segment (%d runes)", index, len([]rune(text)))
		}
	}
	if got := len(partySmokeFixtureTexts()); got != 10 {
		t.Fatalf("smoke story texts = %d, want 10", got)
	}
}
