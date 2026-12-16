package dmg

import (
	"container/list"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

func resourcePath(root string, parts ...string) string {
	all := []string{root, "plugins", "miao-plugin", "resources"}
	all = append(all, parts...)
	return filepath.Join(all...)
}

const (
	dmgResourceCacheMaxItems = 512
	dmgResourceCacheMaxBytes = 24 << 20
	dmgResourceMaxFileBytes  = 16 << 20
	dmgScriptCacheMaxItems   = 512
)

type dmgResourceEntry struct {
	key     string
	data    []byte
	element *list.Element
}

type dmgResourceFileCache struct {
	mu      sync.Mutex
	entries map[string]*dmgResourceEntry
	lru     *list.List
	bytes   int
}

var dmgResources = &dmgResourceFileCache{entries: map[string]*dmgResourceEntry{}, lru: list.New()}

func readResourceFile(path string) ([]byte, error) {
	dmgResources.mu.Lock()
	if entry, ok := dmgResources.entries[path]; ok {
		dmgResources.lru.MoveToFront(entry.element)
		data := entry.data
		dmgResources.mu.Unlock()
		return data, nil
	}
	dmgResources.mu.Unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > dmgResourceMaxFileBytes {
		return data, nil
	}
	dmgResources.mu.Lock()
	defer dmgResources.mu.Unlock()
	if entry, ok := dmgResources.entries[path]; ok {
		dmgResources.lru.MoveToFront(entry.element)
		return entry.data, nil
	}
	entry := &dmgResourceEntry{key: path, data: data}
	entry.element = dmgResources.lru.PushFront(path)
	dmgResources.entries[path] = entry
	dmgResources.bytes += len(data)
	for len(dmgResources.entries) > dmgResourceCacheMaxItems || dmgResources.bytes > dmgResourceCacheMaxBytes {
		oldest := dmgResources.lru.Back()
		if oldest == nil {
			break
		}
		key := oldest.Value.(string)
		item := dmgResources.entries[key]
		delete(dmgResources.entries, key)
		if item != nil {
			dmgResources.bytes -= len(item.data)
		}
		dmgResources.lru.Remove(oldest)
	}
	return data, nil
}

var dmgScriptCache = struct {
	sync.Mutex
	programs map[string]*jsmini.Program
	order    []string
}{programs: map[string]*jsmini.Program{}}

func cachedProgram(key string) (*jsmini.Program, bool) {
	dmgScriptCache.Lock()
	defer dmgScriptCache.Unlock()
	program, ok := dmgScriptCache.programs[key]
	return program, ok
}

func storeProgram(key string, program *jsmini.Program) {
	if program == nil {
		return
	}
	dmgScriptCache.Lock()
	defer dmgScriptCache.Unlock()
	if _, exists := dmgScriptCache.programs[key]; !exists {
		dmgScriptCache.order = append(dmgScriptCache.order, key)
	}
	dmgScriptCache.programs[key] = program
	for len(dmgScriptCache.programs) > dmgScriptCacheMaxItems {
		oldest := dmgScriptCache.order[0]
		dmgScriptCache.order = dmgScriptCache.order[1:]
		delete(dmgScriptCache.programs, oldest)
	}
}

// ClearResourceCache drops the bounded damage-calculation metadata cache. It is
// called from the plugin Stop hook so a restarted plugin re-reads resources.
func ClearResourceCache() {
	dmgResources.mu.Lock()
	dmgResources.entries = map[string]*dmgResourceEntry{}
	dmgResources.lru.Init()
	dmgResources.bytes = 0
	dmgResources.mu.Unlock()
	dmgScriptCache.Lock()
	dmgScriptCache.programs = map[string]*jsmini.Program{}
	dmgScriptCache.order = nil
	dmgScriptCache.Unlock()
}

func readJSONObject(path string) (map[string]any, error) {
	data, err := readResourceFile(path)
	if err != nil {
		return nil, err
	}
	var ret map[string]any
	if err := json.Unmarshal(data, &ret); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return ret, nil
}

func loadProgram(path string, rewrite bool) (*jsmini.Program, error) {
	key := "native\x00" + path
	if program, ok := cachedProgram(key); ok {
		return program, nil
	}
	data, err := readResourceFile(path)
	if err != nil {
		return nil, err
	}
	source := string(data)
	if rewrite {
		source = rewriteAttrCoercion(source)
	}
	program, err := jsmini.Parse(source)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	storeProgram(key, program)
	return program, nil
}

func runScript(path string) (*jsmini.Module, error) {
	program, err := loadProgram(path, true)
	if err != nil {
		return nil, err
	}
	module, err := program.Run(scriptGlobals())
	if err != nil {
		return nil, fmt.Errorf("evaluate %s: %w", path, err)
	}
	return module, nil
}

var talentSuffixPattern = regexp.MustCompile(`^(a|e|q|t|xe|me|mt)(1|2|3)$`)
var treePattern = regexp.MustCompile(`1?[0-9]{4}([0-9]{3})`)

func talentLevel(raw any, key string) int {
	value := get(raw, key)
	if match := talentSuffixPattern.FindStringSubmatch(key); match != nil {
		value = get(raw, match[1])
	}
	if isObject(value) {
		value = get(value, "level")
	}
	level := int(numOrZero(value))
	if level == 0 {
		level = 1
	}
	return level
}

func makeTalent(ds map[string]any, charData map[string]any, game string) (*jsmini.Object, error) {
	rawTalent := fromJSON(ds["talent"])
	ret := jsmini.NewObject()
	ret.Set("talentLevel", rawTalent)
	talentKeys := strings.Split("a,e,q", ",")
	if game == "sr" {
		talentKeys = strings.Split("a,a2,e,e1,e2,q,q2,q3,t,t2,xe,xe2,me,me2,mt,mt1,mt2", ",")
	}
	for _, key := range talentKeys {
		level := talentLevel(rawTalent, key)
		talent := jsmini.NewObject()
		if game == "gs" {
			data := get(charData["talentData"], key)
			for _, name := range keys(data) {
				values := array(get(data, name))
				if level-1 >= 0 && level-1 < len(values) {
					talent.Set(name, values[level-1])
				} else {
					talent.Set(name, nil)
				}
			}
		} else {
			data := get(get(charData["talent"], key), "tables")
			for _, index := range keys(data) {
				table := get(data, index)
				name := stringValue(get(table, "name"))
				values := array(get(table, "values"))
				if level-1 >= 0 && level-1 < len(values) {
					talent.Set(name, values[level-1])
				} else {
					talent.Set(name, nil)
				}
			}
		}
		ret.Set(key, talent)
	}
	return ret, nil
}

func makeTrees(ds map[string]any) *jsmini.Object {
	ret := jsmini.NewObject()
	for _, item := range array(fromJSON(ds["trees"])) {
		if match := treePattern.FindStringSubmatch(stringValue(item)); len(match) == 2 {
			ret.Set(match[1], true)
		}
	}
	return ret
}

func gsStep() *jsmini.Function {
	return native("step", func(args []any) (any, error) {
		start := num(arg(args, 0, 0.0))
		step := num(arg(args, 1, 0.0))
		if step == 0 {
			step = start / 4
		}
		values := make([]any, 6)
		for i := range values {
			values[i] = start + step*float64(i)
		}
		return jsmini.NewArray(values...), nil
	})
}

func gsStaticStep(step *jsmini.Function) *jsmini.Function {
	return native("staticStep", func(args []any) (any, error) {
		key := stringValue(arg(args, 0, ""))
		values, err := call(step, arg(args, 1, 0.0), arg(args, 2, nil))
		if err != nil {
			return nil, err
		}
		refine := jsmini.NewObject()
		refine.Set(key, values)
		ret := jsmini.NewObject()
		ret.Set("title", key+"提高[key]")
		ret.Set("isStatic", true)
		ret.Set("refine", refine)
		return ret, nil
	})
}

func srStaticIdx() *jsmini.Function {
	return native("staticIdx", func(args []any) (any, error) {
		ret := jsmini.NewObject()
		ret.Set("isStatic", true)
		ret.Set("idx", arg(args, 0, 0.0))
		ret.Set("key", arg(args, 1, ""))
		return ret, nil
	})
}

func srKeyIdx() *jsmini.Function {
	return native("keyIdx", func(args []any) (any, error) {
		title := arg(args, 0, "")
		key := arg(args, 1, "")
		idx := arg(args, 2, 0.0)
		if isObject(key) {
			return native("weaponTables", func(callArgs []any) (any, error) {
				tables := arg(callArgs, 0, jsmini.NewObject())
				data := jsmini.NewObject()
				for _, dataKey := range keys(key) {
					tableIdx := stringValue(get(key, dataKey))
					data.Set(dataKey, get(tables, tableIdx))
				}
				ret := jsmini.NewObject()
				ret.Set("title", title)
				ret.Set("data", data)
				return ret, nil
			}), nil
		}
		ret := jsmini.NewObject()
		ret.Set("title", title)
		ret.Set("idx", idx)
		ret.Set("key", key)
		return ret, nil
	})
}

func weaponFactory(root, game, weaponType string) (any, error) {
	path := resourcePath(root, "meta-"+game, "weapon", weaponType, "calc.js")
	module, err := runScript(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	factory := module.Exports["default"]
	if !isFunction(factory) {
		return factory, nil
	}
	if game == "gs" {
		step := gsStep()
		return call(factory, step, gsStaticStep(step))
	}
	return call(factory, srStaticIdx(), srKeyIdx())
}

func weaponTables(root, game, weaponType, name string, affix int) (*jsmini.Object, error) {
	ret := jsmini.NewObject()
	if game != "sr" {
		return ret, nil
	}
	path := resourcePath(root, "meta-"+game, "weapon", weaponType, name, "data.json")
	detail, err := readJSONObject(path)
	if os.IsNotExist(err) {
		return ret, nil
	}
	if err != nil {
		return nil, err
	}
	tables := get(detail["skill"], "tables")
	for _, idx := range keys(tables) {
		values := array(get(tables, idx))
		if affix-1 >= 0 && affix-1 < len(values) {
			ret.Set(idx, values[affix-1])
		} else {
			ret.Set(idx, nil)
		}
	}
	return ret, nil
}

func loadWeaponBuffs(in Input, charData map[string]any) ([]any, error) {
	weapon := object(in.DS["weapon"])
	name := stringValue(get(weapon, "name"))
	if name == "" {
		return nil, nil
	}
	weaponType := stringValue(charData["weapon"])
	factory, err := weaponFactory(in.ResourceRoot, in.Game, weaponType)
	if err != nil || factory == nil {
		return nil, err
	}
	affix := int(numOrZero(get(weapon, "refine")))
	if affix == 0 {
		affix = int(numOrZero(get(weapon, "affix")))
	}
	if affix == 0 {
		affix = 1
	}
	tables, err := weaponTables(in.ResourceRoot, in.Game, weaponType, name, affix)
	if err != nil {
		return nil, err
	}
	entry := get(factory, name)
	if !jsmini.Truthy(entry) {
		return nil, nil
	}
	entries := array(entry)
	if len(entries) == 0 && (isObject(entry) || isFunction(entry)) {
		entries = []any{entry}
	}
	ret := make([]any, 0, len(entries))
	for _, item := range entries {
		if isFunction(item) {
			item, err = call(item, tables)
			if err != nil {
				return nil, err
			}
		}
		if item == nil || jsmini.Truthy(get(item, "isStatic")) {
			continue
		}
		item = clone(item)
		title := stringValue(get(item, "title"))
		if !strings.Contains(title, "：") {
			title = name + "：" + title
			set(item, "title", title)
		}
		data := get(item, "data")
		if !isObject(data) {
			data = jsmini.NewObject()
			set(item, "data", data)
		}
		idx, key := get(item, "idx"), get(item, "key")
		if jsmini.Truthy(idx) && jsmini.Truthy(key) {
			tableValue := get(tables, stringValue(idx))
			if jsmini.Truthy(tableValue) {
				set(data, stringValue(key), tableValue)
			}
		} else if refine := get(item, "refine"); isObject(refine) {
			buffCount := numOrZero(get(item, "buffCount"))
			if buffCount == 0 {
				buffCount = 1
			}
			for _, dataKey := range keys(refine) {
				values := array(get(refine, dataKey))
				value := mathNaN()
				if affix-1 >= 0 && affix-1 < len(values) {
					value = numOrZero(values[affix-1]) * buffCount
				}
				set(data, dataKey, value)
			}
		}
		ret = append(ret, item)
	}
	return ret, nil
}

func mathNaN() float64 { return strconvNaN() }

func strconvNaN() float64 {
	value, _ := strconv.ParseFloat("NaN", 64)
	return value
}

func artifactOrder(in Input) []string {
	if len(in.ArtisOrder) > 0 {
		return in.ArtisOrder
	}
	raw := object(in.DS["artis"])
	order := keys(raw)
	sort.Strings(order)
	return order
}

func loadArtifactBuffs(in Input) ([]any, error) {
	artis := object(in.DS["artis"])
	if len(keys(artis)) == 0 {
		return nil, nil
	}
	path := resourcePath(in.ResourceRoot, "meta-"+in.Game, "artifact", "calc.js")
	module, err := runScript(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	allBuffs := module.Exports["default"]
	ret := []any{}
	for _, name := range artifactOrder(in) {
		count := int(numOrZero(get(artis, name)))
		pieces := []int{count}
		if count >= 4 {
			pieces = []int{2, count}
		}
		for _, piece := range pieces {
			entry := get(get(allBuffs, name), strconv.Itoa(piece))
			if !jsmini.Truthy(entry) {
				entry = get(allBuffs, name+strconv.Itoa(piece))
			}
			if !jsmini.Truthy(entry) {
				continue
			}
			entries := array(entry)
			if len(entries) == 0 && isObject(entry) {
				entries = []any{entry}
			}
			for _, buff := range entries {
				if buff == nil || jsmini.Truthy(get(buff, "isStatic")) {
					continue
				}
				buff = clone(buff)
				set(buff, "title", name+strconv.Itoa(piece)+"："+stringValue(get(buff, "title")))
				ret = append(ret, buff)
			}
		}
	}
	return ret, nil
}

func masteryBuff(key string) any {
	titles := map[string]string{"vaporize": "蒸发", "melt": "融化", "swirl": "扩散"}
	if title := titles[key]; title != "" {
		ret := jsmini.NewObject()
		ret.Set("title", "元素精通："+title+"伤害提高[_"+key+"]%")
		ret.Set("mastery", key)
		ret.Set("sort", 9.0)
		return ret
	}
	titles = map[string]string{"aggravate": "超激化", "spread": "蔓激化"}
	if title := titles[key]; title != "" {
		ret := jsmini.NewObject()
		ret.Set("title", "元素精通："+title+"伤害提高[_"+key+"]%，造成的伤害值提升[_"+key+"num]")
		ret.Set("mastery", key)
		ret.Set("sort", 9.0)
		return ret
	}
	return nil
}

func flattenBuffs(values []any, out *[]any, depth int) {
	if depth > 8 {
		return
	}
	for _, value := range values {
		switch value.(type) {
		case *jsmini.Array, []any:
			flattenBuffs(array(value), out, depth+1)
			continue
		}
		if value == nil {
			continue
		}
		*out = append(*out, value)
	}
}

func collectBuffs(module *jsmini.Module, in Input, charData map[string]any) ([]any, error) {
	buffs := append([]any(nil), array(module.Exports["buffs"])...)
	weaponBuffs, err := loadWeaponBuffs(in, charData)
	if err != nil {
		return nil, err
	}
	artifactBuffs, err := loadArtifactBuffs(in)
	if err != nil {
		return nil, err
	}
	buffs = append(buffs, weaponBuffs...)
	buffs = append(buffs, artifactBuffs...)
	flat := make([]any, 0, len(buffs))
	flattenBuffs(buffs, &flat, 0)
	filtered := flat[:0]
	for _, buff := range flat {
		if !jsmini.Truthy(buff) {
			continue
		}
		if key, ok := buff.(string); ok {
			buff = masteryBuff(key)
			if buff == nil {
				continue
			}
		}
		if !has(buff, "sort") {
			set(buff, "sort", 1.0)
		}
		filtered = append(filtered, buff)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		return numOrZero(get(filtered[i], "sort")) < numOrZero(get(filtered[j], "sort"))
	})
	return filtered, nil
}

func characterRuleName(in Input) string {
	id := int(numOrZero(in.DS["id"]))
	if id == 10000005 || id == 10000007 || id == 20000000 {
		return "旅行者/" + stringValue(in.DS["elem"])
	}
	return in.CharacterName
}

func liangshiRuleName(game, name string) string {
	if game != "sr" {
		return name
	}
	switch name {
	case "星·存护", "穹·存护":
		return "开拓者存护"
	case "星·毁灭", "穹·毁灭":
		return "开拓者毁灭"
	case "星·同谐", "穹·同谐":
		return "开拓者同谐"
	default:
		return name
	}
}

func loadCharacter(in Input) (*jsmini.Module, map[string]any, string, error) {
	name := characterRuleName(in)
	dir := resourcePath(in.ResourceRoot, "meta-"+in.Game, "character", name)
	path := filepath.Join(dir, "calc.js")
	createdBy := "喵喵"
	if in.Mode == "dmg" && in.LiangshiCalc {
		if module, charData, created, ok := loadLiangshiCharacter(in, name); ok {
			return module, charData, created, nil
		}
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, nil, "", nil
	}
	module, err := runScript(path)
	if err != nil {
		return nil, nil, "", err
	}
	charData, err := readJSONObject(filepath.Join(dir, "data.json"))
	if err != nil {
		return nil, nil, "", err
	}
	if value := stringValue(module.Exports["createdBy"]); value != "" {
		createdBy = value
	}
	runes := []rune(createdBy)
	if len(runes) > 15 {
		createdBy = string(runes[:15])
	}
	return module, charData, createdBy, nil
}

func loadLiangshiCharacter(in Input, name string) (*jsmini.Module, map[string]any, string, bool) {
	baseDamageDir := filepath.Join(in.ResourceRoot, "plugins", liangshiCalcDir, "damage", "liangshi-"+in.Game)
	dir := filepath.Join(baseDamageDir, filepath.FromSlash(liangshiRuleName(in.Game, name)))
	rulePath := firstLiangshiRulePath(dir)
	if rulePath == "" && in.Game == "gs" && name == "旅行者/null" {
		rulePath = firstLiangshiRulePath(filepath.Join(baseDamageDir, "旅行者"))
	}
	if rulePath == "" {
		return nil, nil, "", false
	}
	charData, err := readJSONObject(resourcePath(in.ResourceRoot, "meta-"+in.Game, "character", name, "data.json"))
	if err != nil {
		return nil, nil, "", false
	}
	module, err := runLiangshiScript(rulePath, in.ResourceRoot)
	if err != nil {
		return nil, nil, "", false
	}
	createdBy := "liangshi-calc"
	if value := stringValue(module.Exports["createdBy"]); value != "" {
		createdBy = value
	}
	runes := []rune(createdBy)
	if len(runes) > 15 {
		createdBy = string(runes[:15])
	}
	return module, charData, createdBy, true
}

func firstLiangshiRulePath(dir string) string {
	for _, candidate := range []string{"calc_complete.js", "calc_basic.js"} {
		path := filepath.Join(dir, candidate)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

func requireDetail(value any, index int) (any, error) {
	if value == nil {
		return nil, fmt.Errorf("details[%d] is empty", index)
	}
	return value, nil
}

func detailFactory(value any, attr any, buffs []any, artis, meta, original, profile any) (any, error) {
	calculated, _, err := calcAttr(original, buffs, artis, meta, nil, "", "", "", "gs")
	if err != nil {
		return nil, err
	}
	ds := getDS(calculated, meta, nil)
	merged := jsmini.NewObject()
	merged.Set("talent", get(meta, "talent"))
	merge(merged, ds)
	merged.Set("artis", artis)
	merged.Set("attr", calculated)
	merged.Set("profile", profile)
	_ = attr
	return call(value, merged)
}
