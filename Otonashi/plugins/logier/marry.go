package logier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// MarryPluginID is the stable identifier of the daily wife plugin.
	MarryPluginID = "logier.marry"
	// MarryVersion is the plugin version reported by Descriptor.
	MarryVersion = "0.1.0"
	// MarryPriority runs after logier.sign (32) and before bench (50).
	MarryPriority = 33

	marryDateLayout = "2006-01-02"

	marryPrivateText          = "今日老婆只能在群里使用哦~"
	marryNoCandidateText      = "群里暂时没有可抽取的成员，晚点再试试吧。"
	marryQueryUnavailableText = "群成员列表暂时不可用，请稍后重试。"
	marryUnavailableText      = "今日老婆记录暂时不可用，请稍后重试。"

	marryFirstStatus = "今日新婚"
	marryReuseStatus = "今天已经迎娶过了"
)

// marryCASAttempts bounds the compare-and-swap retries; the local lock only
// removes same-process contention, never the cross-process race.
const marryCASAttempts = 16

var (
	errMarryNoCandidates = errors.New("logier.marry: no eligible group members")
	errMarryMemberQuery  = errors.New("logier.marry: group member query failed")
	errMarryConflict     = errors.New("logier.marry: record update conflict")
)

// MarryOptions injects the clock and randomness. Zero values use time.Now and
// the concurrency-safe math/rand global source, so production needs no wiring
// while tests can pin both.
type MarryOptions struct {
	// Now returns the clock used for the "today" boundary. Default time.Now.
	Now func() time.Time
	// Rand returns a value in [0, n). Out-of-range values are normalised
	// instead of trusted. Default rand.Intn.
	Rand func(n int) int
}

// builtinMarryVerses is the offline blessing pool. It carries no network
// reference, so a card never depends on a remote quote service.
func builtinMarryVerses() []string {
	return []string{
		"百年推甲子，福地在春申",
		"红毹拥出态娇妍，璧合珠联看并肩",
		"锦堂此夜春如海，瑞兆其昌五世绵",
		"喜溢重门迎凤侣，光增陋室迓宾车",
		"花好月圆庆佳期，鸟语芬芳喜事添",
		"蓬门且喜来珠履，侣伴从今到白头",
		"志同道合好伴侣，情深谊长新家庭",
		"连理枝头喜鹊闹，才子佳人信天缘",
		"百年恩爱双心结，千里姻缘一线牵",
		"琴韵谱成同梦语，灯花笑对含羞人",
		"佳偶天成心相印，百年好合乐无边",
		"百年修得同船渡，千年修得共枕眠",
	}
}

// NewMarry creates the daily wife plugin.
func NewMarry(opts MarryOptions) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	random := opts.Rand
	if random == nil {
		random = rand.Intn
	}
	return &marryPlugin{now: now, random: random, verses: builtinMarryVerses(), card: marryCardHTML()}
}

type marryPlugin struct {
	now    func() time.Time
	random func(n int) int
	verses []string
	locks  keyedLockSet
	card   *sdk.HTMLTemplate
}

// Descriptor identifies the plugin and limits it to message events.
func (p *marryPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           MarryPluginID,
		Version:      MarryVersion,
		Priority:     MarryPriority,
		Description:  "今日老婆",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// Register installs the single daily wife rule. The original command accepts
// an optional leading # or / and the aliases 今日老婆 / marry.
func (p *marryPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "logier.marry.daily", Event: "message", Pattern: `^(#|/)?(今日老婆|marry)$`, Description: "抽取今日老婆卡片"}, p.handle)
}

func (p *marryPlugin) Start(context.Context) error { return nil }

func (p *marryPlugin) Stop(context.Context) error { return nil }

// marryRecord is the persisted state of one account+group+requester tuple. It
// stores only the snapshot the card needs (display name, member id, verse
// index); the group member list is not persisted.
type marryRecord struct {
	Date       string `json:"date"`
	MemberID   int64  `json:"member_id"`
	MemberName string `json:"member_name"`
	Verse      int    `json:"verse"`
}

func marryKey(accountID, groupID, userID int64) string {
	return fmt.Sprintf("marry:%d:%d:%d", accountID, groupID, userID)
}

func (p *marryPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !marryEnabled(c.Config) {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, marryPrivateText)
	}
	if c.Store == nil {
		return p.replyText(ctx, c, marryUnavailableText)
	}

	today := p.now().Format(marryDateLayout)
	data, err := p.apply(ctx, c, today)
	if err != nil {
		switch {
		case errors.Is(err, errMarryNoCandidates):
			return p.replyText(ctx, c, marryNoCandidateText)
		case errors.Is(err, errMarryMemberQuery):
			return p.replyText(ctx, c, marryQueryUnavailableText)
		default:
			return p.replyText(ctx, c, marryUnavailableText)
		}
	}
	return p.replyCard(ctx, c, data)
}

// apply protects the complete read-check-sample-write transition with one
// per-key lock and returns all card fields before the caller renders or sends.
// A same-day record is reused without querying the group member list, which is
// the deliberate improvement over the Node original (it always queried the
// member map before checking the stored date).
func (p *marryPlugin) apply(ctx context.Context, c *sdk.Context, today string) (marryCardData, error) {
	key := marryKey(c.Runtime.AccountID, c.Event.GroupID, c.Event.UserID)
	unlock := p.locks.lock(key)
	defer unlock()

	record, raw, found, err := p.loadRecord(ctx, c.Store, key)
	if err != nil {
		return marryCardData{}, err
	}
	if found && record.Date == today && validMarryRecord(record) {
		return p.cardData(c.Event, today, record, true), nil
	}

	members, err := p.listMembers(ctx, c)
	if err != nil {
		return marryCardData{}, fmt.Errorf("%w: %v", errMarryMemberQuery, err)
	}
	candidate, ok := p.pickCandidate(members, c.Event.SelfID, c.Event.UserID)
	if !ok {
		return marryCardData{}, errMarryNoCandidates
	}
	record = marryRecord{
		Date:       today,
		MemberID:   candidate.ID,
		MemberName: candidate.Name,
		Verse:      p.pickVerse(),
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return marryCardData{}, err
	}
	for attempt := 0; attempt < marryCASAttempts; attempt++ {
		swapped, err := c.Store.CompareAndSwap(ctx, key, raw, encoded, 0)
		if err != nil {
			return marryCardData{}, err
		}
		if swapped {
			return p.cardData(c.Event, today, record, false), nil
		}
		// Someone else wrote first: reuse today's valid record if that is what
		// landed, otherwise retry against the newest bytes.
		latest, latestRaw, latestFound, err := p.loadRecord(ctx, c.Store, key)
		if err != nil {
			return marryCardData{}, err
		}
		if latestFound && latest.Date == today && validMarryRecord(latest) {
			return p.cardData(c.Event, today, latest, true), nil
		}
		raw = latestRaw
	}
	return marryCardData{}, errMarryConflict
}

func (p *marryPlugin) listMembers(ctx context.Context, c *sdk.Context) ([]sdk.GroupMemberInfo, error) {
	lister, ok := c.Query.(sdk.GroupMemberLister)
	if !ok {
		return nil, sdk.ErrQueryUnavailable
	}
	return lister.GetGroupMemberList(ctx, c.Event.GroupID)
}

// loadRecord treats an absent key or undecodable JSON as "no usable record".
// A corrupt record is therefore replaced by the next successful draw instead
// of blocking today's command forever.
// loadRecord returns the decoded record and the raw bytes that a
// compare-and-swap must expect: nil for an absent key, the exact stored bytes
// otherwise (a corrupt value occupies the key even though the caller treats it
// as no usable record) — AGENTS.md §2.
func (p *marryPlugin) loadRecord(ctx context.Context, store sdk.KVStore, key string) (marryRecord, []byte, bool, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return marryRecord{}, nil, false, nil
	}
	if err != nil {
		return marryRecord{}, nil, false, err
	}
	var record marryRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return marryRecord{}, raw, false, nil
	}
	return record, raw, true, nil
}

func validMarryRecord(record marryRecord) bool {
	return record.Date != "" && record.MemberID > 0 && strings.TrimSpace(record.MemberName) != ""
}

type marryCandidate struct {
	ID   int64
	Name string
}

// pickCandidate filters invalid ids, the requester, the bot, and duplicate
// members, then sorts by user id so an injected Rand is deterministic. It
// deliberately does not carry the original hard-coded 2854196310 exclusion.
func (p *marryPlugin) pickCandidate(members []sdk.GroupMemberInfo, selfID, requesterID int64) (marryCandidate, bool) {
	seen := make(map[int64]struct{}, len(members))
	candidates := make([]marryCandidate, 0, len(members))
	for _, member := range members {
		if member.UserID <= 0 || member.UserID == selfID || member.UserID == requesterID {
			continue
		}
		if _, ok := seen[member.UserID]; ok {
			continue
		}
		seen[member.UserID] = struct{}{}
		name := marryMemberName(member)
		if name == "" {
			name = strconv.FormatInt(member.UserID, 10)
		}
		candidates = append(candidates, marryCandidate{ID: member.UserID, Name: name})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	if len(candidates) == 0 {
		return marryCandidate{}, false
	}
	index := p.random(len(candidates))
	index %= len(candidates)
	if index < 0 {
		index += len(candidates)
	}
	return candidates[index], true
}

func marryMemberName(member sdk.GroupMemberInfo) string {
	if card := strings.TrimSpace(member.Card); card != "" {
		return card
	}
	return strings.TrimSpace(member.Nickname)
}

func (p *marryPlugin) pickVerse() int {
	if len(p.verses) == 0 {
		return 0
	}
	index := p.random(len(p.verses))
	index %= len(p.verses)
	if index < 0 {
		index += len(p.verses)
	}
	return index
}

func (p *marryPlugin) verseAt(index int) string {
	if len(p.verses) == 0 {
		return ""
	}
	if index < 0 || index >= len(p.verses) {
		return p.verses[0]
	}
	return p.verses[index]
}

type marryCardData struct {
	Requester   string
	Name        string
	MemberID    string
	Date        string
	Status      string
	Verse       string
	NameClass   string
	BrandCSS    template.CSS
	BrandFooter template.HTML
}

func (p *marryPlugin) cardData(evt *sdk.Event, today string, record marryRecord, reused bool) marryCardData {
	status := marryFirstStatus
	if reused {
		status = marryReuseStatus
	}
	name := record.MemberName
	nameClass := ""
	switch runes := len([]rune(name)); {
	case runes > 30:
		nameClass = "name-xlong"
	case runes > 12:
		nameClass = "name-long"
	}
	return marryCardData{
		Requester:   marryRequesterName(evt),
		Name:        name,
		MemberID:    strconv.FormatInt(record.MemberID, 10),
		Date:        today,
		Status:      status,
		Verse:       p.verseAt(record.Verse),
		NameClass:   nameClass,
		BrandCSS:    template.CSS(pluginkit.BrandWatermarkCSS),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
}

func marryRequesterName(evt *sdk.Event) string {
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

func (p *marryPlugin) replyCard(ctx context.Context, c *sdk.Context, data marryCardData) (sdk.Result, error) {
	html, err := p.card.Render(data)
	if err != nil {
		return p.replyText(ctx, c, marryText(data, ""))
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML:    html,
		Options: sdk.RenderOptions{Width: 480, Height: 640, DeviceScaleFactor: 2, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready"},
	})
	if outcome.Image != nil {
		_, err := c.Reply(ctx, cardSegments(c.Event, sdk.ImagePNG(outcome.Image.Data))...)
		return sdk.Stop, err
	}
	return p.replyText(ctx, c, marryText(data, outcome.Text))
}

func (p *marryPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, cardSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

// marryText is the complete readable result used when rendering is unavailable
// or over the 8 MiB image budget; it repeats every card field instead of a
// shortened apology.
func marryText(data marryCardData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【今日老婆】%s 的今日老婆\n", data.Requester)
	fmt.Fprintf(&builder, "成员：%s\n", data.Name)
	fmt.Fprintf(&builder, "身份：QQ %s\n", data.MemberID)
	fmt.Fprintf(&builder, "日期：%s\n", data.Date)
	fmt.Fprintf(&builder, "状态：%s\n", data.Status)
	fmt.Fprintf(&builder, "寄语：%s", data.Verse)
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "\n（%s）", trimmed)
	}
	return builder.String()
}

func marryEnabled(view sdk.ConfigView) bool {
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
