package profile

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// nativeGSRandomIndex is replaced by tests when a particular splash must be
// selected. The production default has the same uniformly random choice as
// lodash.sample, which backs CharImg.getRandomImg.
var nativeGSRandomIndex = rand.Intn

var nativeGSAffixPattern = regexp.MustCompile(`\$\[([0-9])\]`)

type nativeGSCharacter struct {
	ID         int                           `json:"id"`
	Name       string                        `json:"name"`
	Abbr       string                        `json:"abbr"`
	Elem       string                        `json:"elem"`
	Weapon     string                        `json:"weapon"`
	BaseAttr   map[string]float64            `json:"baseAttr"`
	TalentID   map[string]string             `json:"talentId"`
	TalentCons map[string]any                `json:"talentCons"`
	Talent     map[string]nativeGSTalentInfo `json:"talent"`
	TalentData map[string]map[string][]any   `json:"talentData"`
	Costume    any                           `json:"costume"`
	Attr       nativeGSCharacterAttr         `json:"attr"`
}

type nativeGSCharacterAttr struct {
	Keys    []string             `json:"keys"`
	Details map[string][]float64 `json:"details"`
}

type nativeGSTalentInfo struct {
	Tables []struct {
		Name   string   `json:"name"`
		Values []string `json:"values"`
	} `json:"tables"`
}

type nativeGSTalent struct {
	Level    int `json:"level"`
	Original int `json:"original"`
}

type nativeGSWeaponDetail struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Abbr string `json:"abbr"`
	Star int    `json:"star"`
	Attr struct {
		Atk       map[string]float64 `json:"atk"`
		BonusKey  string             `json:"bonusKey"`
		BonusData map[string]float64 `json:"bonusData"`
	} `json:"attr"`
	AffixData struct {
		Text  string              `json:"text"`
		Datas map[string][]string `json:"datas"`
	} `json:"affixData"`
}

type nativeGSWeapon struct {
	ID         int
	Name       string
	Type       string
	Level      int
	Promote    int
	Affix      int
	Star       int
	AtkBase    float64
	BonusKey   string
	BonusValue float64
	Detail     nativeGSWeaponDetail
}

type nativeGSArtifactSet struct {
	Name string `json:"name"`
	Idxs map[string]struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"idxs"`
}

type nativeGSArtiAttrConfig struct {
	Title  string
	Format string
	Calc   string
	Base   string
	Value  float64
}

type nativeGSArtiLine struct {
	Key   string
	Value float64
	UpNum int
	Eff   float64
}

type nativeGSArtifact struct {
	Name    string
	Set     string
	Img     string
	Level   int
	Star    int
	MainID  int
	AttrIDs []int
	Main    nativeGSArtiLine
	Attrs   []nativeGSArtiLine
}

type nativeGSAttrValue struct {
	Base float64
	Plus float64
	Pct  float64
	Inc  float64
}

func (a *nativeGSAttrValue) total() float64 {
	if a == nil {
		return 0
	}
	return a.Base*(1+a.Pct/100) + a.Plus
}

type nativeGSProfile struct {
	Character      *nativeGSCharacter
	UID            string
	Source         string
	Level          int
	Promote        int
	Cons           int
	Fetter         int
	Costume        int
	Talent         map[string]nativeGSTalent
	SkillLevels    map[string]int
	Weapon         *nativeGSWeapon
	Artifacts      map[int]*nativeGSArtifact
	ArtifactSets   map[string]nativeGSArtifactSet
	Attr           map[string]*nativeGSAttrValue
	Base           map[string]float64
	ArtisMarkClass string
}

type nativeGSRoll struct {
	Key   string
	Value float64
}

type nativeGSScoreAttr struct {
	Weight    float64
	FixWeight float64
	Mark      float64
}

type nativeGSScoreConfig struct {
	ClassTitle string
	Weights    map[string]float64
	Attrs      map[string]nativeGSScoreAttr
	PosMax     map[string]float64
}

func renderNativeGenshin(raw []byte, source string, request Request, resourceRoot string, now time.Time) (map[string]any, error) {
	if source != "mgg" && source != "enka" {
		return nil, fmt.Errorf("unsupported Genshin profile source %q", source)
	}
	if request.Game != "" && request.Game != "gs" {
		return nil, fmt.Errorf("Genshin profile source %s cannot serve game %s", source, request.Game)
	}
	if request.Name == "" || request.Name == "." || request.Name == ".." || strings.ContainsAny(request.Name, `/\\`) {
		return nil, fmt.Errorf("invalid Genshin character name %q", request.Name)
	}
	mode := request.Mode
	if mode == "" {
		mode = "profile"
	}
	if mode != "profile" && mode != "dmg" && mode != "artis" {
		return nil, fmt.Errorf("native Genshin converter only supports profile, dmg and artis modes, got %q", mode)
	}
	resources := filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources")
	var character nativeGSCharacter
	characterPath := filepath.Join(resources, "meta-gs", "character", request.Name, "data.json")
	if err := nativeGSReadJSON(characterPath, &character); err != nil {
		return nil, fmt.Errorf("load Genshin character %s: %w", request.Name, err)
	}
	if character.Name == "" {
		character.Name = request.Name
	}

	var payload struct {
		UID            json.RawMessage `json:"uid"`
		AvatarInfoList []struct {
			AvatarID int `json:"avatarId"`
			PropMap  map[string]struct {
				Val json.RawMessage `json:"val"`
			} `json:"propMap"`
			TalentIDList  []int          `json:"talentIdList"`
			SkillLevelMap map[string]int `json:"skillLevelMap"`
			EquipList     []struct {
				ItemID    int `json:"itemId"`
				Reliquary *struct {
					Level            int   `json:"level"`
					MainPropID       int   `json:"mainPropId"`
					AppendPropIDList []int `json:"appendPropIdList"`
				} `json:"reliquary"`
				Weapon *struct {
					Level        int            `json:"level"`
					PromoteLevel *int           `json:"promoteLevel"`
					AffixMap     map[string]int `json:"affixMap"`
				} `json:"weapon"`
				Flat struct {
					ItemType  string `json:"itemType"`
					RankLevel int    `json:"rankLevel"`
					EquipType string `json:"equipType"`
				} `json:"flat"`
			} `json:"equipList"`
			FetterInfo struct {
				ExpLevel int `json:"expLevel"`
			} `json:"fetterInfo"`
			CostumeID int `json:"costumeId"`
		} `json:"avatarInfoList"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode %s Genshin response: %w", source, err)
	}
	avatarIndex := -1
	for index := range payload.AvatarInfoList {
		if payload.AvatarInfoList[index].AvatarID == character.ID {
			avatarIndex = index
			break
		}
	}
	if avatarIndex < 0 {
		return nil, fmt.Errorf("Genshin character %s (%d) is absent from %s response", character.Name, character.ID, source)
	}
	avatar := payload.AvatarInfoList[avatarIndex]
	uid := request.UID
	if uid == "" {
		uid = strings.Trim(string(payload.UID), `"`)
	}
	profile := &nativeGSProfile{
		Character:   &character,
		UID:         uid,
		Source:      source,
		Level:       int(nativeGSRawNumber(avatar.PropMap["4001"].Val)),
		Promote:     int(nativeGSRawNumber(avatar.PropMap["1002"].Val)),
		Cons:        len(avatar.TalentIDList),
		Fetter:      avatar.FetterInfo.ExpLevel,
		Costume:     nativeGSCheckedCostume(&character, avatar.CostumeID),
		Talent:      map[string]nativeGSTalent{},
		SkillLevels: avatar.SkillLevelMap,
		Artifacts:   map[int]*nativeGSArtifact{},
	}
	if profile.SkillLevels == nil {
		profile.SkillLevels = map[string]int{}
	}
	if profile.Level <= 0 {
		return nil, fmt.Errorf("Genshin character %s has invalid level %d", character.Name, profile.Level)
	}
	profile.Promote = max(profile.Promote, nativeGSCalcPromote(profile.Level))
	profile.Talent = nativeGSAvatarTalent(&character, profile.SkillLevels, profile.Cons)

	var sets map[string]nativeGSArtifactSet
	if err := nativeGSReadJSON(filepath.Join(resources, "meta-gs", "artifact", "data.json"), &sets); err != nil {
		return nil, fmt.Errorf("load Genshin artifact metadata: %w", err)
	}
	profile.ArtifactSets = sets
	weaponLoaded := false
	for _, equip := range avatar.EquipList {
		switch equip.Flat.ItemType {
		case "ITEM_WEAPON":
			if weaponLoaded || equip.Weapon == nil {
				continue
			}
			weapon, err := nativeGSLoadWeapon(resources, equip.ItemID, equip.Weapon.Level, equip.Weapon.PromoteLevel, equip.Weapon.AffixMap)
			if err != nil {
				return nil, fmt.Errorf("load Genshin weapon %d: %w", equip.ItemID, err)
			}
			profile.Weapon = weapon
			weaponLoaded = true
		case "ITEM_RELIQUARY":
			if equip.Reliquary == nil {
				continue
			}
			position := nativeGSArtifactPosition(equip.Flat.EquipType)
			if position == 0 {
				continue
			}
			artifact, err := nativeGSArtifactFromRaw(equip.ItemID, position, equip.Flat.RankLevel, equip.Reliquary.Level, equip.Reliquary.MainPropID, equip.Reliquary.AppendPropIDList, sets, resources)
			if err != nil {
				return nil, fmt.Errorf("load Genshin artifact %d: %w", equip.ItemID, err)
			}
			profile.Artifacts[position] = artifact
		}
	}
	if profile.Weapon == nil {
		return nil, fmt.Errorf("Genshin character %s has no weapon", character.Name)
	}
	if request.Change != nil {
		if err := applyNativeGSChange(profile, request.Change, resources); err != nil {
			return nil, fmt.Errorf("apply Genshin profile change: %w", err)
		}
	}

	nativeGSCalculateAttrs(profile, resources)
	artisDetail := nativeGSArtisDetail(profile, resources)
	data := map[string]any{
		"name":       character.Name,
		"abbr":       character.Abbr,
		"cons":       profile.Cons,
		"level":      profile.Level,
		"talent":     profile.Talent,
		"dataSource": map[string]string{"mgg": "MiniGG-Api", "enka": "Enka.Network"}[source],
		"updateTime": now.Format("01-02 15:04"),
		"imgs":       nativeGSCharacterImages(profile, resources),
		"weapon":     nativeGSWeaponRenderData(profile.Weapon, resources),
	}
	if request.Change != nil {
		data["dataSource"] = "面板变换"
	}
	splash, err := nativeGSCostumeSplash(profile, resources)
	if err != nil {
		return nil, fmt.Errorf("select Genshin costume splash: %w", err)
	}
	data["costumeSplash"] = splash

	dmgCalc, err := nativeGSDamageCalc(profile, request, resourceRoot)
	if err != nil {
		return nil, fmt.Errorf("calculate Genshin damage for %s: %w", character.Name, err)
	}

	changeProfile := any(nil)
	if request.Change != nil {
		changeProfile = request.Change.Summary()
	}
	return map[string]any{
		"uid":           uid,
		"game":          "gs",
		"data":          data,
		"attr":          nativeGSFormattedAttrs(profile),
		"elem":          character.Elem,
		"hsr_paths":     character.Weapon,
		"dmgCalc":       dmgCalc,
		"artisDetail":   artisDetail,
		"artisKeyTitle": nativeGSArtisKeyTitles(),
		"bodyClass":     "char-" + character.Name,
		"mode":          mode,
		"wCfg":          map[string]any{},
		"changeProfile": changeProfile,
	}, nil
}

func nativeGSReadJSON(path string, target any) error {
	content, err := readProfileResourceFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(content, target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func nativeGSRawNumber(raw json.RawMessage) float64 {
	if len(raw) == 0 {
		return 0
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil {
		return number
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		number, _ = strconv.ParseFloat(text, 64)
		return number
	}
	return 0
}

func nativeGSCalcPromote(level int) int {
	steps := []int{1, 20, 40, 50, 60, 70, 80, 90, 100}
	promote := 0
	for index := 0; index < len(steps); index++ {
		if index+1 < len(steps) && level >= steps[index] && level <= steps[index+1] {
			return promote
		}
		promote++
	}
	return promote
}

func nativeGSCheckedCostume(character *nativeGSCharacter, id int) int {
	switch costumes := character.Costume.(type) {
	case []int:
		for _, costume := range costumes {
			if costume == id {
				return id
			}
		}
	case []any:
		for _, costume := range costumes {
			if value, ok := costume.(float64); ok && int(value) == id {
				return id
			}
		}
	}
	return 0
}

func nativeGSAvatarTalent(character *nativeGSCharacter, levels map[string]int, cons int) map[string]nativeGSTalent {
	original := map[string]int{}
	fallback := []string{"a", "e", "q"}
	fallbackIndex := 0
	ids := make([]string, 0, len(levels))
	for id := range levels {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		left, _ := strconv.Atoi(ids[i])
		right, _ := strconv.Atoi(ids[j])
		return left < right
	})
	for _, id := range ids {
		if key := character.TalentID[id]; key != "" {
			original[key] = levels[id]
			continue
		}
		if fallbackIndex >= len(fallback) {
			continue
		}
		key := fallback[fallbackIndex]
		fallbackIndex++
		if _, exists := original[key]; !exists {
			original[key] = levels[id]
		}
	}
	result := map[string]nativeGSTalent{}
	mode := ""
	for _, key := range []string{"a", "e", "q"} {
		value, exists := original[key]
		if !exists || value == 0 {
			continue
		}
		level := value
		originalLevel := value
		plus := 0
		if key == "a" && character.ID == 10000033 {
			plus = 1
		}
		if key == "e" && character.ID == 10000114 {
			plus = 1
		}
		if mode != "level" && value > 10 {
			mode = "level"
		}
		if mode != "level" {
			level += plus
			level += nativeGSTalentConsBonus(character.TalentCons[key], cons)
		} else {
			originalLevel -= plus
			originalLevel -= nativeGSTalentConsBonus(character.TalentCons[key], cons)
		}
		if level > 15 {
			level = 15
		}
		result[key] = nativeGSTalent{Level: level, Original: originalLevel}
	}
	return result
}

func nativeGSTalentConsBonus(rule any, cons int) int {
	bonus := 0
	switch rule := rule.(type) {
	case float64:
		if cons >= int(rule) && rule > 0 {
			bonus = 3
		}
	case []any:
		for _, value := range rule {
			threshold, ok := value.(float64)
			if ok && cons >= int(threshold) {
				bonus += 3
			}
		}
	}
	return bonus
}

func nativeGSLoadWeapon(resources string, id, level int, promote *int, affixMap map[string]int) (*nativeGSWeapon, error) {
	for _, weaponType := range []string{"polearm", "catalyst", "sword", "bow", "claymore"} {
		var catalog map[string]struct {
			Name string `json:"name"`
			Star int    `json:"star"`
		}
		if err := nativeGSReadJSON(filepath.Join(resources, "meta-gs", "weapon", weaponType, "data.json"), &catalog); err != nil {
			return nil, err
		}
		entry, exists := catalog[strconv.Itoa(id)]
		if !exists {
			continue
		}
		var detail nativeGSWeaponDetail
		if err := nativeGSReadJSON(filepath.Join(resources, "meta-gs", "weapon", weaponType, entry.Name, "data.json"), &detail); err != nil {
			return nil, err
		}
		promoteLevel := 0
		if promote == nil {
			promoteLevel = nativeGSCalcPromote(level)
		} else {
			promoteLevel = *promote
		}
		if level < 20 {
			promoteLevel = 0
		}
		atkBase, bonusValue := nativeGSWeaponAttrAtLevel(detail, level, promoteLevel)
		affix := 1
		keys := make([]string, 0, len(affixMap))
		for key := range affixMap {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			affix = affixMap[keys[0]] + 1
		}
		return &nativeGSWeapon{
			ID: id, Name: entry.Name, Type: weaponType, Level: level, Promote: promoteLevel,
			Affix: affix, Star: entry.Star, AtkBase: atkBase, BonusKey: detail.Attr.BonusKey,
			BonusValue: bonusValue, Detail: detail,
		}, nil
	}
	return nil, fmt.Errorf("unknown weapon id %d", id)
}

func nativeGSWeaponAttrAtLevel(detail nativeGSWeaponDetail, level, promote int) (float64, float64) {
	steps := []int{1, 20, 40, 50, 60, 70, 80, 90}
	left, right := 1, 20
	currentPromote := 0
	for index := 0; index < len(steps)-1; index++ {
		if (promote == -1 || currentPromote == promote) && level >= steps[index] && level <= steps[index+1] {
			left, right = steps[index], steps[index+1]
			break
		}
		currentPromote++
	}
	leftKey := strconv.Itoa(left)
	leftPlus := leftKey + "+"
	valueLeft := detail.Attr.Atk[leftPlus]
	if valueLeft == 0 {
		valueLeft = detail.Attr.Atk[leftKey]
	}
	valueRight := detail.Attr.Atk[strconv.Itoa(right)]
	atkBase := valueLeft + (valueRight-valueLeft)*float64(level-left)/float64(right-left)
	bonusLeft := detail.Attr.BonusData[leftPlus]
	if bonusLeft == 0 {
		bonusLeft = detail.Attr.BonusData[leftKey]
	}
	bonusRight := detail.Attr.BonusData[strconv.Itoa(right)]
	stepCount := math.Ceil(float64(right-left) / 5)
	valueStep := (bonusRight - bonusLeft) / stepCount
	bonus := bonusLeft + (stepCount-math.Ceil(float64(right-level)/5))*valueStep
	return atkBase, bonus
}

func nativeGSArtifactPosition(equipType string) int {
	return map[string]int{
		"EQUIP_BRACER": 1, "EQUIP_NECKLACE": 2, "EQUIP_SHOES": 3,
		"EQUIP_RING": 4, "EQUIP_DRESS": 5,
		"生之花": 1, "死之羽": 2, "时之沙": 3, "空之杯": 4, "理之冠": 5,
	}[equipType]
}

func nativeGSArtifactFromRaw(itemID, position, star, rawLevel, mainID int, attrIDs []int, sets map[string]nativeGSArtifactSet, resources string) (*nativeGSArtifact, error) {
	if star == 0 {
		star = 5
	}
	artifact := &nativeGSArtifact{Level: min(20, rawLevel-1), Star: star, MainID: mainID, AttrIDs: attrIDs}
	id := strconv.Itoa(itemID)
	for _, set := range sets {
		for index, entry := range set.Idxs {
			entryID := strconv.Itoa(entry.ID)
			if entry.ID != itemID && !nativeGSMatchingArtifactID(id, entryID, position, index) {
				continue
			}
			artifact.Name = entry.Name
			artifact.Set = set.Name
			artifact.Img = fmt.Sprintf("meta-gs/artifact/imgs/%s/%d.webp", set.Name, position)
			break
		}
		if artifact.Name != "" {
			break
		}
	}
	if artifact.Name == "" {
		return nil, fmt.Errorf("unknown artifact id %d", itemID)
	}
	main, ok := nativeGSArtifactMain(mainID, artifact.Level, star)
	if !ok {
		return nil, fmt.Errorf("unknown artifact main stat %d", mainID)
	}
	artifact.Main = main
	artifact.Attrs = nativeGSArtifactSubs(attrIDs, resources)
	return artifact, nil
}

func nativeGSMatchingArtifactID(rawID, metaID string, position int, metaPosition string) bool {
	if len(rawID) != 5 || len(metaID) != 5 || rawID[:2] != metaID[:2] || strconv.Itoa(position) != metaPosition {
		return false
	}
	positions := map[byte]string{'4': "1", '2': "2", '5': "3", '1': "4", '3': "5"}
	return positions[rawID[3]] == strconv.Itoa(position)
}

var nativeGSArtiAttrMap = func() map[string]nativeGSArtiAttrConfig {
	basic := 3.885
	configs := map[string]nativeGSArtiAttrConfig{
		"atk":      {Title: "大攻击", Format: "pct", Calc: "pct", Value: basic * 1.5},
		"atkPlus":  {Title: "小攻击", Format: "comma", Base: "atk", Value: basic * 5},
		"def":      {Title: "大防御", Format: "pct", Calc: "pct", Value: basic * 1.875},
		"defPlus":  {Title: "小防御", Format: "comma", Base: "def", Value: basic * 6},
		"hp":       {Title: "大生命", Format: "pct", Calc: "pct", Value: basic * 1.5},
		"hpPlus":   {Title: "小生命", Format: "comma", Base: "hp", Value: basic * (1.875 * 41)},
		"cpct":     {Title: "暴击率", Format: "pct", Calc: "plus", Value: basic},
		"cdmg":     {Title: "暴击伤害", Format: "pct", Calc: "plus", Value: basic * 2},
		"mastery":  {Title: "元素精通", Format: "comma", Calc: "plus", Value: basic * 6},
		"recharge": {Title: "充能效率", Format: "pct", Calc: "plus", Value: basic * (1 / 0.6)},
		"dmg":      {Title: "元素伤害", Format: "pct", Calc: "plus", Value: basic * 1.5},
		"phy":      {Title: "物伤加成", Format: "pct", Calc: "plus", Value: basic * 1.875},
		"heal":     {Title: "治疗加成", Format: "pct", Calc: "plus", Value: basic * (1.5 / 1.3)},
	}
	return configs
}()

var nativeGSMainIDMap = map[int]string{
	10001: "hpPlus", 10002: "hp", 10003: "atkPlus", 10004: "atk", 10005: "defPlus", 10006: "def",
	10007: "recharge", 10008: "mastery", 12001: "atkPlus", 13001: "hpPlus", 13002: "hp",
	13003: "atkPlus", 13004: "atk", 13005: "defPlus", 13006: "def", 13007: "cpct", 13008: "cdmg",
	13009: "heal", 13010: "mastery", 14001: "hpPlus", 15001: "hpPlus", 15002: "hp", 15003: "atkPlus",
	15004: "atk", 15005: "defPlus", 15006: "def", 15007: "mastery", 15008: "pyro", 15009: "electro",
	15010: "cryo", 15011: "hydro", 15012: "anemo", 15013: "geo", 15014: "dendro", 15015: "phy",
	10990: "atk", 10980: "hp", 10970: "def", 10960: "recharge", 10950: "mastery",
	30990: "atk", 30980: "hp", 30970: "def", 30960: "cpct", 30950: "cdmg", 30940: "heal", 30930: "mastery",
	50990: "atk", 50980: "hp", 50970: "def", 50960: "pyro", 50950: "electro", 50940: "cryo",
	50930: "hydro", 50920: "anemo", 50910: "geo", 50900: "dendro", 50890: "phy", 50880: "mastery",
}

func nativeGSArtifactMain(id, level, star int) (nativeGSArtiLine, bool) {
	key := nativeGSMainIDMap[id]
	if key == "" {
		return nativeGSArtiLine{}, false
	}
	configKey := key
	if nativeGSIsElement(key) {
		configKey = "dmg"
	}
	config := nativeGSArtiAttrMap[configKey]
	positionEff := 1.0
	if key == "hpPlus" || key == "atkPlus" || key == "defPlus" {
		positionEff = 2
	}
	starEff := map[int]float64{1: 0.21, 2: 0.36, 3: 0.6, 4: 0.9, 5: 1}[star]
	if starEff == 0 {
		starEff = 1
	}
	return nativeGSArtiLine{Key: key, Value: config.Value * (1.2 + 0.34*float64(level)) * positionEff * starEff}, true
}

func nativeGSF32(value float64) float64 { return float64(float32(value)) }

var nativeGSArtifactRolls = map[int]nativeGSRoll{
	501021: {Key: "hpPlus", Value: nativeGSF32(209.13)}, 501022: {Key: "hpPlus", Value: nativeGSF32(239)},
	501023: {Key: "hpPlus", Value: nativeGSF32(268.88)}, 501024: {Key: "hpPlus", Value: nativeGSF32(298.75)},
	501031: {Key: "hp", Value: nativeGSF32(0.0408)}, 501032: {Key: "hp", Value: nativeGSF32(0.0466)},
	501033: {Key: "hp", Value: nativeGSF32(0.0525)}, 501034: {Key: "hp", Value: nativeGSF32(0.0583)},
	501051: {Key: "atkPlus", Value: nativeGSF32(13.62)}, 501052: {Key: "atkPlus", Value: nativeGSF32(15.56)},
	501053: {Key: "atkPlus", Value: nativeGSF32(17.51)}, 501054: {Key: "atkPlus", Value: nativeGSF32(19.45)},
	501061: {Key: "atk", Value: nativeGSF32(0.0408)}, 501062: {Key: "atk", Value: nativeGSF32(0.0466)},
	501063: {Key: "atk", Value: nativeGSF32(0.0525)}, 501064: {Key: "atk", Value: nativeGSF32(0.0583)},
	501081: {Key: "defPlus", Value: nativeGSF32(16.2)}, 501082: {Key: "defPlus", Value: nativeGSF32(18.52)},
	501083: {Key: "defPlus", Value: nativeGSF32(20.83)}, 501084: {Key: "defPlus", Value: nativeGSF32(23.15)},
	501091: {Key: "def", Value: nativeGSF32(0.051)}, 501092: {Key: "def", Value: nativeGSF32(0.0583)},
	501093: {Key: "def", Value: nativeGSF32(0.0656)}, 501094: {Key: "def", Value: nativeGSF32(0.0729)},
	501231: {Key: "recharge", Value: nativeGSF32(0.0453)}, 501232: {Key: "recharge", Value: nativeGSF32(0.0518)},
	501233: {Key: "recharge", Value: nativeGSF32(0.0583)}, 501234: {Key: "recharge", Value: nativeGSF32(0.0648)},
	501241: {Key: "mastery", Value: nativeGSF32(16.32)}, 501242: {Key: "mastery", Value: nativeGSF32(18.65)},
	501243: {Key: "mastery", Value: nativeGSF32(20.98)}, 501244: {Key: "mastery", Value: nativeGSF32(23.31)},
	501201: {Key: "cpct", Value: nativeGSF32(0.0272)}, 501202: {Key: "cpct", Value: nativeGSF32(0.0311)},
	501203: {Key: "cpct", Value: nativeGSF32(0.035)}, 501204: {Key: "cpct", Value: nativeGSF32(0.0389)},
	501221: {Key: "cdmg", Value: nativeGSF32(0.0544)}, 501222: {Key: "cdmg", Value: nativeGSF32(0.0622)},
	501223: {Key: "cdmg", Value: nativeGSF32(0.0699)}, 501224: {Key: "cdmg", Value: nativeGSF32(0.0777)},
}

func nativeGSArtifactSubs(ids []int, resources string) []nativeGSArtiLine {
	result := []nativeGSArtiLine{}
	indexes := map[string]int{}
	for _, id := range ids {
		roll, exists := nativeGSArtifactRoll(resources, id)
		if !exists {
			continue
		}
		index, exists := indexes[roll.Key]
		if !exists {
			index = len(result)
			indexes[roll.Key] = index
			result = append(result, nativeGSArtiLine{Key: roll.Key})
		}
		config := nativeGSArtiAttrMap[roll.Key]
		multiplier := 1.0
		if config.Format == "pct" {
			multiplier = 100
		}
		result[index].Value += roll.Value * multiplier
		result[index].UpNum++
		result[index].Eff += roll.Value / config.Value * multiplier
	}
	return result
}

func nativeGSCalculateAttrs(profile *nativeGSProfile, resources string) {
	profile.Attr = map[string]*nativeGSAttrValue{}
	profile.Base = map[string]float64{}
	for _, key := range []string{"atk", "def", "hp", "mastery", "recharge", "cpct", "cdmg", "dmg", "phy", "heal", "shield", "coloringDmg"} {
		profile.Attr[key] = &nativeGSAttrValue{}
		profile.Base[key] = 0
	}
	nativeGSAddAttr(profile, "recharge", 100, true)
	nativeGSAddAttr(profile, "cpct", 5, true)
	nativeGSAddAttr(profile, "cdmg", 50, true)
	nativeGSAddCharacterAttr(profile)
	for key, value := range nativeGSCharacterStaticBuffs(resources, profile.Character.Name) {
		nativeGSAddAttr(profile, key, value, false)
	}
	nativeGSAddWeaponAttr(profile)
	for key, value := range nativeGSWeaponStaticBuffs(resources, profile.Weapon.Type, profile.Weapon.Name, profile.Weapon.Affix) {
		nativeGSAddAttr(profile, key, value, false)
	}
	for _, position := range []int{1, 2, 3, 4, 5} {
		artifact := profile.Artifacts[position]
		if artifact == nil {
			continue
		}
		nativeGSAddArtifactLine(profile, artifact.Main)
		for _, line := range artifact.Attrs {
			nativeGSAddArtifactLine(profile, line)
		}
	}
	setCounts := nativeGSSetCounts(profile)
	for _, set := range nativeGSSetOrder(profile) {
		count := setCounts[set]
		if count < 2 {
			continue
		}
		activations := []int{2}
		if count >= 4 {
			activations = append(activations, 4)
		}
		for _, activation := range activations {
			for _, buff := range nativeGSArtifactSetBuffs(resources, set, activation) {
				if buff.Elem != "" && !nativeGSSameElement(profile.Character.Elem, buff.Elem) {
					continue
				}
				for key, value := range buff.Data {
					nativeGSAddAttr(profile, key, value, false)
				}
			}
		}
	}
}

func nativeGSAddAttr(profile *nativeGSProfile, key string, value float64, isBase bool) {
	if attr := profile.Attr[key]; attr != nil {
		attr.Plus += value
		if isBase {
			profile.Base[key] += value
		}
		return
	}
	for baseKey, attr := range profile.Attr {
		if strings.HasPrefix(key, baseKey) {
			suffix := strings.TrimPrefix(key, baseKey)
			switch suffix {
			case "Base":
				attr.Base += value
				profile.Base[baseKey] += value
				return
			case "Plus":
				attr.Plus += value
				if isBase {
					profile.Base[baseKey] += value
				}
				return
			case "Pct":
				attr.Pct += value
				if isBase {
					profile.Base[baseKey] += value
				}
				return
			case "Inc":
				attr.Inc += value
				if isBase {
					profile.Base[baseKey] += value
				}
				return
			}
		}
	}
}

func nativeGSAddCharacterAttr(profile *nativeGSProfile) {
	character := profile.Character
	steps := []int{1, 20, 40, 50, 60, 70, 80, 90, 100}
	left, right := 0, 0
	currentPromote := 0
	for index := 0; index < len(steps)-1; index++ {
		if currentPromote == profile.Promote && profile.Level >= steps[index] && profile.Level <= steps[index+1] {
			left, right = steps[index], steps[index+1]
			break
		}
		currentPromote++
	}
	leftDetails := character.Attr.Details[strconv.Itoa(left)+"+"]
	if len(leftDetails) == 0 {
		leftDetails = character.Attr.Details[strconv.Itoa(left)]
	}
	rightDetails := character.Attr.Details[strconv.Itoa(right)]
	valueAt := func(index int, stepped bool) float64 {
		if len(leftDetails) <= index || len(rightDetails) <= index {
			return 0
		}
		leftValue, rightValue := leftDetails[index], rightDetails[index]
		if !stepped {
			return leftValue + (rightValue-leftValue)*float64(profile.Level-left)/float64(right-left)
		}
		return leftValue + (rightValue-leftValue)*math.Floor(float64(profile.Level-left)/5)/math.Round(float64(right-left)/5)
	}
	nativeGSAddAttr(profile, "hpBase", valueAt(0, false), true)
	nativeGSAddAttr(profile, "atkBase", valueAt(1, false), true)
	nativeGSAddAttr(profile, "defBase", valueAt(2, false), true)
	if len(character.Attr.Keys) > 3 {
		key := character.Attr.Keys[3]
		isBase := !strings.Contains(key, "hp") && !strings.Contains(key, "atk") && !strings.Contains(key, "def")
		nativeGSAddAttr(profile, key, valueAt(3, true), isBase)
	}
}

func nativeGSAddWeaponAttr(profile *nativeGSProfile) {
	weapon := profile.Weapon
	nativeGSAddAttr(profile, "atkBase", weapon.AtkBase, false)
	if weapon.BonusKey != "" {
		nativeGSAddAttr(profile, weapon.BonusKey, weapon.BonusValue, false)
	}
}

func nativeGSAddArtifactLine(profile *nativeGSProfile, line nativeGSArtiLine) {
	key := line.Key
	if nativeGSIsElement(key) {
		if profile.Character.Elem == key {
			key = "dmg"
		} else if key == "electro" || key == "pyro" || key == "hydro" || key == "cryo" {
			key = "coloringDmg"
		}
	}
	if key == "atk" || key == "hp" || key == "def" {
		key += "Pct"
	}
	nativeGSAddAttr(profile, key, line.Value, false)
}

func nativeGSFormattedAttrs(profile *nativeGSProfile) map[string]any {
	result := map[string]any{}
	for _, key := range []string{"hp", "def", "atk", "mastery"} {
		fix := 1
		if key == "hp" {
			fix = 0
		}
		total := profile.Attr[key].total()
		result[key] = nativeGSComma(total, fix)
		result[key+"Base"] = nativeGSComma(profile.Base[key], fix)
		result[key+"Plus"] = nativeGSComma(total-profile.Base[key], fix)
	}
	for _, key := range []string{"cpct", "cdmg", "recharge", "dmg"} {
		displayKey := key
		if key == "dmg" && profile.Attr["phy"].total() > profile.Attr["dmg"].total() {
			displayKey = "phy"
		}
		total := profile.Attr[displayKey].total()
		result[key] = nativeGSPct(total, 1)
		result[key+"Base"] = nativeGSPct(profile.Base[displayKey], 1)
		result[key+"Plus"] = nativeGSPct(total-profile.Base[displayKey], 1)
	}
	return result
}

func nativeGSSetCounts(profile *nativeGSProfile) map[string]int {
	counts := map[string]int{}
	for _, position := range []int{1, 2, 3, 4, 5} {
		if artifact := profile.Artifacts[position]; artifact != nil {
			counts[artifact.Set]++
		}
	}
	return counts
}

func nativeGSSetOrder(profile *nativeGSProfile) []string {
	seen := map[string]bool{}
	var order []string
	for _, position := range []int{1, 2, 3, 4, 5} {
		if artifact := profile.Artifacts[position]; artifact != nil && !seen[artifact.Set] {
			seen[artifact.Set] = true
			order = append(order, artifact.Set)
		}
	}
	return order
}

func nativeGSArtisDetail(profile *nativeGSProfile, resources string) map[string]any {
	config := nativeGSScoreConfigFor(profile, resources)
	artifacts := map[string]any{}
	totalMark := 0.0
	for _, position := range []int{1, 2, 3, 4, 5} {
		artifact := profile.Artifacts[position]
		if artifact == nil {
			continue
		}
		mark := nativeGSArtifactMark(config, position, artifact, profile.Character.Elem)
		totalMark += mark
		attrs := make([]any, 0, len(artifact.Attrs))
		for _, line := range artifact.Attrs {
			attrs = append(attrs, nativeGSFormatArtiLine(line, config.Attrs, false))
		}
		artifacts[strconv.Itoa(position)] = map[string]any{
			"name": artifact.Name, "set": artifact.Set, "img": artifact.Img, "level": artifact.Level,
			"main": nativeGSFormatArtiLine(artifact.Main, config.Attrs, true), "attrs": attrs,
			"_mark": mark, "mark": nativeGSComma(mark, 1), "markClass": nativeGSMarkClass(mark),
		}
	}
	profile.ArtisMarkClass = nativeGSMarkClass(totalMark / 5)
	setCounts := nativeGSSetCounts(profile)
	sets := map[string]any{}
	names := []any{}
	imgs := []any{}
	for _, set := range nativeGSSetOrder(profile) {
		count := setCounts[set]
		if count < 2 {
			continue
		}
		if count >= 4 {
			count = 4
		} else {
			count = 2
		}
		sets[set] = count
		names = append(names, set)
		imgs = append(imgs, fmt.Sprintf("meta-gs/artifact/imgs/%s/1.webp", set))
	}
	charWeight := map[string]any{}
	for key, attr := range config.Attrs {
		charWeight[key] = attr.Weight
	}
	return map[string]any{
		"classTitle": config.ClassTitle,
		"artis":      artifacts,
		"mark":       nativeGSComma(totalMark, 1),
		"_mark":      totalMark,
		"markClass":  profile.ArtisMarkClass,
		"sets":       sets,
		"names":      names,
		"imgs":       imgs,
		"charWeight": charWeight,
		"allAttr":    nativeGSAllAttrs(profile),
	}
}

func nativeGSScoreConfigFor(profile *nativeGSProfile, resources string) nativeGSScoreConfig {
	classTitle, weights := nativeGSArtisScoreCfg(profile, resources)
	config := nativeGSScoreConfig{ClassTitle: classTitle, Weights: weights, Attrs: map[string]nativeGSScoreAttr{}}
	baseAttr := profile.Character.BaseAttr
	if len(baseAttr) == 0 {
		baseAttr = map[string]float64{"hp": 14000, "atk": 230, "def": 700}
	}
	for key, attr := range nativeGSArtiAttrMap {
		weightKey := key
		if attr.Base != "" {
			weightKey = attr.Base
		}
		weight := weights[weightKey]
		if weight == 0 {
			continue
		}
		score := nativeGSScoreAttr{Weight: weight, FixWeight: weight, Mark: weight / attr.Value}
		if attr.Base != "" {
			plus := 0.0
			if attr.Base == "atk" {
				plus = 520
			}
			score.Mark = weight / nativeGSArtiAttrMap[attr.Base].Value / (baseAttr[attr.Base] + plus) * 100
			score.FixWeight = weight * attr.Value / nativeGSArtiAttrMap[attr.Base].Value / (baseAttr[attr.Base] + plus) * 100
		}
		config.Attrs[key] = score
	}
	config.PosMax = nativeGSPositionMaxMarks(config.Attrs)
	return config
}

func nativeGSPositionMaxMarks(attrs map[string]nativeGSScoreAttr) map[string]float64 {
	mainAttrs := map[int][]string{
		3: {"atk", "def", "hp", "mastery", "recharge"},
		4: {"atk", "def", "hp", "mastery", "dmg", "phy"},
		5: {"atk", "def", "hp", "mastery", "heal", "cpct", "cdmg"},
	}
	subAttrs := []string{"atk", "atkPlus", "def", "defPlus", "hp", "hpPlus", "mastery", "recharge", "cpct", "cdmg"}
	result := map[string]float64{}
	for position := 1; position <= 5; position++ {
		total, mainMark := 0.0, 0.0
		mainAttr := ""
		if position == 1 {
			mainAttr = "hpPlus"
		} else if position == 2 {
			mainAttr = "atkPlus"
		} else {
			candidates := nativeGSMaxAttrs(attrs, mainAttrs[position], 1, "")
			if len(candidates) > 0 {
				mainAttr = candidates[0]
				mainMark = attrs[mainAttr].FixWeight
				total += mainMark * 2
			} else if len(mainAttrs[position]) > 0 {
				mainAttr = mainAttrs[position][0]
			}
		}
		subs := nativeGSMaxAttrs(attrs, subAttrs, 4, mainAttr)
		for index, key := range subs {
			multiplier := 1.0
			if index == 0 {
				multiplier = 6
			}
			total += attrs[key].FixWeight * multiplier
		}
		result[strconv.Itoa(position)] = total
		result["m"+strconv.Itoa(position)] = mainMark
	}
	return result
}

func nativeGSMaxAttrs(attrs map[string]nativeGSScoreAttr, candidates []string, maxLen int, banned string) []string {
	type candidate struct {
		key  string
		mark float64
	}
	var values []candidate
	for _, key := range candidates {
		if key == banned {
			continue
		}
		attr, exists := attrs[key]
		if exists {
			values = append(values, candidate{key: key, mark: attr.FixWeight})
		}
	}
	sort.SliceStable(values, func(i, j int) bool { return values[i].mark < values[j].mark })
	for left, right := 0, len(values)-1; left < right; left, right = left+1, right-1 {
		values[left], values[right] = values[right], values[left]
	}
	if len(values) > maxLen {
		values = values[:maxLen]
	}
	result := make([]string, len(values))
	for index, value := range values {
		result[index] = value.key
	}
	return result
}

func nativeGSArtifactMark(config nativeGSScoreConfig, position int, artifact *nativeGSArtifact, elem string) float64 {
	if artifact.Main.Key == "" {
		return 0
	}
	result, fixPct := 0.0, 1.0
	key := artifact.Main.Key
	if position >= 3 {
		mainKey := key
		if key != "recharge" {
			if position == 4 && nativeGSSameElement(elem, key) {
				mainKey = "dmg"
			}
			maxMain := config.PosMax["m"+strconv.Itoa(position)]
			if maxMain > 0 {
				fixPct = max(0, min(1, config.Attrs[mainKey].Weight/maxMain))
			}
			if (mainKey == "atk" || mainKey == "hp" || mainKey == "def") && config.Attrs[mainKey].Weight >= 75 {
				fixPct = 1
			}
		}
		result += config.Attrs[mainKey].Mark * artifact.Main.Value / 4
	}
	for _, line := range artifact.Attrs {
		result += config.Attrs[line.Key].Mark * line.Value
	}
	maxMark := config.PosMax[strconv.Itoa(position)]
	if maxMark <= 0 {
		return 0
	}
	return result * (1 + fixPct) / 2 / maxMark * 66
}

func nativeGSFormatArtiLine(line nativeGSArtiLine, scoreAttrs map[string]nativeGSScoreAttr, isMain bool) map[string]any {
	configKey := line.Key
	isDamage := nativeGSIsElement(line.Key)
	if isDamage {
		configKey = "dmg"
	}
	config := nativeGSArtiAttrMap[configKey]
	value := nativeGSComma(line.Value, 1)
	if config.Format == "pct" {
		value = nativeGSPct(line.Value, 1)
	}
	result := map[string]any{"key": line.Key, "value": value, "upNum": line.UpNum}
	if line.Eff == 0 {
		result["eff"] = "-"
	} else {
		result["eff"] = nativeGSComma(line.Eff/0.85, 1)
	}
	if scoreAttrs != nil {
		scoreKey := line.Key
		if isDamage {
			scoreKey = "dmg"
		}
		mark := scoreAttrs[scoreKey].Mark * line.Value
		if isMain {
			mark = mark/4 + 0.01
		}
		result["mark"] = nativeGSComma(mark, 0)
		result["_mark"] = mark
	}
	return result
}

func nativeGSAllAttrs(profile *nativeGSProfile) []any {
	type aggregate struct {
		line  nativeGSArtiLine
		order int
	}
	aggregates := map[string]*aggregate{}
	order := 0
	for _, position := range []int{1, 2, 3, 4, 5} {
		artifact := profile.Artifacts[position]
		if artifact == nil {
			continue
		}
		for _, line := range artifact.Attrs {
			entry := aggregates[line.Key]
			if entry == nil {
				entry = &aggregate{line: nativeGSArtiLine{Key: line.Key}, order: order}
				order++
				aggregates[line.Key] = entry
			}
			entry.line.Value += line.Value
			if line.Eff != 0 && line.UpNum != 0 {
				entry.line.Eff += line.Eff
				entry.line.UpNum += line.UpNum
			}
		}
	}
	values := make([]*aggregate, 0, len(aggregates))
	for _, entry := range aggregates {
		values = append(values, entry)
	}
	sort.SliceStable(values, func(i, j int) bool { return values[i].line.Eff < values[j].line.Eff })
	for left, right := 0, len(values)-1; left < right; left, right = left+1, right-1 {
		values[left], values[right] = values[right], values[left]
	}
	result := make([]any, 0, 9)
	for _, entry := range values {
		if len(result) == 9 {
			break
		}
		result = append(result, nativeGSFormatArtiLine(entry.line, nil, false))
	}
	for len(result) < 9 {
		result = append(result, map[string]any{})
	}
	return result
}

func nativeGSMarkClass(mark float64) string {
	for _, item := range []struct {
		name  string
		limit float64
	}{{"D", 7}, {"C", 14}, {"B", 21}, {"A", 28}, {"S", 35}, {"SS", 42}, {"SSS", 49}, {"ACE", 56}, {"MAX", 70}} {
		if mark < item.limit {
			return item.name
		}
	}
	return ""
}

func nativeGSArtisKeyTitles() map[string]any {
	result := map[string]any{}
	for key, config := range nativeGSArtiAttrMap {
		result[key] = config.Title
	}
	for key, name := range map[string]string{
		"anemo": "风", "geo": "岩", "electro": "雷", "dendro": "草", "pyro": "火", "hydro": "水", "cryo": "冰",
	} {
		result[key] = name + "伤加成"
	}
	return result
}

func nativeGSIsElement(key string) bool {
	switch key {
	case "anemo", "geo", "electro", "dendro", "pyro", "hydro", "cryo":
		return true
	default:
		return false
	}
}

func nativeGSSameElement(left, right string) bool {
	if left == right {
		return nativeGSIsElement(left)
	}
	names := map[string]string{"anemo": "风", "geo": "岩", "electro": "雷", "dendro": "草", "pyro": "火", "hydro": "水", "cryo": "冰"}
	return names[left] == right || left == names[right]
}

func nativeGSCharacterImages(profile *nativeGSProfile, resources string) map[string]any {
	character := profile.Character
	base := "/meta-gs/character/" + character.Name + "/"
	result := map[string]any{
		"face": base + "imgs/face.webp", "side": base + "imgs/side.webp", "gacha": base + "imgs/gacha.webp",
		"splash": base + "imgs/splash.webp", "card": base + "imgs/card.webp", "banner": base + "imgs/banner.webp",
		"a": "/common/item/atk-" + character.Weapon + ".webp",
	}
	if profile.Costume != 0 {
		for _, key := range []string{"face", "side", "splash"} {
			candidate := base + "imgs/" + key + "2.webp"
			path := filepath.Join(resources, "meta-gs", "character", character.Name, "imgs", key+"2.webp")
			if nativeGSFileExists(path) {
				result[key] = candidate
			}
		}
	}
	if nativeGSFileExists(filepath.Join(resources, "meta-gs", "character", character.Name, "imgs", "face-q.webp")) {
		result["qFace"] = base + "imgs/face-q.webp"
	} else {
		result["qFace"] = result["face"]
	}
	for index := 1; index <= 6; index++ {
		result["cons"+strconv.Itoa(index)] = fmt.Sprintf("%sicons/cons-%d.webp", base, index)
	}
	for index := 0; index <= 4; index++ {
		result["passive"+strconv.Itoa(index)] = fmt.Sprintf("%sicons/passive-%d.webp", base, index)
	}
	for _, key := range []string{"e", "q"} {
		cons := nativeGSTalentConsLevel(character.TalentCons[key])
		if cons > 0 {
			result[key] = result["cons"+strconv.Itoa(cons)]
		} else {
			result[key] = base + "icons/talent-" + key + ".webp"
		}
	}
	return result
}

func nativeGSTalentConsLevel(rule any) int {
	switch rule := rule.(type) {
	case float64:
		return int(rule)
	case []any:
		if len(rule) > 0 {
			value, _ := rule[len(rule)-1].(float64)
			return int(value)
		}
	}
	return 0
}

func nativeGSWeaponRenderData(weapon *nativeGSWeapon, resources string) map[string]any {
	base := fmt.Sprintf("meta-gs/weapon/%s/%s/", weapon.Type, weapon.Name)
	weaponAbbr := nativeGSWeaponAbbr(resources, weapon.Name)
	if weaponAbbr == "" {
		weaponAbbr = weapon.Detail.Abbr
	}
	abbr := weapon.Name
	if nativeGSStringLength(abbr) > 4 && weaponAbbr != "" {
		abbr = weaponAbbr
	}
	shortName := strings.NewReplacer("「", "", "」", "").Replace(weapon.Name)
	if nativeGSStringLength(shortName) > 8 && weaponAbbr != "" {
		shortName = weaponAbbr
	}
	attrs := map[string]any{"atkBase": nativeGSComma(weapon.AtkBase, 1)}
	if weapon.BonusKey != "" {
		if weapon.BonusKey == "mastery" {
			attrs[weapon.BonusKey] = nativeGSComma(weapon.BonusValue, 1)
		} else {
			attrs[weapon.BonusKey] = nativeGSPct(weapon.BonusValue, 1)
		}
	}
	description := nativeGSWeaponDescFix(resources, weapon.Name)
	if description == "" {
		description = weapon.Detail.AffixData.Text
	}
	description = nativeGSAffixPattern.ReplaceAllStringFunc(description, func(placeholder string) string {
		match := nativeGSAffixPattern.FindStringSubmatch(placeholder)
		values := weapon.Detail.AffixData.Datas[match[1]]
		if weapon.Affix <= 0 || weapon.Affix > len(values) {
			return "<nobr></nobr>"
		}
		return "<nobr>" + values[weapon.Affix-1] + "</nobr>"
	})
	return map[string]any{
		"id": weapon.ID, "name": weapon.Name, "level": weapon.Level, "promote": weapon.Promote,
		"affix": weapon.Affix, "bonusKey": weapon.BonusKey, "star": weapon.Star, "abbr": abbr,
		"type": weapon.Type, "img": base + "icon.webp",
		"imgs":  map[string]any{"icon": base + "icon.webp", "icon2": base + "awaken.webp", "gacha": base + "gacha.webp"},
		"sName": shortName, "splash": base + "gacha.webp", "attrs": attrs,
		"desc": map[string]any{"name": "", "desc": description},
	}
}

func nativeGSStringLength(value string) int { return len(utf16.Encode([]rune(value))) }

func nativeGSCostumeSplash(profile *nativeGSProfile, resources string) (string, error) {
	name := profile.Character.Name
	talent := ""
	for _, key := range []string{"a", "e", "q"} {
		talent += strconv.Itoa(profile.Talent[key].Original)
	}
	isSuper := profile.Cons == 6 || profile.ArtisMarkClass == "ACE" || profile.ArtisMarkClass == "MAX" || talent == "101010"
	normal := "profile/normal-character/" + name
	costume := ""
	if profile.Costume != 0 {
		costume = "2"
	}
	fallbacks := []string{
		"meta-gs/character/" + name + "/imgs/splash0.webp",
		"meta-gs/character/" + name + "/imgs/splash" + costume + ".webp",
		"/meta-gs/character/" + name + "/imgs/splash.webp",
	}
	if isSuper {
		return nativeGSRandomImage(resources, []string{"profile/super-character/" + name, normal}, fallbacks)
	}
	return nativeGSRandomImage(resources, []string{normal}, fallbacks[1:])
}

func nativeGSRandomImage(resources string, paths, fallbacks []string) (string, error) {
	for _, imagePath := range paths {
		var candidates []string
		for _, extension := range []string{"webp", "png"} {
			candidate := imagePath + "." + extension
			if nativeGSFileExists(filepath.Join(resources, filepath.FromSlash(candidate))) {
				candidates = append(candidates, candidate)
			}
		}
		directory := filepath.Join(resources, filepath.FromSlash(imagePath))
		if entries, err := os.ReadDir(directory); err == nil {
			// os.ReadDir(path), like Node's fs.readdirSync on the reference
			// runtime, returns filename-sorted entries.
			for _, entry := range entries {
				name := entry.Name()
				if strings.HasSuffix(name, ".png") || strings.HasSuffix(name, ".webp") {
					candidates = append(candidates, imagePath+"/"+nativeGSEncodeURIComponent(name))
				}
			}
		}
		if len(candidates) > 0 {
			index := nativeGSRandomIndex(len(candidates))
			if index < 0 || index >= len(candidates) {
				return "", fmt.Errorf("random index %d is outside %d candidates", index, len(candidates))
			}
			return candidates[index], nil
		}
	}
	for _, fallback := range fallbacks {
		if nativeGSFileExists(filepath.Join(resources, filepath.FromSlash(strings.TrimPrefix(fallback, "/")))) {
			return fallback, nil
		}
	}
	return "", nil
}

func nativeGSEncodeURIComponent(value string) string {
	const hexadecimal = "0123456789ABCDEF"
	var result strings.Builder
	for _, b := range []byte(value) {
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || strings.ContainsRune("-_.!~*'()", rune(b)) {
			result.WriteByte(b)
		} else {
			result.WriteByte('%')
			result.WriteByte(hexadecimal[b>>4])
			result.WriteByte(hexadecimal[b&15])
		}
	}
	return result.String()
}

func nativeGSFileExists(path string) bool {
	return profileResourceExists(path)
}

func nativeGSStringsToAny(values []string) []any {
	result := make([]any, len(values))
	for index, value := range values {
		result[index] = value
	}
	return result
}

func nativeGSComma(number float64, fix int) string {
	fixed := nativeGSFixed(number, fix)
	parsed, err := strconv.ParseFloat(fixed, 64)
	if err == nil {
		fixed = strconv.FormatFloat(parsed, 'f', -1, 64)
	}
	integer, decimal := fixed, ""
	if dot := strings.IndexByte(fixed, '.'); dot >= 0 {
		integer, decimal = fixed[:dot], fixed[dot+1:]
	}
	sign := ""
	digits := integer
	if strings.HasPrefix(digits, "-") {
		sign, digits = "-", digits[1:]
	}
	for index := len(digits) - 3; index > 0; index -= 3 {
		digits = digits[:index] + "," + digits[index:]
	}
	integer = sign + digits
	if fix > 0 {
		if decimal == "" {
			decimal = strings.Repeat("0", fix)
		}
		return integer + "." + decimal
	}
	return integer
}

func nativeGSPct(number float64, fix int) string { return nativeGSFixed(number, fix) + "%" }

func nativeGSFixed(number float64, fix int) string {
	if math.IsNaN(number) || math.IsInf(number, 0) || fix < 0 {
		return strconv.FormatFloat(number, 'f', fix, 64)
	}
	negative := math.Signbit(number) && number != 0
	if negative {
		number = -number
	}
	// ECMAScript toFixed chooses the larger integer when the exact binary
	// value is equally close to two decimal candidates. Working with a rational
	// avoids introducing a second rounding while scaling the float.
	value := new(big.Rat).SetFloat64(number)
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(fix)), nil)
	numerator := new(big.Int).Mul(value.Num(), scale)
	denominator := value.Denom()
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(numerator, denominator, remainder)
	if new(big.Int).Lsh(new(big.Int).Set(remainder), 1).Cmp(denominator) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	result := quotient.String()
	if fix > 0 {
		if len(result) <= fix {
			result = strings.Repeat("0", fix-len(result)+1) + result
		}
		point := len(result) - fix
		result = result[:point] + "." + result[point:]
	}
	if negative {
		result = "-" + result
	}
	return result
}
