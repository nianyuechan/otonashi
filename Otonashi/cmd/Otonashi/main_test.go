package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/bakery"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/mcbridge"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/minigames"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/party"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/phigros"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/pixiv"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rhythmsign"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/yenai"
)

func TestResolveConfigPath(t *testing.T) {
	exists := func(string) (os.FileInfo, error) { return nil, nil }
	missing := func(string) (os.FileInfo, error) {
		return nil, &os.PathError{Op: "stat", Path: "config.yaml", Err: os.ErrNotExist}
	}
	otherErr := func(string) (os.FileInfo, error) { return nil, errors.New("permission denied") }
	exeDir := t.TempDir()
	exePath := filepath.Join(exeDir, "otonashi.exe")
	exeOK := func() (string, error) { return exePath, nil }
	exeFail := func() (string, error) { return "", errors.New("no executable") }

	if got := resolveConfigPath("config.yaml", true, missing, exeOK); got != "config.yaml" {
		t.Fatalf("explicit -config = %q, want config.yaml", got)
	}
	if got := resolveConfigPath("custom.yaml", true, missing, exeOK); got != "custom.yaml" {
		t.Fatalf("explicit custom -config = %q, want custom.yaml", got)
	}
	if got := resolveConfigPath("config.yaml", false, exists, exeOK); got != "config.yaml" {
		t.Fatalf("existing cwd config = %q, want config.yaml", got)
	}
	if got, want := resolveConfigPath("config.yaml", false, missing, exeOK), filepath.Join(exeDir, "config.yaml"); got != want {
		t.Fatalf("missing cwd config = %q, want executable-dir %q", got, want)
	}
	if got := resolveConfigPath("config.yaml", false, otherErr, exeOK); got != "config.yaml" {
		t.Fatalf("stat error config = %q, want config.yaml", got)
	}
	if got := resolveConfigPath("config.yaml", false, missing, exeFail); got != "config.yaml" {
		t.Fatalf("executable failure config = %q, want config.yaml", got)
	}
	if got := resolveConfigPath("config.yaml", false, missing, nil); got != "config.yaml" {
		t.Fatalf("nil executable resolver config = %q, want config.yaml", got)
	}
}

func TestRunSafeRecoversTopLevelPanic(t *testing.T) {
	err := runSafe(func() error {
		panic("unexpected top-level crash")
	})
	if !errors.Is(err, errTopLevelPanicked) {
		t.Fatalf("runSafe() = %v, want %v", err, errTopLevelPanicked)
	}
}

func TestDecodeRecallAvatarDataURI(t *testing.T) {
	payload := []byte{0xff, 0xd8, 0xff, 0xd9}
	valid := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(payload)
	if got := decodeRecallAvatarDataURI(valid); !bytes.Equal(got, payload) {
		t.Fatalf("decodeRecallAvatarDataURI(valid) = %v, want %v", got, payload)
	}
	for name, uri := range map[string]string{
		"empty":            "",
		"not a data uri":   "https://example.invalid/avatar.jpg",
		"png media type":   "data:image/png;base64," + base64.StdEncoding.EncodeToString(payload),
		"broken base64":    "data:image/jpeg;base64,!!!not-base64!!!",
		"empty payload":    "data:image/jpeg;base64,",
		"missing prefix":   "data:image/jpeg;base64" + base64.StdEncoding.EncodeToString(payload),
		"non-image scheme": "data:text/plain;base64," + base64.StdEncoding.EncodeToString(payload),
	} {
		if got := decodeRecallAvatarDataURI(uri); len(got) != 0 {
			t.Fatalf("%s: decodeRecallAvatarDataURI(%q) = %v, want empty", name, uri, got)
		}
	}
}

// TestYenaiRecallAvatarRejectsNonPositiveIDs pins the offline guard: invalid
// ids never reach the avatar fetcher (and therefore never touch the network).
func TestYenaiRecallAvatarRejectsNonPositiveIDs(t *testing.T) {
	for _, request := range []yenai.RecallAvatarRequest{
		{},
		{AccountID: 10, GroupID: 0, UserID: 0},
		{AccountID: 10, UserID: 0},
	} {
		if got := yenaiRecallAvatar(context.Background(), request); len(got.Data) != 0 || got.MIME != "" {
			t.Fatalf("yenaiRecallAvatar(%+v) = %+v, want empty", request, got)
		}
	}
}

type fakeIllustrationProvider struct {
	requests []logier.IllustrationRequest
	image    logier.Illustration
	err      error
}

func (f *fakeIllustrationProvider) Illustration(_ context.Context, request logier.IllustrationRequest) (logier.Illustration, error) {
	f.requests = append(f.requests, request)
	return f.image, f.err
}

func testProviderPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.RGBA{R: 30, G: 40, B: 50, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestPartyCardBackgroundWiring(t *testing.T) {
	if got := partyCardBackground(context.Background(), app.ExtraPluginDeps{}, party.BackgroundImageRequest{AccountID: 1, GroupID: 2, UserID: 3}); got.URI != "" || len(got.Original) != 0 {
		t.Fatalf("nil illustration = %+v, want empty", got)
	}
	original := testProviderPNG(t)
	resized := append([]byte(nil), original...)
	provider := &fakeIllustrationProvider{image: logier.Illustration{
		Data: resized, MIME: "image/png", Original: original, OriginalMIME: "image/png", ID: "test",
	}}
	deps := app.ExtraPluginDeps{Illustration: provider}
	got := partyCardBackground(context.Background(), deps, party.BackgroundImageRequest{AccountID: 10, GroupID: 20, UserID: 30})
	if !strings.HasPrefix(got.URI, "data:image/png;base64,") || !bytes.Equal(got.Original, original) || got.OriginalMIME != "image/png" {
		t.Fatalf("background = uri-prefix %q original=%d mime=%q", got.URI[:min(24, len(got.URI))], len(got.Original), got.OriginalMIME)
	}
	if len(provider.requests) != 1 || provider.requests[0].Kind != party.PluginID || provider.requests[0].AccountID != 10 ||
		provider.requests[0].GroupID != 20 || provider.requests[0].UserID != 30 {
		t.Fatalf("illustration requests = %+v", provider.requests)
	}
	// extensionPluginsWith returns twenty-two plugins, including party, p520, whoatme, gachasim, textplay, daily, musiccard, gamecalendar, wordcloud, zzzpanel, mcbridge, pixiv and phigros.
	plugins := extensionPluginsWith(deps)
	seen := map[string]bool{}
	for _, plugin := range plugins {
		seen[plugin.Descriptor().ID] = true
	}
	if len(plugins) != 22 || !seen["party"] || !seen["anime"] || !seen["p520"] || !seen["whoatme"] || !seen["gachasim"] || !seen["textplay"] || !seen["daily"] || !seen["musiccard"] || !seen["gamecalendar"] || !seen["wordcloud"] || !seen["zzzpanel"] || !seen["mcbridge"] || !seen["pixiv"] || !seen["phigros"] {
		t.Fatalf("extensionPluginsWith = %d plugins %v", len(plugins), seen)
	}
}

func TestRhythmsignAndBakeryBackgroundWiring(t *testing.T) {
	if got := rhythmsignCardBackground(context.Background(), app.ExtraPluginDeps{}, rhythmsign.BackgroundImageRequest{AccountID: 1, GroupID: 2, UserID: 3}); got.URI != "" || len(got.Original) != 0 {
		t.Fatalf("rhythmsign nil illustration = %+v, want empty", got)
	}
	if got := bakeryCardBackground(context.Background(), app.ExtraPluginDeps{}, bakery.BackgroundImageRequest{AccountID: 1, GroupID: 2, UserID: 3}); got.URI != "" || len(got.Original) != 0 {
		t.Fatalf("bakery nil illustration = %+v, want empty", got)
	}

	original := testProviderPNG(t)
	provider := &fakeIllustrationProvider{image: logier.Illustration{
		Data: append([]byte(nil), original...), MIME: "image/png", Original: original, OriginalMIME: "image/png", ID: "test",
	}}
	deps := app.ExtraPluginDeps{Illustration: provider}

	rhythm := rhythmsignCardBackground(context.Background(), deps, rhythmsign.BackgroundImageRequest{AccountID: 10, GroupID: 20, UserID: 30})
	if !strings.HasPrefix(rhythm.URI, "data:image/png;base64,") || !bytes.Equal(rhythm.Original, original) || rhythm.OriginalMIME != "image/png" {
		t.Fatalf("rhythmsign background = prefix %q original=%d mime=%q", rhythm.URI[:min(24, len(rhythm.URI))], len(rhythm.Original), rhythm.OriginalMIME)
	}
	if len(provider.requests) != 1 || provider.requests[0].Kind != rhythmsign.PluginID || provider.requests[0].AccountID != 10 || provider.requests[0].GroupID != 20 || provider.requests[0].UserID != 30 {
		t.Fatalf("rhythmsign illustration requests = %+v", provider.requests)
	}
	bakeryBG := bakeryCardBackground(context.Background(), deps, bakery.BackgroundImageRequest{AccountID: 11, GroupID: 21, UserID: 31})
	if !strings.HasPrefix(bakeryBG.URI, "data:image/png;base64,") || !bytes.Equal(bakeryBG.Original, original) || bakeryBG.OriginalMIME != "image/png" {
		t.Fatalf("bakery background = prefix %q original=%d mime=%q", bakeryBG.URI[:min(24, len(bakeryBG.URI))], len(bakeryBG.Original), bakeryBG.OriginalMIME)
	}
	if len(provider.requests) != 2 || provider.requests[1].Kind != bakery.PluginID || provider.requests[1].AccountID != 11 || provider.requests[1].GroupID != 21 || provider.requests[1].UserID != 31 {
		t.Fatalf("bakery illustration requests = %+v", provider.requests)
	}

	plugins := extensionPluginsWith(deps)
	seen := map[string]bool{}
	for _, plugin := range plugins {
		seen[plugin.Descriptor().ID] = true
	}
	if len(plugins) != 22 || !seen["rhythmsign"] || !seen["bakery"] || !seen["party"] || !seen["anime"] || !seen["musiccard"] || !seen["gamecalendar"] || !seen["wordcloud"] || !seen["zzzpanel"] || !seen["mcbridge"] || !seen["pixiv"] || !seen["phigros"] {
		t.Fatalf("extensionPluginsWith = %d plugins %v", len(plugins), seen)
	}
}

func TestPixivAndMcbridgeCardBackgroundWiring(t *testing.T) {
	if got := pixivCardBackground(context.Background(), app.ExtraPluginDeps{}, pixiv.BackgroundImageRequest{AccountID: 1, GroupID: 2, UserID: 3}); got.URI != "" || len(got.Original) != 0 {
		t.Fatalf("pixiv nil illustration = %+v, want empty", got)
	}
	if got := mcbridgeCardBackground(context.Background(), app.ExtraPluginDeps{}, mcbridge.BackgroundImageRequest{AccountID: 1, GroupID: 2, UserID: 3}); got.URI != "" || len(got.Original) != 0 {
		t.Fatalf("mcbridge nil illustration = %+v, want empty", got)
	}

	original := testProviderPNG(t)
	provider := &fakeIllustrationProvider{image: logier.Illustration{
		Data: append([]byte(nil), original...), MIME: "image/png", Original: original, OriginalMIME: "image/png", ID: "test",
	}}
	deps := app.ExtraPluginDeps{Illustration: provider}

	pixivBG := pixivCardBackground(context.Background(), deps, pixiv.BackgroundImageRequest{AccountID: 10, GroupID: 20, UserID: 30})
	if !strings.HasPrefix(pixivBG.URI, "data:image/png;base64,") || !bytes.Equal(pixivBG.Original, original) || pixivBG.OriginalMIME != "image/png" {
		t.Fatalf("pixiv background = prefix %q original=%d mime=%q", pixivBG.URI[:min(24, len(pixivBG.URI))], len(pixivBG.Original), pixivBG.OriginalMIME)
	}
	if len(provider.requests) != 1 || provider.requests[0].Kind != pixiv.PluginID || provider.requests[0].AccountID != 10 ||
		provider.requests[0].GroupID != 20 || provider.requests[0].UserID != 30 {
		t.Fatalf("pixiv illustration requests = %+v", provider.requests)
	}
	mcBG := mcbridgeCardBackground(context.Background(), deps, mcbridge.BackgroundImageRequest{AccountID: 11, GroupID: 21, UserID: 31})
	if !strings.HasPrefix(mcBG.URI, "data:image/png;base64,") || !bytes.Equal(mcBG.Original, original) || mcBG.OriginalMIME != "image/png" {
		t.Fatalf("mcbridge background = prefix %q original=%d mime=%q", mcBG.URI[:min(24, len(mcBG.URI))], len(mcBG.Original), mcBG.OriginalMIME)
	}
	if len(provider.requests) != 2 || provider.requests[1].Kind != mcbridge.PluginID || provider.requests[1].AccountID != 11 ||
		provider.requests[1].GroupID != 21 || provider.requests[1].UserID != 31 {
		t.Fatalf("mcbridge illustration requests = %+v", provider.requests)
	}

	plugins := extensionPluginsWith(deps)
	seen := map[string]bool{}
	for _, plugin := range plugins {
		seen[plugin.Descriptor().ID] = true
	}
	if len(plugins) != 22 || !seen["pixiv"] || !seen["mcbridge"] || !seen["phigros"] {
		t.Fatalf("extensionPluginsWith = %d plugins %v", len(plugins), seen)
	}
}

func TestPhigrosCardBackgroundWiring(t *testing.T) {
	if got := phigrosCardBackground(context.Background(), app.ExtraPluginDeps{}, phigros.BackgroundImageRequest{AccountID: 1, GroupID: 2, UserID: 3}); got.URI != "" || len(got.Original) != 0 {
		t.Fatalf("phigros nil illustration = %+v, want empty", got)
	}

	original := testProviderPNG(t)
	provider := &fakeIllustrationProvider{image: logier.Illustration{
		Data: append([]byte(nil), original...), MIME: "image/png", Original: original, OriginalMIME: "image/png", ID: "test",
	}}
	deps := app.ExtraPluginDeps{Illustration: provider}

	got := phigrosCardBackground(context.Background(), deps, phigros.BackgroundImageRequest{AccountID: 10, GroupID: 20, UserID: 30})
	if !strings.HasPrefix(got.URI, "data:image/png;base64,") || !bytes.Equal(got.Original, original) || got.OriginalMIME != "image/png" {
		t.Fatalf("phigros background = prefix %q original=%d mime=%q", got.URI[:min(24, len(got.URI))], len(got.Original), got.OriginalMIME)
	}
	if len(provider.requests) != 1 || provider.requests[0].Kind != phigros.PluginID || provider.requests[0].AccountID != 10 ||
		provider.requests[0].GroupID != 20 || provider.requests[0].UserID != 30 {
		t.Fatalf("phigros illustration requests = %+v", provider.requests)
	}

	plugins := extensionPluginsWith(deps)
	seen := map[string]bool{}
	for _, plugin := range plugins {
		seen[plugin.Descriptor().ID] = true
	}
	if len(plugins) != 22 || !seen["phigros"] {
		t.Fatalf("extensionPluginsWith = %d plugins %v", len(plugins), seen)
	}
}

func TestMinigamesCardBackgroundWiring(t *testing.T) {
	if got := minigamesCardBackground(context.Background(), app.ExtraPluginDeps{}, minigames.BackgroundImageRequest{AccountID: 1, GroupID: 2, UserID: 3}); got.URI != "" || len(got.Original) != 0 {
		t.Fatalf("minigames nil illustration = %+v, want empty", got)
	}
	original := testProviderPNG(t)
	provider := &fakeIllustrationProvider{image: logier.Illustration{
		Data: append([]byte(nil), original...), MIME: "image/png", Original: original, OriginalMIME: "image/png", ID: "test",
	}}
	deps := app.ExtraPluginDeps{Illustration: provider}
	got := minigamesCardBackground(context.Background(), deps, minigames.BackgroundImageRequest{AccountID: 10, GroupID: 20, UserID: 30})
	if !strings.HasPrefix(got.URI, "data:image/png;base64,") || !bytes.Equal(got.Original, original) || got.OriginalMIME != "image/png" {
		t.Fatalf("minigames background = prefix %q original=%d mime=%q", got.URI[:min(24, len(got.URI))], len(got.Original), got.OriginalMIME)
	}
	if len(provider.requests) != 1 || provider.requests[0].Kind != minigames.PluginID || provider.requests[0].AccountID != 10 || provider.requests[0].GroupID != 20 || provider.requests[0].UserID != 30 {
		t.Fatalf("minigames illustration requests = %+v", provider.requests)
	}
	plugins := extensionPluginsWith(deps)
	seen := map[string]bool{}
	for _, plugin := range plugins {
		seen[plugin.Descriptor().ID] = true
	}
	if len(plugins) != 22 || !seen["minigames"] || !seen["musiccard"] || !seen["gamecalendar"] || !seen["wordcloud"] || !seen["zzzpanel"] || !seen["mcbridge"] || !seen["pixiv"] || !seen["phigros"] {
		t.Fatalf("extensionPluginsWith = %d plugins %v", len(plugins), seen)
	}
}
