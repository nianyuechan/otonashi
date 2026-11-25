package logier

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The custom image command slice migrates the offline part of the legacy
// CustomApi.js app: an operator defines "literal message text -> local library
// category" pairs, and a message that exactly equals one configured literal
// sends one image from that category. It never downloads, resolves URLs, reads
// a path or watches a directory; material comes only from the shared read-only
// EmojiProvider snapshot injected by the application.
const (
	// CustomAPIPluginID is the stable identifier of the operator-defined image
	// command plugin.
	CustomAPIPluginID = "logier.customapi"
	// CustomAPIVersion is the plugin version reported by Descriptor.
	CustomAPIVersion = "0.1.0"
	// CustomAPIPriority keeps the legacy app at the very end of the chain. The
	// legacy CustomApi.js also used priority 5000. Running last only orders the
	// slices: an earlier slice that replies with sdk.Stop ends its own rule loop
	// and this slice still receives the event, so priority alone cannot prevent a
	// duplicate reply to a built-in command. The reservation check below is what
	// keeps a configured literal from duplicating an existing message command.
	CustomAPIPriority = 5000

	// CustomAPIDirectoryCommand is reserved for the bounded directory reply.
	// A configuration entry may not take it over.
	CustomAPIDirectoryCommand = "#图片指令"

	// customAPIMaxCommandsBytes bounds the raw JSON document before it is
	// decoded, so a pathological configuration cannot allocate first.
	customAPIMaxCommandsBytes = 32 << 10
	// customAPIMaxCommands bounds the number of entries. The directory reply and
	// the settings document share this limit.
	customAPIMaxCommands = 32
	// customAPIMaxFieldRunes bounds both command and category names. It matches
	// the emoji library's category limit, so every configured category can name
	// a library category.
	customAPIMaxFieldRunes = 64

	// customAPISettingsCache* bound the per-plugin memo of the commands parse.
	// The parsed value is immutable, but the cache still has an entry cap, a
	// byte cap, a TTL and LRU order so a long-lived process cannot accumulate
	// stale revisions or oversized operator documents.
	customAPISettingsCacheMaxEntries = 128
	customAPISettingsCacheMaxBytes   = 256 << 10
	customAPISettingsCacheTTL        = 10 * time.Minute

	// customAPIMissingText is the fixed reply for a configured command whose
	// category the provider cannot serve. It never includes the category name,
	// a path or provider error detail.
	customAPIMissingText = "该图片指令的素材分类暂无可用图片。"
	// customAPIFailureText is the fixed reply for a provider error or an
	// invalid provider output. Provider detail stays internal.
	customAPIFailureText = "图片指令获取失败，请稍后重试。"
	// customAPIAccountNoMaterialText is the account-scoped state: the configured
	// command has no material for this account. It must not reuse the
	// category-level text, which would claim a category exists but is empty, and
	// it must not borrow another account's library.
	customAPIAccountNoMaterialText = "当前账号没有可用的图片指令素材。"

	// customAPIDirectoryHeaderText introduces the bounded directory list.
	customAPIDirectoryHeaderText = "【图片指令】发送以下完整命令即可获取本地图库图片："
	// customAPIDirectoryEmptyText is the accurate state for an enabled plugin
	// with no configured command.
	customAPIDirectoryEmptyText = "当前没有可用的图片指令。"
	// customAPIDirectoryNoMaterialText is the accurate state for configured
	// commands whose categories the current snapshot cannot serve. It never
	// names a category, path or URL.
	customAPIDirectoryNoMaterialText = "已配置的图片指令暂无可发送素材。"
	// customAPIDirectoryReservedText is the accurate state for configured
	// commands that an existing message rule already owns. Material may exist,
	// so it must never reuse the missing-material wording.
	customAPIDirectoryReservedText = "已配置的图片指令与现有消息命令重名，未启用。"
	// customAPIDirectoryMixedText is the state where both reasons apply at once.
	// It names neither source, so a bounded directory cannot leak one.
	customAPIDirectoryMixedText = "已配置的图片指令暂不可用：部分与现有消息命令重名，部分素材分类没有可用图片。"
)

// errCustomAPIInvalid marks a rejected command list. The whole list is
// dropped: there is no partial configuration and no widened matching.
var errCustomAPIInvalid = errors.New("logier.customapi: invalid commands")

// CustomAPICommand is one operator-defined literal command and its library
// category. It is a value type, so a parsed snapshot cannot alias the view.
type CustomAPICommand struct {
	Command  string
	Category string
}

// customAPISettings is the per-message snapshot of the plugin settings.
// valid is false when the commands value is malformed or over budget; an
// invalid list behaves like an empty one and never calls the provider.
type customAPISettings struct {
	enabled  bool
	commands []CustomAPICommand
	valid    bool
}

// customAPISettingsCacheKey identifies one published settings view. A bare
// revision is not enough: the same revision can project different effective
// commands for different accounts and groups. The raw commands bytes are
// checked separately on every hit, so two independent registries that happen
// to share a revision still cannot leak one scene's commands into another.
type customAPISettingsCacheKey struct {
	revision uint64
	account  int64
	group    int64
}

type customAPISettingsCacheEntry struct {
	key      customAPISettingsCacheKey
	settings customAPISettings
	raw      []byte
	bytes    int
	expires  time.Time
}

// customAPISettingsCache is a bounded LRU memo of the decoded command table.
// It only stores immutable settings values; the command slice is never mutated
// by the handler, the directory reply or the exported helpers. Reads and writes
// may arrive from concurrent events, so every mutation happens under mu.
type customAPISettingsCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	ttl        time.Duration
	now        func() time.Time
	entries    map[customAPISettingsCacheKey]*list.Element
	order      *list.List
	bytes      int
}

func newCustomAPISettingsCache(maxEntries, maxBytes int, ttl time.Duration, now func() time.Time) *customAPISettingsCache {
	if now == nil {
		now = time.Now
	}
	return &customAPISettingsCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		now:        now,
		entries:    make(map[customAPISettingsCacheKey]*list.Element),
		order:      list.New(),
	}
}

func customAPISettingsCacheSize(raw []byte, settings customAPISettings) int {
	// The raw document dominates; the per-command estimate covers the two
	// strings and the slice slot without pretending to be exact.
	size := len(raw) + 64
	for _, command := range settings.commands {
		size += len(command.Command) + len(command.Category) + 32
	}
	return size
}

// get returns one immutable settings snapshot only when the entry is current
// and its commands document is byte-identical to this request's raw value. A
// stale or mismatched entry is dropped instead of being served.
func (c *customAPISettingsCache) get(key customAPISettingsCacheKey, raw []byte) (customAPISettings, bool) {
	if c == nil {
		return customAPISettings{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		return customAPISettings{}, false
	}
	entry := element.Value.(*customAPISettingsCacheEntry)
	if c.ttl > 0 && !c.now().Before(entry.expires) {
		c.removeLocked(element)
		return customAPISettings{}, false
	}
	if !bytes.Equal(entry.raw, raw) {
		c.removeLocked(element)
		return customAPISettings{}, false
	}
	c.order.MoveToFront(element)
	return entry.settings, true
}

func (c *customAPISettingsCache) put(key customAPISettingsCacheKey, settings customAPISettings, raw []byte) {
	if c == nil || c.maxEntries <= 0 || c.maxBytes <= 0 {
		return
	}
	rawCopy := append([]byte(nil), raw...)
	size := customAPISettingsCacheSize(rawCopy, settings)
	if size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	expires := time.Time{}
	if c.ttl > 0 {
		expires = c.now().Add(c.ttl)
	}
	if element, ok := c.entries[key]; ok {
		entry := element.Value.(*customAPISettingsCacheEntry)
		c.bytes -= entry.bytes
		entry.settings = settings
		entry.raw = rawCopy
		entry.bytes = size
		entry.expires = expires
		c.bytes += size
		c.order.MoveToFront(element)
		c.evictLocked()
		return
	}
	element := c.order.PushFront(&customAPISettingsCacheEntry{
		key: key, settings: settings, raw: rawCopy, bytes: size, expires: expires,
	})
	c.entries[key] = element
	c.bytes += size
	c.evictLocked()
}

func (c *customAPISettingsCache) evictLocked() {
	for c.order.Len() > c.maxEntries || c.bytes > c.maxBytes {
		element := c.order.Back()
		if element == nil {
			return
		}
		c.removeLocked(element)
	}
}

func (c *customAPISettingsCache) removeLocked(element *list.Element) {
	entry := element.Value.(*customAPISettingsCacheEntry)
	delete(c.entries, entry.key)
	c.order.Remove(element)
	c.bytes -= entry.bytes
	if c.bytes < 0 {
		c.bytes = 0
	}
}

// CustomAPIMaterial is the read-only description of what one provider can
// serve. The handler, the directory reply and the help menu share it so all
// three agree on "usable" instead of re-deriving it.
type CustomAPIMaterial struct {
	// Present is false when no provider was injected: the build has no material
	// at all, which is distinct from a provider with an empty category list.
	Present bool
	// Known is true when the provider implements EmojiCategoryLister, so
	// Categories is authoritative. A compatibility provider without the lister
	// keeps the legacy "try the configured category" behaviour instead of being
	// forced to grow the interface.
	Known      bool
	Categories []string
}

// CustomAPIMaterialFor reports the material snapshot of one provider. A nil
// provider is the explicit no-material state, never the poke placeholder.
func CustomAPIMaterialFor(provider EmojiProvider) CustomAPIMaterial {
	if provider == nil {
		return CustomAPIMaterial{}
	}
	lister, ok := provider.(EmojiCategoryLister)
	if !ok {
		return CustomAPIMaterial{Present: true}
	}
	names := lister.EmojiCategories()
	material := CustomAPIMaterial{Present: true, Known: true, Categories: make([]string, 0, len(names))}
	for _, name := range names {
		if name != "" {
			material.Categories = append(material.Categories, name)
		}
	}
	return material
}

// Usable reports whether a configured category can be served right now.
func (m CustomAPIMaterial) Usable(category string) bool {
	if !m.Present {
		return false
	}
	if !m.Known {
		return true
	}
	for _, name := range m.Categories {
		if name == category {
			return true
		}
	}
	return false
}

// CustomAPIReservedFunc reports whether one literal command is already claimed
// by another message rule in this deployment. The application supplies it from
// the live plugin registry. The function must be read-only and safe for
// concurrent use: it may inspect registered rules, but it must not run another
// handler or provider while a manager lock is held. A nil function means "no
// reservation source", so a standalone construction keeps the unguarded
// behaviour.
type CustomAPIReservedFunc func(command string) bool

// CustomAPIOptions injects the shared read-only material provider. A nil
// provider is an explicit "no material" state: the plugin answers with the
// fixed missing-material text and never falls back to the poke placeholder.
type CustomAPIOptions struct {
	Emoji EmojiProvider
	// EmojiForAccount optionally selects one read-only provider per accepted
	// event from the bot account. A nil selector keeps the legacy Emoji wiring;
	// when it is set, its answer (including nil) is authoritative for the
	// handler, the directory reply and the help visibility helper.
	EmojiForAccount EmojiProviderForAccount
	// Reserved is the narrow read-only collision check. The handler, the
	// directory reply and the help visibility helper share it, so a literal
	// owned by an existing message command is silently skipped everywhere
	// instead of producing a second reply.
	Reserved CustomAPIReservedFunc
}

// NewCustomAPI creates the operator-defined image command plugin.
func NewCustomAPI(opts CustomAPIOptions) sdk.Plugin {
	emoji := opts.Emoji
	if emoji == nil {
		emoji = customAPIUnavailableProvider{}
	}
	return &customAPIPlugin{
		emoji:    emojiSelection{selector: opts.EmojiForAccount, legacy: emoji},
		reserved: opts.Reserved,
		cache: newCustomAPISettingsCache(
			customAPISettingsCacheMaxEntries,
			customAPISettingsCacheMaxBytes,
			customAPISettingsCacheTTL,
			time.Now,
		),
	}
}

// customAPIUnavailableProvider is the explicit no-material provider. It is not
// the poke placeholder generator: a successful send must never be mistaken for
// migrated material. It implements the optional lister with an empty list, so
// the directory reply and the help menu report "no material" instead of
// advertising configured commands.
type customAPIUnavailableProvider struct{}

func (customAPIUnavailableProvider) Emoji(context.Context, string) (sdk.Segment, error) {
	return sdk.Segment{}, ErrEmojiCategoryEmpty
}

func (customAPIUnavailableProvider) EmojiCategories() []string { return nil }

type customAPIPlugin struct {
	emoji    emojiSelection
	reserved CustomAPIReservedFunc
	// cache memoizes the decoded command table for published settings views.
	// It never stores a provider, a reply or account state.
	cache *customAPISettingsCache
}

func (p *customAPIPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           CustomAPIPluginID,
		Version:      CustomAPIVersion,
		Priority:     CustomAPIPriority,
		Description:  "自定义图片/文字指令",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

// Register installs one late rule without a regular expression: the command
// set is configuration, not code, so it cannot be compiled into the rule. The
// handler re-reads the settings for every message and matches the full text
// literally before it touches the provider.
func (p *customAPIPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID:          "logier.customapi.command",
		Event:       "message",
		Description: "按 plugins.settings 中配置的字面量指令回复",
	}, p.handle)
}

func (p *customAPIPlugin) Start(context.Context) error { return nil }

func (p *customAPIPlugin) Stop(context.Context) error { return nil }

func (p *customAPIPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	// Exactly one settings read per message: the snapshot below is independent
	// of any later reload and of the caller's map. The published snapshot may
	// reuse an already decoded command table; provider selection and command
	// attribution stay per request below. The common path calls the input
	// reader directly so a message without a commands field does not pay for
	// an extra wrapper call or any cache bookkeeping.
	settings, raw, cacheable := customAPISettingsInput(c.Config)
	if cacheable {
		settings = p.cachedSettings(c, settings, raw)
	}
	if !settings.enabled {
		return sdk.Next, nil
	}
	text := messageText(c.Event)
	// One selection per accepted event: the single-command path and the bounded
	// directory below both use this one local provider.
	provider, hasMaterial := p.emoji.selectForAccount(c.Event.SelfID)
	if text == CustomAPIDirectoryCommand {
		return p.replyDirectory(ctx, c, settings, provider)
	}
	if !settings.valid {
		return sdk.Next, nil
	}
	entry, ok := settings.lookup(text)
	if !ok {
		return sdk.Next, nil
	}
	if p.isReserved(c, entry.Command) {
		// The literal is already owned by another message rule (for example a
		// built-in greeting): stay silent instead of adding a second reply.
		// sdk.Stop is plugin-local, so the earlier rule cannot suppress this
		// handler; the shared reservation filter is what prevents the duplicate.
		return sdk.Next, nil
	}
	if !hasMaterial {
		// Authoritative per-account no-material state: answer accurately instead
		// of calling a nil provider or borrowing the legacy/placeholder provider.
		return p.replyText(ctx, c, customAPIAccountNoMaterialText)
	}
	return p.sendCategory(ctx, c, provider, entry.Category)
}

// isReserved reports whether this literal is claimed by another message rule.
// The legacy injected function remains for standalone constructions; a manager
// context additionally supplies the standard SDK arbitration view, so the
// application no longer has to inject a command-specific closure. Both sources
// are read-only and must not touch a handler or provider.
func (p *customAPIPlugin) isReserved(c *sdk.Context, command string) bool {
	if p.reserved != nil && p.reserved(command) {
		return true
	}
	return c != nil && c.Commands != nil && c.Commands.ClaimsLiteral(command)
}

// replyDirectory answers the reserved directory command with bounded text only.
// It lists exactly the commands the handler would accept and the help menu
// would advertise: the same settings parse, the same reservation filter and the
// same category intersection. The fixed command is answered before any
// reservation test, so the slice can never hide its own directory. A disabled
// plugin returns Next before this point, so "enabled=false" never produces a
// directory.
func (p *customAPIPlugin) replyDirectory(ctx context.Context, c *sdk.Context, settings customAPISettings, provider EmojiProvider) (sdk.Result, error) {
	if err := ctx.Err(); err != nil {
		return sdk.Stop, nil
	}
	// A nil event-local provider is the authoritative "this account has no
	// material" state, so the bounded directory reports the configured-but-empty
	// state instead of advertising commands.
	material := CustomAPIMaterialFor(provider)
	usability := classifyCustomAPICommands(settings, material, func(command string) bool {
		return p.isReserved(c, command)
	})
	var text string
	switch {
	case len(usability.usable) > 0:
		var builder strings.Builder
		builder.WriteString(customAPIDirectoryHeaderText)
		for _, command := range usability.usable {
			builder.WriteString("\n· ")
			builder.WriteString(command.Command)
		}
		fmt.Fprintf(&builder, "\n共 %d 条，素材仅来自本地图库。", len(usability.usable))
		text = builder.String()
	case len(settings.commands) == 0:
		text = customAPIDirectoryEmptyText
	case usability.materialBlocked == 0:
		// Every configured command is owned by an existing message rule. The
		// material may be present, so this must not claim the library is empty.
		text = customAPIDirectoryReservedText
	case usability.reservedBlocked == 0:
		// Commands are configured but the snapshot cannot serve their categories.
		text = customAPIDirectoryNoMaterialText
	default:
		text = customAPIDirectoryMixedText
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

// CustomAPIUsableCommands returns the operator-defined commands that are usable
// in this scene. It is the one semantic shared by the handler, the directory
// reply and the application's help menu: enabled, a valid list, not claimed by
// another message rule, and a category the provider can serve. The returned
// slice is a fresh copy.
func CustomAPIUsableCommands(view sdk.ConfigView, provider EmojiProvider, reserved CustomAPIReservedFunc) []CustomAPICommand {
	return classifyCustomAPICommands(readCustomAPISettings(view), CustomAPIMaterialFor(provider), reserved).usable
}

// CustomAPIHelpVisible is the narrow read-only helper the application's help
// availability uses: it must be true only when the plugin would answer at least
// one command in this scene. It shares CustomAPIUsableCommands, so help cannot
// advertise a command the handler rejects or the directory does not list.
func CustomAPIHelpVisible(view sdk.ConfigView, provider EmojiProvider, reserved CustomAPIReservedFunc) bool {
	return len(CustomAPIUsableCommands(view, provider, reserved)) > 0
}

// customAPIUsability is the single classification the three surfaces share.
// Every configured command is counted once: a reserved literal is attributed to
// the reservation first, because the conflict is the blocking reason even when
// the category also has no material.
type customAPIUsability struct {
	usable          []CustomAPICommand
	reservedBlocked int
	materialBlocked int
}

func classifyCustomAPICommands(settings customAPISettings, material CustomAPIMaterial, reserved CustomAPIReservedFunc) customAPIUsability {
	var result customAPIUsability
	if !settings.enabled || !settings.valid {
		return result
	}
	result.usable = make([]CustomAPICommand, 0, len(settings.commands))
	for _, command := range settings.commands {
		if reserved != nil && reserved(command.Command) {
			result.reservedBlocked++
			continue
		}
		if !material.Usable(command.Category) {
			result.materialBlocked++
			continue
		}
		result.usable = append(result.usable, command)
	}
	return result
}

// lookup compares the full message text literally. Case, prefixes and extra
// body text never match; regular-expression metacharacters in a command are
// ordinary characters here.
func (s customAPISettings) lookup(text string) (CustomAPICommand, bool) {
	if text == "" {
		return CustomAPICommand{}, false
	}
	for _, entry := range s.commands {
		if entry.Command == text {
			return entry, true
		}
	}
	return CustomAPICommand{}, false
}

// sendCategory is the only material-acquisition path. It validates the
// event-local provider's segment through the shared inline-image boundary and
// returns the send error instead of retrying another image or swallowing it.
func (p *customAPIPlugin) sendCategory(ctx context.Context, c *sdk.Context, provider EmojiProvider, category string) (sdk.Result, error) {
	if err := ctx.Err(); err != nil {
		return sdk.Stop, nil
	}
	segment, err := provider.Emoji(ctx, category)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return sdk.Stop, nil
		}
		if errors.Is(err, ErrEmojiCategoryEmpty) {
			return p.replyText(ctx, c, customAPIMissingText)
		}
		return p.replyText(ctx, c, customAPIFailureText)
	}
	verified, ok := emojiImageVerifySegment(segment)
	if !ok {
		return p.replyText(ctx, c, customAPIFailureText)
	}
	_, replyErr := c.Reply(ctx, verified)
	return sdk.Stop, replyErr
}

func (p *customAPIPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	if err := ctx.Err(); err != nil {
		return sdk.Stop, nil
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

// settingsFor is the handler's one settings read. It returns an immutable
// snapshot for this event. A published view's decoded command table may be
// reused when the revision and the effective account/group identify the same
// view and the commands document is byte-identical; every other decision
// (provider, reservation, category usability, reply) still happens per request.
func (p *customAPIPlugin) settingsFor(c *sdk.Context) customAPISettings {
	if c == nil || c.Event == nil {
		if c == nil {
			return readCustomAPISettings(nil)
		}
		return readCustomAPISettings(c.Config)
	}
	settings, raw, cacheable := customAPISettingsInput(c.Config)
	if !cacheable {
		// Missing commands and disabled layers keep the documented defaults and
		// never enter the cache, so these paths do no cache bookkeeping at all.
		return settings
	}
	return p.cachedSettings(c, settings, raw)
}

// cachedSettings resolves one cacheable input. The caller has already checked
// c and c.Event. It owns the decode and the bounded memo; all request-local
// decisions remain in handle.
func (p *customAPIPlugin) cachedSettings(c *sdk.Context, settings customAPISettings, raw []byte) customAPISettings {
	key := customAPISettingsCacheKey{
		revision: c.Config.Revision(),
		account:  c.Event.SelfID,
		group:    c.Event.GroupID,
	}
	if cached, ok := p.cache.get(key, raw); ok {
		return cached
	}
	entries, err := decodeCustomAPICommands(raw)
	if err != nil {
		settings.commands = nil
		settings.valid = false
	} else {
		settings.commands = entries
	}
	p.cache.put(key, settings, raw)
	return settings
}

// customAPISettingsInput reads the enabled flag and, only when the slice is
// enabled, the raw commands value. It reports cacheable=false when enabled is
// false or when the commands field is absent: neither state has a command table
// to decode, and both must keep their existing zero-work behaviour. The
// returned raw bytes belong to the caller (ConfigView.Get returns a copy).
func customAPISettingsInput(view sdk.ConfigView) (settings customAPISettings, raw []byte, cacheable bool) {
	settings = customAPISettings{enabled: true, valid: true}
	if view == nil {
		return settings, nil, false
	}
	if value, ok := view.Get("enabled"); ok {
		// Same decoding rule as the other logier slices: only a JSON boolean is
		// authoritative, a malformed value keeps the documented enabled default,
		// and a JSON null decodes as false because Go's unmarshaler leaves a bool
		// untouched for null. The per-key policy is documented in the README.
		var enabled bool
		if err := json.Unmarshal(value, &enabled); err == nil {
			settings.enabled = enabled
		}
	}
	if !settings.enabled {
		// A disabled slice never reaches the directory, the handler's lookup or
		// the classifier. Skipping the commands read keeps the disabled path
		// cheaper than the old unconditional parse.
		return settings, nil, false
	}
	value, ok := view.Get("commands")
	if !ok {
		return settings, nil, false
	}
	return settings, value, true
}

// readCustomAPISettings reads the current ConfigView once and parses it into a
// value snapshot. Missing enabled means true; a missing commands field means no
// commands (valid); null, a wrong type, a non-array, a trailing token, more than
// 32 entries or a document above 32 KiB invalidates the whole list. An empty
// array [] is a valid explicit clear.
func readCustomAPISettings(view sdk.ConfigView) customAPISettings {
	settings, raw, cacheable := customAPISettingsInput(view)
	if !cacheable {
		return settings
	}
	entries, err := decodeCustomAPICommands(raw)
	if err != nil {
		settings.commands = nil
		settings.valid = false
		return settings
	}
	settings.commands = entries
	return settings
}

// decodeCustomAPICommands parses exactly one JSON array of two-field objects.
// Unknown fields, duplicate fields, non-string values, non-object entries and
// trailing content are rejected instead of being silently dropped or coerced.
func decodeCustomAPICommands(data []byte) ([]CustomAPICommand, error) {
	if len(data) > customAPIMaxCommandsBytes {
		return nil, fmt.Errorf("%w: commands document is %d bytes, limit %d",
			errCustomAPIInvalid, len(data), customAPIMaxCommandsBytes)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: read the opening token: %v", errCustomAPIInvalid, err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '[' {
		return nil, fmt.Errorf("%w: commands must be a JSON array", errCustomAPIInvalid)
	}
	entries := make([]CustomAPICommand, 0, customAPIMaxCommands)
	for decoder.More() {
		if len(entries) >= customAPIMaxCommands {
			return nil, fmt.Errorf("%w: more than %d commands", errCustomAPIInvalid, customAPIMaxCommands)
		}
		entry, err := decodeCustomAPICommand(decoder)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	closing, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: read the closing token: %v", errCustomAPIInvalid, err)
	}
	if delim, ok := closing.(json.Delim); !ok || delim != ']' {
		return nil, fmt.Errorf("%w: commands array is not closed", errCustomAPIInvalid)
	}
	if token, err := decoder.Token(); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("%w: trailing content after the commands array: %v", errCustomAPIInvalid, err)
		}
		return nil, fmt.Errorf("%w: trailing JSON value %v after the commands array", errCustomAPIInvalid, token)
	}
	if err := validateCustomAPIEntries(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func decodeCustomAPICommand(decoder *json.Decoder) (CustomAPICommand, error) {
	token, err := decoder.Token()
	if err != nil {
		return CustomAPICommand{}, fmt.Errorf("%w: read a command entry: %v", errCustomAPIInvalid, err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return CustomAPICommand{}, fmt.Errorf("%w: each command must be a JSON object", errCustomAPIInvalid)
	}
	var entry CustomAPICommand
	seenCommand, seenCategory := false, false
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return CustomAPICommand{}, fmt.Errorf("%w: read a command field name: %v", errCustomAPIInvalid, err)
		}
		key, ok := keyToken.(string)
		if !ok {
			return CustomAPICommand{}, fmt.Errorf("%w: command field name is not a string", errCustomAPIInvalid)
		}
		switch key {
		case "command":
			if seenCommand {
				return CustomAPICommand{}, fmt.Errorf("%w: duplicate field %q", errCustomAPIInvalid, key)
			}
			value, err := customAPIStringField(decoder, key)
			if err != nil {
				return CustomAPICommand{}, err
			}
			entry.Command, seenCommand = value, true
		case "category":
			if seenCategory {
				return CustomAPICommand{}, fmt.Errorf("%w: duplicate field %q", errCustomAPIInvalid, key)
			}
			value, err := customAPIStringField(decoder, key)
			if err != nil {
				return CustomAPICommand{}, err
			}
			entry.Category, seenCategory = value, true
		default:
			return CustomAPICommand{}, fmt.Errorf("%w: unknown field %q", errCustomAPIInvalid, key)
		}
	}
	closing, err := decoder.Token()
	if err != nil {
		return CustomAPICommand{}, fmt.Errorf("%w: read the entry closing token: %v", errCustomAPIInvalid, err)
	}
	if delim, ok := closing.(json.Delim); !ok || delim != '}' {
		return CustomAPICommand{}, fmt.Errorf("%w: command object is not closed", errCustomAPIInvalid)
	}
	if !seenCommand {
		return CustomAPICommand{}, fmt.Errorf("%w: command entry is missing %q", errCustomAPIInvalid, "command")
	}
	if !seenCategory {
		return CustomAPICommand{}, fmt.Errorf("%w: command entry is missing %q", errCustomAPIInvalid, "category")
	}
	return entry, nil
}

func customAPIStringField(decoder *json.Decoder, key string) (string, error) {
	value, err := decoder.Token()
	if err != nil {
		return "", fmt.Errorf("%w: read %q: %v", errCustomAPIInvalid, key, err)
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%w: field %q is not a string", errCustomAPIInvalid, key)
	}
	return text, nil
}

// validateCustomAPIEntries enforces the shared field contract and rejects
// duplicate commands. Every failure invalidates the whole list.
func validateCustomAPIEntries(entries []CustomAPICommand) error {
	seen := make(map[string]bool, len(entries))
	for index, entry := range entries {
		if err := validateCustomAPIField(entry.Command, "command"); err != nil {
			return fmt.Errorf("%w: entry %d: %v", errCustomAPIInvalid, index, err)
		}
		if entry.Command == CustomAPIDirectoryCommand {
			return fmt.Errorf("%w: entry %d uses the reserved %q command", errCustomAPIInvalid, index, CustomAPIDirectoryCommand)
		}
		if seen[entry.Command] {
			return fmt.Errorf("%w: entry %d repeats the command %q", errCustomAPIInvalid, index, entry.Command)
		}
		seen[entry.Command] = true
		if err := validateCustomAPIField(entry.Category, "category"); err != nil {
			return fmt.Errorf("%w: entry %d: %v", errCustomAPIInvalid, index, err)
		}
	}
	return nil
}

func validateCustomAPIField(value, name string) error {
	if value == "" {
		return fmt.Errorf("%s is empty", name)
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("%s %q has surrounding whitespace", name, value)
	}
	if utf8.RuneCountInString(value) > customAPIMaxFieldRunes {
		return fmt.Errorf("%s %q exceeds %d characters", name, value, customAPIMaxFieldRunes)
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return fmt.Errorf("%s %q contains a control character", name, value)
		}
	}
	return nil
}
