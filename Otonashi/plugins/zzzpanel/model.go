package zzzpanel

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Numeric facts and Chinese labels only, projected from EnkaNetwork/API-docs
// store/zzz. No artwork, URLs or remote resources are needed at runtime.
//
//go:embed assets/meta.json
var metadata []byte

type props map[int]int
type identity struct {
	Name, Element, Role string
	Aliases             []string
	Base, Growth        props
	Promote, Core       []props
}

var catalog struct {
	Agents  map[int]identity
	Engines map[int]struct {
		Name      string
		Rank      int
		Main, Sub stat
	}
	Sets map[int]struct {
		Name  string
		Bonus props
	}
	Labels map[int]string
}

func init() {
	if err := json.Unmarshal(metadata, &catalog); err != nil {
		panic(err)
	}
}

type response struct {
	TTL        int64
	PlayerInfo *struct {
		SocialDetail struct {
			ProfileDetail struct {
				Nickname string
				Level    int
			}
		}
		ShowcaseDetail struct{ AvatarList []avatar }
	}
}

type stat struct{ PropertyID, PropertyValue, PropertyLevel int }

type equipment struct {
	ID, Level                        int
	MainStatList, RandomPropertyList []stat
}

type avatar struct {
	ID, Level, PromotionLevel, TalentLevel, CoreSkillEnhancement int
	IsHidden                                                     bool
	SkillLevelList                                               map[int]int
	Weapon                                                       struct{ ID, Level, BreakLevel, UpgradeLevel int }
	EquippedList                                                 []struct {
		Slot      int
		Equipment equipment
	}
}

type panel struct {
	Name, UID, Updated string
	Level              int
	Agents             []agent
	Detail             *agent
}

type pair struct{ Label, Value string }

type disc struct {
	Slot, Level int
	Name        string
	Main, Subs  []pair
}

type agent struct {
	ID, Level, Mind, Core                         int
	Name, Role, Element, Engine, EngineInfo, Sets string
	Skills, Stats, EngineStats                    []pair
	Discs                                         [6]disc
}

func (a agent) matches(query string) bool {
	norm := func(s string) string {
		return strings.ToLower(strings.NewReplacer("·", "", "「", "", "」", "", " ", "").Replace(s))
	}
	key := norm(query)
	if key == "" {
		return false
	}
	if key == norm(a.Name) || key == strconv.Itoa(a.ID) || key == fmt.Sprintf("#%d", a.ID) {
		return true
	}
	for _, v := range catalog.Agents[a.ID].Aliases {
		if key == norm(v) {
			return true
		}
	}
	return false
}

func build(r response, uid string, at time.Time) panel {
	info := r.PlayerInfo.SocialDetail.ProfileDetail
	name := strings.ReplaceAll(info.Nickname, uid, "***")
	if name == "" {
		name = "绳匠"
	}
	if runes := []rune(name); len(runes) > 30 {
		name = string(runes[:30]) + "…"
	}
	v := panel{Name: name, Level: info.Level, UID: "•••• " + uid[len(uid)-4:], Updated: at.UTC().Add(8 * time.Hour).Format("01-02 15:04")}
	for _, av := range r.PlayerInfo.ShowcaseDetail.AvatarList {
		if av.IsHidden || av.ID <= 0 {
			continue
		}
		v.Agents = append(v.Agents, describe(av))
		if len(v.Agents) == 6 {
			break
		}
	}
	return v
}

func label(id int, name string) string {
	if name == "" {
		return fmt.Sprintf("#%d", id)
	}
	return name
}

func field(id, value int) pair {
	group := id / 100
	name := catalog.Labels[group]
	if name == "" || id%100 < 1 || id%100 > 3 {
		return pair{label(id, ""), strconv.Itoa(value)}
	}
	s := strconv.Itoa(value)
	switch {
	case id%100 == 2 || group == 201 || group == 211 || group == 231 || group >= 315:
		s = strconv.FormatFloat(float64(value)/100, 'f', -1, 64) + "%"
	case group == 305:
		s = fmt.Sprintf("%.2f", float64(value)/100)
	}
	return pair{name, s}
}

func (p props) add(other props) {
	for k, v := range other {
		p[k] += v
	}
}

// See EnkaNetwork/API-docs docs/zzz/api.md. Stat suffixes 01/02/03
// represent base, percentage and flat additions respectively.
func describe(av avatar) agent {
	m, known := catalog.Agents[av.ID]
	a := agent{ID: av.ID, Name: label(av.ID, m.Name), Level: av.Level, Mind: av.TalentLevel, Core: av.CoreSkillEnhancement, Element: m.Element, Role: m.Role}
	if !known {
		a.Element = "未知属性"
		a.Role = "未知特性"
	}
	plus := 0
	if a.Mind >= 3 {
		plus += 2
	}
	if a.Mind >= 5 {
		plus += 2
	}
	for _, skill := range []struct {
		index int
		name  string
	}{{0, "普攻"}, {2, "闪避"}, {6, "支援"}, {1, "特殊技"}, {3, "终结技"}} {
		value := "—"
		if lv, ok := av.SkillLevelList[skill.index]; ok {
			value = strconv.Itoa(lv + plus)
		}
		a.Skills = append(a.Skills, pair{skill.name, value})
	}
	p := props{}
	p.add(m.Base)
	for id, g := range m.Growth {
		p[id] += g * max(0, av.Level-1) / 10000
	}
	if i := av.PromotionLevel - 1; i >= 0 && i < len(m.Promote) {
		p.add(m.Promote[i])
	}
	if i := a.Core; i >= 0 && i < len(m.Core) {
		p.add(m.Core[i])
	}
	a.engine(av, p)
	a.discs(av, p)
	for _, id := range []int{11101, 12101, 13101, 12201, 20101, 21101, 31401, 31201, 23101, 30501} {
		total := (p[id]*(10000+p[id+1])+5000)/10000 + p[id+2]
		item := field(id, total)
		if !known {
			item.Value = "—"
		}
		a.Stats = append(a.Stats, item)
	}
	return a
}

func (a *agent) engine(av avatar, p props) {
	w := av.Weapon
	if w.ID == 0 {
		a.Engine = "未装备音擎"
		return
	}
	meta, ok := catalog.Engines[w.ID]
	a.Engine = label(w.ID, meta.Name)
	a.EngineInfo = fmt.Sprintf("Lv.%d · %d 星", w.Level, w.UpgradeLevel)
	if !ok {
		return
	}
	a.EngineInfo += map[int]string{2: " · B", 3: " · A", 4: " · S"}[meta.Rank]
	// Interpolate the Enka scaling factors with integer arithmetic.
	// Level 60 adds 94090 basis points and break 5 adds 44610.
	main := meta.Main.PropertyValue * (60000 + 9409*w.Level + 53532*w.BreakLevel) / 60000
	sub := meta.Sub.PropertyValue * (10 + 3*w.BreakLevel) / 10
	p[meta.Main.PropertyID] += main
	p[meta.Sub.PropertyID] += sub
	a.EngineStats = []pair{field(meta.Main.PropertyID, main), field(meta.Sub.PropertyID, sub)}
}

func (a *agent) discs(av avatar, p props) {
	counts := map[int]int{}
	for i := range a.Discs {
		a.Discs[i].Slot = i + 1
	}
	for _, row := range av.EquippedList {
		e := row.Equipment
		if row.Slot < 1 || row.Slot > 6 || e.ID == 0 {
			continue
		}
		d := &a.Discs[row.Slot-1]
		if d.Name != "" {
			continue
		}
		set := e.ID / 100 * 100
		d.Level = e.Level
		d.Name = label(e.ID, catalog.Sets[set].Name)
		if catalog.Sets[set].Name != "" {
			counts[set]++
		}
		scale := map[int]int{2: 30, 3: 25, 4: 20}[e.ID/10%10]
		for _, s := range e.MainStatList {
			n := s.PropertyValue * (100 + scale*e.Level) / 100
			d.Main = append(d.Main, field(s.PropertyID, n))
			p[s.PropertyID] += n
		}
		for _, s := range e.RandomPropertyList {
			n := s.PropertyValue * max(1, s.PropertyLevel)
			d.Subs = append(d.Subs, field(s.PropertyID, n))
			p[s.PropertyID] += n
		}
	}
	var ids []int
	for id, n := range counts {
		if n >= 2 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		if counts[ids[i]] == counts[ids[j]] {
			return ids[i] < ids[j]
		}
		return counts[ids[i]] > counts[ids[j]]
	})
	var names []string
	for _, id := range ids {
		set := catalog.Sets[id]
		p.add(set.Bonus)
		names = append(names, fmt.Sprintf("%d %s", min(counts[id]/2*2, 4), set.Name))
	}
	a.Sets = strings.Join(names, " + ")
	if a.Sets == "" {
		a.Sets = "暂无已知套装激活"
	}
}
