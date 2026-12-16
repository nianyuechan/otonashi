package profile

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

// applyNativeGSChange applies the same-character subset of upstream
// ProfileChange.getProfile: level/cons/talent, one weapon and one artifact set.
// Cross-character and per-slot sourcing are intentionally rejected instead of
// silently producing a different panel.
func applyNativeGSChange(profile *nativeGSProfile, change *ProfileChange, resources string) error {
	if profile == nil || change == nil {
		return nil
	}
	if profile.Character == nil {
		return fmt.Errorf("原神角色数据缺失")
	}
	if change.TreesFull {
		return fmt.Errorf("满行迹仅支持星铁")
	}
	if len(change.Talent) > 0 {
		if _, exists := change.Talent["t"]; exists {
			return fmt.Errorf("原神天赋需要 a/e/q 三个数值")
		}
	}
	if change.Level != nil {
		level := *change.Level
		if level < 1 || level > 100 {
			return fmt.Errorf("角色等级越界：%d", level)
		}
		profile.Level = level
		profile.Promote = nativeGSCalcPromote(level)
	}
	if change.Cons != nil {
		cons := *change.Cons
		if cons < 0 || cons > 6 {
			return fmt.Errorf("命座必须在 0–6 之间")
		}
		profile.Cons = cons
	}

	if change.Cons != nil {
		profile.Talent = nativeGSAvatarTalent(profile.Character, cloneNativeGSSkillLevels(profile), profile.Cons)
	}
	if change.Talent != nil {
		for key, value := range change.Talent {
			talent, exists := profile.Talent[key]
			if !exists {
				return fmt.Errorf("角色没有天赋 %q", key)
			}
			if value < 1 {
				value = 1
			}
			if value > 15 {
				value = 15
			}
			talent.Level = value
			profile.Talent[key] = talent
		}
	}

	var artifactSet *nativeGSArtifactSet
	var weapon *nativeGSWeapon
	weaponLevelApplied := false
	for index, token := range change.Tokens {
		if artifactSet == nil {
			if candidate, ok := findNativeGSArtifactSet(profile, resources, token); ok {
				artifactSet = &candidate
				continue
			}
		}
		if weapon == nil {
			var level, affix *int
			if index == change.WeaponIndex {
				level, affix = change.WeaponLevel, change.WeaponAffix
			}
			if candidate, err := loadNativeGSChangedWeapon(profile, resources, token, level, affix); err == nil {
				weapon = candidate
				if level != nil || affix != nil {
					weaponLevelApplied = true
				}
				continue
			} else if !isNativeGSNameMiss(err) {
				return err
			}
		}
		return fmt.Errorf("未找到武器/光锥或圣遗物套装：%s", token)
	}
	if len(change.Tokens) == 0 && (change.WeaponLevel != nil || change.WeaponAffix != nil) {
		return fmt.Errorf("武器等级/精炼必须和武器名称一起使用")
	}
	if (change.WeaponLevel != nil || change.WeaponAffix != nil) && !weaponLevelApplied {
		return fmt.Errorf("武器等级/精炼必须和武器名称一起使用")
	}
	if weapon != nil {
		profile.Weapon = weapon
	}
	if artifactSet != nil {
		applyNativeGSArtifactSet(profile, *artifactSet)
	}
	return nil
}

func cloneNativeGSSkillLevels(profile *nativeGSProfile) map[string]int {
	levels := make(map[string]int, len(profile.SkillLevels))
	for key, value := range profile.SkillLevels {
		levels[key] = value
	}
	if len(levels) == 0 {
		for key, talent := range profile.Talent {
			levels[key] = talent.Original
		}
	}
	return levels
}

type nativeGSNameMiss struct{ name string }

func (e nativeGSNameMiss) Error() string { return "miao profile name not found: " + e.name }

func isNativeGSNameMiss(err error) bool {
	_, ok := err.(nativeGSNameMiss)
	return ok
}

func loadNativeGSChangedWeapon(profile *nativeGSProfile, resources, token string, levelValue, affixValue *int) (*nativeGSWeapon, error) {
	id, weaponType, star, ok := findNativeGSWeapon(resources, token, profile.Character.Weapon)
	if !ok {
		return nil, nativeGSNameMiss{name: token}
	}
	if profile.Character.Weapon != "" && weaponType != profile.Character.Weapon {
		return nil, fmt.Errorf("武器 %s 类型为 %s，不能装备给 %s", token, weaponType, profile.Character.Name)
	}
	level := 90
	affix := 1
	if profile.Weapon != nil {
		level, affix = profile.Weapon.Level, profile.Weapon.Affix
	}
	if levelValue != nil {
		level = *levelValue
	}
	if level < 1 {
		level = 1
	}
	if level > 90 {
		level = 90
	}
	if affixValue != nil {
		affix = *affixValue
	} else if star == 5 && profile.Weapon != nil && profile.Weapon.Star != 5 {
		affix = 1
	}
	if affix < 1 {
		affix = 1
	}
	if affix > 5 {
		affix = 5
	}
	weapon, err := nativeGSLoadWeapon(resources, id, level, nil, map[string]int{strconv.Itoa(id): affix - 1})
	if err != nil {
		return nil, err
	}
	return weapon, nil
}

func findNativeGSWeapon(resources string, token, preferredType string) (int, string, int, bool) {
	token = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(token), "套"))
	if token == "" {
		return 0, "", 0, false
	}
	aliasMap := nativeGSWeaponAliases(resources)
	types := []string{"polearm", "catalyst", "sword", "bow", "claymore"}
	if preferredType != "" {
		types = append([]string{preferredType}, types...)
	}
	seen := map[string]bool{}
	for _, weaponType := range types {
		if seen[weaponType] {
			continue
		}
		seen[weaponType] = true
		var catalog map[string]struct {
			Name string `json:"name"`
			Star int    `json:"star"`
		}
		if err := nativeGSReadJSON(filepath.Join(resources, "meta-gs", "weapon", weaponType, "data.json"), &catalog); err != nil {
			continue
		}
		for idText, entry := range catalog {
			if entry.Name != token && !aliasMap[token][entry.Name] {
				continue
			}
			id, err := strconv.Atoi(idText)
			if err != nil {
				continue
			}
			return id, weaponType, entry.Star, true
		}
	}
	return 0, "", 0, false
}

func nativeGSWeaponAliases(resources string) map[string]map[string]bool {
	aliases := map[string]map[string]bool{}
	abbr := nativeGSWeaponMeta(resources, "alias.js", "abbr")
	if abbr == nil {
		return aliases
	}
	for _, name := range abbr.Keys() {
		value, _ := abbr.Get(name)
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

func findNativeGSArtifactSet(profile *nativeGSProfile, resources, token string) (nativeGSArtifactSet, bool) {
	sets := profile.ArtifactSets
	if sets == nil {
		if err := nativeGSReadJSON(filepath.Join(resources, "meta-gs", "artifact", "data.json"), &sets); err != nil {
			return nativeGSArtifactSet{}, false
		}
	}
	candidates := []string{strings.TrimSpace(token)}
	if trimmed := strings.TrimSuffix(candidates[0], "套"); trimmed != candidates[0] {
		candidates = append(candidates, trimmed)
	}
	if trimmed := strings.TrimRight(candidates[0], "24"); trimmed != candidates[0] && len(trimmed) > 1 {
		candidates = append(candidates, trimmed)
	}
	aliases := nativeGSArtifactSetAliases(resources)
	for _, candidate := range candidates {
		if set, ok := sets[candidate]; ok {
			return set, true
		}
		for fullName := range aliases[candidate] {
			if set, ok := sets[fullName]; ok {
				return set, true
			}
		}
	}
	return nativeGSArtifactSet{}, false
}

func nativeGSArtifactSetAliases(resources string) map[string]map[string]bool {
	aliases := map[string]map[string]bool{}
	module := nativeGSModules.load(nativeGSMetaPath(resources, "artifact", "alias.js"), false, nil)
	if module == nil {
		return aliases
	}
	object, _ := module.Exports["setAbbr"].(*jsmini.Object)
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

func applyNativeGSArtifactSet(profile *nativeGSProfile, set nativeGSArtifactSet) {
	for position := 1; position <= 5; position++ {
		artifact := profile.Artifacts[position]
		if artifact == nil {
			continue
		}
		entry, ok := set.Idxs[strconv.Itoa(position)]
		if !ok || entry.Name == "" {
			continue
		}
		artifact.Name = entry.Name
		artifact.Set = set.Name
		artifact.Img = fmt.Sprintf("meta-gs/artifact/imgs/%s/%d.webp", set.Name, position)
	}
}
