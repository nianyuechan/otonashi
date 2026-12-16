package profile

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

// nativeGSDefaultAttrWeight is the fallback scoring table used when a character
// has neither an artis.js rule nor an entry in artis-mark.js.
var nativeGSDefaultAttrWeight = map[string]float64{"atk": 75, "cpct": 100, "cdmg": 100, "dmg": 100, "phy": 100}

// nativeGSWeaponWeightCfg mirrors ArtisMarkCfg.weaponCfg.
var nativeGSWeaponWeightCfg = map[string]struct {
	Attr      string
	Abbr      string
	Max       float64
	Min       float64
	HasLimits bool
}{
	"磐岩结绿":  {Attr: "hp", Abbr: "绿剑", Max: 30, Min: 15, HasLimits: true},
	"猎人之径":  {Attr: "mastery"},
	"薙草之稻光": {Attr: "recharge", Abbr: "薙刀"},
	"护摩之杖":  {Attr: "hp", Abbr: "护摩", Max: 18, Min: 10, HasLimits: true},
}

var nativeGSFavoniusPattern = regexp.MustCompile(`^西风(长枪|大剑|剑|猎弓|秘典)$`)

type nativeGSWeightResolver struct {
	profile   *nativeGSProfile
	resources string
	useful    *jsmini.Object
	setAbbrs  []string
}

// nativeGSArtisScoreCfg reproduces ArtisMarkCfg.getCharArtisCfg: it evaluates
// the character artis.js rule (or the generic fallback) and returns its title
// together with the per-attribute weights.
func nativeGSArtisScoreCfg(profile *nativeGSProfile, resources string) (string, map[string]float64) {
	resolver := &nativeGSWeightResolver{
		profile:   profile,
		resources: resources,
		useful:    nativeGSUsefulAttr(resources),
		setAbbrs:  nativeGSArtifactSetAbbrs(resources, profile),
	}
	if rule := resolver.charRule(); rule != nil {
		if value, err := jsmini.Call(rule, resolver.context()); err == nil {
			if result, ok := value.(*jsmini.Object); ok {
				title, _ := mustGet(result, "title").(string)
				weights := nativeGSJSAttrWeight(result)
				if len(weights) > 0 {
					return title, weights
				}
			}
		}
	}
	return resolver.def(nil)
}

// charRule loads the character specific artis.js rule when present.
func (r *nativeGSWeightResolver) charRule() *jsmini.Function {
	globals := map[string]any{
		"__spread": jsmini.NewNativeFunc("__spread", nativeGSCopyObject),
		"JSON":     nativeGSJSONStub(),
	}
	if r.useful != nil {
		globals["usefulAttr"] = r.useful
	}
	module := nativeGSModules.load(nativeGSMetaPath(r.resources, "character", r.profile.Character.Name, "artis.js"), true, globals)
	if module == nil {
		return nil
	}
	rule, _ := module.Exports["default"].(*jsmini.Function)
	return rule
}

func nativeGSCopyObject(args []any) (any, error) {
	clone := jsmini.NewObject()
	if source, ok := argAt(args, 0).(*jsmini.Object); ok {
		for _, key := range source.Keys() {
			value, _ := source.Get(key)
			clone.Set(key, value)
		}
	}
	return clone, nil
}

// nativeGSJSONStub backs the JSON.parse(JSON.stringify(...)) deep copy idiom
// used by some artis.js rules.
func nativeGSJSONStub() *jsmini.Object {
	object := jsmini.NewObject()
	object.Set("stringify", jsmini.NewNativeFunc("stringify", func(args []any) (any, error) {
		return argAt(args, 0), nil
	}))
	object.Set("parse", jsmini.NewNativeFunc("parse", func(args []any) (any, error) {
		return nativeGSCopyObject(args)
	}))
	return object
}

func (r *nativeGSWeightResolver) context() *jsmini.Object {
	char := r.profile.Character
	context := jsmini.NewObject()
	attr := jsmini.NewObject()
	for _, key := range []string{"hp", "atk", "def", "mastery", "recharge", "cpct", "cdmg", "dmg", "phy", "heal", "shield"} {
		if value := r.profile.Attr[key]; value != nil {
			attr.Set(key, value.total())
		}
	}
	context.Set("attr", attr)
	context.Set("elem", char.Elem)
	context.Set("cons", float64(r.profile.Cons))
	context.Set("weapon", r.weaponObject())
	context.Set("artis", r.artisObject())
	context.Set("rule", jsmini.NewNativeFunc("rule", func(args []any) (any, error) {
		return nativeGSWeightResult(jsmini.ToString(argAt(args, 0)), jsminiAttrWeightMap(argAt(args, 1))), nil
	}))
	context.Set("def", r.defFunc())
	return context
}

func (r *nativeGSWeightResolver) weaponObject() *jsmini.Object {
	object := jsmini.NewObject()
	if r.profile.Weapon == nil {
		return object
	}
	object.Set("name", r.profile.Weapon.Name)
	object.Set("affix", float64(r.profile.Weapon.Affix))
	object.Set("bonusKey", r.profile.Weapon.BonusKey)
	return object
}

// artisObject exposes only the `is(abbr+num)` predicate used by artis.js rules.
func (r *nativeGSWeightResolver) artisObject() *jsmini.Object {
	object := jsmini.NewObject()
	object.Set("is", jsmini.NewNativeFunc("is", func(args []any) (any, error) {
		check := jsmini.ToString(argAt(args, 0))
		for _, item := range strings.Split(check, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			for _, abbr := range r.setAbbrs {
				if abbr == item {
					return true, nil
				}
			}
		}
		return false, nil
	}))
	return object
}

// defFunc mirrors ArtisMarkCfg's `def` helper.
func (r *nativeGSWeightResolver) defFunc() *jsmini.Function {
	return jsmini.NewNativeFunc("def", func(args []any) (any, error) {
		title, weights := r.def(argAt(args, 0))
		return nativeGSWeightResult(title, weights), nil
	})
}

func (r *nativeGSWeightResolver) def(source any) (string, map[string]float64) {
	weights := map[string]float64{}
	if object, ok := source.(*jsmini.Object); ok {
		weights = nativeGSAttrObjectMap(object)
	} else if r.useful != nil {
		if value, exists := r.useful.Get(r.profile.Character.Name); exists {
			if object, ok := value.(*jsmini.Object); ok {
				weights = nativeGSAttrObjectMap(object)
			}
		}
	}
	if len(weights) == 0 {
		for key, value := range nativeGSDefaultAttrWeight {
			weights[key] = value
		}
	}
	title := []string{}
	affix := 1.0
	name := ""
	if r.profile.Weapon != nil {
		affix = float64(r.profile.Weapon.Affix)
		name = r.profile.Weapon.Name
	}
	weaponCheck := func(key string, maxAffixWeight, minAffixWeight, limit float64) bool {
		original := weights[key]
		if original == limit {
			return false
		}
		plus := minAffixWeight + (maxAffixWeight-minAffixWeight)*(affix-1)/4
		weights[key] = math.Min(math.Round(original+plus), limit)
		return true
	}
	check := func(key string, limit, limitPlus float64, isWeapon bool) bool {
		original := weights[key]
		if original < limit {
			plus := limitPlus
			if isWeapon {
				plus = limitPlus * (1 + affix/5) / 2
			}
			weights[key] = math.Min(math.Round(original+plus), limit)
			return true
		}
		return false
	}
	if cfg, exists := nativeGSWeaponWeightCfg[name]; exists && weights["atk"] > 0 {
		max, min := 20.0, 10.0
		if cfg.HasLimits {
			max, min = cfg.Max, cfg.Min
		}
		if weaponCheck(cfg.Attr, max, min, 100) {
			label := cfg.Abbr
			if label == "" {
				label = name
			}
			title = append(title, label)
		}
	}
	maxWeight := math.Max(math.Max(weights["atk"], weights["hp"]), math.Max(weights["def"], weights["mastery"]))
	if r.hasSetAbbr("绝缘4") && check("recharge", maxWeight, 75, false) {
		title = append(title, "绝缘4")
	}
	if nativeGSFavoniusPattern.MatchString(name) && weights["cpct"] < 100 {
		weights["cpct"] = 100
		title = append(title, "西风")
	}
	label := "通用"
	if len(title) > 0 {
		label = strings.Join(title, "")
	}
	abbr := r.profile.Character.Abbr
	if abbr == "" {
		abbr = r.profile.Character.Name
	}
	return abbr + "-" + label, weights
}

func (r *nativeGSWeightResolver) hasSetAbbr(value string) bool {
	for _, abbr := range r.setAbbrs {
		if abbr == value {
			return true
		}
	}
	return false
}

func nativeGSWeightResult(title string, weights map[string]float64) *jsmini.Object {
	object := jsmini.NewObject()
	object.Set("title", title)
	attrWeight := jsmini.NewObject()
	keys := make([]string, 0, len(weights))
	for key := range weights {
		keys = append(keys, key)
	}
	// Stable ordering keeps module caching from leaking map iteration order.
	sortStrings(keys)
	for _, key := range keys {
		attrWeight.Set(key, weights[key])
	}
	object.Set("attrWeight", attrWeight)
	return object
}

func nativeGSJSAttrWeight(result *jsmini.Object) map[string]float64 {
	value, ok := mustGet(result, "attrWeight").(*jsmini.Object)
	if !ok {
		return nil
	}
	return nativeGSAttrObjectMap(value)
}

func nativeGSAttrObjectMap(object *jsmini.Object) map[string]float64 {
	result := map[string]float64{}
	if object == nil {
		return result
	}
	for _, key := range object.Keys() {
		value, _ := object.Get(key)
		result[key] = nativeGSJSNumber(value)
	}
	return result
}

func jsminiAttrWeightMap(value any) map[string]float64 {
	object, ok := value.(*jsmini.Object)
	if !ok {
		return map[string]float64{}
	}
	return nativeGSAttrObjectMap(object)
}

func sortStrings(values []string) {
	for index := 1; index < len(values); index++ {
		for scan := index; scan > 0 && values[scan] < values[scan-1]; scan-- {
			values[scan], values[scan-1] = values[scan-1], values[scan]
		}
	}
}

// nativeGSArtifactSetAbbrs returns the `<abbr><count>` / `<name><count>` list
// used by ArtisSet.getSetData and the artis.is() predicate.
func nativeGSArtifactSetAbbrs(resources string, profile *nativeGSProfile) []string {
	module := nativeGSModules.load(nativeGSMetaPath(resources, "artifact", "alias.js"), false, nil)
	var abbrs *jsmini.Object
	if module != nil {
		abbrs, _ = module.Exports["setAbbr"].(*jsmini.Object)
	}
	counts := nativeGSSetCounts(profile)
	var result []string
	for _, set := range nativeGSSetOrder(profile) {
		count := counts[set]
		if count < 2 {
			continue
		}
		if count >= 4 {
			count = 4
		} else {
			count = 2
		}
		suffix := strconv.Itoa(count)
		label := set
		if abbrs != nil {
			if value, exists := abbrs.Get(set); exists {
				if text, ok := value.(string); ok && text != "" {
					label = text
				}
			}
		}
		result = append(result, label+suffix, set+suffix)
	}
	return result
}
