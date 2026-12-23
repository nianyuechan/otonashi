package pixiv

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const helpText = `【Pixiv 插画/漫画解析】
#pixiv帮助 / #p站帮助：查看本说明
#pid <作品ID> / #pixiv <作品ID>：解析指定作品
发送 pixiv.net/artworks/<作品ID> 链接会自动解析（可在配置中关闭）
#pnid <小说ID> / #pixiv小说 <小说ID>：解析 Pixiv 小说并发送正文节选
#pns <系列ID> / #pixiv小说系列 <系列ID>：查看小说系列信息与前 10 篇目录
pixiv.net/novel/show.php?id=<ID> 与 pixiv.net/novel/series/<ID>：自动解析小说与系列链接
#pixiv日榜 / #p站周榜 / #p站月榜：查看插画排行榜前 10 名
多页作品最多发送 max_images 张图片；小说正文最多发送 max_novel_segments 段；R-18 / R-18G 作品默认拦截。
Cookie 与代理请在插件配置中设置，Cookie 不会写入日志或回显。`

// The registered patterns stay narrow (no wildcard catch-all) so the plugin
// never shadows another plugin's rules.
var (
	helpPattern        = `(?i)^[#/]?(?:pixiv|p站)(?:帮助|help)\s*$`
	illustPattern      = `(?i)^[#/]?(?:pid|pixiv)\s+(\d{1,12})\s*$`
	linkPattern        = `(?i)pixiv\.net/(?:[a-z]{2}/)?artworks/(\d{1,12})`
	novelPattern       = `(?i)^[#/]?(?:pnid|pixiv小说)\s+(\d{1,12})\s*$`
	novelSeriesPattern = `(?i)^[#/]?(?:pns|pixiv小说系列)\s+(\d{1,12})\s*$`
	novelLinkPattern   = `(?i)pixiv\.net/novel/(?:show\.php\?[^\s]*\bid=(\d{1,12})|series/(\d{1,12}))`
	rankingPattern     = `(?i)^[#/]?(?:pixiv|p站)(日榜|周榜|月榜)\s*$`

	helpRE        = regexp.MustCompile(helpPattern)
	illustRE      = regexp.MustCompile(illustPattern)
	linkRE        = regexp.MustCompile(linkPattern)
	novelRE       = regexp.MustCompile(novelPattern)
	novelSeriesRE = regexp.MustCompile(novelSeriesPattern)
	novelLinkRE   = regexp.MustCompile(novelLinkPattern)
	rankingRE     = regexp.MustCompile(rankingPattern)
)

// Options injects test seams (HTTP client, API base, renderer, clock) and the
// optional shared illustration backdrop for the help card. Production callers
// use New().
type Options struct {
	HTTPClient                *http.Client
	APIBase                   string
	Renderer                  sdk.Renderer
	Now                       func() time.Time
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
}

type plugin struct {
	client            *pixivClient
	renderer          sdk.Renderer
	nowFn             func() time.Time
	helpBackgroundFor func(context.Context, BackgroundImageRequest) BackgroundImage
}

// New builds the production plugin.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with optional test seams.
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &plugin{
		client:            newPixivClient(options),
		renderer:          options.Renderer,
		nowFn:             now,
		helpBackgroundFor: options.BackgroundImageWithOrigin,
	}
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "Pixiv 插画/漫画/小说解析与晶透卡片：#pixiv帮助、#pid、#pnid、#pns、作品与小说链接自动解析、插画排行榜",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (*plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	if p == nil || p.client == nil {
		return nil
	}
	p.client.close()
	return nil
}

func (p *plugin) Register(router sdk.Router) error {
	if router == nil {
		return errors.New("pixiv: router is required")
	}
	if cardTemplateErr != nil {
		return cardTemplateErr
	}
	if pixivHelpTemplateErr != nil {
		return pixivHelpTemplateErr
	}
	if novelCardTemplateErr != nil {
		return novelCardTemplateErr
	}
	if rankingCardTemplateErr != nil {
		return rankingCardTemplateErr
	}
	rules := []sdk.Rule{
		{ID: "pixiv.help", Event: "message", Pattern: helpPattern, Description: "查看 Pixiv 解析帮助", Permission: sdk.PermissionAll},
		{ID: "pixiv.illust", Event: "message", Pattern: illustPattern, Description: "按作品 ID 解析 Pixiv 作品", Permission: sdk.PermissionAll},
		{ID: "pixiv.link", Event: "message", Pattern: linkPattern, Description: "自动解析 pixiv.net/artworks 链接", Permission: sdk.PermissionAll},
		{ID: "pixiv.novel", Event: "message", Pattern: novelPattern, Description: "按小说 ID 解析 Pixiv 小说", Permission: sdk.PermissionAll},
		{ID: "pixiv.novel_series", Event: "message", Pattern: novelSeriesPattern, Description: "按系列 ID 解析 Pixiv 小说系列", Permission: sdk.PermissionAll},
		{ID: "pixiv.novel_link", Event: "message", Pattern: novelLinkPattern, Description: "自动解析 pixiv.net/novel 链接", Permission: sdk.PermissionAll},
		{ID: "pixiv.ranking", Event: "message", Pattern: rankingPattern, Description: "查看 Pixiv 插画日榜/周榜/月榜", Permission: sdk.PermissionAll},
	}
	for _, rule := range rules {
		if err := router.Rule(rule, p.handle); err != nil {
			return err
		}
	}
	return nil
}

func (p *plugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if p == nil || p.client == nil || c == nil || c.Event == nil || c.Sender == nil || c.Event.PostType != "message" {
		return sdk.Next, nil
	}
	cfg := parseConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	if text == "" {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	if helpRE.MatchString(text) {
		return p.renderHelp(ctx, c)
	}
	if match := illustRE.FindStringSubmatch(text); match != nil {
		return p.resolveArtwork(ctx, c, cfg, match[1])
	}
	if match := linkRE.FindStringSubmatch(text); match != nil {
		if !cfg.AutoParseLinks {
			return sdk.Next, nil
		}
		return p.resolveArtwork(ctx, c, cfg, match[1])
	}
	if match := novelRE.FindStringSubmatch(text); match != nil {
		return p.resolveNovel(ctx, c, cfg, match[1])
	}
	if match := novelSeriesRE.FindStringSubmatch(text); match != nil {
		return p.resolveNovelSeries(ctx, c, cfg, match[1])
	}
	if match := novelLinkRE.FindStringSubmatch(text); match != nil {
		if !cfg.AutoParseLinks {
			return sdk.Next, nil
		}
		if novelID := strings.TrimSpace(match[1]); novelID != "" {
			return p.resolveNovel(ctx, c, cfg, novelID)
		}
		if seriesID := strings.TrimSpace(match[2]); seriesID != "" {
			return p.resolveNovelSeries(ctx, c, cfg, seriesID)
		}
		return sdk.Next, nil
	}
	if match := rankingRE.FindStringSubmatch(text); match != nil {
		return p.resolveRanking(ctx, c, cfg, match[1])
	}
	return sdk.Next, nil
}

func (p *plugin) resolveArtwork(ctx context.Context, c *sdk.Context, cfg Config, pid string) (sdk.Result, error) {
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	detailCtx, cancel := context.WithTimeout(ctx, timeout)
	detail, err := p.client.fetchIllust(detailCtx, cfg, pid)
	cancel()
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyError(err))
	}
	// The restriction check runs before any image (cover or page) download.
	if detail.restricted() && !cfg.AllowR18 {
		return pluginkit.ReplyText(ctx, c, r18BlockedText)
	}
	canonicalPID := detail.pid(pid)

	coverURI := ""
	if coverURL := coverURLOf(detail); coverURL != "" {
		coverCtx, coverCancel := context.WithTimeout(ctx, timeout)
		data, fetchErr := p.client.fetchImage(coverCtx, cfg, coverURL, coverMaxBytes)
		coverCancel()
		if fetchErr == nil {
			if uri, convErr := pluginkit.ImageDataURI(data, coverCardMaxWidth); convErr == nil {
				coverURI = uri
			}
		}
	}

	if _, err := p.sendCard(ctx, c, detail, canonicalPID, coverURI); err != nil {
		return sdk.Stop, err
	}
	if cfg.SendImages {
		if err := p.sendArtworkImages(ctx, c, cfg, detail, canonicalPID); err != nil {
			return sdk.Stop, err
		}
	}
	return sdk.Stop, nil
}

// coverURLOf picks the card cover source: regular, then small, thumb, mini.
func coverURLOf(detail illustBody) string {
	for _, candidate := range []string{detail.URLs.Regular, detail.URLs.Small, detail.URLs.Thumb, detail.URLs.Mini} {
		if strings.TrimSpace(candidate) != "" {
			return candidate
		}
	}
	return ""
}

// sendArtworkImages sends up to max_images artwork pages after the card. A
// single-page artwork sends its one original; a multi-page artwork fetches the
// /pages list and sends pages in order, then reports how many pages remain.
func (p *plugin) sendArtworkImages(ctx context.Context, c *sdk.Context, cfg Config, detail illustBody, pid string) error {
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	pageURLs := make([]string, 0, cfg.MaxImages)
	if detail.PageCount <= 1 {
		if original := strings.TrimSpace(detail.URLs.Original); original != "" {
			pageURLs = append(pageURLs, original)
		}
	} else {
		pagesCtx, cancel := context.WithTimeout(ctx, timeout)
		pages, err := p.client.fetchPages(pagesCtx, cfg, pid)
		cancel()
		if err == nil {
			for _, page := range pages {
				url := strings.TrimSpace(page.URLs.Original)
				if url == "" {
					url = strings.TrimSpace(page.URLs.Regular)
				}
				if url != "" {
					pageURLs = append(pageURLs, url)
				}
			}
		}
		if len(pageURLs) == 0 {
			if original := strings.TrimSpace(detail.URLs.Original); original != "" {
				pageURLs = append(pageURLs, original)
			}
		}
	}
	if len(pageURLs) == 0 {
		hint := "Pixiv 未返回该作品的图片链接（敏感或登录可见作品需要在控制面配置 Pixiv Cookie 后才可获取原图）。"
		if strings.TrimSpace(cfg.Cookie) != "" {
			hint = "Pixiv 未返回该作品的图片链接（Cookie 可能已失效或该作品受访问限制）。"
		}
		_, err := c.Reply(ctx, sdk.Text(hint))
		return err
	}
	total := detail.PageCount
	if total < len(pageURLs) {
		total = len(pageURLs)
	}
	limit := cfg.MaxImages
	if limit > len(pageURLs) {
		limit = len(pageURLs)
	}
	sent := 0
	for index := 0; index < limit; index++ {
		imageCtx, cancel := context.WithTimeout(ctx, timeout)
		data, err := p.client.fetchImage(imageCtx, cfg, pageURLs[index], imageMaxBytes)
		cancel()
		if err != nil {
			break
		}
		segment, ok := imageSegment(data)
		if !ok {
			break
		}
		if _, err := c.Reply(ctx, segment); err != nil {
			return err
		}
		sent++
	}
	remaining := total - sent
	if remaining <= 0 {
		return nil
	}
	hint := fmt.Sprintf("已发送 %d / %d 页，还有 %d 页未发送（可在配置中调整 max_images）。", sent, total, remaining)
	if sent == 0 {
		hint = "作品图片获取失败，请稍后重试。"
	}
	_, err := c.Reply(ctx, sdk.Text(hint))
	return err
}

func imageSegment(data []byte) (sdk.Segment, bool) {
	switch http.DetectContentType(data) {
	case "image/png":
		return sdk.ImagePNG(data), true
	case "image/jpeg":
		return sdk.ImageJPEG(data), true
	}
	return sdk.Segment{}, false
}
