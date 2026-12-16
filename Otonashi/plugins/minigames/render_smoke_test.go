package minigames

import (
	"bytes"
	"encoding/json"
	"html/template"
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

type mgSmokeOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
	OmitBackground    bool    `json:"omit_background,omitempty"`
	CaptureSelector   string  `json:"capture_selector,omitempty"`
}

type mgSmokeRequest struct {
	HTML    string         `json:"html"`
	Options mgSmokeOptions `json:"options"`
}

type mgRenderSmokeCase struct {
	Name    string         `json:"name"`
	Request mgSmokeRequest `json:"request"`
}

func mgSampleIllustration(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "logier", "assets", "help-main.png"))
	if err != nil || len(data) == 0 {
		t.Fatalf("read sample illustration: %v (%d bytes)", err, len(data))
	}
	return data
}

func mgPaleIllustration(t *testing.T, source []byte) []byte {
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

func mgSmokeCapture(t *testing.T, name, kind string, view cardView, backgroundURI string) mgRenderSmokeCase {
	t.Helper()
	if cardTemplateErr != nil || cardTemplates == nil || cardTemplates[kind] == nil {
		t.Fatalf("%s: template %s: %v", name, kind, cardTemplateErr)
	}
	chrome := view.chrome()
	chrome.Style = template.CSS(cardStyle)
	chrome.BackgroundURI = backgroundURI
	page, err := cardTemplates[kind].Render(view)
	if err != nil {
		t.Fatalf("%s: render template: %v", name, err)
	}
	if strings.Contains(page, `style="`) || strings.Contains(page, "<script") {
		t.Fatalf("%s: rendered HTML contains inline style or script", name)
	}
	if strings.Contains(page, "http://") || strings.Contains(page, "https://") || strings.Contains(page, "url(file:") {
		t.Fatalf("%s: rendered HTML contains external URL", name)
	}
	return mgRenderSmokeCase{
		Name: name,
		Request: mgSmokeRequest{
			HTML: page,
			Options: mgSmokeOptions{
				Width:             cardWidth,
				Height:            chrome.Height,
				DeviceScaleFactor: cardScale,
				WaitUntil:         sdk.WaitDocumentStable,
				WaitSelector:      "#ready",
				OmitBackground:    true,
				CaptureSelector:   ".card",
			},
		},
	}
}

func buildMGRenderSmokeCases(t *testing.T) []mgRenderSmokeCase {
	t.Helper()
	realImage := mgSampleIllustration(t)
	heroURI := mgDataURI(realImage)
	paleURI := mgDataURI(mgPaleIllustration(t, realImage))

	helpView := buildHelpCardView(Config{Enabled: true, UsePicture: true, RPSEnabled: true, MemoryEnabled: true, BlackjackEnabled: true, SeeColorEnabled: true})
	helpCase := mgSmokeCapture(t, "minigames-help", "help", helpView, "")

	playing := blackjackGame{
		RoundID: "sj-playing", State: "playing", Epoch: 1, Account: mgAccount, Scope: "g:7001", UserID: mgUser,
		Player: []card{bjCard("♥", "10"), bjCard("♦", "7")},
		Dealer: []card{bjCard("♠", "A"), bjCard("♥", "K")},
	}
	playingView := buildBlackjackCardView(playing)
	playingCase := mgSmokeCapture(t, "blackjack-playing-hero", "blackjack", playingView, heroURI)

	settled := blackjackGame{
		RoundID: "sj-settle", State: "finished", Epoch: 2, Account: mgAccount, Scope: "g:7001", UserID: mgUser,
		Player:   []card{bjCard("♥", "10"), bjCard("♦", "9")},
		Dealer:   []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Revealed: true, Result: "player_win",
	}
	settledView := buildBlackjackCardView(settled)
	settleCase := mgSmokeCapture(t, "blackjack-settle-nohero", "blackjack", settledView, "")

	sc2 := seecolorGame{
		RoundID: "sj-sc2", State: "playing", Epoch: 1, Account: mgAccount, Scope: "g:7001", OwnerID: mgUser,
		Level: 1, Side: 2, Base: [3]uint8{92, 156, 204}, Diff: [3]uint8{138, 156, 204}, Target: 2,
		Scores: map[int64]int{mgUser: 4},
	}
	sc2Case := mgSmokeCapture(t, "seecolor-2x2", "seecolor", buildSeeColorCardView(sc2), "")

	sc5 := seecolorGame{
		RoundID: "sj-sc5", State: "playing", Epoch: 4, Account: mgAccount, Scope: "g:7001", OwnerID: mgUser,
		Level: 4, Side: 5, Base: [3]uint8{80, 130, 170}, Diff: [3]uint8{80, 161, 170}, Target: 12,
		Scores: map[int64]int{mgUser: 45},
	}
	sc5Case := mgSmokeCapture(t, "seecolor-5x5", "seecolor", buildSeeColorCardView(sc5), "")

	sc8 := seecolorGame{
		RoundID: "sj-sc8", State: "playing", Epoch: 8, Account: mgAccount, Scope: "g:7001", OwnerID: mgUser,
		Level: 8, Side: 8, Base: [3]uint8{70, 150, 180}, Diff: [3]uint8{84, 150, 180}, Target: 40,
		Scores: map[int64]int{mgUser: 203, mgUser + 1: 64},
	}
	sc8Case := mgSmokeCapture(t, "seecolor-8x8-pale", "seecolor", buildSeeColorCardView(sc8), paleURI)

	sc16 := seecolorGame{
		RoundID: "sj-sc16", State: "playing", Epoch: 15, Account: mgAccount, Scope: "g:7001", OwnerID: mgUser,
		Level: 15, Side: 16, Base: [3]uint8{72, 96, 82}, Diff: [3]uint8{86, 110, 89}, Target: 157,
		Scores: map[int64]int{mgUser: 512},
	}
	sc16Case := mgSmokeCapture(t, "seecolor-16x16-pale", "seecolor", buildSeeColorCardView(sc16), paleURI)

	board := scBoard{
		910001: {Best: 46, Total: 88, Name: "阿甲"},
		910002: {Best: 42, Total: 120, Name: "长名字测试玩家"},
		910003: {Best: 38, Total: 60, Name: "Alice"},
		910004: {Best: 31, Total: 75, Name: "阿尾"},
		910005: {Best: 24, Total: 40, Name: "小戊"},
		910006: {Best: 16, Total: 16},
	}
	boardCase := mgSmokeCapture(t, "seecolor-board-hero", "sc_board", buildSeeColorBoardView(board, 910004), heroURI)

	tablePlaying := blackjackTable{
		RoundID: "mj-table-play", State: "playing", Epoch: 6, Account: mgAccount, GroupID: mgGroup, Host: mgUser,
		Dealer: []card{bjCard("♠", "10"), bjCard("♥", "7")},
		Players: []bjTablePlayer{
			{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♠", "10"), bjCard("♦", "8")}, Status: "stood"},
			{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♥", "9"), bjCard("♣", "8")}, Status: "stood"},
			{UserID: mgUser + 2, Name: "阿丙", Cards: []card{bjCard("♦", "9"), bjCard("♣", "6")}, Status: "playing"},
			{UserID: mgUser + 3, Name: "阿丁", Cards: []card{bjCard("♣", "A"), bjCard("♥", "10")}, Status: "blackjack"},
		},
		Turn: 2, Deadline: 1_800_000_000,
	}
	tablePlayingCase := mgSmokeCapture(t, "bj-table-playing-hero", "bj_table", buildBlackjackTableView(tablePlaying), heroURI)

	tableSettle := blackjackTable{
		RoundID: "mj-table-six", State: "finished", Epoch: 9, Account: mgAccount, GroupID: mgGroup, Host: mgUser,
		Dealer:   []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Revealed: true, Turn: 5,
		Players: []bjTablePlayer{
			{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♠", "A"), bjCard("♥", "K")}, Status: "blackjack", Result: "blackjack"},
			{UserID: mgUser + 1, Name: "长名字测试玩家", Cards: []card{bjCard("♦", "2"), bjCard("♣", "2"), bjCard("♥", "3"), bjCard("♠", "4"), bjCard("♣", "2")}, Status: "five_dragon", Result: "five_dragon"},
			{UserID: mgUser + 2, Name: "阿丙", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "stood", Result: "player_win"},
			{UserID: mgUser + 3, Name: "阿丁", Cards: []card{bjCard("♠", "10"), bjCard("♣", "7")}, Status: "stood", Result: "push"},
			{UserID: mgUser + 4, Name: "阿戊", Cards: []card{bjCard("♦", "9"), bjCard("♠", "7")}, Status: "stood", Result: "dealer_win"},
			{UserID: mgUser + 5, Name: "阿己", Cards: []card{bjCard("♣", "K"), bjCard("♥", "Q"), bjCard("♦", "5")}, Status: "bust", Result: "dealer_win"},
		},
	}
	tableSettleCase := mgSmokeCapture(t, "bj-table-6-settle-hero", "bj_table", buildBlackjackTableView(tableSettle), heroURI)

	tableNoHero := blackjackTable{
		RoundID: "mj-table-plain", State: "playing", Epoch: 3, Account: mgAccount, GroupID: mgGroup, Host: mgUser,
		Dealer: []card{bjCard("♠", "A"), bjCard("♥", "6")},
		Players: []bjTablePlayer{
			{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♣", "5")}, Status: "playing"},
			{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♦", "9"), bjCard("♠", "3")}, Status: "playing"},
			{UserID: mgUser + 2, Name: "阿丙", Cards: []card{bjCard("♣", "8"), bjCard("♥", "2")}, Status: "playing"},
			{UserID: mgUser + 3, Name: "阿丁", Cards: []card{bjCard("♠", "K"), bjCard("♦", "Q")}, Status: "playing"},
		},
		Turn: 0, Deadline: 1_800_000_000,
	}
	tableNoHeroCase := mgSmokeCapture(t, "bj-table-nohero", "bj_table", buildBlackjackTableView(tableNoHero), "")

	return []mgRenderSmokeCase{
		helpCase, playingCase, settleCase, sc2Case, sc5Case, sc8Case, sc16Case, boardCase,
		tablePlayingCase, tableSettleCase, tableNoHeroCase,
	}
}

// TestCaptureRenderRequests exports eleven deterministic minigames card requests
// for offline Chromium rendering. Set MINIGAMES_RENDER_SMOKE_REQUESTS to the
// output JSON path.
func TestCaptureRenderRequests(t *testing.T) {
	output := os.Getenv("MINIGAMES_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set MINIGAMES_RENDER_SMOKE_REQUESTS to export minigames card render requests")
	}
	cases := buildMGRenderSmokeCases(t)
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
	t.Logf("captured %d minigames render requests at %s", len(cases), output)
}

func TestCompressRenderedEvidenceCards(t *testing.T) {
	dir := os.Getenv("MINIGAMES_CARD_RENDERED_DIR")
	if dir == "" {
		t.Skip("set MINIGAMES_CARD_RENDERED_DIR to compress rendered minigames card PNGs")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	compressedDir := os.Getenv("MINIGAMES_CARD_COMPRESSED_DIR")
	if compressedDir != "" {
		if err := os.MkdirAll(compressedDir, 0o755); err != nil {
			t.Fatal(err)
		}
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
		if len(decoded) > pluginkit.MaxCardBytes || (format != "png" && format != "jpeg") {
			t.Fatalf("%s: outbound %d bytes format=%s", entry.Name(), len(decoded), format)
		}
		if compressedDir != "" {
			ext := ".png"
			if format == "jpeg" {
				ext = ".jpg"
			}
			outName := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())) + ext
			if err := os.WriteFile(filepath.Join(compressedDir, outName), decoded, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		checked++
		t.Logf("%s raw=%d outbound=%d format=%s", entry.Name(), len(data), len(decoded), format)
	}
	if checked == 0 {
		t.Fatalf("no rendered PNG files found in %s", dir)
	}
}
