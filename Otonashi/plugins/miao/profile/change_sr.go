package profile

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

func applyNativeSRChange(profile *nativeSRProfile, change *ProfileChange) error {
	if profile == nil || change == nil {
		return nil
	}
	if profile.resources == nil {
		return fmt.Errorf("星铁资源未加载")
	}
	if len(change.Talent) > 0 {
		if _, exists := change.Talent["t"]; !exists {
			return fmt.Errorf("星铁行迹需要 a/e/t/q 四个数值")
		}
	}
	if change.Level != nil {
		level := *change.Level
		if level < 1 || level > 80 {
			return fmt.Errorf("角色等级越界：%d", level)
		}
		profile.avatar.Level = level
		profile.avatar.Promotion = nativeSRChangePromote(level)
	}
	if change.Cons != nil {
		cons := *change.Cons
		if cons < 0 || cons > 6 {
			return fmt.Errorf("星魂必须在 0–6 之间")
		}
		profile.avatar.Rank = cons
	}
	if change.Cons != nil || change.TreesFull {
		profile.buildTalentAndTrees()
	}
	if change.TreesFull {
		ids := make([]string, 0, len(profile.resources.char.Tree))
		for id := range profile.resources.char.Tree {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return nativeSRStringInt(ids[i]) < nativeSRStringInt(ids[j]) })
		profile.trees = ids
	}
	if change.Talent != nil {
		for key, value := range change.Talent {
			entry, exists := profile.talent[key]
			if !exists {
				return fmt.Errorf("角色没有行迹 %q", key)
			}
			object, ok := entry.(map[string]any)
			if !ok {
				return fmt.Errorf("行迹 %q 数据结构异常", key)
			}
			if value < 1 {
				value = 1
			}
			if value > 15 {
				value = 15
			}
			object["level"] = value
			profile.talent[key] = object
			profile.talentLv[key] = value
		}
	}

	var artifactSet *nativeSRArtifactSet
	var weapon *nativeSRWeaponSummary
	weaponTokenIndex := -1
	for index, token := range change.Tokens {
		if artifactSet == nil {
			if candidate, ok := findNativeSRArtifactSet(profile, token); ok {
				artifactSet = &candidate
				continue
			}
		}
		if weapon == nil {
			if candidate, ok := findNativeSRWeapon(profile, token); ok {
				weapon = &candidate
				weaponTokenIndex = index
				continue
			}
		}
		return fmt.Errorf("未找到光锥或遗器套装：%s", token)
	}
	if len(change.Tokens) == 0 && (change.WeaponLevel != nil || change.WeaponAffix != nil) {
		return fmt.Errorf("光锥等级/叠影必须和光锥名称一起使用")
	}
	if (change.WeaponLevel != nil || change.WeaponAffix != nil) && (weapon == nil || weaponTokenIndex != change.WeaponIndex) {
		return fmt.Errorf("光锥等级/叠影必须和光锥名称一起使用")
	}
	if weapon != nil {
		if profile.resources.char.Weapon != "" && weapon.Type != "" && weapon.Type != profile.resources.char.Weapon {
			return fmt.Errorf("光锥 %s 类型为 %s，不能装备给 %s", weapon.Name, weapon.Type, profile.resources.char.Name)
		}
		level := 80
		affix := 1
		if profile.avatar.Equipment.Level > 0 {
			level = profile.avatar.Equipment.Level
		}
		if profile.avatar.Equipment.Rank > 0 {
			affix = profile.avatar.Equipment.Rank
		}
		if change.WeaponLevel != nil {
			level = *change.WeaponLevel
		}
		if level < 1 {
			level = 1
		}
		if level > 80 {
			level = 80
		}
		if change.WeaponAffix != nil {
			affix = *change.WeaponAffix
		} else if weapon.Star == 5 && profile.weaponMeta != nil && profile.weaponMeta.Star < 5 {
			affix = 1
		}
		if affix < 1 {
			affix = 1
		}
		if affix > 5 {
			affix = 5
		}
		profile.avatar.Equipment.TID = weapon.ID
		profile.avatar.Equipment.Level = level
		profile.avatar.Equipment.Promotion = nativeSRChangePromote(level)
		profile.avatar.Equipment.Rank = affix
		if err := profile.buildWeapon(); err != nil {
			return err
		}
	}
	if artifactSet != nil {
		applyNativeSRArtifactSet(profile, *artifactSet)
	}
	profile.calcAttr()
	return nil
}

func nativeSRChangePromote(level int) int {
	steps := []int{1, 20, 30, 40, 50, 60, 70, 80}
	for index := 0; index+1 < len(steps); index++ {
		if level >= steps[index] && level <= steps[index+1] {
			return index
		}
	}
	return len(steps) - 1
}

func findNativeSRWeapon(profile *nativeSRProfile, token string) (nativeSRWeaponSummary, bool) {
	aliases := nativeSRWeaponAliases(profile.resources)
	for idText, summary := range profile.resources.weapons {
		if summary.Name != token && !aliases[token][summary.Name] {
			continue
		}
		id, err := strconv.Atoi(idText)
		if err != nil {
			continue
		}
		summary.ID = id
		return summary, true
	}
	return nativeSRWeaponSummary{}, false
}

func nativeSRWeaponAliases(resources *nativeSRResources) map[string]map[string]bool {
	aliases := map[string]map[string]bool{}
	if resources == nil {
		return aliases
	}
	module := nativeGSModules.load(nativeSRMetaPath(resources.root, "weapon", "alias.js"), false, nil)
	if module == nil {
		return aliases
	}
	object, _ := module.Exports["abbr"].(*jsmini.Object)
	if object == nil {
		return aliases
	}
	for _, name := range object.Keys() {
		value, _ := object.Get(name)
		text, _ := value.(string)
		for _, alias := range strings.Split(text, ",") {
			alias = strings.TrimSpace(alias)
			if alias == "" {
				continue
			}
			if aliases[alias] == nil {
				aliases[alias] = map[string]bool{}
			}
			aliases[alias][name] = true
		}
	}
	return aliases
}

func findNativeSRArtifactSet(profile *nativeSRProfile, token string) (nativeSRArtifactSet, bool) {
	if profile == nil || profile.resources == nil {
		return nativeSRArtifactSet{}, false
	}
	token = strings.TrimSpace(token)
	candidates := []string{token}
	if trimmed := strings.TrimSuffix(token, "套"); trimmed != token {
		candidates = append(candidates, trimmed)
	}
	aliases := nativeSRArtifactSetAliases(profile.resources)
	for _, set := range profile.resources.artifactSets {
		for _, candidate := range candidates {
			if set.Name == candidate || aliases[candidate][set.Name] {
				return set, true
			}
		}
	}
	return nativeSRArtifactSet{}, false
}

func nativeSRArtifactSetAliases(resources *nativeSRResources) map[string]map[string]bool {
	aliases := map[string]map[string]bool{}
	if resources == nil {
		return aliases
	}
	module := nativeGSModules.load(nativeSRMetaPath(resources.root, "artifact", "alias.js"), false, nil)
	if module == nil {
		return aliases
	}
	object, _ := module.Exports["artiSetAbbr"].(*jsmini.Object)
	if object == nil {
		return aliases
	}
	for _, name := range object.Keys() {
		value, _ := object.Get(name)
		text, _ := value.(string)
		for _, alias := range strings.Split(text, ",") {
			alias = strings.TrimSpace(alias)
			if alias == "" {
				continue
			}
			if aliases[alias] == nil {
				aliases[alias] = map[string]bool{}
			}
			aliases[alias][name] = true
		}
	}
	return aliases
}

func applyNativeSRArtifactSet(profile *nativeSRProfile, set nativeSRArtifactSet) {
	for index := 1; index <= 6; index++ {
		relic := profile.relics[index]
		if relic == nil {
			continue
		}
		piece, ok := set.Idxs[strconv.Itoa(index)]
		if !ok || piece.Name == "" {
			continue
		}
		relic.Piece = piece
	}
	profile.setOrder = nil
	profile.setCounts = map[string]int{}
	for index := 1; index <= 6; index++ {
		relic := profile.relics[index]
		if relic == nil {
			continue
		}
		if _, seen := profile.setCounts[relic.Piece.Set]; !seen {
			profile.setOrder = append(profile.setOrder, relic.Piece.Set)
		}
		profile.setCounts[relic.Piece.Set]++
	}
}
