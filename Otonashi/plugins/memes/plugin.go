// Package memes ports the 土块 (earth-k-plugin) meme generator to Otonashi.
// The full 768-template / 1090-keyword corpus is embedded, and generation still
// goes to the same remote meme-generator API. The hot accept path is a lock-free
// rune trie, and remote work is bounded by a concurrency cap, singleflight
// merging and an LRU+TTL result cache, so ordinary chat pays only a few
// nanoseconds and repeated memes never touch the network twice.
package memes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable identifier of the 土块 meme generator slice.
	PluginID = "memes.core"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority runs after the logier help slice (37).
	Priority = 38

	memeTogglePattern = `^#?土块表情(开启|关闭)$`
	memeListPattern   = `^#?土块表情列表(\s+.*)?$`

	memeListFilterLimit = 20
	memeListTagLimit    = 10
)

// Options injects the network edge, cache budgets and test hooks. The zero
// value uses the public generator, the default avatar provider and production
// cache/concurrency defaults.
type Options struct {
	// BaseURL overrides the meme-generator API root (defaults to DefaultMemeBaseURL).
	BaseURL string
	// HTTPClient is a test-only override; production uses the pooled client.
	HTTPClient *http.Client
	// AvatarURL builds the fallback avatar URL for a user id. Nil uses the
	// standard qlogo endpoint, mirroring the JS plugin.
	AvatarURL func(userID int64) string
	// MaxConcurrent bounds simultaneous remote generations.
	MaxConcurrent int
	// CacheTTL bounds how long an identical generated image is reused.
	CacheTTL time.Duration
	// Now is the cache clock; tests may inject a fixed clock.
	Now func() time.Time
	// Logger receives lifecycle diagnostics; nil discards them.
	Logger *slog.Logger
}

type plugin struct {
	index     *memeIndex
	client    *memeClient
	avatarURL func(userID int64) string
	logger    *slog.Logger
}

// New creates the 土块 meme plugin. The embedded corpus is parsed once here so
// a malformed asset fails at assembly instead of on the first message.
func New(opts Options) sdk.Plugin {
	avatar := opts.AvatarURL
	if avatar == nil {
		avatar = defaultMemeAvatarURL
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &plugin{
		index: loadMemeIndex(),
		client: newMemeClient(memeClientOptions{
			BaseURL:       opts.BaseURL,
			HTTPClient:    opts.HTTPClient,
			MaxConcurrent: opts.MaxConcurrent,
			CacheTTL:      opts.CacheTTL,
			Now:           opts.Now,
		}),
		avatarURL: avatar,
		logger:    logger,
	}
}

// defaultMemeAvatarURL is the same qlogo endpoint the JS plugin used.
func defaultMemeAvatarURL(userID int64) string {
	return fmt.Sprintf("http://q2.qlogo.cn/headimg_dl?dst_uin=%d&spec=5", userID)
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "土块表情包：768 个模板的表情合成",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

func (p *plugin) Register(router sdk.Router) error {
	rules := []struct {
		id          string
		pattern     string
		description string
		handler     sdk.HandlerFunc
	}{
		{"memes.toggle", memeTogglePattern, "开启或关闭土块表情合成", p.handleToggle},
		{"memes.list", memeListPattern, "本地列出土块表情模板与触发词", p.handleList},
	}
	for _, rule := range rules {
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description}, rule.handler); err != nil {
			return err
		}
	}
	return router.Accept(p.accept)
}

func (p *plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	p.client.close()
	return nil
}

// accept handles bare-keyword generation. Ordinary chat costs one trie walk:
// no store read, no query and no allocation happen before a keyword matches.
func (p *plugin) accept(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Event.PostType != "message" {
		return sdk.AcceptNextPlugin, nil
	}
	text := memeMessageText(c.Event)
	entry, keyword := p.index.Match(text)
	if entry == nil {
		// This also lets the management rules (#土块表情开启/关闭/列表) run.
		return sdk.AcceptNextPlugin, nil
	}
	// Accept hooks run before every plugin's ordinary rules, so a bare keyword
	// must yield to a command an earlier plugin actually claims (for example the
	// deer help command shares a keyword with the corpus). Without this check
	// the generator would pre-empt those commands and reply with a remote error.
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.AcceptNextPlugin, nil
	}
	if !memeConfigEnabled(c.Config) || p.switchDisabled(ctx, c) {
		return sdk.AcceptNextPlugin, nil
	}

	// Legacy argument contract: everything glued to the keyword up to the first
	// space must be printable ASCII, otherwise the message is ordinary prose.
	rest := text[len(keyword):]
	extra := rest
	if index := strings.Index(rest, " "); index >= 0 {
		extra = rest[:index]
	}
	if extra != "" && !memePrintableASCII(extra) {
		return sdk.AcceptNextPlugin, nil
	}

	parts := strings.Split(text, " ")
	targetID := c.Event.UserID
	if extra != "" {
		if parsed, err := strconv.ParseInt(extra, 10, 64); err == nil && parsed > 0 {
			targetID = parsed
		}
	} else if at := memeFirstAt(c.Event); at > 0 {
		targetID = at
	}

	request := memeRequest{Entry: entry, UserName: p.targetName(ctx, c, targetID)}
	if entry.MinTexts != 0 && len(parts) > 1 {
		request.Texts = parts[1:]
	}
	if entry.MinTexts == 0 && len(parts) > 1 {
		request.Arg = parts[1]
	}
	request.Images = p.collectImages(ctx, c, entry, targetID)
	if entry.MinImages > 0 && len(request.Images) == 0 {
		return p.replyText(ctx, c, memeRequirementText(entry))
	}

	data, err := p.client.Generate(ctx, request)
	if err != nil {
		return p.handleGenerateError(ctx, c, entry, err)
	}
	if ctx.Err() != nil {
		return sdk.AcceptReturn, nil
	}
	_, replyErr := c.Reply(ctx, sdk.ImagePNG(data))
	return sdk.AcceptReturn, replyErr
}

// collectImages mirrors the JS priority: for two-image templates the sender's
// avatar comes first; then the quoted message image, then an image in the
// current message, then the target's avatar.
func (p *plugin) collectImages(ctx context.Context, c *sdk.Context, entry *memeEntry, targetID int64) [][]byte {
	if entry.MinImages == 0 {
		return nil
	}
	images := make([][]byte, 0, entry.MinImages)
	if entry.MinImages == 2 {
		if data, err := p.client.fetchImage(ctx, p.avatarURL(c.Event.UserID)); err == nil {
			images = append(images, data)
		}
	}
	var data []byte
	if quoted := p.quotedImageURL(ctx, c); quoted != "" {
		data, _ = p.client.fetchImage(ctx, quoted)
	}
	if data == nil {
		if inline := memeFirstImageURL(c.Event); inline != "" {
			data, _ = p.client.fetchImage(ctx, inline)
		}
	}
	if data == nil {
		data, _ = p.client.fetchImage(ctx, p.avatarURL(targetID))
	}
	if data != nil {
		images = append(images, data)
	}
	return images
}

// quotedImageURL resolves a reply segment to the quoted message's first image.
func (p *plugin) quotedImageURL(ctx context.Context, c *sdk.Context) string {
	if c.Query == nil {
		return ""
	}
	for _, segment := range c.Event.Message {
		if segment.Type != "reply" {
			continue
		}
		raw, ok := segment.Data["id"].(string)
		if !ok {
			continue
		}
		messageID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || messageID <= 0 {
			continue
		}
		record, err := c.Query.GetMessage(ctx, messageID)
		if err != nil {
			return ""
		}
		for _, quoted := range record.Message {
			if quoted.Type == "image" || quoted.Type == "file" {
				if url, ok := quoted.Data["url"].(string); ok {
					return url
				}
			}
		}
	}
	return ""
}

// targetName resolves the display name used by user_infos. A failed query
// degrades to the sender's own card/nickname instead of failing the meme.
func (p *plugin) targetName(ctx context.Context, c *sdk.Context, targetID int64) string {
	if c.Event.GroupID > 0 && c.Query != nil {
		member, err := c.Query.GetGroupMemberInfo(ctx, c.Event.GroupID, targetID)
		if err == nil {
			if member.Card != "" {
				return member.Card
			}
			if member.Nickname != "" {
				return member.Nickname
			}
		}
	}
	if targetID == c.Event.UserID {
		if c.Event.Sender.Card != "" {
			return c.Event.Sender.Card
		}
		return c.Event.Sender.Nickname
	}
	return ""
}

func (p *plugin) handleGenerateError(ctx context.Context, c *sdk.Context, entry *memeEntry, err error) (sdk.AcceptDecision, error) {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return sdk.AcceptReturn, nil
	}
	var paramErr *memeParamError
	switch {
	case errors.As(err, &paramErr):
		return p.replyText(ctx, c, memeRequirementText(entry))
	case errors.Is(err, errMemeBusy):
		return p.replyText(ctx, c, "表情生成排队较多，请稍后重试。")
	default:
		p.logger.Warn("meme generation failed", "plugin", PluginID, "key", entry.Key, "error", err)
		return p.replyText(ctx, c, "表情生成失败，请稍后重试。")
	}
}

// memeRequirementText is the verbatim legacy hint.
func memeRequirementText(entry *memeEntry) string {
	return fmt.Sprintf("该表情至少需要%d张图片，%d个文字描述", entry.MinImages, entry.MinTexts)
}

// handleToggle persists the per-account/group switch. Unlike the JS global
// variable this survives restarts and never leaks across groups.
func (p *plugin) handleToggle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c.Store == nil {
		return p.replyTextResult(ctx, c, "当前存储不可用，开关状态无法保存。")
	}
	enabled := strings.Contains(memeMessageText(c.Event), "开启")
	value := []byte("0")
	reply := "表情功能已关闭"
	if enabled {
		value = []byte("1")
		reply = "表情功能已开启"
	}
	if err := c.Store.Set(ctx, memeSwitchKey(c.Runtime.AccountID, c.Event.GroupID, c.Event.UserID), value, 0); err != nil {
		return p.replyTextResult(ctx, c, "开关保存失败，请稍后重试。")
	}
	return p.replyTextResult(ctx, c, reply)
}

// handleList answers from the embedded index instead of calling the remote
// render_list endpoint, so it is instant and works even when the generator is
// down. The answer is an offline-rendered image card; a render outage degrades
// to the complete text index instead of dropping the interaction.
func (p *plugin) handleList(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	argument := memeListArgument(memeMessageText(c.Event))
	card := p.listCard(argument)
	if c.Render == nil {
		return p.replyTextResult(ctx, c, card.fallback)
	}
	html, err := renderMemeListCard(card)
	if err != nil {
		return p.replyTextResult(ctx, c, card.fallback)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             memeCardWidth,
			Height:            card.height,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
		},
	})
	if outcome.Image == nil {
		text := card.fallback
		if outcome.Text != "" {
			text += "\n渲染提示：" + outcome.Text
		}
		return p.replyTextResult(ctx, c, text)
	}
	if _, err := c.Reply(ctx, sdk.ImagePNG(outcome.Image.Data)); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

// filterEntries returns templates whose tag equals the argument or whose
// keywords contain it, ordered by template key for stable output.
func (p *plugin) filterEntries(argument string) []*memeEntry {
	var matches []*memeEntry
	for _, entry := range p.index.entries {
		matched := false
		for _, tag := range entry.Tags {
			if tag == argument {
				matched = true
				break
			}
		}
		if !matched {
			for _, keyword := range entry.Keywords {
				if strings.Contains(keyword, argument) {
					matched = true
					break
				}
			}
		}
		if matched {
			matches = append(matches, entry)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Key < matches[j].Key })
	return matches
}

// memeListArgument strips the command itself, with or without the leading #.
func memeListArgument(text string) string {
	trimmed := strings.TrimPrefix(text, "#")
	trimmed = strings.TrimPrefix(trimmed, "土块表情列表")
	return strings.TrimSpace(trimmed)
}

func (p *plugin) switchDisabled(ctx context.Context, c *sdk.Context) bool {
	if c.Store == nil {
		return false
	}
	value, err := c.Store.Get(ctx, memeSwitchKey(c.Runtime.AccountID, c.Event.GroupID, c.Event.UserID))
	if err != nil {
		return false
	}
	return string(value) == "0"
}

// memeSwitchKey scopes the switch to one account and one conversation.
func memeSwitchKey(accountID, groupID, userID int64) string {
	if groupID > 0 {
		return fmt.Sprintf("switch:%d:g%d", accountID, groupID)
	}
	return fmt.Sprintf("switch:%d:u%d", accountID, userID)
}

func memeConfigEnabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}

func (p *plugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.AcceptDecision, error) {
	if ctx.Err() != nil {
		return sdk.AcceptReturn, nil
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.AcceptReturn, err
}

func (p *plugin) replyTextResult(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

// memePrintableASCII reproduces the JS /^[ -~]+$/ guard.
func memePrintableASCII(text string) bool {
	for _, r := range text {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

func memeMessageText(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range event.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

func memeFirstAt(event *sdk.Event) int64 {
	for _, segment := range event.Message {
		if segment.Type != "at" {
			continue
		}
		raw, ok := segment.Data["qq"].(string)
		if !ok || raw == "all" {
			continue
		}
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func memeFirstImageURL(event *sdk.Event) string {
	for _, segment := range event.Message {
		if segment.Type != "image" {
			continue
		}
		if url, ok := segment.Data["url"].(string); ok {
			return url
		}
	}
	return ""
}
