package rconsole

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"image"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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

	neteaseSelectionTTL  = 5 * time.Minute
	neteaseCardBase      = 308
	neteaseTrackHeight   = 60
	neteaseMaxCardHeight = neteaseCardBase + neteaseMaxCandidates*neteaseTrackHeight

	xhhCardBase            = 298
	xhhCoverExtra          = 276
	xhhTitleLineHeight     = 33
	xhhSummaryLineHeight   = 23
	xhhSummaryUnitsPerLine = 42

	// Bilibili cover-scrim geometry. The card is a full-bleed cover sheet:
	// 700 px outer, 11 px air, 678 px content frame, then a 34 px text gutter.
	// Heights are measured per card because title/meta/desc rows vary.
	biliCardWidth          = pluginkit.DefaultCardWidth
	biliCardInset          = 11.0
	biliContentPaddingX    = 34.0
	biliContentWidth       = float64(biliCardWidth) - 2*biliCardInset - 2*biliContentPaddingX
	biliCoverWidth         = 678.0
	biliCoverDefaultHeight = 381
	biliCoverMinHeight     = 240
	biliCoverMaxHeight     = 420
	biliCoverPortrait      = 440
	biliCoverTextGap       = -12.0
	biliPlainContentTop    = 44.0
	biliTitleFontSize      = 22.5
	// Chromium rounds the 1.32 line box of the 22.5 px title to 30 device px.
	biliTitleLineHeight = 30.0
	biliTitleMaxLines   = 2
	biliPlainTitleLines = 3
	biliMetaMarginTop   = 9.0
	biliMetaFontSize    = 12.0
	biliMetaLineHeight  = 19.0
	biliMetaRowGap      = 3.0
	biliMetaColumnGap   = 8.0
	biliMetaDotWidth    = 6.0
	biliDescMarginTop   = 9.0
	biliDescFontSize    = 12.5
	biliDescLineHeight  = 19.0
	biliDescMaxLines    = 2
	biliStatsMarginTop  = 22.0
	biliStatsHeight     = 117.0
	biliFooterMarginTop = 30.0
	biliFooterHeight    = 34.0
	biliBottomPadding   = 24.0

	mediaCardCoverWidth          = 652
	mediaCardCoverDefault        = 366
	mediaCardCoverMinHeight      = 260
	mediaCardCoverMaxHeight      = 480
	mediaCardCoverPortraitHeight = 440
	mediaCardPillMaxWidth        = 280.0
)

// mediaCoverLayout computes the hero container height and portrait mode for
// media cards (Douyin and Xiaohongshu). Landscape and square covers scale
// proportionally across the 652 px reference width clamped to [260, 480], while
// portrait covers use a fixed 440 px blurred-background contain layout so the
// subject is never cropped.
func mediaCoverLayout(imgW, imgH int) (height int, portrait bool) {
	if imgW <= 0 || imgH <= 0 {
		return mediaCardCoverDefault, false
	}
	if imgH > imgW {
		return mediaCardCoverPortraitHeight, true
	}
	height = int(math.Round(float64(mediaCardCoverWidth) * float64(imgH) / float64(imgW)))
	if height < mediaCardCoverMinHeight {
		return mediaCardCoverMinHeight, false
	}
	if height > mediaCardCoverMaxHeight {
		return mediaCardCoverMaxHeight, false
	}
	return height, false
}

func mediaPillWidths(texts []string, fontSize, horizontalPadding, maxWidth float64) []float64 {
	widths := make([]float64, 0, len(texts))
	for _, text := range texts {
		width := biliTextWidth(text, fontSize) + horizontalPadding
		if maxWidth > 0 && width > maxWidth {
			width = maxWidth
		}
		widths = append(widths, width)
	}
	return widths
}

func mediaMetaRowCount(widths []float64, contentWidth, gap float64) int {
	if len(widths) == 0 {
		return 1
	}
	rows, used := 1, 0.0
	for _, width := range widths {
		if used > 0 && used+gap+width > contentWidth {
			rows++
			used = width
			continue
		}
		if used > 0 {
			used += gap
		}
		used += width
	}
	return rows
}

// biliCoverLayout maps a real cover to the scrim hero. Landscape covers keep
// their full 16:9 or 4:3 framing across the 678 px frame (clamped to 240..420),
// while portrait covers use the tall contain band so heads and cover text are
// never cropped.
func biliCoverLayout(imgW, imgH int) (height int, portrait bool) {
	if imgW <= 0 || imgH <= 0 {
		return biliCoverDefaultHeight, false
	}
	if imgH > imgW {
		return biliCoverPortrait, true
	}
	height = int(math.Round(biliCoverWidth * float64(imgH) / float64(imgW)))
	if height < biliCoverMinHeight {
		return biliCoverMinHeight, false
	}
	if height > biliCoverMaxHeight {
		return biliCoverMaxHeight, false
	}
	return height, false
}

func biliContentTop(data cardData) int {
	if !data.HasCover {
		return int(biliPlainContentTop)
	}
	return data.CoverHeight + int(biliCoverTextGap)
}

// dataURICoverSize decodes only the image header of an inline base64 cover,
// so the real aspect ratio reaches the scrim hero without a second download or
// a pixel decode.
func dataURICoverSize(uri string) (int, int, bool) {
	if !strings.HasPrefix(uri, "data:image/") {
		return 0, 0, false
	}
	comma := strings.IndexByte(uri, ',')
	if comma < 0 || comma == len(uri)-1 {
		return 0, 0, false
	}
	payload, err := base64.StdEncoding.DecodeString(uri[comma+1:])
	if err != nil || len(payload) == 0 {
		return 0, 0, false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return 0, 0, false
	}
	return config.Width, config.Height, true
}

// biliCardHeight measures the exact viewport for the cover-scrim layout: air,
// hero, text gutter, title lines, borderless meta rows, optional real desc,
// 3x2 light stats and the left-aligned brand footer. No right-side badge is
// reserved, so a one-line title leaves no arbitrary empty slot.
func biliCardHeight(data cardData) int {
	maxTitleLines := biliTitleMaxLines
	contentTop := biliPlainContentTop
	if data.HasCover {
		contentTop = float64(data.CoverHeight) + biliCoverTextGap
	} else {
		maxTitleLines = biliPlainTitleLines
	}
	titleLines := biliWrappedLines(data.Title, biliTitleFontSize, biliContentWidth, maxTitleLines)
	metaRows := biliMetaRowCount(data)
	descHeight := 0.0
	if data.HasDesc {
		descLines := biliWrappedLines(data.Desc, biliDescFontSize, biliContentWidth, biliDescMaxLines)
		descHeight = biliDescMarginTop + float64(descLines)*biliDescLineHeight
	}
	height := 2*biliCardInset + contentTop +
		float64(titleLines)*biliTitleLineHeight +
		biliMetaMarginTop + float64(metaRows)*biliMetaLineHeight + float64(metaRows-1)*biliMetaRowGap +
		descHeight +
		biliStatsMarginTop + biliStatsHeight +
		biliFooterMarginTop + biliFooterHeight + biliBottomPadding
	return int(math.Ceil(height))
}

// biliMetaRowCount models the borderless inline meta flow. Each text item and
// its following dot are separate flex children, so wrapping happens between
// any pair and the height estimate follows Chromium.
func biliMetaRowCount(data cardData) int {
	widths := []float64{
		biliTextWidth("UP 主 "+data.Owner, biliMetaFontSize),
		biliMetaDotWidth,
		biliTextWidth(data.BVID, biliMetaFontSize),
		biliMetaDotWidth,
		biliTextWidth(data.PageLabel, biliMetaFontSize),
		biliMetaDotWidth,
		biliTextWidth(data.Duration, biliMetaFontSize),
		biliMetaDotWidth,
		biliTextWidth(biliPublishedLabel(data.Published), biliMetaFontSize),
	}
	if data.Online {
		widths = append(widths, biliMetaDotWidth,
			biliTextWidth("当前 "+data.OnlineTotal+" 人在看", biliMetaFontSize))
		if data.OnlineCount != "" {
			widths = append(widths, biliMetaDotWidth,
				biliTextWidth("（网页端 "+data.OnlineCount+" 人）", biliMetaFontSize))
		}
	}
	return mediaMetaRowCount(widths, biliContentWidth, biliMetaColumnGap)
}

func biliPublishedLabel(published string) string {
	if published == "日期未公开" {
		return published
	}
	return published + " 发布"
}

// biliTextWidth approximates the rendered advance width of one text run. CJK
// glyphs occupy a full em, ASCII letters and digits about 0.55 em, and spaces
// about 0.24 em. The values were calibrated against real Chromium captures:
// seven CJK owner characters still fit one meta row, eight wrap.
func biliTextWidth(value string, fontSize float64) float64 {
	width := 0.0
	for _, character := range value {
		switch {
		case character == ' ' || character == '\t' || character == '\n':
			width += fontSize * 0.24
		case character < 128:
			width += fontSize * 0.55
		default:
			width += fontSize
		}
	}
	return width
}

// biliWrappedLines counts the wrapped lines of one block with a greedy word
// wrap: ASCII words stay together, CJK characters can break anywhere. The
// result is clamped to maxLines because the template line-clamps the title and
// description; anything longer simply uses the maximum height.
func biliWrappedLines(value string, fontSize, maxWidth float64, maxLines int) int {
	if value == "" || fontSize <= 0 || maxWidth <= 0 || maxLines <= 0 {
		return 1
	}
	lines, used := 1, 0.0
	for index := 0; index < len(value); {
		character, size := utf8.DecodeRuneInString(value[index:])
		if character == '\n' {
			lines++
			used = 0
			index += size
			if lines >= maxLines {
				return maxLines
			}
			continue
		}
		if character == ' ' || character == '\t' {
			if used > 0 {
				used += fontSize * 0.24
			}
			index += size
			continue
		}
		tokenWidth := 0.0
		if character < 128 {
			for index < len(value) {
				next, nextSize := utf8.DecodeRuneInString(value[index:])
				if next >= 128 || next == ' ' || next == '\t' || next == '\n' {
					break
				}
				tokenWidth += fontSize * 0.55
				index += nextSize
			}
		} else {
			tokenWidth = fontSize
			index += size
		}
		if used > 0 && used+tokenWidth > maxWidth {
			lines++
			used = 0
			if lines >= maxLines {
				return maxLines
			}
		}
		used += tokenWidth
	}
	return lines
}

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

	xhhTemplate      *sdk.HTMLTemplate
	neteaseTemplate  *sdk.HTMLTemplate
	douyinTemplate   *sdk.HTMLTemplate
	xhsTemplate      *sdk.HTMLTemplate
	miyousheTemplate *sdk.HTMLTemplate

	cacheOnce sync.Once
	cardCache *pluginkit.Loader

	biliCacheOnce sync.Once
	biliCardCache *pluginkit.Loader

	startMu      sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	started      bool
	workers      sync.WaitGroup
	jobs         chan videoJob
	galleryJobs  chan galleryJob
	douyinJobs   chan douyinJob
	xhsJobs      chan xhsJob
	miyousheJobs chan miyousheJob

	cooldownMu sync.Mutex
	cooldowns  map[string]time.Time

	setupErr error
}

type cardData struct {
	Title       string
	Owner       string
	Desc        string
	BVID        string
	PageLabel   string
	URL         string
	Published   string
	Cover       template.URL
	CoverHeight int
	IsPortrait  bool
	HasCover    bool
	HasDesc     bool
	ContentTop  int
	Views       string
	Likes       string
	Coins       string
	Favorites   string
	Shares      string
	Replies     string
	Duration    string

	Online      bool
	OnlineTotal string
	OnlineCount string

	ThemeClass  string
	DesignCSS   template.CSS
	ScrimCSS    template.CSS
	BrandCSS    template.CSS
	Corners     template.HTML
	BrandFooter template.HTML
}

type xhhCardData struct {
	Title         string
	Author        string
	Topic         string
	Published     string
	Summary       string
	SummaryTokens []xhhSummaryToken
	URL           string
	LinkID        string
	Cover         template.URL
	Likes         string
	Comments      string
	Favorites     string

	ThemeClass  string
	DesignCSS   template.CSS
	BrandFooter template.HTML
}

type xhhSummaryToken struct {
	Text  string
	Emoji *xhhEmojiToken
}

type xhhEmojiToken struct {
	URL template.URL
	Alt string
}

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

// cachedCard keeps the already-compressed bytes, not the HTML or the render
// request, so concurrent groups share one screenshot and one JPEG conversion.
type cachedCard struct {
	Format string `json:"format"`
	Data   []byte `json:"data"`
}

type cardPayloadMeta struct {
	bytes  int
	format string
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
		jobs:         make(chan videoJob, options.QueueSize),
		galleryJobs:  make(chan galleryJob, options.QueueSize),
		douyinJobs:   make(chan douyinJob, options.QueueSize),
		xhsJobs:      make(chan xhsJob, options.QueueSize),
		miyousheJobs: make(chan miyousheJob, options.QueueSize),
		cooldowns:    make(map[string]time.Time),
	}
	parsed, err := sdk.ParseHTMLTemplate("rconsole.card", string(cardHTML))
	if err != nil {
		instance.setupErr = err
	} else {
		instance.template = parsed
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
	if p.template == nil || p.bili == nil || p.xhh == nil || p.xhhTemplate == nil ||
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

func (p *plugin) Start(ctx context.Context) error {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	if p.started {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.ctx, p.cancel = context.WithCancel(ctx)
	p.started = true
	for index := 0; index < p.options.Workers; index++ {
		p.workers.Add(1)
		go p.worker()
	}
	return nil
}

func (p *plugin) Stop(ctx context.Context) error {
	p.startMu.Lock()
	if !p.started {
		p.startMu.Unlock()
		return nil
	}
	p.started = false
	cancel := p.cancel
	p.cancel = nil
	p.startMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan struct{})
	go func() {
		p.workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		p.drainJobs()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// drainJobs discards work that was queued but not started before shutdown. A
// plugin generation must not replay stale senders into a later Start.
func (p *plugin) drainJobs() {
	for {
		select {
		case <-p.jobs:
		case <-p.galleryJobs:
		case job := <-p.douyinJobs:
			if job.prefetch != nil {
				job.prefetch.abort()
			}
		case job := <-p.xhsJobs:
			if job.prefetch != nil {
				job.prefetch.abort()
			}
		case job := <-p.miyousheJobs:
			if job.prefetch != nil {
				job.prefetch.abort()
			}
		default:
			return
		}
	}
}

func (p *plugin) worker() {
	defer p.workers.Done()
	for {
		p.startMu.Lock()
		ctx := p.ctx
		p.startMu.Unlock()
		if ctx == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case job := <-p.jobs:
			p.deliverVideo(ctx, job)
		case job := <-p.galleryJobs:
			p.deliverGallery(ctx, job)
		case job := <-p.douyinJobs:
			p.deliverDouyin(ctx, job)
		case job := <-p.xhsJobs:
			p.deliverXhs(ctx, job)
		case job := <-p.miyousheJobs:
			p.deliverMiyoushe(ctx, job)
		}
	}
}

func (p *plugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	config := readSettings(c.Config)
	if !config.Enabled {
		return sdk.Next, nil
	}
	_, err := c.Reply(ctx, sdk.Text(helpText))
	return sdk.Stop, err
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
			onlineCtx, onlineCancel := context.WithTimeout(ctx, onlineTimeout)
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
		res := <-onlineCh
		timing.onlineMS = res.elapsedMS
		if res.err == nil {
			viewers := res.viewers
			meta.Online = &viewers
		}
	}
	if coverCh != nil {
		res := <-coverCh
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

func (p *plugin) enqueueGallery(job galleryJob) bool {
	p.startMu.Lock()
	ctx := p.ctx
	p.startMu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	select {
	case p.galleryJobs <- job:
		return true
	case <-ctx.Done():
		return false
	default:
		return false
	}
}

func (p *plugin) enqueueDouyin(job douyinJob) bool {
	p.startMu.Lock()
	ctx := p.ctx
	p.startMu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	select {
	case p.douyinJobs <- job:
		return true
	case <-ctx.Done():
		return false
	default:
		return false
	}
}

func (p *plugin) enqueue(job videoJob) bool {
	p.startMu.Lock()
	ctx := p.ctx
	p.startMu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	select {
	case p.jobs <- job:
		return true
	case <-ctx.Done():
		return false
	default:
		return false
	}
}

// biliCardRenderer builds one card renderer for the exact content height of
// the current video. The template itself carries no fixed outer height, so a
// wrapped meta row grows the viewport instead of pushing the footer outside the
// screenshot. The cover is an inline data URI, so DOMContentLoaded is enough:
// the image is decoded from memory and no network asset remains.
func (p *plugin) biliCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if height <= 0 {
		height = biliCardHeight(cardData{})
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.template, pluginkit.CardOptions{
		Width: biliCardWidth, Height: height,
		Timeout: 12 * time.Second, WaitUntil: "dom_content_loaded",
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
		Width: pluginkit.DefaultCardWidth, Height: height,
		Timeout: 12 * time.Second, WaitUntil: "dom_content_loaded",
	})
}

func (p *plugin) bindCardCache(store sdk.KVStore) {
	p.cacheOnce.Do(func() {
		p.cardCache = pluginkit.NewLoader(store, cardCacheTTL)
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
			if data.HasCover {
				if width, height, ok := dataURICoverSize(string(data.Cover)); ok {
					data.CoverHeight, data.IsPortrait = biliCoverLayout(width, height)
				}
			}
			data.ContentTop = biliContentTop(data)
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
	return fmt.Sprintf("rconsole:card:v15:%d:%s:%d:%x", account, videoKey, meta.Page, titleHash[:4])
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
	cacheKey := fmt.Sprintf("rconsole:xhh:card:v5:%d:%s", account, meta.LinkID)
	coverFailed := false
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		hasCover := data.Cover != ""
		if hasCover {
			coverCtx, coverCancel := context.WithTimeout(loadCtx, coverTimeout)
			uri, coverErr := p.xhhCoverDataURI(coverCtx, string(data.Cover))
			coverCancel()
			if coverErr != nil {
				coverFailed = true
				hasCover = false
				data.Cover = ""
				p.logger.Warn("rconsole Heybox cover failed", "account", account, "link", meta.LinkID, "error", coverErr)
			} else {
				data.Cover = template.URL(uri)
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

func buildCardData(meta videoMeta) cardData {
	pageLabel := "P1"
	if meta.Page > 1 {
		pageLabel = "P" + strconv.Itoa(meta.Page)
	}
	desc := strings.TrimSpace(meta.Desc)
	hasDesc := desc != ""
	if hasDesc && utf8.RuneCountInString(desc) > 120 {
		desc = string([]rune(desc)[:120]) + "…"
	}
	published := "日期未公开"
	if meta.PubDate > 0 {
		published = time.Unix(meta.PubDate, 0).Format("2006.01.02")
	}
	onlineTotal, onlineCount := "", ""
	if meta.Online != nil {
		onlineTotal = formatCount(meta.Online.Total)
		onlineCount = formatCount(meta.Online.Count)
	}
	hasCover := strings.TrimSpace(meta.Cover) != ""
	data := cardData{
		Title: meta.Title, Owner: meta.Owner, Desc: desc,
		BVID: meta.BVID, PageLabel: pageLabel, URL: meta.URL, Published: published,
		Cover: template.URL(meta.Cover), CoverHeight: biliCoverDefaultHeight,
		HasCover: hasCover, HasDesc: hasDesc,
		Views: formatCount(meta.Stats.View), Likes: formatCount(meta.Stats.Like),
		Coins: formatCount(meta.Stats.Coin), Favorites: formatCount(meta.Stats.Favorite),
		Shares:   formatCount(meta.Stats.Share),
		Replies:  formatCount(meta.Stats.Reply),
		Duration: formatDuration(meta.Duration),
		Online:   meta.Online != nil, OnlineTotal: onlineTotal, OnlineCount: onlineCount,
		ThemeClass:  pluginkit.CardThemeClass(pluginkit.ThemeMediaLight),
		DesignCSS:   template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeMediaLight)),
		ScrimCSS:    template.CSS(pluginkit.CoverScrimCSS()),
		BrandCSS:    template.CSS(pluginkit.BrandWatermarkCSS),
		Corners:     template.HTML(pluginkit.JournalCornersHTML()),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
	data.ContentTop = biliContentTop(data)
	return data
}

func buildXhhCardData(meta xhhMeta) xhhCardData {
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "小黑盒帖子"
	}
	summary := strings.TrimSpace(meta.Summary)
	if summary == "" {
		summary = "（暂无正文摘要）"
	}
	published := ""
	if meta.PublishTime != "" && meta.PublishTime != "日期未公开" {
		published = meta.PublishTime + " 发布"
	}
	return xhhCardData{
		Title: title, Author: meta.Author, Topic: meta.Topic, Published: published,
		Summary: summary, SummaryTokens: xhhSummaryTokens(summary, nil),
		URL: meta.URL, LinkID: meta.LinkID,
		Cover: template.URL(meta.Cover),
		Likes: formatCount(meta.Stats.Likes), Comments: formatCount(meta.Stats.Comments),
		Favorites:   formatCount(meta.Stats.Favorites),
		ThemeClass:  pluginkit.CardThemeClass(pluginkit.ThemeMediaLight),
		DesignCSS:   template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeMediaLight)),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
}

func xhhSummaryTokens(summary string, emojiURIs map[string]string) []xhhSummaryToken {
	lexical := xhhTokenizeEmojiText(summary)
	tokens := make([]xhhSummaryToken, 0, len(lexical))
	for _, token := range lexical {
		if token.Emoji {
			if uri := emojiURIs[token.Label]; uri != "" {
				tokens = append(tokens, xhhSummaryToken{Emoji: &xhhEmojiToken{
					URL: template.URL(uri), Alt: token.Label,
				}})
				continue
			}
			tokens = append(tokens, xhhSummaryToken{Text: token.Label})
			continue
		}
		tokens = append(tokens, xhhSummaryToken{Text: token.Text})
	}
	return tokens
}

func xhhCardHeight(data xhhCardData, cover bool) int {
	titleLines := xhhEstimatedLines(data.Title, 24, 3)
	summaryLines := xhhEstimatedSummaryLines(data.SummaryTokens, xhhSummaryUnitsPerLine, 4)
	height := xhhCardBase + titleLines*xhhTitleLineHeight + summaryLines*xhhSummaryLineHeight
	if cover {
		height += xhhCoverExtra
	}
	return height
}

func xhhEstimatedSummaryLines(tokens []xhhSummaryToken, unitsPerLine, maxLines int) int {
	if len(tokens) == 0 || unitsPerLine <= 0 || maxLines <= 0 {
		return 1
	}
	width := 0
	lines := 1
	for _, token := range tokens {
		if token.Emoji != nil {
			if width > 0 && width+100 > unitsPerLine*100 {
				lines++
				width = 0
				if lines >= maxLines {
					return maxLines
				}
			}
			width += 100
			continue
		}
		for _, character := range token.Text {
			unit := 100
			if character < 128 {
				unit = 55
			}
			if character == ' ' || character == '\n' || character == '\t' {
				unit = 25
			}
			if width > 0 && width+unit > unitsPerLine*100 {
				lines++
				width = 0
				if lines >= maxLines {
					return maxLines
				}
			}
			width += unit
		}
	}
	return lines
}

func xhhEstimatedLines(value string, unitsPerLine, maxLines int) int {
	if value == "" || unitsPerLine <= 0 || maxLines <= 0 {
		return 1
	}
	width := 0
	lines := 1
	for _, character := range value {
		unit := 100
		if character < 128 {
			unit = 55
		}
		if character == ' ' || character == '\n' || character == '\t' {
			unit = 25
		}
		if width > 0 && width+unit > unitsPerLine*100 {
			lines++
			width = 0
			if lines >= maxLines {
				return maxLines
			}
		}
		width += unit
	}
	return lines
}

func formatCount(value int64) string {
	if value < 0 {
		value = 0
	}
	switch {
	case value >= 100_000_000:
		return strconv.FormatFloat(float64(value)/100_000_000, 'f', 1, 64) + "亿"
	case value >= 10_000:
		return strconv.FormatFloat(float64(value)/10_000, 'f', 1, 64) + "万"
	default:
		return strconv.FormatInt(value, 10)
	}
}

func formatDuration(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	remaining := seconds % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, remaining)
	}
	return fmt.Sprintf("%02d:%02d", minutes, remaining)
}

func videoFallback(meta videoMeta) string {
	return fmt.Sprintf("【B站视频】%s\nUP主：%s\n播放 %s · 点赞 %s · 投币 %s · 收藏 %s · 分享 %s · 评论 %s\n链接：%s",
		meta.Title, meta.Owner, formatCount(meta.Stats.View), formatCount(meta.Stats.Like),
		formatCount(meta.Stats.Coin), formatCount(meta.Stats.Favorite),
		formatCount(meta.Stats.Share), formatCount(meta.Stats.Reply), meta.URL)
}

func xhhFallback(meta xhhMeta) string {
	topic := ""
	if strings.TrimSpace(meta.Topic) != "" {
		topic = "\n专区：" + meta.Topic
	}
	return fmt.Sprintf("【小黑盒】%s\n作者：%s%s\n点赞 %s · 评论 %s · 收藏 %s\n%s\n链接：%s",
		meta.Title, meta.Author, topic, formatCount(meta.Stats.Likes),
		formatCount(meta.Stats.Comments), formatCount(meta.Stats.Favorites), meta.Summary, meta.URL)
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
