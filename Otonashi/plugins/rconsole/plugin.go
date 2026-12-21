package rconsole

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	PluginID       = "rconsole"
	PluginVersion  = "0.1.0"
	PluginPriority = 4500

	helpRuleID   = "rconsole.help"
	linkRuleID   = "rconsole.bili_link"
	xhhRuleID    = "rconsole.xhh_link"
	douyinRuleID = "rconsole.douyin_link"
	xhsRuleID    = "rconsole.xhs_link"
	mysRuleID    = "rconsole.miyoushe_link"

	neteasePickRuleID   = "rconsole.netease_pick"
	neteaseListenRuleID = "rconsole.netease_listen"
	neteasePlayRuleID   = "rconsole.netease_play"

	defaultQueueSize = 64
	defaultWorkers   = 2
	cooldownPeriod   = 10 * time.Second
	metadataTimeout  = 10 * time.Second
	coverTimeout     = 2500 * time.Millisecond
	cardCacheTTL     = 10 * time.Minute
	// biliCardCacheTTL keeps Bilibili cards short-lived: the card embeds the
	// online pill and cover, and a 2 minute window is enough to collapse repost
	// bursts without serving visibly stale counters.
	biliCardCacheTTL = 120 * time.Second

	neteaseSelectionTTL = 5 * time.Minute
	// neteaseCardBase is the fixed part of the crystal-glass list card height
	// (border, body padding, header, gaps, hint and footer); each song row adds
	// neteaseTrackHeight inside neteaseCardLayoutHeight.
	neteaseCardBase      = 191
	neteaseTrackHeight   = 66
	neteaseMaxCardHeight = neteaseCardBase + neteaseCardMaxRows*neteaseTrackHeight

	// xhhCardBase/xhhCoverExtra/xhhTitleLineHeight/xhhSummaryLineHeight stay
	// aligned with the crystal-glass Heybox geometry in xiaoheihe.go.
	xhhCardBase            = 123
	xhhCoverExtra          = 389
	xhhTitleLineHeight     = 34
	xhhSummaryLineHeight   = 24
	xhhSummaryUnitsPerLine = 45

	// Bilibili crystal-glass poster geometry lives in bili_card.go on the shared
	// 760 px canvas; the Douyin card mirrors it in douyin.go.
	biliCardWidth = pluginkit.PosterGlassWidth

	mediaCardCoverWidth          = 652
	mediaCardCoverDefault        = 366
	mediaCardCoverMinHeight      = 260
	mediaCardCoverMaxHeight      = 480
	mediaCardCoverPortraitHeight = 440
	mediaCardPillMaxWidth        = 280.0
)

//go:embed card.html
var cardHTML []byte

//go:embed xiaoheihe_card.html
var xhhCardHTML []byte

//go:embed netease_card.html
var neteaseCardHTML []byte

//go:embed douyin_card.html
var douyinCardHTML []byte

//go:embed miyoushe_card.html
var miyousheCardHTML []byte

//go:embed xiaohongshu_card.html
var xhsCardHTML []byte

// Options injects test seams. Zero values use the process-wide pooled HTTP
// client, api.bilibili.com/api.xiaoheihe.cn/music.163.com, the OS temp
// directory, two workers and a 64-job queue.
type Options struct {
	HTTPClient      *http.Client
	APIBase         string
	XHHAPIBase      string
	NeteaseAPIBase  string
	XHHImageFetcher XHHImageFetcher
	// DouyinHTTPClient and DouyinPageBase are the local-test seam for the
	// Douyin page/media pipeline. Production leaves both empty and uses the
	// redirect-checking client with the official m.douyin.com page base.
	DouyinHTTPClient *http.Client
	DouyinPageBase   string
	// XHSBase, XHSImageFetcher and XHSVideoOpener are the local-test seam for
	// the Xiaohongshu pipeline. Production leaves them empty and uses the
	// redirect-checking client, the official www.xiaohongshu.com page base and
	// the validated 5 MiB/50 MiB downloaders.
	XHSBase         string
	XHSImageFetcher XHSImageFetcher
	XHSVideoOpener  XHSVideoOpener
	// MiyousheHTTPClient, MiyousheAPIBase, MiyousheImageFetcher and
	// MiyousheVideoOpener are the local-test seam for the Miyoushe pipeline.
	// Production leaves them empty and uses the first-party API base, the
	// public-IP dialer and the validated 5 MiB/50 MiB downloaders.
	MiyousheHTTPClient   *http.Client
	MiyousheAPIBase      string
	MiyousheImageFetcher MiyousheImageFetcher
	MiyousheVideoOpener  MiyousheVideoOpener
	// XHHEmojiFetcher is the emoji-only test seam. Production uses the 512 KiB
	// capped downloader; the host allowlist is enforced before either path.
	XHHEmojiFetcher XHHImageFetcher
	// XHHEmojiCatalogURL optionally points at a public JSON emoji catalog. The
	// built-in official table remains the offline fallback.
	XHHEmojiCatalogURL string
	TempDir            string
	Logger             *slog.Logger
	Now                func() time.Time
	QueueSize          int
	Workers            int
	// BackgroundImageWithOrigin supplies the optional #R帮助 backdrop and the
	// unscaled bytes kept for #查看原图. Nil keeps the gradient-only card; the
	// browser never fetches the picture itself.
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
}

type plugin struct {
	options  Options
	logger   *slog.Logger
	http     *http.Client
	bili     *biliClient
	xhh      *xhhClient
	netease  *neteaseClient
	douyin   *douyinClient
	xhs      *xhsClient
	miyoushe *miyousheClient
	resolver *shortResolver
	now      func() time.Time
	tempDir  string

	template *sdk.HTMLTemplate
	// helpTemplate parses the #R帮助 glass poster once per instance.
	helpTemplate      *sdk.HTMLTemplate
	helpBackgroundFor func(context.Context, BackgroundImageRequest) BackgroundImage
	helpHeroes        *rconsoleHelpHeroCache
	helpPNG           *pluginkit.CardPNGCache

	xhhTemplate      *sdk.HTMLTemplate
	neteaseTemplate  *sdk.HTMLTemplate
	douyinTemplate   *sdk.HTMLTemplate
	xhsTemplate      *sdk.HTMLTemplate
	miyousheTemplate *sdk.HTMLTemplate

	cacheOnce sync.Once
	cardCache *pluginkit.Loader

	biliCacheOnce sync.Once
	biliCardCache *pluginkit.Loader

	startMu sync.Mutex
	gen     *rconsoleGeneration

	cooldownMu sync.Mutex
	cooldowns  map[string]time.Time

	setupErr error
}

// rconsoleGeneration owns everything that belongs to one Start/Stop lifetime.
// A timed-out Stop leaves its old generation isolated: a later Start creates a
// fresh context, queues and WaitGroup, so old workers or prefetches can never
// consume new jobs or pollute the next Stop.
type rconsoleGeneration struct {
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	jobs         chan videoJob
	galleryJobs  chan galleryJob
	douyinJobs   chan douyinJob
	xhsJobs      chan xhsJob
	miyousheJobs chan miyousheJob
}

// New constructs the R plugin. Embedded-template and API-base failures are
// carried to Register, so application startup fails before traffic is accepted
// instead of discovering a broken card on the first link.
func New(options Options) sdk.Plugin {
	providedHTTPClient := options.HTTPClient
	if options.HTTPClient == nil {
		options.HTTPClient = pluginkit.HTTPClient()
	}
	if options.APIBase == "" {
		options.APIBase = "https://api.bilibili.com"
	}
	if options.XHHAPIBase == "" {
		options.XHHAPIBase = "https://api.xiaoheihe.cn"
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.QueueSize <= 0 {
		options.QueueSize = defaultQueueSize
	}
	if options.Workers <= 0 {
		options.Workers = defaultWorkers
	}
	tempDir := options.TempDir
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	// Production gets a dedicated Bilibili pool shared by the short-link
	// redirector, the API client and the cover downloader. Tests that inject an
	// HTTPClient keep their own transport seam unchanged.
	biliHTTPClient := options.HTTPClient
	if providedHTTPClient == nil {
		biliHTTPClient = newBiliHTTPClient()
	}
	instance := &plugin{
		options: options, logger: options.Logger, http: options.HTTPClient,
		now: options.Now, tempDir: tempDir,
		helpBackgroundFor: options.BackgroundImageWithOrigin,
		helpHeroes:        newRConsoleHelpHeroCache(options.Now),
		helpPNG:           pluginkit.NewCardPNGCache(rconsoleHelpPNGEntries, rconsoleHelpPNGBytes, rconsoleHelpPNGTTL),
		cooldowns:         make(map[string]time.Time),
	}
	parsed, err := sdk.ParseHTMLTemplate("rconsole.card", string(cardHTML))
	if err != nil {
		instance.setupErr = err
	} else {
		instance.template = parsed
	}
	parsedHelp, err := sdk.ParseHTMLTemplate("rconsole.help", helpTemplateText)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	} else {
		instance.helpTemplate = parsedHelp
	}
	parsedXhh, err := sdk.ParseHTMLTemplate("rconsole.xiaoheihe", string(xhhCardHTML))
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	} else {
		instance.xhhTemplate = parsedXhh
	}
	parsedNetease, err := sdk.ParseHTMLTemplate("rconsole.netease", string(neteaseCardHTML))
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	} else {
		instance.neteaseTemplate = parsedNetease
	}
	parsedDouyin, err := sdk.ParseHTMLTemplate("rconsole.douyin", string(douyinCardHTML))
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	} else {
		instance.douyinTemplate = parsedDouyin
	}
	parsedXhs, err := sdk.ParseHTMLTemplate("rconsole.xiaohongshu", string(xhsCardHTML))
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	} else {
		instance.xhsTemplate = parsedXhs
	}
	parsedMys, err := sdk.ParseHTMLTemplate("rconsole.miyoushe", string(miyousheCardHTML))
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	} else {
		instance.miyousheTemplate = parsedMys
	}
	client, err := newBiliClient(biliHTTPClient, options.APIBase, options.Now)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	instance.bili = client
	xhhClient, err := newXhhClient(options.HTTPClient, options.XHHAPIBase, options.Now)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	if xhhClient != nil {
		xhhClient.emojiCatalogURL = strings.TrimSpace(options.XHHEmojiCatalogURL)
	}
	instance.xhh = xhhClient
	neteaseClient, err := newNeteaseClient(options.HTTPClient, options.NeteaseAPIBase, options.Now)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	instance.netease = neteaseClient
	douyinClient, err := newDouyinClient(options.DouyinHTTPClient, options.DouyinPageBase, options.Now)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	instance.douyin = douyinClient
	xhsClient, err := newXhsClient(providedHTTPClient, options.XHSBase, options.Now)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	if xhsClient != nil {
		xhsClient.imageFetcher = options.XHSImageFetcher
		xhsClient.videoOpener = options.XHSVideoOpener
	}
	instance.xhs = xhsClient
	miyousheClient, err := newMiyousheClient(options.MiyousheHTTPClient, options.MiyousheAPIBase, options.Now)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	if miyousheClient != nil {
		miyousheClient.imageFetcher = options.MiyousheImageFetcher
		miyousheClient.videoOpener = options.MiyousheVideoOpener
	}
	instance.miyoushe = miyousheClient
	instance.resolver = newShortResolver(biliHTTPClient)
	return instance
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: PluginID, Version: PluginVersion, Priority: PluginPriority,
		Description: "B站、抖音、小红书、小黑盒、米游社链接/QQ卡片解析与网易云公开点歌",
		Events:      []string{"message"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage,
		},
	}
}

func (p *plugin) Register(router sdk.Router) error {
	if p.setupErr != nil {
		return p.setupErr
	}
	if p.template == nil || p.helpTemplate == nil || p.bili == nil || p.xhh == nil || p.xhhTemplate == nil ||
		p.netease == nil || p.neteaseTemplate == nil || p.resolver == nil ||
		p.douyin == nil || p.douyinTemplate == nil ||
		p.xhs == nil || p.xhsTemplate == nil ||
		p.miyoushe == nil || p.miyousheTemplate == nil {
		return errors.New("rconsole: plugin is not initialized")
	}
	if err := router.Rule(sdk.Rule{
		ID: helpRuleID, Event: "message",
		Description: "查看 R 插件功能说明",
		Pattern:     `^#?(R帮助|r帮助|R菜单|r菜单)$`,
	}, p.handleHelp); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: rconsoleOriginRuleID, Event: "message",
		Description: "查看引用 R 插件帮助卡片使用的背景原图",
		Pattern:     pluginkit.OriginPattern,
	}, p.handleOrigin); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: neteasePickRuleID, Event: "message",
		Description: "搜索网易云公开音乐并生成点歌候选卡片",
		Pattern:     `^#?(点歌|网易云点歌)\s*(.+)$`,
	}, p.handleNeteasePick); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: neteaseListenRuleID, Event: "message",
		Description: "按候选编号试听当前会话的网易云歌曲",
		Pattern:     `^#?听\s*([1-9][0-9]*)$`,
	}, p.handleNeteaseListen); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: neteasePlayRuleID, Event: "message",
		Description: "搜索网易云音乐并直接播放第一首可用曲目",
		Pattern:     `^#?播放\s*(.+)$`,
	}, p.handleNeteasePlay); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: xhhRuleID, Event: "message",
		Description: "自动解析小黑盒帖子链接并回复简介卡片",
		Pattern:     `(?i)(xiaoheihe\.cn|heybox\.cn)`,
	}, p.handleXiaoheiheMessage); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: douyinRuleID, Event: "message",
		Description: "自动解析抖音视频/图文链接与 QQ 分享卡片",
		Pattern:     `(?i)(v\.douyin\.com|douyin\.com/(video|note|share)|iesdouyin\.com/share)`,
	}, p.handleDouyinMessage); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: xhsRuleID, Event: "message",
		Description: "自动解析小红书笔记/视频链接与 QQ 分享卡片",
		Pattern:     `(?i)(xhslink\.com|xiaohongshu\.com)`,
	}, p.handleXiaohongshuMessage); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: mysRuleID, Event: "message",
		Description: "自动解析米游社帖子链接与 QQ 分享卡片",
		Pattern:     `(?i)(miyoushe\.com|bbs\.mihoyo\.com)`,
	}, p.handleMiyousheMessage); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: linkRuleID, Event: "message",
		Description: "自动解析 B站链接并回复简介卡片",
		Pattern:     `(?i)(b23\.tv|bili2233\.cn|bilibili\.com/video|BV[0-9A-Za-z]{10}|\bav[0-9]{1,12}\b)`,
	}, p.handleMessage); err != nil {
		return err
	}
	// A QQ share card carries its URL inside a json segment, so the text-only
	// rule pattern cannot see it. The accept hook runs before ordinary rules
	// and returns AcceptReturn only after this plugin actually handled the
	// event; unrelated json segments fall through untouched.
	return router.Accept(p.acceptJSONCard)
}

func (p *plugin) activeGeneration() *rconsoleGeneration {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	if p.gen == nil || p.gen.ctx.Err() != nil {
		return nil
	}
	return p.gen
}

// prefetchGeneration reserves one WaitGroup slot under startMu. Doing the
// check and Add(1) with the same lock Stop uses to detach the generation
// guarantees Stop cannot call Wait between the two, which would be a Go
// WaitGroup reuse panic.
func (p *plugin) prefetchGeneration(parent context.Context) (context.Context, *rconsoleGeneration) {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	if p.gen != nil && p.gen.ctx.Err() == nil {
		p.gen.wg.Add(1)
		return p.gen.ctx, p.gen
	}
	if parent != nil {
		return context.WithoutCancel(parent), nil
	}
	return context.Background(), nil
}

func (p *plugin) Start(ctx context.Context) error {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	if p.gen != nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queueSize := p.options.QueueSize
	if queueSize <= 0 {
		queueSize = defaultQueueSize
	}
	workers := p.options.Workers
	if workers <= 0 {
		workers = defaultWorkers
	}
	genCtx, cancel := context.WithCancel(ctx)
	gen := &rconsoleGeneration{
		ctx:          genCtx,
		cancel:       cancel,
		jobs:         make(chan videoJob, queueSize),
		galleryJobs:  make(chan galleryJob, queueSize),
		douyinJobs:   make(chan douyinJob, queueSize),
		xhsJobs:      make(chan xhsJob, queueSize),
		miyousheJobs: make(chan miyousheJob, queueSize),
	}
	p.gen = gen
	gen.wg.Add(workers)
	for index := 0; index < workers; index++ {
		go p.worker(gen)
	}
	return nil
}

func (p *plugin) Stop(ctx context.Context) error {
	p.startMu.Lock()
	gen := p.gen
	p.gen = nil
	p.startMu.Unlock()
	if p.helpHeroes != nil {
		p.helpHeroes.clear()
	}
	if p.helpPNG != nil {
		p.helpPNG.Clear()
	}
	if gen == nil {
		return nil
	}
	gen.cancel()
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan struct{})
	go func() {
		gen.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		gen.drainJobs()
		return nil
	case <-ctx.Done():
		// The detached generation is isolated from any future Start: finish
		// draining its queues only after its own workers have exited.
		go func() {
			<-done
			gen.drainJobs()
		}()
		return ctx.Err()
	}
}

// drainJobs discards work that was queued but not started before shutdown. A
// plugin generation must not replay stale senders into a later Start.
func (g *rconsoleGeneration) drainJobs() {
	for {
		select {
		case <-g.jobs:
		case <-g.galleryJobs:
		case job := <-g.douyinJobs:
			if job.prefetch != nil {
				job.prefetch.abort()
			}
		case job := <-g.xhsJobs:
			if job.prefetch != nil {
				job.prefetch.abort()
			}
		case job := <-g.miyousheJobs:
			if job.prefetch != nil {
				job.prefetch.abort()
			}
		default:
			return
		}
	}
}

func (p *plugin) worker(gen *rconsoleGeneration) {
	defer gen.wg.Done()
	for {
		// Prefer cancellation over buffered work so a stopped generation never
		// starts a new job after its context was cancelled; drainJobs owns the
		// remaining queue entries (including prefetch cleanup).
		select {
		case <-gen.ctx.Done():
			return
		default:
		}
		select {
		case <-gen.ctx.Done():
			return
		case job := <-gen.jobs:
			p.deliverVideo(gen.ctx, job)
		case job := <-gen.galleryJobs:
			p.deliverGallery(gen.ctx, job)
		case job := <-gen.douyinJobs:
			p.deliverDouyin(gen.ctx, job)
		case job := <-gen.xhsJobs:
			p.deliverXhs(gen.ctx, job)
		case job := <-gen.miyousheJobs:
			p.deliverMiyoushe(gen.ctx, job)
		}
	}
}

func (p *plugin) enqueueGallery(job galleryJob) bool {
	gen := p.activeGeneration()
	if gen == nil {
		return false
	}
	select {
	case gen.galleryJobs <- job:
		return true
	case <-gen.ctx.Done():
		return false
	default:
		return false
	}
}

func (p *plugin) enqueueDouyin(job douyinJob) bool {
	gen := p.activeGeneration()
	if gen == nil {
		return false
	}
	select {
	case gen.douyinJobs <- job:
		return true
	case <-gen.ctx.Done():
		return false
	default:
		return false
	}
}

func (p *plugin) enqueue(job videoJob) bool {
	gen := p.activeGeneration()
	if gen == nil {
		return false
	}
	select {
	case gen.jobs <- job:
		return true
	case <-gen.ctx.Done():
		return false
	default:
		return false
	}
}

func (p *plugin) bindCardCache(store sdk.KVStore) {
	p.cacheOnce.Do(func() {
		p.cardCache = pluginkit.NewLoader(store, cardCacheTTL)
	})
}

func (p *plugin) allowCooldown(key string) bool {
	now := p.now()
	p.cooldownMu.Lock()
	defer p.cooldownMu.Unlock()
	if until, exists := p.cooldowns[key]; exists && now.Before(until) {
		return false
	}
	p.cooldowns[key] = now.Add(cooldownPeriod)
	if len(p.cooldowns) > 512 {
		for candidate, until := range p.cooldowns {
			if now.After(until) {
				delete(p.cooldowns, candidate)
			}
		}
	}
	return true
}

func (p *plugin) acceptJSONCard(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.AcceptNextPlugin, nil
	}
	if !hasJSONSegment(c.Event.Message) {
		return sdk.AcceptNextPlugin, nil
	}
	// Route by the host actually present in the card. Xiaohongshu is checked
	// first: its share cards use the same qqdocurl/jumpUrl names as the other
	// platforms, and the official-host gate keeps each parser isolated.
	if refs := parseXhsRefsFromSegments(c.Event.Message); len(refs) > 0 {
		result, err := p.handleXiaohongshuMessage(ctx, c)
		if err != nil {
			return sdk.AcceptNextPlugin, err
		}
		if result == sdk.Stop {
			return sdk.AcceptReturn, nil
		}
	}
	if refs := parseMiyousheRefsFromSegments(c.Event.Message); len(refs) > 0 {
		result, err := p.handleMiyousheMessage(ctx, c)
		if err != nil {
			return sdk.AcceptNextPlugin, err
		}
		if result == sdk.Stop {
			return sdk.AcceptReturn, nil
		}
	}
	if refs := parseDouyinRefsFromSegments(c.Event.Message); len(refs) > 0 {
		result, err := p.handleDouyinMessage(ctx, c)
		if err != nil {
			return sdk.AcceptNextPlugin, err
		}
		if result == sdk.Stop {
			return sdk.AcceptReturn, nil
		}
	}
	if refs := parseXiaoheiheRefsFromSegments(c.Event.Message); len(refs) > 0 {
		result, err := p.handleXiaoheiheMessage(ctx, c)
		if err != nil {
			return sdk.AcceptNextPlugin, err
		}
		if result == sdk.Stop {
			return sdk.AcceptReturn, nil
		}
	}
	result, err := p.handleMessage(ctx, c)
	if err != nil {
		return sdk.AcceptNextPlugin, err
	}
	if result == sdk.Stop {
		return sdk.AcceptReturn, nil
	}
	return sdk.AcceptNextPlugin, nil
}

func hasJSONSegment(segments []sdk.Segment) bool {
	for _, segment := range segments {
		if strings.EqualFold(strings.TrimSpace(segment.Type), "json") {
			return true
		}
	}
	return false
}

func rconsoleYields(c *sdk.Context, event *sdk.Event) bool {
	if c == nil || c.Commands == nil {
		return false
	}
	return c.Commands.ClaimsHigherPriority(rconsoleEventText(event))
}

func rconsoleEventText(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range event.Message {
		if segment.Type != "text" {
			continue
		}
		if text, ok := segment.Data["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

func accountID(c *sdk.Context) int64 {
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

func cooldownKey(c *sdk.Context) string {
	if c == nil || c.Event == nil {
		return ""
	}
	if c.Event.MessageType == "group" {
		return fmt.Sprintf("%d:group:%d", accountID(c), c.Event.GroupID)
	}
	return fmt.Sprintf("%d:private:%d", accountID(c), c.Event.UserID)
}

func outgoingFor(event *sdk.Event, accountID int64, segments []sdk.Segment) sdk.Outgoing {
	if event == nil {
		return sdk.Outgoing{Message: segments, AccountID: accountID}
	}
	if event.MessageType == "group" {
		return sdk.Outgoing{MessageType: "group", GroupID: event.GroupID, Message: segments, AccountID: accountID}
	}
	return sdk.Outgoing{MessageType: "private", UserID: event.UserID, Message: segments, AccountID: accountID}
}

const helpText = `R插件（B站 · 抖音 · 小红书 · 小黑盒 · 米游社 · 网易云）
· 发送 B站视频链接、BV号或 av号，自动解析并回复简介卡片
· 支持 b23.tv / bili2233.cn 短链
· 发送抖音视频/图文链接、v.douyin.com 短链，或转发手机抖音 App 生成的 QQ 分享卡片，自动解析作品
· 抖音图文先发简介卡，再合并转发前 9 张高清配图；视频不超过 50 MiB 时后台补发无水印视频
· 发送小红书笔记/视频链接、xhslink.com 短链或 explore/discovery 链接，或转发手机小红书 App 生成的 QQ 分享卡片
· 小红书手账简介卡展示作者、图文/视频类型、发布日期与互动数据
· 小红书图文笔记超过 1 张图时，先发简介卡，再合并转发前 9 张高清配图
· 小红书视频笔记不超过 50 MiB 时后台补发；无直链、超限或下载失败只补原链接
· 发送小黑盒帖子链接，或直接转发手机小黑盒 App 生成的 QQ 分享卡片，自动解析 link_id 并回复简介卡
· 小黑盒正文摘要支持内置表情、互动数据与作者/专区信息自动提取；多图帖子先发简介卡，再合并转发前 9 张
· 发送米游社帖子链接（miyoushe.com/ys|sr|zzz|bh3 等 /article/<id>，或 m.miyoushe.com 的 #/article 路由），或转发米游社 App 的 QQ 分享卡片
· 米游社手账简介卡展示作者、游戏/论坛、图文/视频类型、发布日期与互动数据
· 米游社图文帖超过 1 张图时，先发简介卡，再合并转发前 9 张高清配图
· 米游社视频帖不超过 50 MiB 时后台补发；无直链、超限或下载失败只补原链接
· B站视频不超过配置上限时后台补发视频；无直链或超限时只补原链接
· 网易云：发送 #点歌 <关键词> 查看候选卡，再发送 #听N 试听对应曲目
· 网易云：发送 #播放 <关键词> 搜索并直接播放第一首可用曲目；VIP/无公开直链会给出提示
· 指令：#R帮助 / #R菜单`
