package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ProfileChange is the normalized, read-only override set for a simulated
// profile. It is deliberately separate from the raw upstream payload: the
// public provider may cache the original bytes, but simulated values never
// enter the raw or normal derived profile caches.
type ProfileChange struct {
	Tokens      []string       `json:"tokens,omitempty"`
	WeaponIndex int            `json:"weaponIndex,omitempty"`
	WeaponLevel *int           `json:"weaponLevel,omitempty"`
	WeaponAffix *int           `json:"weaponAffix,omitempty"`
	Cons        *int           `json:"cons,omitempty"`
	Talent      map[string]int `json:"talent,omitempty"`
	Level       *int           `json:"level,omitempty"`
	TreesFull   bool           `json:"treesFull,omitempty"`
}

type profileChangeCommand struct {
	Name        string
	UID         string
	Game        string
	Mode        string
	DamageIndex int
	Change      *ProfileChange
	Unsupported string
}

var (
	profileChangeSeparator  = regexp.MustCompile(`[换变改]`)
	profileChangeHead       = regexp.MustCompile(`^(.+?)\s*(详细|详情|面板|面版|圣遗物|遗器|伤害([1-9]\d*)?)?\s*$`)
	profileChangeCons       = regexp.MustCompile(`^([0-6零一二三四五六满])\s*(?:命|魂|星魂)$`)
	profileChangeTalent     = regexp.MustCompile(`^(?:天赋|技能|行迹)\s*(.+)$`)
	profileChangeBadTalent  = regexp.MustCompile(`[^0-9\s,，、/]`)
	profileChangeDigits     = regexp.MustCompile(`\d{1,2}`)
	profileChangeLevel      = regexp.MustCompile(`^(?:\d{1,3}\s*级|等级\s*\d{1,3}\s*级?)$`)
	profileChangeLevelNum   = regexp.MustCompile(`(\d{1,3})`)
	profileChangeAffix      = regexp.MustCompile(`(?:精炼?|叠影?)\s*([1-5一二三四五满])|([1-5一二三四五满])\s*(?:精炼?|叠影?)`)
	profileChangeLevelTail  = regexp.MustCompile(`(?:等级\s*)?(\d{1,3})\s*级`)
	profileChangeUIDPrefix  = regexp.MustCompile(`(?i)^uid\s*:?\s*`)
	profileChangeUIDStart   = regexp.MustCompile(`^((?:18|[1-9])[0-9]{8,9})`)
	profileChangeUIDEnd     = regexp.MustCompile(`((?:18|[1-9])[0-9]{8,9})$`)
	profileChangeCrossOwner = regexp.MustCompile(`^.+(?:的)(?:武器|光锥|圣遗物|遗器|花|毛|沙|杯|头|手|衣|鞋|球|绳)`)
	profileChangeBareSlot   = regexp.MustCompile(`^(?:花|毛|沙|杯|头|手|衣|鞋|球|绳)$`)
	profileChangeSlotWords  = regexp.MustCompile(`(生之花|死之羽|时之沙|空之杯|理之冠|攻击沙|火伤杯|量子球|连接绳|位面球|头部|手部|躯干|脚部)`)
)

var profileChangeChineseNumbers = map[string]int{
	"零": 0, "一": 1, "二": 2, "三": 3, "四": 4, "五": 5, "六": 6, "满": 6,
}

// parseProfileChangeCommand parses only the change branch. It intentionally
// does not reuse parseProfileCommand's greedy name capture, because
// "#胡桃面板换护摩" would otherwise become a character named
// "胡桃面板换护摩" before the change text is removed.
func parseProfileChangeCommand(text string) (profileChangeCommand, bool) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return profileChangeCommand{}, false
	}
	command := profileChangeCommand{Mode: "profile"}
	if strings.HasPrefix(raw, "*") || strings.Contains(raw, "星铁") {
		command.Game = "sr"
	}
	if strings.Contains(raw, "原神") {
		command.Game = "gs"
	}

	cleaned := strings.TrimSpace(strings.TrimLeft(raw, "#*"))
	cleaned = strings.ReplaceAll(cleaned, "星铁", "")
	cleaned = strings.ReplaceAll(cleaned, "原神", "")
	cleaned = strings.ReplaceAll(cleaned, "面版", "面板")
	cleaned = profileChangeUIDPrefix.ReplaceAllString(cleaned, "")
	if match := profileChangeUIDStart.FindStringSubmatch(cleaned); match != nil {
		command.UID = match[1]
		cleaned = strings.TrimSpace(cleaned[len(match[1]):])
	}

	separator := profileChangeSeparator.FindStringIndex(cleaned)
	if separator == nil {
		return profileChangeCommand{}, false
	}
	head := strings.TrimSpace(cleaned[:separator[0]])
	tail := strings.TrimSpace(cleaned[separator[1]:])
	if head == "" || tail == "" {
		return profileChangeCommand{}, false
	}
	if match := profileChangeUIDEnd.FindStringSubmatch(tail); match != nil {
		if command.UID == "" {
			command.UID = match[1]
		}
		tail = strings.TrimSpace(tail[:len(tail)-len(match[1])])
	}
	if tail == "" {
		return profileChangeCommand{}, false
	}
	if uid := profileUIDPattern.FindString(head); uid != "" {
		command.UID = uid
		head = strings.Replace(head, uid, "", 1)
	}
	head = profileUIDPattern.ReplaceAllString(head, "")
	head = strings.TrimSpace(head)

	headMatch := profileChangeHead.FindStringSubmatch(head)
	if headMatch == nil || strings.TrimSpace(headMatch[1]) == "" {
		return profileChangeCommand{}, false
	}
	command.Name = strings.TrimSpace(strings.Trim(headMatch[1], "#* "))
	switch headMatch[2] {
	case "详细", "详情", "面板", "面版":
		command.Mode = "profile"
	case "圣遗物", "遗器":
		command.Mode = "artis"
	case "":
		command.Mode = "profile"
	default:
		if strings.HasPrefix(headMatch[2], "伤害") {
			command.Mode = "dmg"
			if headMatch[3] != "" {
				command.DamageIndex, _ = strconv.Atoi(headMatch[3])
			}
		}
	}
	if command.Name == "" {
		return profileChangeCommand{}, false
	}

	change := &ProfileChange{}
	tail = profileChangeSeparator.ReplaceAllString(tail, "换")
	segmentGame := command.Game
	if segmentGame == "" {
		segmentGame = "gs"
	}
	for _, segment := range strings.Split(tail, "换") {
		if message := parseProfileChangeSegment(strings.TrimSpace(segment), segmentGame, change); message != "" {
			command.Unsupported = message
			break
		}
	}
	if command.Unsupported == "" {
		if len(change.Tokens) == 0 && change.Cons == nil && change.Talent == nil &&
			change.Level == nil && !change.TreesFull {
			command.Unsupported = "没有可识别的换配装指令"
		} else if len(change.Tokens) == 0 && (change.WeaponLevel != nil || change.WeaponAffix != nil) {
			command.Unsupported = "武器等级/精炼必须和武器名称一起使用"
		}
	}
	command.Change = change
	return command, true
}

func parseProfileChangeSegment(segment, game string, change *ProfileChange) string {
	if segment == "" {
		return ""
	}
	if segment == "满行迹" {
		if game == "gs" {
			return "满行迹仅支持星铁"
		}
		change.TreesFull = true
		return ""
	}
	if match := profileChangeCons.FindStringSubmatch(segment); match != nil {
		value, ok := profileChangeNumber(match[1])
		if !ok {
			return "无法识别命座数值"
		}
		change.Cons = &value
		return ""
	}
	if match := profileChangeTalent.FindStringSubmatch(segment); match != nil {
		rest := strings.TrimSpace(match[1])
		if profileChangeBadTalent.MatchString(rest) {
			return "天赋/行迹数值格式不支持"
		}
		values := profileChangeDigits.FindAllString(rest, -1)
		if len(values) != 3 && len(values) != 4 {
			return "天赋/行迹需要 3 个（原神）或 4 个（星铁）数值"
		}
		if game == "gs" && len(values) != 3 {
			return "原神天赋需要 3 个数值"
		}
		if game == "sr" && len(values) != 4 {
			return "星铁行迹需要 4 个数值"
		}
		keys := []string{"a", "e", "q"}
		if len(values) == 4 {
			keys = []string{"a", "e", "t", "q"}
		}
		talent := map[string]int{}
		for index, value := range values {
			number, err := strconv.Atoi(value)
			if err != nil || number < 1 {
				return "天赋/行迹数值必须在 1–15 之间"
			}
			if number > 15 {
				number = 15
			}
			talent[keys[index]] = number
		}
		change.Talent = talent
		return ""
	}
	if profileChangeLevel.MatchString(segment) {
		valueText := profileChangeLevelNum.FindString(segment)
		value, err := strconv.Atoi(valueText)
		if err != nil || value < 1 || value > 100 {
			return "角色等级必须在 1–100 之间"
		}
		change.Level = &value
		return ""
	}

	token, level, affix, message := parseProfileChangeWeaponToken(segment)
	if message != "" {
		return message
	}
	if level != nil || affix != nil {
		if change.WeaponLevel != nil || change.WeaponAffix != nil {
			return "只能指定一把武器/光锥的等级或精炼"
		}
		change.WeaponIndex = len(change.Tokens)
	}
	change.Tokens = append(change.Tokens, token)
	if level != nil {
		change.WeaponLevel = level
	}
	if affix != nil {
		change.WeaponAffix = affix
	}
	return ""
}

func parseProfileChangeWeaponToken(segment string) (string, *int, *int, string) {
	work := strings.TrimSpace(segment)
	work = strings.TrimSpace(strings.TrimPrefix(work, "武器"))
	work = strings.TrimSpace(strings.TrimPrefix(work, "光锥"))
	if work == "" {
		return "", nil, nil, "仅写「武器/光锥」时尚未迁移默认武器"
	}

	var level *int
	if match := profileChangeLevelTail.FindStringSubmatch(work); match != nil {
		value, err := strconv.Atoi(match[1])
		if err != nil || value < 1 || value > 100 {
			return "", nil, nil, "武器/光锥等级必须在 1–100 之间"
		}
		level = &value
		work = strings.Replace(work, match[0], "", 1)
	}
	var affix *int
	if match := profileChangeAffix.FindStringSubmatch(work); match != nil {
		valueText := match[1]
		if valueText == "" {
			valueText = match[2]
		}
		value, ok := profileChangeNumber(valueText)
		if !ok || value < 1 || value > 5 {
			return "", nil, nil, "精炼/叠影必须在 1–5 之间"
		}
		affix = &value
		index := profileChangeAffix.FindStringIndex(work)
		work = strings.TrimSpace(work[:index[0]] + work[index[1]:])
	}
	work = strings.TrimSpace(work)
	if work == "" {
		return "", nil, nil, "没有识别到武器/光锥名称"
	}
	if profileChangeBareSlot.MatchString(work) {
		return "", nil, nil, "单部位替换暂不支持"
	}
	if profileUIDPattern.MatchString(work) || profileChangeCrossOwner.MatchString(work) {
		return "", nil, nil, "跨角色/跨 UID 取装备暂不支持"
	}
	if strings.Contains(work, "+") {
		return "", nil, nil, "多套装组合暂不支持"
	}
	if profileChangeSlotWords.MatchString(work) {
		return "", nil, nil, "单部位替换暂不支持"
	}
	return work, level, affix, ""
}

func profileChangeNumber(value string) (int, bool) {
	if number, err := strconv.Atoi(value); err == nil {
		return number, true
	}
	number, ok := profileChangeChineseNumbers[value]
	return number, ok
}

// CacheKey is stable for the same parsed change and intentionally excludes
// account/group/user. The card cache prepends its own generation and template
// version, so a normal profile can never collide with a simulated one.
func (change *ProfileChange) CacheKey() string {
	if change == nil {
		return ""
	}
	encoded, err := json.Marshal(change)
	if err != nil {
		return fmt.Sprintf("%#v", change)
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func (change *ProfileChange) Summary() string {
	if change == nil {
		return ""
	}
	parts := make([]string, 0, 6)
	if len(change.Tokens) > 0 {
		tokens := make([]string, 0, len(change.Tokens))
		for index, token := range change.Tokens {
			if index == change.WeaponIndex && (change.WeaponLevel != nil || change.WeaponAffix != nil) {
				token += " ("
				if change.WeaponLevel != nil {
					token += fmt.Sprintf("Lv.%d", *change.WeaponLevel)
				}
				if change.WeaponAffix != nil {
					if change.WeaponLevel != nil {
						token += " "
					}
					token += fmt.Sprintf("精%d", *change.WeaponAffix)
				}
				token += ")"
			}
			tokens = append(tokens, token)
		}
		parts = append(parts, "换"+strings.Join(tokens, "、"))
	}
	if change.Level != nil {
		parts = append(parts, fmt.Sprintf("%d级", *change.Level))
	}
	if change.Cons != nil {
		parts = append(parts, fmt.Sprintf("%d命", *change.Cons))
	}
	if len(change.Talent) > 0 {
		order := []string{"a", "e", "q", "t"}
		values := make([]string, 0, len(change.Talent))
		for _, key := range order {
			if value, ok := change.Talent[key]; ok {
				values = append(values, strconv.Itoa(value))
			}
		}
		if len(values) > 0 {
			parts = append(parts, "天赋"+strings.Join(values, "/"))
		}
	}
	if change.TreesFull {
		parts = append(parts, "满行迹")
	}
	return strings.Join(parts, "；")
}
