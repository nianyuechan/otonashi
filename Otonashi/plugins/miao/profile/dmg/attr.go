package dmg

import (
	"math"
	"regexp"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

var gsWeaponTypeNames = map[string]string{
	"sword": "单手剑", "catalyst": "法器", "bow": "弓", "claymore": "双手剑", "polearm": "长柄武器",
}

func newAttrItem(base, plus, pct, inc float64) *jsmini.Object {
	item := jsmini.NewObject()
	item.Set("base", base)
	item.Set("plus", plus)
	item.Set("pct", pct)
	item.Set("inc", inc)
	return item
}

func originalAttr(ds map[string]any, charData map[string]any, game string) *jsmini.Object {
	raw := object(ds["attr"])
	ret := jsmini.NewObject()
	for _, key := range strings.Split("atk,def,hp,speed", ",") {
		base := numOrZero(get(raw, key+"Base"))
		ret.Set(key, newAttrItem(base, numOrZero(get(raw, key))-base, 0, 0))
	}
	scalars := "mastery,recharge,cpct,cdmg,heal,dmg,phy,coloringDmg"
	skills := "a,a2,a3,e,q,nightsoul"
	if game == "sr" {
		scalars = "recharge,cpct,cdmg,heal,dmg,enemydmg,effPct,effDef,stance,joy"
		skills = "a,a2,a3,e,e2,xe,q,q2,q3,t,t2,me,me2,mt,mt2,dot,break,elation"
	}
	for _, key := range strings.Split(scalars, ",") {
		ret.Set(key, newAttrItem(numOrZero(get(raw, key)), 0, 0, 0))
	}
	for _, key := range strings.Split(skills, ",") {
		item := jsmini.NewObject()
		for _, field := range strings.Split("pct,multi,plus,dmg,enemydmg,cpct,cdmg,elevated,merrymakes,def,ignore", ",") {
			item.Set(field, 0.0)
		}
		ret.Set(key, item)
	}
	enemy := jsmini.NewObject()
	enemy.Set("def", 0.0)
	enemy.Set("ignore", 0.0)
	enemy.Set("phy", 0.0)
	ret.Set("enemy", enemy)
	ret.Set("shield", newAttrItem(100, 0, 0, 100))

	weapon := fromJSON(ds["weapon"])
	ret.Set("weapon", weapon)
	weaponType := stringValue(charData["weapon"])
	if game == "gs" {
		weaponType = gsWeaponTypeNames[strings.ToLower(weaponType)]
	}
	ret.Set("weaponTypeName", weaponType)
	ret.Set("element", elemName(stringValue(ds["elem"])))
	affix := numOrZero(get(weapon, "affix"))
	if affix == 0 {
		affix = 1
	}
	ret.Set("refine", affix-1)
	ret.Set("multi", 0.0)
	ret.Set("kx", 0.0)
	ret.Set("staticAttr", fromJSON(get(raw, "staticAttr")))
	if game == "gs" {
		for _, key := range strings.Split("elevated,vaporize,melt,burning,crystallize,superConduct,swirl,electroCharged,shatter,overloaded,bloom,burgeon,hyperBloom,aggravate,spread,lunarCharged,lunarBloom,lunarCrystallize,stellarConduct,fykx,fyinc,fyplus,fypct,fybase", ",") {
			ret.Set(key, 0.0)
		}
	} else {
		ret.Set("sp", numOrZero(charData["sp"]))
		superBreak := jsmini.NewObject()
		superBreak.Set("ignore", 0.0)
		ret.Set("superBreak", superBreak)
		ret.Set("merrymakes", 0.0)
		ret.Set("punchline", 0.0)
	}
	return ret
}

func calcNative() *jsmini.Function {
	return native("calc", func(args []any) (any, error) {
		return attrValue(arg(args, 0, nil)), nil
	})
}

func getDS(attr, meta, params any) *jsmini.Object {
	ret := jsmini.NewObject()
	merge(ret, meta)
	ret.Set("attr", attr)
	ret.Set("params", params)
	ret.Set("refine", get(attr, "refine"))
	ret.Set("weaponTypeName", get(attr, "weaponTypeName"))
	element := elemName(stringValue(get(attr, "element")))
	if element == "" {
		element = stringValue(get(attr, "element"))
	}
	ret.Set("element", element)
	ret.Set("calc", calcNative())
	return ret
}

type attrCfg struct {
	Title    string
	Format   string
	Calc     string
	Value    float64
	ValueMin *float64
	Type     string
	Base     string
	Text     string
}

func floatPtr(v float64) *float64 { return &v }

func attrConfigs(game string) map[string]attrCfg {
	if game == "sr" {
		return map[string]attrCfg{
			"atk":      {Title: "大攻击", Format: "pct", Calc: "pct", Value: 4.32, Type: "normal", Text: pct(4.32, 2)},
			"atkPlus":  {Title: "小攻击", Format: "comma", Value: 127.0 / 6.0, Type: "plus", Base: "atk", Text: comma(127.0/6.0, 2)},
			"def":      {Title: "大防御", Format: "pct", Calc: "pct", Value: 5.4, Type: "normal", Text: pct(5.4, 2)},
			"defPlus":  {Title: "小防御", Format: "comma", Value: 127.0 / 6.0, Type: "plus", Base: "def", Text: comma(127.0/6.0, 2)},
			"hp":       {Title: "大生命", Format: "pct", Calc: "pct", Value: 4.32, Type: "normal", Text: pct(4.32, 2)},
			"hpPlus":   {Title: "小生命", Format: "comma", Value: 254.0 / 6.0, Type: "plus", Base: "hp", Text: comma(254.0/6.0, 2)},
			"speed":    {Title: "速度", Format: "comma", Calc: "plus", Value: 2.6, Type: "normal", Text: comma(2.6, 2)},
			"cpct":     {Title: "暴击率", Format: "pct", Calc: "plus", Value: 3.24, Type: "normal", Text: pct(3.24, 2)},
			"cdmg":     {Title: "暴击伤害", Format: "pct", Calc: "plus", Value: 6.48, Type: "normal", Text: pct(6.48, 2)},
			"recharge": {Title: "充能效率", Format: "pct", Calc: "plus", Value: 3.11, Type: "normal", Text: pct(3.11, 2)},
			"dmg":      {Title: "伤害加成", Format: "pct", Value: 6.22, Type: "normal", Text: pct(6.22, 2)},
			"heal":     {Title: "治疗加成", Format: "pct", Calc: "pct", Value: 5.53, Type: "normal", Text: pct(5.53, 2)},
			"stance":   {Title: "击破特攻", Format: "pct", Value: 6.48, Calc: "pct", Type: "normal", Text: pct(6.48, 2)},
			"effPct":   {Title: "效果命中", Format: "pct", Value: 4.32, Calc: "pct", Type: "normal", Text: pct(4.32, 2)},
			"effDef":   {Title: "效果抵抗", Format: "pct", Value: 4.32, Calc: "pct", Type: "normal", Text: pct(4.32, 2)},
		}
	}
	basic := 3.885
	pcts := map[string]float64{
		"atk": 1.5, "atkPlus": 5, "def": 1.875, "defPlus": 6,
		"hp": 1.5, "hpPlus": 1.875 * 41, "cpct": 1, "cdmg": 2,
		"mastery": 6, "recharge": 1 / 0.6, "dmg": 1.5, "phy": 1.875, "heal": 1.5 / 1.3,
	}
	titles := map[string][3]string{
		"atk": {"大攻击", "pct", "pct"}, "atkPlus": {"小攻击", "comma", ""},
		"def": {"大防御", "pct", "pct"}, "defPlus": {"小防御", "comma", ""},
		"hp": {"大生命", "pct", "pct"}, "hpPlus": {"小生命", "comma", ""},
		"cpct": {"暴击率", "pct", "plus"}, "cdmg": {"暴击伤害", "pct", "plus"},
		"mastery": {"元素精通", "comma", "plus"}, "recharge": {"充能效率", "pct", "plus"},
		"dmg": {"元素伤害", "pct", "plus"}, "phy": {"物伤加成", "pct", "plus"}, "heal": {"治疗加成", "pct", "plus"},
	}
	bases := map[string]string{"atkPlus": "atk", "defPlus": "def", "hpPlus": "hp"}
	ret := make(map[string]attrCfg, len(titles))
	for key, cfg := range titles {
		value := basic * pcts[key]
		min := value * 0.7
		base := bases[key]
		typeName := "normal"
		if base != "" {
			typeName = "plus"
		}
		text := ""
		if cfg[1] == "pct" {
			text = pct(value, 2)
		} else {
			text = comma(value, 2)
		}
		var valueMin *float64
		if strings.Contains(",atk,atkPlus,def,defPlus,hp,hpPlus,mastery,recharge,cpct,cdmg,", ","+key+",") {
			valueMin = floatPtr(min)
		}
		ret[key] = attrCfg{Title: cfg[0], Format: cfg[1], Calc: cfg[2], Value: value, ValueMin: valueMin, Type: typeName, Base: base, Text: text}
	}
	return ret
}

func (cfg attrCfg) object() map[string]any {
	ret := map[string]any{"title": cfg.Title, "format": cfg.Format}
	if cfg.Calc != "" {
		ret["calc"] = cfg.Calc
	}
	ret["value"] = cfg.Value
	if cfg.ValueMin != nil {
		ret["valueMin"] = *cfg.ValueMin
	}
	if cfg.Base != "" {
		ret["base"] = cfg.Base
	}
	ret["type"] = cfg.Type
	ret["text"] = cfg.Text
	return ret
}

var (
	talentBuffPattern = regexp.MustCompile(`^(a|a2|a3|e|e2|q|q2|q3|t|t2|me|xe|xe2|mt|dot|break|nightsoul)(Def|Ignore|Dmg|Enemydmg|Plus|Pct|Cpct|Cdmg|Multi|Elevated|Merrymakes)$`)
	attrBuffPattern   = regexp.MustCompile(`^(mastery|cpct|cdmg|heal|recharge|dmg|enemydmg|phy|coloringDmg|shield|speed|stance|joy)(Plus|Pct|Inc)?$`)
	baseBuffPattern   = regexp.MustCompile(`^(hp|def|atk)(Base|Plus|Pct|Inc)?$`)
	superBreakPattern = regexp.MustCompile(`^(superBreak)(Ignore)$`)
)

var scalarBuffKeys = map[string]bool{}

func init() {
	for _, key := range strings.Split("vaporize,melt,crystallize,burning,superConduct,swirl,electroCharged,shatter,overloaded,bloom,burgeon,hyperBloom,aggravate,spread,elevated,lunarCharged,lunarBloom,lunarCrystallize,stellarConduct,kx,fykx,multi,fyplus,fypct,fybase,fyinc,merrymakes,punchline", ",") {
		scalarBuffKeys[key] = true
	}
}

func addField(base any, key string, value float64) {
	set(base, key, numOrZero(get(base, key))+value)
}

func calcAttr(original any, buffs []any, artis, meta, params any, incAttr, reduceAttr, talent, game string) (*jsmini.Object, []any, error) {
	attr, _ := clone(original).(*jsmini.Object)
	attr.Set("characterName", get(meta, "characterName"))
	if params == nil {
		params = jsmini.NewObject()
	}
	configs := attrConfigs(game)
	if cfg, ok := configs[incAttr]; ok && incAttr != "" && cfg.Calc != "" {
		addField(get(attr, incAttr), cfg.Calc, cfg.Value)
	}
	if cfg, ok := configs[reduceAttr]; ok && reduceAttr != "" && cfg.Calc != "" {
		addField(get(attr, reduceAttr), cfg.Calc, -cfg.Value)
	}
	for _, buff := range buffs {
		if !jsmini.Truthy(get(meta, "mastery")) {
			set(meta, "mastery", get(buff, "mastery"))
		}
	}
	msg := make([]any, 0, len(buffs))
	for _, buffValue := range buffs {
		buff := buffValue
		ds := getDS(attr, meta, params)
		ds.Set("currentTalent", talent)
		ds.Set("artis", artis)
		if jsmini.Truthy(get(buff, "isStatic")) {
			continue
		}
		if check := get(buff, "check"); isFunction(check) {
			ok, err := call(check, ds)
			if err != nil {
				return nil, nil, err
			}
			if !jsmini.Truthy(ok) {
				continue
			}
		}
		if cons := numOrZero(get(buff, "cons")); cons != 0 && numOrZero(get(ds, "cons")) < cons {
			continue
		}
		if has(buff, "maxCons") && numOrZero(get(ds, "cons")) > numOrZero(get(buff, "maxCons")) {
			continue
		}
		if tree := stringValue(get(buff, "tree")); tree != "" && !jsmini.Truthy(get(get(ds, "trees"), "10"+tree)) {
			continue
		}
		titleValue := get(buff, "title")
		if isFunction(titleValue) {
			var err error
			titleValue, err = call(titleValue, ds)
			if err != nil {
				return nil, nil, err
			}
		}
		title := stringValue(titleValue)
		if masteryKey := stringValue(get(buff, "mastery")); masteryKey != "" {
			mastery := math.Max(0, numOrZero(get(get(attr, "mastery"), "base"))+numOrZero(get(get(attr, "mastery"), "plus")))
			data := get(buff, "data")
			if !isObject(data) {
				data = jsmini.NewObject()
				set(buff, "data", data)
			}
			switch masteryKey {
			case "vaporize", "melt", "swirl":
				set(data, "_"+masteryKey, masteryMultiple(masteryKey, mastery)*100)
			case "aggravate", "spread":
				eleNum := reactionBasePct(masteryKey, stringValue(get(attr, "element")))
				eleBase := 1 + numOrZero(get(attr, masteryKey))/100 + masteryMultiple(masteryKey, mastery)
				eleBase *= eleBaseDmg[int(numOrZero(get(ds, "level")))]
				set(data, "_"+masteryKey, masteryMultiple(masteryKey, mastery)*100)
				set(data, "_"+masteryKey+"num", eleNum*eleBase)
			}
		}
		data := get(buff, "data")
		for _, key := range keys(data) {
			value := get(data, key)
			if isFunction(value) {
				var err error
				value, err = call(value, ds)
				if err != nil {
					return nil, nil, err
				}
			}
			if !jsmini.Truthy(value) {
				zero, ok := value.(float64)
				if !ok || zero != 0 {
					continue
				}
			}
			title = strings.Replace(title, "["+key+"]", comma(value, 1), 1)
			n := numOrZero(value)
			if match := talentBuffPattern.FindStringSubmatch(key); match != nil {
				addField(get(attr, match[1]), strings.ToLower(match[2]), n)
				continue
			}
			if match := attrBuffPattern.FindStringSubmatch(key); match != nil {
				field := "plus"
				if match[2] != "" {
					field = strings.ToLower(match[2])
				}
				addField(get(attr, match[1]), field, n)
				continue
			}
			if match := baseBuffPattern.FindStringSubmatch(key); match != nil {
				field := "plus"
				if match[2] != "" {
					field = strings.ToLower(match[2])
				}
				item := get(attr, match[1])
				addField(item, field, n)
				if match[2] == "Base" {
					staticPct := numOrZero(get(get(get(attr, "staticAttr"), match[1]), "pct"))
					addField(item, "plus", n*staticPct/100)
				}
				continue
			}
			switch key {
			case "enemyDef":
				addField(get(attr, "enemy"), "def", n)
				continue
			case "ignore", "enemyIgnore":
				addField(get(attr, "enemy"), "ignore", n)
				continue
			}
			if scalarBuffKeys[key] {
				addField(attr, key, n)
				continue
			}
			if match := superBreakPattern.FindStringSubmatch(key); match != nil {
				addField(get(attr, match[1]), strings.ToLower(match[2]), n)
			}
		}
		msg = append(msg, title)
	}
	return attr, msg, nil
}
