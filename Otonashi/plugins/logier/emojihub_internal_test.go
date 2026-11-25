package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// emojiHubAliases is the literal alias inventory transcribed from
// EmojiReg.json. Going through a literal list (instead of parsing the patterns
// under test) makes a missing or mistyped alias fail loudly.
var emojiHubAliases = map[string][]string{
	"表情包仓库": {"emojihub", "表情包仓库", "表情包"},
	"阿夸":    {"阿夸", "aqua"},
	"阿尼亚":   {"阿尼亚"},
	"白圣女":   {"白圣女", "白圣"},
	"柴郡":    {"柴郡", "chaiq", "柴郡猫"},
	"甘城猫猫":  {"甘城猫猫", "nacho", "Nacho"},
	"狗妈":    {"狗妈", "nana", "Nana", "神乐七奈"},
	"吉伊卡哇":  {"吉伊卡哇", "chiikawa", "Chiikawa", "chikawa", "Chikawa", "乌萨奇"},
	"龙图":    {"龙图", "long", "Long", "龙"},
	"猫猫虫咖波": {"猫猫虫咖波", "猫猫虫", "capoo", "Capoo", "咖波"},
	"小黑子":   {"小黑子", "坤图", "ikun"},
	"亚托莉":   {"亚托莉", "亚托利", "atri", "ATRI"},
	"真寻酱":   {"真寻酱", "绪山真寻", "小真寻", "真寻"},
	"七濑胡桃":  {"七濑胡桃", "胡桃酱", "Menhera", "menhera"},
	"小狐狸":   {"小狐狸", "兽耳酱", "Kemomimi", "kemomimi"},
	"喵内":    {"喵内", "喵内酱"},
	"孤独摇滚":  {"波奇", "孤独摇滚", "bochi", "Bochi", "BOCHI"},
	"心海":    {"心海", "珊瑚宫心海", "小心海", "心海酱"},
	"羽衣":    {"时雨羽衣", "羽衣", "UI", "羽衣妈妈"},
	"阿喵喵":   {"天宫心", "阿喵喵"},
	"3bk":   {"3bk", "3笨蛋", "三笨蛋"},
	"碧蓝档案":  {"碧蓝档案", "ba", "BA"},
	"自定义":   {"自定义表情包", "我的表情包"},
}

func TestEmojiHubAllAliasesMapToTheirCategory(t *testing.T) {
	p := NewEmojiHub(EmojiHubOptions{}).(*emojiHubPlugin)
	if len(p.rules) != 23 {
		t.Fatalf("compiled rules = %d, want 23", len(p.rules))
	}
	covered := make(map[string]bool, len(p.rules))
	combined := regexp.MustCompile(emojiHubCombinedPattern())
	for _, rule := range p.rules {
		if covered[rule.Category] {
			t.Fatalf("category %q appears twice in the rule table", rule.Category)
		}
		covered[rule.Category] = true
		base, ok := emojiHubAliases[rule.Category]
		if !ok {
			t.Fatalf("no literal alias inventory for category %q", rule.Category)
		}
		for _, alias := range base {
			variants := []string{alias, "#" + alias}
			if rule.Category != "表情包仓库" && rule.Category != "自定义" {
				variants = append(variants, alias+"表情包", "#"+alias+"表情包")
			}
			for _, input := range variants {
				if got, matched := p.matchCategory(input); !matched || got != rule.Category {
					t.Fatalf("matchCategory(%q) = %q, %v; want %q", input, got, matched, rule.Category)
				}
				if !combined.MatchString(input) {
					t.Fatalf("combined gate rejected %q for category %q", input, rule.Category)
				}
			}
		}
	}
	if len(covered) != 23 {
		t.Fatalf("covered categories = %d, want 23", len(covered))
	}
	// Guard against a silently empty inventory entry.
	for category, aliases := range emojiHubAliases {
		if len(aliases) == 0 {
			t.Fatalf("category %q has no aliases", category)
		}
	}
}

func TestEmojiHubRulesAreCaseSensitiveAndAnchored(t *testing.T) {
	p := NewEmojiHub(EmojiHubOptions{}).(*emojiHubPlugin)
	negative := []string{
		"Aqua", "AQUA", // only lowercase aqua is listed
		"NANA", "NAna", // only nana/Nana are listed
		"LONG", "Long表情包吗", // only long/Long are listed
		"Ba", "bA", // only ba/BA are listed
		"Atri", "ATRi", // only atri/ATRI are listed
		"MENHERA", // only Menhera/menhera are listed
		"ui",      // only uppercase UI is listed
		"表情包仓库吗", "阿夸表情包吗", "自定义", "表情包仓库表情包",
		"算卦", "悔卦", "今日运势", "签到", "今日老婆", "戳一戳",
	}
	for _, input := range negative {
		if category, matched := p.matchCategory(input); matched {
			t.Fatalf("near-miss %q matched category %q", input, category)
		}
	}
}

func TestEmojiHubIndexIsOrderedAndComplete(t *testing.T) {
	p := NewEmojiHub(EmojiHubOptions{}).(*emojiHubPlugin)
	if len(p.index) != 21 {
		t.Fatalf("index categories = %d, want 21", len(p.index))
	}
	if p.index[0].Name != "3bk" || p.index[len(p.index)-1].Name != "龙图" {
		t.Fatalf("index order = %q ... %q", p.index[0].Name, p.index[len(p.index)-1].Name)
	}
	ruleCategories := make(map[string]bool, len(p.rules))
	for _, rule := range p.rules {
		ruleCategories[rule.Category] = true
	}
	for _, category := range p.index {
		if len(category.Items) == 0 {
			t.Fatalf("index category %q is empty", category.Name)
		}
		if !ruleCategories[category.Name] {
			t.Fatalf("index category %q has no command rule", category.Name)
		}
	}
	for _, special := range []string{"表情包仓库", "自定义"} {
		if !ruleCategories[special] {
			t.Fatalf("special category %q lost its rule", special)
		}
	}
	// 21 index categories + 2 special categories = 23 rules.
	if len(ruleCategories) != 23 {
		t.Fatalf("rule categories = %d, want 23", len(ruleCategories))
	}
}

func TestEmojiHubCombinedPatternMatchesAliasesAndRejectsNearMisses(t *testing.T) {
	expression := regexp.MustCompile(emojiHubCombinedPattern())
	for _, input := range []string{"表情包", "#emojihub", "阿夸", "aqua", "aqua表情包", "3bk", "碧蓝档案", "自定义表情包", "我的表情包"} {
		if !expression.MatchString(input) {
			t.Fatalf("combined gate rejected %q", input)
		}
	}
	// A message that matches no alternative must be rejected by the gate.
	for _, input := range []string{"帮我表情包", "表情包仓库吗", "今日运势"} {
		if expression.MatchString(input) {
			t.Fatalf("combined gate accepted near-miss %q", input)
		}
	}
}

func TestEmojiHubSettingsParsing(t *testing.T) {
	view := newStaticConfigView(map[string]any{
		"enabled":     false,
		"custom_rate": 2.5,
		"blacklist": []any{
			map[string]any{"group": "default", "categories": []any{" 龙图 ", "", "小黑子"}},
			map[string]any{"group": float64(100), "categories": []any{}},
			map[string]any{"group": true, "categories": []any{"坏配置"}},
			map[string]any{"categories": []any{"缺少分组"}},
		},
	})
	settings := readEmojiHubSettings(view)
	if settings.enabled {
		t.Fatal("enabled = true, want false")
	}
	if settings.customRate != 1 {
		t.Fatalf("customRate = %v, want clamped 1", settings.customRate)
	}
	if len(settings.blacklist) != 2 {
		t.Fatalf("blacklist = %+v", settings.blacklist)
	}
	if settings.blacklist[0].Group != "default" || fmt.Sprint(settings.blacklist[0].Categories) != "[龙图 小黑子]" {
		t.Fatalf("default entry = %+v", settings.blacklist[0])
	}
	if settings.blacklist[1].Group != "100" || len(settings.blacklist[1].Categories) != 0 {
		t.Fatalf("group entry = %+v", settings.blacklist[1])
	}
	if got := settings.excludedCategories(100); len(got) != 0 {
		t.Fatalf("group 100 exclusion = %v, want empty override", got)
	}
	if got := settings.excludedCategories(200); fmt.Sprint(got) != "[龙图 小黑子]" {
		t.Fatalf("group 200 exclusion = %v, want default", got)
	}
}

func TestEmojiHubMalformedSettingsFallBack(t *testing.T) {
	view := newStaticConfigView(map[string]any{
		"enabled":     "not-a-bool",
		"custom_rate": "not-a-number",
		"blacklist":   "not-a-list",
	})
	settings := readEmojiHubSettings(view)
	if !settings.enabled || settings.customRate != 0 || settings.blacklist != nil {
		t.Fatalf("fallback settings = %+v", settings)
	}
}

func TestEmojiHubNegativeRateClampsToZero(t *testing.T) {
	settings := readEmojiHubSettings(newStaticConfigView(map[string]any{"custom_rate": -3}))
	if settings.customRate != 0 {
		t.Fatalf("customRate = %v, want 0", settings.customRate)
	}
}

func TestEmojiHubDescriptorDeclaresMessagesOnly(t *testing.T) {
	descriptor := NewEmojiHub(EmojiHubOptions{}).Descriptor()
	if descriptor.ID != EmojiHubPluginID || descriptor.Version != EmojiHubVersion {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
	}
	if len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != sdk.CapabilityMessages {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
}

func TestEmojiHubRegistrationFailsWhenMessagesNotAllowed(t *testing.T) {
	manager := pluginmanager.NewWithOptions(suanGuaNoopSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Policy: sdk.Policy{AllowedCapabilities: []sdk.Capability{sdk.CapabilityStorage}},
	})
	err := manager.Register(NewEmojiHub(EmojiHubOptions{}))
	if err == nil {
		t.Fatal("registration succeeded without the messages capability")
	}
	if !strings.Contains(err.Error(), EmojiHubPluginID) || !strings.Contains(err.Error(), string(sdk.CapabilityMessages)) {
		t.Fatalf("rejection error = %v", err)
	}
}

func TestEmojiHubCustomProviderUnavailableGivesAccurateText(t *testing.T) {
	p := NewEmojiHub(EmojiHubOptions{
		Rand: func(int) int { return 0 },
		Emoji: emojiHubFuncProvider(func(context.Context, string) (sdk.Segment, error) {
			return sdk.Segment{}, errEmojiHubMaterialUnavailable
		}),
	}).(*emojiHubPlugin)
	sender := &fortuneReplyCapture{}
	ctx := &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", SelfID: 10, UserID: 20, GroupID: 100,
			Message: []sdk.Segment{{Type: "text", Data: map[string]any{"text": "我的表情包"}}},
		},
		Runtime: sdk.RuntimeContext{AccountID: 10, UserID: 20, GroupID: 100, MessageType: "group"},
		Sender:  sender,
	}
	if _, err := p.handle(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != "自定义表情素材暂不可用。" {
		t.Fatalf("text = %q", text)
	}
}

type emojiHubFuncProvider func(context.Context, string) (sdk.Segment, error)

func (f emojiHubFuncProvider) Emoji(ctx context.Context, category string) (sdk.Segment, error) {
	return f(ctx, category)
}

// staticConfigView implements sdk.ConfigView for parsing tests.
type staticConfigView map[string]any

func newStaticConfigView(values map[string]any) staticConfigView { return staticConfigView(values) }

func (v staticConfigView) Revision() uint64 { return 0 }

func (v staticConfigView) Get(key string) (json.RawMessage, bool) {
	value, ok := v[key]
	if !ok {
		return nil, false
	}
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data, true
}

func TestEmojiHubImageBudgetsMatchTheDocumentedContract(t *testing.T) {
	// Variables keep the assertions runtime checks instead of constant
	// comparisons that vet flags as always true.
	wantBytes := 8 << 20
	if emojiImageMaxBytes != wantBytes {
		t.Fatalf("max image bytes = %d, want the 8 MiB render budget", emojiImageMaxBytes)
	}
	if sdk.MaxRenderImageBytes != wantBytes {
		t.Fatalf("SDK max image bytes = %d, want 8 MiB", sdk.MaxRenderImageBytes)
	}
	wantPixels := 8 << 20
	if emojiImageMaxSide != 4096 {
		t.Fatalf("max side = %d, want 4096", emojiImageMaxSide)
	}
	if emojiImageMaxPixels != wantPixels {
		t.Fatalf("max pixels = %d, want 8 Mi pixels", emojiImageMaxPixels)
	}
	if emojiImageMaxGIFrames != 64 {
		t.Fatalf("max gif frames = %d, want 64", emojiImageMaxGIFrames)
	}
}

func emojiHubBoundaryPNG(t *testing.T, width, height int, level png.CompressionLevel) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	picture.Set(0, 0, color.RGBA{R: 0x2A, G: 0x1E, B: 0x44, A: 0xFF})
	var buffer bytes.Buffer
	encoder := png.Encoder{CompressionLevel: level}
	if err := encoder.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestEmojiHubRejectsOversizedEncodedTextBeforeDecoding(t *testing.T) {
	limit := base64.StdEncoding.EncodedLen(emojiImageMaxBytes)
	file := emojiImagePrefix + strings.Repeat("A", limit+4)
	if _, err := emojiImageDecodeInline(file); !errors.Is(err, errEmojiImageInvalid) {
		t.Fatalf("oversized encoding error = %v, want invalid-image sentinel", err)
	}
}

func TestEmojiHubRejectsDecodedImageAboveTheByteBudget(t *testing.T) {
	data := emojiHubBoundaryPNG(t, 2048, 2048, png.NoCompression)
	if len(data) <= emojiImageMaxBytes {
		t.Fatalf("fixture = %d bytes, want > %d", len(data), emojiImageMaxBytes)
	}
	file := emojiImagePrefix + base64.StdEncoding.EncodeToString(data)
	if _, err := emojiImageDecodeInline(file); !errors.Is(err, errEmojiImageInvalid) {
		t.Fatalf("oversized decoded image error = %v, want invalid-image sentinel", err)
	}
}

func TestEmojiHubImageDimensionBoundaries(t *testing.T) {
	cases := []struct {
		name    string
		width   int
		height  int
		allowed bool
	}{
		{"side at the limit", 4096, 1, true},
		{"side above the limit", 4097, 1, false},
		{"pixels at the limit", 4096, 2048, true},
		{"pixels above the limit", 4096, 2049, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			data := emojiHubBoundaryPNG(t, test.width, test.height, png.BestSpeed)
			file := emojiImagePrefix + base64.StdEncoding.EncodeToString(data)
			decoded, err := emojiImageDecodeInline(file)
			if test.allowed {
				if err != nil || len(decoded) != len(data) {
					t.Fatalf("decode = %d bytes, err=%v; want success", len(decoded), err)
				}
				return
			}
			if !errors.Is(err, errEmojiImageInvalid) {
				t.Fatalf("error = %v, want invalid-image sentinel", err)
			}
		})
	}
}

func TestEmojiHubGIFBudgetRejectsFrameCountAndAggregatePixels(t *testing.T) {
	palette := color.Palette{color.RGBA{R: 0x2A, G: 0x1E, B: 0x44, A: 0xFF}}
	encode := func(t *testing.T, width, height, frames int) []byte {
		t.Helper()
		animation := &gif.GIF{}
		for index := 0; index < frames; index++ {
			animation.Image = append(animation.Image, image.NewPaletted(image.Rect(0, 0, width, height), palette))
			animation.Delay = append(animation.Delay, 10)
		}
		var buffer bytes.Buffer
		if err := gif.EncodeAll(&buffer, animation); err != nil {
			t.Fatal(err)
		}
		return buffer.Bytes()
	}

	tooManyFrames := encode(t, 1, 1, emojiImageMaxGIFrames+1)
	if _, err := emojiImageDecodeInline(emojiImagePrefix + base64.StdEncoding.EncodeToString(tooManyFrames)); !errors.Is(err, errEmojiImageInvalid) {
		t.Fatalf("frame count error = %v, want invalid-image sentinel", err)
	}

	// Two 3000x1500 frames are 9,000,000 pixels together: each frame is inside
	// the per-frame budget, but the aggregate exceeds 8 Mi pixels.
	tooManyPixels := encode(t, 3000, 1500, 2)
	if _, err := emojiImageDecodeInline(emojiImagePrefix + base64.StdEncoding.EncodeToString(tooManyPixels)); !errors.Is(err, errEmojiImageInvalid) {
		t.Fatalf("aggregate pixel error = %v, want invalid-image sentinel", err)
	}
}
