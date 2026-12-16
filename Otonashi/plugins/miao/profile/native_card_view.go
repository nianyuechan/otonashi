package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"sort"
	"strconv"
	"strings"
)

// nativeProfileView is the typed boundary between the compatible render-data
// maps (including their JSON-cache round trip) and the native HTML templates.
type nativeProfileView struct {
	UID            string
	Game           string
	Mode           string
	Elem           string
	ElemLabel      string
	Name           string
	Abbr           string
	Cons           int
	Level          int
	DataSource     string
	UpdateTime     string
	Splash         string
	FallbackSplash string
	Face           string
	SplashURI      template.URL
	FaceURI        template.URL
	Weapon         nativeWeaponView
	Attributes     []nativeAttributeView
	Talents        []nativeTalentView
	Artis          nativeArtisView
	Damage         []nativeDamageView
	DamageNotes    []string
	DamageCfg      *nativeDamageCfgView
	DamageMatrix   []nativeDamageMatrixRow
	EnemyLv        int
	// DamagePlans, DamagePlanOverflow, DamagePlanActive and DamagePlanCommand
	// are derived from Damage for the dmg-mode plan switcher (ADR 0022); they
	// never leave the view layer and do not change the dmg package contract.
	DamagePlans        []nativeDamagePlanView
	DamagePlanOverflow int
	DamagePlanActive   string
	DamagePlanCommand  string
}

type nativeWeaponView struct {
	Name    string       `json:"name"`
	Level   int          `json:"level"`
	Affix   int          `json:"affix"`
	Img     string       `json:"img"`
	IconURI template.URL `json:"-"`
	Present bool         `json:"-"`
}

type nativeAttributeView struct {
	Key      string
	Label    string
	Value    string
	Emphasis bool
}

type nativeTalentView struct {
	Key      string
	Label    string
	Level    int `json:"level"`
	Original int `json:"original"`
}

type nativeArtisView struct {
	ClassTitle string
	Mark       string
	MarkClass  string
	Sets       []nativeArtisSetView
	Pieces     []nativeArtisPieceView
}

type nativeArtisSetView struct {
	Name    string
	Img     string
	IconURI template.URL
	Count   int
}

type nativeArtisPieceView struct {
	Position     int
	PositionName string
	Name         string
	Set          string
	Img          string
	IconURI      template.URL
	Level        int
	Main         nativeArtisLineView
	Lines        []nativeArtisLineView
	Mark         string
	MarkClass    string
}

type nativeArtisLineView struct {
	Key   string `json:"key"`
	Label string `json:"-"`
	Value string `json:"value"`
}

type nativeDamageView struct {
	Index   int
	Title   string `json:"title"`
	Type    string `json:"type"`
	Damage  string `json:"dmg"`
	Average string `json:"avg"`
	Active  bool   `json:"-"`
}

// nativeDamagePlanView is one switchable plan chip in the dmg-mode plan
// switcher. Index is 1-based and mirrors nativeDamageView.Index.
type nativeDamagePlanView struct {
	Index  int
	Title  string
	Text   bool
	Active bool
}

// nativeDamagePlanChipLimit bounds the chip row so a 50+ plan rule cannot
// overflow the 700px card; the rest is summarised as "+N".
const nativeDamagePlanChipLimit = 8

// nativeDamagePlans derives the switcher chips from the already parsed damage
// rows. A single-plan rule needs no switcher, so it returns nil.
func nativeDamagePlans(rows []nativeDamageView) ([]nativeDamagePlanView, int) {
	if len(rows) <= 1 {
		return nil, 0
	}
	plans := make([]nativeDamagePlanView, 0, nativeDamagePlanChipLimit)
	for index, row := range rows {
		if index == nativeDamagePlanChipLimit {
			break
		}
		plans = append(plans, nativeDamagePlanView{
			Index: row.Index, Title: row.Title, Text: row.Type == "text", Active: row.Active,
		})
	}
	return plans, len(rows) - len(plans)
}

// nativeDamagePlanCommand mirrors the upstream switch command prefix: star
// rail uses "*", Genshin uses "#".
func nativeDamagePlanCommand(game, name string) string {
	prefix := "#"
	if game == "sr" {
		prefix = "*"
	}
	if strings.TrimSpace(name) == "" {
		name = "<角色>"
	}
	return prefix + name + "伤害N"
}

type nativeDamageCfgView struct {
	Title        string
	UserIdx      int
	BasicTitle   string
	BasicDamage  string
	BasicAverage string
	Attrs        []nativeDamageAttrView
}

type nativeDamageAttrView struct {
	Title string
	Step  string
}

type nativeDamageMatrixRow struct {
	Label string
	Cells []nativeDamageCellView
}

type nativeDamageCellView struct {
	Type    string
	Damage  string
	Average string
	Value   string
	Tone    string
}

type nativeProfileListView struct {
	UID         string
	ServiceName string
	Game        string
	Updated     int
	Characters  []nativeProfileListCharacter
	HeroURI     string
}

type nativeProfileListCharacter struct {
	ID      int          `json:"id"`
	Face    string       `json:"face"`
	FaceURI template.URL `json:"-"`
	Name    string       `json:"name"`
	Abbr    string       `json:"abbr"`
	Star    int          `json:"star"`
	Level   int          `json:"level"`
	Cons    int          `json:"cons"`
	IsNew   bool         `json:"-"`
}

type nativeUIDListView struct {
	Games   []nativeUIDGameView
	GSCount int
	SRCount int
	Total   int
	HeroURI string
}

type nativeUIDGameView struct {
	Key     string
	Name    string
	Entries []nativeUIDEntryView
}

type nativeUIDEntryView struct {
	UID     string
	Name    string
	Level   int
	Face    string
	FaceURI template.URL
	Current bool
}

type nativeProfileWire struct {
	UID  string `json:"uid"`
	Game string `json:"game"`
	Mode string `json:"mode"`
	Elem string `json:"elem"`
	Data struct {
		Name          string                      `json:"name"`
		Abbr          string                      `json:"abbr"`
		Cons          int                         `json:"cons"`
		Level         int                         `json:"level"`
		DataSource    string                      `json:"dataSource"`
		UpdateTime    string                      `json:"updateTime"`
		CostumeSplash string                      `json:"costumeSplash"`
		Imgs          map[string]string           `json:"imgs"`
		Weapon        nativeWeaponView            `json:"weapon"`
		Talent        map[string]nativeTalentView `json:"talent"`
	} `json:"data"`
	Attr          map[string]string `json:"attr"`
	Damage        json.RawMessage   `json:"dmgCalc"`
	Artis         nativeArtisWire   `json:"artisDetail"`
	ArtisKeyTitle map[string]string `json:"artisKeyTitle"`
}

type nativeDamageCfgWire struct {
	Title    string           `json:"title"`
	UserIdx  int              `json:"userIdx"`
	BasicRet map[string]any   `json:"basicRet"`
	Attr     []map[string]any `json:"attr"`
}

type nativeArtisWire struct {
	ClassTitle string                          `json:"classTitle"`
	Artis      map[string]nativeArtisPieceWire `json:"artis"`
	Mark       string                          `json:"mark"`
	MarkClass  string                          `json:"markClass"`
	Sets       map[string]int                  `json:"sets"`
	Names      []string                        `json:"names"`
	Imgs       []string                        `json:"imgs"`
}

type nativeArtisPieceWire struct {
	Name      string                `json:"name"`
	Set       string                `json:"set"`
	Img       string                `json:"img"`
	Level     int                   `json:"level"`
	Main      nativeArtisLineView   `json:"main"`
	Attrs     []nativeArtisLineView `json:"attrs"`
	Mark      string                `json:"mark"`
	MarkClass string                `json:"markClass"`
}

func parseNativeProfileView(data map[string]any, damageIndex int) (nativeProfileView, error) {
	if data == nil {
		return nativeProfileView{}, errors.New("miao profile card has no data")
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nativeProfileView{}, fmt.Errorf("encode native profile view: %w", err)
	}
	var wire nativeProfileWire
	if err := json.Unmarshal(encoded, &wire); err != nil {
		return nativeProfileView{}, fmt.Errorf("decode native profile view: %w", err)
	}
	if wire.Data.Name == "" {
		return nativeProfileView{}, errors.New("miao profile card has no character name")
	}
	if wire.Game == "" {
		wire.Game = "gs"
	}
	if wire.Mode == "" {
		wire.Mode = "profile"
	}
	view := nativeProfileView{
		UID: wire.UID, Game: wire.Game, Mode: wire.Mode, Elem: wire.Elem,
		ElemLabel: nativeElementLabel(wire.Game, wire.Elem), Name: wire.Data.Name, Abbr: wire.Data.Abbr,
		Cons: wire.Data.Cons, Level: wire.Data.Level, DataSource: wire.Data.DataSource, UpdateTime: wire.Data.UpdateTime,
		Splash: wire.Data.CostumeSplash, FallbackSplash: wire.Data.Imgs["splash"], Face: wire.Data.Imgs["qFace"], Weapon: wire.Data.Weapon,
		Artis: nativeArtisView{ClassTitle: wire.Artis.ClassTitle, Mark: wire.Artis.Mark, MarkClass: wire.Artis.MarkClass},
	}
	if view.Splash == "" {
		view.Splash = wire.Data.Imgs["splash"]
	}
	if view.Face == "" {
		view.Face = wire.Data.Imgs["face"]
	}
	view.Weapon.Present = view.Weapon.Name != ""

	attributeOrder := []struct{ key, label string }{
		{"hp", "生命值"}, {"atk", "攻击力"}, {"def", "防御力"}, {"mastery", "元素精通"},
		{"cpct", "暴击率"}, {"cdmg", "暴击伤害"}, {"recharge", "元素充能"}, {"dmg", "元素伤害"},
	}
	if view.Game == "sr" {
		attributeOrder = []struct{ key, label string }{
			{"hp", "生命值"}, {"atk", "攻击力"}, {"def", "防御力"}, {"speed", "速度"},
			{"cpct", "暴击率"}, {"cdmg", "暴击伤害"}, {"stance", "击破特攻"}, {"recharge", "能量恢复"},
		}
	}
	for _, item := range attributeOrder {
		value, ok := wire.Attr[item.key]
		if !ok {
			continue
		}
		view.Attributes = append(view.Attributes, nativeAttributeView{
			Key: item.key, Label: item.label, Value: value,
			Emphasis: item.key == "cpct" || item.key == "cdmg",
		})
	}

	talentOrder := []struct{ key, label string }{{"a", "普通攻击"}, {"e", "元素战技"}, {"q", "元素爆发"}}
	if view.Game == "sr" {
		talentOrder = []struct{ key, label string }{{"a", "普攻"}, {"e", "战技"}, {"q", "终结技"}, {"t", "天赋"}, {"me", "忆灵技"}, {"mt", "忆灵天赋"}}
	}
	for _, item := range talentOrder {
		talent, ok := wire.Data.Talent[item.key]
		if !ok {
			continue
		}
		talent.Key, talent.Label = item.key, item.label
		view.Talents = append(view.Talents, talent)
	}

	for index, name := range wire.Artis.Names {
		set := nativeArtisSetView{Name: name, Count: wire.Artis.Sets[name]}
		if index < len(wire.Artis.Imgs) {
			set.Img = wire.Artis.Imgs[index]
		}
		view.Artis.Sets = append(view.Artis.Sets, set)
	}
	positions := make([]int, 0, len(wire.Artis.Artis))
	for rawPosition := range wire.Artis.Artis {
		position, err := strconv.Atoi(rawPosition)
		if err == nil {
			positions = append(positions, position)
		}
	}
	sort.Ints(positions)
	for _, position := range positions {
		piece := wire.Artis.Artis[strconv.Itoa(position)]
		main := piece.Main
		main.Label = nativeArtisLineLabel(wire.ArtisKeyTitle, main.Key)
		lines := make([]nativeArtisLineView, 0, len(piece.Attrs))
		for _, line := range piece.Attrs {
			line.Label = nativeArtisLineLabel(wire.ArtisKeyTitle, line.Key)
			lines = append(lines, line)
		}
		view.Artis.Pieces = append(view.Artis.Pieces, nativeArtisPieceView{
			Position: position, PositionName: nativeArtifactPositionName(view.Game, position),
			Name: piece.Name, Set: piece.Set, Img: piece.Img, Level: piece.Level,
			Main: main, Lines: lines, Mark: piece.Mark, MarkClass: piece.MarkClass,
		})
	}

	trimmedDamage := bytes.TrimSpace(wire.Damage)
	if len(trimmedDamage) > 0 && trimmedDamage[0] == '{' {
		var damage struct {
			Ret     []nativeDamageView   `json:"ret"`
			Msg     []string             `json:"msg"`
			DmgCfg  *nativeDamageCfgWire `json:"dmgCfg"`
			DmgRet  [][]map[string]any   `json:"dmgRet"`
			EnemyLv int                  `json:"enemyLv"`
		}
		if err := json.Unmarshal(trimmedDamage, &damage); err != nil {
			return nativeProfileView{}, fmt.Errorf("decode native damage view: %w", err)
		}
		active := -1
		if damageIndex > 0 {
			active = damageIndex - 1
		} else if damage.DmgCfg != nil {
			active = damage.DmgCfg.UserIdx
		}
		for index, row := range damage.Ret {
			row.Index = index + 1
			row.Active = active >= 0 && index == active
			if row.Type != "text" {
				row.Damage = nativeDamageNumber(row.Damage)
				row.Average = nativeDamageNumber(row.Average)
			}
			view.Damage = append(view.Damage, row)
		}
		view.DamageNotes = damage.Msg
		view.EnemyLv = damage.EnemyLv
		view.DamagePlans, view.DamagePlanOverflow = nativeDamagePlans(view.Damage)
		if len(view.DamagePlans) > 0 {
			view.DamagePlanCommand = nativeDamagePlanCommand(view.Game, view.Name)
			if active >= 0 && active < len(view.Damage) {
				view.DamagePlanActive = fmt.Sprintf("#%d %s", view.Damage[active].Index, view.Damage[active].Title)
			}
		}
		if damage.DmgCfg != nil {
			cfg := &nativeDamageCfgView{
				Title:        damage.DmgCfg.Title,
				UserIdx:      damage.DmgCfg.UserIdx,
				BasicTitle:   nativeCellString(damage.DmgCfg.BasicRet["title"]),
				BasicDamage:  nativeDamageNumber(nativeCellString(damage.DmgCfg.BasicRet["dmg"])),
				BasicAverage: nativeCellString(damage.DmgCfg.BasicRet["avg"]),
			}
			for index, rawAttr := range damage.DmgCfg.Attr {
				attr := nativeDamageAttrView{Title: fmt.Sprintf("属性%d", index+1)}
				if rawAttr != nil {
					if title := nativeCellString(rawAttr["title"]); title != "" {
						attr.Title = title
					}
					attr.Step = nativeCellString(rawAttr["text"])
				}
				cfg.Attrs = append(cfg.Attrs, attr)
			}
			view.DamageCfg = cfg
		}
		for rowIndex, rawRow := range damage.DmgRet {
			row := nativeDamageMatrixRow{Label: fmt.Sprintf("属性%d", rowIndex+1)}
			if view.DamageCfg != nil && rowIndex < len(view.DamageCfg.Attrs) {
				row.Label = view.DamageCfg.Attrs[rowIndex].Title
			}
			for _, rawCell := range rawRow {
				cell := nativeDamageCellView{Type: nativeCellString(rawCell["type"]), Tone: "na", Value: "-"}
				switch cell.Type {
				case "gt":
					cell.Tone = "up"
				case "lt":
					cell.Tone = "down"
				case "avg":
					cell.Tone = "same"
				}
				if cell.Type != "na" {
					cell.Damage = nativeDamageNumber(nativeCellString(rawCell["dmg"]))
					cell.Average = nativeDamageNumber(nativeCellString(rawCell["avg"]))
					cell.Value = nativeCellString(rawCell["val"])
				}
				row.Cells = append(row.Cells, cell)
			}
			view.DamageMatrix = append(view.DamageMatrix, row)
		}
	}
	return view, nil
}

func nativeCellString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprint(typed)
	}
}

func nativeDamageNumber(value string) string {
	if value == "" || value == "NaN" {
		return "-"
	}
	return value
}

func parseNativeProfileListView(data map[string]any) (nativeProfileListView, error) {
	if data == nil {
		return nativeProfileListView{}, errors.New("miao profile list has no data")
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nativeProfileListView{}, fmt.Errorf("encode native profile list view: %w", err)
	}
	var wire struct {
		UID         string `json:"uid"`
		ServiceName string `json:"servName"`
		Elem        string `json:"elem"`
		Characters  []struct {
			nativeProfileListCharacter
			IsNew int `json:"isNew"`
		} `json:"chars"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		return nativeProfileListView{}, fmt.Errorf("decode native profile list view: %w", err)
	}
	view := nativeProfileListView{UID: wire.UID, ServiceName: wire.ServiceName, Game: "gs", Characters: make([]nativeProfileListCharacter, 0, len(wire.Characters))}
	if wire.Elem == "sr" {
		view.Game = "sr"
	}
	for _, character := range wire.Characters {
		view.Updated += character.IsNew
		entry := character.nativeProfileListCharacter
		entry.IsNew = character.IsNew != 0
		view.Characters = append(view.Characters, entry)
	}
	return view, nil
}

func nativeElementLabel(game, elem string) string {
	if game == "sr" {
		return elem
	}
	return map[string]string{"pyro": "火", "hydro": "水", "electro": "雷", "cryo": "冰", "anemo": "风", "geo": "岩", "dendro": "草", "physical": "物理"}[elem]
}

func nativeArtisLineLabel(titles map[string]string, key string) string {
	if title := titles[key]; title != "" {
		return title
	}
	return key
}

func nativeArtifactPositionName(game string, position int) string {
	if game == "sr" {
		names := []string{"", "头部", "手部", "躯干", "脚部", "位面球", "连结绳"}
		if position > 0 && position < len(names) {
			return names[position]
		}
	} else {
		names := []string{"", "生之花", "死之羽", "时之沙", "空之杯", "理之冠"}
		if position > 0 && position < len(names) {
			return names[position]
		}
	}
	return fmt.Sprintf("部位%d", position)
}
