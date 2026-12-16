package dmg

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

func get(v any, key string) any {
	ret, _ := jsmini.Get(v, key)
	return ret
}

func has(v any, key string) bool {
	switch o := v.(type) {
	case *jsmini.Object:
		return o.Has(key)
	case map[string]any:
		_, ok := o[key]
		return ok
	}
	return false
}

func set(v any, key string, value any) {
	switch o := v.(type) {
	case *jsmini.Object:
		o.Set(key, value)
	case map[string]any:
		o[key] = value
	}
}

func object(v any) *jsmini.Object {
	switch o := v.(type) {
	case *jsmini.Object:
		return o
	case map[string]any:
		ret := jsmini.NewObject()
		for k, value := range o {
			ret.Set(k, fromJSON(value))
		}
		return ret
	case nil:
		return jsmini.NewObject()
	}
	return jsmini.NewObject()
}

func fromJSON(v any) any {
	switch value := v.(type) {
	case map[string]any:
		return object(value)
	case *jsmini.Object:
		return value
	case []any:
		items := make([]any, len(value))
		for i := range value {
			items[i] = fromJSON(value[i])
		}
		return jsmini.NewArray(items...)
	case *jsmini.Array:
		return value
	default:
		return v
	}
}

func plain(v any) any {
	switch value := v.(type) {
	case *jsmini.Object:
		ret := make(map[string]any, value.Len())
		for _, key := range value.Keys() {
			item, _ := value.Get(key)
			ret[key] = plain(item)
		}
		return ret
	case map[string]any:
		ret := make(map[string]any, len(value))
		for key, item := range value {
			ret[key] = plain(item)
		}
		return ret
	case *jsmini.Array:
		ret := make([]any, value.Len())
		for i := range ret {
			ret[i] = plain(value.Index(i))
		}
		return ret
	case []any:
		ret := make([]any, len(value))
		for i := range value {
			ret[i] = plain(value[i])
		}
		return ret
	case int:
		return float64(value)
	case int64:
		return float64(value)
	default:
		return v
	}
}

func plainObject(v any) map[string]any {
	if ret, ok := plain(v).(map[string]any); ok {
		return ret
	}
	return map[string]any{}
}

func array(v any) []any {
	switch a := v.(type) {
	case *jsmini.Array:
		return a.Items()
	case []any:
		return a
	}
	return nil
}

func clone(v any) any {
	switch value := v.(type) {
	case *jsmini.Object:
		ret := jsmini.NewObject()
		for _, key := range value.Keys() {
			item, _ := value.Get(key)
			ret.Set(key, clone(item))
		}
		return ret
	case map[string]any:
		ret := make(map[string]any, len(value))
		for key, item := range value {
			ret[key] = clone(item)
		}
		return ret
	case *jsmini.Array:
		items := make([]any, value.Len())
		for i := range items {
			items[i] = clone(value.Index(i))
		}
		return jsmini.NewArray(items...)
	case []any:
		items := make([]any, len(value))
		for i := range value {
			items[i] = clone(value[i])
		}
		return items
	default:
		return v
	}
}

// merge implements the object merging used by lodash.merge for calc params and
// result objects. Arrays and scalar values on the right replace their peers.
func merge(dst any, sources ...any) any {
	if dst == nil {
		dst = jsmini.NewObject()
	}
	for _, source := range sources {
		if source == nil {
			continue
		}
		switch d := dst.(type) {
		case *jsmini.Object:
			for _, key := range keys(source) {
				sv := get(source, key)
				dv := get(d, key)
				if isObject(dv) && isObject(sv) {
					merge(dv, sv)
				} else {
					d.Set(key, clone(sv))
				}
			}
		case map[string]any:
			for _, key := range keys(source) {
				sv := get(source, key)
				dv := d[key]
				if isObject(dv) && isObject(sv) {
					merge(dv, sv)
				} else {
					d[key] = clone(sv)
				}
			}
		}
	}
	return dst
}

func isObject(v any) bool {
	switch v.(type) {
	case *jsmini.Object, map[string]any:
		return true
	}
	return false
}

func keys(v any) []string {
	switch o := v.(type) {
	case *jsmini.Object:
		return o.Keys()
	case map[string]any:
		ret := make([]string, 0, len(o))
		for key := range o {
			ret = append(ret, key)
		}
		return ret
	}
	return nil
}

func isFunction(v any) bool {
	switch v.(type) {
	case *jsmini.Function, jsmini.NativeFunc, func([]any) (any, error):
		return true
	}
	return false
}

func call(fn any, args ...any) (any, error) {
	if !isFunction(fn) {
		return nil, fmt.Errorf("value typed %T is not a function", fn)
	}
	return jsmini.Call(fn, args...)
}

func num(v any) float64 { return jsmini.ToNumber(v) }

func numOrZero(v any) float64 {
	n := num(v)
	if math.IsNaN(n) {
		return 0
	}
	return n
}

// numericInt reports whether v is a real JavaScript number and converts it to
// int. It deliberately rejects nil, false and "" so truthiness fallbacks keep
// their historical -1 meaning, while still accepting 0 as a valid index.
func numericInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	}
	return 0, false
}

func resultNum(v any, key string) float64 {
	if !has(v, key) {
		return math.NaN()
	}
	return num(get(v, key))
}

func greaterJS(left, right any) bool {
	lString, lOK := left.(string)
	rString, rOK := right.(string)
	if lOK && rOK {
		return lString > rString
	}
	if left == nil || right == nil {
		return false
	}
	return num(left) > num(right)
}

func stringValue(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return jsmini.ToString(v)
}

func flagString(v any) string {
	if v == nil || v == false {
		return ""
	}
	return stringValue(v)
}

func native(name string, fn func(args []any) (any, error)) *jsmini.Function {
	return jsmini.NewNativeFunc(name, fn)
}

func arg(args []any, idx int, fallback any) any {
	if idx < len(args) && args[idx] != nil {
		return args[idx]
	}
	return fallback
}

// attrValue is DmgAttr.getAttrValue. Numbers are accepted as already computed
// values as well, which is useful for the numeric-coercion compatibility shim.
func attrValue(v any) any {
	switch v.(type) {
	case float64, int:
		return num(v)
	case *jsmini.Object, map[string]any:
		base := numOrZero(get(v, "base"))
		plus := numOrZero(get(v, "plus"))
		pct := numOrZero(get(v, "pct"))
		return base + plus + base*pct/100
	case nil:
		return 0.0
	default:
		return num(v)
	}
}

func coerceAttr(v any) any {
	if isObject(v) && (has(v, "base") || has(v, "plus") || has(v, "pct") || has(v, "inc")) {
		return attrValue(v)
	}
	return v
}

// rewriteAttrCoercion makes AttrItem's JavaScript valueOf/toString behavior
// explicit. jsmini deliberately has no user-defined numeric coercion hook, so
// direct arithmetic such as `attr.hp * 2` is rewritten to `__num(attr.hp) * 2`.
// Property accesses (attr.hp.base), strings, and comments are left untouched.
func rewriteAttrCoercion(source string) string {
	var out strings.Builder
	out.Grow(len(source) + len(source)/20)
	for i := 0; i < len(source); {
		if source[i] == '\'' || source[i] == '"' || source[i] == '`' {
			quote := source[i]
			start := i
			i++
			for i < len(source) {
				if source[i] == '\\' {
					i += 2
					continue
				}
				if source[i] == quote {
					i++
					break
				}
				i++
			}
			if i > len(source) {
				i = len(source)
			}
			out.WriteString(source[start:i])
			continue
		}
		if i+1 < len(source) && source[i] == '/' && source[i+1] == '/' {
			start := i
			for i < len(source) && source[i] != '\n' {
				i++
			}
			out.WriteString(source[start:i])
			continue
		}
		if i+1 < len(source) && source[i] == '/' && source[i+1] == '*' {
			start := i
			i += 2
			for i+1 < len(source) && !(source[i] == '*' && source[i+1] == '/') {
				i++
			}
			if i+1 < len(source) {
				i += 2
			}
			out.WriteString(source[start:i])
			continue
		}
		if i+5 <= len(source) && source[i:i+5] == "attr." && (i == 0 || !isIdent(source[i-1]) && source[i-1] != '.') {
			j := i + 5
			for j < len(source) && isIdent(source[j]) {
				j++
			}
			if j > i+5 {
				k := j
				for k < len(source) && (source[k] == ' ' || source[k] == '\t') {
					k++
				}
				assignment := k < len(source) && source[k] == '=' && (k+1 == len(source) || source[k+1] != '=')
				if (k >= len(source) || source[k] != '.') && !assignment {
					out.WriteString("__num(")
					out.WriteString(source[i:j])
					out.WriteByte(')')
					i = j
					continue
				}
			}
		}
		out.WriteByte(source[i])
		i++
	}
	return out.String()
}

func isIdent(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '$'
}

func jsToFixed(v float64, fix int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return jsmini.ToString(v)
	}
	if fix < 0 {
		fix = 0
	}
	negative := math.Signbit(v) && v != 0
	x := math.Abs(v)
	rat := new(big.Rat).SetFloat64(x)
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(fix)), nil)
	scaled := new(big.Rat).Mul(rat, new(big.Rat).SetInt(scale))
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(scaled.Num(), scaled.Denom(), remainder)
	if new(big.Int).Lsh(remainder, 1).Cmp(scaled.Denom()) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	digits := quotient.String()
	if fix > 0 {
		for len(digits) <= fix {
			digits = "0" + digits
		}
		cut := len(digits) - fix
		digits = digits[:cut] + "." + digits[cut:]
	}
	if negative {
		digits = "-" + digits
	}
	return digits
}

func comma(v any, fix int) string {
	n := num(v)
	fixed := jsToFixed(n, fix)
	if math.IsNaN(n) || math.IsInf(n, 0) {
		if fix > 0 {
			return fixed + "." + strings.Repeat("0", fix)
		}
		return fixed
	}
	parsed, _ := strconv.ParseFloat(fixed, 64)
	text := jsmini.ToString(parsed)
	integer, decimal := text, ""
	if dot := strings.IndexByte(text, '.'); dot >= 0 {
		integer, decimal = text[:dot], text[dot+1:]
	}
	start := 0
	if strings.HasPrefix(integer, "-") {
		start = 1
	}
	for i := len(integer) - 3; i > start; i -= 3 {
		integer = integer[:i] + "," + integer[i:]
	}
	if fix > 0 {
		if decimal == "" {
			decimal = strings.Repeat("0", fix)
		}
		return integer + "." + decimal
	}
	return integer
}

func pct(v any, fix int) string { return jsToFixed(num(v), fix) + "%" }

func percent(v any, fix int) string { return pct(num(v)*100, fix) }

func formatFunctions() *jsmini.Object {
	format := jsmini.NewObject()
	format.Set("comma", native("comma", func(args []any) (any, error) {
		fix := int(num(arg(args, 1, 0.0)))
		return comma(arg(args, 0, math.NaN()), fix), nil
	}))
	format.Set("pct", native("pct", func(args []any) (any, error) {
		return pct(arg(args, 0, math.NaN()), int(num(arg(args, 1, 1.0)))), nil
	}))
	format.Set("percent", native("percent", func(args []any) (any, error) {
		return percent(arg(args, 0, math.NaN()), int(num(arg(args, 1, 1.0)))), nil
	}))
	format.Set("number", native("number", func(args []any) (any, error) {
		return jsToFixed(num(arg(args, 0, math.NaN())), int(num(arg(args, 1, 3.0)))), nil
	}))
	format.Set("elemName", native("elemName", func(args []any) (any, error) {
		name := elemName(stringValue(arg(args, 0, "")))
		if name == "" {
			name = stringValue(arg(args, 1, ""))
		}
		return name, nil
	}))
	return format
}

func scriptGlobals() map[string]any {
	format := formatFunctions()
	return map[string]any{
		"#miao":  map[string]any{"Format": format},
		"Format": format,
		"__num": native("__num", func(args []any) (any, error) {
			return coerceAttr(arg(args, 0, nil)), nil
		}),
	}
}
