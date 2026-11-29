package stats

import (
	"context"
	"strings"
	"unicode/utf8"
)

// Window selects one time bucket maintained by the core collector.
type Window string

const (
	// WindowTotal is the all-time bucket. It never expires.
	WindowTotal Window = "total"
	// WindowMonth is the current calendar month.
	WindowMonth Window = "month"
	// WindowDay is the current calendar day.
	WindowDay Window = "day"
)

// ParseWindow accepts the stable keys and the Chinese aliases users type after
// "#指令排行". An unknown value is rejected so the caller can keep its default.
func ParseWindow(value string) (Window, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "总", "累计", "全部", "total", "all":
		return WindowTotal, true
	case "月", "本月", "month":
		return WindowMonth, true
	case "日", "今日", "今天", "day", "today":
		return WindowDay, true
	default:
		return "", false
	}
}

// Label is the short Chinese caption used on cards and in text fallbacks.
func (w Window) Label() string {
	switch w {
	case WindowTotal:
		return "累计"
	case WindowMonth:
		return "本月"
	default:
		return "今日"
	}
}

// Stage records where the counter was observed.
type Stage string

const (
	// StageRule is an ordinary rule hit.
	StageRule Stage = "rule"
	// StageAccept is an accept hook that claimed the event.
	StageAccept Stage = "accept"
	// StageSession is a session continuation that finished the interaction.
	StageSession Stage = "session"
)

// Entry is one counted rule or hook with its raw dispatch metadata.
type Entry struct {
	PluginID    string
	PluginName  string
	RuleID      string
	Stage       Stage
	Description string
	Count       uint64
}

// DisplayName prefers the rule description, then the known friendly map, then a
// readable derivation of the rule id. Hook stages get fixed Chinese names.
func (e Entry) DisplayName() string {
	if name := strings.TrimSpace(e.Description); name != "" {
		return name
	}
	switch e.Stage {
	case StageAccept:
		return "卡片 / 链接接管"
	case StageSession:
		return "会话续接"
	}
	if name, ok := fallbackRuleNames[e.RuleID]; ok {
		return name
	}
	tail := strings.TrimPrefix(e.RuleID, e.PluginID)
	tail = strings.TrimPrefix(tail, ".")
	if tail == "" {
		return e.PluginID
	}
	return strings.NewReplacer(".", " · ", "_", " ").Replace(tail)
}

// DisplayPlugin prefers a short plugin description over the raw id so the card
// stays readable without a second lookup table.
func (e Entry) DisplayPlugin() string {
	name := strings.TrimSpace(e.PluginName)
	if name != "" && utf8.RuneCountInString(name) <= 10 {
		return name
	}
	return e.PluginID
}

// fallbackRuleNames covers the common built-ins whose rules carry no help
// description. It is deliberately small: an unknown rule keeps its readable id.
var fallbackRuleNames = map[string]string{
	"builtin.system.status": "系统状态",
	"builtin.system.help":   "帮助菜单",
	"builtin.debug.note":    "调试回声",
	"rconsole":              "R 插件入口",
	"webpage.auto.url":      "网页自动解析",
	"webpage.github.link":   "GitHub 预览",
}

// Scope selects one bucket. GroupID==0 reads the global bucket.
type Scope struct {
	AccountID int64
	GroupID   int64
}

// Group reports whether the scope is a group bucket.
func (s Scope) Group() bool { return s.GroupID > 0 }

// Snapshot is one merged read: the cumulative bucket, the requested window and
// every entry of that window sorted by count.
type Snapshot struct {
	Window      Window
	Total       uint64
	WindowCount uint64
	Entries     []Entry
	Max         uint64
}

// ActiveRules is the number of distinct counted entries in the window.
func (s Snapshot) ActiveRules() int { return len(s.Entries) }

// ActivePlugins is the number of distinct plugins in the window.
func (s Snapshot) ActivePlugins() int {
	seen := make(map[string]struct{}, len(s.Entries))
	for _, entry := range s.Entries {
		seen[entry.PluginID] = struct{}{}
	}
	return len(seen)
}

// Overview holds process-wide diagnostics. It is never grouped per chat.
type Overview struct {
	Failed   uint64
	Denied   uint64
	Cooldown uint64
	Plugins  int
}

// Provider is the read-only query surface injected by the core. Implementations
// must be safe for concurrent use and must return Snapshot.Entries sorted by
// count desc, then plugin and rule id, so two processes render the same ranking
// for equal counts.
type Provider interface {
	// Snapshot returns the merged (persisted + pending) view of one scope.
	Snapshot(ctx context.Context, window Window, scope Scope) (Snapshot, error)
	// Overview returns the in-memory diagnostic counters without any IO.
	Overview() Overview
}
