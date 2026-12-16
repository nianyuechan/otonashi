// Package dmg ports miao-plugin's ProfileDmg, DmgAttr, DmgBuffs and DmgCalc
// pipeline to Go. Character, weapon and artifact calc.js files remain metadata
// and are evaluated with the repository's dependency-free jsmini interpreter.
package dmg

import (
	"fmt"
	"math"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

// Input describes one Avatar.calcDmg invocation. DS is the object constructed
// by the original Avatar.calcDmg method (attr/talent/artis/trees/weapon/etc.).
// ResourceRoot points at a TRSS-Yunzai checkout containing plugins/miao-plugin.
// ArtisOrder optionally preserves the insertion order of DS.artis; when empty,
// set names are processed in lexical order.
type Input struct {
	Game          string
	CharacterName string
	EnemyLv       int
	Mode          string
	DmgIdx        int
	IdxIsInput    bool
	UID           string
	DS            map[string]any
	ResourceRoot  string
	ArtisOrder    []string
	LiangshiCalc  bool
}

// Calculate returns the same dmgCalc object as ProfileDetail.getProfileDmgCalc,
// including formatted damage strings and the dmg-mode attribute delta matrix.
// If the character has no calc.js rule, Calculate returns (nil, nil).
func Calculate(in Input) (map[string]any, error) {
	if in.DS == nil {
		return nil, nil
	}
	if in.Game == "" {
		in.Game = "gs"
	}
	if in.Mode == "" {
		in.Mode = "profile"
	}
	if in.EnemyLv == 0 {
		if in.Game == "sr" {
			in.EnemyLv = 80
		} else {
			in.EnemyLv = 103
		}
	}
	module, charData, createdBy, err := loadCharacter(in)
	if err != nil {
		return nil, err
	}
	if module == nil {
		return nil, nil
	}
	talent, err := makeTalent(in.DS, charData, in.Game)
	if err != nil {
		return nil, err
	}
	meta := jsmini.NewObject()
	meta.Set("characterName", in.CharacterName)
	meta.Set("uid", in.UID)
	meta.Set("level", numOrZero(in.DS["level"]))
	meta.Set("cons", numOrZero(in.DS["cons"]))
	meta.Set("talent", talent)
	meta.Set("trees", makeTrees(in.DS))
	meta.Set("weapon", fromJSON(in.DS["weapon"]))

	defDmgIdxValue := module.Exports["defDmgIdx"]
	defDmgKey := module.Exports["defDmgKey"]
	defParams := module.Exports["defParams"]
	if isFunction(defDmgKey) {
		defDmgKey, err = call(defDmgKey, meta)
		if err != nil {
			return nil, err
		}
	}
	if isFunction(defDmgIdxValue) {
		defDmgIdxValue, err = call(defDmgIdxValue, meta)
		if err != nil {
			return nil, err
		}
	}
	if isFunction(defParams) {
		defParams, err = call(defParams, meta)
		if err != nil {
			return nil, err
		}
	}
	if defParams == nil {
		defParams = jsmini.NewObject()
	}
	defDmgIdx := dmgDefaultIdx(defDmgIdxValue)
	defDmgKeyText := stringValue(defDmgKey)
	mainAttr := stringValue(module.Exports["mainAttr"])
	if mainAttr == "" {
		mainAttr = "atk,cpct,cdmg"
	}
	enemyName := "弱点敌人"
	if in.Game == "gs" || jsmini.Truthy(module.Exports["enemyName"]) {
		enemyName = "小宝"
	}
	original := originalAttr(in.DS, charData, in.Game)
	buffs, err := collectBuffs(module, in, charData)
	if err != nil {
		return nil, fmt.Errorf("load buffs: %w", err)
	}
	artis := fromJSON(in.DS["artis"])
	_, initialMsg, err := calcAttr(original, buffs, artis, meta, defParams, "", "", "", in.Game)
	if err != nil {
		return nil, fmt.Errorf("calculate base attributes: %w", err)
	}
	profile := jsmini.NewObject()
	for key, value := range in.DS {
		profile.Set(key, fromJSON(value))
	}
	profile.Set("uid", in.UID)

	dmgIdx := in.DmgIdx
	if in.IdxIsInput {
		dmgIdx--
		if dmgIdx < 0 {
			dmgIdx = 0
		}
	}
	rawDetails := array(module.Exports["details"])
	ret := make([]any, 0, len(rawDetails))
	detailMap := make([]any, 0, len(rawDetails))
	msgList := make([]any, 0, len(rawDetails))
	level := int(numOrZero(in.DS["level"]))
	for detailSysIdx, rawDetail := range rawDetails {
		detail := rawDetail
		if isFunction(detail) {
			detail, err = detailFactory(detail, nil, buffs, artis, meta, original, profile)
			if err != nil {
				return nil, fmt.Errorf("details[%d] factory: %w", detailSysIdx, err)
			}
		}
		if detail == nil || jsmini.Truthy(get(detail, "isStatic")) {
			continue
		}
		if cons := numOrZero(get(detail, "cons")); cons != 0 && numOrZero(get(meta, "cons")) < cons {
			continue
		}
		detailParams := get(detail, "params")
		if isFunction(detailParams) {
			detailParams, err = call(detailParams, meta)
			if err != nil {
				return nil, fmt.Errorf("details[%d] params: %w", detailSysIdx, err)
			}
		}
		params := merge(jsmini.NewObject(), defParams, detailParams)
		attr, msg, err := calcAttr(original, buffs, artis, meta, params, "", "", flagString(get(detail, "talent")), in.Game)
		if err != nil {
			return nil, fmt.Errorf("details[%d] attributes: %w", detailSysIdx, err)
		}
		ds := jsmini.NewObject()
		ds.Set("talent", talent)
		merge(ds, getDS(attr, meta, params))
		ds.Set("artis", artis)
		if check := get(detail, "check"); isFunction(check) {
			ok, callErr := call(check, ds)
			if callErr != nil {
				return nil, fmt.Errorf("details[%d] check: %w", detailSysIdx, callErr)
			}
			if !jsmini.Truthy(ok) {
				continue
			}
		}
		if dmg := get(detail, "dmg"); jsmini.Truthy(dmg) {
			dmgFn := dmgFunction(calcContext{DS: ds, Attr: attr, Level: level, EnemyLv: in.EnemyLv, Game: in.Game})
			basicRet, callErr := call(dmg, ds, dmgFn)
			if callErr != nil {
				return nil, fmt.Errorf("details[%d] dmg: %w", detailSysIdx, callErr)
			}
			set(detail, "userIdx", float64(len(detailMap)))
			detailMap = append(detailMap, detail)
			title := get(detail, "title")
			if isFunction(title) {
				title, callErr = call(title, ds)
				if callErr != nil {
					return nil, fmt.Errorf("details[%d] title: %w", detailSysIdx, callErr)
				}
			}
			row := jsmini.NewObject()
			row.Set("title", title)
			merge(row, basicRet)
			ret = append(ret, row)
		}
		msgList = append(msgList, msg)
	}

	dmgRet := []any{}
	dmgCfg := map[string]any{}
	selectedMsgIdx := -1
	if in.Mode == "dmg" {
		selectedIdx := -1
		var detail any
		if in.IdxIsInput {
			if dmgIdx >= len(detailMap) {
				return nil, fmt.Errorf("序号输入错误：%s最多只支持%d种伤害计算哦", in.CharacterName, len(detailMap))
			}
			selectedIdx = dmgIdx
			detail = detailMap[selectedIdx]
		} else if defDmgIdx >= 0 && defDmgIdx < len(detailMap) {
			selectedIdx = defDmgIdx
			detail = detailMap[selectedIdx]
		} else if defDmgKeyText != "" {
			for index, item := range detailMap {
				if stringValue(get(item, "dmgKey")) == defDmgKeyText {
					selectedIdx = index
					detail = item
					break
				}
			}
		}
		if detail == nil && len(detailMap) > 0 {
			selectedIdx = 0
			detail = detailMap[0]
		}
		if detail == nil {
			return nil, fmt.Errorf("no damage detail available for %s", in.CharacterName)
		}
		selectedMsgIdx = selectedIdx
		if isFunction(detail) {
			detail, err = detailFactory(detail, nil, buffs, artis, meta, original, profile)
			if err != nil {
				return nil, fmt.Errorf("selected detail factory: %w", err)
			}
		}
		userIdxValue := get(detail, "userIdx")
		var basic any
		if has(detail, "userIdx") {
			basicIndex := int(numOrZero(userIdxValue))
			if basicIndex >= 0 && basicIndex < len(ret) {
				basic = clone(ret[basicIndex])
			}
		}
		if basic == nil && selectedIdx >= 0 && selectedIdx < len(ret) {
			basic = clone(ret[selectedIdx])
		}
		if basic == nil {
			basic = jsmini.NewObject()
		}
		title := get(basic, "title")
		if !jsmini.Truthy(title) {
			title = get(detail, "title")
		}
		configuredIdx := dmgConfiguredIdx(detail, defDmgKeyText, selectedIdx)
		attrRows := []any{}
		configs := attrConfigs(in.Game)
		mainAttrs := strings.Split(mainAttr, ",")
		for _, key := range mainAttrs {
			if cfg, ok := configs[key]; ok {
				attrRows = append(attrRows, cfg.object())
			} else {
				attrRows = append(attrRows, nil)
			}
		}
		dmgCfg = map[string]any{
			"title": plain(title), "userIdx": numOrZero(configuredIdx),
			"basicRet": plain(basic), "attr": attrRows,
		}
		params := merge(jsmini.NewObject(), defParams, get(detail, "params"))
		basicAvg := resultNum(basic, "avg")
		for _, reduceAttr := range mainAttrs {
			row := []any{}
			for _, incAttr := range mainAttrs {
				if incAttr == reduceAttr {
					row = append(row, map[string]any{"type": "na"})
					continue
				}
				attr, _, callErr := calcAttr(original, buffs, artis, meta, params, incAttr, reduceAttr, flagString(get(detail, "talent")), in.Game)
				if callErr != nil {
					return nil, callErr
				}
				ds := jsmini.NewObject()
				ds.Set("talent", talent)
				merge(ds, getDS(attr, meta, params))
				ds.Set("artis", artis)
				var rowCell map[string]any
				if dmg := get(detail, "dmg"); jsmini.Truthy(dmg) {
					dmgFn := dmgFunction(calcContext{DS: ds, Attr: attr, Level: level, EnemyLv: in.EnemyLv, Game: in.Game})
					result, callErr := call(dmg, ds, dmgFn)
					if callErr != nil {
						return nil, callErr
					}
					avg := resultNum(result, "avg")
					typeName := "lt"
					if avg == basicAvg {
						typeName = "avg"
					} else if avg > basicAvg {
						typeName = "gt"
					}
					cell := jsmini.NewObject()
					cell.Set("type", typeName)
					merge(cell, result)
					rowCell = plainObject(cell)
				}
				if rowCell == nil {
					rowCell = map[string]any{}
				}
				row = append(row, rowCell)
			}
			dmgRet = append(dmgRet, row)
		}
	}

	msgIndex := dmgIdx
	if !in.IdxIsInput && selectedMsgIdx >= 0 {
		msgIndex = selectedMsgIdx
	} else if !in.IdxIsInput && defDmgIdx > -1 {
		msgIndex = defDmgIdx
	}
	var selectedMsg = initialMsg
	if msgIndex >= 0 && msgIndex < len(msgList) && msgList[msgIndex] != nil {
		selectedMsg, _ = msgList[msgIndex].([]any)
	}
	formattedRet := make([]any, len(ret))
	for i, row := range ret {
		formatted := plainObject(row)
		if stringValue(formatted["type"]) != "text" {
			formatResultField(formatted, "dmg")
			formatResultField(formatted, "avg")
		}
		formattedRet[i] = formatted
	}
	if in.Mode == "dmg" {
		basic := plainObject(dmgCfg["basicRet"])
		basicAvgValue := get(basic, "avg")
		for _, rowValue := range dmgRet {
			row := rowValue.([]any)
			for _, cellValue := range row {
				cell := cellValue.(map[string]any)
				avgValue := get(cell, "avg")
				prefix := ""
				if greaterJS(avgValue, basicAvgValue) {
					prefix = "+"
				}
				cell["val"] = prefix + comma(resultNum(cell, "avg")-resultNum(basic, "avg"), 0)
				formatResultField(cell, "dmg")
				formatResultField(cell, "avg")
			}
		}
		formatResultField(basic, "dmg")
		formatResultField(basic, "avg")
		dmgCfg["basicRet"] = basic
	}
	dmgMsg := make([]any, 0, len(selectedMsg))
	for _, value := range selectedMsg {
		text := strings.Replace(stringValue(value), ":", "：", 1)
		parts := strings.Split(text, "：")
		row := make([]any, len(parts))
		for i, part := range parts {
			row[i] = part
		}
		dmgMsg = append(dmgMsg, row)
	}
	return map[string]any{
		"ret": formattedRet, "msg": selectedMsg, "msgList": msgList,
		"dmgRet": dmgRet, "enemyName": enemyName, "dmgCfg": dmgCfg,
		"enemyLv": float64(in.EnemyLv), "createdBy": createdBy,
		"dmgMsg": dmgMsg, "dmgData": formattedRet,
	}, nil
}

func dmgDefaultIdx(v any) int {
	if index, ok := numericInt(v); ok {
		return index
	}
	return -1
}

func dmgConfiguredIdx(detail any, defDmgKeyText string, selectedIdx int) float64 {
	if index, ok := numericInt(get(detail, "userIdx")); ok {
		return float64(index)
	}
	if defDmgKeyText != "" && selectedIdx >= 0 {
		return float64(selectedIdx)
	}
	return -1
}

func formatResultField(row map[string]any, key string) {
	value, ok := row[key]
	if !ok {
		value = math.NaN()
	}
	row[key] = comma(value, 0)
}
