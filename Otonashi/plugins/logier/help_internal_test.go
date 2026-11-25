package logier

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestFilterHelpGroupsMastersSceneAndAvailability(t *testing.T) {
	catalog := []helpGroup{
		{
			Name: "管理",
			Items: []helpItem{
				{Title: "主人专用", PluginID: "plugin.master", MasterOnly: true},
				{Title: "公开", PluginID: "plugin.public"},
				{Title: "仅群聊", PluginID: "plugin.public", GroupOnly: true},
				{Title: "已停用", PluginID: "plugin.off"},
			},
		},
	}
	active := map[string]bool{"plugin.master": true, "plugin.public": true}

	group := &sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20},
		Permissions: sdk.Permissions{IsMaster: true}}
	groups := filterHelpGroups(catalog, group, helpActiveMap(active))
	if len(groups) != 1 || len(groups[0].Items) != 3 {
		t.Fatalf("master group = %+v", groups)
	}

	group.Permissions.IsMaster = false
	groups = filterHelpGroups(catalog, group, helpActiveMap(active))
	if len(groups) != 1 || len(groups[0].Items) != 2 {
		t.Fatalf("member group = %+v", groups)
	}
	for _, item := range groups[0].Items {
		if item.MasterOnly {
			t.Fatalf("master-only entry shown to a regular member")
		}
	}

	private := &sdk.Context{Event: &sdk.Event{UserID: 20}, Permissions: sdk.Permissions{IsMaster: true}}
	groups = filterHelpGroups(catalog, private, helpActiveMap(active))
	if len(groups) != 1 || len(groups[0].Items) != 2 {
		t.Fatalf("private group = %+v", groups)
	}
	for _, item := range groups[0].Items {
		if item.GroupOnly {
			t.Fatalf("group-only entry shown in private chat")
		}
	}
}

func TestFilterHelpGroupsBoundsOutput(t *testing.T) {
	catalog := make([]helpGroup, 0, 10)
	for index := 0; index < 10; index++ {
		items := make([]helpItem, 0, 20)
		for item := 0; item < 20; item++ {
			items = append(items, helpItem{Title: "x", PluginID: "plugin"})
		}
		catalog = append(catalog, helpGroup{Name: "g", Items: items})
	}
	groups := filterHelpGroups(catalog, &sdk.Context{Event: &sdk.Event{GroupID: 100}}, helpActiveMap(map[string]bool{"plugin": true}))
	if len(groups) > maxHelpGroups {
		t.Fatalf("groups = %d", len(groups))
	}
	total := 0
	for _, group := range groups {
		if len(group.Items) > maxHelpItemsPerRoom {
			t.Fatalf("items in group = %d", len(group.Items))
		}
		total += len(group.Items)
	}
	if total > maxHelpItems || total != maxHelpItems {
		t.Fatalf("total items = %d", total)
	}
}

func TestHelpTruncatesAndEscapes(t *testing.T) {
	longTitle := strings.Repeat("长", maxHelpTitleRunes+10)
	title := truncateHelpRunes(longTitle, maxHelpTitleRunes)
	if len([]rune(title)) != maxHelpTitleRunes || !strings.HasSuffix(title, "…") {
		t.Fatalf("title truncation = %q (%d runes)", title, len([]rune(title)))
	}
	data := helpCardData{
		Title: "帮助", Subtitle: "测试", Notice: "说明", Footer: "页脚", Version: "0.1.0",
		Groups: []helpCardGroup{{Name: "组", Items: []helpCardItem{{Title: `<b>&"`, Desc: "正常"}}}},
		Height: 560,
	}
	html, err := sdk.RenderHTMLTemplate("test.help.escape", helpTemplate, data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, `<b>&"`) || !strings.Contains(html, "&lt;b&gt;&amp;") {
		t.Fatalf("template did not escape the title")
	}
}

func TestDefaultHelpCatalogHidesGroupBoardInPrivate(t *testing.T) {
	active := realDefaultPluginSet()
	private := &sdk.Context{Event: &sdk.Event{UserID: 20}}
	groups := filterHelpGroups(helpFeatures, private, active)
	for _, group := range groups {
		for _, item := range group.Items {
			if strings.Contains(item.Title, "鹿榜") {
				t.Fatalf("default private menu advertises the group-only board: %+v", item)
			}
			if strings.Contains(item.Title, "今日老婆") {
				t.Fatalf("default private menu advertises the group-only wife command: %+v", item)
			}
			if strings.Contains(item.Title, "今日CP") {
				t.Fatalf("default private menu advertises the group-only CP command: %+v", item)
			}
			if strings.Contains(item.Title, "新成员入群") || strings.Contains(item.Title, "成员退群") {
				t.Fatalf("default private menu advertises a notice-only entry: %+v", item)
			}
		}
	}
	joined := helpGroupTitles(groups)
	for _, want := range []string{"鹿 / 补鹿N", "看鹿", "鹿友", "#签到", "早上好"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("private menu lost private-capable entry %q: %s", want, joined)
		}
	}

	group := &sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}}
	groups = filterHelpGroups(helpFeatures, group, active)
	if joined := helpGroupTitles(groups); !strings.Contains(joined, "鹿榜") || !strings.Contains(joined, "今日CP") {
		t.Fatalf("group menu lost a group-only entry: %s", joined)
	}
}

// realDefaultPluginSet is every business plugin the default app registers and a
// default catalogue entry may name. It is written from the real plugin ids
// rather than from the catalogue, so a new entry that is missing here fails the
// catalogue test instead of hiding behind an incomplete availability map.
func realDefaultPluginSet() helpActiveMap {
	return helpActiveMap{
		FortunePluginID: true, SignPluginID: true, MarryPluginID: true, SuanGuaPluginID: true,
		EmojiHubPluginID: true, PluginID: true, HelloPluginID: true, CPMakerPluginID: true,
		WelcomePluginID: true, ExitPluginID: true, HelpPluginID: true, TarotPluginID: true, "deer.core": true,
		// The custom image command slice is registered by the default app, so the
		// catalogue may name it. Its entry is narrower than the others: the real
		// availability provider also requires a configured, servable command.
		CustomAPIPluginID: true,
	}
}

// TestDefaultHelpCatalogSceneVisibilityMatchesHandlers keeps the catalogue and
// the real handlers in agreement for every default entry: the group-only set is
// named explicitly, the private menu is the exact complement, and every
// advertised plugin id belongs to the real default set.
func TestDefaultHelpCatalogSceneVisibilityMatchesHandlers(t *testing.T) {
	active := realDefaultPluginSet()
	advertised := make(map[string]bool)
	for _, group := range helpFeatures {
		for _, item := range group.Items {
			advertised[item.PluginID] = true
		}
	}
	for id := range advertised {
		if !active[id] {
			t.Fatalf("default catalogue names %q, which is not in the real plugin set", id)
		}
	}

	wantGroupOnly := []string{"marry / 今日老婆", "今日CP", "鹿榜 / 戒鹿榜", "新成员入群", "成员退群"}
	var gotGroupOnly []string
	for _, group := range helpFeatures {
		for _, item := range group.Items {
			if item.GroupOnly {
				gotGroupOnly = append(gotGroupOnly, item.Title)
			}
		}
	}
	if len(gotGroupOnly) != len(wantGroupOnly) {
		t.Fatalf("group-only entries = %v, want %v", gotGroupOnly, wantGroupOnly)
	}
	for index, title := range wantGroupOnly {
		if gotGroupOnly[index] != title {
			t.Fatalf("group-only entry %d = %q, want %q", index, gotGroupOnly[index], title)
		}
	}

	group := &sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}}
	groupTitles := helpGroupTitles(filterHelpGroups(helpFeatures, group, active))
	privateTitles := helpGroupTitles(filterHelpGroups(helpFeatures, &sdk.Context{Event: &sdk.Event{UserID: 20}}, active))
	for _, want := range wantGroupOnly {
		if !strings.Contains(groupTitles, want) {
			t.Fatalf("group menu lost %q", want)
		}
		if strings.Contains(privateTitles, want) {
			t.Fatalf("private menu advertises group-only %q", want)
		}
	}
	// The tarot entries are private-capable and must be visible in both scenes.
	for _, want := range []string{"#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(groupTitles, want) {
			t.Fatalf("group menu lost tarot entry %q", want)
		}
		if !strings.Contains(privateTitles, want) {
			t.Fatalf("private menu lost tarot entry %q", want)
		}
	}
	// The private menu must still carry every non-group-only default entry.
	for _, group := range helpFeatures {
		for _, item := range group.Items {
			if item.GroupOnly {
				continue
			}
			if !strings.Contains(privateTitles, item.Title) {
				t.Fatalf("private menu lost private-capable entry %q", item.Title)
			}
		}
	}
}

func helpGroupTitles(groups []helpGroup) string {
	var builder strings.Builder
	for _, group := range groups {
		for _, item := range group.Items {
			builder.WriteString(item.Title)
			builder.WriteString("\n")
		}
	}
	return builder.String()
}

// stressHelpCatalog is the largest catalogue the filters allow: six groups and
// twenty-four items. Row counts are 3/3/2/2/2/1, so the pager has to split it
// instead of clamping a single oversized card.
func stressHelpCatalog() []helpGroup {
	counts := []int{5, 5, 4, 4, 4, 2}
	catalog := make([]helpGroup, 0, len(counts))
	for groupIndex, count := range counts {
		items := make([]helpItem, 0, count)
		for itemIndex := 0; itemIndex < count; itemIndex++ {
			items = append(items, helpItem{
				Title:    strings.Repeat("命令", 10) + string(rune('A'+groupIndex)) + string(rune('0'+itemIndex)),
				Desc:     strings.Repeat("说明", 12),
				PluginID: "stress.plugin",
			})
		}
		catalog = append(catalog, helpGroup{Name: "分组" + string(rune('A'+groupIndex)), Items: items})
	}
	return catalog
}

func TestHelpPaginationBoundsAndCoverage(t *testing.T) {
	catalog := stressHelpCatalog()
	allActive := helpActiveMap{"stress.plugin": true}
	group := &sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}}

	pages := helpCardPages(group, catalog, allActive)
	if len(pages) < 2 {
		t.Fatalf("max catalogue stayed on %d page(s); the page height bound is not enforced", len(pages))
	}
	totalItems := 0
	seen := map[string]int{}
	for pageIndex, page := range pages {
		if len(page.Groups) > maxHelpPageGroups {
			t.Fatalf("page %d has %d groups", pageIndex+1, len(page.Groups))
		}
		rows := 0
		for _, group := range page.Groups {
			rows += (len(group.Items) + 2) / 3
			if len(group.Items) > maxHelpItemsPerRoom {
				t.Fatalf("page %d group has %d items", pageIndex+1, len(group.Items))
			}
		}
		if rows > maxHelpPageRows {
			t.Fatalf("page %d has %d grid rows", pageIndex+1, rows)
		}
		if page.Height > maxHelpCardHeight {
			t.Fatalf("page %d height = %d", pageIndex+1, page.Height)
		}
		if page.PageLabel != fmt.Sprintf("%d/%d", pageIndex+1, len(pages)) {
			t.Fatalf("page %d label = %q", pageIndex+1, page.PageLabel)
		}
		for _, group := range page.Groups {
			for _, item := range group.Items {
				seen[item.Title]++
				totalItems++
			}
		}
	}
	if totalItems != maxHelpItems {
		t.Fatalf("paginated items = %d, want %d", totalItems, maxHelpItems)
	}
	for title, count := range seen {
		if count != 1 {
			t.Fatalf("item %q appears %d times across pages", title, count)
		}
	}
	for pageIndex, page := range pages {
		got := helpCardHeight(page.Groups)
		if page.Height != got {
			t.Fatalf("page %d height = %d, want %d", pageIndex+1, page.Height, got)
		}
	}
}

// TestHelpDefaultCatalogStaysOneBoundedPage pins the shipped default menu: a
// build with no operator library cannot serve a custom image command, so that
// entry is hidden and the menu keeps its single 1278 px page. The variant with a
// usable custom command is bounded separately below.
func TestHelpDefaultCatalogStaysOneBoundedPage(t *testing.T) {
	active := realDefaultPluginSet()
	// A default build has no library, so the custom command slice has no usable
	// command and its entry must be filtered out.
	delete(active, CustomAPIPluginID)
	pages := helpCardPages(&sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}}, helpFeatures, active)
	if len(pages) != 1 {
		t.Fatalf("default catalogue produced %d pages", len(pages))
	}
	if pages[0].Height != 1278 {
		t.Fatalf("default card height = %d, want 1278", pages[0].Height)
	}
	if len(pages[0].Groups) != 5 {
		t.Fatalf("default groups = %d, want 5", len(pages[0].Groups))
	}
	items := 0
	for _, group := range pages[0].Groups {
		items += len(group.Items)
	}
	if items != 17 {
		t.Fatalf("default items = %d, want 17", items)
	}
}

// TestHelpCustomAPIEntryKeepsPagesBounded proves the extra entry cannot break
// the page bounds: with a usable custom command the three-column menu still fits
// one page, and the entry is listed exactly once.
func TestHelpCustomAPIEntryKeepsPagesBounded(t *testing.T) {
	active := realDefaultPluginSet()
	pages := helpCardPages(&sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}}, helpFeatures, active)
	if len(pages) != 1 {
		t.Fatalf("menu with the custom entry produced %d pages, want one", len(pages))
	}
	items, seen := 0, 0
	rows := 0
	for pageIndex, page := range pages {
		if len(page.Groups) > maxHelpPageGroups {
			t.Fatalf("page %d has %d groups", pageIndex+1, len(page.Groups))
		}
		for _, group := range page.Groups {
			rows += (len(group.Items) + 2) / 3
			for _, item := range group.Items {
				items++
				if item.Title == "#图片指令" {
					seen++
				}
			}
		}
		if page.Height > maxHelpCardHeight {
			t.Fatalf("page %d height = %d", pageIndex+1, page.Height)
		}
	}
	if rows > maxHelpPageRows {
		t.Fatalf("rows = %d", rows)
	}
	if items != 18 {
		t.Fatalf("items across pages = %d, want 18", items)
	}
	if seen != 1 {
		t.Fatalf("custom entry appears %d times, want exactly once", seen)
	}
}

func TestHelpGroupNameIsBoundedAndSingleLine(t *testing.T) {
	longName := strings.Repeat("超长分组名称", 10)
	catalog := []helpGroup{{Name: longName, Items: []helpItem{{Title: "命令", Desc: "说明", PluginID: "plugin"}}}}
	pages := helpCardPages(&sdk.Context{Event: &sdk.Event{GroupID: 100}}, catalog, helpActiveMap{"plugin": true})
	if len(pages) != 1 {
		t.Fatalf("pages = %d", len(pages))
	}
	name := pages[0].Groups[0].Name
	if len([]rune(name)) != maxHelpGroupRunes || !strings.HasSuffix(name, "…") {
		t.Fatalf("group name = %q (%d runes)", name, len([]rune(name)))
	}
	// The group-name line is reserved as a single line; its truncation must not
	// change the row-based height.
	want := helpCardHeight(pages[0].Groups)
	if pages[0].Height != want {
		t.Fatalf("height = %d, want %d", pages[0].Height, want)
	}
}

func TestHelpSingleGroupFiveRowsFitsOnePage(t *testing.T) {
	items := make([]helpItem, 0, maxHelpItemsPerRoom)
	for index := 0; index < maxHelpItemsPerRoom; index++ {
		items = append(items, helpItem{Title: fmt.Sprintf("命令%d", index), Desc: "说明", PluginID: "plugin"})
	}
	pages := helpCardPages(&sdk.Context{Event: &sdk.Event{GroupID: 100}}, []helpGroup{{Name: "单组", Items: items}}, helpActiveMap{"plugin": true})
	if len(pages) != 1 || pages[0].Height > maxHelpCardHeight {
		t.Fatalf("single group pages = %d height = %d", len(pages), pages[0].Height)
	}
}

func TestHelpLibraryCopyIsIsolatedAndBounded(t *testing.T) {
	library := helpFeaturesWithLibrary()
	if len(library) != len(helpFeatures) {
		t.Fatalf("group count changed: %d -> %d", len(helpFeatures), len(library))
	}
	for groupIndex := range library {
		if library[groupIndex].Name != helpFeatures[groupIndex].Name {
			t.Fatalf("group %d renamed to %q", groupIndex, library[groupIndex].Name)
		}
		if len(library[groupIndex].Items) != len(helpFeatures[groupIndex].Items) {
			t.Fatalf("group %q item count changed", library[groupIndex].Name)
		}
		for itemIndex := range library[groupIndex].Items {
			original := helpFeatures[groupIndex].Items[itemIndex]
			copied := library[groupIndex].Items[itemIndex]
			if len([]rune(copied.Desc)) > maxHelpDescRunes {
				t.Fatalf("library description %q exceeds %d runes", copied.Desc, maxHelpDescRunes)
			}
			switch copied.PluginID {
			case EmojiHubPluginID:
				if !strings.Contains(copied.Desc, "本地图库") || copied.Desc == original.Desc {
					t.Fatalf("emojihub description was not updated: %q", copied.Desc)
				}
			case PluginID:
				if !strings.Contains(copied.Desc, "本地图库") || copied.Desc == original.Desc {
					t.Fatalf("poke description was not updated: %q", copied.Desc)
				}
			default:
				if copied.Desc != original.Desc {
					t.Fatalf("unrelated description changed: %q -> %q", original.Desc, copied.Desc)
				}
			}
		}
	}
	// The no-library table must remain byte-identical: one process may build both.
	if helpFeatures[1].Items[0].Desc != "随机发送内置分类；默认构建无真实素材，只返回说明" {
		t.Fatalf("global table was mutated: %q", helpFeatures[1].Items[0].Desc)
	}
	if len([]rune(helpNoticeLibraryText)) > 90 {
		t.Fatalf("library notice is unexpectedly long: %d runes", len([]rune(helpNoticeLibraryText)))
	}
}

// TestHelpNoMaterialAccountCopyIsIsolatedAndBounded pins the third variant:
// an account that has no material gets account-scoped descriptions, and the
// global table stays byte-identical for the legacy zero-config state.
func TestHelpNoMaterialAccountCopyIsIsolatedAndBounded(t *testing.T) {
	account := helpFeaturesWithoutAccountMaterial()
	if len(account) != len(helpFeatures) {
		t.Fatalf("group count changed: %d -> %d", len(helpFeatures), len(account))
	}
	for groupIndex := range account {
		if account[groupIndex].Name != helpFeatures[groupIndex].Name {
			t.Fatalf("group %d renamed to %q", groupIndex, account[groupIndex].Name)
		}
		if len(account[groupIndex].Items) != len(helpFeatures[groupIndex].Items) {
			t.Fatalf("group %q item count changed", account[groupIndex].Name)
		}
		for itemIndex := range account[groupIndex].Items {
			original := helpFeatures[groupIndex].Items[itemIndex]
			copied := account[groupIndex].Items[itemIndex]
			if len([]rune(copied.Desc)) > maxHelpDescRunes {
				t.Fatalf("account-no-material description %q exceeds %d runes", copied.Desc, maxHelpDescRunes)
			}
			switch copied.PluginID {
			case EmojiHubPluginID, PluginID:
				if !strings.Contains(copied.Desc, "当前账号没有可用素材") || copied.Desc == original.Desc {
					t.Fatalf("emoji description was not account-scoped: %q", copied.Desc)
				}
				if strings.Contains(copied.Desc, "默认构建") || strings.Contains(copied.Desc, "离线占位") {
					t.Fatalf("account-no-material description kept the legacy claim: %q", copied.Desc)
				}
			default:
				if copied.Desc != original.Desc {
					t.Fatalf("unrelated description changed: %q -> %q", original.Desc, copied.Desc)
				}
			}
		}
	}
	if helpFeatures[1].Items[0].Desc != "随机发送内置分类；默认构建无真实素材，只返回说明" {
		t.Fatalf("global table was mutated: %q", helpFeatures[1].Items[0].Desc)
	}
	if len([]rune(helpNoticeAccountNoMaterialText)) > 90 {
		t.Fatalf("account-no-material notice is unexpectedly long: %d runes", len([]rune(helpNoticeAccountNoMaterialText)))
	}
}

type helpActiveMap map[string]bool

func (m helpActiveMap) Active(pluginID string, _ int64, _ int64) bool { return m[pluginID] }
