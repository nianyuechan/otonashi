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
	"sync"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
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
	// memeAvailabilityTaskID is the one-shot startup task that filters the
	// accept index to the generator's live template set. It runs outside Start
	// so an unreachable generator can never block plugin startup.
	memeAvailabilityTaskID = "memes.availability"
	// memeAvailabilityTimeout is deliberately shorter than the plugin manager's
	// shutdown budget: Stop cancels the task context and waits for this lookup.
	memeAvailabilityTimeout = 3 * time.Second
	// memeAcceptBudget bounds the whole bare-keyword accept path: template info,
	// avatar downloads and generation otherwise each hold up to 15s in series
	// and can eat the dispatcher's handler timeout on their own.
	memeAcceptBudget = 20 * time.Second
	// memeSwitchReadTimeout bounds the per-message switch read that runs on
	// every accept before any later plugin gets the event.
	memeSwitchReadTimeout = 500 * time.Millisecond
)

// BackgroundImageRequest identifies the event asking for a card backdrop.
// Store lets the shared provider avoid repeating a user's previous picture.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage 同时携带卡面 URI 与发送后可登记的原图字节。
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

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
	// BackgroundImage returns a validated inline illustration URI. Nil keeps the
	// gradient-only fallback; the browser never fetches the picture itself.
	BackgroundImage func(context.Context, BackgroundImageRequest) string
	// BackgroundImageWithOrigin 在保留显示 URI 的同时返回未缩放原图。
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
}

type plugin struct {
	indexPtr         atomic.Pointer[memeIndex]
	client           *memeClient
	avatarURL        func(userID int64) string
	logger           *slog.Logger
	server           *memeProcess
	backgroundImage  func(context.Context, BackgroundImageRequest) string
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage

	infoMu    sync.Mutex
	infoCache map[string]memeTemplateInfo

	// acceptBudget is the generator sub-budget; zero uses memeAcceptBudget and
	// tests may shorten it to prove the timeout branch without waiting 20s.
	acceptBudget time.Duration
}

// currentIndex returns the availability-filtered index, rebuilt on Start when
// the generator reports which templates it can actually render.
func (p *plugin) currentIndex() *memeIndex {
	return p.indexPtr.Load()
}

// generatorBudget returns the sub-budget that bounds the whole generator path.
func (p *plugin) generatorBudget() time.Duration {
	if p.acceptBudget > 0 {
		return p.acceptBudget
	}
	return memeAcceptBudget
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
	p := &plugin{
		client: newMemeClient(memeClientOptions{
			BaseURL:       opts.BaseURL,
			HTTPClient:    opts.HTTPClient,
			MaxConcurrent: opts.MaxConcurrent,
			CacheTTL:      opts.CacheTTL,
			Now:           opts.Now,
		}),
		avatarURL:        avatar,
		logger:           logger,
		server:           newMemeProcessFromEnv(logger),
		backgroundImage:  opts.BackgroundImage,
		backgroundOrigin: opts.BackgroundImageWithOrigin,
		infoCache:        make(map[string]memeTemplateInfo),
	}
	p.indexPtr.Store(loadMemeIndex())
	return p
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
		{"memes.origin", pluginkit.OriginPattern, "查看引用土块列表卡片使用的背景原图", p.handleOrigin},
	}
	for _, rule := range rules {
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description}, rule.handler); err != nil {
			return err
		}
	}
	if err := router.Accept(p.accept); err != nil {
		return err
	}
	// Availability is a one-shot task, not Start work: the plugin manager runs
	// it after every plugin has started and cancels/waits for it during Stop.
	return router.Task(sdk.Task{ID: memeAvailabilityTaskID, Every: 0}, p.refreshAvailableTemplatesTask)
}

func (p *plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return pluginkit.HandleCardOriginCommand(ctx, c, c != nil && memeConfigEnabled(c.Config))
}

func (p *plugin) Start(ctx context.Context) error {
	// The supervisor is nil unless OTONASHI_MEMES_EMBED_SERVER is set; when it
	// is present the generator shares the plugin's whole lifecycle.
	if err := p.server.start(ctx); err != nil {
		return err
	}
	// Do not call the generator here. Availability is refreshed by the
	// memes.availability task so a slow or offline endpoint cannot delay Start
	// or fail the whole plugin chain.
	return nil
}

// refreshAvailableTemplatesTask is the one-shot startup task registered in
// Register. The plugin manager owns its goroutine: it runs after Start, is
// cancelled by Stop, and is waited for before the Stop hook returns.
func (p *plugin) refreshAvailableTemplatesTask(ctx context.Context, _ *sdk.TaskContext) error {
	probeCtx, cancel := context.WithTimeout(ctx, memeAvailabilityTimeout)
	defer cancel()
	p.refreshAvailableTemplates(probeCtx)
	return nil
}

// refreshAvailableTemplates filters the accept index to the generator's live
// template set. A failed or timed-out lookup keeps the full corpus so an
// offline deployment still starts and still answers every locally known key.
func (p *plugin) refreshAvailableTemplates(ctx context.Context) {
	available, err := p.client.availableKeys(ctx)
	if err != nil {
		p.logger.Warn("meme availability lookup failed, keeping full corpus", "error", err)
		return
	}
	p.indexPtr.Store(p.currentIndex().filter(available))
	p.logger.Info("meme index filtered to available templates", "available", len(available))
}

func (p *plugin) Stop(ctx context.Context) error {
	var err error
	if p.server != nil {
		err = p.server.stop(ctx)
	}
	p.client.close()
	return err
}

// accept handles bare-keyword generation. Ordinary chat costs one trie walk:
// no store read, no query and no allocation happen before a keyword matches.
func (p *plugin) accept(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Event.PostType != "message" {
		return sdk.AcceptNextPlugin, nil
	}
	text := memeMessageText(c.Event)
	entry, keyword := p.currentIndex().Match(text)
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

	// Fields, not Split(" "): a mention drops a space between two text
	// segments, so "5000兆 @目标 我去 洛天依" would otherwise yield an empty
	// argument and the two-person template would lose its first text.
	parts := strings.Fields(text)
	targetID := c.Event.UserID
	numericTarget := false
	if extra != "" {
		if parsed, err := strconv.ParseInt(extra, 10, 64); err == nil && parsed > 0 {
			targetID = parsed
			numericTarget = true
		}
	} else if len(parts) == 2 && !memeKeyTakesArgument(entry.Key) {
		// "prpr 123456" form: a whitespace-separated positive integer target.
		if parsed, err := strconv.ParseInt(parts[1], 10, 64); err == nil && parsed > 0 {
			targetID = parsed
			numericTarget = true
		}
	}
	if !numericTarget {
		if at := memeFirstAt(c.Event, memeSelfID(c)); at > 0 {
			targetID = at
		}
	}

	// The generator's own parameters win over the bundled bq.json: the official
	// two-person templates need one image, and an unknown key must be reported
	// as such instead of as an image-count problem.
	// Every generator step below shares one sub-budget well under the handler
	// timeout, so a slow generator yields a clean timeout reply instead of
	// starving later plugins. Replies keep the outer context: after a long
	// generation they must still use whatever budget the event has left.
	genCtx, cancelGen := context.WithTimeout(ctx, p.generatorBudget())
	defer cancelGen()

	effective := entry
	info, infoErr := p.templateInfo(genCtx, entry.Key)
	if errors.Is(infoErr, errMemeUnknownTemplate) {
		return p.replyText(ctx, c, "该表情模板暂不可用")
	}
	if infoErr == nil {
		effective = withMemeParams(entry, info)
	}

	request := memeRequest{Entry: effective, UserName: p.targetName(genCtx, c, targetID)}
	if effective.MinTexts != 0 && len(parts) > 1 {
		request.Texts = parts[1:]
	}
	if effective.MinTexts == 0 && len(parts) > 1 {
		request.Arg = parts[1]
	}
	request.Images = p.collectImages(genCtx, c, effective, targetID)
	if effective.MinImages > 0 && len(request.Images) == 0 {
		return p.replyText(ctx, c, memeRequirementText(effective))
	}

	data, err := p.client.Generate(genCtx, request)
	if err != nil {
		// The generator budget is ours, the handler budget is the dispatcher's.
		// Only an exhausted generator budget earns a reply while the event is
		// still live; a dead event stays silent because nobody can read it.
		if genCtx.Err() != nil && ctx.Err() == nil {
			p.logger.Warn("meme generation timed out",
				"plugin", PluginID, "key", effective.Key, "budget", p.generatorBudget())
			return p.replyText(ctx, c, "表情生成超时，请稍后重试。")
		}
		return p.handleGenerateError(ctx, c, effective, err)
	}
	if ctx.Err() != nil {
		return sdk.AcceptReturn, nil
	}
	_, replyErr := c.Reply(ctx, sdk.ImagePNG(data))
	return sdk.AcceptReturn, replyErr
}

// templateInfo resolves a template's live parameter contract and caches only
// successful answers. Unknown templates are intentionally not cached, so a
// template registered later (like the rebuilt do) becomes usable immediately
// without restarting the bot.
func (p *plugin) templateInfo(ctx context.Context, key string) (memeTemplateInfo, error) {
	p.infoMu.Lock()
	info, ok := p.infoCache[key]
	p.infoMu.Unlock()
	if ok {
		return info, nil
	}
	info, err := p.client.templateInfo(ctx, key)
	if err == nil {
		p.infoMu.Lock()
		p.infoCache[key] = info
		p.infoMu.Unlock()
	}
	return info, err
}

// withMemeParams returns a copy of entry carrying the generator's own limits.
func withMemeParams(entry *memeEntry, info memeTemplateInfo) *memeEntry {
	clone := *entry
	clone.MinImages = info.MinImages
	clone.MaxImages = info.MaxImages
	clone.MinTexts = info.MinTexts
	clone.MaxTexts = info.MaxTexts
	return &clone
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
	quoted, quotedErr := p.quotedImageURL(ctx, c)
	if quotedErr != nil {
		p.logQuotedLookupFailure(entry.Key, quotedErr)
	}
	if quoted != "" {
		if fetched, err := p.client.fetchImageWithLimit(ctx, quoted, memeMessageImageMaxBytes); err != nil {
			p.logImageInputFailure(entry.Key, "quoted_image", err)
		} else {
			data = fetched
		}
	}
	if data == nil {
		if inline := memeFirstImageURL(c.Event); inline != "" {
			if fetched, err := p.client.fetchImageWithLimit(ctx, inline, memeMessageImageMaxBytes); err != nil {
				p.logImageInputFailure(entry.Key, "inline_image", err)
			} else {
				data = fetched
			}
		}
	}
	if data == nil {
		data, _ = p.client.fetchImage(ctx, p.avatarURL(targetID))
	}
	if data != nil {
		images = append(images, data)
	}
	// Two-image templates must still be generated when one avatar download
	// fails: pad with the last successful image instead of letting the remote
	// reject the request for an insufficient image count.
	for len(images) > 0 && len(images) < entry.MinImages {
		images = append(images, images[len(images)-1])
	}
	return images
}

var (
	errMemeQuotedIDUnavailable    = errors.New("memes: quoted message id unavailable")
	errMemeQuotedQueryUnavailable = errors.New("memes: quoted message query unavailable")
	errMemeQuotedQueryFailed      = errors.New("memes: quoted message query failed")
	errMemeQuotedNoImage          = errors.New("memes: quoted message has no usable image")
)

// quotedImageURL resolves a reply segment to the quoted message's first image.
// A message without a reply segment returns ("", nil); a reply that cannot be
// resolved returns a categorized, URL-free error for sanitized logging.
func (p *plugin) quotedImageURL(ctx context.Context, c *sdk.Context) (string, error) {
	if c == nil || c.Event == nil {
		return "", nil
	}
	hasReply := false
	for _, segment := range c.Event.Message {
		if segment.Type == "reply" {
			hasReply = true
			break
		}
	}
	if !hasReply {
		return "", nil
	}
	if c.Query == nil {
		return "", errMemeQuotedQueryUnavailable
	}
	messageID, ok := sdk.ReplyTargetMessageID(c.Event)
	if !ok {
		return "", errMemeQuotedIDUnavailable
	}
	record, err := c.Query.GetMessage(ctx, messageID)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return "", err
		}
		return "", errMemeQuotedQueryFailed
	}
	for _, quoted := range record.Message {
		if quoted.Type == "image" || quoted.Type == "file" {
			if rawURL, ok := quoted.Data["url"].(string); ok && strings.TrimSpace(rawURL) != "" {
				return rawURL, nil
			}
		}
	}
	return "", errMemeQuotedNoImage
}

// memeKeyTakesArgument reports templates whose first whitespace-separated
// argument is consumed by buildMemeArgs rather than naming a target user.
func memeKeyTakesArgument(key string) bool {
	switch key {
	case "look_flat", "crawl", "symmetric", "petpet", "jiji_king", "kirby_hammer",
		"my_friend", "looklook", "always", "gun", "bubble_tea":
		return true
	default:
		return false
	}
}

func memeQuotedErrorKind(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, errMemeQuotedQueryUnavailable):
		return "query_unavailable"
	case errors.Is(err, errMemeQuotedIDUnavailable):
		return "reply_id_unavailable"
	case errors.Is(err, errMemeQuotedQueryFailed):
		return "get_msg_failed"
	case errors.Is(err, errMemeQuotedNoImage):
		return "no_usable_image"
	default:
		return "other"
	}
}

func memeImageErrorDetails(err error) (string, int) {
	if err == nil {
		return "unknown", 0
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", 0
	}
	if errors.Is(err, context.Canceled) {
		return "canceled", 0
	}
	var imageErr *memeImageError
	if errors.As(err, &imageErr) {
		return imageErr.kind, imageErr.status
	}
	return "other", 0
}

// logQuotedLookupFailure records only template key, stage and a sanitized
// error category: never the message body, QQ numbers, URL or query token.
func (p *plugin) logQuotedLookupFailure(key string, err error) {
	if p == nil || p.logger == nil {
		return
	}
	p.logger.Warn("meme quoted image lookup failed",
		"plugin", PluginID, "key", key, "stage", "quoted_lookup", "error_kind", memeQuotedErrorKind(err))
}

// logImageInputFailure records only template key, stage, error category and
// HTTP status: never the image URL, query token, message body or QQ numbers.
func (p *plugin) logImageInputFailure(key, stage string, err error) {
	if p == nil || p.logger == nil {
		return
	}
	kind, status := memeImageErrorDetails(err)
	attrs := []any{"plugin", PluginID, "key", key, "stage", stage, "error_kind", kind}
	if status > 0 {
		attrs = append(attrs, "status", status)
	}
	p.logger.Warn("meme image input failed", attrs...)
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
	case errors.Is(err, errMemeUnknownTemplate):
		return p.replyText(ctx, c, "该表情模板暂不可用")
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
	request := BackgroundImageRequest{
		AccountID: c.Runtime.AccountID,
		GroupID:   c.Event.GroupID,
		UserID:    c.Event.UserID,
		Store:     c.Store,
	}
	var background BackgroundImage
	if p.backgroundOrigin != nil {
		background = p.backgroundOrigin(ctx, request)
		card.BackgroundURI = background.URI
	} else if p.backgroundImage != nil {
		card.BackgroundURI = p.backgroundImage(ctx, request)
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
			OmitBackground:    true,
		},
	})
	if outcome.Image == nil {
		text := card.fallback
		if outcome.Text != "" {
			text += "\n渲染提示：" + outcome.Text
		}
		return p.replyTextResult(ctx, c, text)
	}
	result, err := c.Reply(ctx, sdk.ImagePNG(outcome.Image.Data))
	if err != nil {
		return sdk.Stop, err
	}
	if result.MessageID != 0 {
		pluginkit.StoreCardOrigin(ctx, c, "memes", result.MessageID, background.Original, background.OriginalMIME, card.BackgroundURI != "")
	}
	return sdk.Stop, nil
}

// filterEntries accepts a business group name, an exact raw tag, or a keyword
// substring. Results are ordered by template key for stable output.
func (p *plugin) filterEntries(argument string) []*memeEntry {
	for _, group := range p.currentIndex().Groups() {
		if group.Name == argument {
			return append([]*memeEntry(nil), group.Entries...)
		}
	}
	var matches []*memeEntry
	for _, entry := range p.currentIndex().entries {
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
	// This read sits on every message's accept path, before every later
	// plugin. A contended store must not spend the event's whole budget here:
	// an unanswered read is treated as enabled, exactly like a store error.
	readCtx, cancel := context.WithTimeout(ctx, memeSwitchReadTimeout)
	defer cancel()
	value, err := c.Store.Get(readCtx, memeSwitchKey(c.Runtime.AccountID, c.Event.GroupID, c.Event.UserID))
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

// memeMessageText is the text view used for the keyword trie. A QQ client
// inserts a space after a tapped mention, so "@成员 抱" arrives as
// [at, text(" 抱")]; without the trim the trie would look up a leading space
// and silently miss every keyword (ADR 0030-style whitespace normalisation).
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
	return strings.TrimSpace(builder.String())
}

// memeSelfID is the bot account the event belongs to; 0 means unknown.
func memeSelfID(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil {
		return c.Event.SelfID
	}
	return 0
}

// memeFirstAt picks the mention the template should use. "@机器人 @朋友 抱" is
// a common shape, so the first mention that is NOT the bot wins; a message that
// only mentions the bot still targets it. Values arrive as a string, an int or
// a float depending on the driver, and "all" never names a person.
func memeFirstAt(event *sdk.Event, selfID int64) int64 {
	if event == nil {
		return 0
	}
	firstAny := int64(0)
	for _, segment := range event.Message {
		if segment.Type != "at" {
			continue
		}
		id, ok := memeAtID(segment.Data["qq"])
		if !ok {
			continue
		}
		if selfID > 0 && id == selfID {
			if firstAny == 0 {
				firstAny = id
			}
			continue
		}
		return id
	}
	return firstAny
}

func memeAtID(value any) (int64, bool) {
	switch typed := value.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" || strings.EqualFold(trimmed, "all") {
			return 0, false
		}
		id, err := strconv.ParseInt(trimmed, 10, 64)
		return id, err == nil && id > 0
	case int:
		return int64(typed), typed > 0
	case int64:
		return typed, typed > 0
	case float64:
		if typed <= 0 || typed != float64(int64(typed)) {
			return 0, false
		}
		return int64(typed), true
	case json.Number:
		id, err := typed.Int64()
		return id, err == nil && id > 0
	default:
		return 0, false
	}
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
