package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/dmg"
)

var (
	nativeSRPointSuffixPattern = regexp.MustCompile(`1?\d{4}(\d{3})`)
	nativeSRTreeSuffixPattern  = regexp.MustCompile(`([12][01][0-9])$`)
	nativeSRWeaponDescPattern  = regexp.MustCompile(`\$(\d)\[(i|f1|f2)\](%?)`)
)

type nativeSRInt int

func (value *nativeSRInt) UnmarshalJSON(encoded []byte) error {
	parsed, err := strconv.Atoi(strings.Trim(strings.TrimSpace(string(encoded)), `"`))
	if err != nil {
		return err
	}
	*value = nativeSRInt(parsed)
	return nil
}

type nativeSRCharacterIndex struct {
	ID         nativeSRInt       `json:"id"`
	Name       string            `json:"name"`
	Elem       string            `json:"elem"`
	Weapon     string            `json:"weapon"`
	TalentID   map[string]string `json:"talentId"`
	TalentCons map[string]any    `json:"talentCons"`
}

type nativeSRLevelAttr struct {
	Attrs map[string]float64 `json:"attrs"`
	Grow  map[string]float64 `json:"grow"`
}

// nativeSRLevelAttrs accepts both the object form (promotion index as key) and
// the array form used by newer characters, whose entries carry their promotion.
type nativeSRLevelAttrs map[string]nativeSRLevelAttr

func (attrs *nativeSRLevelAttrs) UnmarshalJSON(encoded []byte) error {
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*attrs = nil
		return nil
	}
	if trimmed[0] != '[' {
		var object map[string]nativeSRLevelAttr
		if err := json.Unmarshal(trimmed, &object); err != nil {
			return err
		}
		*attrs = object
		return nil
	}
	var items []struct {
		Promote *int               `json:"promote"`
		Attrs   map[string]float64 `json:"attrs"`
		Grow    map[string]float64 `json:"grow"`
	}
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return err
	}
	result := make(nativeSRLevelAttrs, len(items))
	for index, item := range items {
		key := strconv.Itoa(index)
		if item.Promote != nil {
			key = strconv.Itoa(*item.Promote)
		}
		result[key] = nativeSRLevelAttr{Attrs: item.Attrs, Grow: item.Grow}
	}
	*attrs = result
	return nil
}

type nativeSRTalentTable struct {
	Name   string    `json:"name"`
	Values []float64 `json:"values"`
}

type nativeSRTalent struct {
	Desc   string                         `json:"desc"`
	Tables map[string]nativeSRTalentTable `json:"tables"`
}

type nativeSRCharacter struct {
	ID       int                `json:"id"`
	Name     string             `json:"name"`
	Abbr     string             `json:"abbr"`
	Elem     string             `json:"elem"`
	Weapon   string             `json:"weapon"`
	BaseAttr map[string]float64 `json:"baseAttr"`
	Attr     nativeSRLevelAttrs `json:"attr"`
	Tree     map[string]struct {
		Key   string  `json:"key"`
		Value float64 `json:"value"`
	} `json:"tree"`
	Talent     map[string]nativeSRTalent `json:"talent"`
	TalentCons map[string]any            `json:"talentCons"`
	Cons       map[string]struct {
		Desc string `json:"desc"`
	} `json:"cons"`
}

type nativeSRWeaponSummary struct {
	ID   int    `json:"-"`
	Name string `json:"name"`
	Type string `json:"type"`
	Star int    `json:"star"`
	Abbr string `json:"abbr"`
}

type nativeSRWeapon struct {
	Name     string             `json:"name"`
	Type     string             `json:"type"`
	Star     int                `json:"star"`
	Abbr     string             `json:"abbr"`
	GrowAttr map[string]float64 `json:"growAttr"`
	Attr     nativeSRLevelAttrs `json:"attr"`
	Skill    struct {
		Name   string               `json:"name"`
		Desc   string               `json:"desc"`
		Tables map[string][]float64 `json:"tables"`
	} `json:"skill"`
}

type nativeSRArtifactPiece struct {
	Name string         `json:"name"`
	IDs  map[string]int `json:"ids"`
	Set  string         `json:"-"`
	Idx  string         `json:"-"`
}

type nativeSRArtifactSet struct {
	Name   string                           `json:"name"`
	Skills map[string]string                `json:"skills"`
	Idxs   map[string]nativeSRArtifactPiece `json:"idxs"`
}

type nativeSRAffixCurve struct {
	Base float64 `json:"base"`
	Step float64 `json:"step"`
}

type nativeSRSubAffixCurve struct {
	Key  string  `json:"key"`
	Base float64 `json:"base"`
	Step float64 `json:"step"`
}

type nativeSRStarData struct {
	Main map[string]nativeSRAffixCurve    `json:"main"`
	Sub  map[string]nativeSRSubAffixCurve `json:"sub"`
}

type nativeSRArtifactMeta struct {
	MainIdx  map[string]map[string]string `json:"mainIdx"`
	StarData map[string]nativeSRStarData  `json:"starData"`
}

type nativeSRResources struct {
	root          string
	char          nativeSRCharacter
	charIndex     nativeSRCharacterIndex
	weapons       map[string]nativeSRWeaponSummary
	weaponAbbr    map[string]string
	artifactSets  map[string]nativeSRArtifactSet
	artifactByID  map[string]nativeSRArtifactPiece
	artifactMeta  nativeSRArtifactMeta
	usefulWeights map[string]float64
}

type nativeSRRaw struct {
	DetailInfo *nativeSRDetail `json:"detailInfo"`
}

type nativeSRDetail struct {
	UID                json.Number      `json:"uid"`
	Nickname           string           `json:"nickname"`
	Level              int              `json:"level"`
	AssistAvatarList   []nativeSRAvatar `json:"assistAvatarList"`
	AvatarDetailList   []nativeSRAvatar `json:"avatarDetailList"`
	AssistAvatarDetail *nativeSRAvatar  `json:"assistAvatarDetail"`
}

type nativeSRAvatar struct {
	AvatarID      int `json:"avatarId"`
	AvatarIDUpper int `json:"AvatarID"`
	Level         int `json:"level"`
	Promotion     int `json:"promotion"`
	Rank          int `json:"rank"`
	EnhancedID    int `json:"enhancedId"`
	Equipment     struct {
		TID       int `json:"tid"`
		Rank      int `json:"rank"`
		Level     int `json:"level"`
		Promotion int `json:"promotion"`
	} `json:"equipment"`
	RelicList []struct {
		TID          int `json:"tid"`
		Type         int `json:"type"`
		Level        int `json:"level"`
		MainAffixID  int `json:"mainAffixId"`
		SubAffixList []struct {
			AffixID int `json:"affixId"`
			Count   int `json:"cnt"`
			Step    int `json:"step"`
		} `json:"subAffixList"`
	} `json:"relicList"`
	SkillTreeList []struct {
		PointID int `json:"pointId"`
		Level   int `json:"level"`
	} `json:"skillTreeList"`
}

func (a nativeSRAvatar) id() int {
	if a.AvatarID != 0 {
		return a.AvatarID
	}
	return a.AvatarIDUpper
}

type nativeSRPart struct {
	Base float64
	Plus float64
	Pct  float64
}

func (p nativeSRPart) value() float64 {
	return p.Base + p.Plus + p.Base*p.Pct/100
}

type nativeSRAttrState struct {
	parts map[string]*nativeSRPart
	base  map[string]float64
}

var nativeSRAttrKeys = []string{"atk", "def", "hp", "speed", "recharge", "cpct", "cdmg", "dmg", "heal", "stance", "effPct", "effDef", "joy"}

func newNativeSRAttrState() *nativeSRAttrState {
	state := &nativeSRAttrState{parts: map[string]*nativeSRPart{}, base: map[string]float64{}}
	for _, key := range nativeSRAttrKeys {
		state.parts[key] = &nativeSRPart{}
		state.base[key] = 0
	}
	return state
}

func (s *nativeSRAttrState) add(key string, value float64, isBase bool) {
	key = nativeSRCanonicalAttr(key)
	part, ok := s.parts[key]
	if !ok {
		return
	}
	switch {
	case strings.HasSuffix(key, "Base"):
		return
	default:
		part.Plus += value
		if isBase {
			s.base[key] += value
		}
	}
}

func (s *nativeSRAttrState) addBase(key string, value float64) {
	part, ok := s.parts[key]
	if !ok {
		return
	}
	part.Base += value
	s.base[key] += value
}

func (s *nativeSRAttrState) addPct(key string, value float64) {
	if part, ok := s.parts[key]; ok {
		part.Pct += value
	}
}

func (s *nativeSRAttrState) addPlus(key string, value float64) {
	switch key {
	case "atkPlus":
		key = "atk"
	case "defPlus":
		key = "def"
	case "hpPlus":
		key = "hp"
	}
	if part, ok := s.parts[key]; ok {
		part.Plus += value
	}
}

func (s *nativeSRAttrState) value(key string) float64 {
	if part := s.parts[key]; part != nil {
		return part.value()
	}
	return 0
}

func nativeSRCanonicalAttr(key string) string {
	switch key {
	case "hpPct", "atkPct", "defPct", "speedPct", "rechargePct", "cpctPct", "cdmgPct", "dmgPct", "healPct", "stancePct", "effPctPct", "effDefPct", "joyPct":
		return strings.TrimSuffix(key, "Pct")
	default:
		return key
	}
}

type nativeSRAffix struct {
	Key   string
	Value float64
	UpNum any
	Eff   float64
}

type nativeSRRelic struct {
	ID    int
	Level int
	Star  int
	Piece nativeSRArtifactPiece
	Main  nativeSRAffix
	Attrs []nativeSRAffix
}

type nativeSRProfile struct {
	resources  *nativeSRResources
	avatar     nativeSRAvatar
	source     string
	uid        string
	talent     map[string]any
	talentLv   map[string]int
	trees      []string
	weapon     map[string]any
	weaponMeta *nativeSRWeapon
	relics     map[int]*nativeSRRelic
	setOrder   []string
	setCounts  map[string]int
	attr       *nativeSRAttrState
}

func renderNativeStarRail(raw []byte, source string, request Request, resourceRoot string, now time.Time) (map[string]any, error) {
	var dataSource string
	switch source {
	case "homo":
		dataSource = "Mihomo"
	case "enkaHSR", "enkahsr":
		dataSource = "EnkaHSR"
	default:
		return nil, fmt.Errorf("unsupported Star Rail profile source %q", source)
	}
	var input nativeSRRaw
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, fmt.Errorf("decode Star Rail profile: %w", err)
	}
	if input.DetailInfo == nil {
		return nil, errors.New("Star Rail profile detailInfo is missing")
	}
	resources, err := loadNativeSRResources(resourceRoot, request.Name)
	if err != nil {
		return nil, err
	}
	avatar, err := input.DetailInfo.selectAvatar(int(resources.charIndex.ID))
	if err != nil {
		return nil, err
	}
	uid := request.UID
	if uid == "" {
		uid = input.DetailInfo.UID.String()
	}
	profile, err := buildNativeSRProfile(resources, avatar, dataSource, uid)
	if err != nil {
		return nil, err
	}
	if request.Change != nil {
		if err := applyNativeSRChange(profile, request.Change); err != nil {
			return nil, fmt.Errorf("apply Star Rail profile change: %w", err)
		}
	}
	artisDetail := nativeSRArtisDetail(profile)
	dmgCalc, err := nativeSRDamageCalc(profile, request, resourceRoot)
	if err != nil {
		return nil, err
	}
	data := nativeSRCharacterData(profile, now, artisDetail)
	if request.Change != nil {
		data["dataSource"] = "面板变换"
	}
	attrs := nativeSRRenderAttrs(profile.attr)
	mode := request.Mode
	if mode == "" {
		mode = "profile"
	}
	changeProfile := any(nil)
	if request.Change != nil {
		changeProfile = request.Change.Summary()
	}
	return map[string]any{
		"save_id":       uid,
		"uid":           uid,
		"game":          "sr",
		"data":          data,
		"attr":          attrs,
		"elem":          resources.char.Elem,
		"hsr_paths":     resources.char.Weapon,
		"dmgCalc":       dmgCalc,
		"artisDetail":   artisDetail,
		"artisKeyTitle": nativeSRArtisKeyTitle(),
		"bodyClass":     "char-" + resources.char.Name,
		"mode":          mode,
		"wCfg":          map[string]any{},
		"changeProfile": changeProfile,
	}, nil
}

func (d *nativeSRDetail) selectAvatar(id int) (nativeSRAvatar, error) {
	var selected nativeSRAvatar
	found := false
	if d.AssistAvatarDetail != nil && d.AssistAvatarDetail.id() == id {
		selected, found = *d.AssistAvatarDetail, true
	}
	for _, list := range [][]nativeSRAvatar{d.AssistAvatarList, d.AvatarDetailList} {
		for _, avatar := range list {
			if avatar.id() == id {
				selected, found = avatar, true
			}
		}
	}
	if !found {
		return nativeSRAvatar{}, fmt.Errorf("Star Rail avatar %d is not present in the source profile", id)
	}
	return selected, nil
}

func loadNativeSRResources(resourceRoot, name string) (*nativeSRResources, error) {
	root := filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources")
	resources := &nativeSRResources{root: root, weapons: map[string]nativeSRWeaponSummary{}, artifactSets: map[string]nativeSRArtifactSet{}, artifactByID: map[string]nativeSRArtifactPiece{}, weaponAbbr: map[string]string{}}
	var characters map[string]nativeSRCharacterIndex
	if err := readNativeSRJSON(root, "meta-sr/character/data.json", &characters); err != nil {
		return nil, err
	}
	found := false
	for _, char := range characters {
		if char.Name == name {
			resources.charIndex, found = char, true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("Star Rail character %q is not present in metadata", name)
	}
	if err := readNativeSRJSON(root, "meta-sr/character/"+name+"/data.json", &resources.char); err != nil {
		return nil, err
	}
	if resources.charIndex.Name != "" {
		resources.char.Name = resources.charIndex.Name
	}
	if resources.char.Name == "" {
		resources.char.Name = name
	}
	if resources.char.Elem == "" {
		resources.char.Elem = resources.charIndex.Elem
	}
	if resources.char.Weapon == "" {
		resources.char.Weapon = resources.charIndex.Weapon
	}
	if resources.char.Abbr == "" {
		resources.char.Abbr = nativeSRCharacterAbbr(root, name)
	}
	if resources.char.Abbr == "" {
		resources.char.Abbr = resources.char.Name
	}
	if len(resources.char.TalentCons) == 0 {
		resources.char.TalentCons = resources.charIndex.TalentCons
	}
	if err := readNativeSRJSON(root, "meta-sr/weapon/data.json", &resources.weapons); err != nil {
		return nil, err
	}
	if err := readNativeSRJSON(root, "meta-sr/artifact/data.json", &resources.artifactSets); err != nil {
		return nil, err
	}
	if err := readNativeSRJSON(root, "meta-sr/artifact/meta.json", &resources.artifactMeta); err != nil {
		return nil, err
	}
	for _, set := range resources.artifactSets {
		for idx, piece := range set.Idxs {
			piece.Set, piece.Idx = set.Name, idx
			for id := range piece.IDs {
				resources.artifactByID[id] = piece
			}
		}
	}
	resources.weaponAbbr = readNativeSRWeaponAbbr(root)
	resources.usefulWeights = readNativeSRUsefulWeights(root, name)
	return resources, nil
}

func readNativeSRJSON(root, name string, target any) error {
	content, err := readProfileResourceFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Errorf("read Star Rail metadata %s: %w", name, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode Star Rail metadata %s: %w", name, err)
	}
	return nil
}

func readNativeSRWeaponAbbr(root string) map[string]string {
	content, err := readProfileResourceFile(filepath.Join(root, "meta-sr", "weapon", "alias.js"))
	if err != nil {
		return map[string]string{}
	}
	text := string(content)
	start := strings.Index(text, "export const abbr")
	if start < 0 {
		return map[string]string{}
	}
	text = text[start:]
	if end := strings.Index(text, "\n}"); end >= 0 {
		text = text[:end]
	}
	result := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ","))
		colon := strings.LastIndex(line, ":")
		if colon < 0 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(line[:colon]), "'\"")
		value := strings.Trim(strings.TrimSpace(line[colon+1:]), "'\"")
		if key != "" && key != "export const abbr = {" && value != "" {
			result[key] = value
		}
	}
	return result
}

func readNativeSRUsefulWeights(root, name string) map[string]float64 {
	content, err := readProfileResourceFile(filepath.Join(root, "meta-sr", "artifact", "artis-mark.js"))
	if err == nil {
		for _, line := range strings.Split(string(content), "\n") {
			line = strings.TrimSpace(line)
			colon := strings.Index(line, ":")
			if colon < 0 {
				continue
			}
			key := strings.Trim(strings.TrimSpace(line[:colon]), "'\"")
			if key != name {
				continue
			}
			left := strings.Index(line, "{")
			right := strings.Index(line, "}")
			if left < 0 || right <= left {
				break
			}
			weights := map[string]float64{}
			for _, item := range strings.Split(line[left+1:right], ",") {
				parts := strings.SplitN(strings.TrimSpace(item), ":", 2)
				if len(parts) != 2 {
					continue
				}
				value, parseErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
				if parseErr == nil {
					weights[strings.TrimSpace(parts[0])] = value
				}
			}
			return weights
		}
	}
	return map[string]float64{"atk": 75, "cpct": 100, "cdmg": 100, "dmg": 100, "speed": 100}
}

func buildNativeSRProfile(resources *nativeSRResources, avatar nativeSRAvatar, source, uid string) (*nativeSRProfile, error) {
	profile := &nativeSRProfile{resources: resources, avatar: avatar, source: source, uid: uid, talent: map[string]any{}, talentLv: map[string]int{}, relics: map[int]*nativeSRRelic{}, setCounts: map[string]int{}}
	profile.buildTalentAndTrees()
	if err := profile.buildWeapon(); err != nil {
		return nil, err
	}
	profile.buildRelics()
	profile.calcAttr()
	return profile, nil
}

func (p *nativeSRProfile) buildTalentAndTrees() {
	original := map[string]int{}
	treeIDs := []string{}
	for _, skill := range p.avatar.SkillTreeList {
		pointID := strconv.Itoa(skill.PointID)
		key := p.resources.charIndex.TalentID[pointID]
		if key == "" {
			key = nativeSRTalentKey(int(p.resources.charIndex.ID), pointID)
		}
		if key != "" {
			original[key] = skill.Level
		} else {
			treeIDs = append(treeIDs, pointID)
		}
	}
	addTalent := map[string]int{"a": 1, "e": 2, "q": 2, "t": 2, "xe": 1, "me": 1, "mt": 1}
	maxTalent := map[string]int{"a": 10, "e": 15, "q": 15, "t": 15, "xe": 15, "me": 10, "mt": 10}
	for _, key := range []string{"a", "e", "q", "t", "xe", "me", "mt"} {
		value, ok := original[key]
		if !ok {
			continue
		}
		level := value
		if consUp, ok := nativeSRNumber(p.resources.char.TalentCons[key]); ok && p.avatar.Rank >= int(consUp) {
			level += addTalent[key]
		}
		if level > maxTalent[key] {
			level = maxTalent[key]
		}
		p.talent[key] = map[string]any{"level": level, "original": value}
		p.talentLv[key] = level
	}
	prefix := ""
	treeMap := map[string]string{}
	keys := make([]string, 0, len(p.resources.char.Tree))
	for id := range p.resources.char.Tree {
		keys = append(keys, id)
	}
	sort.Slice(keys, func(i, j int) bool { return nativeSRStringInt(keys[i]) < nativeSRStringInt(keys[j]) })
	for _, id := range keys {
		match := regexp.MustCompile(`1?(\d{4})(\d{3})`).FindStringSubmatch(id)
		if len(match) == 3 {
			if prefix == "" {
				prefix = match[1]
			}
			treeMap[match[2]] = id
		}
	}
	if prefix != "" {
		for index := 0; index <= 3; index++ {
			suffix := fmt.Sprintf("10%d", index)
			treeMap[suffix] = prefix + suffix
		}
	}
	for _, id := range treeIDs {
		match := nativeSRPointSuffixPattern.FindStringSubmatch(id)
		suffix := id
		if len(match) == 2 {
			suffix = match[1]
		}
		if mapped := treeMap[suffix]; mapped != "" {
			p.trees = append(p.trees, mapped)
		} else {
			p.trees = append(p.trees, id)
		}
	}
}

func nativeSRTalentKey(id int, pointID string) string {
	prefix := strconv.Itoa(id)
	trimmed := pointID
	if strings.HasPrefix(trimmed, "1"+prefix) {
		trimmed = strings.TrimPrefix(trimmed, "1"+prefix)
	} else if strings.HasPrefix(trimmed, prefix) {
		trimmed = strings.TrimPrefix(trimmed, prefix)
	} else {
		return ""
	}
	return map[string]string{"001": "a", "002": "e", "003": "q", "004": "t", "007": "z", "301": "me", "302": "mt", "420": "xe"}[trimmed]
}

func (p *nativeSRProfile) buildWeapon() error {
	p.weapon = map[string]any{}
	tid := p.avatar.Equipment.TID
	if tid == 0 {
		return nil
	}
	summary, ok := p.resources.weapons[strconv.Itoa(tid)]
	if !ok {
		return nil
	}
	var detail nativeSRWeapon
	if err := readNativeSRJSON(p.resources.root, "meta-sr/weapon/"+summary.Type+"/"+summary.Name+"/data.json", &detail); err != nil {
		return err
	}
	detail.Name, detail.Type, detail.Star = summary.Name, summary.Type, summary.Star
	detail.Abbr = summary.Abbr
	if detail.Abbr == "" {
		detail.Abbr = p.resources.weaponAbbr[summary.Name]
	}
	p.weaponMeta = &detail
	level, promote, affix := p.avatar.Equipment.Level, p.avatar.Equipment.Promotion, p.avatar.Equipment.Rank
	if level == 0 {
		level = 1
	}
	if level < 20 {
		promote = 0
	}
	abbr := detail.Abbr
	if nativeSRStringLength(detail.Name) <= 4 || abbr == "" {
		abbr = detail.Name
	}
	sName := detail.Name
	if nativeSRStringLength(strings.NewReplacer("「", "", "」", "").Replace(sName)) > 8 && detail.Abbr != "" {
		sName = detail.Abbr
	}
	base := fmt.Sprintf("meta-sr/weapon/%s/%s/", detail.Type, detail.Name)
	attrs := map[string]any{}
	for _, key := range []string{"atk", "hp", "def"} {
		attrs[key] = nativeSRComma(nativeSRWeaponAttr(&detail, level, promote, key), 1)
	}
	p.weapon = map[string]any{
		"id": tid, "name": detail.Name, "level": level, "promote": promote, "affix": affix,
		"star": detail.Star, "abbr": abbr, "type": detail.Type,
		"img":   base + "icon.webp",
		"imgs":  map[string]any{"icon": base + "icon.webp", "icon2": base + "icon-s.webp", "gacha": base + "splash.webp"},
		"sName": sName, "splash": base + "splash.webp", "attrs": attrs,
		"desc": nativeSRWeaponDescription(&detail, affix),
	}
	return nil
}

func nativeSRStringLength(value string) int {
	return len(utf16.Encode([]rune(value)))
}

func nativeSRWeaponAttr(weapon *nativeSRWeapon, level, promote int, key string) float64 {
	levelAttr, ok := weapon.Attr[strconv.Itoa(promote)]
	if !ok {
		return 0
	}
	return levelAttr.Attrs[key] + weapon.GrowAttr[key]*float64(level-1)
}

func nativeSRWeaponDescription(weapon *nativeSRWeapon, affix int) map[string]any {
	desc := nativeSRWeaponDescPattern.ReplaceAllStringFunc(weapon.Skill.Desc, func(token string) string {
		match := nativeSRWeaponDescPattern.FindStringSubmatch(token)
		if len(match) != 4 {
			return token
		}
		values := weapon.Skill.Tables[match[1]]
		if affix <= 0 || affix > len(values) {
			return token
		}
		value := values[affix-1]
		if match[3] == "%" {
			digits := 1
			if match[2] == "f2" {
				digits = 2
			}
			return nativeSRPct(value, digits)
		}
		return nativeSRComma(value, 0)
	})
	return map[string]any{"name": weapon.Skill.Name, "desc": desc}
}

func (p *nativeSRProfile) buildRelics() {
	for _, raw := range p.avatar.RelicList {
		piece, ok := p.resources.artifactByID[strconv.Itoa(raw.TID)]
		if !ok {
			continue
		}
		star := piece.IDs[strconv.Itoa(raw.TID)]
		starData := p.resources.artifactMeta.StarData[strconv.Itoa(star)]
		mainKey := p.resources.artifactMeta.MainIdx[strconv.Itoa(raw.Type)][strconv.Itoa(raw.MainAffixID)]
		mainCurve, ok := starData.Main[mainKey]
		if !ok {
			continue
		}
		relic := &nativeSRRelic{ID: raw.TID, Level: raw.Level, Star: star, Piece: piece, Main: nativeSRAffix{Key: mainKey, Value: mainCurve.Base + mainCurve.Step*float64(raw.Level), UpNum: 0}}
		for _, sub := range raw.SubAffixList {
			curve, ok := starData.Sub[strconv.Itoa(sub.AffixID)]
			if !ok {
				continue
			}
			value := curve.Base*float64(sub.Count) + curve.Step*float64(sub.Step)
			relic.Attrs = append(relic.Attrs, nativeSRAffix{Key: curve.Key, Value: value, UpNum: strconv.Itoa(sub.Count), Eff: value / (curve.Base + curve.Step*2)})
		}
		p.relics[raw.Type] = relic
		if _, seen := p.setCounts[piece.Set]; !seen {
			p.setOrder = append(p.setOrder, piece.Set)
		}
		p.setCounts[piece.Set]++
	}
}

func (p *nativeSRProfile) calcAttr() {
	state := newNativeSRAttrState()
	level := p.avatar.Level
	if level == 0 {
		level = 1
	}
	levelAttr := p.resources.char.Attr[strconv.Itoa(p.avatar.Promotion)]
	for _, key := range []string{"hp", "atk", "def", "speed", "cpct", "cdmg"} {
		value := levelAttr.Attrs[key] + levelAttr.Grow[key]*float64(level-1)
		if key == "hp" || key == "atk" || key == "def" || key == "speed" {
			state.addBase(key, value)
		} else {
			state.addPlus(key, value)
			state.base[key] += value
		}
	}
	for _, id := range p.trees {
		if tree, ok := p.resources.char.Tree[id]; ok {
			key := tree.Key
			if key == "atk" || key == "hp" || key == "def" {
				key += "Pct"
			}
			p.addAttr(state, key, tree.Value, false)
		}
	}
	if p.weaponMeta != nil && p.avatar.Equipment.TID != 0 {
		for _, key := range []string{"hp", "atk", "def"} {
			state.addBase(key, nativeSRWeaponAttr(p.weaponMeta, p.avatar.Equipment.Level, p.avatar.Equipment.Promotion, key))
		}
		if p.weaponMeta.Type == p.resources.char.Weapon {
			buffs := nativeSRWeaponStaticBuffs(p.resources.root, p.weaponMeta.Type, p.weaponMeta.Name, p.weaponMeta.Skill.Tables, p.avatar.Equipment.Rank)
			for key, value := range buffs {
				p.addAttr(state, key, value, false)
			}
		}
	}
	for index := 1; index <= 6; index++ {
		relic := p.relics[index]
		if relic == nil {
			continue
		}
		p.addAttr(state, relic.Main.Key, relic.Main.Value, false)
		for _, attr := range relic.Attrs {
			p.addAttr(state, attr.Key, attr.Value, false)
		}
	}
	for _, setName := range p.setOrder {
		count := p.setCounts[setName]
		if count < 2 {
			continue
		}
		set := nativeSRSetByName(p.resources, setName)
		if count >= 4 {
			p.applyStaticSet(state, set, "2")
			p.applyStaticSet(state, set, "4")
		} else {
			p.applyStaticSet(state, set, "2")
		}
	}
	p.attr = state
}

func (p *nativeSRProfile) addAttr(state *nativeSRAttrState, key string, value float64, isBase bool) {
	if nativeSRIsElement(key) {
		if nativeSRSameElement(p.resources.char.Elem, key) {
			key = "dmg"
		} else {
			return
		}
	}
	if key == "atk" || key == "hp" || key == "def" {
		key += "Pct"
	}
	if key != "effPct" && strings.HasSuffix(key, "Pct") {
		state.addPct(nativeSRCanonicalAttr(key), value)
		return
	}
	state.addPlus(key, value)
	if isBase {
		state.base[key] += value
	}
}

func (p *nativeSRProfile) applyStaticSet(state *nativeSRAttrState, set nativeSRArtifactSet, count string) {
	num, err := strconv.Atoi(count)
	if err != nil {
		return
	}
	for _, buff := range nativeSRArtifactSetBuffs(p.resources.root, set.Name, num) {
		if buff.Elem != "" && !nativeSRSameElement(p.resources.char.Elem, buff.Elem) {
			continue
		}
		for key, value := range buff.Data {
			p.addAttr(state, key, value, false)
		}
	}
}

func nativeSRSetByName(resources *nativeSRResources, name string) nativeSRArtifactSet {
	for _, set := range resources.artifactSets {
		if set.Name == name {
			return set
		}
	}
	return nativeSRArtifactSet{Name: name}
}

func nativeSRIsElement(key string) bool {
	switch key {
	case "fire", "ice", "wind", "elec", "phy", "quantum", "imaginary":
		return true
	default:
		return false
	}
}

func nativeSRSameElement(elem, key string) bool {
	return map[string]string{"火": "fire", "冰": "ice", "风": "wind", "雷": "elec", "物理": "phy", "量子": "quantum", "虚数": "imaginary"}[elem] == key
}

func nativeSRCharacterData(p *nativeSRProfile, now time.Time, artisDetail map[string]any) map[string]any {
	imgs := nativeSRCharacterImages(p.resources)
	data := map[string]any{
		"name": p.resources.char.Name, "abbr": p.resources.char.Abbr, "cons": p.avatar.Rank,
		"level": p.avatar.Level, "talent": p.talent, "dataSource": p.source,
		"updateTime": now.Format("01-02 15:04"), "imgs": imgs,
		"treeData": nativeSRTreeData(p), "weapon": p.weapon,
	}
	if splash := nativeSRCostumeSplash(p.resources); splash != "" {
		data["costumeSplash"] = splash
	}
	return data
}

// nativeSRCostumeSplash mirrors ProfileAvatar.getCostumeSplash for Star Rail:
// the splash illustration is only reported when the asset actually exists.
func nativeSRCostumeSplash(resources *nativeSRResources) string {
	entry := "meta-sr/character/" + resources.char.Name + "/imgs/splash.webp"
	if profileResourceExists(filepath.Join(resources.root, filepath.FromSlash(entry))) {
		return entry
	}
	return ""
}

func nativeSRCharacterImages(resources *nativeSRResources) map[string]any {
	name := resources.char.Name
	base := "/meta-sr/character/" + name + "/"
	imgs := map[string]any{
		"face": base + "imgs/face.webp", "qFace": base + "imgs/face.webp",
		"splash": base + "imgs/splash.webp", "preview": base + "imgs/preview.webp",
		"banner": "meta-sr/character/common/imgs/banner.webp", "card": "meta-sr/character/common/imgs/card.webp",
	}
	if profileResourceExists(filepath.Join(resources.root, "meta-sr", "character", name, "imgs", "face-q.webp")) {
		imgs["qFace"] = base + "imgs/face-q.webp"
	}
	for index := 1; index <= 4; index++ {
		imgs[fmt.Sprintf("tree%d", index)] = fmt.Sprintf("%simgs/tree-%d.webp", base, index)
	}
	for _, key := range []string{"a", "e", "q", "t", "z", "a2", "e2", "q2", "xe", "me", "mt"} {
		imgs[key] = base + "imgs/talent-" + key + ".webp"
	}
	for _, index := range []int{1, 2, 4, 6} {
		imgs[fmt.Sprintf("cons%d", index)] = fmt.Sprintf("%simgs/cons-%d.webp", base, index)
	}
	for _, index := range []int{3, 5} {
		key, _ := resources.char.TalentCons[strconv.Itoa(index)].(string)
		if key != "" {
			if img, ok := imgs[key]; ok {
				imgs[fmt.Sprintf("cons%d", index)] = img
			}
		}
	}
	return imgs
}

func nativeSRTreeData(p *nativeSRProfile) []any {
	result := make([]any, 9)
	mapped := map[string]map[string]any{}
	for index, pos := range []int{0, 1, 1, 3, 3, 5, 5, 7, 7, 8} {
		item := map[string]any{"type": "tree", "img": "/meta-sr/public/icons/tree-cpct.webp"}
		mapped[strconv.Itoa(index+201)] = item
		if current, ok := result[pos].([]any); ok {
			result[pos] = append(current, item)
		} else {
			result[pos] = []any{item}
		}
	}
	ids := make([]string, 0, len(p.resources.char.Tree))
	for id := range p.resources.char.Tree {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return nativeSRStringInt(ids[i]) < nativeSRStringInt(ids[j]) })
	for _, id := range ids {
		match := nativeSRTreeSuffixPattern.FindStringSubmatch(id)
		if len(match) == 2 && match[1][0] == '2' {
			if item := mapped[match[1]]; item != nil {
				item["img"] = "/meta-sr/public/icons/tree-" + p.resources.char.Tree[id].Key + ".webp"
			}
		}
	}
	imgs := nativeSRCharacterImages(p.resources)
	for index, pos := range []int{2, 4, 6} {
		item := map[string]any{"type": "talent", "img": imgs[fmt.Sprintf("tree%d", index+1)]}
		result[pos] = item
		mapped[strconv.Itoa(index+101)] = item
	}
	for _, id := range p.trees {
		match := nativeSRTreeSuffixPattern.FindStringSubmatch(id)
		if len(match) == 2 {
			if item := mapped[match[1]]; item != nil {
				item["value"] = 1
			}
		}
	}
	return result
}

func nativeSRRenderAttrs(state *nativeSRAttrState) map[string]any {
	result := map[string]any{}
	for _, key := range []string{"hp", "def", "atk", "speed"} {
		digits := 1
		if key == "hp" {
			digits = 0
		}
		value, base := state.value(key), state.base[key]
		result[key] = nativeSRComma(value, digits)
		result[key+"Base"] = nativeSRComma(base, digits)
		result[key+"Plus"] = nativeSRComma(value-base, digits)
	}
	for _, key := range []string{"cpct", "cdmg", "recharge", "dmg", "effPct", "effDef", "heal", "stance", "joy"} {
		value, base := state.value(key), state.base[key]
		result[key] = nativeSRPct(value, 1)
		result[key+"Base"] = nativeSRPct(base, 1)
		result[key+"Plus"] = nativeSRPct(value-base, 1)
	}
	return result
}

type nativeSRMarkAttr struct {
	Title     string
	Format    string
	Value     float64
	Base      string
	Weight    float64
	FixWeight float64
	Mark      float64
}

func nativeSRMarkAttrMap() map[string]nativeSRMarkAttr {
	return map[string]nativeSRMarkAttr{
		"atk": {Title: "大攻击", Format: "pct", Value: 4.32}, "atkPlus": {Title: "小攻击", Format: "comma", Value: 127.0 / 6, Base: "atk"},
		"def": {Title: "大防御", Format: "pct", Value: 5.4}, "defPlus": {Title: "小防御", Format: "comma", Value: 127.0 / 6, Base: "def"},
		"hp": {Title: "大生命", Format: "pct", Value: 4.32}, "hpPlus": {Title: "小生命", Format: "comma", Value: 254.0 / 6, Base: "hp"},
		"speed": {Title: "速度", Format: "comma", Value: 2.6}, "cpct": {Title: "暴击率", Format: "pct", Value: 3.24},
		"cdmg": {Title: "暴击伤害", Format: "pct", Value: 6.48}, "recharge": {Title: "充能效率", Format: "pct", Value: 3.11},
		"dmg": {Title: "伤害加成", Format: "pct", Value: 6.22}, "heal": {Title: "治疗加成", Format: "pct", Value: 5.53},
		"stance": {Title: "击破特攻", Format: "pct", Value: 6.48}, "effPct": {Title: "效果命中", Format: "pct", Value: 4.32},
		"effDef": {Title: "效果抵抗", Format: "pct", Value: 4.32},
	}
}

func nativeSRArtisDetail(p *nativeSRProfile) map[string]any {
	weights := p.resources.usefulWeights
	attrMap := nativeSRMarkAttrMap()
	attrs := map[string]nativeSRMarkAttr{}
	charWeight := map[string]any{}
	keys := make([]string, 0, len(attrMap))
	for key := range attrMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		attr := attrMap[key]
		weightKey := key
		if attr.Base != "" {
			weightKey = attr.Base
		}
		weight := weights[weightKey]
		if weight == 0 {
			continue
		}
		attr.Weight, attr.FixWeight = weight, weight
		attr.Mark = weight / attr.Value
		if attr.Base != "" {
			plus := 0.0
			if attr.Base == "atk" {
				plus = 520
			}
			baseAttr := p.resources.char.BaseAttr[attr.Base]
			attr.Mark = weight / attrMap[attr.Base].Value / (baseAttr + plus) * 100
			attr.FixWeight = weight * attr.Value / attrMap[attr.Base].Value / (baseAttr + plus) * 100
		}
		attrs[key] = attr
		charWeight[key] = weight
	}
	posMax := nativeSRMaxMarks(attrs)
	artis := map[string]any{}
	total := 0.0
	for index := 1; index <= 6; index++ {
		relic := p.relics[index]
		if relic == nil {
			continue
		}
		mark := nativeSRRelicMark(relic, index, attrs, posMax, p.resources.char.Elem)
		total += mark
		artis[strconv.Itoa(index)] = map[string]any{
			"name": relic.Piece.Name, "set": relic.Piece.Set,
			"img":   fmt.Sprintf("meta-sr/artifact/%s/arti-%s.webp", relic.Piece.Set, relic.Piece.Idx),
			"level": relic.Level,
			"main":  nativeSRFormatAffix(relic.Main, attrs, true),
			"attrs": nativeSRFormatAffixes(relic.Attrs, attrs),
			"_mark": mark, "mark": nativeSRComma(mark, 1), "markClass": nativeSRMarkClass(mark),
		}
	}
	sets, names, imgs := nativeSRSetData(p)
	detail := map[string]any{
		"classTitle": p.resources.char.Abbr + "-通用", "artis": artis,
		"mark": nativeSRComma(total, 1), "_mark": total, "markClass": nativeSRMarkClass(total / 6),
		"sets": sets, "names": names, "imgs": imgs, "charWeight": charWeight,
		"allAttr": nativeSRAllAttrs(p),
	}
	return detail
}

func nativeSRMaxMarks(attrs map[string]nativeSRMarkAttr) map[string]float64 {
	mainAttrs := map[int][]string{3: {"atk", "def", "hp", "cpct", "cdmg", "heal", "effPct"}, 4: {"atk", "def", "hp", "speed"}, 5: {"atk", "def", "hp", "dmg"}, 6: {"atk", "def", "hp", "recharge", "stance"}}
	subAttrs := []string{"atk", "atkPlus", "def", "defPlus", "hp", "hpPlus", "speed", "cpct", "cdmg", "effPct", "effDef", "stance"}
	result := map[string]float64{}
	for index := 1; index <= 6; index++ {
		total, mainMark, mainAttr := 0.0, 0.0, ""
		if index == 1 {
			mainAttr = "hpPlus"
		} else if index == 2 {
			mainAttr = "atkPlus"
		} else {
			candidates := nativeSRMaxAttr(attrs, mainAttrs[index], 1, "")
			if len(candidates) > 0 {
				mainAttr = candidates[0]
				mainMark = attrs[mainAttr].FixWeight
				total += mainMark * 2
			} else if len(mainAttrs[index]) > 0 {
				mainAttr = mainAttrs[index][0]
			}
		}
		for subIndex, key := range nativeSRMaxAttr(attrs, subAttrs, 4, mainAttr) {
			multiplier := 1.0
			if subIndex == 0 {
				multiplier = 6
			}
			total += attrs[key].FixWeight * multiplier
		}
		result[strconv.Itoa(index)] = total
		result["m"+strconv.Itoa(index)] = mainMark
	}
	return result
}

func nativeSRMaxAttr(attrs map[string]nativeSRMarkAttr, list []string, max int, ban string) []string {
	type candidate struct {
		key  string
		mark float64
	}
	candidates := []candidate{}
	for _, key := range list {
		if key == ban {
			continue
		}
		if attr, ok := attrs[key]; ok {
			candidates = append(candidates, candidate{key: key, mark: attr.FixWeight})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].mark < candidates[j].mark })
	for left, right := 0, len(candidates)-1; left < right; left, right = left+1, right-1 {
		candidates[left], candidates[right] = candidates[right], candidates[left]
	}
	if len(candidates) > max {
		candidates = candidates[:max]
	}
	result := make([]string, len(candidates))
	for index, item := range candidates {
		result[index] = item.key
	}
	return result
}

func nativeSRRelicMark(relic *nativeSRRelic, index int, attrs map[string]nativeSRMarkAttr, posMax map[string]float64, elem string) float64 {
	result, fixPct := 0.0, 1.0
	mainKey := relic.Main.Key
	if mainKey == "" {
		return 0
	}
	weightKey := mainKey
	if index >= 3 && mainKey != "recharge" {
		if index == 5 && nativeSRIsElement(mainKey) && nativeSRSameElement(elem, mainKey) {
			weightKey = "dmg"
		}
		if maxMain := posMax["m"+strconv.Itoa(index)]; maxMain > 0 {
			fixPct = math.Max(0, math.Min(1, attrs[weightKey].Weight/maxMain))
		}
	}
	if index >= 3 {
		result += attrs[weightKey].Mark * relic.Main.Value / 4
	}
	for _, attr := range relic.Attrs {
		result += attrs[attr.Key].Mark * attr.Value
	}
	max := posMax[strconv.Itoa(index)]
	if max <= 0 {
		return 0
	}
	return result * (1 + fixPct) / 2 / max * 66
}

func nativeSRFormatAffixes(input []nativeSRAffix, attrs map[string]nativeSRMarkAttr) []any {
	result := make([]any, 0, len(input))
	for _, affix := range input {
		result = append(result, nativeSRFormatAffix(affix, attrs, false))
	}
	return result
}

func nativeSRFormatAffix(affix nativeSRAffix, attrs map[string]nativeSRMarkAttr, main bool) map[string]any {
	attrMap := nativeSRMarkAttrMap()
	key := affix.Key
	formatKey := key
	if nativeSRIsElement(key) {
		formatKey = "dmg"
	}
	attr := attrMap[formatKey]
	value := nativeSRComma(affix.Value, 1)
	if attr.Format == "pct" {
		value = nativeSRPct(affix.Value, 1)
	}
	result := map[string]any{"key": key, "value": value, "upNum": affix.UpNum, "eff": "-"}
	if affix.Eff != 0 {
		result["eff"] = nativeSRComma(affix.Eff/0.9, 1)
	}
	mark := attrs[key].Mark * affix.Value
	if nativeSRIsElement(key) {
		mark = attrs["dmg"].Mark * affix.Value
	}
	if main {
		mark = mark/4 + 0.01
	}
	result["mark"] = nativeSRComma(mark, 0)
	result["_mark"] = mark
	return result
}

func nativeSRMarkClass(mark float64) string {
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

func nativeSRSetData(p *nativeSRProfile) (map[string]any, []any, []any) {
	sets := map[string]any{}
	names, imgs := []any{}, []any{}
	for _, name := range p.setOrder {
		count := p.setCounts[name]
		if count < 2 {
			continue
		}
		if count >= 4 {
			count = 4
		} else {
			count = 2
		}
		sets[name] = count
		names = append(names, name)
		set := nativeSRSetByName(p.resources, name)
		idx := "1"
		if _, ok := set.Idxs[idx]; !ok {
			idx = "5"
		}
		imgs = append(imgs, fmt.Sprintf("meta-sr/artifact/%s/arti-%s.webp", name, idx))
	}
	return sets, names, imgs
}

func nativeSRAllAttrs(p *nativeSRProfile) []any {
	type aggregate struct {
		key   string
		value float64
		upNum string
		eff   float64
	}
	ordered := []*aggregate{}
	byKey := map[string]*aggregate{}
	for index := 1; index <= 6; index++ {
		relic := p.relics[index]
		if relic == nil {
			continue
		}
		for _, attr := range relic.Attrs {
			item := byKey[attr.Key]
			if item == nil {
				item = &aggregate{key: attr.Key, upNum: "0"}
				byKey[attr.Key] = item
				ordered = append(ordered, item)
			}
			item.value += attr.Value
			if attr.Eff != 0 && attr.UpNum != nil {
				item.eff += attr.Eff
				item.upNum += fmt.Sprint(attr.UpNum)
			}
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].eff < ordered[j].eff })
	for left, right := 0, len(ordered)-1; left < right; left, right = left+1, right-1 {
		ordered[left], ordered[right] = ordered[right], ordered[left]
	}
	attrMap := nativeSRMarkAttrMap()
	result := []any{}
	for _, item := range ordered {
		value := nativeSRComma(item.value, 1)
		if attrMap[item.key].Format == "pct" {
			value = nativeSRPct(item.value, 1)
		}
		eff := any("-")
		if item.eff != 0 {
			eff = nativeSRComma(item.eff/0.9, 1)
		}
		result = append(result, map[string]any{"key": item.key, "value": value, "upNum": item.upNum, "eff": eff})
		if len(result) == 9 {
			break
		}
	}
	for len(result) < 9 {
		result = append(result, map[string]any{})
	}
	return result
}

func nativeSRArtisKeyTitle() map[string]any {
	result := map[string]any{}
	for key, attr := range nativeSRMarkAttrMap() {
		result[key] = attr.Title
	}
	for key, name := range map[string]string{"fire": "火", "ice": "冰", "wind": "风", "elec": "雷", "phy": "物理", "quantum": "量子", "imaginary": "虚数"} {
		result[key] = name + "伤加成"
	}
	return result
}

// nativeSRDamageCalc rebuilds the Avatar.calcDmg input from the converted
// profile and evaluates the character's calc.js rule with the shared engine,
// replacing the earlier hardcoded Seele-only implementation.
func nativeSRDamageCalc(p *nativeSRProfile, request Request, resourceRoot string) (any, error) {
	ds := nativeSRDamageDS(p)
	sets, _ := ds["artis"].(map[string]any)
	order := make([]string, 0, len(sets))
	for _, name := range p.setOrder {
		if _, ok := sets[name]; ok {
			order = append(order, name)
		}
	}
	result, err := dmg.Calculate(dmg.Input{
		Game:          "sr",
		CharacterName: p.resources.char.Name,
		EnemyLv:       80,
		Mode:          request.Mode,
		DmgIdx:        request.DamageIndex,
		IdxIsInput:    request.IndexIsInput,
		UID:           p.uid,
		DS:            ds,
		ResourceRoot:  resourceRoot,
		ArtisOrder:    order,
		LiangshiCalc:  request.LiangshiCalc,
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return false, nil
	}
	return result, nil
}

// nativeSRDamageDS mirrors the ds object assembled by Avatar.calcDmg for the
// sr game: scalar totals, the staticAttr base/plus/pct breakdown, artifact set
// tiers, talent levels, the equipped light cone summary and the skill tree.
func nativeSRDamageDS(p *nativeSRProfile) map[string]any {
	attr := map[string]any{"_calc": true}
	static := map[string]any{}
	for key, part := range p.attr.parts {
		static[key] = map[string]any{"base": part.Base, "plus": part.Plus, "pct": part.Pct}
	}
	for _, key := range []string{"atk", "def", "hp", "speed"} {
		attr[key] = p.attr.value(key)
		attr[key+"Base"] = p.attr.base[key]
	}
	for _, key := range []string{"recharge", "cpct", "cdmg", "dmg", "heal", "effPct", "effDef", "stance", "joy"} {
		attr[key] = p.attr.value(key)
	}
	attr["staticAttr"] = static
	// ArtisSet.getSetData only keeps sets with at least two pieces and reports
	// the active bonus tier (2 or 4), not the equipped piece count.
	sets := map[string]any{}
	for name, count := range p.setCounts {
		if count < 2 {
			continue
		}
		if count > 4 {
			count = 4
		}
		sets[name] = count
	}
	talent := map[string]any{}
	for key, level := range p.talentLv {
		talent[key] = level
	}
	weapon := map[string]any{}
	if p.weapon != nil {
		for _, key := range []string{"name", "affix", "level"} {
			if value, ok := p.weapon[key]; ok {
				weapon[key] = value
			}
		}
	}
	trees := make([]any, 0, len(p.trees))
	for _, id := range p.trees {
		trees = append(trees, id)
	}
	return map[string]any{
		"id":     p.resources.char.ID,
		"level":  p.avatar.Level,
		"elem":   p.resources.char.Elem,
		"attr":   attr,
		"cons":   p.avatar.Rank,
		"artis":  sets,
		"trees":  trees,
		"talent": talent,
		"weapon": weapon,
		"uid":    p.uid,
	}
}
func nativeSRComma(value float64, digits int) string {
	fixed := strconv.FormatFloat(value, 'f', digits, 64)
	if number, err := strconv.ParseFloat(fixed, 64); err == nil && number == 0 {
		fixed = strings.TrimPrefix(fixed, "-")
	}
	parts := strings.SplitN(fixed, ".", 2)
	integer := parts[0]
	sign := ""
	if strings.HasPrefix(integer, "-") {
		sign, integer = "-", strings.TrimPrefix(integer, "-")
	}
	for index := len(integer) - 3; index > 0; index -= 3 {
		integer = integer[:index] + "," + integer[index:]
	}
	integer = sign + integer
	if digits == 0 {
		return integer
	}
	decimal := ""
	if len(parts) == 2 {
		decimal = strings.TrimRight(parts[1], "0")
	}
	if decimal == "" {
		decimal = strings.Repeat("0", digits)
	}
	return integer + "." + decimal
}

func nativeSRPct(value float64, digits int) string {
	return strconv.FormatFloat(value, 'f', digits, 64) + "%"
}

func nativeSRNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case int:
		return float64(number), true
	case json.Number:
		result, err := number.Float64()
		return result, err == nil
	case string:
		result, err := strconv.ParseFloat(number, 64)
		return result, err == nil
	default:
		return 0, false
	}
}

func nativeSRStringInt(value string) int64 {
	result, _ := strconv.ParseInt(value, 10, 64)
	return result
}
