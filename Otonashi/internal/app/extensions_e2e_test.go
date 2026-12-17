package app

// extensions_e2e_test.go mounts the twelve extension plugins exactly like
// cmd/Otonashi/main.go (Options.ExtraPlugins), then drives real messages through
// the dispatcher, plugin manager, SQLite store and fake OneBot. It proves that
// the control-plane catalogue exposes a valid ConfigSchema for every extension
// and that saving enabled:false layers through the control settings service
// takes effect immediately for both the handlers and the help directories.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/anime"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/bakery"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/gomoku"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/idiom"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/minigames"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/notecard"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/p520"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/party"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/reminder"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rhythmsign"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/texttools"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/whoatme"
)

// animeCalendarTransport keeps the anime extension offline in the app E2E:
// the plugin still targets the fixed production endpoint and uses its real
// parser/card pipeline, while this fake fulfils the single calendar GET.
type animeCalendarTransport struct{}

func (animeCalendarTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.URL.String() != "https://api.bgm.tv/calendar" {
		return nil, fmt.Errorf("unexpected anime request %s %s", req.Method, req.URL.String())
	}
	days := make([]string, 0, 7)
	for id := 1; id <= 7; id++ {
		days = append(days, fmt.Sprintf(`{"weekday":{"id":%d},"items":[{"name":"Anime","name_cn":"通用番剧","rating":{"score":8.0}}]}`, id))
	}
	body := "[" + strings.Join(days, ",") + "]"
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Type": {"application/json; charset=utf-8"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

func extensionE2EPlugins() []sdk.Plugin {
	return []sdk.Plugin{
		gomoku.New(),
		texttools.New(),
		reminder.New(),
		idiom.New(),
		minigames.New(),
		rhythmsign.New(),
		anime.NewWithOptions(anime.Options{HTTPClient: &http.Client{Transport: animeCalendarTransport{}}}),
		notecard.New(),
		bakery.New(),
		party.New(),
		p520.New(),
		whoatme.New(),
	}
}

func extensionE2EEvent(group, user int64, text string) *event.Event {
	return &event.Event{
		SelfID: 10001, PostType: "message", MessageType: "group",
		GroupID: group, UserID: user,
		Message: []message.Segment{message.Text(text)},
	}
}

func writeExtensionE2EConfig(t *testing.T, sqlitePath string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "extensions-e2e.yaml")
	document := fmt.Sprintf(`onebot:
  url: "ws://127.0.0.1:1/"
  access_token: "ext-e2e-token"
storage:
  backend: sqlite
  path: %q
log:
  level: error
plugins:
  masters:
    10001:
      - 900
  settings:
    memes.core:
      defaults:
        enabled: false
`, filepath.ToSlash(sqlitePath))
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("write extensions e2e config: %v", err)
	}
	return path
}

func TestExtensionPluginsControlPlaneHotDisable(t *testing.T) {
	fake := newYenaiFakeOneBot(t, "ext-e2e-token")
	cfg := statsE2EConfig(t)
	cfg.OneBot.AccessToken = "ext-e2e-token"
	cfg.OneBot.URL = fake.wsURL()
	cfg.OneBot.Accounts = []config.OneBotAccount{{SelfID: 10001, URL: fake.wsURL(), AccessToken: "ext-e2e-token"}}
	cfg.Plugins.Masters = map[int64][]int64{10001: {900}}
	cfg.Plugins.Cooldown = 0
	configPath := writeExtensionE2EConfig(t, cfg.Storage.Path)
	application, err := NewWith(cfg, Options{ConfigPath: configPath, ExtraPlugins: extensionE2EPlugins()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	for _, id := range []string{
		"logier.help", "gomoku", "texttools", "reminder", "idiom",
		"minigames", "rhythmsign", "anime", "notecard", "bakery", "party", "p520", "whoatme",
	} {
		waitForRunningPlugin(t, application, id)
	}
	waitForOneBotConnects(t, application)

	// 1. Every extension exposes a valid control-plane ConfigSchema and runs in
	// the explicit extension priority band 40-49.
	extensionIDs := []string{"gomoku", "texttools", "reminder", "idiom", "minigames", "rhythmsign", "anime", "notecard", "bakery", "party", "p520", "whoatme"}
	for _, id := range extensionIDs {
		schema, ok := application.controlCatalog.Schema(id)
		if !ok {
			t.Fatalf("control catalogue has no schema for %s", id)
		}
		if err := schema.Validate(); err != nil {
			t.Fatalf("%s ConfigSchema is invalid: %v", id, err)
		}
		enabled := false
		for _, field := range schema.Fields {
			if field.Key == "enabled" {
				enabled = field.Kind == sdk.ConfigFieldBool && field.Default == true
			}
		}
		if !enabled {
			t.Fatalf("%s schema lacks a bool enabled field defaulting to true", id)
		}
		info, ok := application.plugins.PluginInfoByID(id)
		if !ok || info.Priority < 40 || info.Priority > 49 {
			t.Fatalf("%s plugin info = %+v, want priority 40..49", id, info)
		}
		if id == "party" {
			if info.Priority != 49 {
				t.Fatalf("party priority = %d, want 49", info.Priority)
			}
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range info.Capabilities {
				capabilities[capability] = true
			}
			if len(info.Capabilities) != 3 || !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityRender] || !capabilities[sdk.CapabilityStorage] {
				t.Fatalf("party capabilities = %v, want messages/render/storage", info.Capabilities)
			}
			wantFields := []string{"enabled", "use_picture", "dice_enabled", "guess_enabled", "trivia_enabled", "story_enabled"}
			if len(schema.Fields) != len(wantFields) {
				t.Fatalf("party schema fields = %d, want %d", len(schema.Fields), len(wantFields))
			}
			for index, field := range schema.Fields {
				if field.Key != wantFields[index] || field.Kind != sdk.ConfigFieldBool || field.Default != true || field.Title == "" || field.Description == "" {
					t.Fatalf("party schema field = %+v, want bool default true", field)
				}
			}
		}
		if id == "minigames" {
			if info.Priority != 44 {
				t.Fatalf("minigames priority = %d, want 44", info.Priority)
			}
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range info.Capabilities {
				capabilities[capability] = true
			}
			if len(info.Capabilities) != 3 || !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityRender] || !capabilities[sdk.CapabilityStorage] {
				t.Fatalf("minigames capabilities = %v, want messages/render/storage", info.Capabilities)
			}
			wantFields := []string{"enabled", "use_picture", "rps_enabled", "memory_enabled", "blackjack_enabled", "seecolor_enabled"}
			if len(schema.Fields) != len(wantFields) {
				t.Fatalf("minigames schema fields = %d, want %d", len(schema.Fields), len(wantFields))
			}
			for index, field := range schema.Fields {
				if field.Key != wantFields[index] || field.Kind != sdk.ConfigFieldBool || field.Default != true || field.Title == "" || field.Description == "" {
					t.Fatalf("minigames schema field = %+v, want bool default true", field)
				}
			}
		}
		if id == "anime" {
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range info.Capabilities {
				capabilities[capability] = true
			}
			for _, want := range []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage} {
				if !capabilities[want] {
					t.Fatalf("anime capabilities = %v, missing %q", info.Capabilities, want)
				}
			}
			usePicture := false
			for _, field := range schema.Fields {
				if field.Key == "use_picture" {
					usePicture = field.Kind == sdk.ConfigFieldBool && field.Default == true && field.Title != "" && field.Description != ""
				}
			}
			if !usePicture {
				t.Fatalf("anime schema lacks a valid bool use_picture field: %+v", schema.Fields)
			}
		}
	}

	reply := func(group, user int64, text string) []string {
		t.Helper()
		before := len(fake.sentTexts())
		dispatchAndWait(application, extensionE2EEvent(group, user, text))
		after := fake.sentTexts()
		if before > len(after) {
			t.Fatalf("sent text log shrank")
		}
		return after[before:]
	}
	expectReply := func(group, user int64, text, want string) {
		t.Helper()
		replies := reply(group, user, text)
		if len(replies) == 0 || !strings.Contains(strings.Join(replies, "\n"), want) {
			t.Fatalf("%q in group %d: replies = %q, want %q", text, group, replies, want)
		}
	}
	expectSilent := func(group, user int64, text string) {
		t.Helper()
		if replies := reply(group, user, text); len(replies) != 0 {
			t.Fatalf("disabled %q in group %d still replied: %q", text, group, replies)
		}
	}
	saver := controlSettingsService{app: application}
	save := func(pluginID string, layers pluginconfig.Layers) {
		t.Helper()
		if _, err := saver.Save(context.Background(), pluginID, layers); err != nil {
			t.Fatalf("save %s layers: %v", pluginID, err)
		}
	}

	// 2. Enabled commands answer in the group, and the help directories list
	// every extension group.
	expectReply(700, 4242, "#五子棋", "【五子棋】")
	expectReply(700, 4242, "#文字工具", "【文字工具】")
	expectReply(700, 4242, "#1小时后提醒 开会", "已记下，将在")
	expectReply(700, 4242, "#猜成语", "【表情猜成语】")
	expectReply(700, 4243, "#猜拳", "【猜拳】")
	expectReply(700, 4242, "#pgr今日人品", "【节奏练习签】")
	expectReply(700, 900, "#md 手账测试", "【文字手账】")
	expectReply(700, 4242, "#买面包", "刚出炉的面包")
	expectReply(700, 4242, "#派对帮助", "【派对帮助】")
	expectReply(700, 4242, "谁艾特我", "最近 7 天没人艾特你哦")

	// anime with use_picture switched off still replies with the text calendar
	// through the real control-plane settings save path.
	save("anime", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"use_picture": false}}})
	animeReplies := reply(700, 4242, "#今日番剧")
	animeText := strings.Join(animeReplies, "\n")
	if len(animeReplies) == 0 || !strings.Contains(animeText, "【今日番剧】") || !strings.Contains(animeText, "通用番剧") {
		t.Fatalf("anime use_picture:false reply = %q", animeReplies)
	}

	// party per-game switch + use_picture text fallback through the real control-plane.
	save("party", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"dice_enabled": false, "use_picture": false}}})
	expectSilent(700, 4242, "#发起大话骰")
	expectReply(700, 4242, "#派对帮助", "【派对帮助】")
	expectReply(700, 4242, "#发起故事接龙", "已创建故事接龙大厅")

	// minigames per-game switch: blackjack disabled keeps 猜拳 and 找色差 responsive.
	save("minigames", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"blackjack_enabled": false}}})
	expectSilent(700, 4242, "#21点")
	expectReply(700, 4243, "#猜拳", "【猜拳】")
	expectReply(700, 4242, "#找色差", "需要开启图片卡片且渲染服务可用")

	gamesText := strings.Join(reply(700, 4242, "#游艺帮助"), "\n")
	for _, want := range []string{"游艺帮助", "群聊游艺", "#五子棋", "#猜成语", "#猜拳", "#买面包", "#pgr今日人品", "#派对帮助", "520卡池", "咱俩试试"} {
		if !strings.Contains(gamesText, want) {
			t.Fatalf("#游艺帮助 misses %q: %s", want, gamesText)
		}
	}
	if strings.Contains(gamesText, "#N后提醒") {
		t.Fatalf("#游艺帮助 leaked a tools entry: %s", gamesText)
	}
	memberTools := strings.Join(reply(700, 4242, "#工具帮助"), "\n")
	for _, want := range []string{"工具帮助", "实用扩展", "#N后提醒", "#进制转换", "#今日番剧"} {
		if !strings.Contains(memberTools, want) {
			t.Fatalf("member #工具帮助 misses %q: %s", want, memberTools)
		}
	}
	if strings.Contains(memberTools, "#md") || strings.Contains(memberTools, "#五子棋") {
		t.Fatalf("member #工具帮助 leaked master-only or games entry: %s", memberTools)
	}
	masterTools := strings.Join(reply(700, 900, "#工具帮助"), "\n")
	if !strings.Contains(masterTools, "#md") {
		t.Fatalf("master #工具帮助 lost the master-only #md entry: %s", masterTools)
	}
	mainText := strings.Join(reply(700, 4242, "#音无帮助"), "\n")
	if !strings.Contains(mainText, "#游艺帮助") || !strings.Contains(mainText, "#工具帮助") {
		t.Fatalf("mounted #音无帮助 lost extension directories: %s", mainText)
	}

	// 3. Account+group layered disable (minigames for 10001:700) and group
	// layered disable (texttools for 700) take effect immediately without
	// touching the same account's other group.
	save("minigames", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"enabled": false}}})
	save("texttools", pluginconfig.Layers{Groups: map[string]map[string]any{"700": {"enabled": false}}})

	expectSilent(700, 4244, "#猜拳")
	expectSilent(700, 4242, "#文字工具")
	partialGames := strings.Join(reply(700, 4242, "#游艺帮助"), "\n")
	if !strings.Contains(partialGames, "#五子棋") || strings.Contains(partialGames, "#猜拳") || strings.Contains(partialGames, "#小游戏帮助") {
		t.Fatalf("games scope did not drop disabled minigames: %s", partialGames)
	}
	partialTools := strings.Join(reply(700, 4242, "#工具帮助"), "\n")
	if !strings.Contains(partialTools, "#N后提醒") || strings.Contains(partialTools, "#进制转换") {
		t.Fatalf("tools scope did not drop disabled texttools: %s", partialTools)
	}
	expectReply(701, 4242, "#猜拳", "【猜拳】")
	expectReply(701, 4242, "#文字工具", "【文字工具】")
	otherGames := strings.Join(reply(701, 4242, "#游艺帮助"), "\n")
	if !strings.Contains(otherGames, "#猜拳") {
		t.Fatalf("other group lost enabled minigames: %s", otherGames)
	}
	otherTools := strings.Join(reply(701, 4242, "#工具帮助"), "\n")
	if !strings.Contains(otherTools, "#进制转换") {
		t.Fatalf("other group lost enabled texttools: %s", otherTools)
	}

	// 4. Disabling party removes its #游艺帮助 row immediately and silences party.
	save("party", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"enabled": false}}})
	expectSilent(700, 4242, "#派对帮助")
	expectSilent(700, 4242, "#发起故事接龙")
	withoutParty := strings.Join(reply(700, 4242, "#游艺帮助"), "\n")
	if strings.Contains(withoutParty, "#派对帮助") {
		t.Fatalf("#游艺帮助 still lists disabled party: %s", withoutParty)
	}
	if !strings.Contains(withoutParty, "#五子棋") {
		t.Fatalf("#游艺帮助 lost remaining games after party disable: %s", withoutParty)
	}

	// 5. Disabling all twelve extensions in group 700 silences every command, empties
	// both directories and removes the 游艺/工具 rows from #音无帮助.
	for _, id := range extensionIDs {
		save(id, pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"enabled": false}}})
	}
	expectSilent(700, 4242, "#五子棋")
	expectSilent(700, 4242, "#文字工具")
	expectSilent(700, 4242, "#1小时后提醒 别写入")
	expectSilent(700, 4242, "#猜成语")
	expectSilent(700, 4245, "#猜拳")
	expectSilent(700, 4242, "#pgr今日人品")
	expectSilent(700, 4242, "#今日番剧")
	expectSilent(700, 900, "#md 不应渲染")
	expectSilent(700, 4242, "#买面包")
	expectSilent(700, 4242, "#派对帮助")
	expectSilent(700, 4242, "谁艾特我")

	emptyGames := strings.Join(reply(700, 4242, "#游艺帮助"), "\n")
	if !strings.Contains(emptyGames, "当前没有已运行且启用的功能") {
		t.Fatalf("disabled #游艺帮助 not empty: %s", emptyGames)
	}
	emptyTools := strings.Join(reply(700, 900, "#工具帮助"), "\n")
	if !strings.Contains(emptyTools, "当前没有已运行且启用的功能") {
		t.Fatalf("disabled #工具帮助 not empty: %s", emptyTools)
	}
	quietMain := strings.Join(reply(700, 4242, "#音无帮助"), "\n")
	if strings.Contains(quietMain, "#游艺帮助") || strings.Contains(quietMain, "#工具帮助") {
		t.Fatalf("fully disabled groups still shown in #音无帮助: %s", quietMain)
	}

	// The other group of the same account still has every extension.
	expectReply(701, 4242, "#买面包", "刚出炉的面包")
	expectReply(701, 4242, "#派对帮助", "【派对帮助】")
	stillActive := strings.Join(reply(701, 4242, "#音无帮助"), "\n")
	if !strings.Contains(stillActive, "#游艺帮助") || !strings.Contains(stillActive, "#工具帮助") {
		t.Fatalf("other group lost active extension directories: %s", stillActive)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

type extensionE2ESent struct {
	ID     int64
	Params assemblySendParams
}

func (f *yenaiFakeOneBot) sentMessages() []extensionE2ESent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]extensionE2ESent, 0, len(f.actions))
	for index, action := range f.actions {
		if action.Action != "send_msg" {
			continue
		}
		out = append(out, extensionE2ESent{ID: 900000 + int64(index) + 1, Params: action.Params})
	}
	return out
}

func extensionE2ESegmentsText(segments []assemblySegment) string {
	var builder strings.Builder
	for _, segment := range segments {
		if segment.Type == "text" {
			if value, ok := segment.Data["text"].(string); ok {
				builder.WriteString(value)
			}
		}
	}
	return builder.String()
}

func extensionE2EImageBytes(t *testing.T, segments []assemblySegment) []byte {
	t.Helper()
	for _, segment := range segments {
		if segment.Type != "image" {
			continue
		}
		file, _ := segment.Data["file"].(string)
		if !strings.HasPrefix(file, "base64://") {
			t.Fatalf("image segment is not inline: %q", file)
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "base64://"))
		if err != nil {
			t.Fatalf("decode image segment: %v", err)
		}
		return decoded
	}
	return nil
}

func e2eMustContain(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("text does not contain %q", want)
	}
}

func extensionE2EHasImage(segments []assemblySegment) bool {
	for _, segment := range segments {
		if segment.Type == "image" {
			return true
		}
	}
	return false
}

func TestRhythmsignBakeryUsePictureHotSwitch(t *testing.T) {
	fake := newYenaiFakeOneBot(t, "ext-use-picture-token")
	cfg := statsE2EConfig(t)
	cfg.OneBot.AccessToken = "ext-use-picture-token"
	cfg.OneBot.URL = fake.wsURL()
	cfg.OneBot.Accounts = []config.OneBotAccount{{SelfID: 10001, URL: fake.wsURL(), AccessToken: "ext-use-picture-token"}}
	cfg.Plugins.Masters = map[int64][]int64{10001: {900}}
	cfg.Plugins.Cooldown = 0

	renderPNG := assemblyRenderPNG(t)
	originalBytes := assemblyRenderPNG(t)
	var renderMu sync.Mutex
	renderRequests := 0
	var renderHTML []string
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/render" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		var payload struct {
			HTML    string `json:"html"`
			Options struct {
				Width             int     `json:"width"`
				Height            int     `json:"height"`
				DeviceScaleFactor float64 `json:"device_scale_factor"`
				WaitUntil         string  `json:"wait_until"`
				WaitSelector      string  `json:"wait_selector"`
				OmitBackground    bool    `json:"omit_background"`
				CaptureSelector   string  `json:"capture_selector"`
			} `json:"options"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "decode body", http.StatusBadRequest)
			return
		}
		if payload.Options.Width != 760 || payload.Options.DeviceScaleFactor != 2 || payload.Options.WaitSelector != "#ready" ||
			payload.Options.WaitUntil == "" || !payload.Options.OmitBackground || payload.Options.CaptureSelector != ".card" || payload.Options.Height <= 0 {
			t.Errorf("unexpected render options: %+v", payload.Options)
		}
		renderMu.Lock()
		renderRequests++
		renderHTML = append(renderHTML, payload.HTML)
		renderMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPNG)
	}))
	t.Cleanup(renderServer.Close)
	cfg.Render.URL = renderServer.URL
	cfg.Render.Timeout = 2 * time.Second
	cfg.Render.MaxRetries = 0
	cfg.Render.RetryBackoff = time.Millisecond

	backgroundURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(originalBytes)
	plugins := []sdk.Plugin{
		gomoku.New(), texttools.New(), reminder.New(), idiom.New(), minigames.New(),
		rhythmsign.NewWithOptions(rhythmsign.Options{BackgroundImageWithOrigin: func(context.Context, rhythmsign.BackgroundImageRequest) rhythmsign.BackgroundImage {
			return rhythmsign.BackgroundImage{URI: backgroundURI, Original: originalBytes, OriginalMIME: "image/png"}
		}}),
		anime.NewWithOptions(anime.Options{HTTPClient: &http.Client{Transport: animeCalendarTransport{}}}),
		notecard.New(),
		bakery.NewWithOptions(bakery.Options{BackgroundImageWithOrigin: func(context.Context, bakery.BackgroundImageRequest) bakery.BackgroundImage {
			return bakery.BackgroundImage{URI: backgroundURI, Original: originalBytes, OriginalMIME: "image/png"}
		}}),
		party.New(),
	}
	configPath := writeExtensionE2EConfig(t, cfg.Storage.Path)
	application, err := NewWith(cfg, Options{ConfigPath: configPath, ExtraPlugins: plugins})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	for _, id := range []string{"rhythmsign", "bakery", "party"} {
		waitForRunningPlugin(t, application, id)
	}
	waitForOneBotConnects(t, application)

	beforeCount := func() int {
		return len(fake.sentMessages())
	}
	send := func(group, user int64, text string) []extensionE2ESent {
		t.Helper()
		before := beforeCount()
		dispatchAndWait(application, extensionE2EEvent(group, user, text))
		return fake.sentMessages()[before:]
	}
	quote := func(group, user, target int64, text string) []extensionE2ESent {
		t.Helper()
		before := beforeCount()
		evt := &event.Event{
			SelfID: 10001, PostType: "message", MessageType: "group",
			GroupID: group, UserID: user,
			Message: []message.Segment{message.Reply(target), message.Text(text)},
		}
		dispatchAndWait(application, evt)
		return fake.sentMessages()[before:]
	}
	renderCount := func() int {
		renderMu.Lock()
		defer renderMu.Unlock()
		return renderRequests
	}
	renderedHTML := func() string {
		renderMu.Lock()
		defer renderMu.Unlock()
		return strings.Join(renderHTML, "\n")
	}

	// 1. Default use_picture=true: rhythmsign renders an image and stores origin.
	before := renderCount()
	sent := send(700, 4242, "#pgr今日人品")
	if len(sent) != 1 || !extensionE2EHasImage(sent[0].Params.Message) {
		t.Fatalf("rhythmsign image reply = %+v", sent)
	}
	if renderCount() != before+1 {
		t.Fatalf("rhythmsign render count = %d, want %d", renderCount(), before+1)
	}
	e2eMustContain(t, renderedHTML(), "节奏练习签")
	e2eMustContain(t, renderedHTML(), "RHYTHM FORTUNE")
	rhythmID := sent[0].ID
	originSent := quote(700, 4243, rhythmID, "#查看原图")
	if len(originSent) != 1 {
		t.Fatalf("rhythmsign origin replies = %+v", originSent)
	}
	if got := extensionE2EImageBytes(t, originSent[0].Params.Message); !bytes.Equal(got, originalBytes) {
		t.Fatalf("rhythmsign origin bytes mismatch: %d vs %d", len(got), len(originalBytes))
	}

	// 2. Bakery fast commands stay plain text even with the renderer available.
	before = renderCount()
	buySent := send(700, 4242, "#买面包")
	if len(buySent) != 1 || extensionE2EHasImage(buySent[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(buySent[0].Params.Message), "刚出炉的面包") {
		t.Fatalf("bakery buy reply = %+v", buySent)
	}
	if renderCount() != before {
		t.Fatalf("bakery buy triggered renderer: %d -> %d", before, renderCount())
	}

	// 3. Bakery help/record/board render images and store origin receipts.
	helpSent := send(700, 4242, "#面包帮助")
	if len(helpSent) != 1 || !extensionE2EHasImage(helpSent[0].Params.Message) {
		t.Fatalf("bakery help image reply = %+v", helpSent)
	}
	helpOrigin := quote(700, 4242, helpSent[0].ID, "#查看原图")
	if len(helpOrigin) != 1 || !bytes.Equal(extensionE2EImageBytes(t, helpOrigin[0].Params.Message), originalBytes) {
		t.Fatalf("bakery help origin reply = %+v", helpOrigin)
	}
	recordSent := send(700, 4242, "#面包记录")
	if len(recordSent) != 1 || !extensionE2EHasImage(recordSent[0].Params.Message) {
		t.Fatalf("bakery record image reply = %+v", recordSent)
	}
	boardSent := send(700, 4242, "#面包排行")
	if len(boardSent) != 1 || !extensionE2EHasImage(boardSent[0].Params.Message) {
		t.Fatalf("bakery board image reply = %+v", boardSent)
	}
	allHTML := renderedHTML()
	for _, want := range []string{"面包商店", "我的面包", "本群面包排行", "#查看原图"} {
		e2eMustContain(t, allHTML, want)
	}

	// 4. Control-plane per-group hot switch to false: text fallbacks immediately.
	saver := controlSettingsService{app: application}
	save := func(pluginID string, layers pluginconfig.Layers) {
		t.Helper()
		if _, err := saver.Save(context.Background(), pluginID, layers); err != nil {
			t.Fatalf("save %s layers: %v", pluginID, err)
		}
	}
	save("rhythmsign", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"use_picture": false}}})
	save("bakery", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"use_picture": false}}})
	before = renderCount()
	rhythmText := send(700, 4242, "#pgr今日人品")
	if len(rhythmText) != 1 || extensionE2EHasImage(rhythmText[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(rhythmText[0].Params.Message), "【节奏练习签】") {
		t.Fatalf("rhythmsign fallback reply = %+v", rhythmText)
	}
	helpText := send(700, 4242, "#面包帮助")
	if len(helpText) != 1 || extensionE2EHasImage(helpText[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(helpText[0].Params.Message), "【面包商店】") {
		t.Fatalf("bakery help fallback reply = %+v", helpText)
	}
	recordText := send(700, 4242, "#面包记录")
	if len(recordText) != 1 || extensionE2EHasImage(recordText[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(recordText[0].Params.Message), "【我的面包】") {
		t.Fatalf("bakery record fallback reply = %+v", recordText)
	}
	boardText := send(700, 4242, "#面包排行")
	if len(boardText) != 1 || extensionE2EHasImage(boardText[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(boardText[0].Params.Message), "【本群面包排行】") {
		t.Fatalf("bakery board fallback reply = %+v", boardText)
	}
	if renderCount() != before {
		t.Fatalf("use_picture=false still called renderer: %d -> %d", before, renderCount())
	}

	// 5. Hot switch back to true in the same group renders again.
	save("rhythmsign", pluginconfig.Layers{Groups: map[string]map[string]any{"10001:700": {"use_picture": true}}})
	before = renderCount()
	again := send(700, 4242, "#pgr今日人品")
	if len(again) != 1 || !extensionE2EHasImage(again[0].Params.Message) || renderCount() != before+1 {
		t.Fatalf("rhythmsign re-enable reply = %+v renders=%d", again, renderCount()-before)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestMinigamesUsePictureHotSwitchE2E(t *testing.T) {
	fake := newYenaiFakeOneBot(t, "mini-e2e-token")
	cfg := statsE2EConfig(t)
	cfg.OneBot.AccessToken = "mini-e2e-token"
	cfg.OneBot.URL = fake.wsURL()
	cfg.OneBot.Accounts = []config.OneBotAccount{{SelfID: 10001, URL: fake.wsURL(), AccessToken: "mini-e2e-token"}}
	cfg.Plugins.Masters = map[int64][]int64{10001: {900}}
	cfg.Plugins.Cooldown = 0

	renderPNG := assemblyRenderPNG(t)
	originalBytes := assemblyRenderPNG(t)
	var renderMu sync.Mutex
	renderRequests := 0
	var renderHTML []string
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/render" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		var payload struct {
			HTML    string `json:"html"`
			Options struct {
				Width             int     `json:"width"`
				Height            int     `json:"height"`
				DeviceScaleFactor float64 `json:"device_scale_factor"`
				WaitSelector      string  `json:"wait_selector"`
				CaptureSelector   string  `json:"capture_selector"`
				OmitBackground    bool    `json:"omit_background"`
			} `json:"options"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "decode body", http.StatusBadRequest)
			return
		}
		if payload.Options.Width != 760 || payload.Options.DeviceScaleFactor != 2 || payload.Options.WaitSelector != "#ready" ||
			payload.Options.CaptureSelector != ".card" || !payload.Options.OmitBackground || payload.Options.Height <= 0 {
			t.Errorf("unexpected minigames render options: %+v", payload.Options)
		}
		renderMu.Lock()
		renderRequests++
		renderHTML = append(renderHTML, payload.HTML)
		renderMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPNG)
	}))
	t.Cleanup(renderServer.Close)
	cfg.Render.URL = renderServer.URL
	cfg.Render.Timeout = 2 * time.Second
	cfg.Render.MaxRetries = 0
	cfg.Render.RetryBackoff = time.Millisecond

	backgroundURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(originalBytes)
	plugins := []sdk.Plugin{
		gomoku.New(), texttools.New(), reminder.New(), idiom.New(),
		minigames.NewWithOptions(minigames.Options{
			Rand: func(n int) int {
				if n <= 0 {
					return 0
				}
				return n - 1
			},
			BackgroundImageWithOrigin: func(context.Context, minigames.BackgroundImageRequest) minigames.BackgroundImage {
				return minigames.BackgroundImage{URI: backgroundURI, Original: originalBytes, OriginalMIME: "image/png"}
			},
		}),
		rhythmsign.New(),
		anime.NewWithOptions(anime.Options{HTTPClient: &http.Client{Transport: animeCalendarTransport{}}}),
		notecard.New(), bakery.New(), party.New(),
	}
	configPath := writeExtensionE2EConfig(t, cfg.Storage.Path)
	application, err := NewWith(cfg, Options{ConfigPath: configPath, ExtraPlugins: plugins})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	for _, id := range []string{"minigames", "logier.help"} {
		waitForRunningPlugin(t, application, id)
	}
	waitForOneBotConnects(t, application)

	send := func(group, user int64, text string) []extensionE2ESent {
		t.Helper()
		before := len(fake.sentMessages())
		dispatchAndWait(application, extensionE2EEvent(group, user, text))
		return fake.sentMessages()[before:]
	}
	quote := func(group, user, target int64, text string) []extensionE2ESent {
		t.Helper()
		before := len(fake.sentMessages())
		evt := &event.Event{
			SelfID: 10001, PostType: "message", MessageType: "group",
			GroupID: group, UserID: user,
			Message: []message.Segment{message.Reply(target), message.Text(text)},
		}
		dispatchAndWait(application, evt)
		return fake.sentMessages()[before:]
	}
	renderCount := func() int {
		renderMu.Lock()
		defer renderMu.Unlock()
		return renderRequests
	}
	allHTML := func() string {
		renderMu.Lock()
		defer renderMu.Unlock()
		return strings.Join(renderHTML, "\n")
	}
	saver := controlSettingsService{app: application}
	saveMini := func(values map[string]any) {
		t.Helper()
		if _, err := saver.Save(context.Background(), "minigames", pluginconfig.Layers{
			Groups: map[string]map[string]any{"10001:700": values},
		}); err != nil {
			t.Fatalf("save minigames layers: %v", err)
		}
	}

	// 1. Default use_picture=true: help and blackjack produce image segments and origin receipts.
	before := renderCount()
	helpSent := send(700, 4242, "#小游戏帮助")
	if len(helpSent) != 1 || !extensionE2EHasImage(helpSent[0].Params.Message) || renderCount() != before+1 {
		t.Fatalf("minigames help reply = %+v renders=%d", helpSent, renderCount()-before)
	}
	helpOrigin := quote(700, 4243, helpSent[0].ID, "#查看原图")
	if len(helpOrigin) != 1 || !bytes.Equal(extensionE2EImageBytes(t, helpOrigin[0].Params.Message), originalBytes) {
		t.Fatalf("minigames help origin reply = %+v", helpOrigin)
	}
	before = renderCount()
	bjSent := send(700, 4242, "#21点")
	if len(bjSent) != 1 || !extensionE2EHasImage(bjSent[0].Params.Message) || renderCount() != before+1 {
		t.Fatalf("blackjack reply = %+v renders=%d", bjSent, renderCount()-before)
	}
	bjOrigin := quote(700, 4243, bjSent[0].ID, "#查看原图")
	if len(bjOrigin) != 1 || !bytes.Equal(extensionE2EImageBytes(t, bjOrigin[0].Params.Message), originalBytes) {
		t.Fatalf("blackjack origin reply = %+v", bjOrigin)
	}
	e2eMustContain(t, allHTML(), "小游戏帮助")
	e2eMustContain(t, allHTML(), "21点")

	// 2. blackjack_enabled=false silences #21点 while #猜拳 stays text and #找色差 renders.
	before = renderCount()
	saveMini(map[string]any{"blackjack_enabled": false})
	if replies := send(700, 4242, "#21点"); len(replies) != 0 {
		t.Fatalf("disabled blackjack replied: %+v", replies)
	}
	if replies := send(700, 4242, "#多人21点"); len(replies) != 0 {
		t.Fatalf("disabled multiplayer blackjack replied: %+v", replies)
	}
	rpsSent := send(700, 4243, "#猜拳")
	if len(rpsSent) != 1 || extensionE2EHasImage(rpsSent[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(rpsSent[0].Params.Message), "【猜拳】") {
		t.Fatalf("rps reply = %+v", rpsSent)
	}
	scSent := send(700, 4242, "#找色差")
	if len(scSent) != 1 || !extensionE2EHasImage(scSent[0].Params.Message) || renderCount() != before+1 {
		t.Fatalf("seecolor reply = %+v renders=%d", scSent, renderCount()-before)
	}
	e2eMustContain(t, allHTML(), "SEE COLOR")

	// 3. rps_enabled=false silences #猜拳 while memory still answers, then memory switch off.
	saveMini(map[string]any{"rps_enabled": false})
	if replies := send(700, 4244, "#猜拳"); len(replies) != 0 {
		t.Fatalf("disabled rps replied: %+v", replies)
	}
	memSent := send(700, 4244, "#练习记忆力")
	if len(memSent) != 1 || extensionE2EHasImage(memSent[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(memSent[0].Params.Message), "【记忆练习】") {
		t.Fatalf("memory reply = %+v", memSent)
	}
	saveMini(map[string]any{"memory_enabled": false})
	if replies := send(700, 4245, "#练习记忆力"); len(replies) != 0 {
		t.Fatalf("disabled memory replied: %+v", replies)
	}

	// 4. seecolor_enabled=false silences its commands for the group.
	saveMini(map[string]any{"seecolor_enabled": false})
	if replies := send(700, 4242, "#结束找色"); len(replies) != 0 {
		t.Fatalf("disabled seecolor replied: %+v", replies)
	}

	// 5. use_picture=false hot switch falls back to text for help and blackjack; seecolor refuses.
	saveMini(map[string]any{"use_picture": false})
	before = renderCount()
	helpText := send(700, 4242, "#小游戏帮助")
	if len(helpText) != 1 || extensionE2EHasImage(helpText[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(helpText[0].Params.Message), "【休闲小游戏】") {
		t.Fatalf("minigames help fallback = %+v", helpText)
	}
	bjText := send(700, 4243, "#21点")
	if len(bjText) != 1 || extensionE2EHasImage(bjText[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(bjText[0].Params.Message), "【21点 · 进行中】") {
		t.Fatalf("blackjack fallback = %+v", bjText)
	}
	scRefuse := send(700, 4243, "#找色差")
	if len(scRefuse) != 1 || extensionE2EHasImage(scRefuse[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(scRefuse[0].Params.Message), "需要开启图片卡片且渲染服务可用") {
		t.Fatalf("seecolor fallback refusal = %+v", scRefuse)
	}
	if renderCount() != before {
		t.Fatalf("use_picture=false called renderer: %d -> %d", before, renderCount())
	}

	// 6. Re-enabling picture restores image cards immediately.
	saveMini(map[string]any{"use_picture": true})
	before = renderCount()
	if again := send(700, 4242, "#小游戏帮助"); len(again) != 1 || !extensionE2EHasImage(again[0].Params.Message) || renderCount() != before+1 {
		t.Fatalf("re-enabled help reply = %+v renders=%d", again, renderCount()-before)
	}

	// 7. Disabling the whole plugin silences commands and removes the help row.
	saveMini(map[string]any{"enabled": false})
	if replies := send(700, 4242, "#小游戏帮助"); len(replies) != 0 {
		t.Fatalf("disabled plugin still replied: %+v", replies)
	}
	if replies := send(700, 4242, "#21点"); len(replies) != 0 {
		t.Fatalf("disabled plugin answered blackjack: %+v", replies)
	}
	if replies := send(700, 4242, "#猜拳"); len(replies) != 0 {
		t.Fatalf("disabled plugin answered rps: %+v", replies)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestMinigamesMultiplayerTableE2E(t *testing.T) {
	fake := newYenaiFakeOneBot(t, "mini-mp-e2e-token")
	cfg := statsE2EConfig(t)
	cfg.OneBot.AccessToken = "mini-mp-e2e-token"
	cfg.OneBot.URL = fake.wsURL()
	cfg.OneBot.Accounts = []config.OneBotAccount{{SelfID: 10001, URL: fake.wsURL(), AccessToken: "mini-mp-e2e-token"}}
	cfg.Plugins.Masters = map[int64][]int64{10001: {900}}
	cfg.Plugins.Cooldown = 0

	renderPNG := assemblyRenderPNG(t)
	originalBytes := assemblyRenderPNG(t)
	var renderMu sync.Mutex
	renderRequests := 0
	var renderHTML []string
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/render" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		var payload struct {
			HTML    string `json:"html"`
			Options struct {
				Width             int     `json:"width"`
				Height            int     `json:"height"`
				DeviceScaleFactor float64 `json:"device_scale_factor"`
				WaitSelector      string  `json:"wait_selector"`
				CaptureSelector   string  `json:"capture_selector"`
				OmitBackground    bool    `json:"omit_background"`
			} `json:"options"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "decode body", http.StatusBadRequest)
			return
		}
		if payload.Options.Width != 760 || payload.Options.DeviceScaleFactor != 2 || payload.Options.WaitSelector != "#ready" ||
			payload.Options.CaptureSelector != ".card" || !payload.Options.OmitBackground || payload.Options.Height <= 0 {
			t.Errorf("unexpected multiplayer render options: %+v", payload.Options)
		}
		renderMu.Lock()
		renderRequests++
		renderHTML = append(renderHTML, payload.HTML)
		renderMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPNG)
	}))
	t.Cleanup(renderServer.Close)
	cfg.Render.URL = renderServer.URL
	cfg.Render.Timeout = 2 * time.Second
	cfg.Render.MaxRetries = 0
	cfg.Render.RetryBackoff = time.Millisecond

	backgroundURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(originalBytes)
	plugins := []sdk.Plugin{
		gomoku.New(), texttools.New(), reminder.New(), idiom.New(),
		minigames.NewWithOptions(minigames.Options{
			Rand: func(n int) int {
				if n <= 0 {
					return 0
				}
				return n - 1
			},
			BackgroundImageWithOrigin: func(context.Context, minigames.BackgroundImageRequest) minigames.BackgroundImage {
				return minigames.BackgroundImage{URI: backgroundURI, Original: originalBytes, OriginalMIME: "image/png"}
			},
		}),
		rhythmsign.New(),
		anime.NewWithOptions(anime.Options{HTTPClient: &http.Client{Transport: animeCalendarTransport{}}}),
		notecard.New(), bakery.New(), party.New(),
	}
	configPath := writeExtensionE2EConfig(t, cfg.Storage.Path)
	application, err := NewWith(cfg, Options{ConfigPath: configPath, ExtraPlugins: plugins})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	for _, id := range []string{"minigames", "logier.help"} {
		waitForRunningPlugin(t, application, id)
	}
	waitForOneBotConnects(t, application)

	send := func(group, user int64, text string) []extensionE2ESent {
		t.Helper()
		before := len(fake.sentMessages())
		dispatchAndWait(application, extensionE2EEvent(group, user, text))
		return fake.sentMessages()[before:]
	}
	quote := func(group, user, target int64, text string) []extensionE2ESent {
		t.Helper()
		before := len(fake.sentMessages())
		evt := &event.Event{
			SelfID: 10001, PostType: "message", MessageType: "group",
			GroupID: group, UserID: user,
			Message: []message.Segment{message.Reply(target), message.Text(text)},
		}
		dispatchAndWait(application, evt)
		return fake.sentMessages()[before:]
	}
	renderCount := func() int {
		renderMu.Lock()
		defer renderMu.Unlock()
		return renderRequests
	}
	allHTML := func() string {
		renderMu.Lock()
		defer renderMu.Unlock()
		return strings.Join(renderHTML, "\n")
	}
	hasAt := func(segments []assemblySegment, qq string) bool {
		for _, segment := range segments {
			if segment.Type != "at" {
				continue
			}
			if value, ok := segment.Data["qq"].(string); ok && value == qq {
				return true
			}
		}
		return false
	}
	saver := controlSettingsService{app: application}
	saveMini := func(values map[string]any) {
		t.Helper()
		if _, err := saver.Save(context.Background(), "minigames", pluginconfig.Layers{
			Groups: map[string]map[string]any{"10001:700": values},
		}); err != nil {
			t.Fatalf("save minigames layers: %v", err)
		}
	}

	// 1. Lobby creation and joins are text-only; start renders a table card and mentions the first player.
	before := renderCount()
	lobby := send(700, 4242, "#多人21点")
	if len(lobby) != 1 || extensionE2EHasImage(lobby[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(lobby[0].Params.Message), "已创建多人21点牌桌") {
		t.Fatalf("lobby reply = %+v", lobby)
	}
	if renderCount() != before {
		t.Fatal("lobby creation called renderer")
	}
	if replies := send(700, 4243, "#加入21点"); len(replies) != 1 || extensionE2EHasImage(replies[0].Params.Message) || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "2 号位") {
		t.Fatalf("join reply = %+v", replies)
	}
	if replies := send(700, 4244, "#开始21点"); len(replies) != 1 || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "只有已入座的玩家可以开始") {
		t.Fatalf("non-seated start reply = %+v", replies)
	}
	startSent := send(700, 4243, "#开始21点")
	if len(startSent) != 1 || !extensionE2EHasImage(startSent[0].Params.Message) || !hasAt(startSent[0].Params.Message, "4242") || renderCount() != before+1 {
		t.Fatalf("start reply = %+v renders=%d", startSent, renderCount()-before)
	}
	e2eMustContain(t, allHTML(), "BLACKJACK TABLE")
	e2eMustContain(t, allHTML(), "多人21点")
	e2eMustContain(t, allHTML(), "第 1 位回合")
	e2eMustContain(t, allHTML(), "玩家1")
	e2eMustContain(t, allHTML(), "玩家2")
	startOrigin := quote(700, 4244, startSent[0].ID, "#查看原图")
	if len(startOrigin) != 1 || !bytes.Equal(extensionE2EImageBytes(t, startOrigin[0].Params.Message), originalBytes) {
		t.Fatalf("table start origin reply = %+v", startOrigin)
	}

	// 2. Unseated members cannot touch the table; seated players act in turn and render cards.
	if replies := send(700, 4244, "#停牌"); len(replies) != 1 || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "当前没有进行中的21点对局") {
		t.Fatalf("unseated stand reply = %+v", replies)
	}
	before = renderCount()
	hitSent := send(700, 4242, "#叫牌")
	if len(hitSent) != 1 || !extensionE2EHasImage(hitSent[0].Params.Message) || !hasAt(hitSent[0].Params.Message, "4242") || renderCount() != before+1 {
		t.Fatalf("hit reply = %+v renders=%d", hitSent, renderCount()-before)
	}
	e2eMustContain(t, allHTML(), "20 点")
	before = renderCount()
	standSent := send(700, 4242, "#停牌")
	if len(standSent) != 1 || !extensionE2EHasImage(standSent[0].Params.Message) || !hasAt(standSent[0].Params.Message, "4243") || renderCount() != before+1 {
		t.Fatalf("first stand reply = %+v renders=%d", standSent, renderCount()-before)
	}
	e2eMustContain(t, allHTML(), "第 2 位回合")
	before = renderCount()
	settleSent := send(700, 4243, "#停牌")
	if len(settleSent) != 1 || !extensionE2EHasImage(settleSent[0].Params.Message) || renderCount() != before+1 {
		t.Fatalf("settle reply = %+v renders=%d", settleSent, renderCount()-before)
	}
	for _, want := range []string{"全桌结算", "玩家胜", "庄家胜"} {
		e2eMustContain(t, allHTML(), want)
	}
	settleOrigin := quote(700, 4244, settleSent[0].ID, "#查看原图")
	if len(settleOrigin) != 1 || !bytes.Equal(extensionE2EImageBytes(t, settleOrigin[0].Params.Message), originalBytes) {
		t.Fatalf("table settle origin reply = %+v", settleOrigin)
	}
	if stats := send(700, 4242, "#21点战绩"); len(stats) != 1 || !strings.Contains(extensionE2ESegmentsText(stats[0].Params.Message), "胜场 1") {
		t.Fatalf("winner stats reply = %+v", stats)
	}
	if stats := send(700, 4243, "#21点战绩"); len(stats) != 1 || !strings.Contains(extensionE2ESegmentsText(stats[0].Params.Message), "败场 1") {
		t.Fatalf("loser stats reply = %+v", stats)
	}

	// 3. Abort permissions on a fresh table: ordinary member denied, host succeeds without stats.
	if replies := send(700, 4242, "#多人21点"); len(replies) != 1 || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "已创建多人21点牌桌") {
		t.Fatalf("second lobby reply = %+v", replies)
	}
	if replies := send(700, 4243, "#加入21点"); len(replies) != 1 {
		t.Fatalf("second join reply = %+v", replies)
	}
	if replies := send(700, 4242, "#开始21点"); len(replies) != 1 || !extensionE2EHasImage(replies[0].Params.Message) {
		t.Fatalf("second start reply = %+v", replies)
	}
	if replies := send(700, 4244, "#结束多人21点"); len(replies) != 1 || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "只有发起者或管理员可以结束多人21点。") {
		t.Fatalf("ordinary abort reply = %+v", replies)
	}
	if replies := send(700, 4242, "#结束多人21点"); len(replies) != 1 || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "不计入战绩") {
		t.Fatalf("host abort reply = %+v", replies)
	}
	if stats := send(700, 4242, "#21点战绩"); len(stats) != 1 || !strings.Contains(extensionE2ESegmentsText(stats[0].Params.Message), "胜场 1 · 败场 0 · 平局 0") {
		t.Fatalf("aborted table stats reply = %+v", stats)
	}

	// 4. use_picture=false hot switch falls back to table text without calling the renderer.
	saveMini(map[string]any{"use_picture": false})
	before = renderCount()
	if replies := send(700, 4242, "#多人21点"); len(replies) != 1 || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "已创建多人21点牌桌") {
		t.Fatalf("text lobby reply = %+v", replies)
	}
	if replies := send(700, 4243, "#加入21点"); len(replies) != 1 {
		t.Fatalf("text join reply = %+v", replies)
	}
	fallback := send(700, 4242, "#开始21点")
	if len(fallback) != 1 || extensionE2EHasImage(fallback[0].Params.Message) || !hasAt(fallback[0].Params.Message, "4242") ||
		!strings.Contains(extensionE2ESegmentsText(fallback[0].Params.Message), "【多人21点 · 第 1 位回合】") {
		t.Fatalf("text start fallback = %+v", fallback)
	}
	if renderCount() != before {
		t.Fatalf("use_picture=false rendered table cards: %d -> %d", before, renderCount())
	}
	if replies := send(700, 4242, "#结束多人21点"); len(replies) != 1 || !strings.Contains(extensionE2ESegmentsText(replies[0].Params.Message), "不计入战绩") {
		t.Fatalf("text host abort reply = %+v", replies)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}
