package jsmini

import (
	"math"
	"strings"
	"testing"
)

func mustRun(t *testing.T, src string, globals map[string]any) *Module {
	t.Helper()
	mod, err := RunModule(src, globals)
	if err != nil {
		t.Fatalf("RunModule failed: %v\nsource:\n%s", err, src)
	}
	return mod
}

func exportOf(t *testing.T, mod *Module, name string) any {
	t.Helper()
	v, ok := mod.Exports[name]
	if !ok {
		t.Fatalf("export %q missing (have %v)", name, keysOf(mod.Exports))
	}
	return v
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func exportNum(t *testing.T, mod *Module, name string) float64 {
	t.Helper()
	v := exportOf(t, mod, name)
	n, ok := v.(float64)
	if !ok {
		t.Fatalf("export %q is %T, want float64", name, v)
	}
	return n
}

func exportStr(t *testing.T, mod *Module, name string) string {
	t.Helper()
	v := exportOf(t, mod, name)
	s, ok := v.(string)
	if !ok {
		t.Fatalf("export %q is %T, want string", name, v)
	}
	return s
}

func wantNum(t *testing.T, mod *Module, name string, want float64) {
	t.Helper()
	got := exportNum(t, mod, name)
	if math.Abs(got-want) > 1e-12 {
		t.Fatalf("export %q = %v, want %v", name, got, want)
	}
}

func wantStr(t *testing.T, mod *Module, name, want string) {
	t.Helper()
	if got := exportStr(t, mod, name); got != want {
		t.Fatalf("export %q = %q, want %q", name, got, want)
	}
}

// TestNumberSemantics covers JavaScript numeric behaviour: float division,
// IEEE-754 addition, integer-valued results and exponentiation.
func TestNumberSemantics(t *testing.T) {
	mod := mustRun(t, `
const a = 1 / 3
export const third = a
export const floatSum = 0.1 + 0.2
export const intDiv = 6 / 2
export const remainder = 7 % 3
export const power = 2 ** 10
export const negative = -5
export const unaryPlus = +'42'
`, nil)

	wantNum(t, mod, "third", 1.0/3.0)
	wantNum(t, mod, "floatSum", 0.1+0.2)
	wantNum(t, mod, "intDiv", 3)
	wantNum(t, mod, "remainder", 1)
	wantNum(t, mod, "power", 1024)
	wantNum(t, mod, "negative", -5)
	wantNum(t, mod, "unaryPlus", 42)

	if got := ToString(exportOf(t, mod, "intDiv")); got != "3" {
		t.Fatalf("ToString(6/2) = %q, want \"3\"", got)
	}
	if got := ToString(exportOf(t, mod, "floatSum")); got != "0.30000000000000004" {
		t.Fatalf("ToString(0.1+0.2) = %q", got)
	}
}

func TestStringConcatenation(t *testing.T) {
	mod := mustRun(t, `
export const leftToRight = 'a' + 1 + 2
export const numericFirst = 1 + 2 + 'a'
export const escaped = 'it\'s \"ok\"'
`, nil)
	wantStr(t, mod, "leftToRight", "a12")
	wantStr(t, mod, "numericFirst", "3a")
	wantStr(t, mod, "escaped", `it's "ok"`)
}

func TestTemplateLiterals(t *testing.T) {
	mod := mustRun(t, "const x = 12.5\nexport const pct = `率 ${x}%`\n"+
		"export const nested = `${1 + 2}-${`in${3}`}`\nexport const multiline = `a\nb`\n", nil)
	wantStr(t, mod, "pct", "率 12.5%")
	wantStr(t, mod, "nested", "3-in3")
	wantStr(t, mod, "multiline", "a\nb")
}

func TestMathBuiltins(t *testing.T) {
	mod := mustRun(t, `
export const min = Math.min(3, 1, 2)
export const max = Math.max(3, 1, 2)
export const floor = Math.floor(2.7)
export const ceil = Math.ceil(2.1)
export const roundHalf = Math.round(-0.5)
export const roundUp = Math.round(2.5)
export const abs = Math.abs(-3)
export const pow = Math.pow(2, 3)
export const trunc = Math.trunc(2.9)
export const pi = Math.PI
`, nil)
	wantNum(t, mod, "min", 1)
	wantNum(t, mod, "max", 3)
	wantNum(t, mod, "floor", 2)
	wantNum(t, mod, "ceil", 3)
	wantNum(t, mod, "roundHalf", 0)
	wantNum(t, mod, "roundUp", 3)
	wantNum(t, mod, "abs", 3)
	wantNum(t, mod, "pow", 8)
	wantNum(t, mod, "trunc", 2)
	wantNum(t, mod, "pi", math.Pi)
}

// TestArrowDestructuringParameters feeds a Go map through a destructured
// parameter object and a nested Chinese property key.
func TestArrowDestructuringParameters(t *testing.T) {
	mod := mustRun(t, `
export const pick = ({ talent, attr }) => talent.a['重击伤害'] * attr.hp
export const first = ({ talent }, dmg) => dmg(talent.a['一段伤害'])
`, nil)
	props := map[string]any{
		"talent": map[string]any{
			"a": map[string]any{"重击伤害": 2.5, "一段伤害": 100.0},
		},
		"attr": map[string]any{"hp": 4.0},
	}
	got, err := Call(exportOf(t, mod, "pick"), props, nil)
	if err != nil {
		t.Fatalf("Call pick: %v", err)
	}
	if got != 10.0 {
		t.Fatalf("pick = %v, want 10", got)
	}

	double := NewNativeFunc("dmg", func(args []any) (any, error) {
		return ToNumber(arg(args, 0)) * 2, nil
	})
	got, err = Call(exportOf(t, mod, "first"), props, double)
	if err != nil {
		t.Fatalf("Call first: %v", err)
	}
	if got != 200.0 {
		t.Fatalf("first = %v, want 200", got)
	}
}

// TestClosureOverModuleConst checks that arrow functions capture module scope.
func TestClosureOverModuleConst(t *testing.T) {
	mod := mustRun(t, `
const base = 100
const scale = (v) => v * base
export const add = (v) => scale(v) + base
`, nil)
	got, err := Call(exportOf(t, mod, "add"), 2.0)
	if err != nil {
		t.Fatalf("Call add: %v", err)
	}
	if got != 300.0 {
		t.Fatalf("add(2) = %v, want 300", got)
	}
}

func TestIfElseAndReturn(t *testing.T) {
	mod := mustRun(t, `
export const grade = (n) => {
  const limit = 10
  if (n > limit) {
    return 'high'
  } else if (n === limit) {
    return 'equal'
  }
  return 'low'
}
export const sign = (n) => n > 0 ? 1 : (n < 0 ? -1 : 0)
`, nil)
	cases := map[float64]string{11: "high", 10: "equal", -1: "low"}
	for input, want := range cases {
		got, err := Call(exportOf(t, mod, "grade"), input)
		if err != nil {
			t.Fatalf("Call grade(%v): %v", input, err)
		}
		if got != want {
			t.Fatalf("grade(%v) = %v, want %v", input, got, want)
		}
	}
	got, err := Call(exportOf(t, mod, "sign"), -3.0)
	if err != nil {
		t.Fatalf("Call sign: %v", err)
	}
	if got != -1.0 {
		t.Fatalf("sign(-3) = %v", got)
	}
}

func TestArrayForEachMapFilterReduce(t *testing.T) {
	mod := mustRun(t, `
const items = [1, 2, 3]
let total = 0
items.forEach((v) => { total += v })
export const sum = total
export const doubled = items.map((v) => v * 2)
export const big = items.filter((v) => v > 1)
export const reduced = items.reduce((acc, v) => acc + v, 10)
export const joined = items.join('-')
export const length = items.length
`, nil)
	wantNum(t, mod, "sum", 6)
	wantNum(t, mod, "reduced", 16)
	wantStr(t, mod, "joined", "1-2-3")
	wantNum(t, mod, "length", 3)
	doubled := exportOf(t, mod, "doubled").(*Array)
	if doubled.Len() != 3 || doubled.Index(2) != 6.0 {
		t.Fatalf("doubled = %v", doubled.Items())
	}
	big := exportOf(t, mod, "big").(*Array)
	if big.Len() != 2 || big.Index(0) != 2.0 {
		t.Fatalf("big = %v", big.Items())
	}
}

// TestLogicalOperatorValues checks that && and || return operands, not booleans.
func TestLogicalOperatorValues(t *testing.T) {
	mod := mustRun(t, `
export const fallback = 0 || 'fb'
export const passthrough = 'v' && 42
export const nullish = null || 7
export const shortCircuit = 0 && 99
export const ternary = 1 > 0 ? 'yes' : 'no'
`, nil)
	wantStr(t, mod, "fallback", "fb")
	wantNum(t, mod, "passthrough", 42)
	wantNum(t, mod, "nullish", 7)
	wantNum(t, mod, "shortCircuit", 0)
	wantStr(t, mod, "ternary", "yes")
}

func TestObjectAndArrayLiterals(t *testing.T) {
	mod := mustRun(t, `
export const details = [{
  title: '半血开E重击',
  'sort': 9,
  data: { dmg: 33, list: [1, 2, { deep: true }] }
}, {
  title: 'T2',
  data: [0]
}]
export const defDmgIdx = 1
`, nil)
	arr, ok := exportOf(t, mod, "details").(*Array)
	if !ok {
		t.Fatalf("details is %T", exportOf(t, mod, "details"))
	}
	if arr.Len() != 2 {
		t.Fatalf("details length = %d", arr.Len())
	}
	first, ok := arr.Index(0).(*Object)
	if !ok {
		t.Fatalf("details[0] is %T", arr.Index(0))
	}
	if title, _ := Get(first, "title"); title != "半血开E重击" {
		t.Fatalf("details[0].title = %v", title)
	}
	if sortv, _ := Get(first, "sort"); sortv != 9.0 {
		t.Fatalf("details[0].sort = %v", sortv)
	}
	data, _ := Get(first, "data")
	if dmg, _ := Get(data, "dmg"); dmg != 33.0 {
		t.Fatalf("details[0].data.dmg = %v", dmg)
	}
	list, _ := Get(data, "list")
	if n, _ := Get(list, "length"); n != 3.0 {
		t.Fatalf("list.length = %v", n)
	}
	deep, _ := Get(list, 2.0)
	if v, _ := Get(deep, "deep"); v != true {
		t.Fatalf("list[2].deep = %v", v)
	}
	wantNum(t, mod, "defDmgIdx", 1)
}

func TestUnaryAndComparison(t *testing.T) {
	mod := mustRun(t, `
export const notTrue = !true
export const notZero = !0
export const notStr = !''
export const strictNum = 1 === 1
export const strictMixed = 1 === '1'
export const notEqual = 2 !== 3
export const lte = 2 <= 2
export const gt = 3 > 2
export const strcmp = 'b' > 'a'
`, nil)
	for _, name := range []string{"notTrue", "strictMixed"} {
		if v := exportOf(t, mod, name); v != false {
			t.Fatalf("%s = %v, want false", name, v)
		}
	}
	for _, name := range []string{"notZero", "notStr", "strictNum", "notEqual", "lte", "gt", "strcmp"} {
		if v := exportOf(t, mod, name); v != true {
			t.Fatalf("%s = %v, want true", name, v)
		}
	}
}

func TestForLoopAndIncrement(t *testing.T) {
	mod := mustRun(t, `
export const sumTo = (n) => {
  let total = 0
  for (let i = 1; i <= n; i++) {
    total += i
  }
  return total
}
export const postIncrement = () => {
  let i = 0
  const before = i++
  return before * 10 + i
}
export const preDecrement = () => {
  let i = 5
  return --i
}
`, nil)
	got, err := Call(exportOf(t, mod, "sumTo"), 4.0)
	if err != nil {
		t.Fatalf("Call sumTo: %v", err)
	}
	if got != 10.0 {
		t.Fatalf("sumTo(4) = %v", got)
	}
	got, err = Call(exportOf(t, mod, "postIncrement"))
	if err != nil {
		t.Fatalf("Call postIncrement: %v", err)
	}
	if got != 1.0 {
		t.Fatalf("postIncrement() = %v, want 1", got)
	}
	got, err = Call(exportOf(t, mod, "preDecrement"))
	if err != nil {
		t.Fatalf("Call preDecrement: %v", err)
	}
	if got != 4.0 {
		t.Fatalf("preDecrement() = %v", got)
	}
}

// TestRestParametersAndSpreadCall verifies rest parameters gather extra args.
func TestRestParameters(t *testing.T) {
	mod := mustRun(t, `
const addDmg = (...items) => {
  return items.reduce((ret, item) => {
    ret.dmg += item.dmg || 0
    return ret
  }, { dmg: 0 })
}
export const total = addDmg({ dmg: 2 }, { dmg: 3 }, {}).dmg
`, nil)
	wantNum(t, mod, "total", 5)
}

func TestGetSurface(t *testing.T) {
	mod := mustRun(t, `
export const arr = [10, 20, 30]
export const obj = { a: 1, b: { c: 2 } }
export const text = '音无'
`, nil)
	arr := exportOf(t, mod, "arr")
	if n, err := Get(arr, "length"); err != nil || n != 3.0 {
		t.Fatalf("Get(arr, length) = %v, %v", n, err)
	}
	if v, err := Get(arr, 1.0); err != nil || v != 20.0 {
		t.Fatalf("Get(arr, 1) = %v, %v", v, err)
	}
	obj := exportOf(t, mod, "obj")
	if v, err := Get(obj, "a"); err != nil || v != 1.0 {
		t.Fatalf("Get(obj, a) = %v, %v", v, err)
	}
	inner, err := Get(obj, "b")
	if err != nil {
		t.Fatalf("Get(obj, b): %v", err)
	}
	if v, err := Get(inner, "c"); err != nil || v != 2.0 {
		t.Fatalf("Get(obj.b, c) = %v, %v", v, err)
	}
	if v, err := Get("音无", "length"); err != nil || v != 2.0 {
		t.Fatalf("Get(string, length) = %v, %v", v, err)
	}
	if v, err := Get(map[string]any{"k": "v"}, "k"); err != nil || v != "v" {
		t.Fatalf("Get(map, k) = %v, %v", v, err)
	}
	if v, err := Get(arr, "missing"); err != nil || v != nil {
		t.Fatalf("Get missing = %v, %v", v, err)
	}
}

func TestConversionHelpers(t *testing.T) {
	if got := ToNumber("12.5"); got != 12.5 {
		t.Fatalf("ToNumber(\"12.5\") = %v", got)
	}
	if got := ToNumber(""); got != 0 {
		t.Fatalf("ToNumber(\"\") = %v", got)
	}
	if got := ToNumber(nil); got != 0 {
		t.Fatalf("ToNumber(nil) = %v", got)
	}
	if got := ToNumber(true); got != 1 {
		t.Fatalf("ToNumber(true) = %v", got)
	}
	if got := ToString(3.0); got != "3" {
		t.Fatalf("ToString(3) = %q", got)
	}
	if got := ToString(true); got != "true" {
		t.Fatalf("ToString(true) = %q", got)
	}
	if got := ToString(nil); got != "undefined" {
		t.Fatalf("ToString(nil) = %q", got)
	}
	for _, v := range []any{nil, false, 0.0, math.NaN(), ""} {
		if Truthy(v) {
			t.Fatalf("Truthy(%#v) = true", v)
		}
	}
	for _, v := range []any{true, 1.0, "0", NewObject()} {
		if !Truthy(v) {
			t.Fatalf("Truthy(%#v) = false", v)
		}
	}
}

func TestSyntaxErrorReportsPosition(t *testing.T) {
	_, err := RunModule("export const a = (1 + 2\n", nil)
	if err == nil {
		t.Fatal("expected a syntax error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "2:1:") {
		t.Fatalf("error %q does not carry line:col 2:1", msg)
	}
	if !strings.Contains(msg, "end of input") {
		t.Fatalf("error %q does not report the offending token", msg)
	}

	_, err = RunModule("export const a = 1 @ 2", nil)
	if err == nil || !strings.Contains(err.Error(), "unexpected character") {
		t.Fatalf("unexpected-character error = %v", err)
	}
}

func TestRuntimeErrorReportsPosition(t *testing.T) {
	mod := mustRun(t, "export const f = () => {\n  return missing()\n}\n", nil)
	_, err := Call(exportOf(t, mod, "f"))
	if err == nil {
		t.Fatal("expected a runtime error")
	}
	if !strings.Contains(err.Error(), "missing is not defined") {
		t.Fatalf("error = %q", err)
	}
	if !strings.Contains(err.Error(), "2:10:") {
		t.Fatalf("error %q does not carry line:col", err)
	}
}

// TestImportDeclarationsAreStripped documents the module policy: imports are
// not resolved, bindings come from globals, unresolved names stay undefined.
func TestImportDeclarationsAreStripped(t *testing.T) {
	mod := mustRun(t, "import { Format } from '#miao'\nimport lodash from 'lodash'\nexport const ok = 1\n", nil)
	wantNum(t, mod, "ok", 1)
	if v := exportOf(t, mod, "ok"); v == nil {
		t.Fatal("module did not evaluate")
	}

	globals := map[string]any{
		"#miao":  map[string]any{"Format": "FMT"},
		"lodash": map[string]any{"tag": "lodash"},
	}
	mod = mustRun(t, "import { Format } from '#miao'\nimport lodash from 'lodash'\nexport const fmt = Format\nexport const lib = lodash.tag\n", globals)
	wantStr(t, mod, "fmt", "FMT")
	wantStr(t, mod, "lib", "lodash")

	// Using an unresolved import fails at the access site, naming the module.
	mod = mustRun(t, "import { Format } from '#miao'\nexport const f = () => Format.percent(1)\n", nil)
	_, err := Call(exportOf(t, mod, "f"))
	if err == nil || !strings.Contains(err.Error(), `unresolved import from "#miao"`) {
		t.Fatalf("unresolved import error = %v", err)
	}
}

func TestExportDefault(t *testing.T) {
	mod := mustRun(t, "export default 42\n", nil)
	if v := exportOf(t, mod, "default"); v != 42.0 {
		t.Fatalf("default export = %v", v)
	}
}

func TestJSONObjectAndArrayBuiltins(t *testing.T) {
	mod := mustRun(t, `export const parsed = JSON.parse('{"a":1,"b":[true,null]}')
export const keys = Object.keys(parsed)
export const values = Object.values(parsed)
export const entries = Object.entries(parsed)
export const isArray = Array.isArray(parsed.b)
export const isObject = Array.isArray(parsed)
export const text = JSON.stringify(parsed)
`, nil)
	keys := exportOf(t, mod, "keys").(*Array).Items()
	if len(keys) != 2 || keys[0] != "a" || keys[1] != "b" {
		t.Fatalf("Object.keys = %#v", keys)
	}
	values := exportOf(t, mod, "values").(*Array).Items()
	if len(values) != 2 || values[0] != 1.0 {
		t.Fatalf("Object.values = %#v", values)
	}
	entries := exportOf(t, mod, "entries").(*Array).Items()
	if len(entries) != 2 || len(entries[0].(*Array).Items()) != 2 {
		t.Fatalf("Object.entries = %#v", entries)
	}
	if exportOf(t, mod, "isArray") != true || exportOf(t, mod, "isObject") != false {
		t.Fatalf("Array.isArray = %v / %v", exportOf(t, mod, "isArray"), exportOf(t, mod, "isObject"))
	}
	if got := exportOf(t, mod, "text"); got != `{"a":1,"b":[true,null]}` {
		t.Fatalf("JSON.stringify = %v", got)
	}
}

func TestExportListBindings(t *testing.T) {
	mod := mustRun(t, "const a = 1\nconst b = 2\nexport { a, b as c }\n", nil)
	wantNum(t, mod, "a", 1)
	wantNum(t, mod, "c", 2)
	if _, ok := mod.Exports["b"]; ok {
		t.Fatal("export alias leaked the local name")
	}
}

// TestNativeFuncWithProperties mirrors the dmg helper shape used by calc.js:
// a callable value that also exposes methods.
func TestNativeFuncWithProperties(t *testing.T) {
	helper := NewNativeFunc("dmg", func(args []any) (any, error) {
		out := NewObject()
		out.Set("dmg", ToNumber(arg(args, 0)))
		return out, nil
	})
	helper.SetProp("basic", NewNativeFunc("basic", func(args []any) (any, error) {
		out := NewObject()
		out.Set("dmg", ToNumber(arg(args, 0))*3)
		return out, nil
	}))

	mod := mustRun(t, `
export const direct = (dmg) => dmg(10).dmg
export const viaProp = (dmg) => dmg.basic(10).dmg
`, nil)
	got, err := Call(exportOf(t, mod, "direct"), helper)
	if err != nil {
		t.Fatalf("Call direct: %v", err)
	}
	if got != 10.0 {
		t.Fatalf("direct = %v", got)
	}
	got, err = Call(exportOf(t, mod, "viaProp"), helper)
	if err != nil {
		t.Fatalf("Call viaProp: %v", err)
	}
	if got != 30.0 {
		t.Fatalf("viaProp = %v", got)
	}
}

// TestParseOnceEvaluateMany covers the AST reuse path used for caching.
func TestParseOnceEvaluateMany(t *testing.T) {
	prog, err := Parse("export const value = (n) => n * 2\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for i := range 3 {
		mod, err := prog.Run(nil)
		if err != nil {
			t.Fatalf("Run #%d: %v", i, err)
		}
		got, err := Call(mod.Exports["value"], float64(i))
		if err != nil {
			t.Fatalf("Call #%d: %v", i, err)
		}
		if got != float64(i)*2 {
			t.Fatalf("Call #%d = %v", i, got)
		}
	}
}

func TestOptionalChainingAndNullishCoalescing(t *testing.T) {
	mod := mustRun(t, `
const src = {
  zero: 0,
  empty: '',
  flag: false,
  nested: { a: { name: '普攻' }, fn: (x) => x + 1 },
  arr: [42]
}
const missing = null
export const a = src.nested?.a.name
export const b = src.absent?.a.name
export const c = missing?.[0] ?? 60
export const d = src.arr?.[0] ?? 60
export const e = src.zero ?? 99
export const f = src.empty ?? 'fallback'
export const g = src.flag ?? true
export const h = src.nested.fn?.(9)
export const i = src.nested.missingFn?.(9) ?? -1
export const tern = true ? .5 : 1
`, nil)
	wantStr(t, mod, "a", "普攻")
	if v := exportOf(t, mod, "b"); v != nil {
		t.Fatalf("short-circuited optional chain = %#v, want nil", v)
	}
	wantNum(t, mod, "c", 60)
	wantNum(t, mod, "d", 42)
	wantNum(t, mod, "e", 0)
	wantStr(t, mod, "f", "")
	if v := exportOf(t, mod, "g"); v != false {
		t.Fatalf("false ?? true = %#v, want false", v)
	}
	wantNum(t, mod, "h", 10)
	wantNum(t, mod, "i", -1)
	wantNum(t, mod, "tern", 0.5)

	// Parentheses terminate the optional chain just like ECMAScript.
	mod = mustRun(t, `
const missing = null
export const fn = () => (missing?.a).name
`, nil)
	if _, err := Call(exportOf(t, mod, "fn")); err == nil {
		t.Fatal("accessing property on parenthesized optional result unexpectedly succeeded")
	}
}

func TestFuncHoistingTryCatchForInSwitchSpreadRegexAndObjectAssign(t *testing.T) {
	mod := mustRun(t, `
export const early = greet('go')
function greet(s) { return 'hi:' + s }

let log = []
try {
  log.push(boom.missing)
} catch (err) {
  log.push('caught:' + typeof err)
} finally {
  log.push('finally')
}
export const tryLog = log.join(',')

// Control-flow signals must unwind through try without triggering catch.
export function returnFromTry() {
  let fin = false
  try {
    return fin ? 'bad' : 'ok'
  } catch (e) {
    return 'caught'
  } finally {
    fin = true
  }
}

const bag = { a: 1, b: false, c: { k: 2 } }
const keys = []
for (const key in bag) {
  if (typeof bag[key] !== 'object') continue
  keys.push(key)
}
export const objKeys = keys.join(',')

let out = []
for (let i = 0; i < 4; i++) {
  switch (i) {
  case 0:
    out.push('z')
    break
  case 1:
    continue
  case 2:
    out.push('fall')
  default:
    out.push('d' + i)
  }
}
export const switchOut = out.join(',')

const arr1 = [1, 2]
export const arrSpread = [...arr1, 3].join('-')
const base = { x: 1, y: 2 }
export const objMerged = Object.assign({}, { ...base, y: 9 }, { z: 3 })
export const replacedStr = '普通攻击·重击'.replace('普通攻击·', '')
export const replacedRe = '队友武器A，队友武器B'.replace(/队友武器/g, '夜兰武器')
export const divided = 20 / 4 / 2
`, nil)
	wantStr(t, mod, "early", "hi:go")
	wantStr(t, mod, "tryLog", "caught:object,finally")
	ret, err := Call(exportOf(t, mod, "returnFromTry"))
	if err != nil || ret != "ok" {
		t.Fatalf("returnFromTry = %#v, %v", ret, err)
	}
	wantStr(t, mod, "objKeys", "c")
	wantStr(t, mod, "switchOut", "z,fall,d2,d3")
	wantStr(t, mod, "arrSpread", "1-2-3")
	merged := exportOf(t, mod, "objMerged").(*Object)
	if v, _ := merged.Get("x"); v != 1.0 {
		t.Fatalf("merged.x = %#v", v)
	}
	if v, _ := merged.Get("y"); v != 9.0 {
		t.Fatalf("merged.y = %#v", v)
	}
	if v, _ := merged.Get("z"); v != 3.0 {
		t.Fatalf("merged.z = %#v", v)
	}
	wantStr(t, mod, "replacedStr", "重击")
	wantStr(t, mod, "replacedRe", "夜兰武器A，夜兰武器B")
	wantNum(t, mod, "divided", 2.5)
}

func TestDefaultExportBindingPrefersExplicitDefault(t *testing.T) {
	globals := map[string]any{
		"./explicit.js": map[string]any{"default": "EXP", "other": 1},
		"./ns.js":       map[string]any{"tag": "NS"},
	}
	mod := mustRun(t, `
import d from './explicit.js'
import n from './ns.js'
export const gotD = d
export const gotN = n.tag
`, globals)
	wantStr(t, mod, "gotD", "EXP")
	wantStr(t, mod, "gotN", "NS")
}

func TestArrayNamedPropertiesAndIndexBounds(t *testing.T) {
	mod := mustRun(t, `
const arr = ['first', 'second']
arr.TeamBuff_Ayaka = 'ok'
arr[NaN] = 'nanProp'
arr[-1] = 'negProp'
arr[''] = 'emptyProp'
arr[undefined] = 'undefProp'
arr['2'] = 'third'

const keys = []
for (const k in arr) {
  keys.push(k)
}

export const first = arr['0']
export const third = arr[2]
export const length = arr.length
export const extra = arr.TeamBuff_Ayaka
export const nanVal = arr[NaN]
export const negVal = arr[-1]
export const emptyVal = arr['']
export const undefVal = arr[undefined]
export const joinedKeys = keys.join(',')
export const objKeys = Object.keys(arr).join(',')
export const strIdx = 'abc'['0']
export const strNaN = 'abc'[NaN]
`, nil)
	wantStr(t, mod, "first", "first")
	wantStr(t, mod, "third", "third")
	wantNum(t, mod, "length", 3)
	wantStr(t, mod, "extra", "ok")
	wantStr(t, mod, "nanVal", "nanProp")
	wantStr(t, mod, "negVal", "negProp")
	wantStr(t, mod, "emptyVal", "emptyProp")
	wantStr(t, mod, "undefVal", "undefProp")
	wantStr(t, mod, "joinedKeys", "0,1,2,TeamBuff_Ayaka,NaN,-1,,undefined")
	wantStr(t, mod, "objKeys", "0,1,2,TeamBuff_Ayaka,NaN,-1,,undefined")
	wantStr(t, mod, "strIdx", "a")
	if v := exportOf(t, mod, "strNaN"); v != nil {
		t.Fatalf("strNaN = %#v, want nil", v)
	}
}

func TestArraySomeEverySortAndMathRandom(t *testing.T) {
	mod := mustRun(t, `
const nums = [10, 2, 1]
const sortedNums = [...nums].sort((a, b) => a - b)
const lex = [10, 2, undefined, 1].sort()
const r = Math.random()

export const hasBig = nums.some(x => x > 5)
export const hasHuge = nums.some(x => x > 100)
export const allPos = nums.every(x => x > 0)
export const allBig = nums.every(x => x > 5)
export const sortedJoined = sortedNums.join(',')
export const lexJoined = lex.map(v => v === undefined ? 'u' : v).join(',')
export const randInRange = r >= 0 && r < 1
`, nil)
	if v := exportOf(t, mod, "hasBig"); v != true {
		t.Fatalf("hasBig = %#v", v)
	}
	if v := exportOf(t, mod, "hasHuge"); v != false {
		t.Fatalf("hasHuge = %#v", v)
	}
	if v := exportOf(t, mod, "allPos"); v != true {
		t.Fatalf("allPos = %#v", v)
	}
	if v := exportOf(t, mod, "allBig"); v != false {
		t.Fatalf("allBig = %#v", v)
	}
	wantStr(t, mod, "sortedJoined", "1,2,10")
	wantStr(t, mod, "lexJoined", "1,10,2,u")
	if v := exportOf(t, mod, "randInRange"); v != true {
		t.Fatalf("randInRange = %#v", v)
	}
}
