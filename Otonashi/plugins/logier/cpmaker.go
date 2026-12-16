// Package logier's cpmaker plugin migrates the original CPmaker.js "today's
// CP" command without its remote image API. The Go slice draws one group
// member once per local day, persists that pair in KVStore, and renders a
// self-contained offline card. The original remote image service is not called
// and no avatar, photo, or external stylesheet is used.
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
	// CPMakerPluginID is the stable identifier of the offline daily CP plugin.
	CPMakerPluginID = "logier.cpmaker"
	// CPMakerVersion is the plugin version reported by Descriptor.
	CPMakerVersion = "0.1.0"
	// CPMakerPriority keeps the original CPmaker.js priority.
	CPMakerPriority = 5000

	cpDateLayout   = "2006-01-02"
	cpRecordVer    = 1
	cpFallbackName = "七娃"
	// cpNameRuneLimit is the display bound shared by a fresh draw and a stored
	// snapshot. The original slice capped names at six runes; the same bound
	// must survive a reload of persisted data.
	cpNameRuneLimit = 6

	cpPrivateText          = "今日CP只能在群里使用哦~"
	cpNoCandidateText      = "群里暂时没有可抽取的成员，晚点再试试吧。"
	cpQueryUnavailableText = "群成员列表暂时不可用，请稍后重试。"
	cpUnavailableText      = "今日CP记录暂时不可用，请稍后重试。"

	cpFirstStatus = "今日新配对"
	cpReuseStatus = "今天已经配过了"

	// cpCASAttempts bounds the compare-and-swap retries. A lost swap is a normal
	// race; the loop exists so a busy key cannot livelock forever.
	cpCASAttempts = 16
)

var (
	errCPNoCandidates = errors.New("logier.cpmaker: no eligible group members")
	errCPMemberQuery  = errors.New("logier.cpmaker: group member query failed")
	errCPConflict     = errors.New("logier.cpmaker: record update conflict")
)

// CPMakerOptions injects the clock and randomness. Zero values use time.Now and
// the concurrency-safe math/rand global source.
type CPMakerOptions struct {
	Now  func() time.Time
	Rand func(n int) int
}

// NewCPMaker creates the offline daily CP plugin.
func NewCPMaker(opts CPMakerOptions) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	random := opts.Rand
	if random == nil {
		random = rand.Intn
	}
	return &cpMakerPlugin{now: now, random: random, card: cpCardHTML()}
}

type cpMakerPlugin struct {
	now    func() time.Time
	random func(n int) int
	locks  keyedLockSet
	card   *sdk.HTMLTemplate
}

func (p *cpMakerPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           CPMakerPluginID,
		Version:      CPMakerVersion,
		Priority:     CPMakerPriority,
		Description:  "今日 CP 生成",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

func (p *cpMakerPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID:          "logier.cpmaker.daily",
		Description: "生成今日 CP 卡片（群聊）",
		// The original rule, verbatim: optional #, two case variants each for
		// "today cp" and "cp generate", anchored.
		Event:   "message",
		Pattern: `^#?(今日cp|今日CP|cp生成|CP生成)$`,
	}, p.handle)
}

func (p *cpMakerPlugin) Start(context.Context) error { return nil }

func (p *cpMakerPlugin) Stop(context.Context) error { return nil }

// cpRecord is the persisted snapshot for one account+group+requester tuple.
// version makes a future schema change explicit instead of silently reusing an
// incompatible record. Only the fields the card needs are stored.
type cpRecord struct {
	Version     int    `json:"version"`
	Date        string `json:"date"`
	PartnerID   int64  `json:"partner_id"`
	PartnerName string `json:"partner_name"`
}

func cpKey(accountID, groupID, userID int64) string {
	return fmt.Sprintf("cpmaker:%d:%d:%d", accountID, groupID, userID)
}

func (p *cpMakerPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !cpEnabled(c.Config) {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cpPrivateText)
	}
	if c.Store == nil {
		return p.replyText(ctx, c, cpUnavailableText)
	}

	today := p.now().Format(cpDateLayout)
	data, err := p.apply(ctx, c, today)
	if err != nil {
		switch {
		case errors.Is(err, errCPNoCandidates):
			return p.replyText(ctx, c, cpNoCandidateText)
		case errors.Is(err, errCPMemberQuery):
			return p.replyText(ctx, c, cpQueryUnavailableText)
		default:
			return p.replyText(ctx, c, cpUnavailableText)
		}
	}
	return p.replyCard(ctx, c, data)
}

// apply protects the complete read-check-sample-write transition with one
// per-key lock for same-process contention, and the write itself is a
// compare-and-swap on the raw value read in this attempt. A valid same-day
// record is reused without querying the group member list; the original queried
// the member map before checking the date (AGENTS.md §2).
func (p *cpMakerPlugin) apply(ctx context.Context, c *sdk.Context, today string) (cpCardData, error) {
	key := cpKey(c.Runtime.AccountID, c.Event.GroupID, c.Event.UserID)
	unlock := p.locks.lock(key)
	defer unlock()

	record, raw, found, err := p.loadRecord(ctx, c.Store, key)
	if err != nil {
		return cpCardData{}, err
	}
	if found && record.Date == today && validCPRecord(record) {
		return cpCardDataOf(c.Event, today, record, true), nil
	}

	members, err := p.listMembers(ctx, c)
	if err != nil {
		return cpCardData{}, fmt.Errorf("%w: %v", errCPMemberQuery, err)
	}
	candidate, ok := p.pickCandidate(members, c.Event.GroupID, c.Event.SelfID, c.Event.UserID)
	if !ok {
		return cpCardData{}, errCPNoCandidates
	}
	record = cpRecord{
		Version:     cpRecordVer,
		Date:        today,
		PartnerID:   candidate.ID,
		PartnerName: candidate.Name,
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return cpCardData{}, err
	}
	for attempt := 0; attempt < cpCASAttempts; attempt++ {
		swapped, err := c.Store.CompareAndSwap(ctx, key, raw, encoded, 0)
		if err != nil {
			return cpCardData{}, err
		}
		if swapped {
			return cpCardDataOf(c.Event, today, record, false), nil
		}
		// Somebody else wrote in between. Re-read: a concurrent process may have
		// stored today's valid record already, in which case it is reused instead
		// of overwriting it with a second draw.
		latest, latestRaw, latestFound, err := p.loadRecord(ctx, c.Store, key)
		if err != nil {
			return cpCardData{}, err
		}
		if latestFound && latest.Date == today && validCPRecord(latest) {
			return cpCardDataOf(c.Event, today, latest, true), nil
		}
		raw = latestRaw
	}
	return cpCardData{}, errCPConflict
}

func (p *cpMakerPlugin) listMembers(ctx context.Context, c *sdk.Context) ([]sdk.GroupMemberInfo, error) {
	lister, ok := c.Query.(sdk.GroupMemberLister)
	if !ok {
		return nil, sdk.ErrQueryUnavailable
	}
	return lister.GetGroupMemberList(ctx, c.Event.GroupID)
}

// loadRecord treats an absent key or a record with an unknown version/schema as
// "no usable record", so a corrupt value is replaced by the next successful
// draw instead of blocking today's command forever. The raw bytes are returned
// separately: a missing key must be compared as nil ("must be absent"), while a
// corrupt or stale value must be compared byte-for-byte, otherwise the real
// store would reject every swap (AGENTS.md §2).
func (p *cpMakerPlugin) loadRecord(ctx context.Context, store sdk.KVStore, key string) (cpRecord, []byte, bool, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return cpRecord{}, nil, false, nil
	}
	if err != nil {
		return cpRecord{}, nil, false, err
	}
	var record cpRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return cpRecord{}, raw, false, nil
	}
	if record.Version != cpRecordVer {
		return cpRecord{}, raw, false, nil
	}
	return record, raw, true, nil
}

func validCPRecord(record cpRecord) bool {
	return record.Version == cpRecordVer && record.Date != "" && record.PartnerID > 0 &&
		strings.TrimSpace(record.PartnerName) != ""
}

type cpCandidate struct {
	ID   int64
	Name string
}

// pickCandidate filters invalid ids, members explicitly attributed to another
// group, the requester, the bot, and duplicate members, then sorts by user id
// so an injected Rand is deterministic. A zero GroupID is treated as
// unspecified and accepted. Like the Go daily-wife slice it deliberately does
// not carry the original hard-coded 2854196310 exclusion.
func (p *cpMakerPlugin) pickCandidate(members []sdk.GroupMemberInfo, groupID, selfID, requesterID int64) (cpCandidate, bool) {
	seen := make(map[int64]struct{}, len(members))
	candidates := make([]cpCandidate, 0, len(members))
	for _, member := range members {
		if member.UserID <= 0 || member.UserID == selfID || member.UserID == requesterID {
			continue
		}
		if member.GroupID != 0 && member.GroupID != groupID {
			continue
		}
		if _, ok := seen[member.UserID]; ok {
			continue
		}
		seen[member.UserID] = struct{}{}
		candidates = append(candidates, cpCandidate{ID: member.UserID, Name: cpMemberName(member)})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	if len(candidates) == 0 {
		return cpCandidate{}, false
	}
	index := p.random(len(candidates))
	index %= len(candidates)
	if index < 0 {
		index += len(candidates)
	}
	return candidates[index], true
}

func cpMemberName(member sdk.GroupMemberInfo) string {
	if card := strings.TrimSpace(member.Card); card != "" {
		return cpSanitizeName(card)
	}
	return cpSanitizeName(member.Nickname)
}

// cpSanitizeName mirrors the original whitelist: ASCII, CJK unified ideographs,
// CJK punctuation, and fullwidth forms survive; emoji and other scripts are
// removed. Empty results fall back to the original "七娃", and the name is
// capped at six runes like the original slice.
func cpSanitizeName(raw string) string {
	var builder strings.Builder
	for _, r := range raw {
		if cpNameRuneAllowed(r) {
			builder.WriteRune(r)
		}
	}
	name := strings.TrimSpace(builder.String())
	if name == "" {
		return cpFallbackName
	}
	runes := []rune(name)
	if len(runes) > cpNameRuneLimit {
		name = string(runes[:cpNameRuneLimit])
	}
	return name
}

func cpNameRuneAllowed(r rune) bool {
	return r <= 0x7F ||
		(r >= 0x4E00 && r <= 0x9FA5) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

type cpCardData struct {
	Requester   string
	Partner     string
	PartnerID   string
	Date        string
	Status      string
	BrandCSS    template.CSS
	BrandFooter template.HTML
}

func cpCardDataOf(evt *sdk.Event, today string, record cpRecord, reused bool) cpCardData {
	status := cpFirstStatus
	if reused {
		status = cpReuseStatus
	}
	return cpCardData{
		Requester:   cpRequesterName(evt),
		Partner:     cpStoredName(record.PartnerName),
		PartnerID:   strconv.FormatInt(record.PartnerID, 10),
		Date:        today,
		Status:      status,
		BrandCSS:    template.CSS(pluginkit.BrandWatermarkCSS),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
}

// cpStoredName normalizes a persisted partner name at display time. The stored
// record is a same-day snapshot and stays reusable, so an abnormal value (a
// hand-edited 1024-rune name, a legacy import, or a name made only of removed
// runes) must be rebuilt through the same whitelist and rune bound as a fresh
// draw instead of widening the card or the text fallback. A fresh record is
// already sanitized, so this call is idempotent for the normal path.
func cpStoredName(raw string) string {
	return cpSanitizeName(raw)
}

func cpRequesterName(evt *sdk.Event) string {
	if evt == nil {
		return cpFallbackName
	}
	if name := strings.TrimSpace(evt.Sender.Card); name != "" {
		return cpSanitizeName(name)
	}
	if name := strings.TrimSpace(evt.Sender.Nickname); name != "" {
		return cpSanitizeName(name)
	}
	return cpSanitizeName(strconv.FormatInt(evt.UserID, 10))
}

func (p *cpMakerPlugin) replyCard(ctx context.Context, c *sdk.Context, data cpCardData) (sdk.Result, error) {
	html, err := p.card.Render(data)
	if err != nil {
		return p.replyText(ctx, c, cpText(data, ""))
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML:    html,
		Options: sdk.RenderOptions{Width: 480, Height: 640, DeviceScaleFactor: 2, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready"},
	})
	if outcome.Image != nil {
		_, err := c.Reply(ctx, cardSegments(c.Event, sdk.ImagePNG(outcome.Image.Data))...)
		return sdk.Stop, err
	}
	return p.replyText(ctx, c, cpText(data, outcome.Text))
}

func (p *cpMakerPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, cardSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

func cpText(data cpCardData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【今日CP】%s 的今日CP\n", data.Requester)
	fmt.Fprintf(&builder, "对象：%s\n", data.Partner)
	fmt.Fprintf(&builder, "身份：QQ %s\n", data.PartnerID)
	fmt.Fprintf(&builder, "日期：%s\n", data.Date)
	fmt.Fprintf(&builder, "状态：%s", data.Status)
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "\n（%s）", trimmed)
	}
	return builder.String()
}

func cpEnabled(view sdk.ConfigView) bool {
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
