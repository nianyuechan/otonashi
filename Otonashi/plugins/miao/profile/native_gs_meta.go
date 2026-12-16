package profile

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

// The reference implementation reads a large part of its Genshin metadata from
// small ES modules (artifact/weapon buff tables, weapon aliases and the
// per-character artis.js scoring rules). Those files are plain data plus simple
// arrow functions, so they are evaluated with the bundled mini interpreter
// instead of being re-encoded as hand written Go tables.

var nativeGSObjectSpreadPattern = regexp.MustCompile(`\{\s*\.\.\.\s*usefulAttr\[\s*'([^']*)'\s*\]\s*\}`)

type nativeGSModuleCache struct {
	mu      sync.Mutex
	modules map[string]*jsmini.Module
}

var nativeGSModules = &nativeGSModuleCache{modules: map[string]*jsmini.Module{}}

func (cache *nativeGSModuleCache) load(path string, spread bool, globals map[string]any) *jsmini.Module {
	key := path
	if spread {
		key += "\x00spread"
	}
	cache.mu.Lock()
	module, cached := cache.modules[key]
	cache.mu.Unlock()
	if cached {
		return module
	}
	content, err := readProfileResourceFile(path)
	if err != nil {
		cache.mu.Lock()
		cache.modules[key] = nil
		cache.mu.Unlock()
		return nil
	}
	source := string(content)
	if spread {
		// jsmini does not implement object spread; every rule file uses the
		// same `{...usefulAttr['name']}` shape, so it is rewritten to a call.
		source = nativeGSObjectSpreadPattern.ReplaceAllString(source, "__spread(usefulAttr['$1'])")
	}
	module, err = jsmini.RunModule(source, globals)
	if err != nil {
		module = nil
	}
	cache.mu.Lock()
	cache.modules[key] = module
	cache.mu.Unlock()
	return module
}

func nativeGSMetaPath(resources string, parts ...string) string {
	items := append([]string{resources, "meta-gs"}, parts...)
	return filepath.Join(items...)
}

// nativeGSUsefulAttr returns the per-character artifact scoring weights table.
func nativeGSUsefulAttr(resources string) *jsmini.Object {
	module := nativeGSModules.load(nativeGSMetaPath(resources, "artifact", "artis-mark.js"), false, nil)
	if module == nil {
		return nil
	}
	value, _ := module.Exports["usefulAttr"].(*jsmini.Object)
	return value
}

// nativeGSArtifactAttrIDMap evaluates only the attrIdMap declaration from
// extra.js. The rest of that module builds display metadata with lodash and is
// unrelated to raw appendPropId decoding.
func nativeGSArtifactAttrIDMap(resources string) *jsmini.Object {
	path := nativeGSMetaPath(resources, "artifact", "extra.js")
	key := path + "\x00attrIdMap"
	nativeGSModules.mu.Lock()
	module, cached := nativeGSModules.modules[key]
	nativeGSModules.mu.Unlock()
	if !cached {
		content, err := readProfileResourceFile(path)
		if err == nil {
			source := string(content)
			if start := strings.Index(source, "export const attrIdMap ="); start >= 0 {
				module, err = jsmini.RunModule(source[start:], nil)
			}
		}
		if err != nil {
			module = nil
		}
		nativeGSModules.mu.Lock()
		nativeGSModules.modules[key] = module
		nativeGSModules.mu.Unlock()
	}
	if module == nil {
		return nil
	}
	attrs, _ := module.Exports["attrIdMap"].(*jsmini.Object)
	return attrs
}

func nativeGSArtifactRoll(resources string, id int) (nativeGSRoll, bool) {
	attrs := nativeGSArtifactAttrIDMap(resources)
	if attrs == nil {
		roll, exists := nativeGSArtifactRolls[id]
		return roll, exists
	}
	value, exists := attrs.Get(strconv.Itoa(id))
	if !exists {
		return nativeGSRoll{}, false
	}
	entry, _ := value.(*jsmini.Object)
	if entry == nil {
		return nativeGSRoll{}, false
	}
	return nativeGSRoll{
		Key:   jsmini.ToString(mustGet(entry, "key")),
		Value: nativeGSJSNumber(mustGet(entry, "value")),
	}, true
}

func nativeGSJSNumber(value any) float64 {
	number := jsmini.ToNumber(value)
	if number != number {
		return 0
	}
	return number
}

func nativeGSJSBool(value any) bool {
	flag, _ := value.(bool)
	return flag
}

// nativeGSJSObjects normalises a lookup result that the reference code treats
// as either a single object or a list of objects.
func nativeGSJSObjects(value any) []*jsmini.Object {
	switch typed := value.(type) {
	case *jsmini.Object:
		return []*jsmini.Object{typed}
	case *jsmini.Array:
		items := typed.Items()
		result := make([]*jsmini.Object, 0, len(items))
		for _, item := range items {
			if object, ok := item.(*jsmini.Object); ok {
				result = append(result, object)
			}
		}
		return result
	}
	return nil
}

func nativeGSJSStaticData(buff *jsmini.Object) map[string]float64 {
	if buff == nil || !nativeGSJSBool(mustGet(buff, "isStatic")) {
		return nil
	}
	data, _ := mustGet(buff, "data").(*jsmini.Object)
	if data == nil {
		return nil
	}
	result := map[string]float64{}
	for _, key := range data.Keys() {
		value, _ := data.Get(key)
		result[key] = nativeGSJSNumber(value)
	}
	return result
}

func mustGet(object *jsmini.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}

type nativeGSSetBuff struct {
	Data map[string]float64
	Elem string
}

// nativeGSArtifactSetBuffs returns the static buffs of one artifact set
// activation, mirroring ArtifactSet.getArtisSetBuff.
func nativeGSArtifactSetBuffs(resources, setName string, num int) []nativeGSSetBuff {
	module := nativeGSModules.load(nativeGSMetaPath(resources, "artifact", "calc.js"), false, nil)
	if module == nil {
		return nil
	}
	buffs, _ := module.Exports["default"].(*jsmini.Object)
	if buffs == nil {
		return nil
	}
	flatKey := setName + strconv.Itoa(num)
	entry, exists := buffs.Get(setName)
	if !exists {
		entry, exists = buffs.Get(flatKey)
		if !exists {
			return nil
		}
	} else if object, ok := entry.(*jsmini.Object); ok {
		entry, exists = object.Get(strconv.Itoa(num))
		if !exists {
			entry, exists = buffs.Get(flatKey)
			if !exists {
				return nil
			}
		}
	}
	var result []nativeGSSetBuff
	for _, buff := range nativeGSJSObjects(entry) {
		data := nativeGSJSStaticData(buff)
		if len(data) == 0 {
			continue
		}
		elem := ""
		if value, ok := buff.Get("elem"); ok {
			if text, ok := value.(string); ok {
				elem = text
			}
		}
		result = append(result, nativeGSSetBuff{Data: data, Elem: elem})
	}
	return result
}

// nativeGSWeaponStaticBuffs returns the static (isStatic) affix values of a
// weapon, mirroring weaponBuffs + Attr.setWeaponAttr.
func nativeGSWeaponStaticBuffs(resources, weaponType, weaponName string, affix int) map[string]float64 {
	module := nativeGSModules.load(nativeGSMetaPath(resources, "weapon", weaponType, "calc.js"), false, nil)
	if module == nil {
		return nil
	}
	fn, exists := module.Exports["default"]
	if !exists {
		return nil
	}
	calc, err := jsmini.Call(fn, nativeGSWeaponStepFunc(), nativeGSWeaponAttrFunc())
	if err != nil {
		return nil
	}
	buffs, _ := calc.(*jsmini.Object)
	if buffs == nil {
		return nil
	}
	entry, exists := buffs.Get(weaponName)
	if !exists {
		return nil
	}
	if affix <= 0 {
		affix = 1
	}
	result := map[string]float64{}
	for _, buff := range nativeGSJSObjects(entry) {
		if !nativeGSJSBool(mustGet(buff, "isStatic")) {
			continue
		}
		refine, _ := mustGet(buff, "refine").(*jsmini.Object)
		if refine == nil {
			continue
		}
		count := nativeGSJSNumber(mustGet(buff, "buffCount"))
		if count == 0 {
			count = 1
		}
		for _, key := range refine.Keys() {
			values, _ := mustGet(refine, key).(*jsmini.Array)
			if values == nil || values.Len() < affix {
				continue
			}
			result[key] += nativeGSJSNumber(values.Index(affix-1)) * count
		}
	}
	return result
}

func nativeGSWeaponStepFunc() *jsmini.Function {
	return jsmini.NewNativeFunc("step", func(args []any) (any, error) {
		start := nativeGSJSNumber(argAt(args, 0))
		step := nativeGSJSNumber(argAt(args, 1))
		if step == 0 {
			step = start / 4
		}
		items := make([]any, 0, 6)
		for index := 0; index <= 5; index++ {
			items = append(items, start+step*float64(index))
		}
		return jsmini.NewArray(items...), nil
	})
}

func nativeGSWeaponAttrFunc() *jsmini.Function {
	return jsmini.NewNativeFunc("staticStep", func(args []any) (any, error) {
		key := jsmini.ToString(argAt(args, 0))
		start := nativeGSJSNumber(argAt(args, 1))
		step := nativeGSJSNumber(argAt(args, 2))
		if step == 0 {
			step = start / 4
		}
		items := make([]any, 0, 6)
		for index := 0; index <= 5; index++ {
			items = append(items, start+step*float64(index))
		}
		refine := jsmini.NewObject()
		refine.Set(key, jsmini.NewArray(items...))
		result := jsmini.NewObject()
		result.Set("title", key+"提高[key]")
		result.Set("isStatic", true)
		result.Set("refine", refine)
		return result, nil
	})
}

func argAt(args []any, index int) any {
	if index < 0 || index >= len(args) {
		return nil
	}
	return args[index]
}

// nativeGSCharacterStaticBuffs returns the static passives of a character,
// mirroring Attr.setCharAttr reading char.getCalcRule().buffs.
func nativeGSCharacterStaticBuffs(resources, name string) map[string]float64 {
	module := nativeGSModules.load(nativeGSMetaPath(resources, "character", name, "calc.js"), false, nil)
	if module == nil {
		return nil
	}
	buffs, _ := module.Exports["buffs"].(*jsmini.Array)
	if buffs == nil {
		return nil
	}
	result := map[string]float64{}
	for _, item := range buffs.Items() {
		buff, ok := item.(*jsmini.Object)
		if !ok {
			continue
		}
		for key, value := range nativeGSJSStaticData(buff) {
			result[key] += value
		}
	}
	return result
}

func nativeGSWeaponMeta(resources, fileName, key string) *jsmini.Object {
	module := nativeGSModules.load(nativeGSMetaPath(resources, "weapon", fileName), false, nil)
	if module == nil {
		return nil
	}
	value, _ := module.Exports[key].(*jsmini.Object)
	return value
}

func nativeGSWeaponAbbr(resources, name string) string {
	abbr := nativeGSWeaponMeta(resources, "alias.js", "abbr")
	if abbr == nil {
		return ""
	}
	value, ok := abbr.Get(name)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

func nativeGSWeaponDescFix(resources, name string) string {
	descFix := nativeGSWeaponMeta(resources, "desc.js", "descFix")
	if descFix == nil {
		return ""
	}
	value, ok := descFix.Get(name)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}
