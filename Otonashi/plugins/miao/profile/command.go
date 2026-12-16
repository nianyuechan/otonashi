package profile

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	profileRulePattern        = regexp.MustCompile(`^#*([^#]+)\s*(详细|详情|面板|面版|圣遗物|遗器|武器[1-7]?|伤害([1-9]+\d*)?)\s*(\d{9,10})*(.*[换变改].*)?$`)
	profileListRulePattern    = regexp.MustCompile(`^[#*](星铁|原神)?(面板角色|角色面板|面板)(列表)?\s*(\d{9,10})?$`)
	profileRefreshRulePattern = regexp.MustCompile(`^[#*](星铁|原神)?(全部面板更新|更新全部面板|获取游戏角色详情|更新面板|面板更新)\s*(\d{9,10})?$`)
	profileUIDPattern         = regexp.MustCompile(`(18|[1-9])[0-9]{8}`)
	profileNameClean          = regexp.MustCompile(`#|老婆|老公|星铁|原神`)
	profileDamageTail         = regexp.MustCompile(`(?:伤害|武器)(\d*)$`)
	profileDamageClean        = regexp.MustCompile(`(伤害|武器)+\d*`)
	profileRankTrigger        = regexp.MustCompile(`最强|最高|最高分|最牛|第一`)
	profileRankMark           = regexp.MustCompile(`分|圣遗物|遗器|评分|ACE`)
	profileRankWords          = regexp.MustCompile(`最强|最高分|第一|最高|最牛|圣遗物|遗器|评分|群`)
	profilePanelSkip          = regexp.MustCompile(`更新|录入|输入`)
	profileRefreshTail        = regexp.MustCompile(`(详情|详细|面板)更新$`)
	profilePanelTail          = regexp.MustCompile(`(详情|详细|面板|面版)\s*$`)
	profilePanelClean         = regexp.MustCompile(`详情|详细|面板|更新`)
	profileArtisClean         = regexp.MustCompile(`圣遗物|遗器`)
	profileSwapWords          = regexp.MustCompile(`[换变改]`)
)

type profileCommand struct {
	Name         string
	UID          string
	Mode         string
	DamageIndex  int
	IndexIsInput bool
	Game         string
}

type profileListCommand struct {
	UID  string
	Game string
}

// parseProfileCommand mirrors the local TRSS profileDetail route and the
// subsequent ProfileDetail.detail mode selection. Character lookup and UID
// binding remain separate because they need the metadata catalog and event.
func parseProfileCommand(text string) (profileCommand, bool) {
	if text == "" || !profileRulePattern.MatchString(text) {
		return profileCommand{}, false
	}
	msg := text
	starRail := strings.HasPrefix(msg, "*")
	if starRail {
		msg = strings.TrimSpace(strings.TrimPrefix(msg, "*"))
	}
	command := profileCommand{Mode: "profile"}
	if uid := profileUIDPattern.FindString(msg); uid != "" {
		command.UID = uid
		msg = strings.Replace(msg, uid, "", 1)
	}
	name := strings.TrimSpace(profileNameClean.ReplaceAllString(msg, ""))
	msg = strings.Replace(msg, "面版", "面板", 1)
	name = strings.Replace(name, "面版", "面板", 1)
	damage := profileDamageTail.FindStringSubmatch(name)
	if profileRankTrigger.MatchString(msg) {
		command.Mode = "rank-dmg"
		if profileRankMark.MatchString(msg) {
			command.Mode = "rank-mark"
		}
		name = profileRankWords.ReplaceAllString(name, "")
	}
	if profilePanelTail.MatchString(msg) && !profilePanelSkip.MatchString(msg) {
		command.Mode = "profile"
		name = strings.TrimSpace(regexp.MustCompile(`详情|详细|面板`).ReplaceAllString(name, ""))
	} else if len(damage) > 0 {
		command.Mode = "dmg"
		name = strings.TrimSpace(profileDamageClean.ReplaceAllString(name, ""))
		if damage[1] != "" {
			command.DamageIndex, _ = strconv.Atoi(damage[1])
			command.IndexIsInput = true
		}
	} else if profileRefreshTail.MatchString(msg) || (strings.Contains(msg, "更新") && regexp.MustCompile(`(详情|详细|面板)$`).MatchString(msg)) {
		command.Mode = "refresh"
		name = strings.TrimSpace(profilePanelClean.ReplaceAllString(name, ""))
	} else if strings.Contains(msg, "圣遗物") || strings.Contains(msg, "遗器") {
		command.Mode = "artis"
		name = profileArtisClean.ReplaceAllString(name, "")
	}
	// 换配装 / 换面板 / 改名仍是未迁移分支：标记为 swap，让规则主动退让，
	// 不要把 "胡桃面板换攻击沙" 当成角色名送去查询。
	if (command.Mode == "profile" || command.Mode == "dmg") && profileSwapWords.MatchString(msg) {
		command.Mode = "swap"
	}
	command.Name = strings.TrimSpace(name)
	if command.Name == "" {
		return profileCommand{}, false
	}
	if starRail || strings.Contains(msg, "星铁") {
		command.Game = "sr"
	}
	return command, true
}

func parseProfileListCommand(text string) (profileListCommand, bool) {
	return parseProfileListRule(text, profileListRulePattern, 4)
}

func parseProfileRefreshCommand(text string) (profileListCommand, bool) {
	return parseProfileListRule(text, profileRefreshRulePattern, 3)
}

func parseProfileListRule(text string, pattern *regexp.Regexp, uidIndex int) (profileListCommand, bool) {
	match := pattern.FindStringSubmatch(text)
	if match == nil {
		return profileListCommand{}, false
	}
	game := "gs"
	if strings.HasPrefix(text, "*") || match[1] == "星铁" {
		game = "sr"
	}
	return profileListCommand{UID: match[uidIndex], Game: game}, true
}
