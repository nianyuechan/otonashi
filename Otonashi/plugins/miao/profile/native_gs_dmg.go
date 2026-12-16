package profile

import (
	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/dmg"
)

// nativeGSDamageCalc rebuilds the Avatar.calcDmg input from the converted
// profile and evaluates the character's calc.js rule with the shared engine,
// replacing the earlier hardcoded Raiden-only implementation.
func nativeGSDamageCalc(profile *nativeGSProfile, request Request, resourceRoot string) (any, error) {
	ds := nativeGSDamageDS(profile)
	sets, _ := ds["artis"].(map[string]any)
	order := make([]string, 0, len(sets))
	for _, name := range nativeGSSetOrder(profile) {
		if _, ok := sets[name]; ok {
			order = append(order, name)
		}
	}
	result, err := dmg.Calculate(dmg.Input{
		Game:          "gs",
		CharacterName: profile.Character.Name,
		EnemyLv:       103,
		Mode:          request.Mode,
		DmgIdx:        request.DamageIndex,
		IdxIsInput:    request.IndexIsInput,
		UID:           profile.UID,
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

// nativeGSDamageDS mirrors the ds object assembled by Avatar.calcDmg: scalar
// totals, the staticAttr base/plus/pct breakdown, artifact set counts, talent
// levels and the equipped weapon summary.
func nativeGSDamageDS(profile *nativeGSProfile) map[string]any {
	attr := map[string]any{"_calc": true}
	static := map[string]any{}
	for key, value := range profile.Attr {
		if value == nil {
			continue
		}
		static[key] = map[string]any{"base": value.Base, "plus": value.Plus, "pct": value.Pct}
	}
	for _, key := range []string{"atk", "def", "hp", "mastery", "recharge", "cpct", "cdmg", "dmg", "phy", "heal", "shield", "coloringDmg"} {
		attr[key] = profile.Attr[key].total()
	}
	for _, key := range []string{"atk", "def", "hp"} {
		attr[key+"Base"] = profile.Attr[key].Base
	}
	attr["staticAttr"] = static

	// ArtisSet.getSetData only keeps sets with at least two pieces and reports
	// the active bonus tier (2 or 4), not the equipped piece count.
	sets := map[string]any{}
	for name, count := range nativeGSSetCounts(profile) {
		if count < 2 {
			continue
		}
		if count > 4 {
			count = 4
		}
		sets[name] = count
	}
	talent := map[string]any{}
	for key, value := range profile.Talent {
		talent[key] = value.Level
	}
	weapon := map[string]any{}
	if profile.Weapon != nil {
		weapon["name"] = profile.Weapon.Name
		weapon["affix"] = profile.Weapon.Affix
		weapon["level"] = profile.Weapon.Level
	}
	return map[string]any{
		"id":     profile.Character.ID,
		"level":  profile.Level,
		"elem":   profile.Character.Elem,
		"attr":   attr,
		"cons":   profile.Cons,
		"artis":  sets,
		"uid":    profile.UID,
		"talent": talent,
		"weapon": weapon,
	}
}
