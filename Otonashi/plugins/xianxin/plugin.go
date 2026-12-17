// Package xianxin implements the Miyoushe (米游社) community commands migrated
// from xianxin-plugin: cos/同人 image posts, hot topics, text post details,
// wiki/guide detail queries with optional crystal-glass cards and the official
// interactive map lookup.
package xianxin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// PluginID is the stable plugin identifier used by settings and help.
const PluginID = "xianxin"

const (
	pluginVersion  = "0.1.0"
	pluginPriority = 4600

	defaultAPIBase          = "https://bbs-api.miyoushe.com"
	defaultTakumiBase       = "https://api-takumi.mihoyo.com"
	defaultPostAPIBase      = "https://bbs-api.mihoyo.com"
	defaultStaticAPIBase    = "https://api-static.mihoyo.com"
	defaultBBSStaticAPIBase = "https://bbs-api-static.mihoyo.com"
	defaultMapAPIBase       = "https://waf-api-takumi.mihoyo.com"
	maxSearchAttempts       = 5
	cooldownMapSoftLimit    = 1024
)

// Options injects test seams. Zero values use the production Miyoushe bases,
// the pluginkit public-IP HTTP pool, the OS clock and math/rand/v2.
type Options struct {
	APIBase          string
	TakumiAPIBase    string
	PostAPIBase      string
	StaticAPIBase    string
	BBSStaticAPIBase string
	MapAPIBase       string
	HTTPClient       *http.Client
	// ImageFetcher overrides the allowlisted image download path. Production
	// leaves it nil so DownloadMiyousheImage enforces host and size limits.
	ImageFetcher func(context.Context, string) ([]byte, error)
	Now          func() time.Time
	Rand         func(n int) int
	Sleep        func(context.Context, time.Duration) error
	Logger       *slog.Logger
}

type plugin struct {
	options       Options
	logger        *slog.Logger
	http          *http.Client
	apiBase       *url.URL
	takumiBase    *url.URL
	postBase      *url.URL
	staticBase    *url.URL
	bbsStaticBase *url.URL
	mapBase       *url.URL
	testMode      bool
	now           func() time.Time
	sleep         func(context.Context, time.Duration) error
	emoticons     *emoticonCache
	mapTree       *mapTreeCache

	randMu sync.Mutex
	rand   func(n int) int

	cooldownMu sync.Mutex
	cooldowns  map[string]time.Time

	setupErr error
}

// New constructs the plugin. Invalid production bases are carried to Register
// so application startup fails before traffic is accepted.
func New(options Options) sdk.Plugin {
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Sleep == nil {
		options.Sleep = sleepWithContext
	}
	apiBaseRaw := strings.TrimSpace(options.APIBase)
	if apiBaseRaw == "" {
		apiBaseRaw = defaultAPIBase
	}
	takumiRaw := strings.TrimSpace(options.TakumiAPIBase)
	if takumiRaw == "" {
		takumiRaw = defaultTakumiBase
	}
	instance := &plugin{
		options:   options,
		logger:    options.Logger,
		now:       options.Now,
		sleep:     options.Sleep,
		rand:      options.Rand,
		cooldowns: make(map[string]time.Time),
		emoticons: newEmoticonCache(),
		mapTree:   newMapTreeCache(),
	}
	if instance.rand == nil {
		instance.rand = rand.IntN
	}
	client := options.HTTPClient
	if client != nil {
		instance.testMode = true
		clone := *client
		if clone.Jar == nil {
			clone.Jar, _ = cookiejar.New(nil)
		}
		previous := clone.CheckRedirect
		clone.CheckRedirect = func(request *http.Request, via []*http.Request) error {
			if previous != nil {
				if err := previous(request, via); err != nil {
					return err
				}
			}
			return pluginkit.MiyousheCheckRedirect(request, via)
		}
		client = &clone
	} else {
		client = pluginkit.NewMiyousheHTTPClient()
	}
	instance.http = client
	apiBase, err := parseMiyousheBase(apiBaseRaw, instance.testMode)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	takumiBase, err := parseMiyousheBase(takumiRaw, instance.testMode)
	if err != nil && instance.setupErr == nil {
		instance.setupErr = err
	}
	instance.apiBase = apiBase
	instance.takumiBase = takumiBase
	explicitAPIBase := strings.TrimSpace(options.APIBase) != ""
	resolveBase := func(explicit, fallback string) string {
		if raw := strings.TrimSpace(explicit); raw != "" {
			return raw
		}
		if instance.testMode && explicitAPIBase {
			return apiBaseRaw
		}
		return fallback
	}
	parseInto := func(field **url.URL, raw string) {
		parsed, parseErr := parseMiyousheBase(raw, instance.testMode)
		if parseErr != nil && instance.setupErr == nil {
			instance.setupErr = parseErr
		}
		*field = parsed
	}
	parseInto(&instance.postBase, resolveBase(options.PostAPIBase, defaultPostAPIBase))
	parseInto(&instance.staticBase, resolveBase(options.StaticAPIBase, defaultStaticAPIBase))
	parseInto(&instance.bbsStaticBase, resolveBase(options.BBSStaticAPIBase, defaultBBSStaticAPIBase))
	parseInto(&instance.mapBase, resolveBase(options.MapAPIBase, defaultMapAPIBase))
	return instance
}

func parseMiyousheBase(raw string, testMode bool) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("xianxin: invalid Miyoushe API base")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("xianxin: Miyoushe API base must be http or https")
	}
	if testMode {
		return parsed, nil
	}
	if parsed.Port() != "" {
		return nil, errors.New("xianxin: Miyoushe API base must not use an explicit port")
	}
	if !pluginkit.IsMiyousheOfficialHost(parsed.Hostname()) {
		return nil, errors.New("xianxin: Miyoushe API base host is not allowlisted")
	}
	return parsed, nil
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      pluginVersion,
		Priority:     pluginPriority,
		Description:  "米游社图片帖（cos/同人）、热门话题、帖子详情、wiki/攻略玻璃卡与大地图查询",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (*plugin) ConfigSchema() sdk.ConfigSchema {
	minCooldown, maxCooldown := float64(0), float64(maxCooldownSeconds)
	minRandom, maxRandom := float64(1), float64(maxRandomMax)
	return sdk.ConfigSchema{
		Description: "米游社社区指令（支持按账号/群分层覆盖 enabled 作为群开关）",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用",
				Description: "关闭后该插件不再响应；可在 groups 分层中按群覆盖实现群开关",
			},
			{
				Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "wiki/攻略图片卡片",
				Description: "开启时 wiki/攻略详情优先渲染 760px 晶透浅色玻璃卡；关闭、渲染不可用或内容超限时自动回退纯文本列表/摘要",
			},
			{
				Key: "cooldown_seconds", Kind: sdk.ConfigFieldInt, Default: defaultCooldownSeconds,
				Min: &minCooldown, Max: &maxCooldown, Title: "冷却秒数",
				Description: "同一用户在群内（或私聊）触发指令的冷却时间，0 表示不限制",
			},
			{
				Key: "is_reply_multi", Kind: sdk.ConfigFieldBool, Default: false, Title: "发送整组图片",
				Description: "关闭时每次只随机发送帖子中的一张图，开启后发送整组",
			},
			{
				Key: "is_exact_match", Kind: sdk.ConfigFieldBool, Default: true, Title: "wiki/攻略精确匹配",
				Description: "开启时只取搜索结果第一条，关闭时输出全部结果的文字列表",
			},
			{
				Key: "cos_random_max", Kind: sdk.ConfigFieldInt, Default: defaultCosRandomMax,
				Min: &minRandom, Max: &maxRandom, Title: "原神/同人随机池大小",
				Description: "搜索时随机抽页的范围（每 20 条一页），过大会降低命中图片帖的概率",
			},
			{
				Key: "cos_dby_random_max", Kind: sdk.ConfigFieldInt, Default: defaultDbyRandomMax,
				Min: &minRandom, Max: &maxRandom, Title: "大别野随机池大小",
				Description: "cosdby 搜索的随机池范围，默认 40（修复原版默认值优先级问题）",
			},
		},
	}
}

func (p *plugin) Start(context.Context) error { return nil }
func (p *plugin) Stop(context.Context) error  { return nil }

func (p *plugin) Register(router sdk.Router) error {
	if p.setupErr != nil {
		return p.setupErr
	}
	if p.apiBase == nil || p.takumiBase == nil || p.postBase == nil || p.staticBase == nil ||
		p.bbsStaticBase == nil || p.mapBase == nil || p.http == nil {
		return errors.New("xianxin: plugin is not initialized")
	}
	rules := []sdk.Rule{
		{
			ID: "xianxin.cos_detail", Event: "message", Pattern: cosDetailPattern,
			Permission: sdk.PermissionAll, Description: "米游社 cos 帖子详情（标题/作者/点赞/链接）",
		},
		{
			ID: "xianxin.acgn_detail", Event: "message", Pattern: acgnDetailPattern,
			Permission: sdk.PermissionAll, Description: "米游社同人帖子详情（标题/作者/点赞/链接）",
		},
		{
			ID: "xianxin.cos_list", Event: "message", Pattern: cosListPattern,
			Permission: sdk.PermissionAll, Description: "随机或按序号获取米游社 cos 图片帖（#cos / #cosdby）",
		},
		{
			ID: "xianxin.cos_search", Event: "message", Pattern: cosSearchPattern,
			Permission: sdk.PermissionAll, Description: "按关键词搜索米游社 cos 图片帖（#cos 关键词 / #cosdby 关键词）",
		},
		{
			ID: "xianxin.acgn_list", Event: "message", Pattern: acgnListPattern,
			Permission: sdk.PermissionAll, Description: "随机或按序号获取米游社同人图片帖（#同人）",
		},
		{
			ID: "xianxin.acgn_search", Event: "message", Pattern: acgnSearchPattern,
			Permission: sdk.PermissionAll, Description: "按关键词搜索米游社同人图片帖（#同人 关键词）",
		},
		{
			ID: "xianxin.hot", Event: "message", Pattern: hotPattern,
			Permission: sdk.PermissionAll, Description: "查看米游社热门话题（#热门话题 [序号]）",
		},
		{
			ID: "xianxin.wiki", Event: "message", Pattern: wikiPattern,
			Permission: sdk.PermissionAll, Description: "搜索并查询米游社 wiki 详情（#wiki 关键词）",
		},
		{
			ID: "xianxin.strategy", Event: "message", Pattern: strategyPattern,
			Permission: sdk.PermissionAll, Description: "搜索并查询米游社攻略详情（#攻略 关键词）",
		},
		{
			ID: "xianxin.map", Event: "message", Pattern: mapPattern,
			Permission: sdk.PermissionAll, Description: "查询原神官方互动地图分类与入口（#大地图 [关键词]）",
		},
	}
	for _, rule := range rules {
		if err := router.Rule(rule, p.handleCommand); err != nil {
			return err
		}
	}
	return nil
}

// ready checks the enabled switch (including per-group settings overrides) and
// yields to any higher-priority plugin that already claimed the same text.
func (p *plugin) ready(c *sdk.Context) (settings, bool) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return settings{}, false
	}
	config := readSettings(c.Config)
	if !config.Enabled {
		return config, false
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(pluginkit.CommandText(c.Event)) {
		return config, false
	}
	return config, true
}

func (p *plugin) handleCommand(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	config, ok := p.ready(c)
	if !ok {
		return sdk.Next, nil
	}
	command, ok := parseCommand(pluginkit.CommandText(c.Event))
	if !ok {
		return sdk.Next, nil
	}
	if !p.allowCooldown(c, config) {
		return sdk.Stop, nil
	}
	switch command.kind {
	case commandCosList:
		return p.handlePostList(ctx, c, categoryForVariant(command.variant), command, config, "cos")
	case commandCosSearch:
		return p.handlePostSearch(ctx, c, categoryForVariant(command.variant), command, config, "cos")
	case commandAcgnList:
		return p.handlePostList(ctx, c, categoryAcgn, command, config, "同人")
	case commandAcgnSearch:
		return p.handlePostSearch(ctx, c, categoryAcgn, command, config, "同人")
	case commandCosDetail:
		return p.handlePostDetail(ctx, c, categoryForVariant(command.variant), command, "cos")
	case commandAcgnDetail:
		return p.handlePostDetail(ctx, c, categoryAcgn, command, "同人")
	case commandHot:
		return p.handleHotTopics(ctx, c, command)
	case commandWiki:
		return p.handleWikiSearch(ctx, c, commandWiki, command, config)
	case commandStrategy:
		return p.handleWikiSearch(ctx, c, commandStrategy, command, config)
	case commandMap:
		return p.handleMap(ctx, c, command)
	default:
		return sdk.Next, nil
	}
}

func categoryForVariant(variant string) postCategory {
	if variant == "dby" {
		return categoryCosDBY
	}
	return categoryCosYS
}

func (p *plugin) handlePostList(ctx context.Context, c *sdk.Context, cat postCategory, command parsedCommand, config settings, label string) (sdk.Result, error) {
	posts, err := p.listImagePosts(ctx, cat)
	if err != nil {
		return p.replyAPIError(ctx, c, err)
	}
	if len(posts) == 0 {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("没有找到合适的 %s 信息～", label))
	}
	index := 0
	if command.hasIndex {
		if !command.validIndex || command.index < 1 || command.index > len(posts) {
			return pluginkit.ReplyText(ctx, c, fmt.Sprintf("序号超出范围，当前共有 %d 条 %s 信息～", len(posts), label))
		}
		index = command.index - 1
	} else {
		index = p.intn(len(posts))
	}
	return p.deliverPostImages(ctx, c, posts[index], config)
}

func (p *plugin) handlePostSearch(ctx context.Context, c *sdk.Context, cat postCategory, command parsedCommand, config settings, label string) (sdk.Result, error) {
	if command.keyword == "" {
		return pluginkit.ReplyText(ctx, c, "请附上关键词，例如：#cos 雷电将军")
	}
	post, found, err := p.searchPostWithImages(ctx, cat, command.keyword, config)
	if err != nil {
		return p.replyAPIError(ctx, c, err)
	}
	if !found {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("没有找到合适的 %s 信息，换个关键词试试吧～", label))
	}
	return p.deliverPostImages(ctx, c, post, config)
}

// searchPostWithImages mimics the upstream random page/index draw, but stops
// after maxSearchAttempts draws instead of recursing forever. A page that has
// posts but no usable draw (index out of range or image-less candidate) falls
// back to a random image post from that same page; the final attempt always
// requests last_id=1, because rare keywords may only have first-page results.
func (p *plugin) searchPostWithImages(ctx context.Context, cat postCategory, keyword string, config settings) (imagePost, bool, error) {
	randomMax := config.randomMax(cat.key)
	if randomMax < 1 {
		randomMax = 1
	}
	for attempt := 0; attempt < maxSearchAttempts; attempt++ {
		finalAttempt := attempt == maxSearchAttempts-1
		randomIndex := p.intn(randomMax) + 1
		lastID := (randomIndex + 19) / 20
		index := randomIndex % 20
		if finalAttempt {
			lastID = 1
			index = -1
		}
		posts, err := p.searchPosts(ctx, cat, keyword, lastID)
		if err != nil {
			return imagePost{}, false, err
		}
		if len(posts) == 0 {
			continue
		}
		if index >= 0 && index < len(posts) {
			candidate := posts[index]
			if len(normalizePostImages(candidate.Images)) > 0 {
				return candidate, true, nil
			}
		}
		if candidate, ok := p.randomImagePost(posts); ok {
			return candidate, true, nil
		}
	}
	return imagePost{}, false, nil
}

// randomImagePost picks a random post that carries at least one allowlisted
// image, reporting false when the page has none.
func (p *plugin) randomImagePost(posts []imagePost) (imagePost, bool) {
	withImages := make([]imagePost, 0, len(posts))
	for _, post := range posts {
		if len(normalizePostImages(post.Images)) > 0 {
			withImages = append(withImages, post)
		}
	}
	if len(withImages) == 0 {
		return imagePost{}, false
	}
	return withImages[p.intn(len(withImages))], true
}

func (p *plugin) handlePostDetail(ctx context.Context, c *sdk.Context, cat postCategory, command parsedCommand, label string) (sdk.Result, error) {
	posts, err := p.listImagePosts(ctx, cat)
	if err != nil {
		return p.replyAPIError(ctx, c, err)
	}
	if len(posts) == 0 {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("没有找到合适的 %s 信息～", label))
	}
	index := 0
	if command.hasIndex {
		if !command.validIndex || command.index < 1 || command.index > len(posts) {
			return pluginkit.ReplyText(ctx, c, fmt.Sprintf("序号超出范围，当前共有 %d 条 %s 信息～", len(posts), label))
		}
		index = command.index - 1
	}
	post := posts[index]
	message := fmt.Sprintf("标题：%s\n地址：%s\n作者：%s\n点赞：%d", post.Title, post.URL, post.Author, post.LikeNum)
	return pluginkit.ReplyText(ctx, c, message)
}

func (p *plugin) handleHotTopics(ctx context.Context, c *sdk.Context, command parsedCommand) (sdk.Result, error) {
	posts, err := p.hotPosts(ctx)
	if err != nil {
		return p.replyAPIError(ctx, c, err)
	}
	if len(posts) == 0 {
		return pluginkit.ReplyText(ctx, c, "暂时没有获取到热门话题～")
	}
	yesterday := p.now().AddDate(0, 0, -1)
	filtered := make([]hotPost, 0, len(posts))
	for _, post := range posts {
		if sameLocalDate(post.CreatedAt, yesterday) && strings.ContainsAny(post.Title, "吗呢吧？") {
			filtered = append(filtered, post)
		}
	}
	if len(filtered) == 0 {
		filtered = append(filtered, posts...)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].ReplyNum > filtered[j].ReplyNum })
	index := 0
	if command.hasIndex {
		if !command.validIndex || command.index < 1 || command.index > len(filtered) {
			return pluginkit.ReplyText(ctx, c, fmt.Sprintf("序号超出范围，当前共有 %d 条热门话题～", len(filtered)))
		}
		index = command.index - 1
	}
	topic := filtered[index]
	return pluginkit.ReplyText(ctx, c, fmt.Sprintf("热门话题：%s\n话题地址：%s", topic.Title, topic.URL))
}

func (p *plugin) handleWikiSearch(ctx context.Context, c *sdk.Context, kind string, command parsedCommand, config settings) (sdk.Result, error) {
	keyword := strings.TrimSpace(command.keyword)
	if keyword == "" {
		example := "#wiki 雷电将军"
		if kind == commandStrategy {
			example = "#攻略 雷电将军"
		}
		return pluginkit.ReplyText(ctx, c, "请在指令后附上关键词，例如："+example)
	}
	entries, err := p.searchWikiContent(ctx, kind, keyword)
	if err != nil {
		return p.replyAPIError(ctx, c, err)
	}
	if len(entries) == 0 {
		return pluginkit.ReplyText(ctx, c, "没有找到相关内容，换个关键词试试吧～")
	}
	if !config.IsExactMatch && len(entries) > 1 {
		messages := make([]string, 0, len(entries))
		for _, entry := range entries {
			messages = append(messages, entryText(entry))
		}
		nodeName := "米游社百科"
		if kind == commandStrategy {
			nodeName = "米游社攻略"
		}
		nodes := make([]sdk.ForwardNode, 0, len(messages))
		for _, message := range messages {
			nodes = append(nodes, sdk.ForwardNode{
				Name: nodeName, UserID: p.selfID(c), Time: p.now().Unix(),
				Content: []sdk.Segment{sdk.Text(message)},
			})
		}
		if _, err := c.SendForward(ctx, nodes...); err != nil {
			for _, message := range messages {
				if _, replyErr := c.Reply(ctx, sdk.Text(message)); replyErr != nil {
					return sdk.Stop, replyErr
				}
			}
		}
		return sdk.Stop, nil
	}
	entry := entries[0]
	fallback := entryText(entry)
	detailCtx, cancel := context.WithTimeout(ctx, detailRequestBudget)
	defer cancel()
	detail, err := p.fetchDetail(detailCtx, kind, entry)
	if err != nil {
		if p.logger != nil {
			p.logger.Debug("xianxin detail unavailable, falling back to text", "stage", "detail", "error", err)
		}
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	fallback = detailFallbackText(entry, detail)
	if detail.OverLimit || !config.UsePicture || c.Render == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	p.attachDetailImages(detailCtx, detail)
	return p.replyDetailCard(ctx, c, kind, detail, fallback)
}

func (p *plugin) replyAPIError(ctx context.Context, c *sdk.Context, err error) (sdk.Result, error) {
	if err != nil {
		p.logger.Warn("xianxin Miyoushe request failed", "error", err)
	}
	return pluginkit.ReplyText(ctx, c, "米游社接口暂时不可用，请稍后再试～")
}

// allowCooldown implements the per-user/per-group rate limit. Group messages
// are keyed by account + group + user so one member cannot stall the group;
// private messages are keyed by account + user.
func (p *plugin) allowCooldown(c *sdk.Context, config settings) bool {
	if config.CooldownSeconds <= 0 {
		return true
	}
	key := cooldownKey(c)
	if key == "" {
		return true
	}
	now := p.now()
	p.cooldownMu.Lock()
	defer p.cooldownMu.Unlock()
	if until, exists := p.cooldowns[key]; exists && now.Before(until) {
		return false
	}
	p.cooldowns[key] = now.Add(time.Duration(config.CooldownSeconds) * time.Second)
	if len(p.cooldowns) > cooldownMapSoftLimit {
		for candidate, until := range p.cooldowns {
			if !now.Before(until) {
				delete(p.cooldowns, candidate)
			}
		}
	}
	return true
}

func cooldownKey(c *sdk.Context) string {
	if c == nil || c.Event == nil {
		return ""
	}
	account := c.Runtime.AccountID
	if account <= 0 {
		account = c.Event.SelfID
	}
	if c.Event.MessageType == "group" {
		return fmt.Sprintf("%d:group:%d:user:%d", account, c.Event.GroupID, c.Event.UserID)
	}
	return fmt.Sprintf("%d:private:%d", account, c.Event.UserID)
}

func (p *plugin) intn(n int) int {
	if n <= 0 {
		return 0
	}
	p.randMu.Lock()
	defer p.randMu.Unlock()
	roll := p.rand(n)
	if roll < 0 {
		return 0
	}
	if roll >= n {
		return n - 1
	}
	return roll
}

func (p *plugin) selfID(c *sdk.Context) int64 {
	if c != nil {
		if c.Event != nil && c.Event.SelfID > 0 {
			return c.Event.SelfID
		}
		if c.Runtime.AccountID > 0 {
			return c.Runtime.AccountID
		}
	}
	return 1
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
