package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func writeNativeCardTestAsset(t *testing.T, root, ref string) {
	t.Helper()
	decoded, err := url.PathUnescape(strings.TrimLeft(ref, "/"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "plugins", "miao-plugin", "resources", filepath.FromSlash(decoded))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("native-image-fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func nativeCardTestPlugin(t *testing.T) *plugin {
	t.Helper()
	root := writeProfilePluginResources(t)
	instance := New(Options{Provider: &profileTestProvider{}, ResourceRoot: root}).(*plugin)
	return instance
}

func nativeProfileViewForTest(t *testing.T, mode string) nativeProfileView {
	t.Helper()
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeCardViewFixture()), 2)
	if err != nil {
		t.Fatal(err)
	}
	view.Mode = mode
	return view
}

func assertNativeCardDocument(t *testing.T, document string, height int) {
	t.Helper()
	if height <= 0 || !strings.Contains(document, `id="ready"`) || !strings.Contains(document, "OTONASHI · 音无") {
		t.Fatalf("invalid native card height/document: %d / %.200s", height, document)
	}
	for _, forbidden := range []string{"TRSS-Yunzai", "Miao-Plugin", "art-template", "http://", "https://", "file://", "../../../../../", "ZgotmplZ"} {
		if strings.Contains(document, forbidden) {
			t.Errorf("native card contains forbidden resource/branding %q", forbidden)
		}
	}
	if len(document) >= 4<<20 {
		t.Fatalf("native card HTML = %d bytes, exceeds default render body limit", len(document))
	}
}

func TestNativeProfileCardUsesGlassTemplateAndEscapesData(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view := nativeProfileViewForTest(t, "dmg")
	view.Name = `雷电<script>alert("x")</script>`
	writeNativeCardTestAsset(t, p.resourceRoot, view.Splash)
	writeNativeCardTestAsset(t, p.resourceRoot, view.Weapon.Img)
	document, height, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	assertNativeCardDocument(t, document, height)
	for _, want := range []string{"DAMAGE CALC", "weapon-strip", "attr-grid", "talent-strip", "artifact-summary", "damage-list", `class="damage-row active"`, "薙草之稻光", "51,269", "data:image/webp;base64,", "rgba(16,20,44"} {
		if !strings.Contains(document, want) {
			t.Errorf("profile HTML misses %q", want)
		}
	}
	if !strings.Contains(document, `雷电&lt;script&gt;alert`) || strings.Contains(document, `<script>alert`) {
		t.Fatal("character name was not contextually escaped")
	}
	if height != nativeProfileCardHeight(view) {
		t.Fatalf("height = %d, want model %d", height, nativeProfileCardHeight(view))
	}
	options := nativeCardRenderOptions(height)
	if options.Width != 760 || options.Height != height || options.DeviceScaleFactor != 2 || !options.OmitBackground || options.WaitUntil != sdk.WaitDocumentStable || options.WaitSelector != "#ready" || options.ImageFormat != "png" {
		t.Fatalf("native render options = %+v", options)
	}
}

func TestNativeProfileDocumentFallsBackToStandardSplash(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view := nativeProfileViewForTest(t, "profile")
	view.Splash = "profile/normal-character/雷电将军/不存在.webp"
	view.FallbackSplash = "/common/icon.webp"
	document, _, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(document, `style="background-image:linear-gradient`) || !strings.Contains(document, `data:image/webp;base64,`) {
		t.Fatal("missing costume splash did not fall back to the standard character splash")
	}
}

func TestNativeProfileModeBalancesArtifactAndDamageSummaries(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view := nativeProfileViewForTest(t, "profile")
	document, height, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	assertNativeCardDocument(t, document, height)
	for _, want := range []string{"PROFILE DETAIL", "圣遗物简评", "核心伤害", "210.0", "ACE", "零愿力Q首刀"} {
		if !strings.Contains(document, want) {
			t.Errorf("profile summary misses %q", want)
		}
	}
	if got := strings.Count(document, `class="damage-row`); got != 2 {
		t.Fatalf("profile damage summary rows = %d, want all two fixture rows", got)
	}
}

func TestNativeArtisCardShowsEveryPieceAndAffix(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view := nativeProfileViewForTest(t, "artis")
	for _, piece := range view.Artis.Pieces {
		writeNativeCardTestAsset(t, p.resourceRoot, piece.Img)
	}
	document, height, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	assertNativeCardDocument(t, document, height)
	for _, want := range []string{"ARTIFACTS · 圣遗物评分", "雷神-通用", "绝缘之旗印", "生之花", "理之冠", "artifact-main", "暴击率", "3.9%"} {
		if !strings.Contains(document, want) {
			t.Errorf("artis HTML misses %q", want)
		}
	}
	if got := strings.Count(document, `class="artifact-card"`); got != 5 {
		t.Fatalf("artifact cards = %d, want 5", got)
	}
	if got := strings.Count(document, `class="artifact-line"`); got != 20 {
		t.Fatalf("artifact sub-affix rows = %d, want 20", got)
	}
	if got := strings.Count(document, `class="artifact-main"`); got != 5 {
		t.Fatalf("artifact main-affix rows = %d, want 5", got)
	}
}

func TestNativeProfileListCardHandlesTwentyCharacters(t *testing.T) {
	p := nativeCardTestPlugin(t)
	characters := make([]nativeProfileListCharacter, 0, 20)
	for index := 0; index < 20; index++ {
		name := fmt.Sprintf("测试角色%02d", index)
		if index == 0 {
			name = "长长长长长长长长长长角色名"
		}
		face := fmt.Sprintf("/meta-sr/character/%s/imgs/face-q.webp", name)
		writeNativeCardTestAsset(t, p.resourceRoot, face)
		characters = append(characters, nativeProfileListCharacter{ID: index + 1, Name: name, Abbr: name, Face: face, Star: 5 - index%2, Level: 80, Cons: index % 3, IsNew: index < 3})
	}
	view := nativeProfileListView{UID: "100000002", ServiceName: "Mihomo", Game: "sr", Updated: 3, Characters: characters}
	document, height, err := p.renderNativeProfileListDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	assertNativeCardDocument(t, document, height)
	for _, want := range []string{"#面板列表", "UID 100000002 · Mihomo · 星穹铁道", ">20<", "已收录角色", "本次更新", "PROFILE LIST", "#&lt;角色&gt;面板"} {
		if !strings.Contains(document, want) {
			t.Errorf("profile list HTML misses %q", want)
		}
	}
	if got := strings.Count(document, `class="character-card`); got != 20 {
		t.Fatalf("character cards = %d, want 20", got)
	}
	if got := strings.Count(document, `class="character-new"`); got != 3 {
		t.Fatalf("new character badges = %d, want 3", got)
	}
	if height != nativeProfileListCardHeight(view) {
		t.Fatalf("list height = %d, want model %d", height, nativeProfileListCardHeight(view))
	}
}

func TestNativeIllustrationCardsUseBackgroundOrGradientFallback(t *testing.T) {
	p := nativeCardTestPlugin(t)
	for _, test := range []struct {
		name   string
		render func(string) (string, error)
	}{
		{name: "list", render: func(hero string) (string, error) {
			document, _, err := p.renderNativeProfileListDocument(nativeProfileListView{HeroURI: hero})
			return document, err
		}},
		{name: "uid", render: func(hero string) (string, error) {
			document, _, err := p.renderNativeUIDListDocument(nativeUIDListView{HeroURI: hero})
			return document, err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			document, err := test.render("data:image/png;base64,AA==")
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{`linear-gradient(160deg,rgba(22,28,64,.14)`, `url("data:image/png;base64,AA==")`, `.container{background:linear-gradient(168deg,rgba(255,255,255,.10)`, `.footer{margin-top:14px}`} {
				if !strings.Contains(document, want) {
					t.Errorf("illustrated card misses %q", want)
				}
			}
			fallback, err := test.render("")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(fallback, `,none,linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%);background-size:cover`) || strings.Contains(fallback, `url("")`) {
				t.Fatalf("gradient fallback has a broken image layer: %.300s", fallback)
			}
		})
	}
}

func TestNativeGlassMasksAndFooterGap(t *testing.T) {
	if nativeUsageToFooterGap != 14 {
		t.Fatalf("usage-to-footer gap = %d, want 14", nativeUsageToFooterGap)
	}
	p := nativeCardTestPlugin(t)
	document, _, err := p.renderNativeProfileDocument(nativeProfileViewForTest(t, "profile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`.container{background:linear-gradient(168deg,rgba(255,255,255,.10)`, `.native-card .header`, `rgba(16,20,44,.22)`, `.footer{margin-top:14px}`, `linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)`} {
		if !strings.Contains(document, want) {
			t.Errorf("profile glass CSS misses %q", want)
		}
	}
}

func TestNativeEmptyProfileOmitsOrphanMetadataSeparators(t *testing.T) {
	p := nativeCardTestPlugin(t)
	document, _, err := p.renderNativeProfileDocument(nativeProfileView{UID: "100000001", Game: "gs", Mode: "profile", Name: "空数据角色"})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`<div class="subtitle"> · Lv.0`, `> · </span>`, `评分规则： ·`} {
		if strings.Contains(document, forbidden) {
			t.Errorf("empty profile contains orphan separator %q", forbidden)
		}
	}
}

func TestBuildUIDListDataUsesTypedNativeView(t *testing.T) {
	p := nativeCardTestPlugin(t)
	store := &profileTestStore{values: map[string][]byte{
		profileBindingStoreKey("gs", 10000, 20000): profileBinding{UIDs: []string{"100000001", "100000003"}, Main: 1}.encode(),
		profileBindingStoreKey("sr", 10000, 20000): profileBinding{UIDs: []string{"100000002"}}.encode(),
	}}
	for game, entries := range map[string]struct {
		uid  string
		name string
	}{"gs": {"100000003", "旅行者"}, "sr": {"100000002", "开拓者"}} {
		info := nativePlayerInfo{Name: entries.name, Level: 60, Face: "/meta-" + game + "/character/测试/imgs/face.webp"}
		encoded, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		store.values[playerInfoStoreKey(game, entries.uid)] = encoded
	}
	c := &sdk.Context{Event: &sdk.Event{SelfID: 10000, UserID: 20000}, Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000}, Store: store}
	view, err := p.buildUIDListData(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if view.GSCount != 2 || view.SRCount != 1 || view.Total != 3 || len(view.Games) != 2 {
		t.Fatalf("UID stats = %+v", view)
	}
	if len(view.Games[0].Entries) != 2 || !view.Games[0].Entries[1].Current || view.Games[0].Entries[1].Name != "旅行者" || view.Games[1].Entries[0].Name != "开拓者" {
		t.Fatalf("UID games = %+v", view.Games)
	}
}

func TestNativeUIDListCardShowsCurrentBindingsAndEmptyGuide(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view := nativeUIDListView{GSCount: 1, SRCount: 0, Total: 1, Games: []nativeUIDGameView{
		{Key: "gs", Name: "原神", Entries: []nativeUIDEntryView{{UID: "100000001", Name: `旅行者<script>`, Level: 60, Current: true}}},
		{Key: "sr", Name: "星穹铁道"},
	}}
	document, height, err := p.renderNativeUIDListDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	assertNativeCardDocument(t, document, height)
	for _, want := range []string{"UID BINDINGS", "当前使用", "100000001", "Lv.60", "暂无绑定", "#星铁绑定&lt;UID&gt;", "旅行者&lt;script&gt;"} {
		if !strings.Contains(document, want) {
			t.Errorf("UID card misses %q", want)
		}
	}
	if strings.Contains(document, `旅行者<script>`) {
		t.Fatal("UID nickname was not escaped")
	}
	if height != nativeUIDListCardHeight(view) {
		t.Fatalf("UID height = %d, want model %d", height, nativeUIDListCardHeight(view))
	}
}

func TestProfileHandlerFallsBackToNumericText(t *testing.T) {
	provider := &profileDetailTestProvider{data: nativeCardViewFixture()}
	router, store, _ := newProfileDetailHarness(t, provider)
	sender := &profileTestSender{}
	result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#雷电将军圣遗物100000001")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: profileFailingRenderer{}, Store: store,
	})
	if err != nil || result != sdk.Stop {
		t.Fatalf("artis fallback result=%v error=%v", result, err)
	}
	text := profileOutgoingText(sender)
	for _, want := range []string{"100000001", "圣遗物总分 210.0（ACE）", "暴击率 65.5%", "生之花 装备1"} {
		if !strings.Contains(text, want) {
			t.Errorf("handler fallback misses %q:\n%s", want, text)
		}
	}
}

func TestNativeWeaponRefineLabelFollowsGame(t *testing.T) {
	view := nativeProfileViewForTest(t, "profile")
	if got := view.WeaponRefineLabel(); got != "精1" {
		t.Fatalf("Genshin refine label = %q, want 精1", got)
	}
	view.Game = "sr"
	if got := view.WeaponRefineLabel(); got != "叠1" {
		t.Fatalf("Star Rail refine label = %q, want 叠1", got)
	}
}

func TestNativeProfileListTextFallbackCarriesRealValues(t *testing.T) {
	view := nativeProfileListView{UID: "100000002", ServiceName: "Mihomo", Game: "sr", Updated: 1, Characters: []nativeProfileListCharacter{{Name: "遐蝶", Level: 80, Star: 5, Cons: 2, IsNew: true}}}
	text := nativeProfileListText(view)
	for _, want := range []string{"UID 100000002", "共 1 名角色，本次更新 1 名", "遐蝶 Lv.80 · 5星 · 2魂 · 本次更新"} {
		if !strings.Contains(text, want) {
			t.Errorf("list text fallback misses %q: %s", want, text)
		}
	}
}

func TestNativeCardHeightModelsReserveEmptyStates(t *testing.T) {
	base := nativeProfileView{Mode: "profile"}
	withTalents := base
	withTalents.Talents = []nativeTalentView{{}, {}, {}}
	if got := nativeProfileCardHeight(base) - nativeProfileCardHeight(withTalents); got != 16 {
		t.Errorf("empty talent height delta = %d, want 16", got)
	}
	withDamage := base
	withDamage.Damage = []nativeDamageView{{}}
	if got := nativeProfileCardHeight(base) - nativeProfileCardHeight(withDamage); got != 18 {
		t.Errorf("empty damage height delta = %d, want 18", got)
	}
	withPiece := base
	withPiece.Artis.Pieces = []nativeArtisPieceView{{}}
	if got := nativeProfileCardHeight(withPiece) - nativeProfileCardHeight(base); got != 60 {
		t.Errorf("profile artifact mini height delta = %d, want 60", got)
	}
	base.Mode = "artis"
	withPiece.Mode = "artis"
	if got := nativeProfileCardHeight(base) - nativeProfileCardHeight(withPiece); got != -154 {
		t.Errorf("empty artifact height delta = %d, want -154", got)
	}
	emptyList := nativeProfileListView{}
	oneList := nativeProfileListView{Characters: []nativeProfileListCharacter{{}}}
	if got := nativeProfileListCardHeight(emptyList) - nativeProfileListCardHeight(oneList); got != -46 {
		t.Errorf("empty character list height delta = %d, want -46", got)
	}
}

func TestNativeProfileTextFallbackCarriesRealValues(t *testing.T) {
	view := nativeProfileViewForTest(t, "artis")
	text := nativeProfileText(view)
	for _, want := range []string{"100000001", "雷电将军", "Lv.90", "2命", "薙草之稻光", "暴击率 65.5%", "圣遗物总分 210.0（ACE）", "生之花 装备1", "暴击率 3.9%", "零愿力Q首刀：暴击 32,404 / 期望 26,430"} {
		if !strings.Contains(text, want) {
			t.Errorf("text fallback misses %q:\n%s", want, text)
		}
	}
}
