package dmg

import (
	"math"
	"regexp"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

type calcContext struct {
	DS      any
	Attr    any
	Level   int
	EnemyLv int
	Game    string
}

type damageArgs struct {
	PctNum   float64
	Talent   string
	Ele      string
	BasicNum float64
	Mode     string
	Dynamic  any
}

var scenePattern = regexp.MustCompile(`(,)?scene(,)?`)

func levelBase(table map[int]float64, level int) float64 {
	if value, ok := table[level]; ok {
		return value
	}
	return math.NaN()
}

func calcRet(ctx calcContext, args damageArgs) *jsmini.Object {
	attr := ctx.Attr
	dynamicDmg := numOrZero(get(args.Dynamic, "dynamicDmg"))
	dynamicPhy := numOrZero(get(args.Dynamic, "dynamicPhy"))
	dynamicCpct := numOrZero(get(args.Dynamic, "dynamicCpct"))
	dynamicCdmg := numOrZero(get(args.Dynamic, "dynamicCdmg"))
	dynamicEnemydmg := numOrZero(get(args.Dynamic, "dynamicEnemydmg"))

	atkNum := num(attrValue(get(attr, "atk")))
	multiNum := numOrZero(get(attr, "multi")) / 100
	fyplus := numOrZero(get(attr, "fyplus"))
	fypct := numOrZero(get(attr, "fypct")) / 100
	fybase := numOrZero(get(attr, "fybase"))
	fyinc := numOrZero(get(attr, "fyinc")) / 100
	elevatedNum := numOrZero(get(attr, "elevated")) / 100

	dmg := get(attr, "dmg")
	phy := get(attr, "phy")
	cdmg := get(attr, "cdmg")
	cpct := get(attr, "cpct")
	enemydmg := get(attr, "enemydmg")
	dmgNum := 1 + numOrZero(get(dmg, "base"))/100 + numOrZero(get(dmg, "plus"))/100 + dynamicDmg/100
	merrymakesNum, punchlineNum, joyNum := 1.0, 0.0, 1.0
	if ctx.Game == "sr" {
		merrymakesNum = 1 + numOrZero(get(attr, "merrymakes"))/100
		punchlineNum = numOrZero(get(attr, "punchline"))
		joy := get(attr, "joy")
		joyNum = 1 + numOrZero(get(joy, "base"))/100 + numOrZero(get(joy, "plus"))/100
	}
	ele := args.Ele
	if ele == "phy" {
		dmgNum = 1 + numOrZero(get(phy, "base"))/100 + numOrZero(get(phy, "plus"))/100 + dynamicPhy/100
	}
	if ele == "coloringDmg" {
		dmgPct := numOrZero(get(get(get(attr, "staticAttr"), "dmg"), "plus")) / 100
		if dmgPct > 0 {
			dmgNum = math.Max(1, dmgNum-dmgPct)
		}
		coloring := get(attr, "coloringDmg")
		dmgNum += numOrZero(get(coloring, "base"))/100 + numOrZero(get(coloring, "plus"))/100
	}
	if ele == "scene" || strings.HasPrefix(ele, "scene,") || strings.HasSuffix(ele, ",scene") {
		dmgPct := numOrZero(get(get(get(attr, "staticAttr"), "dmg"), "plus")) / 100
		if dmgPct > 0 {
			dmgNum = math.Max(1, dmgNum-dmgPct)
		}
		if ele != "scene" {
			ele = scenePattern.ReplaceAllString(ele, "")
		}
	}
	enemydmgNum := 1.0
	if ctx.Game == "sr" {
		enemydmgNum = 1 + numOrZero(get(enemydmg, "base"))/100 + numOrZero(get(enemydmg, "plus"))/100 + dynamicEnemydmg/100
	}
	cpctNum := numOrZero(get(cpct, "base"))/100 + numOrZero(get(cpct, "plus"))/100 + dynamicCpct/100
	cdmgNum := numOrZero(get(cdmg, "base"))/100 + numOrZero(get(cdmg, "plus"))/100 + dynamicCdmg/100
	enemyDef := numOrZero(get(get(attr, "enemy"), "def")) / 100
	enemyIgnore := numOrZero(get(get(attr, "enemy"), "ignore")) / 100
	plusNum := 0.0
	pctNum := args.PctNum / 100
	if args.Talent != "" {
		for _, talent := range strings.Split(args.Talent, ",") {
			item := get(attr, talent)
			if item == nil {
				continue
			}
			pctNum += numOrZero(get(item, "pct")) / 100
			dmgNum += numOrZero(get(item, "dmg")) / 100
			if ctx.Game == "sr" {
				enemydmgNum += numOrZero(get(item, "enemydmg")) / 100
			}
			cpctNum += numOrZero(get(item, "cpct")) / 100
			cdmgNum += numOrZero(get(item, "cdmg")) / 100
			enemyDef += numOrZero(get(item, "def")) / 100
			enemyIgnore += numOrZero(get(item, "ignore")) / 100
			multiNum += numOrZero(get(item, "multi")) / 100
			plusNum += numOrZero(get(item, "plus"))
		}
	}
	if ele == "superBreak" {
		enemyIgnore += numOrZero(get(get(attr, "superBreak"), "ignore")) / 100
	}
	level, enemyLv := float64(ctx.Level), float64(ctx.EnemyLv)
	defNum := (level + 100) / ((level + 100) + (enemyLv+100)*(1-enemyDef)*(1-enemyIgnore))
	if ctx.Game == "sr" {
		enemyDefDown := math.Min(1, enemyDef+enemyIgnore)
		defNum = (200 + level*10) / ((200 + level*10) + (200+enemyLv*10)*(1-enemyDefDown))
	}
	kx := numOrZero(get(attr, "kx"))
	kNum := 0.9
	if ctx.Game == "sr" {
		kNum = 1 + kx/100
	} else {
		if ele == "swirl" {
			kx = numOrZero(get(attr, "fykx"))
		} else if ele == "coloringDmg" {
			kx = numOrZero(get(attr, "kx")) + numOrZero(get(attr, "fykx"))
		}
		kx = 10 - kx
		if kx >= 75 {
			kNum = 1 / (1 + 3*kx/100)
		} else if kx >= 0 {
			kNum = (100 - kx) / 100
		} else {
			kNum = 1 - kx/200
		}
	}
	dmgReduceNum := 1.0
	if ctx.Game == "sr" {
		dmgReduceNum = 0.9
	}
	cpctNum = math.Max(0, math.Min(1, cpctNum))
	if cpctNum == 0 {
		cdmgNum = 0
	}
	isEle := ele != "" && ele != "phy" && ele != "scene" && ele != "coloringDmg"
	eleNum, eleBase := 1.0, 1.0
	if ctx.Game == "gs" && isEle {
		eleNum = reactionBasePct(ele, stringValue(get(attr, "element")))
		eleBase = 1 + numOrZero(get(attr, ele))/100 + masteryMultiple(ele, num(attrValue(get(attr, "mastery"))))
	}
	stanceNum := 1.0
	if ctx.Game == "sr" && isBreakReaction(ele) {
		eleNum = reactionBasePct(ele, stringValue(get(attr, "element")))
		stanceNum = 1 + num(attrValue(get(attr, "stance")))/100
	}
	dmgBase := atkNum*pctNum*(1+multiNum) + plusNum
	if args.Mode == "basic" {
		dmgBase = args.BasicNum*(1+multiNum) + plusNum
	}
	ret := jsmini.NewObject()
	setBoth := func(dmgValue, avgValue float64) {
		ret.Set("dmg", dmgValue)
		ret.Set("avg", avgValue)
	}
	switch ele {
	case "vaporize", "melt":
		setBoth(
			dmgBase*dmgNum*(1+cdmgNum)*defNum*kNum*eleBase*eleNum,
			dmgBase*dmgNum*(1+cpctNum*cdmgNum)*defNum*kNum*eleBase*eleNum,
		)
	case "burning", "superConduct", "swirl", "electroCharged", "shatter", "overloaded", "bloom", "burgeon", "hyperBloom":
		base := levelBase(eleBaseDmg, ctx.Level)
		ret.Set("avg", ((base*(1+fypct)+fybase)*eleBase*eleNum+base*fyinc+fyplus)*kNum)
	case "lunarBloom", "lunarCharged", "lunarCrystallize", "stellarConduct":
		lunarBase := dmgBase
		if lunarBase == 0 {
			lunarBase = levelBase(eleBaseDmg, ctx.Level)
		}
		if ele == "lunarCharged" {
			if dmgBase != 0 {
				eleNum = 3
			}
		} else if ele == "lunarCrystallize" {
			if dmgBase != 0 {
				eleNum = 1.6
			}
		} else if ele == "stellarConduct" {
			if dmgBase != 0 {
				eleNum = 2
			}
		} else {
			eleNum = 1
		}
		base := ((lunarBase*(1+fypct)+fybase)*eleBase*eleNum + lunarBase*fyinc + fyplus) * (1 + elevatedNum) * kNum
		setBoth(base*(1+cdmgNum), base*(1+cpctNum*cdmgNum))
	case "crystallize":
		eleBase *= levelBase(cryBaseDmg, ctx.Level)
		shield := get(attr, "shield")
		ret.Set("avg", eleBase*(num(attrValue(shield))/100)*(numOrZero(get(shield, "inc"))/100))
	case "aggravate", "spread":
		eleBase *= levelBase(eleBaseDmg, ctx.Level)
		dmgBase += eleBase * eleNum
		setBoth(
			dmgBase*dmgNum*(1+cdmgNum)*defNum*kNum,
			dmgBase*dmgNum*(1+cpctNum*cdmgNum)*defNum*kNum,
		)
	case "skillDot":
		ret.Set("avg", dmgBase*dmgNum*enemydmgNum*defNum*kNum*dmgReduceNum)
	case "shock", "burn", "windShear", "bleed", "entanglement", "lightningBreak", "fireBreak", "windBreak", "physicalBreak", "quantumBreak", "imaginaryBreak", "iceBreak", "superBreak":
		ret.Set("avg", levelBase(breakBaseDmg, ctx.Level)*eleNum*stanceNum*enemydmgNum*defNum*kNum*dmgReduceNum)
	case "elation":
		elationBase := levelBase(elationBaseDmg, ctx.Level)
		pctNum += multiNum
		punchlineCalc := 1 + punchlineNum*5/(punchlineNum+240)
		base := elationBase * pctNum * merrymakesNum * joyNum * punchlineCalc
		setBoth(
			base*(1+cdmgNum)*defNum*kNum*dmgReduceNum*enemydmgNum,
			base*(1+cpctNum*cdmgNum)*defNum*kNum*dmgReduceNum*enemydmgNum,
		)
	default:
		setBoth(
			dmgBase*dmgNum*enemydmgNum*(1+cdmgNum)*defNum*kNum*dmgReduceNum,
			dmgBase*dmgNum*enemydmgNum*(1+cpctNum*cdmgNum)*defNum*kNum*dmgReduceNum,
		)
	}
	return ret
}

func isBreakReaction(ele string) bool {
	switch ele {
	case "shock", "burn", "windShear", "bleed", "entanglement", "lightningBreak", "fireBreak", "windBreak", "physicalBreak", "quantumBreak", "imaginaryBreak", "iceBreak", "superBreak":
		return true
	}
	return false
}

func dmgFunction(ctx calcContext) *jsmini.Function {
	var dmgFn *jsmini.Function
	dmgFn = native("dmg", func(args []any) (any, error) {
		pctNum := num(arg(args, 0, 0.0))
		talent := flagString(arg(args, 1, false))
		ele := flagString(arg(args, 2, false))
		basicNum := num(arg(args, 3, 0.0))
		mode := stringValue(arg(args, 4, "talent"))
		dynamic := arg(args, 5, false)
		if mapped := reactionTitles[ele]; mapped != "" {
			ele = mapped
		}
		if ctx.Game == "sr" {
			pctNum *= 100
		}
		return calcRet(ctx, damageArgs{PctNum: pctNum, Talent: talent, Ele: ele, BasicNum: basicNum, Mode: mode, Dynamic: dynamic}), nil
	})
	callDmg := func(pctNum float64, talent, ele string, basicNum float64, mode string, dynamic any) (any, error) {
		return jsmini.Call(dmgFn, pctNum, talent, ele, basicNum, mode, dynamic)
	}
	dmgFn.SetProp("basic", native("basic", func(args []any) (any, error) {
		return callDmg(0, flagString(arg(args, 1, false)), flagString(arg(args, 2, false)), num(arg(args, 0, 0.0)), "basic", arg(args, 3, false))
	}))
	dmgFn.SetProp("reaction", native("reaction", func(args []any) (any, error) {
		ele := flagString(arg(args, 0, false))
		talent := stringValue(arg(args, 1, "fy"))
		switch ele {
		case "shock", "burn", "windShear", "bleed":
			talent = "dot"
		case "superBreak", "lightningBreak", "fireBreak", "windBreak", "physicalBreak", "quantumBreak", "imaginaryBreak", "iceBreak":
			talent = "break"
		}
		return callDmg(0, talent, ele, 0, "basic", false)
	}))
	dmgFn.SetProp("dynamic", native("dynamic", func(args []any) (any, error) {
		return callDmg(num(arg(args, 0, 0.0)), flagString(arg(args, 1, false)), flagString(arg(args, 3, false)), 0, "talent", arg(args, 2, false))
	}))
	dmgFn.SetProp("heal", native("heal", func(args []any) (any, error) {
		n := num(arg(args, 0, 0.0))
		heal := get(ctx.Attr, "heal")
		ret := jsmini.NewObject()
		ret.Set("avg", n*(1+num(attrValue(heal))/100+numOrZero(get(heal, "inc"))/100))
		return ret, nil
	}))
	dmgFn.SetProp("shield", native("shield", func(args []any) (any, error) {
		n := num(arg(args, 0, 0.0))
		shield := get(ctx.Attr, "shield")
		ret := jsmini.NewObject()
		ret.Set("avg", n*(num(attrValue(shield))/100)*(numOrZero(get(shield, "inc"))/100))
		return ret, nil
	}))
	dmgFn.SetProp("swirl", native("swirl", func(args []any) (any, error) {
		return callDmg(0, "fy", "swirl", 0, "talent", false)
	}))
	return dmgFn
}
