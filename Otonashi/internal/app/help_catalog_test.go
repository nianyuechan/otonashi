package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// newHelpTestLibrary builds a real, minimal on-disk emoji library so the help
// availability test exercises the production snapshot instead of a stub
// category list.
func newHelpTestLibrary(t *testing.T, categories map[string][]string) logier.EmojiProvider {
	t.Helper()
	root := t.TempDir()
	files := map[string]bool{}
	for _, names := range categories {
		for _, name := range names {
			files[name] = true
		}
	}
	for name := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
		picture.Set(1, 1, color.RGBA{R: 200, G: 80, B: 60, A: 255})
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, picture); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, buffer.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	document, err := json.Marshal(map[string]any{"version": 1, "categories": categories})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, logier.EmojiLibraryManifestName), document, 0o644); err != nil {
		t.Fatal(err)
	}
	library, err := logier.LoadEmojiLibrary(logier.EmojiLibraryOptions{Root: root})
	if err != nil {
		t.Fatalf("LoadEmojiLibrary() error = %v", err)
	}
	return library
}

type helpRunningIDs struct{ ids []string }

func (r *helpRunningIDs) RunningPluginIDs() []string { return append([]string(nil), r.ids...) }

func TestHelpAvailabilityRequiresRunningPlugin(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		"logier.jrys": {Defaults: map[string]any{"enabled": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	running := &helpRunningIDs{}
	availability := helpAvailability{running: running, settings: registry}
	if availability.Active("logier.jrys", 10, 100) {
		t.Fatalf("help advertised a plugin that is not running")
	}
	running.ids = []string{"logier.jrys"}
	if !availability.Active("logier.jrys", 10, 100) {
		t.Fatalf("running plugin reported inactive")
	}
}

func TestHelpAvailabilityReadsLayeredEnabled(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		"logier.jrys": {
			Defaults: map[string]any{"enabled": false},
			Groups: map[string]map[string]any{
				"100":    {"enabled": true},
				"10:200": {"enabled": true},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	availability := helpAvailability{running: &helpRunningIDs{ids: []string{"logier.jrys"}}, settings: registry}

	cases := []struct {
		account, group int64
		want           bool
	}{
		{10, 0, false},
		{10, 100, true},
		{20, 100, true},
		{10, 200, true},
		{20, 200, false},
		{10, 300, false},
		{20, 300, false},
	}
	for _, test := range cases {
		if got := availability.Active("logier.jrys", test.account, test.group); got != test.want {
			t.Fatalf("Active(%d,%d) = %v, want %v", test.account, test.group, got, test.want)
		}
	}
}

func TestHelpAvailabilityMalformedValueKeepsDefault(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		"logier.jrys": {Defaults: map[string]any{"enabled": "yes"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	availability := helpAvailability{running: &helpRunningIDs{ids: []string{"logier.jrys"}}, settings: registry}
	if !availability.Active("logier.jrys", 10, 0) {
		t.Fatalf("malformed enabled hid the feature instead of using the default")
	}
}

func TestHelpAvailabilityWithoutSettingsUsesRunningOnly(t *testing.T) {
	availability := helpAvailability{running: &helpRunningIDs{ids: []string{"deer.core"}}}
	if !availability.Active("deer.core", 10, 100) {
		t.Fatalf("running plugin without settings reported inactive")
	}
	if availability.Active("logier.sign", 10, 100) {
		t.Fatalf("unregistered plugin reported active")
	}
}

// The custom image command entry is narrower than the other entries: running and
// enabled is not enough, because a command whose category the snapshot cannot
// serve must not be advertised. The three cases below pin that boundary and
// prove it follows the same layered view the handler reads.
func TestHelpAvailabilityCustomAPINeedsAUsableCommand(t *testing.T) {
	library := newHelpTestLibrary(t, map[string][]string{"猫图": {"images/cat.png"}})
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.CustomAPIPluginID: {
			Defaults: map[string]any{
				"commands": []any{map[string]any{"command": "#今日猫图", "category": "猫图"}},
			},
			Groups: map[string]map[string]any{
				"100": {"commands": []any{}},
				"200": {"enabled": false},
				"300": {"commands": []any{map[string]any{"command": "#缺图", "category": "空分类"}}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	availability := helpAvailability{
		running: &helpRunningIDs{ids: []string{logier.CustomAPIPluginID}}, settings: registry, customAPI: library,
	}
	cases := []struct {
		name           string
		account, group int64
		want           bool
	}{
		{"defaults with material", 10, 0, true},
		{"unrelated group keeps defaults", 10, 400, true},
		{"empty override hides", 10, 100, false},
		{"disabled hides", 10, 200, false},
		{"configured but unservable category hides", 10, 300, false},
	}
	for _, test := range cases {
		if got := availability.Active(logier.CustomAPIPluginID, test.account, test.group); got != test.want {
			t.Fatalf("%s: Active = %v, want %v", test.name, got, test.want)
		}
	}

	// Without a library the entry can never be advertised, even with commands.
	withoutLibrary := helpAvailability{
		running: &helpRunningIDs{ids: []string{logier.CustomAPIPluginID}}, settings: registry,
	}
	if withoutLibrary.Active(logier.CustomAPIPluginID, 10, 0) {
		t.Fatal("help advertised custom commands in a build with no library")
	}

	// A configured command that another message rule already owns is not
	// advertised, but a usable sibling in the same layer still is. The helper
	// receives the same reservation predicate the handler uses, so the menu never
	// points at a literal that stays silent.
	reservedRegistry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.CustomAPIPluginID: {
			Groups: map[string]map[string]any{
				"500": {"commands": []any{
					map[string]any{"command": "#今日猫图", "category": "猫图"},
				}},
				"501": {"commands": []any{
					map[string]any{"command": "#今日猫图", "category": "猫图"},
					map[string]any{"command": "#群猫图", "category": "猫图"},
				}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reservedAvailability := helpAvailability{
		running: &helpRunningIDs{ids: []string{logier.CustomAPIPluginID}}, settings: reservedRegistry,
		customAPI: library, customAPIReserved: func(command string) bool { return command == "#今日猫图" },
	}
	if reservedAvailability.Active(logier.CustomAPIPluginID, 10, 500) {
		t.Fatal("help advertised a layer whose only command is reserved")
	}
	if !reservedAvailability.Active(logier.CustomAPIPluginID, 10, 501) {
		t.Fatal("help hid a layer that still has one usable sibling")
	}
}

type helpRuleCatalog struct {
	infos []pluginmanager.RuleInfo
}

func (c helpRuleCatalog) RuleInfos() []pluginmanager.RuleInfo { return c.infos }

func TestAutoHelpProjectsRulesByPluginAndAvailability(t *testing.T) {
	infos := []pluginmanager.RuleInfo{
		{PluginID: "logier.sign", PluginDescription: "每日签到", RuleID: "sign.daily", Description: "签到", Pattern: `^#签到$`},
		{PluginID: "logier.sign", PluginDescription: "每日签到", RuleID: "sign.today", Description: "今日签到", Pattern: `^#今日签到$`},
		{PluginID: "deer.core", PluginDescription: "鹿管", RuleID: "deer.today", Description: "今日鹿管", Event: "message"},
		{PluginID: "logier.hidden", PluginDescription: "未运行", RuleID: "hidden.rule", Description: "不应出现", Pattern: `^#隐藏$`},
	}
	provider := autoHelpProvider{
		availability: helpAvailability{running: &helpRunningIDs{ids: []string{"logier.sign", "deer.core"}}},
		rules:        helpRuleCatalog{infos: infos},
	}
	groups := provider.Plugins(10001, 20001)
	if len(groups) != 2 {
		t.Fatalf("groups = %+v", groups)
	}
	if groups[0].ID != "logier.sign" || len(groups[0].Rules) != 2 {
		t.Fatalf("first group = %+v", groups[0])
	}
	if groups[1].ID != "deer.core" || groups[1].Rules[0].Trigger != "[message]" {
		t.Fatalf("event-only trigger = %+v", groups[1].Rules[0])
	}
	for _, group := range groups {
		if group.ID == "logier.hidden" || group.Rules[0].Description == "不应出现" {
			t.Fatal("disabled/unloaded plugin leaked into help")
		}
	}
}

func TestAutoHelpFallsBackToRuleIDAndSkipsEmptyPlugins(t *testing.T) {
	provider := autoHelpProvider{
		availability: helpAvailability{running: &helpRunningIDs{ids: []string{"test.plugin"}}},
		rules: helpRuleCatalog{infos: []pluginmanager.RuleInfo{
			{PluginID: "test.plugin", RuleID: "test.rule", Permission: sdk.PermissionAll},
		}},
	}
	groups := provider.Plugins(0, 0)
	if len(groups) != 1 || groups[0].Description != "test.plugin" {
		t.Fatalf("groups = %+v", groups)
	}
	if len(groups[0].Rules) != 1 || groups[0].Rules[0].Description != "test.rule" || groups[0].Rules[0].Trigger != "所有事件" {
		t.Fatalf("fallback rule = %+v", groups[0].Rules[0])
	}
	empty := autoHelpProvider{availability: helpAvailability{running: &helpRunningIDs{}}, rules: helpRuleCatalog{}}
	if groups := empty.Plugins(0, 0); len(groups) != 0 {
		t.Fatalf("empty catalog groups = %+v", groups)
	}
}

func TestAutoHelpKeepsTriggerTextReadable(t *testing.T) {
	provider := autoHelpProvider{
		availability: helpAvailability{running: &helpRunningIDs{ids: []string{"system"}}},
		rules: helpRuleCatalog{infos: []pluginmanager.RuleInfo{
			{PluginID: "system", PluginDescription: "内置", RuleID: "help", Description: "帮助", Pattern: `^#?(帮助|菜单)$`},
		}},
	}
	groups := provider.Plugins(0, 0)
	if got := groups[0].Rules[0].Trigger; !strings.Contains(got, "帮助") {
		t.Fatalf("trigger = %q", got)
	}
}
