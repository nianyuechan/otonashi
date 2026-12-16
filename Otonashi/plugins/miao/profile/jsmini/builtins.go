package jsmini

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
)

// newGlobalEnv builds the built-in global scope and layers caller-provided
// globals on top of it.
func newGlobalEnv(globals map[string]any) *Env {
	g := newEnv(nil)
	g.declare("undefined", nil)
	g.declare("NaN", math.NaN())
	g.declare("Infinity", math.Inf(1))
	g.declare("Math", mathObject())
	g.declare("parseInt", NewNativeFunc("parseInt", func(args []any) (any, error) {
		s := strings.TrimSpace(ToString(arg(args, 0)))
		if s == "" {
			return math.NaN(), nil
		}
		end := 0
		if s[0] == '+' || s[0] == '-' {
			end = 1
		}
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		if end == 0 || (end == 1 && (s[0] == '+' || s[0] == '-')) {
			return math.NaN(), nil
		}
		v, err := strconv.ParseFloat(s[:end], 64)
		if err != nil {
			return math.NaN(), nil
		}
		return v, nil
	}))
	g.declare("parseFloat", NewNativeFunc("parseFloat", func(args []any) (any, error) {
		s := strings.TrimSpace(ToString(arg(args, 0)))
		for end := len(s); end > 0; end-- {
			if v, err := strconv.ParseFloat(s[:end], 64); err == nil {
				return v, nil
			}
		}
		return math.NaN(), nil
	}))
	g.declare("isNaN", NewNativeFunc("isNaN", func(args []any) (any, error) {
		return math.IsNaN(ToNumber(arg(args, 0))), nil
	}))
	g.declare("JSON", jsonObject())
	g.declare("Object", objectBuiltin())
	g.declare("Array", arrayBuiltin())
	g.declare("console", consoleObject())
	g.declare("process", processObject())
	for k, v := range globals {
		g.declare(k, v)
	}
	return g
}

func consoleObject() *Object {
	o := NewObject()
	noop := NewNativeFunc("console", func([]any) (any, error) { return nil, nil })
	for _, name := range []string{"log", "info", "warn", "error", "debug"} {
		o.Set(name, noop)
	}
	return o
}

func processObject() *Object {
	o := NewObject()
	o.Set("cwd", NewNativeFunc("process.cwd", func([]any) (any, error) { return ".", nil }))
	return o
}

func jsonObject() *Object {
	o := NewObject()
	o.Set("parse", NewNativeFunc("JSON.parse", func(args []any) (any, error) {
		text := ToString(arg(args, 0))
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			return nil, err
		}
		return goValueToJS(decoded), nil
	}))
	o.Set("stringify", NewNativeFunc("JSON.stringify", func(args []any) (any, error) {
		encoded, err := json.Marshal(jsValueToGo(arg(args, 0)))
		if err != nil {
			return nil, err
		}
		return string(encoded), nil
	}))
	return o
}

func objectBuiltin() *Object {
	o := NewObject()
	o.Set("keys", NewNativeFunc("Object.keys", func(args []any) (any, error) {
		ret := NewArray()
		for _, key := range objectKeysOf(arg(args, 0)) {
			ret.items = append(ret.items, key)
		}
		return ret, nil
	}))
	o.Set("values", NewNativeFunc("Object.values", func(args []any) (any, error) {
		ret := NewArray()
		for _, key := range objectKeysOf(arg(args, 0)) {
			value, _ := Get(arg(args, 0), key)
			ret.items = append(ret.items, value)
		}
		return ret, nil
	}))
	o.Set("entries", NewNativeFunc("Object.entries", func(args []any) (any, error) {
		ret := NewArray()
		for _, key := range objectKeysOf(arg(args, 0)) {
			value, _ := Get(arg(args, 0), key)
			ret.items = append(ret.items, NewArray(key, value))
		}
		return ret, nil
	}))
	o.Set("assign", NewNativeFunc("Object.assign", func(args []any) (any, error) {
		target := arg(args, 0)
		obj, ok := target.(*Object)
		if !ok {
			if m, isMap := target.(map[string]any); isMap {
				for _, src := range args[1:] {
					for _, key := range objectKeysOf(src) {
						val, _ := Get(src, key)
						m[key] = val
					}
				}
				return m, nil
			}
			return nil, &RuntimeError{Msg: "Object.assign target must be an object"}
		}
		for _, src := range args[1:] {
			for _, key := range objectKeysOf(src) {
				val, _ := Get(src, key)
				obj.Set(key, val)
			}
		}
		return obj, nil
	}))
	return o
}

func arrayBuiltin() *Object {
	o := NewObject()
	o.Set("isArray", NewNativeFunc("Array.isArray", func(args []any) (any, error) {
		_, ok := arg(args, 0).(*Array)
		return ok, nil
	}))
	return o
}

func objectKeysOf(value any) []string {
	switch typed := value.(type) {
	case *Object:
		return typed.Keys()
	case *Array:
		keys := make([]string, len(typed.items))
		for i := range typed.items {
			keys[i] = strconv.Itoa(i)
		}
		if typed.props != nil {
			keys = append(keys, typed.props.Keys()...)
		}
		return keys
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return keys
	default:
		return nil
	}
}

func goValueToJS(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		obj := NewObject()
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			obj.Set(key, goValueToJS(typed[key]))
		}
		return obj
	case []any:
		arr := NewArray()
		for _, item := range typed {
			arr.items = append(arr.items, goValueToJS(item))
		}
		return arr
	default:
		return value
	}
}

func jsValueToGo(value any) any {
	switch typed := value.(type) {
	case *Object:
		out := make(map[string]any, typed.Len())
		for _, key := range typed.Keys() {
			item, _ := typed.Get(key)
			out[key] = jsValueToGo(item)
		}
		return out
	case *Array:
		out := make([]any, 0, len(typed.items))
		for _, item := range typed.items {
			out = append(out, jsValueToGo(item))
		}
		return out
	case *Function:
		return nil
	case unresolvedImport:
		return nil
	default:
		return value
	}
}

func arg(args []any, i int) any {
	if i < len(args) {
		return args[i]
	}
	return nil
}

func argNum(args []any, i int) float64 { return ToNumber(arg(args, i)) }

func mathObject() *Object {
	o := NewObject()
	fn := func(name string, impl func(args []any) (any, error)) {
		o.Set(name, NewNativeFunc(name, impl))
	}
	fn("abs", func(args []any) (any, error) { return math.Abs(argNum(args, 0)), nil })
	fn("floor", func(args []any) (any, error) { return math.Floor(argNum(args, 0)), nil })
	fn("ceil", func(args []any) (any, error) { return math.Ceil(argNum(args, 0)), nil })
	fn("round", func(args []any) (any, error) {
		v := argNum(args, 0)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return v, nil
		}
		return math.Floor(v + 0.5), nil
	})
	fn("trunc", func(args []any) (any, error) { return math.Trunc(argNum(args, 0)), nil })
	fn("sqrt", func(args []any) (any, error) { return math.Sqrt(argNum(args, 0)), nil })
	fn("random", func(args []any) (any, error) { return rand.Float64(), nil })
	fn("pow", func(args []any) (any, error) {
		return math.Pow(argNum(args, 0), argNum(args, 1)), nil
	})
	fn("min", func(args []any) (any, error) {
		if len(args) == 0 {
			return math.Inf(1), nil
		}
		m := argNum(args, 0)
		if math.IsNaN(m) {
			return math.NaN(), nil
		}
		for _, a := range args[1:] {
			v := ToNumber(a)
			if math.IsNaN(v) {
				return math.NaN(), nil
			}
			if v < m {
				m = v
			}
		}
		return m, nil
	})
	fn("max", func(args []any) (any, error) {
		if len(args) == 0 {
			return math.Inf(-1), nil
		}
		m := argNum(args, 0)
		if math.IsNaN(m) {
			return math.NaN(), nil
		}
		for _, a := range args[1:] {
			v := ToNumber(a)
			if math.IsNaN(v) {
				return math.NaN(), nil
			}
			if v > m {
				m = v
			}
		}
		return m, nil
	})
	o.Set("PI", math.Pi)
	o.Set("E", math.E)
	return o
}

// arrayMethod returns a bound native method for the array, if one exists.
func arrayMethod(a *Array, name string) (*Function, bool) {
	switch name {
	case "forEach":
		return NewNativeFunc(name, func(args []any) (any, error) {
			cb := arg(args, 0)
			for i := 0; i < a.Len(); i++ {
				if _, err := callValue(cb, []any{a.Index(i), float64(i), a}); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}), true
	case "map":
		return NewNativeFunc(name, func(args []any) (any, error) {
			cb := arg(args, 0)
			out := NewArray()
			for i := 0; i < a.Len(); i++ {
				v, err := callValue(cb, []any{a.Index(i), float64(i), a})
				if err != nil {
					return nil, err
				}
				out.push(v)
			}
			return out, nil
		}), true
	case "filter":
		return NewNativeFunc(name, func(args []any) (any, error) {
			cb := arg(args, 0)
			out := NewArray()
			for i := 0; i < a.Len(); i++ {
				keep, err := callValue(cb, []any{a.Index(i), float64(i), a})
				if err != nil {
					return nil, err
				}
				if Truthy(keep) {
					out.push(a.Index(i))
				}
			}
			return out, nil
		}), true
	case "reduce":
		return NewNativeFunc(name, func(args []any) (any, error) {
			cb := arg(args, 0)
			var acc any
			start := 0
			if len(args) > 1 {
				acc = args[1]
			} else {
				if a.Len() == 0 {
					return nil, errNoInitialValue("reduce")
				}
				acc = a.Index(0)
				start = 1
			}
			for i := start; i < a.Len(); i++ {
				v, err := callValue(cb, []any{acc, a.Index(i), float64(i), a})
				if err != nil {
					return nil, err
				}
				acc = v
			}
			return acc, nil
		}), true
	case "join":
		return NewNativeFunc(name, func(args []any) (any, error) {
			sep := ","
			if len(args) > 0 && args[0] != nil {
				sep = ToString(args[0])
			}
			var b strings.Builder
			for i := 0; i < a.Len(); i++ {
				if i > 0 {
					b.WriteString(sep)
				}
				if v := a.Index(i); v != nil {
					b.WriteString(ToString(v))
				}
			}
			return b.String(), nil
		}), true
	case "indexOf":
		return NewNativeFunc(name, func(args []any) (any, error) {
			target := arg(args, 0)
			for i := 0; i < a.Len(); i++ {
				if strictEqual(a.Index(i), target) {
					return float64(i), nil
				}
			}
			return float64(-1), nil
		}), true
	case "includes":
		return NewNativeFunc(name, func(args []any) (any, error) {
			target := arg(args, 0)
			for i := 0; i < a.Len(); i++ {
				if strictEqual(a.Index(i), target) {
					return true, nil
				}
			}
			return false, nil
		}), true
	case "push":
		return NewNativeFunc(name, func(args []any) (any, error) {
			for _, v := range args {
				a.push(v)
			}
			return float64(a.Len()), nil
		}), true
	case "slice":
		return NewNativeFunc(name, func(args []any) (any, error) {
			start := clampIndex(int(argNum(args, 0)), a.Len())
			end := a.Len()
			if len(args) > 1 && args[1] != nil {
				end = clampIndex(int(argNum(args, 1)), a.Len())
			}
			out := NewArray()
			for i := start; i < end; i++ {
				out.push(a.Index(i))
			}
			return out, nil
		}), true
	case "some":
		return NewNativeFunc(name, func(args []any) (any, error) {
			cb := arg(args, 0)
			for i := 0; i < a.Len(); i++ {
				matched, err := callValue(cb, []any{a.Index(i), float64(i), a})
				if err != nil {
					return nil, err
				}
				if Truthy(matched) {
					return true, nil
				}
			}
			return false, nil
		}), true
	case "every":
		return NewNativeFunc(name, func(args []any) (any, error) {
			cb := arg(args, 0)
			for i := 0; i < a.Len(); i++ {
				matched, err := callValue(cb, []any{a.Index(i), float64(i), a})
				if err != nil {
					return nil, err
				}
				if !Truthy(matched) {
					return false, nil
				}
			}
			return true, nil
		}), true
	case "sort":
		return NewNativeFunc(name, func(args []any) (any, error) {
			cmp := arg(args, 0)
			var sortErr error
			sort.SliceStable(a.items, func(i, j int) bool {
				if sortErr != nil {
					return false
				}
				x, y := a.items[i], a.items[j]
				if x == nil && y == nil {
					return false
				}
				if x == nil {
					return false
				}
				if y == nil {
					return true
				}
				if cmp != nil {
					res, err := callValue(cmp, []any{x, y})
					if err != nil {
						sortErr = err
						return false
					}
					n := ToNumber(res)
					if math.IsNaN(n) {
						return false
					}
					return n < 0
				}
				return ToString(x) < ToString(y)
			})
			if sortErr != nil {
				return nil, sortErr
			}
			return a, nil
		}), true
	}
	return nil, false
}

func clampIndex(i, n int) int {
	if i < 0 {
		i += n
	}
	if i < 0 {
		return 0
	}
	if i > n {
		return n
	}
	return i
}

func errNoInitialValue(method string) error {
	return &RuntimeError{Msg: "reduce of empty array with no initial value"}
}

// stringMethod returns a bound native method for the string, if one exists.
func stringMethod(s, name string) (*Function, bool) {
	runes := []rune(s)
	switch name {
	case "split":
		return NewNativeFunc(name, func(args []any) (any, error) {
			sep := ""
			if len(args) > 0 && args[0] != nil {
				sep = ToString(args[0])
			}
			out := NewArray()
			if sep == "" {
				for _, r := range runes {
					out.push(string(r))
				}
				return out, nil
			}
			for _, part := range strings.Split(s, sep) {
				out.push(part)
			}
			return out, nil
		}), true
	case "includes":
		return NewNativeFunc(name, func(args []any) (any, error) {
			return strings.Contains(s, ToString(arg(args, 0))), nil
		}), true
	case "indexOf":
		return NewNativeFunc(name, func(args []any) (any, error) {
			return float64(strings.Index(s, ToString(arg(args, 0)))), nil
		}), true
	case "slice":
		return NewNativeFunc(name, func(args []any) (any, error) {
			start := clampIndex(int(argNum(args, 0)), len(runes))
			end := len(runes)
			if len(args) > 1 && args[1] != nil {
				end = clampIndex(int(argNum(args, 1)), len(runes))
			}
			if start > end {
				return "", nil
			}
			return string(runes[start:end]), nil
		}), true
	case "trim":
		return NewNativeFunc(name, func(args []any) (any, error) { return strings.TrimSpace(s), nil }), true
	case "toUpperCase":
		return NewNativeFunc(name, func(args []any) (any, error) { return strings.ToUpper(s), nil }), true
	case "toLowerCase":
		return NewNativeFunc(name, func(args []any) (any, error) { return strings.ToLower(s), nil }), true
	case "replace":
		return NewNativeFunc(name, func(args []any) (any, error) {
			return replaceString(s, arg(args, 0), arg(args, 1))
		}), true
	case "toString":
		return NewNativeFunc(name, func(args []any) (any, error) { return s, nil }), true
	}
	return nil, false
}

func replaceString(s string, search, repl any) (string, error) {
	_, replFn := repl.(*Function)
	replNF, isNative := repl.(NativeFunc)
	isFn := replFn || isNative
	if re, ok := search.(*RegExp); ok {
		if isFn {
			var firstErr error
			replaced := false
			out := re.Re.ReplaceAllStringFunc(s, func(match string) string {
				if firstErr != nil || (!re.Global && replaced) {
					return match
				}
				replaced = true
				v, err := callValue(repl, []any{match})
				if err != nil {
					firstErr = err
					return match
				}
				return ToString(v)
			})
			return out, firstErr
		}
		rep := ToString(repl)
		if re.Global {
			return re.Re.ReplaceAllLiteralString(s, rep), nil
		}
		loc := re.Re.FindStringIndex(s)
		if loc == nil {
			return s, nil
		}
		return s[:loc[0]] + rep + s[loc[1]:], nil
	}
	needle := ToString(search)
	if isFn {
		_ = replNF
		idx := strings.Index(s, needle)
		if idx < 0 {
			return s, nil
		}
		v, err := callValue(repl, []any{needle, float64(idx), s})
		if err != nil {
			return "", err
		}
		return s[:idx] + ToString(v) + s[idx+len(needle):], nil
	}
	return strings.Replace(s, needle, ToString(repl), 1), nil
}
