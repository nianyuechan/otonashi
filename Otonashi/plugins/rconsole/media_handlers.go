package rconsole

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"strconv"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type galleryJob struct {
	sender   sdk.Sender
	outgoing sdk.Outgoing
	title    string
	urls     []string
	selfID   int64
	linkID   string
}

type douyinJob struct {
	sender   sdk.Sender
	outgoing sdk.Outgoing
	meta     douyinMeta
	selfID   int64
	prefetch *douyinPrefetch
	timing   douyinTiming
	cardSent <-chan struct{}
}

// douyinTiming carries the segment clocks measured by the event handler and
// completed by the delivery worker once media has been sent.
type douyinTiming struct {
	started    time.Time
	redirectMS int64
	metaMS     int64
	renderMS   int64
	sendMS     int64
	mediaStart time.Time
	cacheHit   string
	cardBytes  int
	cardFmt    string
}

func (p *plugin) logDouyinTiming(job douyinJob, media string, mediaErr error) {
	if job.timing.started.IsZero() {
		return
	}
	mediaMS := int64(0)
	if !job.timing.mediaStart.IsZero() {
		mediaMS = time.Since(job.timing.mediaStart).Milliseconds()
	}
	cacheHit := job.timing.cacheHit
	if cacheHit == "" {
		cacheHit = "none"
	}
	args := []any{
		"account", job.outgoing.AccountID,
		"aweme_id", job.meta.AwemeID,
		"media_type", job.meta.MediaType,
		"endpoint", job.meta.Endpoint,
		"cache_hit", cacheHit,
		"redirect_ms", job.timing.redirectMS,
		"meta_ms", job.timing.metaMS,
		"render_ms", job.timing.renderMS,
		"send_ms", job.timing.sendMS,
		"media_ms", mediaMS,
		"total_ms", time.Since(job.timing.started).Milliseconds(),
		"card_bytes", job.timing.cardBytes,
		"card_fmt", job.timing.cardFmt,
		"media", media,
	}
	if mediaErr != nil {
		p.logger.Warn("rconsole Douyin timing", append(args, "error", mediaErr)...)
		return
	}
	p.logger.Info("rconsole Douyin timing", args...)
}

func (p *plugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	config := readSettings(c.Config)
	if !config.Enabled {
		return sdk.Next, nil
	}
	if c.Render == nil || p.helpTemplate == nil {
		return p.replyHelpText(ctx, c)
	}
	background := p.helpHero(ctx, c)
	cacheKey := pluginkit.CardPNGKey("rconsole.help", rconsoleHelpCardVersion, background.URI)
	if cached, ok := p.helpPNG.Get(cacheKey); ok {
		return p.replyHelpImage(ctx, c, cached, background)
	}
	html, err := p.helpTemplate.Render(helpCard(background.URI))
	if err != nil {
		return p.replyHelpText(ctx, c)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             rconsoleHelpWidth,
			Height:            rconsoleHelpHeight,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
		},
	})
	if outcome.Image == nil {
		p.logger.Warn("rconsole help card render fallback", "reason", outcome.Err)
		return p.replyHelpText(ctx, c)
	}
	p.helpPNG.Put(cacheKey, outcome.Image.Data)
	return p.replyHelpImage(ctx, c, outcome.Image.Data, background)
}

// replyHelpImage sends one finished menu PNG and records the pinned hero for
// #查看原图. A PNG-cache hit still goes through this path, so skipping Chromium
// never drops the origin receipt.
func (p *plugin) replyHelpImage(ctx context.Context, c *sdk.Context, image []byte, background BackgroundImage) (sdk.Result, error) {
	segments := []sdk.Segment{sdk.ImagePNG(image)}
	if c.Event.GroupID > 0 && c.Event.UserID > 0 {
		segments = []sdk.Segment{sdk.At(c.Event.UserID), segments[0]}
	}
	result, err := c.Reply(ctx, segments...)
	if err != nil {
		return sdk.Stop, err
	}
	if result.MessageID != 0 && (len(background.Original) > 0 || background.URI != "") {
		pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID,
			background.Original, background.OriginalMIME, background.URI != "")
	}
	return sdk.Stop, nil
}

// replyHelpText keeps the complete plain menu as the fallback contract; it
// answers exactly like the previous text-only handler, without an At segment.
func (p *plugin) replyHelpText(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, err := c.Reply(ctx, sdk.Text(helpText))
	return sdk.Stop, err
}

func (p *plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return pluginkit.HandleCardOriginCommand(ctx, c, c != nil && readSettings(c.Config).Enabled)
}

// biliTiming records one Bilibili parse breakdown. It deliberately carries no
// URL, cookie or credential; only the public video id and phase clocks are
// logged.
type biliTiming struct {
	redirectMS   int64
	viewMS       int64
	onlineMS     int64
	coverMS      int64
	renderMS     int64
	sendMS       int64
	cardBytes    int
	cardFmt      string
	cardCacheHit bool
}

func (t biliTiming) log(logger *slog.Logger, account int64, video string, started time.Time) {
	logger.Info("rconsole bilibili timing",
		"account", account,
		"video", video,
		"redirect_ms", t.redirectMS,
		"view_ms", t.viewMS,
		"online_ms", t.onlineMS,
		"cover_ms", t.coverMS,
		"render_ms", t.renderMS,
		"send_ms", t.sendMS,
		"card_bytes", t.cardBytes,
		"card_fmt", t.cardFmt,
		"card_cache_hit", t.cardCacheHit,
		"total_ms", time.Since(started).Milliseconds(),
	)
}

type biliOnlineResult struct {
	viewers   onlineViewers
	err       error
	elapsedMS int64
}

type biliCoverResult struct {
	uri       string
	err       error
	elapsedMS int64
}

func (p *plugin) handleMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil || c.Render == nil {
		return sdk.Next, nil
	}
	event := c.Event
	if event.PostType != "message" || (event.MessageType != "group" && event.MessageType != "private") {
		return sdk.Next, nil
	}
	if event.UserID <= 0 || event.SelfID <= 0 || event.UserID == event.SelfID {
		return sdk.Next, nil
	}
	if event.MessageType == "group" && event.GroupID <= 0 {
		return sdk.Next, nil
	}
	config := readSettings(c.Config)
	if !config.Enabled {
		return sdk.Next, nil
	}
	refs := parseVideoRefsFromSegments(event.Message)
	if len(refs) == 0 {
		return sdk.Next, nil
	}
	if rconsoleYields(c, event) {
		return sdk.Next, nil
	}
	if !p.allowCooldown(cooldownKey(c)) {
		return sdk.Stop, nil
	}
	ref := refs[0]
	account := accountID(c)
	started := time.Now()
	timing := biliTiming{}
	videoKey := ref.ID
	if videoKey == "" {
		videoKey = "short"
	}
	defer func() {
		timing.log(p.logger, account, videoKey, started)
	}()
	if ref.isShort() {
		p.resolver.bindStore(c.Store)
		redirectStarted := time.Now()
		resolved, err := p.resolver.resolve(ctx, ref)
		timing.redirectMS = time.Since(redirectStarted).Milliseconds()
		if err != nil {
			p.logger.Warn("rconsole short link failed", "account", account, "error", err)
			if _, sendErr := c.Reply(ctx, sdk.Text("B站短链解析失败，请直接发送视频 BV 号或完整链接。")); sendErr != nil {
				return sdk.Stop, sendErr
			}
			return sdk.Stop, nil
		}
		ref = resolved
		videoKey = ref.ID
	}
	p.bili.bindStore(c.Store)
	p.bindBiliCardCache(c.Store)
	metadataStarted := time.Now()
	metadataCtx, cancel := context.WithTimeout(ctx, metadataTimeout)
	meta, err := p.bili.metadata(metadataCtx, account, ref)
	cancel()
	timing.viewMS = time.Since(metadataStarted).Milliseconds()
	if err != nil {
		p.logger.Warn("rconsole metadata failed", "account", account, "video", ref.key(), "error", err)
		fallback := "B站视频解析失败，已保留原链接：\n" + ref.URL
		if _, sendErr := c.Reply(ctx, sdk.Text(fallback)); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}

	fallback := videoFallback(meta)
	// Cache hit short circuit: the v11 key no longer includes the volatile
	// online counters, so a repost can return the finished card before starting
	// either the online or the cover request.
	if result, cardBytes, cardFmt, ok := p.cachedBiliCard(ctx, c.Store, account, meta); ok {
		timing.cardBytes = cardBytes
		timing.cardFmt = cardFmt
		timing.cardCacheHit = true
		return p.replyBiliCard(ctx, c, account, meta, result, fallback, config, &timing)
	}

	// The view response is already available: start the optional online
	// request and the resized cover download together. The online branch is
	// capped at 800 ms and simply disappears from the card when it loses; the
	// cover has its own 2.5 s budget. Waiting for online first cannot delay the
	// already-running cover request.
	var onlineCh <-chan biliOnlineResult
	if meta.CID > 0 {
		results := make(chan biliOnlineResult, 1)
		onlineCh = results
		bvid, cid := meta.BVID, meta.CID
		go func() {
			onlineStarted := time.Now()
			// Derive the soft budget deadline from the injected clock (production
			// time.Now) so tests can assert the exact 800ms budget deterministically.
			onlineCtx, onlineCancel := context.WithDeadline(ctx, p.now().Add(onlineTimeout))
			viewers, onlineErr := p.bili.onlineTotal(onlineCtx, bvid, cid)
			onlineCancel()
			results <- biliOnlineResult{
				viewers: viewers, err: onlineErr,
				elapsedMS: time.Since(onlineStarted).Milliseconds(),
			}
		}()
	}
	var coverCh <-chan biliCoverResult
	if meta.Cover != "" {
		results := make(chan biliCoverResult, 1)
		coverCh = results
		coverURL := meta.Cover
		meta.coverAttempted = true
		go func() {
			coverStarted := time.Now()
			coverCtx, coverCancel := context.WithTimeout(ctx, coverTimeout)
			uri, coverErr := p.bili.coverDataURI(coverCtx, coverURL, pluginkit.DefaultCoverMaxWidth)
			coverCancel()
			results <- biliCoverResult{
				uri: uri, err: coverErr,
				elapsedMS: time.Since(coverStarted).Milliseconds(),
			}
		}()
	}
	if onlineCh != nil {
		var res biliOnlineResult
		select {
		case res = <-onlineCh:
		case <-ctx.Done():
			return sdk.Stop, ctx.Err()
		}
		timing.onlineMS = res.elapsedMS
		if res.err == nil {
			viewers := res.viewers
			meta.Online = &viewers
		}
	}
	if coverCh != nil {
		var res biliCoverResult
		select {
		case res = <-coverCh:
		case <-ctx.Done():
			return sdk.Stop, ctx.Err()
		}
		timing.coverMS = res.elapsedMS
		if res.err != nil {
			p.logger.Warn("rconsole cover failed", "account", account, "video", videoKey, "error", res.err)
		} else {
			meta.coverURI = res.uri
		}
	}

	renderStarted := time.Now()
	result, cardMeta := p.renderCardWithMeta(ctx, c.Store, c.Render, account, meta, fallback)
	timing.renderMS = time.Since(renderStarted).Milliseconds()
	timing.cardBytes = cardMeta.bytes
	timing.cardFmt = cardMeta.format
	return p.replyBiliCard(ctx, c, account, meta, result, fallback, config, &timing)
}

func (p *plugin) replyBiliCard(ctx context.Context, c *sdk.Context, account int64, meta videoMeta, result pluginkit.CardResult, fallback string, config settings, timing *biliTiming) (sdk.Result, error) {
	var segments []sdk.Segment
	if result.Image {
		segments = append(segments, result.Segment)
	} else {
		text := result.Text
		if text == "" {
			text = fallback
		}
		segments = append(segments, sdk.Text(text))
	}
	sendStarted := time.Now()
	defer func() {
		if timing != nil {
			timing.sendMS = time.Since(sendStarted).Milliseconds()
		}
	}()
	if _, err := c.Reply(ctx, segments...); err != nil {
		return sdk.Stop, fmt.Errorf("rconsole: send card: %w", err)
	}
	if config.SendVideo {
		job := videoJob{
			sender: c.Sender, outgoing: outgoingFor(c.Event, account, nil),
			meta: meta, maxBytes: config.MaxVideoMB << 20,
		}
		if !p.enqueue(job) {
			p.logger.Warn("rconsole video queue full or stopped", "account", account, "video", meta.BVID)
		}
	}
	return sdk.Stop, nil
}

func (p *plugin) handleDouyinMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	event := c.Event
	if event.PostType != "message" || (event.MessageType != "group" && event.MessageType != "private") {
		return sdk.Next, nil
	}
	if event.UserID <= 0 || event.SelfID <= 0 || event.UserID == event.SelfID {
		return sdk.Next, nil
	}
	if event.MessageType == "group" && event.GroupID <= 0 {
		return sdk.Next, nil
	}
	config := readSettings(c.Config)
	if !config.Enabled {
		return sdk.Next, nil
	}
	refs := parseDouyinRefsFromSegments(event.Message)
	if len(refs) == 0 {
		return sdk.Next, nil
	}
	if rconsoleYields(c, event) {
		return sdk.Next, nil
	}
	if !p.allowCooldown(cooldownKey(c) + ":douyin") {
		return sdk.Stop, nil
	}
	ref := refs[0]
	started := time.Now()
	timing := douyinTiming{started: started}
	if ref.isShort() {
		redirectStarted := time.Now()
		resolved, err := p.douyin.resolveShort(ctx, ref)
		timing.redirectMS = time.Since(redirectStarted).Milliseconds()
		if err != nil {
			p.logger.Warn("rconsole Douyin short link failed", "account", accountID(c), "error", err)
			if _, sendErr := c.Reply(ctx, sdk.Text("抖音分享链接解析失败，请直接发送作品完整链接。")); sendErr != nil {
				return sdk.Stop, sendErr
			}
			return sdk.Stop, nil
		}
		ref = resolved
	}
	account := accountID(c)
	job := douyinJob{
		sender: c.Sender, outgoing: outgoingFor(event, account, nil),
		meta: douyinMeta{AwemeID: ref.ID}, selfID: event.SelfID, timing: timing,
	}
	p.douyin.bindStore(c.Store)
	metaStarted := time.Now()
	metadataCtx, cancel := context.WithTimeout(ctx, douyinMetadataTimeout)
	meta, metaCacheHit, err := p.douyin.metadata(metadataCtx, account, ref)
	cancel()
	timing.metaMS = time.Since(metaStarted).Milliseconds()
	job.timing = timing
	if err != nil {
		p.logDouyinTiming(job, "none", err)
		p.logger.Warn("rconsole Douyin metadata failed", "account", account, "aweme", ref.ID, "error", err)
		fallback := "抖音作品解析失败，已保留原链接：\n" + ref.URL
		if _, sendErr := c.Reply(ctx, sdk.Text(fallback)); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	if metaCacheHit {
		timing.cacheHit = "meta"
	}
	job.meta = meta
	fallback := douyinFallback(meta)
	needsMedia := (meta.MediaType == "note" && len(meta.Images) > 1) ||
		(meta.MediaType == "video" && config.SendVideo)
	var prefetch *douyinPrefetch
	cardSent := make(chan struct{})
	if needsMedia {
		timing.mediaStart = time.Now()
		prefetch = p.startDouyinPrefetch(ctx, meta)
	}
	renderStarted := time.Now()
	result, cardMeta, cardCacheHit := p.renderDouyinCard(ctx, c.Store, c.Render, account, meta, fallback)
	timing.renderMS = time.Since(renderStarted).Milliseconds()
	timing.cardBytes = cardMeta.bytes
	timing.cardFmt = cardMeta.format
	if cardCacheHit {
		timing.cacheHit = "card"
	}
	var segments []sdk.Segment
	if result.Image {
		segments = append(segments, result.Segment)
	} else {
		text := result.Text
		if text == "" {
			text = fallback
		}
		segments = append(segments, sdk.Text(text))
	}
	sendStarted := time.Now()
	var replyErr error
	if _, err := c.Reply(ctx, segments...); err != nil {
		replyErr = fmt.Errorf("rconsole: send Douyin card: %w", err)
	}
	timing.sendMS = time.Since(sendStarted).Milliseconds()
	job.timing = timing
	job.prefetch = prefetch
	job.cardSent = cardSent
	if replyErr != nil {
		if prefetch != nil {
			prefetch.abort()
		}
		p.logDouyinTiming(job, "none", replyErr)
		return sdk.Stop, replyErr
	}
	close(cardSent)
	if needsMedia {
		if !p.enqueueDouyin(job) {
			if prefetch != nil {
				prefetch.abort()
			}
			queueErr := errors.New("rconsole: Douyin media queue full or stopped")
			p.logDouyinTiming(job, "queue_full", queueErr)
			p.logger.Warn("rconsole Douyin media queue full or stopped", "account", account, "aweme", meta.AwemeID)
		}
		return sdk.Stop, nil
	}
	p.logDouyinTiming(job, "none", nil)
	return sdk.Stop, nil
}

func (p *plugin) handleXiaoheiheMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	event := c.Event
	if event.PostType != "message" || (event.MessageType != "group" && event.MessageType != "private") {
		return sdk.Next, nil
	}
	if event.UserID <= 0 || event.SelfID <= 0 || event.UserID == event.SelfID {
		return sdk.Next, nil
	}
	if event.MessageType == "group" && event.GroupID <= 0 {
		return sdk.Next, nil
	}
	config := readSettings(c.Config)
	if !config.Enabled {
		return sdk.Next, nil
	}
	refs := parseXiaoheiheRefsFromSegments(event.Message)
	if len(refs) == 0 {
		return sdk.Next, nil
	}
	if rconsoleYields(c, event) {
		return sdk.Next, nil
	}
	if !p.allowCooldown(cooldownKey(c) + ":xhh") {
		return sdk.Stop, nil
	}
	ref := refs[0]
	account := accountID(c)
	p.xhh.bindStore(c.Store)
	apiCtx, cancel := context.WithTimeout(ctx, xhhAPITimeout)
	meta, err := p.xhh.metadata(apiCtx, account, ref)
	cancel()
	if err != nil {
		p.logger.Warn("rconsole Heybox metadata failed", "account", account, "link", ref.ID, "error", err)
		fallback := "小黑盒帖子解析失败，已保留原链接：\n" + ref.URL
		if _, sendErr := c.Reply(ctx, sdk.Text(fallback)); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	fallback := xhhFallback(meta)
	result := p.renderXhhCard(ctx, c.Store, c.Render, account, meta, fallback)
	var segments []sdk.Segment
	if result.Image {
		segments = append(segments, result.Segment)
	} else {
		text := result.Text
		if text == "" {
			text = fallback
		}
		segments = append(segments, sdk.Text(text))
	}
	if _, err := c.Reply(ctx, segments...); err != nil {
		return sdk.Stop, fmt.Errorf("rconsole: send Heybox card: %w", err)
	}
	if len(meta.Images) > 1 {
		urls := meta.Images
		if len(urls) > xhhGalleryMaxImages {
			urls = urls[:xhhGalleryMaxImages]
		}
		job := galleryJob{
			sender: c.Sender, outgoing: outgoingFor(event, account, nil),
			title: meta.Title, urls: urls, selfID: event.SelfID, linkID: meta.LinkID,
		}
		if !p.enqueueGallery(job) {
			p.logger.Warn("rconsole Heybox gallery queue full or stopped", "account", account, "link", meta.LinkID)
		}
	}
	return sdk.Stop, nil
}

// biliCardRenderer builds one card renderer for the exact content height of
// the current video. The cover is an inline data URI, so document_stable is
// enough: the image is decoded from memory and no network asset remains.
func (p *plugin) biliCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if height <= 0 {
		height = biliCardHeight(cardData{})
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.template, pluginkit.CardOptions{
		Width: biliCardWidth, Height: height, DeviceScaleFactor: 2,
		Timeout: 12 * time.Second, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
	})
}

func (p *plugin) xhhCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if height <= 0 {
		height = xhhCardBase
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.xhhTemplate, pluginkit.CardOptions{
		Width: pluginkit.PosterGlassWidth, Height: height,
		Timeout: 12 * time.Second, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
	})
}

// cacheRenderedCard writes the successful payload before the single-flight
// waiter is released. The loader also writes after returning, but this earlier
// write closes the tiny window where a late caller could start a second render
// between the flight teardown and the loader's cache write.
func cacheRenderedCard(ctx context.Context, store sdk.KVStore, key string, payload []byte, cacheable bool) {
	cacheRenderedCardWithTTL(ctx, store, key, payload, cacheable, cardCacheTTL)
}

func cacheRenderedCardWithTTL(ctx context.Context, store sdk.KVStore, key string, payload []byte, cacheable bool, ttl time.Duration) {
	if !cacheable || store == nil || len(payload) == 0 {
		return
	}
	_ = store.Set(ctx, key, payload, ttl)
}

// renderCard coalesces successful card pipelines, not just Bilibili metadata:
// concurrent groups posting the same video share one cover download, one HTML
// render and one JPEG compression. A cover download failure deliberately
// bypasses the KV cache so a placeholder card cannot be cached for the whole
// Bilibili two-minute window.
func (p *plugin) renderCard(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta videoMeta, fallback string) pluginkit.CardResult {
	result, _ := p.renderCardWithMeta(ctx, store, renderer, account, meta, fallback)
	return result
}

func (p *plugin) renderCardWithMeta(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta videoMeta, fallback string) (pluginkit.CardResult, cardPayloadMeta) {
	if renderer == nil {
		return pluginkit.CardResult{Text: fallback, Err: sdk.ErrRenderUnavailable}, cardPayloadMeta{}
	}
	data := buildCardData(meta)
	p.bindBiliCardCache(store)
	videoKey := meta.BVID
	if videoKey == "" {
		videoKey = strconv.FormatInt(meta.AID, 10)
	}
	cacheKey := biliCardCacheKey(account, meta)

	// The handler prefetches the resized cover concurrently with the optional
	// online request. A failed prefetch is known before this loader runs, so the
	// card still renders with its placeholder but is not cached. Direct callers
	// (tests and internal pipelines) keep the original download-on-demand path.
	coverFailed := meta.coverAttempted && meta.coverURI == ""
	payload, err := p.biliCardCache.LoadWithCachePolicy(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		if data.Cover != "" {
			switch {
			case meta.coverURI != "":
				data.Cover = template.URL(meta.coverURI)
			case meta.coverAttempted:
				data.Cover = ""
				data.HasCover = false
			default:
				coverCtx, coverCancel := context.WithTimeout(loadCtx, coverTimeout)
				uri, coverErr := p.bili.coverDataURI(coverCtx, string(data.Cover), pluginkit.DefaultCoverMaxWidth)
				coverCancel()
				if coverErr != nil {
					coverFailed = true
					data.Cover = ""
					data.HasCover = false
					p.logger.Warn("rconsole cover failed", "account", account, "video", videoKey, "error", coverErr)
				} else {
					data.Cover = template.URL(uri)
				}
			}
		}
		card, cardErr := p.biliCardRenderer(renderer, biliCardHeight(data))
		if cardErr != nil {
			return nil, cardErr
		}
		payload, renderErr := p.renderCardPayload(loadCtx, card, data, fallback)
		if renderErr == nil {
			cacheRenderedCardWithTTL(loadCtx, store, cacheKey, payload, !coverFailed, biliCardCacheTTL)
		}
		return payload, renderErr
	}, func([]byte) bool {
		return !coverFailed
	})
	if err != nil {
		return pluginkit.CardResult{Text: fallback, Err: err}, cardPayloadMeta{}
	}
	result, metaInfo := decodeCardPayloadWithMeta(payload, fallback)
	return result, metaInfo
}

func biliCardCacheKey(account int64, meta videoMeta) string {
	videoKey := meta.BVID
	if videoKey == "" {
		videoKey = strconv.FormatInt(meta.AID, 10)
	}
	titleHash := sha256.Sum256([]byte(meta.Title))
	return fmt.Sprintf("rconsole:card:v22:%d:%s:%d:%x", account, videoKey, meta.Page, titleHash[:4])
}

func (p *plugin) bindBiliCardCache(store sdk.KVStore) {
	p.biliCacheOnce.Do(func() {
		p.biliCardCache = pluginkit.NewLoader(store, biliCardCacheTTL)
	})
}

func (p *plugin) cachedBiliCard(ctx context.Context, store sdk.KVStore, account int64, meta videoMeta) (pluginkit.CardResult, int, string, bool) {
	if store == nil {
		return pluginkit.CardResult{}, 0, "", false
	}
	payload, err := store.Get(ctx, biliCardCacheKey(account, meta))
	if err != nil || len(payload) == 0 {
		return pluginkit.CardResult{}, 0, "", false
	}
	result, metaInfo := decodeCardPayloadWithMeta(payload, videoFallback(meta))
	if result.Err != nil || !result.Image {
		return pluginkit.CardResult{}, 0, "", false
	}
	return result, metaInfo.bytes, metaInfo.format, true
}

// renderXhhCard mirrors the Bilibili pipeline, but picks a different viewport
// when a cover exists. A failed cover download is not cached, so a later retry
// can recover the visual card instead of serving a text-only variant for ten
// minutes.
func (p *plugin) renderXhhCard(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta xhhMeta, fallback string) pluginkit.CardResult {
	if renderer == nil {
		return pluginkit.CardResult{Text: fallback, Err: sdk.ErrRenderUnavailable}
	}
	data := buildXhhCardData(meta)
	p.bindCardCache(store)
	cacheKey := fmt.Sprintf("rconsole:xhh:card:v8:%d:%s", account, meta.LinkID)
	coverFailed := false
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		hasCover := data.Cover != ""
		if hasCover {
			coverCtx, coverCancel := context.WithTimeout(loadCtx, coverTimeout)
			uri, imageWidth, imageHeight, coverErr := p.xhhCoverDataURIWithSize(coverCtx, string(data.Cover))
			coverCancel()
			if coverErr != nil {
				coverFailed = true
				hasCover = false
				data.Cover = ""
				p.logger.Warn("rconsole Heybox cover failed", "account", account, "link", meta.LinkID, "error", coverErr)
			} else {
				data.Cover = template.URL(uri)
				data.IsPortrait = imageHeight > imageWidth
			}
		}
		emojiURIs := p.xhhEmojiDataURIs(loadCtx, account, data.Summary, meta.EmojiMap)
		data.SummaryTokens = xhhSummaryTokens(data.Summary, emojiURIs)
		card, cardErr := p.xhhCardRenderer(renderer, xhhCardHeight(data, hasCover))
		if cardErr != nil {
			return nil, cardErr
		}
		payload, renderErr := p.renderXhhCardPayload(loadCtx, card, data, fallback)
		if renderErr == nil {
			cacheRenderedCard(loadCtx, store, cacheKey, payload, !coverFailed)
		}
		return payload, renderErr
	}, func([]byte) bool {
		return !coverFailed
	})
	if err != nil {
		return pluginkit.CardResult{Text: fallback, Err: err}
	}
	return decodeCardPayload(payload, fallback)
}

func (p *plugin) renderXhhCardPayload(ctx context.Context, card *pluginkit.CardRenderer, data xhhCardData, fallback string) ([]byte, error) {
	result := card.Render(ctx, data, fallback)
	if !result.Image {
		if result.Err != nil {
			return nil, result.Err
		}
		return nil, errors.New("rconsole: Heybox card renderer returned text")
	}
	decoded, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		return nil, err
	}
	if len(decoded) > pluginkit.MaxCardBytes {
		return nil, errors.New("rconsole: rendered Heybox card exceeds the OneBot image budget")
	}
	return json.Marshal(cachedCard{Format: format, Data: decoded})
}

func (p *plugin) renderCardPayload(ctx context.Context, card *pluginkit.CardRenderer, data cardData, fallback string) ([]byte, error) {
	result := card.Render(ctx, data, fallback)
	if !result.Image {
		if result.Err != nil {
			return nil, result.Err
		}
		return nil, errors.New("rconsole: card renderer returned text")
	}
	decoded, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		return nil, err
	}
	if len(decoded) > pluginkit.MaxCardBytes {
		return nil, errors.New("rconsole: rendered card exceeds the OneBot image budget")
	}
	return json.Marshal(cachedCard{Format: format, Data: decoded})
}

func decodeCardPayload(payload []byte, fallback string) pluginkit.CardResult {
	result, _ := decodeCardPayloadWithMeta(payload, fallback)
	return result
}

func decodeCardPayloadWithMeta(payload []byte, fallback string) (pluginkit.CardResult, cardPayloadMeta) {
	var cached cachedCard
	if err := json.Unmarshal(payload, &cached); err != nil {
		return pluginkit.CardResult{Text: fallback, Err: err}, cardPayloadMeta{}
	}
	if len(cached.Data) == 0 || len(cached.Data) > pluginkit.MaxCardBytes {
		return pluginkit.CardResult{Text: fallback, Err: errors.New("rconsole: cached card has an invalid size")}, cardPayloadMeta{}
	}
	segment := sdk.ImagePNG(cached.Data)
	if cached.Format == "jpeg" {
		segment = sdk.ImageJPEG(cached.Data)
	}
	return pluginkit.CardResult{Segment: segment, Image: true}, cardPayloadMeta{bytes: len(cached.Data), format: cached.Format}
}
