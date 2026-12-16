// Package anime reads only the public airing calendar. It has no background
// updater and never sends conversation data to the provider. When a renderer is
// available it draws a light glass list card; every failure path falls back to
// the same plain-text calendar.
package anime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "anime"
const timeout = 8 * time.Second
const maxEntries = 18

var unavailable = errors.New("anime: calendar unavailable")

// BackgroundImageRequest identifies the event asking for a card backdrop.
// Store is the plugin-scoped KVStore so the shared provider can reuse its own
// cache without this package importing another plugin.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI plus the unscaled bytes kept for
// the #查看原图 receipt.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// Options injects the clock, the card time zone, the optional shared
// illustration and an optional replacement HTTP client. The zero value is a
// fully offline plugin with gradient cards and no network setup beyond the
// fixed calendar endpoint.
type Options struct {
	Now                       func() time.Time
	Location                  *time.Location
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	// HTTPClient optionally replaces the default calendar client. Production
	// always leaves it nil and uses calendarClient(); tests inject a fake
	// transport or proxy client without touching the fixed endpoint.
	HTTPClient *http.Client
}

type calendarEntry struct {
	Title    string  `json:"title"`
	Subtitle string  `json:"subtitle,omitempty"`
	Score    float64 `json:"score,omitempty"`
}

// calendarData is the only value cached between requests. HTML and background
// pictures are never cached, so use_picture toggles and random illustrations
// take effect on the very next event.
type calendarData struct {
	Date        string          `json:"date"`
	Weekday     string          `json:"weekday"`
	FullWeekday string          `json:"full_weekday"`
	Total       int             `json:"total"`
	Entries     []calendarEntry `json:"entries,omitempty"`
}

type cacheEntry struct {
	day     string
	data    calendarData
	ok      bool
	present bool
	expires time.Time
}

type plugin struct {
	client           *http.Client
	loader           *pluginkit.Loader
	nowFn            func() time.Time
	loc              *time.Location
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	template         *sdk.HTMLTemplate
	style            string
	mu               sync.Mutex
	cache            cacheEntry
}

// New keeps the zero-argument, zero-dependency assembly used by tests and
// offline deployments.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with the shared illustration seam.
func NewWithOptions(opts Options) sdk.Plugin {
	client := opts.HTTPClient
	if client == nil {
		client = calendarClient()
	}
	return &plugin{
		client:           client,
		loader:           pluginkit.NewLoader(nil, 0),
		nowFn:            opts.Now,
		loc:              opts.Location,
		backgroundOrigin: opts.BackgroundImageWithOrigin,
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
		ID:           PluginID,
		Version:      "1.0.0",
		Priority:     46,
		Description:  "今日番剧日历",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage},
	}
}

func (*plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "今日番剧日历：只读访问公开的 https://api.bgm.tv/calendar 日历接口（8 秒预算、无跳转、遵循 HTTP(S)_PROXY/NO_PROXY 环境变量，可经本机代理或 TUN/Fake-IP 出站）；以 760 px 毛玻璃清单卡展示，关闭或渲染不可用时自动退回纯文本，不读取账号或私密配置",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
			},
			{
				Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "图片卡片", Description: "关闭或渲染不可用时自动退回纯文本番剧列表，下一次消息即生效",
			},
		},
	}
}

func (*plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	if p != nil && p.client != nil {
		p.client.CloseIdleConnections()
	}
	return nil
}

func (p *plugin) Register(r sdk.Router) error {
	if r == nil {
		return errors.New("anime: router is required")
	}
	if templateErr != nil {
		return templateErr
	}
	p.template = calendarTemplate
	p.style = calendarStyle
	if err := r.Rule(sdk.Rule{
		ID: "anime.today", Event: "message", Pattern: `^[#/](?:今日)?番剧$`,
		Permission: sdk.PermissionAll, Description: "今日番剧与评分",
	}, p.handleToday); err != nil {
		return err
	}
	// The shared origin command walks the priority chain itself; this rule must
	// not consult ClaimsHigherPriority.
	return r.Rule(sdk.Rule{
		ID: "anime.origin", Event: "message", Pattern: pluginkit.OriginPattern,
		Permission: sdk.PermissionAll, Description: "查看所引用番剧卡片的原图",
	}, p.handleOrigin)
}

type animeConfig struct {
	Enabled    bool
	UsePicture bool
}

func readBool(view sdk.ConfigView, key string, fallback bool) bool {
	if view == nil {
		return fallback
	}
	raw, ok := view.Get(key)
	if !ok {
		return fallback
	}
	var value bool
	if json.Unmarshal(raw, &value) != nil {
		return fallback
	}
	return value
}

func configFor(view sdk.ConfigView) animeConfig {
	return animeConfig{
		Enabled:    readBool(view, "enabled", true),
		UsePicture: readBool(view, "use_picture", true),
	}
}

func (p *plugin) handleToday(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	cfg := configFor(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	if text := pluginkit.CommandText(c.Event); c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	data, err := p.today(ctx, p.localNow())
	if err != nil {
		if ctx.Err() != nil {
			return sdk.Stop, ctx.Err()
		}
		return pluginkit.ReplyText(ctx, c, "番剧日历暂时读不到，请稍后再试。")
	}
	fallback := formatText(data)
	if !cfg.UsePicture || c.Render == nil || p.template == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	return p.renderCard(ctx, c, cfg, data, fallback)
}

func (p *plugin) originEnabled(ctx context.Context, c *sdk.Context) bool {
	if p == nil || p.backgroundOrigin == nil || c == nil {
		return false
	}
	return configFor(c.Config).Enabled
}

// handleOrigin deliberately skips the command arbiter: pluginkit walks the
// plugin priority chain itself, so a higher-priority slice still gets its turn.
func (p *plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	return pluginkit.HandleCardOriginCommand(ctx, c, p.originEnabled(ctx, c))
}

func (p *plugin) cardBackground(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p == nil || p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	account := c.Runtime.AccountID
	if account == 0 {
		account = c.Event.SelfID
	}
	group := c.Runtime.GroupID
	if group == 0 {
		group = c.Event.GroupID
	}
	return p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: account,
		GroupID:   group,
		UserID:    c.Event.UserID,
		Store:     c.Store,
	})
}

func (p *plugin) cached(day string, now time.Time) (calendarData, bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.cache.present || p.cache.day != day || !now.Before(p.cache.expires) {
		return calendarData{}, false, false
	}
	return p.cache.data, true, p.cache.ok
}

func (p *plugin) storeCache(entry cacheEntry) {
	p.mu.Lock()
	p.cache = entry
	p.mu.Unlock()
}

func (p *plugin) today(ctx context.Context, now time.Time) (calendarData, error) {
	day := now.Format("2006-01-02")
	if data, present, ok := p.cached(day, now); present {
		if !ok {
			return calendarData{}, unavailable
		}
		return data, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := p.loader.Load(ctx, day, func(flight context.Context) ([]byte, error) {
		if data, present, ok := p.cached(day, now); present {
			if !ok {
				return nil, unavailable
			}
			encoded, marshalErr := json.Marshal(data)
			if marshalErr != nil {
				return nil, unavailable
			}
			return encoded, nil
		}
		reqCtx, stop := context.WithTimeout(flight, timeout)
		defer stop()
		data, fetchErr := p.fetch(reqCtx, now)
		if flight.Err() != nil {
			return nil, flight.Err()
		}
		if fetchErr != nil {
			p.storeCache(cacheEntry{day: day, present: true, ok: false, expires: now.Add(30 * time.Second)})
			return nil, fetchErr
		}
		p.storeCache(cacheEntry{day: day, data: data, ok: true, present: true, expires: now.Add(30 * time.Minute)})
		encoded, marshalErr := json.Marshal(data)
		if marshalErr != nil {
			p.storeCache(cacheEntry{})
			return nil, unavailable
		}
		return encoded, nil
	})
	if err != nil {
		return calendarData{}, err
	}
	var data calendarData
	if json.Unmarshal(raw, &data) != nil {
		return calendarData{}, unavailable
	}
	return data, nil
}

func formatText(data calendarData) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【今日番剧】%s · %s", data.Date, data.Weekday)
	if data.Total == 0 || len(data.Entries) == 0 {
		builder.WriteString("\n今天暂时没有收录的番剧。")
	} else {
		for _, entry := range data.Entries {
			fmt.Fprintf(&builder, "\n· %s", entry.Title)
			if entry.Score > 0 {
				fmt.Fprintf(&builder, "　%.1f 分", entry.Score)
			}
		}
	}
	return builder.String() + "\n来源 · Bangumi 放送日历"
}

type calendarDay struct {
	Weekday struct {
		ID int `json:"id"`
	} `json:"weekday"`
	Items []struct {
		Name    string `json:"name"`
		Chinese string `json:"name_cn"`
		Rating  struct {
			Score float64 `json:"score"`
		} `json:"rating"`
	} `json:"items"`
}

func truncateCalendarTitle(title string) string {
	if chars := []rune(title); len(chars) > 48 {
		return string(chars[:47]) + "…"
	}
	return title
}

func unsafeCalendarTitle(title string) bool {
	return title == "" || len(title) > 512 || strings.IndexFunc(title, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}) >= 0
}

// parseCalendar converts the public calendar JSON into the structured model.
// The filtering rules match the previous text-only summary exactly: an item is
// skipped when its preferred title is empty, too long or contains control or
// bidi characters. Total counts every usable item; Entries keeps the first 18.
func parseCalendar(raw []byte, now time.Time) (calendarData, error) {
	var days []calendarDay
	if json.Unmarshal(raw, &days) != nil || len(days) > 7 {
		return calendarData{}, unavailable
	}
	weekday := (int(now.Weekday())+6)%7 + 1
	names := []rune("一二三四五六日")
	name := string(names[weekday-1])
	data := calendarData{
		Date:        now.Format("01-02"),
		Weekday:     "周" + name,
		FullWeekday: "星期" + name,
	}
	for _, day := range days {
		if day.Weekday.ID != weekday {
			continue
		}
		for _, item := range day.Items {
			title := strings.TrimSpace(item.Chinese)
			if title == "" {
				title = strings.TrimSpace(item.Name)
			}
			if unsafeCalendarTitle(title) {
				continue
			}
			entry := calendarEntry{Title: truncateCalendarTitle(title)}
			chinese := strings.TrimSpace(item.Chinese)
			original := strings.TrimSpace(item.Name)
			if chinese != "" && original != "" && chinese != original && !unsafeCalendarTitle(original) {
				entry.Subtitle = truncateCalendarTitle(original)
			}
			if score := item.Rating.Score; score > 0 && score <= 10 {
				entry.Score = score
			}
			data.Total++
			if len(data.Entries) < maxEntries {
				data.Entries = append(data.Entries, entry)
			}
		}
		if data.Total == 0 {
			if day.Items == nil || len(day.Items) > 0 {
				return calendarData{}, unavailable
			}
		}
		return data, nil
	}
	return calendarData{}, unavailable
}
