// Package daily implements allowlisted daily image digests (摸鱼日历, 60s 日报)
// and a read-only today-anime digest push. Every outbound request targets an
// internal allowlist of HTTPS sources, enforces public-IP dialing and bounded
// redirects, and falls back to plain text when an image cannot be delivered.
package daily

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	PluginID       = "daily"
	Version        = "0.1.0"
	Priority       = 47
	cacheKeyPrefix = "daily:cache:"
	pushKeyPrefix  = "daily:push:"
	pushTaskID     = "daily.push"
	maxPushItems   = 12
)

const (
	defaultMoyuURL       = "https://api.vvhan.com/api/moyu"
	defaultNewsURL       = "https://api.03c3.cn/api/zb"
	defaultNewsBackupURL = "https://api.vvhan.com/api/60s"
	defaultBangumiURL    = "https://api.bgm.tv/calendar"
)

const (
	moyuPattern = `^[#/](?:摸鱼日历|摸鱼)$`
	newsPattern = `(?i)^[#/](?:60s日报|今日新闻|真寻日报)$`
)

var (
	defaultMoyuSources = []string{defaultMoyuURL}
	defaultNewsSources = []string{defaultNewsURL, defaultNewsBackupURL}
	moyuRe             = regexp.MustCompile(moyuPattern)
	newsRe             = regexp.MustCompile(newsPattern)
)

type Options struct {
	Now          func() time.Time
	Location     *time.Location
	Transport    http.RoundTripper
	MoyuSources  []string
	NewsSources  []string
	BangumiURL   string
	FetchTimeout time.Duration
}

type cacheEntry struct {
	contentType string
	data        []byte
	expires     time.Time
}

type plugin struct {
	nowFn        func() time.Time
	loc          *time.Location
	transport    http.RoundTripper
	fetchTimeout time.Duration
	moyuSources  []string
	newsSources  []string
	bangumiURL   string

	cacheMu sync.Mutex
	cache   map[string]cacheEntry
}

// New builds the production plugin with built-in allowlisted sources, the
// strict public-IP HTTP transport and system clock/timezone.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions adds test seams (clock, transport, source ordering, timeout).
// Production callers use New().
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	loc := options.Location
	if loc == nil {
		loc = time.Local
	}
	transport := options.Transport
	if transport == nil {
		transport = newSecureTransport()
	}
	timeout := options.FetchTimeout
	if timeout <= 0 {
		timeout = defaultFetchTimeout
	}
	moyuSources := append([]string(nil), options.MoyuSources...)
	if len(moyuSources) == 0 {
		moyuSources = append([]string(nil), defaultMoyuSources...)
	}
	newsSources := append([]string(nil), options.NewsSources...)
	if len(newsSources) == 0 {
		newsSources = append([]string(nil), defaultNewsSources...)
	}
	bangumiURL := strings.TrimSpace(options.BangumiURL)
	if bangumiURL == "" {
		bangumiURL = defaultBangumiURL
	}
	return &plugin{
		nowFn:        now,
		loc:          loc,
		transport:    transport,
		fetchTimeout: timeout,
		moyuSources:  moyuSources,
		newsSources:  newsSources,
		bangumiURL:   bangumiURL,
		cache:        make(map[string]cacheEntry),
	}
}

func (p *plugin) now() time.Time {
	if p != nil && p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (p *plugin) location() *time.Location {
	if p != nil && p.loc != nil {
		return p.loc
	}
	return time.Local
}

func (p *plugin) localNow() time.Time { return p.now().In(p.location()) }

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:          PluginID,
		Version:     Version,
		Priority:    Priority,
		Description: "每日摸鱼日历、60s 日报与番剧简报（白名单图源、当日缓存、定时群推送）",
		Events:      []string{"message"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages,
			sdk.CapabilityStorage,
		},
	}
}

func (*plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	if p == nil {
		return nil
	}
	if closer, ok := p.transport.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
	p.cacheMu.Lock()
	p.cache = make(map[string]cacheEntry)
	p.cacheMu.Unlock()
	return nil
}

func (p *plugin) Register(r sdk.Router) error {
	if r == nil {
		return errors.New("daily: router is required")
	}
	rules := []sdk.Rule{
		{
			ID: "daily.moyu", Event: "message", Pattern: moyuPattern,
			Permission: sdk.PermissionAll, Description: "获取今日摸鱼日历图（#摸鱼日历 / #摸鱼）",
		},
		{
			ID: "daily.news", Event: "message", Pattern: newsPattern,
			Permission: sdk.PermissionAll, Description: "获取今日 60s 日报图（#60s日报 / #今日新闻 / #真寻日报）",
		},
	}
	for _, rule := range rules {
		if err := r.Rule(rule, p.handleCommand); err != nil {
			return err
		}
	}
	return r.Task(sdk.Task{ID: pushTaskID, Every: time.Minute}, p.pushTask)
}

func (p *plugin) handleCommand(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	kind := ""
	switch {
	case moyuRe.MatchString(text):
		kind = "moyu"
	case newsRe.MatchString(text):
		kind = "news"
	default:
		return sdk.Next, nil
	}
	cfg := loadConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	if kind == "moyu" && !cfg.MoyuEnabled {
		return sdk.Next, nil
	}
	if kind == "news" && !cfg.NewsEnabled {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	image, err := p.loadImage(ctx, c.Store, kind, cfg)
	if err != nil {
		p.warnFetch(kind, err)
		return pluginkit.ReplyText(ctx, c, p.fallbackText(kind))
	}
	if _, err := c.Reply(ctx, imageSegment(image)); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func (p *plugin) loadImage(ctx context.Context, store sdk.KVStore, kind string, cfg config) (imageResult, error) {
	date := p.localNow().Format("2006-01-02")
	maxBytes := int64(cfg.MaxImageMB) * (1 << 20)
	ttl := time.Duration(cfg.CacheMinutes) * time.Minute
	if cfg.CacheMinutes > 0 {
		if cached, ok := p.memGet(date, kind, maxBytes); ok {
			return cached, nil
		}
		if store != nil {
			raw, err := store.Get(ctx, cacheKey(date, kind))
			if err == nil {
				if cached, ok := decodeCachedImage(raw, maxBytes); ok {
					p.memPut(date, kind, cached, p.now().Add(ttl))
					return cached, nil
				}
			}
		}
	}
	image, err := p.fetchKind(ctx, kind, maxBytes)
	if err != nil {
		return imageResult{}, err
	}
	if cfg.CacheMinutes > 0 {
		p.memPut(date, kind, image, p.now().Add(ttl))
		if store != nil {
			if err := store.Set(ctx, cacheKey(date, kind), encodeCachedImage(image), ttl); err != nil {
				slog.Warn("daily cache write failed", "plugin", PluginID, "stage", "cache", "kind", kind)
			}
		}
	}
	return image, nil
}

func (p *plugin) fetchKind(ctx context.Context, kind string, maxBytes int64) (imageResult, error) {
	sources := p.moyuSources
	if kind == "news" {
		sources = p.newsSources
	}
	allowed := allowedHostsFor(sources)
	var lastErr error
	for _, source := range sources {
		if ctx.Err() != nil {
			return imageResult{}, ctx.Err()
		}
		image, err := p.fetchImageURL(ctx, source, allowed, maxBytes)
		if err == nil {
			return image, nil
		}
		lastErr = err
		if errors.Is(err, context.Canceled) {
			return imageResult{}, err
		}
	}
	if lastErr == nil {
		lastErr = errURLNotAllowed
	}
	return imageResult{}, lastErr
}

func (p *plugin) fallbackText(kind string) string {
	if kind == "moyu" {
		return "【摸鱼日历】暂时无法获取，请稍后再试。\n官方入口：" + defaultMoyuURL
	}
	return "【60s日报】暂时无法获取，请稍后再试。\n官方入口：" + defaultNewsURL
}

func (p *plugin) warnFetch(kind string, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	reason := "network"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, errURLNotAllowed), errors.Is(err, errURLInsecure), errors.Is(err, errURLPrivate), errors.Is(err, errTooManyHops):
		reason = "policy"
	case errors.Is(err, errNonImage):
		reason = "content_type"
	case errors.Is(err, errBodyTooLarge):
		reason = "body_limit"
	case errors.Is(err, errHTTPStatus):
		reason = "http_status"
	case errors.Is(err, errNotJSON):
		reason = "decode"
	}
	slog.Warn("daily fetch failed", "plugin", PluginID, "stage", "fetch", "kind", kind, "reason", reason)
}

func (p *plugin) memGet(date, kind string, maxBytes int64) (imageResult, bool) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	if p.cache == nil {
		return imageResult{}, false
	}
	key := date + ":" + kind
	entry, ok := p.cache[key]
	if !ok {
		return imageResult{}, false
	}
	if !p.now().Before(entry.expires) {
		delete(p.cache, key)
		return imageResult{}, false
	}
	if len(entry.data) == 0 || int64(len(entry.data)) > maxBytes {
		return imageResult{}, false
	}
	return imageResult{ContentType: entry.contentType, Data: entry.data}, true
}

func (p *plugin) memPut(date, kind string, image imageResult, expires time.Time) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	if p.cache == nil {
		p.cache = make(map[string]cacheEntry)
	}
	now := p.now()
	for key, entry := range p.cache {
		if !now.Before(entry.expires) {
			delete(p.cache, key)
		}
	}
	if len(p.cache) >= 32 {
		p.cache = make(map[string]cacheEntry)
	}
	p.cache[date+":"+kind] = cacheEntry{
		contentType: image.ContentType,
		data:        image.Data,
		expires:     expires,
	}
}

func cacheKey(date, kind string) string {
	return cacheKeyPrefix + date + ":" + kind
}

func pushKey(date string, group int64, kind string) string {
	return fmt.Sprintf("%s%s:%d:%s", pushKeyPrefix, date, group, kind)
}

func encodeCachedImage(image imageResult) []byte {
	result := make([]byte, 0, len(image.ContentType)+1+len(image.Data))
	result = append(result, image.ContentType...)
	result = append(result, '\n')
	result = append(result, image.Data...)
	return result
}

func decodeCachedImage(raw []byte, maxBytes int64) (imageResult, bool) {
	index := bytes.IndexByte(raw, '\n')
	if index <= 0 {
		return imageResult{}, false
	}
	contentType := string(raw[:index])
	data := raw[index+1:]
	if len(data) == 0 || int64(len(data)) > maxBytes {
		return imageResult{}, false
	}
	media, err := validateImagePayload(contentType, data)
	if err != nil {
		return imageResult{}, false
	}
	return imageResult{ContentType: media, Data: append([]byte(nil), data...)}, true
}

type pushPayload struct {
	segments []sdk.Segment
}

func (p *plugin) pushTask(ctx context.Context, t *sdk.TaskContext) error {
	if t == nil || t.Sender == nil || t.Store == nil {
		return nil
	}
	cfg := loadConfig(t.Config)
	if !cfg.Enabled || len(cfg.PushGroups) == 0 {
		return nil
	}
	now := p.localNow()
	if now.Hour()*60+now.Minute() < parsePushMinutes(cfg.PushTime) {
		return nil
	}
	kinds := make([]string, 0, 3)
	if cfg.MoyuEnabled {
		kinds = append(kinds, "moyu")
	}
	if cfg.NewsEnabled {
		kinds = append(kinds, "news")
	}
	if cfg.BangumiPushEnabled {
		kinds = append(kinds, "bangumi")
	}
	if len(kinds) == 0 {
		return nil
	}
	date := now.Format("2006-01-02")
	ttl := untilNextLocalDay(now, p.location())
	memo := make(map[string]pushPayload, len(kinds))
	for _, group := range cfg.PushGroups {
		if group <= 0 {
			continue
		}
		for _, kind := range kinds {
			if ctx.Err() != nil {
				return nil
			}
			key := pushKey(date, group, kind)
			claimed, err := t.Store.SetNX(ctx, key, []byte("1"), ttl)
			if err != nil {
				slog.Warn("daily push claim failed", "plugin", PluginID, "stage", "push", "kind", kind)
				continue
			}
			if !claimed {
				continue
			}
			payload, ok := memo[kind]
			if !ok {
				payload = p.buildPushPayload(ctx, kind, cfg, t.Store)
				memo[kind] = payload
			}
			if ctx.Err() != nil {
				_ = t.Store.Delete(context.Background(), key)
				return nil
			}
			if err := p.sendSegments(ctx, t.Sender, group, payload.segments); err != nil {
				_ = t.Store.Delete(context.Background(), key)
				slog.Warn("daily push send failed", "plugin", PluginID, "stage", "push", "kind", kind)
			}
		}
	}
	return nil
}

func (p *plugin) buildPushPayload(ctx context.Context, kind string, cfg config, store sdk.KVStore) pushPayload {
	if kind == "bangumi" {
		return pushPayload{segments: []sdk.Segment{sdk.Text(p.bangumiDigest(ctx))}}
	}
	image, err := p.loadImage(ctx, store, kind, cfg)
	if err != nil {
		p.warnFetch(kind, err)
		return pushPayload{segments: []sdk.Segment{sdk.Text(p.fallbackText(kind))}}
	}
	return pushPayload{segments: []sdk.Segment{imageSegment(image)}}
}

func (p *plugin) sendSegments(ctx context.Context, sender sdk.Sender, group int64, segments []sdk.Segment) error {
	if sender == nil || group <= 0 || len(segments) == 0 {
		return errors.New("daily: invalid push target")
	}
	sendCtx, cancel := context.WithTimeout(ctx, p.fetchTimeoutValue())
	defer cancel()
	_, err := sender.SendMessage(sendCtx, sdk.Outgoing{
		MessageType: "group", GroupID: group, Message: segments,
	})
	return err
}

func untilNextLocalDay(now time.Time, loc *time.Location) time.Duration {
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
	ttl := next.Sub(now)
	if ttl <= 0 {
		return 24 * time.Hour
	}
	return ttl
}

func (p *plugin) bangumiDigest(ctx context.Context) string {
	allowed := allowedHostsFor([]string{p.bangumiURL})
	raw, err := p.fetchJSONURL(ctx, p.bangumiURL, allowed, bangumiMaxBodyBytes)
	if err != nil {
		p.warnFetch("bangumi", err)
		return "【今日番剧】暂时无法获取，请稍后再试。\n来源：" + defaultBangumiURL
	}
	text, err := parseBangumiCalendar(raw, p.localNow())
	if err != nil {
		p.warnFetch("bangumi", errNotJSON)
		return "【今日番剧】暂时无法获取，请稍后再试。\n来源：" + defaultBangumiURL
	}
	return text
}

func parseBangumiCalendar(raw []byte, now time.Time) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var days []any
	if err := decoder.Decode(&days); err != nil {
		return "", err
	}
	todayID := int(now.Weekday())
	if todayID == 0 {
		todayID = 7
	}
	var selected map[string]any
	for _, entry := range days {
		day := dailyMap(entry)
		if day == nil {
			continue
		}
		if weekday := dailyMap(day["weekday"]); weekday != nil {
			if dailyInt(weekday["id"]) == todayID {
				selected = day
				break
			}
		}
	}
	header := fmt.Sprintf("【今日番剧 · %s %s】", now.Format("01-02"), chineseWeekday(now.Weekday()))
	lines := []string{header}
	var items []any
	if selected != nil {
		items = dailyList(selected["items"])
	}
	if len(items) == 0 {
		lines = append(lines, "今天暂无番剧放送信息。", "来源："+defaultBangumiURL)
		return strings.Join(lines, "\n"), nil
	}
	shown := 0
	for _, rawItem := range items {
		if shown >= maxPushItems {
			break
		}
		item := dailyMap(rawItem)
		if item == nil {
			continue
		}
		title := cleanLine(dailyString(item["name_cn"]))
		original := cleanLine(dailyString(item["name"]))
		if title == "" {
			title = original
		} else if original != "" && original != title {
			title = title + "（" + original + "）"
		}
		if title == "" {
			continue
		}
		line := fmt.Sprintf("%d. %s", shown+1, title)
		if rating := dailyMap(item["rating"]); rating != nil {
			if score := dailyFloat(rating["score"]); score > 0 {
				line += fmt.Sprintf(" · 评分 %.1f", score)
			}
		}
		lines = append(lines, line)
		shown++
	}
	if shown == 0 {
		lines = append(lines, "今天暂无番剧放送信息。")
	} else if len(items) > shown {
		lines = append(lines, fmt.Sprintf("共 %d 部，展示前 %d 部", len(items), shown))
	} else {
		lines = append(lines, fmt.Sprintf("共 %d 部", len(items)))
	}
	lines = append(lines, "来源："+defaultBangumiURL)
	return strings.Join(lines, "\n"), nil
}

func chineseWeekday(day time.Weekday) string {
	switch day {
	case time.Sunday:
		return "星期日"
	case time.Monday:
		return "星期一"
	case time.Tuesday:
		return "星期二"
	case time.Wednesday:
		return "星期三"
	case time.Thursday:
		return "星期四"
	case time.Friday:
		return "星期五"
	case time.Saturday:
		return "星期六"
	default:
		return ""
	}
}

func cleanLine(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > 80 {
		return string(runes[:79]) + "…"
	}
	return value
}

func dailyMap(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func dailyList(value any) []any {
	list, _ := value.([]any)
	return list
}

func dailyString(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func dailyInt(value any) int {
	switch typed := value.(type) {
	case json.Number:
		result, _ := typed.Int64()
		return int(result)
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case string:
		var result int
		_, _ = fmt.Sscanf(strings.TrimSpace(typed), "%d", &result)
		return result
	default:
		return 0
	}
}

func dailyFloat(value any) float64 {
	switch typed := value.(type) {
	case json.Number:
		result, _ := typed.Float64()
		return result
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case string:
		var result float64
		_, _ = fmt.Sscanf(strings.TrimSpace(typed), "%f", &result)
		return result
	default:
		return 0
	}
}
