package profile

import (
	"path/filepath"
	"strconv"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

// Star Rail keeps its artifact and light cone buff tables in the same ES module
// layout as Genshin, so they are evaluated with the bundled mini interpreter
// instead of hand written Go tables (see native_gs_meta.go).

func nativeSRMetaPath(resources string, parts ...string) string {
	items := append([]string{resources, "meta-sr"}, parts...)
	return filepath.Join(items...)
}

// nativeSRArtifactSetBuffs returns the static buffs of one artifact set
// activation, mirroring ArtifactSet.getArtisSetBuff for the sr game.
func nativeSRArtifactSetBuffs(resources, setName string, num int) []nativeGSSetBuff {
	module := nativeGSModules.load(nativeSRMetaPath(resources, "artifact", "calc.js"), false, nil)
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

// nativeSRWeaponStaticBuffs returns the static (isStatic) affix values of a
// light cone, mirroring weaponBuffs + Attr.setWeaponAttr for the sr game.
func nativeSRWeaponStaticBuffs(resources, weaponType, weaponName string, tables map[string][]float64, affix int) map[string]float64 {
	module := nativeGSModules.load(nativeSRMetaPath(resources, "weapon", weaponType, "calc.js"), false, nil)
	if module == nil {
		return nil
	}
	fn, exists := module.Exports["default"]
	if !exists {
		return nil
	}
	calc, err := jsmini.Call(fn, nativeSRStaticIdxFunc(), nativeSRKeyIdxFunc())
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
	values := jsmini.NewObject()
	for key, steps := range tables {
		if affix > len(steps) {
			continue
		}
		values.Set(key, steps[affix-1])
	}
	result := map[string]float64{}
	for _, item := range nativeSRBuffItems(entry) {
		buff := item
		if _, ok := buff.(*jsmini.Function); ok {
			buff, err = jsmini.Call(buff, values)
			if err != nil {
				continue
			}
		}
		object, ok := buff.(*jsmini.Object)
		if !ok || !nativeGSJSBool(mustGet(object, "isStatic")) {
			continue
		}
		if idx, ok := object.Get("idx"); ok {
			if key, ok := object.Get("key"); ok {
				idxKey := jsmini.ToString(idx)
				if number, ok := values.Get(idxKey); ok {
					result[jsmini.ToString(key)] = nativeGSJSNumber(number)
				}
			}
		}
		refine, _ := mustGet(object, "refine").(*jsmini.Object)
		if refine == nil {
			continue
		}
		count := nativeGSJSNumber(mustGet(object, "buffCount"))
		if count == 0 {
			count = 1
		}
		for _, key := range refine.Keys() {
			steps, _ := mustGet(refine, key).(*jsmini.Array)
			if steps == nil || steps.Len() < affix {
				continue
			}
			result[key] += nativeGSJSNumber(steps.Index(affix-1)) * count
		}
	}
	return result
}

// nativeSRBuffItems flattens a buff list while keeping function entries, which
// the sr light cone tables use for their multi-index "(tables) => ({...})" form.
func nativeSRBuffItems(value any) []any {
	switch typed := value.(type) {
	case *jsmini.Array:
		return typed.Items()
	case *jsmini.Object, *jsmini.Function:
		return []any{typed}
	}
	return nil
}

func nativeSRStaticIdxFunc() *jsmini.Function {
	return jsmini.NewNativeFunc("staticIdx", func(args []any) (any, error) {
		object := jsmini.NewObject()
		object.Set("isStatic", true)
		object.Set("idx", argAt(args, 0))
		object.Set("key", argAt(args, 1))
		return object, nil
	})
}

func nativeSRKeyIdxFunc() *jsmini.Function {
	return jsmini.NewNativeFunc("keyIdx", func(args []any) (any, error) {
		title := jsmini.ToString(argAt(args, 0))
		key := argAt(args, 1)
		if object, ok := key.(*jsmini.Object); ok {
			return jsmini.NewNativeFunc("keyIdx", func(args []any) (any, error) {
				tables, _ := argAt(args, 0).(*jsmini.Object)
				data := jsmini.NewObject()
				for _, name := range object.Keys() {
					idx, _ := object.Get(name)
					if value, ok := tables.Get(jsmini.ToString(idx)); ok {
						data.Set(name, value)
					}
				}
				buff := jsmini.NewObject()
				buff.Set("title", title)
				buff.Set("data", data)
				return buff, nil
			}), nil
		}
		buff := jsmini.NewObject()
		buff.Set("title", title)
		buff.Set("idx", argAt(args, 2))
		buff.Set("key", key)
		return buff, nil
	})
}

func nativeSRCharacterAbbr(resources, name string) string {
	module := nativeGSModules.load(nativeSRMetaPath(resources, "character", "alias.js"), false, nil)
	if module == nil {
		return ""
	}
	abbr, _ := module.Exports["abbr"].(*jsmini.Object)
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
