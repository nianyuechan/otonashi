package yenai

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	nsfwSetuPattern      = regexp.MustCompile(`^#椰奶setu(?:\s+(\d+))?(?:\s+(.+))?$`)
	nsfwPixivPattern     = regexp.MustCompile(`^#椰奶p站\s+(\d+)\s*$`)
	nsfwPixivRankPattern = regexp.MustCompile(`^#椰奶p站榜(?:\s+(日|周|月))?(?:\s+(\d+))?\s*$`)
	nsfwPixivTagPattern  = regexp.MustCompile(`^#椰奶p站tag\s+(.+?)(?:\s+(\d+))?\s*$`)
	nsfwPixivUIDPattern  = regexp.MustCompile(`^#椰奶p站uid\s+(\d+)(?:\s+(\d+))?\s*$`)
	nsfwPixivHotPattern  = regexp.MustCompile(`^#椰奶p站热门\s*$`)
	nsfwPixivRelPattern  = regexp.MustCompile(`^#椰奶p站相关\s+(\d+)\s*$`)
	nsfwBikaSearch       = regexp.MustCompile(`^#椰奶bika搜索\s+(.+)$`)
	nsfwBikaView         = regexp.MustCompile(nsfwBikaViewPattern)
)

// nsfwBikaViewPattern is shared by the rule table and the handler: Bika comic
// ids are alphanumeric ObjectIds, not only digits, so a \d+ pattern would make
// every searched comic unviewable. The single constant keeps both in step.
const nsfwBikaViewPattern = `^#椰奶bika看\s+([0-9a-zA-Z_-]+)(?:\s+(\d+))?\s*$`

type nsfwPlugin struct {
	// HTTPClient is a test-only seam. Production leaves it nil and every
	// request uses newPolicyHTTPClient, which rejects non-public peers.
	HTTPClient *http.Client
	now        func() time.Time
}

func newNSFWPlugin() *nsfwPlugin { return &nsfwPlugin{now: time.Now} }

func (p *nsfwPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:          NSFWID,
		Version:     Version,
		Priority:    Priority + 10,
		Description: "椰奶 NSFW 子组（默认关闭，显式命令 + 双重门禁）",
		Events:      []string{"message"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages,
		},
	}
}

func (p *nsfwPlugin) Register(router sdk.Router) error {
	rules := []struct {
		id      string
		pattern string
		desc    string
		handler sdk.HandlerFunc
	}{
		{"yenai.nsfw.help", `^#椰奶帮助\s+nsfw\s*$`, "NSFW 子组帮助（默认关闭）", p.handleNSFWHelp},
		{"yenai.nsfw.setu", `^#椰奶setu(?:\s+(\d+))?(?:\s+(.+))?$`, "瑟图（默认关闭）", p.handleSetu},
		{"yenai.nsfw.pixiv", `^#椰奶p站\s+(\d+)\s*$`, "P站单图（默认关闭）", p.handlePixiv},
		{"yenai.nsfw.pixiv.rank", `^#椰奶p站榜(?:\s+(日|周|月))?(?:\s+(\d+))?\s*$`, "P站榜单（默认关闭）", p.handlePixivRank},
		{"yenai.nsfw.pixiv.tag", `^#椰奶p站tag\s+(.+?)(?:\s+(\d+))?\s*$`, "P站 Tag（默认关闭）", p.handlePixivTag},
		{"yenai.nsfw.pixiv.uid", `^#椰奶p站uid\s+(\d+)(?:\s+(\d+))?\s*$`, "P站 UID（默认关闭）", p.handlePixivUID},
		{"yenai.nsfw.pixiv.hot", `^#椰奶p站热门\s*$`, "P站热门 Tag（默认关闭）", p.handlePixivHot},
		{"yenai.nsfw.pixiv.related", `^#椰奶p站相关\s+(\d+)\s*$`, "P站相关作品（默认关闭）", p.handlePixivRelated},
		{"yenai.nsfw.bika.search", `^#椰奶bika搜索\s+(.+)$`, "哔咔搜索（默认关闭）", p.handleBikaSearch},
		{"yenai.nsfw.bika.view", nsfwBikaViewPattern, "哔咔看本（默认关闭）", p.handleBikaView},
	}
	for _, rule := range rules {
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.desc}, p.guard(rule.handler)); err != nil {
			return err
		}
	}
	return nil
}

func (p *nsfwPlugin) Start(context.Context) error { return nil }
func (p *nsfwPlugin) Stop(context.Context) error  { return nil }

func (p *nsfwPlugin) ConfigSchema() sdk.ConfigSchema { return nsfwSchema() }

func (p *nsfwPlugin) guard(next sdk.HandlerFunc) sdk.HandlerFunc {
	return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || c.Event == nil || accountID(c) <= 0 {
			return sdk.Next, nil
		}
		text := messageText(c.Event)
		if !commandAllowed(c, text) {
			return sdk.Next, nil
		}
		cfg := loadNSFWConfig(c.Config)
		if !cfg.Enabled {
			// Default-off is a hard gate: no reply, no request, no fallthrough
			// to another NSFW provider. sdk.Stop keeps the literal family dark.
			return sdk.Stop, nil
		}
		if !isMaster(c) && !cfg.allowed(c.Event.UserID, c.Event.GroupID) {
			return replyText(ctx, c, "NSFW 子组未对该用户或群开放。")
		}
		return next(ctx, c)
	}
}

func (p *nsfwPlugin) client(cfg nsfwConfig) *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return newPolicyHTTPClient(time.Duration(cfg.TimeoutSeconds) * time.Second).client
}

func (p *nsfwPlugin) handleNSFWHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return replyText(ctx, c, `椰奶 NSFW 子组（默认关闭）
P站：#椰奶p站 <pid> / #椰奶p站榜 [日|周|月] [页] / #椰奶p站tag <tag> [页] / #椰奶p站uid <uid> [页] / #椰奶p站热门 / #椰奶p站相关 <pid>
哔咔：#椰奶bika搜索 <关键词> / #椰奶bika看 <id> [页]
瑟图：#椰奶setu [张数] [tag]
门禁：enabled=true 且在 allow_users/allow_groups 内，或主人/所有者。凭据只写不读。`)
}

func (p *nsfwPlugin) handleSetu(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwSetuPattern.FindStringSubmatch(messageText(c.Event))
	count := cfg.MaxImages
	tag := ""
	if len(match) >= 2 && match[1] != "" {
		if parsed, err := strconv.Atoi(match[1]); err == nil && parsed > 0 {
			count = parsed
		}
	}
	if len(match) >= 3 {
		tag = strings.TrimSpace(match[2])
	}
	if count > cfg.MaxImages {
		count = cfg.MaxImages
	}
	items, err := p.setu(ctx, c, cfg, count, tag)
	if err != nil {
		return replyText(ctx, c, "瑟图获取失败："+err.Error())
	}
	return p.replyImages(ctx, c, "瑟图", items)
}

func (p *nsfwPlugin) handlePixiv(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwPixivPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 2 {
		return replyText(ctx, c, "Pid 缺失。")
	}
	pid, ok := parsePositiveInt(match[1])
	if !ok {
		return replyText(ctx, c, "Pid 必须是正整数。")
	}
	item, err := p.pixivIllust(ctx, cfg, pid)
	if err != nil {
		return replyText(ctx, c, "P站获取失败："+err.Error())
	}
	return p.replyImages(ctx, c, pixivCaption(item), []imageItem{{URL: pixivImageURL(item), Referer: "https://www.pixiv.net/"}})
}

func (p *nsfwPlugin) handlePixivRank(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwPixivRankPattern.FindStringSubmatch(messageText(c.Event))
	mode := "周"
	page := 1
	if len(match) >= 2 && match[1] != "" {
		mode = match[1]
	}
	if len(match) >= 3 && match[2] != "" {
		if parsed, err := strconv.Atoi(match[2]); err == nil && parsed > 0 {
			page = parsed
		}
	}
	items, err := p.pixivRank(ctx, cfg, mode, page)
	if err != nil {
		return replyText(ctx, c, "P站榜单获取失败："+err.Error())
	}
	return p.replyPixivList(ctx, c, "P站"+mode+"榜", items)
}

func (p *nsfwPlugin) handlePixivTag(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwPixivTagPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 2 {
		return replyText(ctx, c, "Tag 缺失。")
	}
	tag := strings.TrimSpace(match[1])
	if tag == "" {
		return replyText(ctx, c, "Tag 不能为空。")
	}
	page := 1
	if len(match) >= 3 && match[2] != "" {
		if parsed, err := strconv.Atoi(match[2]); err == nil && parsed > 0 {
			page = parsed
		}
	}
	items, err := p.pixivSearch(ctx, cfg, tag, page)
	if err != nil {
		return replyText(ctx, c, "P站搜索失败："+err.Error())
	}
	return p.replyPixivList(ctx, c, "P站 Tag："+tag, items)
}

func (p *nsfwPlugin) handlePixivUID(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwPixivUIDPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 2 {
		return replyText(ctx, c, "UID 缺失。")
	}
	uid, ok := parsePositiveInt(match[1])
	if !ok {
		return replyText(ctx, c, "UID 必须是正整数。")
	}
	page := int64(1)
	if len(match) >= 3 && match[2] != "" {
		if parsed, valid := parsePositiveInt(match[2]); valid {
			page = parsed
		}
	}
	items, err := p.pixivUser(ctx, cfg, uid, int(page))
	if err != nil {
		return replyText(ctx, c, "P站画师获取失败："+err.Error())
	}
	return p.replyPixivList(ctx, c, "P站 UID："+match[1], items)
}

func (p *nsfwPlugin) handlePixivHot(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	tags, err := p.pixivTags(ctx, cfg)
	if err != nil {
		return replyText(ctx, c, "P站热门 Tag 获取失败："+err.Error())
	}
	return replyText(ctx, c, tags)
}

func (p *nsfwPlugin) handlePixivRelated(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwPixivRelPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 2 {
		return replyText(ctx, c, "Pid 缺失。")
	}
	pid, ok := parsePositiveInt(match[1])
	if !ok {
		return replyText(ctx, c, "Pid 必须是正整数。")
	}
	items, err := p.pixivRelated(ctx, cfg, pid)
	if err != nil {
		return replyText(ctx, c, "P站相关作品获取失败："+err.Error())
	}
	return p.replyPixivList(ctx, c, "P站相关作品", items)
}

func (p *nsfwPlugin) handleBikaSearch(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwBikaSearch.FindStringSubmatch(messageText(c.Event))
	if len(match) < 2 {
		return replyText(ctx, c, "关键词缺失。")
	}
	keyword := strings.TrimSpace(match[1])
	if keyword == "" {
		return replyText(ctx, c, "关键词不能为空。")
	}
	text, err := p.bikaSearch(ctx, cfg, keyword)
	if err != nil {
		return replyText(ctx, c, "哔咔搜索失败："+err.Error())
	}
	return replyText(ctx, c, text)
}

func (p *nsfwPlugin) handleBikaView(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	match := nsfwBikaView.FindStringSubmatch(messageText(c.Event))
	if len(match) < 2 {
		return replyText(ctx, c, "漫画 ID 缺失。")
	}
	comicID := strings.TrimSpace(match[1])
	if comicID == "" || comicID == "0" {
		return replyText(ctx, c, "漫画 ID 必须是正整数。")
	}
	page := int64(1)
	if len(match) >= 3 && match[2] != "" {
		if parsed, valid := parsePositiveInt(match[2]); valid {
			page = parsed
		}
	}
	caption, items, err := p.bikaView(ctx, cfg, comicID, int(page))
	if err != nil {
		return replyText(ctx, c, "哔咔看本失败："+err.Error())
	}
	return p.replyImages(ctx, c, caption, items)
}
