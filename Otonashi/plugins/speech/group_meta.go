package speech

// group_meta.go resolves the display metadata a card may show for a group: its
// name and its picture. Both are optional and best-effort: any failure keeps the
// masked group id and the first-character placeholder, and the counting hot path
// never calls get_group_info (ADR 0031).

import (
	"context"
	"encoding/json"
	"html/template"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// groupMetaTTL is how long a resolved name survives in the plugin KV, so a
	// rename is picked up within a day without querying on every command.
	groupMetaTTL = 24 * time.Hour
	// groupNameMemoryTTL keeps a resolved name hot without hammering the KV.
	groupNameMemoryTTL = 6 * time.Hour
	// groupNameNegativeTTL bounds a failed lookup. A transient timeout must never
	// pin the masked fallback for a whole day.
	groupNameNegativeTTL = 60 * time.Second
	// groupNameMaxRunes matches the nickname limit; a longer name is truncated.
	groupNameMaxRunes = 32
	// groupDisplayBudget bounds the whole batch, not one group.
	groupDisplayBudget = 3 * time.Second
	// groupDisplayWorkers caps concurrent get_group_info / avatar fetches.
	groupDisplayWorkers = 4
)

// groupMetaRecord is the KV payload of one resolved name.
type groupMetaRecord struct {
	Name string `json:"name"`
	At   int64  `json:"at"`
}

type groupNameEntry struct {
	name    string
	expires time.Time
}

func groupMetaKey(account, group int64) string {
	return "gmeta:" + strconv.FormatInt(account, 10) + ":" + strconv.FormatInt(group, 10)
}

// sanitizeGroupName mirrors sanitizeNickname: fold whitespace, drop control
// characters, trim and truncate. The template escapes it again on render.
func sanitizeGroupName(value string) string {
	replacer := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "\v", " ", "\f", " ")
	cleaned := replacer.Replace(value)
	cleaned = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, cleaned)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	runes := []rune(cleaned)
	if len(runes) > groupNameMaxRunes {
		runes = runes[:groupNameMaxRunes]
	}
	return strings.TrimSpace(string(runes))
}

func (s *statsStore) groupNameCached(key string) (string, bool) {
	if s == nil {
		return "", false
	}
	s.gmu.Lock()
	defer s.gmu.Unlock()
	entry, ok := s.gnames[key]
	if !ok {
		return "", false
	}
	if !entry.expires.After(time.Now()) {
		delete(s.gnames, key)
		return "", false
	}
	return entry.name, true
}

func (s *statsStore) putGroupName(key, name string, ttl time.Duration) {
	if s == nil {
		return
	}
	s.gmu.Lock()
	defer s.gmu.Unlock()
	if s.gnames == nil {
		s.gnames = map[string]groupNameEntry{}
	}
	if _, exists := s.gnames[key]; !exists {
		s.gorder = append(s.gorder, key)
	}
	s.gnames[key] = groupNameEntry{name: name, expires: time.Now().Add(ttl)}
	for len(s.gorder) > accountGroupLimit {
		victim := s.gorder[0]
		s.gorder = s.gorder[1:]
		delete(s.gnames, victim)
	}
}

func (s *statsStore) dropGroupName(key string) {
	if s == nil {
		return
	}
	s.gmu.Lock()
	defer s.gmu.Unlock()
	delete(s.gnames, key)
	for index, existing := range s.gorder {
		if existing == key {
			s.gorder = append(s.gorder[:index], s.gorder[index+1:]...)
			break
		}
	}
}

func (s *statsStore) clearGroupNames() {
	if s == nil {
		return
	}
	s.gmu.Lock()
	defer s.gmu.Unlock()
	s.gnames = map[string]groupNameEntry{}
	s.gorder = nil
}

// readGroupMeta loads one persisted name. A missing or corrupt record is a miss.
func readGroupMeta(ctx context.Context, c *sdk.Context, key string) (string, bool) {
	if c == nil || c.Store == nil {
		return "", false
	}
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	raw, err := c.Store.Get(readCtx, key)
	cancel()
	if err != nil {
		return "", false
	}
	var record groupMetaRecord
	if json.Unmarshal(raw, &record) != nil {
		return "", false
	}
	name := sanitizeGroupName(record.Name)
	if name == "" {
		return "", false
	}
	return name, true
}

// writeGroupMeta persists one name. A cache outage only costs the next lookup.
func writeGroupMeta(ctx context.Context, c *sdk.Context, key, name string) {
	if c == nil || c.Store == nil || name == "" {
		return
	}
	encoded, err := json.Marshal(groupMetaRecord{Name: name, At: time.Now().Unix()})
	if err != nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
	_ = c.Store.Set(writeCtx, key, encoded, groupMetaTTL)
	cancel()
}

// resolveGroupName returns a sanitized group name or "" when nothing is known.
// Order: memory -> plugin KV -> optional sdk.GroupInfoQuerier. A miss is cached
// for a short negative window only.
func (p *speechPlugin) resolveGroupName(ctx context.Context, c *sdk.Context, account, group int64) string {
	if group <= 0 {
		return ""
	}
	key := groupMetaKey(account, group)
	if name, ok := p.store.groupNameCached(key); ok {
		return name
	}
	if name, ok := readGroupMeta(ctx, c, key); ok {
		p.store.putGroupName(key, name, groupNameMemoryTTL)
		return name
	}
	if c == nil || c.Query == nil {
		p.store.putGroupName(key, "", groupNameNegativeTTL)
		return ""
	}
	querier, ok := c.Query.(sdk.GroupInfoQuerier)
	if !ok {
		p.store.putGroupName(key, "", groupNameNegativeTTL)
		return ""
	}
	info, err := querier.GetGroupInfo(ctx, group)
	if err != nil {
		p.store.putGroupName(key, "", groupNameNegativeTTL)
		return ""
	}
	name := sanitizeGroupName(info.GroupName)
	if name == "" {
		p.store.putGroupName(key, "", groupNameNegativeTTL)
		return ""
	}
	p.store.putGroupName(key, name, groupNameMemoryTTL)
	writeGroupMeta(ctx, c, key, name)
	return name
}

// groupDisplay is one group's resolved presentation.
type groupDisplay struct {
	GroupID int64
	Name    string
	Masked  string
	Avatar  template.URL
	Initial string
}

// label is the single-line name shown next to the masked id.
func (d groupDisplay) label() string {
	if d.Name != "" {
		return d.Name
	}
	return "群 " + d.Masked
}

// resolveGroupDisplays resolves only the groups a card will actually show. The
// batch has one 3 s budget and at most four workers, writes each result into its
// own pre-allocated slot, and always waits for every goroutine before returning.
func (p *speechPlugin) resolveGroupDisplays(ctx context.Context, c *sdk.Context, account int64, groups []int64, wantAvatar bool) map[int64]groupDisplay {
	out := make(map[int64]groupDisplay, len(groups))
	if len(groups) == 0 {
		return out
	}
	unique := make([]int64, 0, len(groups))
	seen := make(map[int64]struct{}, len(groups))
	for _, group := range groups {
		if group <= 0 {
			continue
		}
		if _, dup := seen[group]; dup {
			continue
		}
		seen[group] = struct{}{}
		unique = append(unique, group)
	}
	if len(unique) == 0 {
		return out
	}
	budgetCtx, cancel := context.WithTimeout(ctx, groupDisplayBudget)
	defer cancel()
	results := make([]groupDisplay, len(unique))
	slots := make(chan struct{}, groupDisplayWorkers)
	var wg sync.WaitGroup
	for index, group := range unique {
		wg.Add(1)
		go func(index int, group int64) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			display := groupDisplay{GroupID: group, Masked: maskGroupID(group)}
			display.Name = p.resolveGroupName(budgetCtx, c, account, group)
			if wantAvatar {
				display.Avatar = avatarURI(p.groupAvatar(budgetCtx, c, group))
			}
			if display.Name != "" {
				display.Initial = initialOf(display.Name)
			} else {
				display.Initial = "群"
			}
			if display.Avatar == "" && !wantAvatar {
				// No avatar slot was requested: keep the placeholder empty so an
				// indicator row never grows an empty avatar box.
				display.Initial = ""
			}
			results[index] = display
		}(index, group)
	}
	wg.Wait()
	for _, display := range results {
		out[display.GroupID] = display
	}
	return out
}

// line builds one card row from a display plus its value text. The masked id is
// only a secondary label: when there is no name the primary label already carries
// it, so repeating it would print the same id twice.
func (d groupDisplay) line(value string) cardGroupLine {
	meta := ""
	if d.Name != "" {
		meta = d.Masked
	}
	return cardGroupLine{
		Name:    d.label(),
		Value:   value,
		Meta:    meta,
		Avatar:  d.Avatar,
		Initial: d.Initial,
	}
}

// groupDisplay resolves exactly one group; a failure keeps the masked fallback.
func (p *speechPlugin) groupDisplay(ctx context.Context, c *sdk.Context, account, group int64, wantAvatar bool) groupDisplay {
	display := groupDisplay{GroupID: group, Masked: maskGroupID(group)}
	if group <= 0 {
		return display
	}
	display.Name = p.resolveGroupName(ctx, c, account, group)
	if wantAvatar {
		display.Avatar = avatarURI(p.groupAvatar(ctx, c, group))
	}
	if display.Name != "" {
		display.Initial = initialOf(display.Name)
	} else if wantAvatar {
		display.Initial = "群"
	}
	return display
}
