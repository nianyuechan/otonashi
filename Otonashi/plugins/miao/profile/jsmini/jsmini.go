// Package jsmini implements a small, dependency-free subset of ECMAScript
// sufficient to evaluate the miao-plugin damage calculation scripts
// (plugins/miao-plugin/resources/meta-{gs,sr}/character/*/calc.js).
//
// The supported surface is deliberately narrow: ES module style top-level
// declarations (export const / export default / function declarations),
// object/array literals with spread, arrow functions with destructuring
// parameters, template literals, optional chaining (?.), nullish coalescing
// (??), try/catch/finally, switch, for/for..in, typeof, linear-time RE2
// regex literals and String.replace, a handful of Math/Array/String/Object
// helpers, plus JSON.parse/stringify and console/process shims. Module
// resolution is not built in: import specifiers are reported through
// ImportSpecs and bound by the caller (see dmg.liangshiLoader).
//
// Values map to Go as follows: number <-> float64, string <-> string,
// boolean <-> bool, null/undefined <-> nil, object <-> *Object (or
// map[string]any), array <-> *Array, function <-> *Function (or NativeFunc).
package jsmini

// Module holds the exported bindings of an evaluated module.
type Module struct {
	Exports map[string]any
}

// RunModule parses and evaluates source, returning its exported bindings.
//
// Import declarations are stripped and their bindings resolved from globals;
// see (*Program).Run for the exact rules. Parsing happens per call, so callers
// that evaluate the same script repeatedly should use Parse once and reuse the
// returned *Program.
func RunModule(source string, globals map[string]any) (*Module, error) {
	prog, err := Parse(source)
	if err != nil {
		return nil, err
	}
	return prog.Run(globals)
}

// Call invokes a JavaScript function value with Go arguments.
func Call(fn any, args ...any) (any, error) {
	return callValue(fn, args)
}

// ImportSpecs returns the unique module specifiers imported by the program, in
// source order. It lets a host resolve imports without inspecting source text.
func (p *Program) ImportSpecs() []string {
	seen := make(map[string]bool, 4)
	specs := make([]string, 0, 4)
	for _, s := range p.body {
		imp, ok := s.(importStmt)
		if !ok || seen[imp.spec] {
			continue
		}
		seen[imp.spec] = true
		specs = append(specs, imp.spec)
	}
	return specs
}
