package jsmini

// Program is a parsed module: a flat list of top-level statements in source
// order. It is immutable after Parse and safe to evaluate repeatedly.
type Program struct {
	body []stmt
}

// Statements.

type emptyStmt struct{}

type exprStmt struct {
	x expr
}

type blockStmt struct {
	body []stmt
}

// varStmt covers const/let/var declarations, including exported ones.
type varStmt struct {
	kind     string // "const", "let" or "var"
	decls    []varDecl
	exported bool
	pos      position
}

type varDecl struct {
	pat  pattern
	init expr // nil means no initializer
}

// exportDefaultStmt is `export default <expr>`.
type exportDefaultStmt struct {
	x   expr
	pos position
}

// exportListStmt is `export { a, b as c }`.
type exportListStmt struct {
	items []importBinding
	pos   position
}

type importBinding struct {
	local string // name in this module
	name  string // name in the imported module ("default" for default imports)
}

type importStmt struct {
	spec     string
	bindings []importBinding
	pos      position
}

type ifStmt struct {
	test expr
	cons stmt
	alt  stmt // may be nil
	pos  position
}

type forStmt struct {
	init   stmt // varStmt, exprStmt or nil
	test   expr
	update expr
	body   stmt
	pos    position
}

type forInStmt struct {
	declKind string // "const", "let", "var", or ""
	varName  string
	obj      expr
	body     stmt
	pos      position
}

type funcDeclStmt struct {
	def *funcDef
	pos position
}

type tryStmt struct {
	body        []stmt
	catchParam  string
	catchBody   []stmt // nil when catch is absent
	finallyBody []stmt // nil when finally is absent
	pos         position
}

type switchCase struct {
	test expr // nil for default
	body []stmt
}

type switchStmt struct {
	disc  expr
	cases []switchCase
	pos   position
}

type returnStmt struct {
	arg expr // may be nil
	pos position
}

type breakStmt struct{ pos position }

type continueStmt struct{ pos position }

// Expressions.

type numLit struct {
	v float64
}

type strLit struct {
	v string
}

type boolLit struct {
	v bool
}

type nullLit struct{}

type identExpr struct {
	name string
	pos  position
}

type templateLit struct {
	quasis []string
	exprs  []expr
}

type regexLit struct {
	pattern string
	flags   string
	re      any // *RegExp compiled eagerly by the parser
	pos     position
}

type spreadExpr struct {
	x   expr
	pos position
}

type arrayLit struct {
	elems []expr
}

type objectProp struct {
	key     string
	keyExpr expr // non-nil for computed property keys `[expr]: val`
	val     expr
	spread  expr // non-nil for `{ ...expr }`
}

type objectLit struct {
	props []objectProp
	pos   position
}

type funcExpr struct {
	def *funcDef
}

// funcDef is the body of a function or arrow function.
type funcDef struct {
	name     string
	params   []pattern
	body     []stmt
	exprBody expr // non-nil for concise arrow bodies
	isArrow  bool
	pos      position
}

// optionalChainExpr bounds short-circuiting of `?.` within one unparenthesized
// call/member chain so `(a?.b).c` resets optional short-circuiting outside parens.
type optionalChainExpr struct {
	x expr
}

type memberExpr struct {
	obj      expr
	prop     expr // strLit when !computed
	computed bool
	optional bool
	pos      position
}

type callExpr struct {
	callee   expr
	args     []expr
	optional bool
	pos      position
}

type unaryExpr struct {
	op  string
	x   expr
	pos position
}

// updateExpr is prefix or postfix ++/--.
type updateExpr struct {
	op     string
	x      expr
	prefix bool
	pos    position
}

type binaryExpr struct {
	op   string
	l, r expr
	pos  position
}

// logicalExpr keeps && and || as value-producing operators.
type logicalExpr struct {
	op   string
	l, r expr
	pos  position
}

type condExpr struct {
	test, cons, alt expr
}

// sequenceExpr is the comma operator, only produced at statement level.
type sequenceExpr struct {
	items []expr
}

// assignExpr covers =, +=, -=, *=, /= and %=.
type assignExpr struct {
	op     string // "" for plain assignment
	target expr
	value  expr
	pos    position
}

// Patterns (function parameters and destructuring declarations).

type identPattern struct {
	name string
}

type objPatternProp struct {
	key string
	pat pattern
}

type objPattern struct {
	props []objPatternProp
	rest  pattern // may be nil
}

type arrPattern struct {
	items []pattern
	rest  pattern // may be nil
}

type restPattern struct {
	inner pattern
}

// assignPattern is `<pattern> = <default>`.
type assignPattern struct {
	inner pattern
	def   expr
}

type stmt interface{}
type expr interface{}
type pattern interface{}
