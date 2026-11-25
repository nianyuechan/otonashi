package logier

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/rand"
	"regexp"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// EmojiHubPluginID is the stable identifier of the emoji repository plugin.
	EmojiHubPluginID = "logier.emojihub"
	// EmojiHubVersion is the plugin version reported by Descriptor.
	EmojiHubVersion = "0.1.0"
	// EmojiHubPriority runs after logier.suangua (34) and before bench (50).
	EmojiHubPriority = 35

	emojiHubCustomCategory     = "自定义"
	emojiHubRepositoryCategory = "表情包仓库"

	// The 1/10000 resolution is enough for a user-facing probability and keeps
	// the injected integer random source exact at both boundaries (0 and 1).
	emojiHubRateResolution = 10000

	// EmojiHubUnavailableText is deliberately explicit: the default build has
	// no offline image bytes and no remote source, so a successful placeholder
	// send must never be reported as a migrated emoji library.
	EmojiHubUnavailableText   = "表情包素材暂不可用：当前构建未内置离线素材。"
	emojiHubDisabledText      = "该表情分类已被禁用。"
	emojiHubNoCategoryText    = "当前没有可用的表情分类。"
	emojiHubCustomEmptyText   = "自定义表情素材暂不可用。"
	emojiHubCategoryEmptyText = "该表情分类暂无本地素材。"
	emojiHubFailureText       = "表情包获取失败，请稍后重试。"
	// emojiHubAccountNoMaterialText is the account-scoped state. EmojiHubUnavailableText
	// describes the whole build, which is no longer accurate once another account
	// can serve material, so this account-level text is used instead whenever a
	// configured account selector reports "no material".
	emojiHubAccountNoMaterialText = "当前账号没有可用的表情素材。"

	// emojiImagePrefix is the only image source accepted at the output
	// boundary. Remote URLs, file paths and other schemes are rejected without
	// being opened, downloaded or resolved.
	emojiImagePrefix = "base64://"

	// emojiImageMaxBytes mirrors sdk.MaxRenderImageBytes: 8 MiB is the plugin
	// image budget, and it is enforced on decoded bytes, not on the base64 text.
	emojiImageMaxBytes = sdk.MaxRenderImageBytes

	// emojiImageMaxSide and emojiImageMaxPixels bound what a full decode
	// may allocate. A 4096x2048 image is exactly 8 Mi pixels; anything larger is
	// rejected before pixel allocation. The same bounds apply to every GIF frame
	// and to the sum of all frames.
	emojiImageMaxSide   = 4096
	emojiImageMaxPixels = 8 << 20

	// emojiImageMaxGIFrames keeps an animated GIF's aggregate decoded pixels within
	// the same budget; stdlib gif.DecodeAll allocates every frame.
	emojiImageMaxGIFrames = 64
)

// errEmojiImageInvalid marks every rejected image. The sentinel and its wrapped
// detail stay plugin-internal; users only see emojiHubFailureText or, for the
// library loader, a startup error naming the offending file.
var errEmojiImageInvalid = errors.New("logier: invalid inline image")

// errEmojiHubMaterialUnavailable marks a provider that has no offline bytes.
// It is a plugin-internal sentinel; its text is never shown to users.
var errEmojiHubMaterialUnavailable = errors.New("logier.emojihub: no offline material")

// emojiHubIndexData is the legacy EmojiIndex.json copied verbatim. It is an
// index of file names per category, not the images themselves: the default
// build cannot serve it without a provider, which is why the default reply is
// the explicit "素材暂不可用" text rather than a placeholder image.
//
//go:embed assets/emoji_index.json
var emojiHubIndexData []byte

// emojiHubRule is one ordered entry of EmojiReg.json. The slice order is the
// JSON file order and is the tie-breaker when several rules match one message,
// matching the legacy Object.entries().find() behaviour without Go map
// iteration randomness.
type emojiHubRule struct {
	Pattern  string
	Category string
	regex    *regexp.Regexp
}

// emojiHubRules preserves the exact legacy order, spelling and case of all 23
// rules. Patterns are anchored; aliases are case-sensitive (`aqua` is not
// `Aqua` unless the original listed it).
var emojiHubRules = []emojiHubRule{
	{Pattern: `^#?(emojihub|表情包仓库|表情包)$`, Category: "表情包仓库"},
	{Pattern: `^#?(阿夸|aqua)(表情包)?$`, Category: "阿夸"},
	{Pattern: `^#?(阿尼亚)(表情包)?$`, Category: "阿尼亚"},
	{Pattern: `^#?(白圣女|白圣)(表情包)?$`, Category: "白圣女"},
	{Pattern: `^#?(柴郡|chaiq|柴郡猫)(表情包)?$`, Category: "柴郡"},
	{Pattern: `^#?(甘城猫猫|nacho|Nacho)(表情包)?$`, Category: "甘城猫猫"},
	{Pattern: `^#?(狗妈|nana|Nana|神乐七奈)(表情包)?$`, Category: "狗妈"},
	{Pattern: `^#?(吉伊卡哇|chiikawa|Chiikawa|chikawa|Chikawa|乌萨奇)(表情包)?$`, Category: "吉伊卡哇"},
	{Pattern: `^#?(龙图|long|Long|龙)(表情包)?$`, Category: "龙图"},
	{Pattern: `^#?(猫猫虫咖波|猫猫虫|capoo|Capoo|咖波)(表情包)?$`, Category: "猫猫虫咖波"},
	{Pattern: `^#?(小黑子|坤图|ikun)(表情包)?$`, Category: "小黑子"},
	{Pattern: `^#?(亚托莉|亚托利|atri|ATRI)(表情包)?$`, Category: "亚托莉"},
	{Pattern: `^#?(真寻酱|绪山真寻|小真寻|真寻)(表情包)?$`, Category: "真寻酱"},
	{Pattern: `^#?(七濑胡桃|胡桃酱|Menhera|menhera)(表情包)?$`, Category: "七濑胡桃"},
	{Pattern: `^#?(小狐狸|兽耳酱|Kemomimi|kemomimi)(表情包)?$`, Category: "小狐狸"},
	{Pattern: `^#?(喵内|喵内酱)(表情包)?$`, Category: "喵内"},
	{Pattern: `^#?(波奇|孤独摇滚|bochi|Bochi|BOCHI)(表情包)?$`, Category: "孤独摇滚"},
	{Pattern: `^#?(心海|珊瑚宫心海|小心海|心海酱)(表情包)?$`, Category: "心海"},
	{Pattern: `^#?(时雨羽衣|羽衣|UI|羽衣妈妈)(表情包)?$`, Category: "羽衣"},
	{Pattern: `^#?(天宫心|阿喵喵)(表情包)?$`, Category: "阿喵喵"},
	{Pattern: `^#?(3bk|3笨蛋|三笨蛋)(表情包)?$`, Category: "3bk"},
	{Pattern: `^#?(碧蓝档案|ba|BA)(表情包)?$`, Category: "碧蓝档案"},
	{Pattern: `^#?(自定义表情包|我的表情包)$`, Category: "自定义"},
}

// EmojiHubOptions injects the two external edges: randomness and material
// acquisition. Zero values are safe: Rand uses math/rand's concurrency-safe
// global source and Emoji is an explicit no-material provider, not the poke
// placeholder generator.
type EmojiHubOptions struct {
	Rand  func(n int) int
	Emoji EmojiProvider
	// EmojiForAccount optionally selects one read-only provider per accepted
	// event from the bot account. A nil selector keeps the legacy Emoji wiring;
	// when it is set, its answer (including nil) is authoritative.
	EmojiForAccount EmojiProviderForAccount
}

// NewEmojiHub creates the emoji repository plugin.
func NewEmojiHub(opts EmojiHubOptions) sdk.Plugin {
	random := opts.Rand
	if random == nil {
		random = rand.Intn
	}
	emoji := opts.Emoji
	if emoji == nil {
		emoji = emojiHubUnavailableProvider{}
	}
	return &emojiHubPlugin{
		random: random,
		emoji:  emojiSelection{selector: opts.EmojiForAccount, legacy: emoji},
		index:  loadEmojiHubIndex(),
		rules:  compileEmojiHubRules(),
	}
}

type emojiHubUnavailableProvider struct{}

func (emojiHubUnavailableProvider) Emoji(context.Context, string) (sdk.Segment, error) {
	return sdk.Segment{}, errEmojiHubMaterialUnavailable
}

type emojiHubCategory struct {
	Name  string
	Items []string
}

type emojiHubPlugin struct {
	random func(n int) int
	emoji  emojiSelection
	index  []emojiHubCategory
	rules  []emojiHubRule
}

// loadEmojiHubIndex decodes the ordered JSON object. A map would lose the file
// order and make the general-repository selection unstable.
func loadEmojiHubIndex() []emojiHubCategory {
	decoder := json.NewDecoder(bytes.NewReader(emojiHubIndexData))
	token, err := decoder.Token()
	if err != nil {
		panic(fmt.Sprintf("logier.emojihub: decode index: %v", err))
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		panic("logier.emojihub: index is not a JSON object")
	}
	var categories []emojiHubCategory
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			panic(fmt.Sprintf("logier.emojihub: read index key: %v", err))
		}
		name, ok := token.(string)
		if !ok || strings.TrimSpace(name) == "" {
			panic("logier.emojihub: index has an empty category name")
		}
		var items []string
		if err := decoder.Decode(&items); err != nil {
			panic(fmt.Sprintf("logier.emojihub: decode category %q: %v", name, err))
		}
		if len(items) == 0 {
			panic(fmt.Sprintf("logier.emojihub: category %q has no items", name))
		}
		categories = append(categories, emojiHubCategory{Name: name, Items: items})
	}
	if len(categories) != 21 {
		panic(fmt.Sprintf("logier.emojihub: index has %d categories, want 21", len(categories)))
	}
	return categories
}

func compileEmojiHubRules() []emojiHubRule {
	rules := make([]emojiHubRule, len(emojiHubRules))
	copy(rules, emojiHubRules)
	for index := range rules {
		expression, err := compileAnchoredPattern(rules[index].Pattern)
		if err != nil {
			panic(fmt.Sprintf("logier.emojihub: compile rule %q: %v", rules[index].Pattern, err))
		}
		rules[index].regex = expression
	}
	return rules
}

// compileAnchoredPattern compiles one legacy rule. The legacy gate was
// "^(" + join(patterns, "|") + ")$"; because every pattern already carries its
// own anchors, matching each pattern individually is equivalent and keeps the
// first-match order explicit.
func compileAnchoredPattern(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile(pattern)
}

// emojiHubCombinedPattern is the rule registered with the manager: the legacy
// single rule exposing all 23 alternatives.
func emojiHubCombinedPattern() string {
	patterns := make([]string, len(emojiHubRules))
	for index := range emojiHubRules {
		patterns[index] = emojiHubRules[index].Pattern
	}
	return "^(" + strings.Join(patterns, "|") + ")$"
}

func (p *emojiHubPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           EmojiHubPluginID,
		Version:      EmojiHubVersion,
		Priority:     EmojiHubPriority,
		Description:  "表情包仓库",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (p *emojiHubPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID:          "logier.emojihub.reply",
		Event:       "message",
		Pattern:     emojiHubCombinedPattern(),
		Description: "按角色别名抽取对应表情包",
	}, p.handle)
}

func (p *emojiHubPlugin) Start(context.Context) error { return nil }

func (p *emojiHubPlugin) Stop(context.Context) error { return nil }

type emojiHubBlacklistEntry struct {
	Group      string
	Categories []string
}

type emojiHubSettings struct {
	enabled    bool
	customRate float64
	blacklist  []emojiHubBlacklistEntry
}

func (s emojiHubSettings) excludedCategories(groupID int64) []string {
	if groupID > 0 {
		group := strconv.FormatInt(groupID, 10)
		for _, entry := range s.blacklist {
			if entry.Group == group {
				return entry.Categories
			}
		}
	}
	for _, entry := range s.blacklist {
		if entry.Group == "default" {
			return entry.Categories
		}
	}
	return nil
}

// readEmojiHubSettings re-reads the view on every event so a configuration
// reload takes effect on the next message. Malformed values fall back to
// documented defaults instead of failing the command; custom_rate is clamped
// to [0, 1] like the poke plugin.
func readEmojiHubSettings(view sdk.ConfigView) emojiHubSettings {
	settings := emojiHubSettings{enabled: true}
	if view == nil {
		return settings
	}
	if raw, ok := view.Get("enabled"); ok {
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err == nil {
			settings.enabled = enabled
		}
	}
	if raw, ok := view.Get("custom_rate"); ok {
		var rate float64
		if err := json.Unmarshal(raw, &rate); err == nil && !math.IsNaN(rate) && !math.IsInf(rate, 0) {
			switch {
			case rate < 0:
				settings.customRate = 0
			case rate > 1:
				settings.customRate = 1
			default:
				settings.customRate = rate
			}
		}
	}
	if raw, ok := view.Get("blacklist"); ok {
		settings.blacklist = parseEmojiHubBlacklist(raw)
	}
	return settings
}

func parseEmojiHubBlacklist(raw json.RawMessage) []emojiHubBlacklistEntry {
	var objects []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &objects); err != nil {
		return nil
	}
	var entries []emojiHubBlacklistEntry
	for _, object := range objects {
		group, ok := parseEmojiHubGroup(object["group"])
		if !ok {
			continue
		}
		entry := emojiHubBlacklistEntry{Group: group}
		if categoriesRaw, ok := object["categories"]; ok {
			var categories []string
			if err := json.Unmarshal(categoriesRaw, &categories); err != nil {
				continue
			}
			for _, category := range categories {
				if trimmed := strings.TrimSpace(category); trimmed != "" {
					entry.Categories = append(entry.Categories, trimmed)
				}
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

func parseEmojiHubGroup(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		trimmed := strings.TrimSpace(text)
		return trimmed, trimmed != ""
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil && number == math.Trunc(number) {
		return strconv.FormatInt(int64(number), 10), true
	}
	return "", false
}

func (p *emojiHubPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	settings := readEmojiHubSettings(c.Config)
	if !settings.enabled {
		return sdk.Next, nil
	}
	text := messageText(c.Event)
	category, ok := p.matchCategory(text)
	if !ok {
		// The manager already gated on the combined pattern; a miss here means
		// the pattern table and the gate diverged, which tests prevent.
		return sdk.Next, nil
	}
	// One selection per accepted event: the category list, the repository pool
	// and the selected image all come from this one provider.
	provider, hasMaterial := p.emoji.selectForAccount(c.Event.SelfID)

	excluded := settings.excludedCategories(c.Event.GroupID)
	if emojiHubContains(excluded, category) {
		return p.replyText(ctx, c, emojiHubDisabledText)
	}
	if !hasMaterial {
		// Authoritative per-account no-material state. It must not reuse the
		// build-level "this build has no offline material" text, because other
		// accounts may have material, and it must not try a placeholder provider.
		return p.replyText(ctx, c, emojiHubAccountNoMaterialText)
	}

	// Repository: custom resources first when configured and not blacklisted.
	if category == emojiHubRepositoryCategory {
		if !emojiHubContains(excluded, emojiHubCustomCategory) && settings.customRate > 0 {
			threshold := int(settings.customRate * emojiHubRateResolution)
			if p.random(emojiHubRateResolution) < threshold {
				return p.sendCategory(ctx, c, provider, emojiHubCustomCategory)
			}
		}
		candidates := make([]string, 0, len(p.index))
		available := emojiHubAvailableCategories(provider)
		for _, entry := range p.index {
			if emojiHubContains(excluded, entry.Name) {
				continue
			}
			// A sparse provider (the offline library) only advertises the
			// categories it can serve. Providers without the optional lister
			// keep the legacy pool unchanged.
			if available != nil && !available[entry.Name] {
				continue
			}
			candidates = append(candidates, entry.Name)
		}
		if len(candidates) == 0 {
			return p.replyText(ctx, c, emojiHubNoCategoryText)
		}
		category = candidates[p.pick(len(candidates))]
	}

	return p.sendCategory(ctx, c, provider, category)
}

func (p *emojiHubPlugin) matchCategory(text string) (string, bool) {
	for _, rule := range p.rules {
		if rule.regex.MatchString(text) {
			return rule.Category, true
		}
	}
	return "", false
}

func (p *emojiHubPlugin) pick(n int) int {
	if n <= 0 {
		return 0
	}
	index := p.random(n) % n
	if index < 0 {
		index += n
	}
	return index
}

// emojiHubAvailableCategories returns the sparse provider's category list as a
// set. A nil map means the provider does not implement EmojiCategoryLister and
// the legacy 21-category pool applies unchanged. An empty (non-nil) map means
// the provider advertised no categories, so the repository has no candidates.
// The provider must be the one this event already selected.
func emojiHubAvailableCategories(provider EmojiProvider) map[string]bool {
	lister, ok := provider.(EmojiCategoryLister)
	if !ok {
		return nil
	}
	names := lister.EmojiCategories()
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// sendCategory is the only material-acquisition path. It validates the
// event-local provider's segment and never forwards provider errors, empty
// segments or non-image segments to the protocol side.
func (p *emojiHubPlugin) sendCategory(ctx context.Context, c *sdk.Context, provider EmojiProvider, category string) (sdk.Result, error) {
	if err := ctx.Err(); err != nil {
		return sdk.Stop, nil
	}
	segment, err := provider.Emoji(ctx, category)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return sdk.Stop, nil
		}
		if errors.Is(err, errEmojiHubMaterialUnavailable) {
			if category == emojiHubCustomCategory {
				return p.replyText(ctx, c, emojiHubCustomEmptyText)
			}
			return p.replyText(ctx, c, EmojiHubUnavailableText)
		}
		if errors.Is(err, ErrEmojiCategoryEmpty) {
			if category == emojiHubCustomCategory {
				return p.replyText(ctx, c, emojiHubCustomEmptyText)
			}
			return p.replyText(ctx, c, emojiHubCategoryEmptyText)
		}
		return p.replyText(ctx, c, emojiHubFailureText)
	}
	if segment.Type != "image" {
		return p.replyText(ctx, c, emojiHubFailureText)
	}
	verified, ok := emojiImageVerifySegment(segment)
	if !ok {
		return p.replyText(ctx, c, emojiHubFailureText)
	}
	_, replyErr := c.Reply(ctx, verified)
	return sdk.Stop, replyErr
}

// emojiImageVerifySegment is the single output contract shared by emojihub,
// poke and the offline library: it accepts exactly one inline "base64://" image
// payload of a standard-library format (PNG, JPEG or GIF), proves the payload
// decodes completely within the byte/dimension budget, and rebuilds a minimal
// image segment from the verified bytes. Provider-only fields such as url/summary
// are dropped, so a rejected source can never reach the protocol side. GIF bytes
// are forwarded unchanged, preserving animation.
func emojiImageVerifySegment(segment sdk.Segment) (sdk.Segment, bool) {
	if segment.Type != "image" {
		return sdk.Segment{}, false
	}
	file, ok := segment.Data["file"].(string)
	if !ok || file == "" {
		return sdk.Segment{}, false
	}
	data, err := emojiImageDecodeInline(file)
	if err != nil {
		return sdk.Segment{}, false
	}
	return sdk.Segment{
		Type: "image",
		Data: map[string]any{"file": emojiImagePrefix + base64.StdEncoding.EncodeToString(data)},
	}, true
}

// emojiImageDecodeInline rejects every non-inline source before any IO and
// bounds both the encoded text and the decoded payload before decoding.
func emojiImageDecodeInline(file string) ([]byte, error) {
	if !strings.HasPrefix(file, emojiImagePrefix) {
		return nil, fmt.Errorf("%w: unsupported source", errEmojiImageInvalid)
	}
	encoded := file[len(emojiImagePrefix):]
	if encoded == "" {
		return nil, fmt.Errorf("%w: empty base64 payload", errEmojiImageInvalid)
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(emojiImageMaxBytes) {
		return nil, fmt.Errorf("%w: encoded payload exceeds the %d-byte budget", errEmojiImageInvalid, emojiImageMaxBytes)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64", errEmojiImageInvalid)
	}
	if len(data) == 0 || len(data) > emojiImageMaxBytes {
		return nil, fmt.Errorf("%w: decoded payload exceeds the %d-byte budget", errEmojiImageInvalid, emojiImageMaxBytes)
	}
	if err := emojiImageValidateBytes(data); err != nil {
		return nil, err
	}
	return data, nil
}

// emojiImageValidateBytes is the single image-validation implementation: the
// offline library loader calls it at startup, and emojihub/poke call it at the
// inline output boundary. DecodeConfig alone is not enough: it only reads the
// header, so each format is decoded fully after the dimension budget is checked.
func emojiImageValidateBytes(data []byte) error {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: unreadable image header", errEmojiImageInvalid)
	}
	if config.Width <= 0 || config.Height <= 0 {
		return fmt.Errorf("%w: invalid image dimensions", errEmojiImageInvalid)
	}
	if config.Width > emojiImageMaxSide || config.Height > emojiImageMaxSide {
		return fmt.Errorf("%w: image side exceeds %d", errEmojiImageInvalid, emojiImageMaxSide)
	}
	if int64(config.Width)*int64(config.Height) > emojiImageMaxPixels {
		return fmt.Errorf("%w: image pixels exceed %d", errEmojiImageInvalid, emojiImageMaxPixels)
	}
	switch format {
	case "gif":
		if err := emojiImageValidateGIFStructure(data); err != nil {
			return err
		}
		frames, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("%w: corrupt gif", errEmojiImageInvalid)
		}
		if len(frames.Image) == 0 {
			return fmt.Errorf("%w: gif has no frames", errEmojiImageInvalid)
		}
		return nil
	case "png", "jpeg", "webp":
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("%w: corrupt %s", errEmojiImageInvalid, format)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported format %q", errEmojiImageInvalid, format)
	}
}

// emojiImageValidateGIFStructure walks the GIF block structure without
// decompressing frames. It bounds the frame count and aggregate pixels before
// gif.DecodeAll allocates them, and rejects truncated sub-block chains.
func emojiImageValidateGIFStructure(data []byte) error {
	const headerLength = 13 // 6-byte signature + 7-byte logical screen descriptor
	if len(data) < headerLength {
		return fmt.Errorf("%w: truncated gif header", errEmojiImageInvalid)
	}
	if signature := string(data[:6]); signature != "GIF87a" && signature != "GIF89a" {
		return fmt.Errorf("%w: invalid gif signature", errEmojiImageInvalid)
	}
	packed := data[10] // logical screen descriptor flags
	pos := headerLength
	if packed&0x80 != 0 {
		pos += 3 * (1 << ((packed & 0x07) + 1))
		if pos > len(data) {
			return fmt.Errorf("%w: truncated gif color table", errEmojiImageInvalid)
		}
	}
	frames := 0
	totalPixels := 0
	for {
		if pos >= len(data) {
			return fmt.Errorf("%w: gif has no trailer", errEmojiImageInvalid)
		}
		switch data[pos] {
		case 0x3B: // trailer
			if frames == 0 {
				return fmt.Errorf("%w: gif has no frames", errEmojiImageInvalid)
			}
			return nil
		case 0x21: // extension introducer: label + sub-block chain
			pos++
			if pos >= len(data) {
				return fmt.Errorf("%w: truncated gif extension", errEmojiImageInvalid)
			}
			pos++ // extension label
			next, ok := emojiImageSkipGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif extension data", errEmojiImageInvalid)
			}
			pos = next
		case 0x2C: // image descriptor: 9 bytes + optional table + LZW data
			if pos+10 > len(data) {
				return fmt.Errorf("%w: truncated gif image descriptor", errEmojiImageInvalid)
			}
			width := int(binary.LittleEndian.Uint16(data[pos+5 : pos+7]))
			height := int(binary.LittleEndian.Uint16(data[pos+7 : pos+9]))
			imagePacked := data[pos+9]
			pos += 10
			if imagePacked&0x80 != 0 {
				pos += 3 * (1 << ((imagePacked & 0x07) + 1))
				if pos > len(data) {
					return fmt.Errorf("%w: truncated gif local color table", errEmojiImageInvalid)
				}
			}
			if pos >= len(data) {
				return fmt.Errorf("%w: truncated gif image data", errEmojiImageInvalid)
			}
			pos++ // LZW minimum code size
			next, ok := emojiImageSkipGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif image data", errEmojiImageInvalid)
			}
			pos = next
			frames++
			if frames > emojiImageMaxGIFrames {
				return fmt.Errorf("%w: gif exceeds %d frames", errEmojiImageInvalid, emojiImageMaxGIFrames)
			}
			if width > emojiImageMaxSide || height > emojiImageMaxSide {
				return fmt.Errorf("%w: gif frame side exceeds %d", errEmojiImageInvalid, emojiImageMaxSide)
			}
			totalPixels += width * height
			if totalPixels > emojiImageMaxPixels {
				return fmt.Errorf("%w: gif frames exceed %d pixels", errEmojiImageInvalid, emojiImageMaxPixels)
			}
		default:
			return fmt.Errorf("%w: unknown gif block 0x%02x", errEmojiImageInvalid, data[pos])
		}
	}
}

func emojiImageSkipGIFSubBlocks(data []byte, pos int) (int, bool) {
	for {
		if pos >= len(data) {
			return 0, false
		}
		size := int(data[pos])
		pos++
		if size == 0 {
			return pos, true
		}
		if pos+size > len(data) {
			return 0, false
		}
		pos += size
	}
}

func (p *emojiHubPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	if err := ctx.Err(); err != nil {
		return sdk.Stop, nil
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

func emojiHubContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
