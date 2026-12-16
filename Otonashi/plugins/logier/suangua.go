package logier

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// SuanGuaPluginID is the stable identifier of the hexagram casting plugin.
	SuanGuaPluginID = "logier.suangua"
	// SuanGuaVersion is the plugin version reported by Descriptor.
	SuanGuaVersion = "0.1.0"
	// SuanGuaPriority runs after logier.marry (33) and before bench (50).
	SuanGuaPriority = 34

	suanGuaDateLayout = "2006-01-02"

	// suanGuaCASAttempts bounds the compare-and-swap retries; the local lock only
	// removes same-process contention.
	suanGuaCASAttempts = 16

	suanGuaUnavailableText = "卦象记录暂时不可用，请稍后重试。"

	// suanGuaMaxQuestionRunes bounds the question shown on the card and in the
	// text fallback. The original interpolated the whole remainder of the
	// message; long input could push the footer out of the screenshot. The
	// question is never persisted.
	suanGuaMaxQuestionRunes = 120

	suanGuaFirstStatus     = "今日首卦"
	suanGuaReuseStatus     = "今日已算卦，卦象保持不变"
	suanGuaRedrawnStatus   = "异象骤生，卦象重新推演"
	suanGuaExhaustedStatus = "今日已悔过卦，卦象保持不变"
)

// suanGuaData is the complete 64-hexagram table copied verbatim from the
// legacy plugin's data/suangua.json (see docs/logier-source-comparison-2026-11-16.md).
// It is embedded so the plugin never reads the original plugin directory or an
// absolute path at runtime.
//
//go:embed assets/suangua.json
var suanGuaData []byte

// suanGuaCommandPattern strips all four command prefixes from the user text.
// The legacy implementation only stripped the two draw prefixes, so the redraw
// command leaked into "心中所念"; this plugin strips all four deliberately.
var suanGuaCommandPattern = regexp.MustCompile(`^#?(算一卦|算卦|悔卦|逆天改命)`)

// The two legacy rule patterns, verbatim. Both accept any suffix after the
// command. They are Go regexps: unlike JavaScript's `$`, Go's `$` does not
// match before a trailing newline, so "算卦\n" is not a hit here (see
// TestSuanGuaRuleNewlineSemanticsDiffersFromJavaScript).
const (
	suanGuaDrawPattern   = `^#?(算一卦|算卦).*$`
	suanGuaRedrawPattern = `^#?(悔卦|逆天改命).*$`
)

// SuanGuaOptions injects the clock and randomness. Zero values use time.Now and
// the concurrency-safe math/rand global source, so production needs no wiring
// while tests can pin both.
type SuanGuaOptions struct {
	// Now returns the clock used for the "today" boundary. Default time.Now.
	Now func() time.Time
	// Rand returns a value in [0, n). Out-of-range values are normalised
	// instead of trusted. Default rand.Intn.
	Rand func(n int) int
}

// suanGua is one entry of the offline table. JSON keys keep the legacy names
// (Poetry is capitalised in the original data file).
type suanGua struct {
	GuaChi      string `json:"guachi"`
	Name        string `json:"name"`
	Poetry      string `json:"Poetry"`
	Description string `json:"description"`
	GuaYao      string `json:"guayao"`
}

// loadSuanGuaPool decodes the embedded table and rejects an unusable resource.
// The data ships with the binary and is guarded by tests, so a parse failure is
// a build defect rather than a deployment condition.
func loadSuanGuaPool() []suanGua {
	var pool []suanGua
	if err := json.Unmarshal(suanGuaData, &pool); err != nil {
		panic(fmt.Sprintf("logier.suangua: decode embedded table: %v", err))
	}
	if len(pool) != 64 {
		panic(fmt.Sprintf("logier.suangua: embedded table has %d entries, want 64", len(pool)))
	}
	for index, gua := range pool {
		if strings.TrimSpace(gua.GuaChi) == "" || strings.TrimSpace(gua.Name) == "" ||
			strings.TrimSpace(gua.GuaYao) == "" || strings.TrimSpace(gua.Poetry) == "" ||
			strings.TrimSpace(gua.Description) == "" {
			panic(fmt.Sprintf("logier.suangua: entry %d is incomplete", index))
		}
	}
	return pool
}

// NewSuanGua creates the hexagram casting plugin.
func NewSuanGua(opts SuanGuaOptions) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	random := opts.Rand
	if random == nil {
		random = rand.Intn
	}
	return &suanGuaPlugin{now: now, random: random, guas: loadSuanGuaPool(), card: suanGuaCardHTML()}
}

type suanGuaPlugin struct {
	now    func() time.Time
	random func(n int) int
	guas   []suanGua
	locks  suanGuaLockSet
	card   *sdk.HTMLTemplate
}

// suanGuaLockSet serialises one account+user state transition without
// serialising unrelated users. Entries are reference counted and removed after
// the last waiter leaves, so the key set cannot grow for the process lifetime.
type suanGuaLockSet struct {
	mu      sync.Mutex
	entries map[string]*suanGuaLockEntry
}

type suanGuaLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (s *suanGuaLockSet) lock(key string) func() {
	s.mu.Lock()
	if s.entries == nil {
		s.entries = make(map[string]*suanGuaLockEntry)
	}
	entry := s.entries[key]
	if entry == nil {
		entry = &suanGuaLockEntry{}
		s.entries[key] = entry
	}
	entry.refs++
	s.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.entries, key)
		}
		s.mu.Unlock()
	}
}

// Descriptor identifies the plugin and limits it to message events.
func (p *suanGuaPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           SuanGuaPluginID,
		Version:      SuanGuaVersion,
		Priority:     SuanGuaPriority,
		Description:  "算卦与悔卦",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// Register installs the draw and redraw rules. The patterns are the legacy ones
// verbatim: the draw rule accepts any suffix after 算一卦/算卦, and the redraw
// rule accepts any suffix after 悔卦/逆天改命.
func (p *suanGuaPlugin) Register(router sdk.Router) error {
	for _, rule := range []struct {
		id          string
		pattern     string
		description string
		redraw      bool
	}{
		{"logier.suangua.draw", suanGuaDrawPattern, "算一卦，生成卦象卡片", false},
		{"logier.suangua.redraw", suanGuaRedrawPattern, "悔卦重算（每日一次）", true},
	} {
		rule := rule
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			return p.handle(ctx, c, rule.redraw)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (p *suanGuaPlugin) Start(context.Context) error { return nil }

func (p *suanGuaPlugin) Stop(context.Context) error { return nil }

// suanGuaRecord is the persisted state of one account+user pair. Index points
// into the embedded table so the stored record stays small and the card can be
// rebuilt without persisting the whole hexagram object the legacy plugin kept.
type suanGuaRecord struct {
	Date    string `json:"date"`
	Index   int    `json:"index"`
	Redrawn bool   `json:"re_drawn"`
}

func suanGuaKey(accountID, userID int64) string {
	return fmt.Sprintf("suangua:%d:%d", accountID, userID)
}

var errSuanGuaConflict = errors.New("logier.suangua: record update conflict")

func (p *suanGuaPlugin) handle(ctx context.Context, c *sdk.Context, redraw bool) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !suanGuaEnabled(c.Config) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, suanGuaUnavailableText)
	}
	data, err := p.apply(ctx, c, redraw)
	if err != nil {
		return p.replyText(ctx, c, suanGuaUnavailableText)
	}
	return p.replyCard(ctx, c, data)
}

// apply protects the complete read-check-draw-save transition. The draw count
// and the write count are part of the contract:
//
//   - first-ever redraw consumes the daily budget and draws exactly once (the
//     legacy code drew twice and kept the second result);
//   - a redraw on a later date is the legacy "new day" branch and does not
//     consume the budget;
//   - a same-day reuse neither draws nor writes (the legacy code rewrote the
//     identical record).
//
// A redraw never excludes the current hexagram: the legacy pool is sampled as a
// whole, so the same hexagram may legitimately return twice.
func (p *suanGuaPlugin) apply(ctx context.Context, c *sdk.Context, redraw bool) (suanGuaCardData, error) {
	key := suanGuaKey(c.Runtime.AccountID, c.Event.UserID)
	unlock := p.locks.lock(key)
	defer unlock()

	today := p.now().Format(suanGuaDateLayout)
	for attempt := 0; attempt < suanGuaCASAttempts; attempt++ {
		record, raw, found, err := p.loadRecord(ctx, c.Store, key)
		if err != nil {
			return suanGuaCardData{}, err
		}

		status := ""
		next := record
		write := false
		switch {
		case redraw && !found:
			// No usable history, including a corrupt record: the legacy path
			// created a placeholder for today and immediately consumed the redraw
			// budget. One draw replaces its two.
			next = suanGuaRecord{Date: today, Index: p.pick(), Redrawn: true}
			status = suanGuaRedrawnStatus
			write = true
		case redraw && record.Date != today:
			// Cross-day redraw follows the legacy new-day branch: a fresh reading
			// with the redraw budget untouched.
			next = suanGuaRecord{Date: today, Index: p.pick()}
			status = suanGuaFirstStatus
			write = true
		case redraw && record.Redrawn:
			status = suanGuaExhaustedStatus
		case redraw:
			next.Index = p.pick()
			next.Redrawn = true
			status = suanGuaRedrawnStatus
			write = true
		case found && record.Date == today:
			status = suanGuaReuseStatus
		default:
			next = suanGuaRecord{Date: today, Index: p.pick()}
			status = suanGuaFirstStatus
			write = true
		}
		if !write {
			return p.cardData(c.Event, today, record, status), nil
		}
		encoded, err := json.Marshal(next)
		if err != nil {
			return suanGuaCardData{}, err
		}
		swapped, err := c.Store.CompareAndSwap(ctx, key, raw, encoded, 0)
		if err != nil {
			return suanGuaCardData{}, err
		}
		if !swapped {
			// Re-read and re-decide: another writer may already hold today's
			// record (and its redraw budget).
			continue
		}
		return p.cardData(c.Event, today, next, status), nil
	}
	return suanGuaCardData{}, errSuanGuaConflict
}

// loadRecord treats an absent key or an unusable record as "no history". A
// corrupt record is therefore replaced by the next successful transition
// instead of blocking the command forever. Storage failures stay distinct so
// the caller can answer with the friendly message.
// loadRecord returns the decoded record plus the raw bytes a compare-and-swap
// must expect: nil when the key is absent, the stored bytes when a value
// exists but is unusable (corrupt, empty date or an out-of-range index). A
// corrupt value still occupies the key, so treating it as nil would make every
// swap fail forever (AGENTS.md §2).
func (p *suanGuaPlugin) loadRecord(ctx context.Context, store sdk.KVStore, key string) (suanGuaRecord, []byte, bool, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return suanGuaRecord{}, nil, false, nil
	}
	if err != nil {
		return suanGuaRecord{}, nil, false, err
	}
	var record suanGuaRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return suanGuaRecord{}, raw, false, nil
	}
	if record.Date == "" || record.Index < 0 || record.Index >= len(p.guas) {
		return suanGuaRecord{}, raw, false, nil
	}
	return record, raw, true, nil
}

// pick draws one index from the whole pool. It deliberately takes no exclude
// argument: the legacy redraw can return the same hexagram and Go preserves
// that rather than borrowing the fortune plugin's different-sign rule.
func (p *suanGuaPlugin) pick() int {
	n := len(p.guas)
	index := p.random(n)
	index %= n
	if index < 0 {
		index += n
	}
	return index
}

func (p *suanGuaPlugin) guaAt(index int) suanGua {
	if index < 0 || index >= len(p.guas) {
		return p.guas[0]
	}
	return p.guas[index]
}

type suanGuaCardData struct {
	Requester     string
	Question      string
	HasQuestion   bool
	QuestionClass string
	GuaChi        string
	GuaName       string
	GuaYao        string
	Poetry        string
	Description   string
	Date          string
	Status        string
	BrandCSS      template.CSS
	BrandFooter   template.HTML
}

func (p *suanGuaPlugin) cardData(evt *sdk.Event, today string, record suanGuaRecord, status string) suanGuaCardData {
	gua := p.guaAt(record.Index)
	question := suanGuaQuestion(evt)
	questionClass := ""
	switch runes := []rune(question); {
	case len(runes) > 60:
		questionClass = "question-long"
	case len(runes) > 24:
		questionClass = "question-medium"
	}
	return suanGuaCardData{
		Requester:     suanGuaRequesterName(evt),
		Question:      question,
		HasQuestion:   question != "",
		QuestionClass: questionClass,
		GuaChi:        gua.GuaChi,
		GuaName:       gua.Name,
		GuaYao:        gua.GuaYao,
		Poetry:        gua.Poetry,
		Description:   gua.Description,
		Date:          today,
		Status:        status,
		BrandCSS:      template.CSS(pluginkit.BrandWatermarkCSS),
		BrandFooter:   template.HTML(pluginkit.BrandWatermarkHTML()),
	}
}

func suanGuaRequesterName(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	if name := strings.TrimSpace(evt.Sender.Card); name != "" {
		return name
	}
	if name := strings.TrimSpace(evt.Sender.Nickname); name != "" {
		return name
	}
	return strconv.FormatInt(evt.UserID, 10)
}

// suanGuaQuestion joins the text segments, removes one of the four command
// prefixes, and truncates to suanGuaMaxQuestionRunes. The question is display
// data only and is never written to the store.
func suanGuaQuestion(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range evt.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	text := strings.TrimSpace(builder.String())
	if loc := suanGuaCommandPattern.FindStringIndex(text); loc != nil && loc[0] == 0 {
		text = strings.TrimSpace(text[loc[1]:])
	}
	runes := []rune(text)
	if len(runes) > suanGuaMaxQuestionRunes {
		return string(runes[:suanGuaMaxQuestionRunes]) + "…"
	}
	return text
}

func (p *suanGuaPlugin) replyCard(ctx context.Context, c *sdk.Context, data suanGuaCardData) (sdk.Result, error) {
	html, err := p.card.Render(data)
	if err != nil {
		return p.replyText(ctx, c, suanGuaText(data, ""))
	}
	// 560x900 CSS px: the longest embedded description is 102 runes, the
	// longest gua has six lines, the poem has four, and the question is capped
	// at 120 runes. 2x captures a 1120x1800 PNG, well below the 8 MiB budget.
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML:    html,
		Options: sdk.RenderOptions{Width: 560, Height: 900, DeviceScaleFactor: 2, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready"},
	})
	if outcome.Image != nil {
		_, err := c.Reply(ctx, cardSegments(c.Event, sdk.ImagePNG(outcome.Image.Data))...)
		return sdk.Stop, err
	}
	return p.replyText(ctx, c, suanGuaText(data, outcome.Text))
}

func (p *suanGuaPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, cardSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

// suanGuaText is the complete readable result used when rendering is
// unavailable or over the 8 MiB image budget. It repeats every card field.
func suanGuaText(data suanGuaCardData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【算一卦】%s 心中所念", data.Requester)
	if data.HasQuestion {
		fmt.Fprintf(&builder, "“%s”", data.Question)
	} else {
		builder.WriteString("未言明所问，以心起卦")
	}
	builder.WriteString("\n")
	fmt.Fprintf(&builder, "卦象：%s %s\n", data.GuaChi, data.GuaName)
	fmt.Fprintf(&builder, "%s\n", data.GuaYao)
	fmt.Fprintf(&builder, "诗词：\n%s\n", data.Poetry)
	fmt.Fprintf(&builder, "解释：%s\n", data.Description)
	fmt.Fprintf(&builder, "日期：%s\n", data.Date)
	fmt.Fprintf(&builder, "状态：%s", data.Status)
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "\n（%s）", trimmed)
	}
	return builder.String()
}

func suanGuaEnabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}
