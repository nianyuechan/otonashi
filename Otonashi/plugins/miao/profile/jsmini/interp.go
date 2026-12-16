package jsmini

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// RuntimeError reports an evaluation failure with its source position.
type RuntimeError struct {
	Line int
	Col  int
	Msg  string
}

func (e *RuntimeError) Error() string { return fmt.Sprintf("%d:%d: %s", e.Line, e.Col, e.Msg) }

func rtErr(pos position, format string, args ...any) error {
	return &RuntimeError{Line: pos.line, Col: pos.col, Msg: fmt.Sprintf(format, args...)}
}

// Env is a lexical scope chain.
type Env struct {
	vars   map[string]any
	parent *Env
}

func newEnv(parent *Env) *Env {
	return &Env{vars: make(map[string]any, 8), parent: parent}
}

func (e *Env) lookup(name string) (any, bool) {
	for s := e; s != nil; s = s.parent {
		if v, ok := s.vars[name]; ok {
			return v, true
		}
	}
	return nil, false
}

func (e *Env) declare(name string, v any) { e.vars[name] = v }

func (e *Env) assign(name string, v any) bool {
	for s := e; s != nil; s = s.parent {
		if _, ok := s.vars[name]; ok {
			s.vars[name] = v
			return true
		}
	}
	return false
}

// Control-flow signals are carried as errors so statement execution can unwind
// without special-casing return values everywhere.
type returnSignal struct{ value any }

func (r *returnSignal) Error() string { return "return statement outside function" }

type breakSignal struct{}

func (breakSignal) Error() string { return "break statement outside loop" }

type continueSignal struct{}

func (continueSignal) Error() string { return "continue statement outside loop" }

var errOptionalChain = errors.New("optional chain short-circuit")

func isControlFlowSignal(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errOptionalChain) {
		return true
	}
	var ret *returnSignal
	var brk breakSignal
	var cont continueSignal
	return errors.As(err, &ret) || errors.As(err, &brk) || errors.As(err, &cont)
}

func hoistFuncs(env *Env, body []stmt) {
	for _, s := range body {
		if fn, ok := s.(funcDeclStmt); ok && fn.def != nil && fn.def.name != "" {
			env.declare(fn.def.name, &Function{def: fn.def, env: env, name: fn.def.name})
		}
	}
}

// Run evaluates a parsed module and returns its exported bindings.
//
// Import declarations are stripped: this interpreter has no module resolver.
// Imported bindings are taken from globals by their local name, or from the
// value globals holds for the module specifier; bindings that cannot be
// resolved stay undefined and only fail if the script actually uses them.
func (p *Program) Run(globals map[string]any) (*Module, error) {
	env := newEnv(newGlobalEnv(globals))
	mod := &Module{Exports: make(map[string]any, 8)}
	hoistFuncs(env, p.body)
	for _, s := range p.body {
		switch st := s.(type) {
		case emptyStmt, funcDeclStmt:
		case importStmt:
			bindImport(env, st, globals)
		case varStmt:
			if err := execVarStmt(env, st); err != nil {
				return nil, err
			}
			if st.exported {
				for _, d := range st.decls {
					for _, name := range patternNames(d.pat) {
						if v, ok := env.lookup(name); ok {
							mod.Exports[name] = v
						}
					}
				}
			}
		case exportDefaultStmt:
			v, err := eval(env, st.x)
			if err != nil {
				return nil, err
			}
			mod.Exports["default"] = v
		case exportListStmt:
			for _, item := range st.items {
				if v, ok := env.lookup(item.local); ok {
					mod.Exports[item.name] = v
				}
			}
		default:
			if err := execStmt(env, s); err != nil {
				return nil, err
			}
		}
	}
	return mod, nil
}

// unresolvedImport marks an imported binding that no globals entry could
// satisfy. Keeping it as a value (instead of nil) lets the interpreter point at
// the import when the script finally uses it.
type unresolvedImport struct {
	local string
	spec  string
}

func (u unresolvedImport) String() string {
	return u.local + " (unresolved import from " + strconv.Quote(u.spec) + ")"
}

func bindImport(env *Env, st importStmt, globals map[string]any) {
	mod, hasMod := globals[st.spec]
	for _, b := range st.bindings {
		if hasMod {
			switch b.name {
			case "*":
				env.declare(b.local, mod)
				continue
			case "default":
				if obj, ok := mod.(*Object); ok && obj.Has("default") {
					defVal, _ := obj.Get("default")
					env.declare(b.local, defVal)
					continue
				}
				if m, ok := mod.(map[string]any); ok {
					if defVal, exists := m["default"]; exists {
						env.declare(b.local, defVal)
						continue
					}
				}
				env.declare(b.local, mod)
				continue
			}
			if v, err := Get(mod, b.name); err == nil {
				env.declare(b.local, v)
				continue
			}
		}
		if v, ok := globals[b.local]; ok {
			env.declare(b.local, v)
			continue
		}
		env.declare(b.local, unresolvedImport{local: b.local, spec: st.spec})
	}
}

func execStmts(env *Env, body []stmt) error {
	hoistFuncs(env, body)
	for _, s := range body {
		if _, ok := s.(funcDeclStmt); ok {
			continue
		}
		if err := execStmt(env, s); err != nil {
			return err
		}
	}
	return nil
}

func execStmt(env *Env, s stmt) error {
	switch st := s.(type) {
	case nil, emptyStmt:
		return nil
	case funcDeclStmt:
		if st.def != nil && st.def.name != "" {
			env.declare(st.def.name, &Function{def: st.def, env: env, name: st.def.name})
		}
		return nil
	case varStmt:
		return execVarStmt(env, st)
	case exprStmt:
		_, err := eval(env, st.x)
		return err
	case blockStmt:
		return execStmts(newEnv(env), st.body)
	case returnStmt:
		var v any
		if st.arg != nil {
			val, err := eval(env, st.arg)
			if err != nil {
				return err
			}
			v = val
		}
		return &returnSignal{value: v}
	case breakStmt:
		return breakSignal{}
	case continueStmt:
		return continueSignal{}
	case ifStmt:
		test, err := eval(env, st.test)
		if err != nil {
			return err
		}
		if Truthy(test) {
			return execStmt(env, st.cons)
		}
		if st.alt != nil {
			return execStmt(env, st.alt)
		}
		return nil
	case forStmt:
		return execFor(env, st)
	case forInStmt:
		return execForIn(env, st)
	case tryStmt:
		return execTry(env, st)
	case switchStmt:
		return execSwitch(env, st)
	case importStmt:
		return rtErr(st.pos, "import declarations are only allowed at the top level")
	case exportDefaultStmt:
		return rtErr(st.pos, "export declarations are only allowed at the top level")
	}
	return rtErr(position{}, "unsupported statement %T", s)
}

func execForIn(env *Env, st forInStmt) error {
	target, err := eval(env, st.obj)
	if err != nil {
		return err
	}
	var keys []string
	switch typed := target.(type) {
	case nil:
		return nil
	case *Object, map[string]any, *Array:
		keys = objectKeysOf(typed)
	case []any:
		keys = make([]string, len(typed))
		for i := range keys {
			keys[i] = strconv.Itoa(i)
		}
	default:
		keys = objectKeysOf(typed)
	}
	for _, key := range keys {
		iterEnv := env
		if st.declKind != "" {
			iterEnv = newEnv(env)
			iterEnv.declare(st.varName, key)
		} else if !env.assign(st.varName, key) {
			env.declare(st.varName, key)
		}
		err := execStmt(iterEnv, st.body)
		switch {
		case err == nil:
		case isBreak(err):
			return nil
		case isContinue(err):
		default:
			return err
		}
	}
	return nil
}

func execTry(env *Env, st tryStmt) error {
	err := execStmts(newEnv(env), st.body)
	if err != nil && !isControlFlowSignal(err) && st.catchBody != nil {
		catchEnv := newEnv(env)
		if st.catchParam != "" {
			errObj := NewObject()
			errObj.Set("message", err.Error())
			if errors.Is(err, os.ErrNotExist) {
				errObj.Set("code", "ENOENT")
			}
			catchEnv.declare(st.catchParam, errObj)
		}
		err = execStmts(catchEnv, st.catchBody)
	}
	if st.finallyBody != nil {
		if ferr := execStmts(newEnv(env), st.finallyBody); ferr != nil {
			return ferr
		}
	}
	return err
}

func execSwitch(env *Env, st switchStmt) error {
	disc, err := eval(env, st.disc)
	if err != nil {
		return err
	}
	startIdx := -1
	defaultIdx := -1
	for i, c := range st.cases {
		if c.test == nil {
			defaultIdx = i
			continue
		}
		cv, err := eval(env, c.test)
		if err != nil {
			return err
		}
		if strictEqual(disc, cv) {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		startIdx = defaultIdx
	}
	if startIdx < 0 {
		return nil
	}
	blockEnv := newEnv(env)
	for i := startIdx; i < len(st.cases); i++ {
		hoistFuncs(blockEnv, st.cases[i].body)
	}
	for i := startIdx; i < len(st.cases); i++ {
		for _, s := range st.cases[i].body {
			if _, ok := s.(funcDeclStmt); ok {
				continue
			}
			if err := execStmt(blockEnv, s); err != nil {
				if isBreak(err) {
					return nil
				}
				return err
			}
		}
	}
	return nil
}

func execFor(env *Env, st forStmt) error {
	loop := newEnv(env)
	if st.init != nil {
		if err := execStmt(loop, st.init); err != nil {
			return err
		}
	}
	for {
		if st.test != nil {
			test, err := eval(loop, st.test)
			if err != nil {
				return err
			}
			if !Truthy(test) {
				return nil
			}
		}
		err := execStmt(loop, st.body)
		switch {
		case err == nil:
		case isBreak(err):
			return nil
		case isContinue(err):
		default:
			return err
		}
		if st.update != nil {
			if _, err := eval(loop, st.update); err != nil {
				return err
			}
		}
	}
}

func isBreak(err error) bool {
	var b breakSignal
	return errors.As(err, &b)
}

func isContinue(err error) bool {
	var c continueSignal
	return errors.As(err, &c)
}

func execVarStmt(env *Env, st varStmt) error {
	for _, d := range st.decls {
		var v any
		if d.init != nil {
			val, err := eval(env, d.init)
			if err != nil {
				return err
			}
			v = val
		}
		if err := bindPattern(env, d.pat, v); err != nil {
			return err
		}
	}
	return nil
}

// bindPattern binds a destructuring pattern to a value inside env.
func bindPattern(env *Env, pat pattern, value any) error {
	switch p := pat.(type) {
	case identPattern:
		env.declare(p.name, value)
		return nil
	case restPattern:
		return bindPattern(env, p.inner, value)
	case assignPattern:
		if value == nil {
			def, err := eval(env, p.def)
			if err != nil {
				return err
			}
			value = def
		}
		return bindPattern(env, p.inner, value)
	case objPattern:
		used := make(map[string]bool, len(p.props))
		for _, prop := range p.props {
			used[prop.key] = true
			v, err := Get(value, prop.key)
			if err != nil {
				return err
			}
			if err := bindPattern(env, prop.pat, v); err != nil {
				return err
			}
		}
		if p.rest != nil {
			rest := NewObject()
			if value != nil {
				keys, err := objectKeys(value)
				if err != nil {
					return err
				}
				for _, k := range keys {
					if used[k] {
						continue
					}
					v, err := Get(value, k)
					if err != nil {
						return err
					}
					rest.Set(k, v)
				}
			}
			return bindPattern(env, p.rest, rest)
		}
		return nil
	case arrPattern:
		arr, err := toArray(value)
		if err != nil {
			return err
		}
		for i, item := range p.items {
			if err := bindPattern(env, item, arr.Index(i)); err != nil {
				return err
			}
		}
		if p.rest != nil {
			rest := NewArray()
			for i := len(p.items); i < arr.Len(); i++ {
				rest.push(arr.Index(i))
			}
			return bindPattern(env, p.rest, rest)
		}
		return nil
	}
	return fmt.Errorf("unsupported binding pattern %T", pat)
}

func objectKeys(v any) ([]string, error) {
	switch o := v.(type) {
	case *Object:
		return o.Keys(), nil
	case map[string]any:
		keys := make([]string, 0, len(o))
		for k := range o {
			keys = append(keys, k)
		}
		return keys, nil
	}
	return nil, nil
}

func toArray(v any) (*Array, error) {
	switch a := v.(type) {
	case nil:
		return NewArray(), nil
	case *Array:
		return a, nil
	case []any:
		return &Array{items: a}, nil
	case string:
		runes := []rune(a)
		items := make([]any, len(runes))
		for i, r := range runes {
			items[i] = string(r)
		}
		return &Array{items: items}, nil
	}
	return nil, fmt.Errorf("value typed %T is not iterable", v)
}

func patternNames(pat pattern) []string {
	var out []string
	collectPatternNames(pat, &out)
	return out
}

func collectPatternNames(pat pattern, out *[]string) {
	switch p := pat.(type) {
	case identPattern:
		*out = append(*out, p.name)
	case restPattern:
		collectPatternNames(p.inner, out)
	case assignPattern:
		collectPatternNames(p.inner, out)
	case objPattern:
		for _, prop := range p.props {
			collectPatternNames(prop.pat, out)
		}
		if p.rest != nil {
			collectPatternNames(p.rest, out)
		}
	case arrPattern:
		for _, item := range p.items {
			collectPatternNames(item, out)
		}
		if p.rest != nil {
			collectPatternNames(p.rest, out)
		}
	}
}

func eval(env *Env, e expr) (any, error) {
	switch n := e.(type) {
	case nil:
		return nil, nil
	case numLit:
		return n.v, nil
	case strLit:
		return n.v, nil
	case boolLit:
		return n.v, nil
	case nullLit:
		return nil, nil
	case identExpr:
		v, ok := env.lookup(n.name)
		if !ok {
			return nil, rtErr(n.pos, "%s is not defined", n.name)
		}
		return v, nil
	case templateLit:
		var b strings.Builder
		for i, quasi := range n.quasis {
			b.WriteString(quasi)
			if i < len(n.exprs) {
				v, err := eval(env, n.exprs[i])
				if err != nil {
					return nil, err
				}
				b.WriteString(ToString(v))
			}
		}
		return b.String(), nil
	case regexLit:
		return n.re, nil
	case optionalChainExpr:
		v, err := eval(env, n.x)
		if errors.Is(err, errOptionalChain) {
			return nil, nil
		}
		return v, err
	case arrayLit:
		arr := NewArray()
		for _, el := range n.elems {
			if sp, ok := el.(spreadExpr); ok {
				sv, err := eval(env, sp.x)
				if err != nil {
					return nil, err
				}
				items, err := toArray(sv)
				if err != nil {
					return nil, rtErr(sp.pos, "%s", err.Error())
				}
				for i := 0; i < items.Len(); i++ {
					arr.push(items.Index(i))
				}
				continue
			}
			v, err := eval(env, el)
			if err != nil {
				return nil, err
			}
			arr.push(v)
		}
		return arr, nil
	case objectLit:
		obj := NewObject()
		for _, prop := range n.props {
			if prop.spread != nil {
				sv, err := eval(env, prop.spread)
				if err != nil {
					return nil, err
				}
				for _, key := range objectKeysOf(sv) {
					val, _ := Get(sv, key)
					obj.Set(key, val)
				}
				continue
			}
			key := prop.key
			if prop.keyExpr != nil {
				kv, err := eval(env, prop.keyExpr)
				if err != nil {
					return nil, err
				}
				key = keyString(kv)
			}
			v, err := eval(env, prop.val)
			if err != nil {
				return nil, err
			}
			obj.Set(key, v)
		}
		return obj, nil
	case funcExpr:
		return &Function{def: n.def, env: env, name: n.def.name}, nil
	case memberExpr:
		base, err := eval(env, n.obj)
		if err != nil {
			return nil, err
		}
		if n.optional && base == nil {
			return nil, errOptionalChain
		}
		key, err := memberKey(env, n)
		if err != nil {
			return nil, err
		}
		return member(base, key, n.pos)
	case callExpr:
		callee, err := eval(env, n.callee)
		if err != nil {
			return nil, err
		}
		if n.optional && callee == nil {
			return nil, errOptionalChain
		}
		args := make([]any, len(n.args))
		for i, argExpr := range n.args {
			v, err := eval(env, argExpr)
			if err != nil {
				return nil, err
			}
			args[i] = v
		}
		return callAt(callee, args, n.pos)
	case unaryExpr:
		v, err := eval(env, n.x)
		if err != nil {
			return nil, err
		}
		switch n.op {
		case "!":
			return !Truthy(v), nil
		case "-":
			return -ToNumber(v), nil
		case "+":
			return ToNumber(v), nil
		case "typeof":
			return typeofValue(v), nil
		}
		return nil, rtErr(n.pos, "unsupported unary operator %q", n.op)
	case updateExpr:
		old, err := readTarget(env, n.x)
		if err != nil {
			return nil, err
		}
		delta := 1.0
		if n.op == "--" {
			delta = -1
		}
		nv := ToNumber(old) + delta
		if err := writeTarget(env, n.x, nv); err != nil {
			return nil, err
		}
		if n.prefix {
			return nv, nil
		}
		return ToNumber(old), nil
	case binaryExpr:
		l, err := eval(env, n.l)
		if err != nil {
			return nil, err
		}
		r, err := eval(env, n.r)
		if err != nil {
			return nil, err
		}
		return applyBinary(n.op, l, r, n.pos)
	case logicalExpr:
		l, err := eval(env, n.l)
		if err != nil {
			return nil, err
		}
		switch n.op {
		case "??":
			if l != nil {
				return l, nil
			}
			return eval(env, n.r)
		case "&&":
			if !Truthy(l) {
				return l, nil
			}
			return eval(env, n.r)
		default:
			if Truthy(l) {
				return l, nil
			}
			return eval(env, n.r)
		}
	case condExpr:
		test, err := eval(env, n.test)
		if err != nil {
			return nil, err
		}
		if Truthy(test) {
			return eval(env, n.cons)
		}
		return eval(env, n.alt)
	case sequenceExpr:
		var last any
		for _, item := range n.items {
			v, err := eval(env, item)
			if err != nil {
				return nil, err
			}
			last = v
		}
		return last, nil
	case assignExpr:
		return evalAssign(env, n)
	}
	return nil, rtErr(position{}, "unsupported expression %T", e)
}

func evalAssign(env *Env, n assignExpr) (any, error) {
	value, err := eval(env, n.value)
	if err != nil {
		return nil, err
	}
	if n.op != "" {
		old, err := readTarget(env, n.target)
		if err != nil {
			return nil, err
		}
		value, err = applyBinary(n.op, old, value, n.pos)
		if err != nil {
			return nil, err
		}
	}
	if err := writeTarget(env, n.target, value); err != nil {
		return nil, err
	}
	return value, nil
}

func memberKey(env *Env, n memberExpr) (any, error) {
	if n.computed {
		return eval(env, n.prop)
	}
	return n.prop.(strLit).v, nil
}

func member(base any, key any, pos position) (any, error) {
	if ui, ok := base.(unresolvedImport); ok {
		return nil, rtErr(pos, "%s is not provided by globals (cannot read %q)", ui.String(), keyString(key))
	}
	if base == nil {
		return nil, rtErr(pos, "cannot read property %q of undefined", keyString(key))
	}
	v, err := Get(base, key)
	if err != nil {
		return nil, rtErr(pos, "%s", err.Error())
	}
	return v, nil
}

func readTarget(env *Env, target expr) (any, error) {
	switch t := target.(type) {
	case identExpr:
		v, ok := env.lookup(t.name)
		if !ok {
			return nil, rtErr(t.pos, "%s is not defined", t.name)
		}
		return v, nil
	case memberExpr:
		base, err := eval(env, t.obj)
		if err != nil {
			return nil, err
		}
		key, err := memberKey(env, t)
		if err != nil {
			return nil, err
		}
		return member(base, key, t.pos)
	}
	return nil, rtErr(position{}, "invalid assignment target %T", target)
}

func writeTarget(env *Env, target expr, value any) error {
	switch t := target.(type) {
	case identExpr:
		if !env.assign(t.name, value) {
			env.declare(t.name, value)
		}
		return nil
	case memberExpr:
		base, err := eval(env, t.obj)
		if err != nil {
			return err
		}
		key, err := memberKey(env, t)
		if err != nil {
			return err
		}
		if base == nil {
			return rtErr(t.pos, "cannot set property %q of undefined", keyString(key))
		}
		if err := setMember(base, key, value); err != nil {
			return rtErr(t.pos, "%s", err.Error())
		}
		return nil
	}
	return rtErr(position{}, "invalid assignment target %T", target)
}

func typeofValue(v any) string {
	switch v.(type) {
	case nil:
		return "undefined"
	case bool:
		return "boolean"
	case float64, int:
		return "number"
	case string:
		return "string"
	case *Function, NativeFunc, func([]any) (any, error):
		return "function"
	default:
		return "object"
	}
}

func applyBinary(op string, l, r any, pos position) (any, error) {
	switch op {
	case "+":
		if _, ok := l.(string); ok {
			return ToString(l) + ToString(r), nil
		}
		if _, ok := r.(string); ok {
			return ToString(l) + ToString(r), nil
		}
		return ToNumber(l) + ToNumber(r), nil
	case "-":
		return ToNumber(l) - ToNumber(r), nil
	case "*":
		return ToNumber(l) * ToNumber(r), nil
	case "/":
		return ToNumber(l) / ToNumber(r), nil
	case "%":
		return math.Mod(ToNumber(l), ToNumber(r)), nil
	case "**":
		return math.Pow(ToNumber(l), ToNumber(r)), nil
	case "===":
		return strictEqual(l, r), nil
	case "!==":
		return !strictEqual(l, r), nil
	case "==":
		return looseEqual(l, r), nil
	case "!=":
		return !looseEqual(l, r), nil
	case "<", ">", "<=", ">=":
		return compareValues(op, l, r), nil
	}
	return nil, rtErr(pos, "unsupported binary operator %q", op)
}

func strictEqual(l, r any) bool {
	if l == nil || r == nil {
		return l == nil && r == nil
	}
	switch lv := l.(type) {
	case float64:
		rv, ok := r.(float64)
		return ok && lv == rv
	case string:
		rv, ok := r.(string)
		return ok && lv == rv
	case bool:
		rv, ok := r.(bool)
		return ok && lv == rv
	}
	return l == r
}

func looseEqual(l, r any) bool {
	if strictEqual(l, r) {
		return true
	}
	if l == nil || r == nil {
		return false
	}
	switch l.(type) {
	case float64, string, bool:
		switch r.(type) {
		case float64, string, bool:
			ln, rn := ToNumber(l), ToNumber(r)
			return ln == rn
		}
	}
	return false
}

func compareValues(op string, l, r any) bool {
	ls, lok := l.(string)
	rs, rok := r.(string)
	if lok && rok {
		switch op {
		case "<":
			return ls < rs
		case ">":
			return ls > rs
		case "<=":
			return ls <= rs
		default:
			return ls >= rs
		}
	}
	ln, rn := ToNumber(l), ToNumber(r)
	switch op {
	case "<":
		return ln < rn
	case ">":
		return ln > rn
	case "<=":
		return ln <= rn
	default:
		return ln >= rn
	}
}

func callAt(callee any, args []any, pos position) (any, error) {
	switch c := callee.(type) {
	case *Function:
	case NativeFunc:
	case nil:
		return nil, rtErr(pos, "value is not a function")
	case unresolvedImport:
		return nil, rtErr(pos, "%s is not a function", c.String())
	default:
		if _, ok := callee.(func([]any) (any, error)); !ok {
			return nil, rtErr(pos, "value typed %T is not a function", callee)
		}
	}
	v, err := callValue(callee, args)
	if err != nil {
		var runtimeErr *RuntimeError
		if errors.As(err, &runtimeErr) {
			return nil, err
		}
		return nil, rtErr(pos, "%s", err.Error())
	}
	return v, nil
}

// callValue invokes a JavaScript callable with already-evaluated arguments.
func callValue(fn any, args []any) (any, error) {
	switch f := fn.(type) {
	case *Function:
		return callFunction(f, args)
	case NativeFunc:
		return f(args)
	case func([]any) (any, error):
		return f(args)
	}
	return nil, fmt.Errorf("value typed %T is not a function", fn)
}

func callFunction(fn *Function, args []any) (any, error) {
	if fn.native != nil {
		return fn.native(args)
	}
	def := fn.def
	if def == nil {
		return nil, fmt.Errorf("function has no body")
	}
	env := newEnv(fn.env)
	for i, pat := range def.params {
		if rest, ok := pat.(restPattern); ok {
			restArr := NewArray()
			for j := i; j < len(args); j++ {
				restArr.push(args[j])
			}
			if err := bindPattern(env, rest.inner, restArr); err != nil {
				return nil, err
			}
			break
		}
		var arg any
		if i < len(args) {
			arg = args[i]
		}
		if err := bindPattern(env, pat, arg); err != nil {
			return nil, err
		}
	}
	if def.exprBody != nil {
		return eval(env, def.exprBody)
	}
	if err := execStmts(env, def.body); err != nil {
		var ret *returnSignal
		if errors.As(err, &ret) {
			return ret.value, nil
		}
		return nil, err
	}
	return nil, nil
}
