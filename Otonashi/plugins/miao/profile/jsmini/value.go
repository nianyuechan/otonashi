package jsmini

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// RegExp holds a linear-time RE2 compiled JavaScript regular expression literal.
type RegExp struct {
	Pattern string
	Flags   string
	Global  bool
	Re      *regexp.Regexp
}

// NewRegExp compiles a linear-time RE2 regex literal from pattern and JS flags.
func NewRegExp(pattern, flags string) (*RegExp, error) {
	seen := make(map[rune]bool, len(flags))
	var reFlags strings.Builder
	global := false
	for _, f := range flags {
		if seen[f] {
			return nil, fmt.Errorf("duplicate regex flag %q", f)
		}
		seen[f] = true
		switch f {
		case 'g':
			global = true
		case 'i', 'm', 's':
			reFlags.WriteRune(f)
		default:
			return nil, fmt.Errorf("unsupported regex flag %q", f)
		}
	}
	expr := pattern
	if reFlags.Len() > 0 {
		expr = "(?" + reFlags.String() + ")" + pattern
	}
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid regex /%s/%s: %w", pattern, flags, err)
	}
	return &RegExp{Pattern: pattern, Flags: flags, Global: global, Re: compiled}, nil
}

// Object is an ordered JavaScript object. Insertion order is preserved so that
// exported literals round-trip predictably.
type Object struct {
	keys []string
	vals map[string]any
}

// NewObject returns an empty object.
func NewObject() *Object { return &Object{vals: map[string]any{}} }

// Set defines or replaces a property.
func (o *Object) Set(key string, v any) {
	if o.vals == nil {
		o.vals = map[string]any{}
	}
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
}

// Get reads a property and reports whether it exists.
func (o *Object) Get(key string) (any, bool) {
	v, ok := o.vals[key]
	return v, ok
}

// Has reports whether the key exists.
func (o *Object) Has(key string) bool {
	_, ok := o.vals[key]
	return ok
}

// Keys returns the property names in insertion order.
func (o *Object) Keys() []string {
	out := make([]string, len(o.keys))
	copy(out, o.keys)
	return out
}

// Len returns the number of properties.
func (o *Object) Len() int { return len(o.keys) }

// ToMap converts the object into a plain Go map (shallow).
func (o *Object) ToMap() map[string]any {
	out := make(map[string]any, len(o.keys))
	for _, k := range o.keys {
		out[k] = o.vals[k]
	}
	return out
}

const maxDenseArrayIndex = 1 << 20

// Array is a JavaScript array backed by a Go slice, optionally carrying named
// string properties attached at runtime.
type Array struct {
	items []any
	props *Object
}

// NewArray builds an array from Go values.
func NewArray(items ...any) *Array { return &Array{items: items} }

// Len returns the array length.
func (a *Array) Len() int { return len(a.items) }

// Index returns the element at i, or nil when out of range.
func (a *Array) Index(i int) any {
	if i < 0 || i >= len(a.items) {
		return nil
	}
	return a.items[i]
}

// Items exposes the backing slice.
func (a *Array) Items() []any { return a.items }

// SetProp attaches a named property to the array.
func (a *Array) SetProp(key string, v any) {
	if a.props == nil {
		a.props = NewObject()
	}
	a.props.Set(key, v)
}

// Prop reads a named property attached to the array.
func (a *Array) Prop(key string) (any, bool) {
	if a.props == nil {
		return nil, false
	}
	return a.props.Get(key)
}

func (a *Array) set(i int, v any) {
	if i < 0 || i >= maxDenseArrayIndex {
		return
	}
	for len(a.items) <= i {
		a.items = append(a.items, nil)
	}
	a.items[i] = v
}

func (a *Array) push(v any) { a.items = append(a.items, v) }

// NativeFunc is a Go-implemented function callable from JavaScript.
type NativeFunc func(args []any) (any, error)

// Function is a JavaScript function value: either an interpreted closure or a
// native Go function. Functions may also carry properties, matching the
// `dmg.basic(...)` style used by miao calc scripts.
type Function struct {
	def    *funcDef
	env    *Env
	native NativeFunc
	name   string
	props  *Object
}

// NewNativeFunc wraps a Go function so it can be stored in the JavaScript world.
func NewNativeFunc(name string, fn NativeFunc) *Function {
	return &Function{native: fn, name: name}
}

// Name returns the function name, if known.
func (f *Function) Name() string {
	if f == nil {
		return ""
	}
	if f.name != "" {
		return f.name
	}
	if f.def != nil {
		return f.def.name
	}
	return ""
}

// SetProp attaches a property to the function value.
func (f *Function) SetProp(key string, v any) {
	if f.props == nil {
		f.props = NewObject()
	}
	f.props.Set(key, v)
}

// Prop reads a property attached to the function value.
func (f *Function) Prop(key string) (any, bool) {
	if f.props == nil {
		return nil, false
	}
	return f.props.Get(key)
}

// ToNumber converts a JavaScript value to float64. undefined/null both map to
// Go nil and therefore both convert to 0.
func ToNumber(v any) float64 {
	switch n := v.(type) {
	case nil:
		return 0
	case float64:
		return n
	case int:
		return float64(n)
	case bool:
		if n {
			return 1
		}
		return 0
	case string:
		return stringToNumber(n)
	case *Array:
		return stringToNumber(ToString(n))
	}
	return math.NaN()
}

func stringToNumber(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	switch s {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if len(s) > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		if v, err := strconv.ParseUint(s[2:], 16, 64); err == nil {
			return float64(v)
		}
		return math.NaN()
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return v
	}
	return math.NaN()
}

// ToString converts a JavaScript value to its string form.
func ToString(v any) string {
	switch s := v.(type) {
	case nil:
		return "undefined"
	case string:
		return s
	case float64:
		return formatNumber(s)
	case int:
		return formatNumber(float64(s))
	case bool:
		if s {
			return "true"
		}
		return "false"
	case *Array:
		var b strings.Builder
		for i, item := range s.items {
			if i > 0 {
				b.WriteByte(',')
			}
			if item != nil {
				b.WriteString(ToString(item))
			}
		}
		return b.String()
	case *Object:
		return "[object Object]"
	case *Function:
		return "function " + s.Name() + "() { }"
	case *RegExp:
		return "/" + s.Pattern + "/" + s.Flags
	case map[string]any:
		return "[object Object]"
	case []any:
		return ToString(&Array{items: s})
	}
	return fmt.Sprint(v)
}

// formatNumber renders a float the way JavaScript's Number#toString does for
// the ranges these scripts actually produce.
func formatNumber(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	abs := math.Abs(f)
	if abs >= 1e21 || abs < 1e-6 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		return trimExponent(s)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// trimExponent rewrites Go's "1e+21"/"1e-07" into JavaScript's "1e+21"/"1e-7".
func trimExponent(s string) string {
	i := strings.IndexAny(s, "eE")
	if i < 0 {
		return s
	}
	mant, exp := s[:i], s[i+1:]
	sign := ""
	if strings.HasPrefix(exp, "+") || strings.HasPrefix(exp, "-") {
		sign = exp[:1]
		exp = exp[1:]
	}
	exp = strings.TrimLeft(exp, "0")
	if exp == "" {
		exp = "0"
	}
	return mant + "e" + sign + exp
}

// Truthy reports JavaScript truthiness.
func Truthy(v any) bool {
	switch b := v.(type) {
	case nil:
		return false
	case bool:
		return b
	case float64:
		return b != 0 && !math.IsNaN(b)
	case int:
		return b != 0
	case string:
		return b != ""
	}
	return true
}

// keyString converts a property key to its string form.
func keyString(key any) string {
	if s, ok := key.(string); ok {
		return s
	}
	return ToString(key)
}

// Get reads a property from a JavaScript value. Missing properties yield nil
// (JavaScript's undefined) rather than an error; unsupported receivers do
// return an error.
func Get(value any, key any) (any, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case *Object:
		got, _ := v.Get(keyString(key))
		return got, nil
	case map[string]any:
		got, ok := v[keyString(key)]
		if !ok {
			return nil, nil
		}
		return got, nil
	case *Array:
		return arrayGet(v, key)
	case []any:
		return arrayGet(&Array{items: v}, key)
	case string:
		return stringGet(v, key)
	case *Function:
		got, _ := v.Prop(keyString(key))
		return got, nil
	case *RegExp:
		return regexGet(v, keyString(key)), nil
	case unresolvedImport:
		return nil, fmt.Errorf("%s is not provided by globals (cannot read %q)", v.String(), keyString(key))
	case float64, int, bool:
		return nil, nil
	}
	return nil, fmt.Errorf("cannot read property %q of value typed %T", keyString(key), value)
}

func parseArrayIndex(key any) (int, bool) {
	switch k := key.(type) {
	case int:
		return k, k >= 0 && k < maxDenseArrayIndex
	case float64:
		if math.IsNaN(k) || math.IsInf(k, 0) {
			return 0, false
		}
		idx := int(k)
		return idx, float64(idx) == k && idx >= 0 && idx < maxDenseArrayIndex
	default:
		s := keyString(key)
		if s == "" {
			return 0, false
		}
		idx, err := strconv.Atoi(s)
		if err != nil || idx < 0 || idx >= maxDenseArrayIndex || strconv.Itoa(idx) != s {
			return 0, false
		}
		return idx, true
	}
}

func arrayGet(a *Array, key any) (any, error) {
	if idx, ok := parseArrayIndex(key); ok {
		return a.Index(idx), nil
	}
	name := keyString(key)
	if name == "length" {
		return float64(a.Len()), nil
	}
	if prop, ok := a.Prop(name); ok {
		return prop, nil
	}
	if fn, ok := arrayMethod(a, name); ok {
		return fn, nil
	}
	return nil, nil
}

func stringGet(s string, key any) (any, error) {
	runes := []rune(s)
	if idx, ok := parseArrayIndex(key); ok {
		if idx >= len(runes) {
			return nil, nil
		}
		return string(runes[idx]), nil
	}
	name := keyString(key)
	if name == "length" {
		return float64(len(runes)), nil
	}
	if fn, ok := stringMethod(s, name); ok {
		return fn, nil
	}
	return nil, nil
}

// setMember writes a property, creating it when needed.
func setMember(base any, key any, value any) error {
	switch v := base.(type) {
	case nil:
		return fmt.Errorf("cannot set property %q of undefined", keyString(key))
	case *Object:
		v.Set(keyString(key), value)
		return nil
	case map[string]any:
		v[keyString(key)] = value
		return nil
	case *Array:
		if idx, ok := parseArrayIndex(key); ok {
			v.set(idx, value)
			return nil
		}
		name := keyString(key)
		if name == "length" {
			n := ToNumber(value)
			idx := int(n)
			if math.IsNaN(n) || math.IsInf(n, 0) || float64(idx) != n || idx < 0 || idx > maxDenseArrayIndex {
				return fmt.Errorf("invalid array length %v", value)
			}
			for len(v.items) > idx {
				v.items = v.items[:idx]
			}
			for len(v.items) < idx {
				v.items = append(v.items, nil)
			}
			return nil
		}
		v.SetProp(name, value)
		return nil
	case *Function:
		v.SetProp(keyString(key), value)
		return nil
	}
	return fmt.Errorf("cannot set property %q on value typed %T", keyString(key), base)
}

func regexGet(r *RegExp, name string) any {
	switch name {
	case "source":
		return r.Pattern
	case "flags":
		return r.Flags
	case "global":
		return r.Global
	case "test":
		return NewNativeFunc("RegExp.test", func(args []any) (any, error) {
			return r.Re.MatchString(ToString(arg(args, 0))), nil
		})
	}
	return nil
}
