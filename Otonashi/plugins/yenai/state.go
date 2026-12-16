package yenai

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

//go:embed assets/state.html
var stateAssets embed.FS

var stateTemplate = sync.OnceValue(func() *sdk.HTMLTemplate {
	body, err := stateAssets.ReadFile("assets/state.html")
	if err != nil {
		return nil
	}
	tmpl, err := sdk.ParseHTMLTemplate("yenai-state", string(body))
	if err != nil {
		return nil
	}
	return tmpl
})

// StateRuntimeStatus is the sanitized, plugin-facing runtime snapshot rendered
// by #椰奶状态 / #椰奶状态pro. It is assembled by the composition root from the
// shared observability status and host samplers: no hostname, path, command
// line, network address, token or process id is ever carried here.
type StateRuntimeStatus struct {
	// Bot and connection.
	UptimeSeconds         float64
	OneBotConnected       bool
	OneBotConnectTotal    uint64
	OneBotDisconnectTotal uint64
	RunningPlugins        int

	// Hardware and process.
	CPUModel        string
	LogicalCores    int
	ActiveCores     int
	CPUUsagePercent float64
	PerCorePercent  []float64
	LoadAvg         []float64
	MemTotalBytes   uint64
	MemUsedBytes    uint64
	MemFreeBytes    uint64
	ProcessRSSBytes uint64
	GoVersion       string
	OS              string
	Arch            string
	HeapAllocBytes  uint64
	HeapSysBytes    uint64
	Goroutines      int
	NumGC           uint32

	// Dispatch, render and triggers.
	DeliveredTotal       uint64
	DroppedTotal         uint64
	QueueDepth           int
	MessagesTotal        uint64
	RenderRequestsTotal  uint64
	RenderFailuresTotal  uint64
	RenderFallbacksTotal uint64
	TriggeredTotal       uint64
	FailedTotal          uint64
	TopPlugins           []StatePluginStat
}

// StatePluginStat is one entry of the sanitized per-plugin trigger ranking.
type StatePluginStat struct {
	ID    string
	Count uint64
}

// StateOptions injects the optional runtime summary and the shared illustration
// provider. The zero value keeps the offline, gradient-only card that only
// reports what the plugin can observe itself.
type StateOptions struct {
	RuntimeStatus             func(context.Context) StateRuntimeStatus
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	Now                       func() time.Time
	Location                  *time.Location
}

type statePlugin struct {
	options StateOptions
	heroes  *helpHeroCache
}

type stateMember struct {
	Name string
	ID   string
}

type stateKV struct {
	Label string
	Value string
}

type stateCore struct {
	Index int
	Level int
	Text  string
}

type statePluginRow struct {
	ID      string
	Count   string
	Level   int
	Percent int
}

type stateCardData struct {
	Title       string
	Time        string
	Account     string
	Nickname    string
	Scene       string
	MemberCount string
	Members     []stateMember
	Empty       string
	Version     string
	Pro         bool
	HeroURI     string
	// hero keeps the whole backdrop (URI plus the unscaled original) so the
	// handler can store the #查看原图 receipt after a successful send. It stays
	// unexported, so the template never sees it.
	hero BackgroundImage

	// Standard overview.
	Uptime       string
	Online       string
	OnlineLabel  string
	CPUUsage     string
	CPUDetail    string
	MemUsage     string
	MemDetail    string
	EventLine    string
	EventDetail  string
	PluginLine   string
	PluginDetail string
	CPUBar       int
	MemBar       int

	// Pro blocks.
	Cores      []stateCore
	GridCols   int
	GridClass  string
	HasCores   bool
	Runtime    []stateKV
	Ops        []stateKV
	TopPlugins []statePluginRow
	HasTop     bool
}

// BackgroundCSS is trusted CSS built from a provider-validated data URI only;
// the template never places user text inside template.CSS.
func (data stateCardData) BackgroundCSS() template.CSS {
	if data.HeroURI == "" {
		return "none"
	}
	return template.CSS(`url("` + data.HeroURI + `")`)
}

// NewState builds the zero-dependency state card: the host and dispatch blocks
// render as "—" and the card still shows account, scene and members.
func NewState() sdk.Plugin { return NewStateWithOptions(StateOptions{}) }

// NewStateWithOptions is the additive constructor used by the composition root.
func NewStateWithOptions(options StateOptions) sdk.Plugin {
	return &statePlugin{options: options, heroes: newHelpHeroCache(options.Now)}
}

func (p *statePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           StateID,
		Version:      Version,
		Priority:     Priority,
		Description:  "椰奶状态卡：账号、会话、宿主与运行态只读快照（含 Pro 面板）",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// statePattern covers #椰奶状态, #椰奶状态pro, #椰奶状态 pro and #状态pro. It
// deliberately does not match #状态 or #统计, which belong to
// builtin.system.status (ADR 0026 §4).
const statePattern = `(?i)^#(?:椰奶状态(?:\s*(pro))?|状态\s*(pro))\s*$`

func (p *statePlugin) Register(router sdk.Router) error {
	// #查看原图 shares the literal with several earlier plugins at other
	// priorities, so this rule is a non-arbitrating thin wrapper exactly like
	// yenai.help.origin (ADR 0026 §6).
	if err := router.Rule(sdk.Rule{
		ID:          "yenai.state.origin",
		Event:       "message",
		Pattern:     pluginkit.OriginPattern,
		Description: "查看椰奶状态卡的背景原图",
	}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || c.Event == nil || accountID(c) <= 0 {
			return sdk.Next, nil
		}
		return pluginkit.HandleCardOriginCommand(ctx, c, p.stateOriginEnabled(c))
	}); err != nil {
		return err
	}
	return router.Rule(sdk.Rule{
		ID:          "yenai.state",
		Event:       "message",
		Pattern:     statePattern,
		Description: "查看椰奶状态卡（标准 / pro）",
	}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || accountID(c) <= 0 {
			return sdk.Next, nil
		}
		if !commandAllowed(c, messageText(c.Event)) {
			return sdk.Next, nil
		}
		return p.handleState(ctx, c)
	})
}

// stateOriginEnabled mirrors helpOriginEnabled: without an injected provider
// the status card never had a picture, so it must not answer #查看原图.
func (p *statePlugin) stateOriginEnabled(c *sdk.Context) bool {
	if p == nil || p.options.BackgroundImageWithOrigin == nil {
		return false
	}
	return loadStateConfig(configOf(c)).Enabled
}

func (p *statePlugin) Start(context.Context) error { return nil }

func (p *statePlugin) Stop(context.Context) error {
	if p != nil && p.heroes != nil {
		p.heroes.clear()
	}
	return nil
}

func (p *statePlugin) ConfigSchema() sdk.ConfigSchema { return stateSchema() }

func (p *statePlugin) now() time.Time {
	if p != nil && p.options.Now != nil {
		return p.options.Now()
	}
	return time.Now()
}

func (p *statePlugin) location() *time.Location {
	if p != nil && p.options.Location != nil {
		return p.options.Location
	}
	return time.Local
}

func (p *statePlugin) stateHero(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p == nil || p.options.BackgroundImageWithOrigin == nil || p.heroes == nil {
		return BackgroundImage{}
	}
	account := accountID(c)
	group := int64(0)
	user := int64(0)
	var store sdk.KVStore
	if c != nil {
		if c.Event != nil {
			group = c.Event.GroupID
			user = c.Event.UserID
		}
		store = c.Store
	}
	load := func(loadCtx context.Context) (BackgroundImage, bool) {
		image := p.options.BackgroundImageWithOrigin(loadCtx, BackgroundImageRequest{
			AccountID: account, GroupID: group, UserID: user, Store: store,
		})
		return image, strings.TrimSpace(image.URI) != ""
	}
	return p.heroes.get(ctx, fmt.Sprintf("%d|%d|%s", account, group, "state"), load)
}

func (p *statePlugin) handleState(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Query == nil {
		return replyText(ctx, c, "当前查询后端不可用。")
	}
	if !isMaster(c) && !(&assistantPlugin{}).isAllowed(ctx, c) {
		return replyText(ctx, c, "你没有查看椰奶状态卡的权限。")
	}
	cfg := loadStateConfig(c.Config)
	if !cfg.Enabled {
		return replyText(ctx, c, "椰奶状态卡未开启。")
	}
	pro := stateProRequested(messageText(c.Event))
	login, err := c.Query.GetLoginInfo(ctx)
	if err != nil {
		return replyText(ctx, c, "无法获取登录账号："+err.Error())
	}
	data := p.stateData(ctx, c, cfg, login, pro)
	text := stateFallback(data)
	tmpl := stateTemplate()
	if tmpl == nil || c.Render == nil {
		return replyText(ctx, c, text)
	}
	html, err := tmpl.Render(data)
	if err != nil {
		return replyText(ctx, c, text)
	}
	height := stateCardHeight(data)
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             760,
			Height:            height,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return replyText(ctx, c, text)
	}
	segment := sdk.ImagePNG(outcome.Image.Data)
	if strings.EqualFold(outcome.Image.Format, "jpeg") || strings.EqualFold(outcome.Image.Format, "jpg") {
		segment = sdk.ImageJPEG(outcome.Image.Data)
	}
	result, err := c.Reply(ctx, segment)
	if err == nil && result.MessageID != 0 {
		// Best-effort receipt: losing it only loses #查看原图 for this card. A
		// card without a picture stores the explicit empty form instead.
		pluginkit.StoreCardOrigin(ctx, c, StateID, result.MessageID, data.hero.Original, data.hero.OriginalMIME, data.hero.URI != "")
	}
	return sdk.Stop, err
}

var stateProPattern = regexp.MustCompile(statePattern)

// stateProRequested reads the "pro" capture group from either alternative.
func stateProRequested(text string) bool {
	match := stateProPattern.FindStringSubmatch(text)
	if len(match) < 3 {
		return false
	}
	return strings.EqualFold(match[1], "pro") || strings.EqualFold(match[2], "pro")
}

func (p *statePlugin) stateData(ctx context.Context, c *sdk.Context, cfg stateConfig, login sdk.LoginInfo, pro bool) stateCardData {
	data := stateCardData{
		Title:       cfg.Title,
		Time:        p.now().In(p.location()).Format("2006-01-02 15:04:05"),
		Account:     fmt.Sprintf("%d", login.UserID),
		Nickname:    login.Nickname,
		Scene:       stateScene(c.Event),
		MemberCount: "—",
		Empty:       "当前会话没有群成员快照。",
		Version:     Version,
		Pro:         pro,
	}
	if data.Nickname == "" {
		data.Nickname = "未命名"
	}
	if c.Event != nil && c.Event.GroupID > 0 {
		if lister, ok := c.Query.(sdk.GroupMemberLister); ok {
			if members, err := lister.GetGroupMemberList(ctx, c.Event.GroupID); err == nil {
				data.MemberCount = fmt.Sprintf("%d", len(members))
				data.Members = stateMembers(members, 8)
			}
		}
	}
	var status StateRuntimeStatus
	if p != nil && p.options.RuntimeStatus != nil {
		status = p.options.RuntimeStatus(ctx)
	}
	if p != nil {
		hero := p.stateHero(ctx, c)
		data.hero = hero
		data.HeroURI = hero.URI
	}
	stateFillRuntime(&data, status)
	return data
}

func stateFillRuntime(data *stateCardData, status StateRuntimeStatus) {
	data.Uptime = stateDuration(status.UptimeSeconds)
	data.Online = "离线"
	data.OnlineLabel = "offline"
	if status.OneBotConnected {
		data.Online = "在线"
		data.OnlineLabel = "online"
	}
	data.CPUUsage = "—"
	if status.LogicalCores > 0 {
		data.CPUUsage = fmt.Sprintf("%.0f%%", status.CPUUsagePercent)
		data.CPUBar = stateLevel(status.CPUUsagePercent)
		model := strings.TrimSpace(status.CPUModel)
		if model == "" {
			model = "未知处理器"
		}
		data.CPUDetail = fmt.Sprintf("%s · %d 核 / %d 活跃", formatCPUModel(model), status.LogicalCores, status.ActiveCores)
	}
	data.MemUsage = "—"
	if status.MemTotalBytes > 0 {
		percent := float64(status.MemUsedBytes) / float64(status.MemTotalBytes) * 100
		data.MemUsage = fmt.Sprintf("%.0f%%", percent)
		data.MemBar = stateLevel(percent)
		data.MemDetail = fmt.Sprintf("%s 已用 / %s 总 · 音无 %s", stateBytes(status.MemUsedBytes), stateBytes(status.MemTotalBytes), stateBytes(status.ProcessRSSBytes))
	}
	data.EventLine = fmt.Sprintf("分发 %d", status.DeliveredTotal)
	data.EventDetail = fmt.Sprintf("消息 %d · 丢弃 %d", status.MessagesTotal, status.DroppedTotal)
	data.PluginLine = fmt.Sprintf("%d", status.RunningPlugins)
	data.PluginDetail = fmt.Sprintf("断连 %d · 连接 %d", status.OneBotDisconnectTotal, status.OneBotConnectTotal)

	data.HasCores = len(status.PerCorePercent) > 0
	data.GridCols = stateGridColumns(len(status.PerCorePercent))
	switch data.GridCols {
	case 4:
		data.GridClass = "grid-4"
	case 8:
		data.GridClass = "grid-8"
	case 10:
		data.GridClass = "grid-10"
	}
	for index, percent := range status.PerCorePercent {
		data.Cores = append(data.Cores, stateCore{
			Index: index,
			Level: stateLevel(percent),
			Text:  fmt.Sprintf("%.0f", percent),
		})
	}
	// Six cells keep the 2x3 grid symmetric. Windows has no POSIX loadavg, so
	// the fifth cell reports the process working set there instead of an empty
	// "负载 —" (ADR 0026 §4).
	loadCell := stateKV{Label: "负载", Value: stateLoadAvg(status.LoadAvg)}
	if len(status.LoadAvg) == 0 {
		loadCell = stateKV{Label: "进程常驻", Value: stateBytes(status.ProcessRSSBytes)}
	}
	data.Runtime = []stateKV{
		{Label: "Go", Value: status.GoVersion + " · " + status.OS + "/" + status.Arch},
		{Label: "堆内存", Value: fmt.Sprintf("%s / %s", stateBytes(status.HeapAllocBytes), stateBytes(status.HeapSysBytes))},
		{Label: "协程", Value: fmt.Sprintf("%d", status.Goroutines)},
		{Label: "GC", Value: fmt.Sprintf("%d 次", status.NumGC)},
		loadCell,
		{Label: "内存空闲", Value: stateBytes(status.MemFreeBytes)},
	}
	// The top overview already shows "断连 X · 连接 Y" in both versions, so the
	// fourth pro cell spends its space on the event composition instead of
	// repeating the connection counters (ADR 0026 §4).
	nonMessages := uint64(0)
	if status.DeliveredTotal >= status.MessagesTotal {
		nonMessages = status.DeliveredTotal - status.MessagesTotal
	}
	data.Ops = []stateKV{
		{Label: "队列", Value: fmt.Sprintf("%d", status.QueueDepth)},
		{Label: "渲染", Value: fmt.Sprintf("请求 %d · 失败 %d · 兜底 %d", status.RenderRequestsTotal, status.RenderFailuresTotal, status.RenderFallbacksTotal)},
		{Label: "触发", Value: fmt.Sprintf("%d · 失败 %d", status.TriggeredTotal, status.FailedTotal)},
		{Label: "事件构成", Value: fmt.Sprintf("消息 %d · 其他 %d", status.MessagesTotal, nonMessages)},
	}
	top := append([]StatePluginStat(nil), status.TopPlugins...)
	sort.Slice(top, func(i, j int) bool {
		if top[i].Count != top[j].Count {
			return top[i].Count > top[j].Count
		}
		return top[i].ID < top[j].ID
	})
	if len(top) > 5 {
		top = top[:5]
	}
	peak := uint64(0)
	for _, item := range top {
		if item.Count > peak {
			peak = item.Count
		}
	}
	for _, item := range top {
		percent := 0
		if peak > 0 {
			percent = int(math.Round(float64(item.Count) / float64(peak) * 100))
		}
		data.TopPlugins = append(data.TopPlugins, statePluginRow{
			ID:      truncateRunes(item.ID, 24),
			Count:   fmt.Sprintf("%d", item.Count),
			Level:   stateLevel(float64(percent)),
			Percent: percent,
		})
	}
	data.HasTop = len(data.TopPlugins) > 0
}

// stateLevel maps a 0..100 percentage to a discrete CSS level, so the template
// never needs an inline style attribute (ADR 0026 §4).
func stateLevel(percent float64) int {
	if percent <= 0 {
		return 0
	}
	level := int(math.Round(percent / 10))
	if level < 1 {
		level = 1
	}
	if level > 10 {
		level = 10
	}
	return level
}

func stateGridColumns(cores int) int {
	switch {
	case cores <= 0:
		return 0
	case cores <= 8:
		return 4
	case cores <= 16:
		return 8
	case cores <= 32:
		return 8
	default:
		return 10
	}
}

func stateDuration(seconds float64) string {
	if seconds <= 0 {
		return "—"
	}
	total := int64(seconds)
	days := total / 86400
	hours := (total % 86400) / 3600
	minutes := (total % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%d 小时 %d 分", hours, minutes)
	}
	return fmt.Sprintf("%d 分", minutes)
}

func stateBytes(value uint64) string {
	const (
		mib = 1024 * 1024
		gib = 1024 * mib
	)
	switch {
	case value >= gib:
		return fmt.Sprintf("%.1f GiB", float64(value)/gib)
	case value >= mib:
		return fmt.Sprintf("%.0f MiB", float64(value)/mib)
	default:
		return fmt.Sprintf("%d KiB", value/1024)
	}
}

// formatCPUModel strips the vendor noise that pushes a model name past the
// display budget: "(R)"/"(TM)"/"(C)", the trailing generic " Processor" and any
// doubled whitespace. The remaining string keeps its tail identifier, so
// "13th Gen Intel(R) Core(TM) i9-13980HX" becomes
// "13th Gen Intel Core i9-13980HX" instead of losing the i9-13980HX suffix.
func formatCPUModel(raw string) string {
	cleaned := raw
	for _, mark := range []string{"(R)", "(TM)", "(C)", "(r)", "(tm)", "(c)"} {
		cleaned = strings.ReplaceAll(cleaned, mark, " ")
	}
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	cleaned = strings.TrimSpace(cleaned)
	if strings.HasSuffix(cleaned, " Processor") {
		cleaned = strings.TrimSpace(strings.TrimSuffix(cleaned, " Processor"))
	}
	return truncateRunes(cleaned, 36)
}

func stateLoadAvg(values []float64) string {
	if len(values) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, fmt.Sprintf("%.2f", value))
	}
	return strings.Join(parts, " · ")
}

func stateScene(event *sdk.Event) string {
	if event == nil {
		return "未知会话"
	}
	if event.GroupID > 0 {
		return fmt.Sprintf("群 %d", event.GroupID)
	}
	if event.UserID > 0 {
		return fmt.Sprintf("好友 %d", event.UserID)
	}
	return "未知会话"
}

func stateMembers(members []sdk.GroupMemberInfo, limit int) []stateMember {
	sorted := append([]sdk.GroupMemberInfo(nil), members...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].UserID < sorted[j].UserID })
	if limit > 0 && len(sorted) > limit {
		sorted = sorted[:limit]
	}
	out := make([]stateMember, 0, len(sorted))
	for _, member := range sorted {
		name := member.Card
		if name == "" {
			name = member.Nickname
		}
		if name == "" {
			name = "未命名"
		}
		out = append(out, stateMember{Name: truncateRunes(name, 18), ID: fmt.Sprintf("%d", member.UserID)})
	}
	return out
}

// stateCardHeight keeps the render viewport ahead of the content. The numbers
// were measured from the real template in Chromium at 760 px: a single member
// row is 463 px, each further row adds 36 px, the empty-state note is 469 px,
// the pro card adds 271 px for its own header blocks, 47 px per per-core grid
// row plus 31 px, and 24 px per trigger row plus 40 px. A 12 px margin is kept
// so a slightly taller font never clips the footer.
func stateCardHeight(data stateCardData) int {
	members := 469
	if rows := (len(data.Members) + 1) / 2; rows > 0 {
		members = 428 + 36*rows
	}
	height := members
	if data.Pro {
		height = 271 + members
		if data.HasCores && data.GridCols > 0 {
			gridRows := (len(data.Cores) + data.GridCols - 1) / data.GridCols
			height += 47*gridRows + 31
		}
		if data.HasTop {
			height += 24*len(data.TopPlugins) + 40
		}
	}
	height += 12
	if height < 320 {
		height = 320
	}
	if height > 1500 {
		height = 1500
	}
	return height
}

// stateValueWithDetail keeps the text fallback tidy when a block is unknown:
// the parentheses only appear when there is a detail to put in them.
func stateValueWithDetail(value, detail string) string {
	if strings.TrimSpace(detail) == "" {
		return value
	}
	return fmt.Sprintf("%s（%s）", value, detail)
}

func stateFallback(data stateCardData) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s", data.Title)
	if data.Pro {
		b.WriteString(" · PRO")
	}
	fmt.Fprintf(&b, "\n账号：%s（%s）\n会话：%s\n在线：%s · 运行 %s\n时间：%s",
		data.Account, data.Nickname, data.Scene, data.Online, data.Uptime, data.Time)
	fmt.Fprintf(&b, "\nCPU：%s\n内存：%s", stateValueWithDetail(data.CPUUsage, data.CPUDetail), stateValueWithDetail(data.MemUsage, data.MemDetail))
	fmt.Fprintf(&b, "\n%s（%s）\n运行插件：%s（%s）\n成员：%s", data.EventLine, data.EventDetail, data.PluginLine, data.PluginDetail, data.MemberCount)
	if data.Pro {
		if data.HasCores {
			b.WriteString("\n每核占用：")
			for _, core := range data.Cores {
				fmt.Fprintf(&b, " #%d %s%%", core.Index, core.Text)
			}
		}
		b.WriteString("\n运行态：")
		for _, item := range data.Runtime {
			fmt.Fprintf(&b, "\n· %s：%s", item.Label, item.Value)
		}
		b.WriteString("\n链路：")
		for _, item := range data.Ops {
			fmt.Fprintf(&b, "\n· %s：%s", item.Label, item.Value)
		}
		if data.HasTop {
			b.WriteString("\nTop 插件触发：")
			for _, item := range data.TopPlugins {
				fmt.Fprintf(&b, "\n· %s：%s 次", item.ID, item.Count)
			}
		}
	}
	if len(data.Members) > 0 {
		b.WriteString("\n成员快照：")
		for _, member := range data.Members {
			fmt.Fprintf(&b, "\n· %s（%s）", member.Name, member.ID)
		}
	}
	return b.String()
}
