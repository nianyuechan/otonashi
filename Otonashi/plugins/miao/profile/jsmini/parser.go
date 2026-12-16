package jsmini

import (
	"fmt"
	"strings"
)

// parser is a recursive-descent / precedence-climbing parser over a token
// slice. Every node it builds carries source positions for diagnostics.
type parser struct {
	toks []token
	i    int
}

// Parse turns ES module source into a reusable AST. Parsing is the expensive
// step, so callers that evaluate the same script repeatedly should keep the
// returned *Program and use (*Program).Run.
func Parse(source string) (*Program, error) {
	source = strings.TrimPrefix(source, "\ufeff")
	toks, err := lexAll(source)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	body, err := p.parseStatements(true)
	if err != nil {
		return nil, err
	}
	return &Program{body: body}, nil
}

func (p *parser) cur() token { return p.toks[p.i] }

func (p *parser) at(n int) token {
	j := p.i + n
	if j >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[j]
}

func (p *parser) advance() token {
	t := p.toks[p.i]
	if p.i < len(p.toks)-1 {
		p.i++
	}
	return t
}

func (p *parser) isPunct(s string) bool {
	t := p.cur()
	return t.kind == tokPunct && t.text == s
}

func (p *parser) isWord(s string) bool {
	t := p.cur()
	return t.kind == tokIdent && t.text == s
}

func (p *parser) accept(s string) bool {
	if p.isPunct(s) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) errorf(t token, format string, args ...any) error {
	return &SyntaxError{Line: t.pos.line, Col: t.pos.col, Msg: fmt.Sprintf(format, args...)}
}

func (p *parser) expectPunct(s string) error {
	t := p.cur()
	if t.kind != tokPunct || t.text != s {
		return p.errorf(t, "expected %q but found %s", s, t.describe())
	}
	p.advance()
	return nil
}

func (p *parser) expectIdent() (string, error) {
	t := p.cur()
	if t.kind != tokIdent {
		return "", p.errorf(t, "expected identifier but found %s", t.describe())
	}
	p.advance()
	return t.text, nil
}

// consumeSemi accepts an optional statement terminator (ASI-lite: only an
// explicit semicolon is consumed, everything else is left for the caller).
func (p *parser) consumeSemi() {
	if p.isPunct(";") {
		p.advance()
	}
}

func (p *parser) parseStatements(topLevel bool) ([]stmt, error) {
	var body []stmt
	for {
		for p.isPunct(";") {
			p.advance()
		}
		if p.cur().kind == tokEOF {
			return body, nil
		}
		if !topLevel && p.isPunct("}") {
			return body, nil
		}
		s, err := p.parseStatement(topLevel)
		if err != nil {
			return nil, err
		}
		if s != nil {
			body = append(body, s)
		}
	}
}

func (p *parser) parseStatement(topLevel bool) (stmt, error) {
	t := p.cur()
	if t.kind == tokPunct && t.text == "{" {
		return p.parseBlock()
	}
	if t.kind == tokIdent {
		switch t.text {
		case "export":
			return p.parseExport(topLevel)
		case "import":
			if !topLevel {
				return nil, p.errorf(t, "import declarations are only allowed at the top level")
			}
			return p.parseImport()
		case "const", "let", "var":
			return p.parseVarStmt(false, true)
		case "function":
			return p.parseFuncDecl()
		case "if":
			return p.parseIf()
		case "for":
			return p.parseFor()
		case "switch":
			return p.parseSwitch()
		case "try":
			return p.parseTry()
		case "return":
			p.advance()
			var arg expr
			if !p.isPunct(";") && !p.isPunct("}") && p.cur().kind != tokEOF {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				arg = e
			}
			p.consumeSemi()
			return returnStmt{arg: arg, pos: t.pos}, nil
		case "break":
			p.advance()
			p.consumeSemi()
			return breakStmt{pos: t.pos}, nil
		case "continue":
			p.advance()
			p.consumeSemi()
			return continueStmt{pos: t.pos}, nil
		}
	}
	return p.parseExprStmt()
}

func (p *parser) parseBlock() (stmt, error) {
	if err := p.expectPunct("{"); err != nil {
		return nil, err
	}
	body, err := p.parseStatements(false)
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct("}"); err != nil {
		return nil, err
	}
	return blockStmt{body: body}, nil
}

func (p *parser) parseVarStmt(exported bool, terminator bool) (stmt, error) {
	kindTok := p.advance()
	if kindTok.text != "const" && kindTok.text != "let" && kindTok.text != "var" {
		return nil, p.errorf(kindTok, "expected declaration keyword but found %s", kindTok.describe())
	}
	st := varStmt{kind: kindTok.text, exported: exported, pos: kindTok.pos}
	for {
		pat, err := p.parsePattern()
		if err != nil {
			return nil, err
		}
		var init expr
		if p.accept("=") {
			init, err = p.parseAssign()
			if err != nil {
				return nil, err
			}
		}
		st.decls = append(st.decls, varDecl{pat: pat, init: init})
		if !p.accept(",") {
			break
		}
	}
	if terminator {
		p.consumeSemi()
	}
	return st, nil
}

func (p *parser) parseIf() (stmt, error) {
	pos := p.advance().pos // if
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	test, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	cons, err := p.parseStatement(false)
	if err != nil {
		return nil, err
	}
	st := ifStmt{test: test, cons: cons, pos: pos}
	if p.isWord("else") {
		p.advance()
		alt, err := p.parseStatement(false)
		if err != nil {
			return nil, err
		}
		st.alt = alt
	}
	return st, nil
}

func (p *parser) parseFor() (stmt, error) {
	pos := p.advance().pos // for
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	if (p.isWord("const") || p.isWord("let") || p.isWord("var")) &&
		p.at(1).kind == tokIdent && p.at(2).kind == tokIdent && p.at(2).text == "in" {
		declKind := p.advance().text
		varName := p.advance().text
		p.advance() // in
		obj, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(")"); err != nil {
			return nil, err
		}
		body, err := p.parseStatement(false)
		if err != nil {
			return nil, err
		}
		return forInStmt{declKind: declKind, varName: varName, obj: obj, body: body, pos: pos}, nil
	}
	if p.cur().kind == tokIdent && p.at(1).kind == tokIdent && p.at(1).text == "in" {
		varName := p.advance().text
		p.advance() // in
		obj, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(")"); err != nil {
			return nil, err
		}
		body, err := p.parseStatement(false)
		if err != nil {
			return nil, err
		}
		return forInStmt{varName: varName, obj: obj, body: body, pos: pos}, nil
	}
	st := forStmt{pos: pos}
	if !p.isPunct(";") {
		if p.isWord("const") || p.isWord("let") || p.isWord("var") {
			decl, err := p.parseVarStmt(false, false)
			if err != nil {
				return nil, err
			}
			st.init = decl
		} else {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			st.init = exprStmt{x: e}
		}
	}
	if err := p.expectPunct(";"); err != nil {
		return nil, err
	}
	if !p.isPunct(";") {
		test, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		st.test = test
	}
	if err := p.expectPunct(";"); err != nil {
		return nil, err
	}
	if !p.isPunct(")") {
		update, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		st.update = update
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	body, err := p.parseStatement(false)
	if err != nil {
		return nil, err
	}
	st.body = body
	return st, nil
}

func (p *parser) parseFuncDecl() (stmt, error) {
	pos := p.cur().pos
	fnExpr, err := p.parseFunctionExpr()
	if err != nil {
		return nil, err
	}
	fn := fnExpr.(funcExpr)
	if fn.def.name == "" {
		return nil, p.errorf(token{pos: pos}, "function declaration requires a name")
	}
	return funcDeclStmt{def: fn.def, pos: pos}, nil
}

func (p *parser) parseTry() (stmt, error) {
	pos := p.advance().pos // try
	bodyBlock, err := p.parseBlock()
	if err != nil {
		return nil, err
	}
	st := tryStmt{body: bodyBlock.(blockStmt).body, pos: pos}
	if p.isWord("catch") {
		p.advance()
		if p.accept("(") {
			name, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			st.catchParam = name
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
		}
		catchBlock, err := p.parseBlock()
		if err != nil {
			return nil, err
		}
		st.catchBody = catchBlock.(blockStmt).body
	}
	if p.isWord("finally") {
		p.advance()
		finallyBlock, err := p.parseBlock()
		if err != nil {
			return nil, err
		}
		st.finallyBody = finallyBlock.(blockStmt).body
	}
	if st.catchBody == nil && st.finallyBody == nil {
		return nil, p.errorf(p.cur(), "try statement requires catch or finally")
	}
	return st, nil
}

func (p *parser) parseSwitch() (stmt, error) {
	pos := p.advance().pos // switch
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	disc, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	if err := p.expectPunct("{"); err != nil {
		return nil, err
	}
	st := switchStmt{disc: disc, pos: pos}
	seenDefault := false
	for !p.isPunct("}") {
		for p.isPunct(";") {
			p.advance()
		}
		if p.isPunct("}") {
			break
		}
		var test expr
		switch {
		case p.isWord("case"):
			p.advance()
			test, err = p.parseExpr()
			if err != nil {
				return nil, err
			}
		case p.isWord("default"):
			if seenDefault {
				return nil, p.errorf(p.cur(), "duplicate default clause in switch")
			}
			seenDefault = true
			p.advance()
		default:
			return nil, p.errorf(p.cur(), "expected 'case' or 'default' in switch but found %s", p.cur().describe())
		}
		if err := p.expectPunct(":"); err != nil {
			return nil, err
		}
		var body []stmt
		for !p.isPunct("}") && !p.isWord("case") && !p.isWord("default") && p.cur().kind != tokEOF {
			for p.isPunct(";") {
				p.advance()
			}
			if p.isPunct("}") || p.isWord("case") || p.isWord("default") || p.cur().kind == tokEOF {
				break
			}
			item, err := p.parseStatement(false)
			if err != nil {
				return nil, err
			}
			if item != nil {
				body = append(body, item)
			}
		}
		st.cases = append(st.cases, switchCase{test: test, body: body})
	}
	if err := p.expectPunct("}"); err != nil {
		return nil, err
	}
	return st, nil
}

func (p *parser) parseExport(topLevel bool) (stmt, error) {
	pos := p.advance().pos // export
	if !topLevel {
		return nil, p.errorf(token{pos: pos}, "export declarations are only allowed at the top level")
	}
	t := p.cur()
	if t.kind == tokIdent {
		switch t.text {
		case "const", "let", "var":
			return p.parseVarStmt(true, true)
		case "default":
			p.advance()
			e, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			p.consumeSemi()
			return exportDefaultStmt{x: e, pos: pos}, nil
		case "function":
			fnExpr, err := p.parseFunctionExpr()
			if err != nil {
				return nil, err
			}
			fn := fnExpr.(funcExpr)
			def := fn.def
			if def.name == "" {
				return nil, p.errorf(t, "exported function needs a name")
			}
			return varStmt{
				kind:     "const",
				exported: true,
				pos:      pos,
				decls:    []varDecl{{pat: identPattern{name: def.name}, init: fn}},
			}, nil
		}
	}
	if p.isPunct("{") {
		p.advance()
		st := exportListStmt{pos: pos}
		for !p.isPunct("}") {
			local, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			name := local
			if p.isWord("as") {
				p.advance()
				name, err = p.expectIdent()
				if err != nil {
					return nil, err
				}
			}
			st.items = append(st.items, importBinding{local: local, name: name})
			if !p.accept(",") {
				break
			}
		}
		if !p.accept("}") {
			return nil, p.errorf(p.cur(), "expected '}' in export list but found %s", p.cur().describe())
		}
		p.consumeSemi()
		return st, nil
	}
	return nil, p.errorf(t, "unsupported export form starting with %s", t.describe())
}

func (p *parser) parseImport() (stmt, error) {
	pos := p.advance().pos // import
	st := importStmt{pos: pos}
	if p.cur().kind == tokString {
		st.spec = p.cur().text
		p.advance()
		p.consumeSemi()
		return st, nil
	}
	if p.cur().kind == tokIdent && !p.isWord("from") {
		name := p.cur().text
		p.advance()
		st.bindings = append(st.bindings, importBinding{local: name, name: "default"})
		p.accept(",")
	}
	if p.isPunct("*") {
		p.advance()
		if !p.isWord("as") {
			return nil, p.errorf(p.cur(), "expected 'as' in namespace import but found %s", p.cur().describe())
		}
		p.advance()
		name, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		st.bindings = append(st.bindings, importBinding{local: name, name: "*"})
	} else if p.isPunct("{") {
		p.advance()
		for !p.isPunct("}") {
			name, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			local := name
			if p.isWord("as") {
				p.advance()
				local, err = p.expectIdent()
				if err != nil {
					return nil, err
				}
			}
			st.bindings = append(st.bindings, importBinding{local: local, name: name})
			if !p.accept(",") {
				break
			}
		}
		if err := p.expectPunct("}"); err != nil {
			return nil, err
		}
	}
	if !p.isWord("from") {
		return nil, p.errorf(p.cur(), "expected 'from' in import declaration but found %s", p.cur().describe())
	}
	p.advance()
	if p.cur().kind != tokString {
		return nil, p.errorf(p.cur(), "expected module specifier after 'from' but found %s", p.cur().describe())
	}
	st.spec = p.cur().text
	p.advance()
	p.consumeSemi()
	return st, nil
}

func (p *parser) parseExprStmt() (stmt, error) {
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	// Comma operator: statements like `a += x, b += y` evaluate left to right.
	if p.isPunct(",") {
		seq := sequenceExpr{items: []expr{e}}
		for p.accept(",") {
			next, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			seq.items = append(seq.items, next)
		}
		p.consumeSemi()
		return exprStmt{x: seq}, nil
	}
	p.consumeSemi()
	return exprStmt{x: e}, nil
}

func (p *parser) parseExpr() (expr, error) { return p.parseAssign() }

var assignOps = map[string]bool{
	"=": true, "+=": true, "-=": true, "*=": true, "/=": true, "%=": true,
}

func (p *parser) parseAssign() (expr, error) {
	left, err := p.parseConditional()
	if err != nil {
		return nil, err
	}
	t := p.cur()
	if t.kind != tokPunct || !assignOps[t.text] {
		return left, nil
	}
	p.advance()
	right, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	switch left.(type) {
	case identExpr, memberExpr:
	default:
		return nil, p.errorf(t, "invalid assignment target")
	}
	op := ""
	if t.text != "=" {
		op = t.text[:1]
	}
	return assignExpr{op: op, target: left, value: right, pos: t.pos}, nil
}

func (p *parser) parseConditional() (expr, error) {
	test, err := p.parseBinary(1)
	if err != nil {
		return nil, err
	}
	if !p.isPunct("?") {
		return test, nil
	}
	p.advance()
	cons, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(":"); err != nil {
		return nil, err
	}
	alt, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	return condExpr{test: test, cons: cons, alt: alt}, nil
}

var binaryPrec = map[string]int{
	"||": 1, "??": 1,
	"&&": 2,
	"==": 3, "!=": 3, "===": 3, "!==": 3,
	"<": 4, ">": 4, "<=": 4, ">=": 4,
	"+": 5, "-": 5,
	"*": 6, "/": 6, "%": 6,
	"**": 7,
}

func (p *parser) parseBinary(minPrec int) (expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.cur()
		if t.kind != tokPunct {
			return left, nil
		}
		prec, ok := binaryPrec[t.text]
		if !ok || prec < minPrec {
			return left, nil
		}
		p.advance()
		nextMin := prec + 1
		if t.text == "**" {
			nextMin = prec // right associative
		}
		right, err := p.parseBinary(nextMin)
		if err != nil {
			return nil, err
		}
		if t.text == "&&" || t.text == "||" || t.text == "??" {
			left = logicalExpr{op: t.text, l: left, r: right, pos: t.pos}
		} else {
			left = binaryExpr{op: t.text, l: left, r: right, pos: t.pos}
		}
	}
}

func (p *parser) parseUnary() (expr, error) {
	t := p.cur()
	if t.kind == tokIdent && t.text == "typeof" {
		p.advance()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return unaryExpr{op: "typeof", x: x, pos: t.pos}, nil
	}
	if t.kind == tokPunct {
		switch t.text {
		case "!", "-", "+":
			p.advance()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			return unaryExpr{op: t.text, x: x, pos: t.pos}, nil
		case "++", "--":
			p.advance()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			if err := checkUpdateTarget(x); err != nil {
				return nil, p.errorf(t, "%s", err.Error())
			}
			return updateExpr{op: t.text, x: x, prefix: true, pos: t.pos}, nil
		}
	}
	return p.parsePostfix()
}

func checkUpdateTarget(e expr) error {
	switch e.(type) {
	case identExpr, memberExpr:
		return nil
	}
	return fmt.Errorf("invalid increment/decrement target")
}

func (p *parser) parsePostfix() (expr, error) {
	e, err := p.parseCallMember()
	if err != nil {
		return nil, err
	}
	t := p.cur()
	if t.kind == tokPunct && (t.text == "++" || t.text == "--") {
		if err := checkUpdateTarget(e); err != nil {
			return nil, p.errorf(t, "%s", err.Error())
		}
		p.advance()
		return updateExpr{op: t.text, x: e, prefix: false, pos: t.pos}, nil
	}
	return e, nil
}

func (p *parser) parseCallMember() (expr, error) {
	e, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	hasOptional := false
	for {
		switch {
		case p.isPunct("?."):
			pos := p.advance().pos
			hasOptional = true
			switch {
			case p.isPunct("["):
				p.advance()
				idx, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				if err := p.expectPunct("]"); err != nil {
					return nil, err
				}
				e = memberExpr{obj: e, prop: idx, computed: true, optional: true, pos: pos}
			case p.isPunct("("):
				args, err := p.parseArguments()
				if err != nil {
					return nil, err
				}
				e = callExpr{callee: e, args: args, optional: true, pos: pos}
			case p.cur().kind == tokIdent:
				nameTok := p.advance()
				e = memberExpr{obj: e, prop: strLit{v: nameTok.text}, optional: true, pos: nameTok.pos}
			default:
				return nil, p.errorf(p.cur(), "expected property name after '?.' but found %s", p.cur().describe())
			}
		case p.isPunct("."):
			p.advance()
			nameTok := p.cur()
			if nameTok.kind != tokIdent {
				return nil, p.errorf(nameTok, "expected property name but found %s", nameTok.describe())
			}
			p.advance()
			e = memberExpr{obj: e, prop: strLit{v: nameTok.text}, pos: nameTok.pos}
		case p.isPunct("["):
			pos := p.advance().pos
			idx, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct("]"); err != nil {
				return nil, err
			}
			e = memberExpr{obj: e, prop: idx, computed: true, pos: pos}
		case p.isPunct("("):
			pos := p.cur().pos
			args, err := p.parseArguments()
			if err != nil {
				return nil, err
			}
			e = callExpr{callee: e, args: args, pos: pos}
		default:
			if hasOptional {
				return optionalChainExpr{x: e}, nil
			}
			return e, nil
		}
	}
}

func (p *parser) parseArguments() ([]expr, error) {
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	var args []expr
	for !p.isPunct(")") {
		arg, err := p.parseAssign()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		if !p.accept(",") {
			break
		}
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	return args, nil
}

func (p *parser) parsePrimary() (expr, error) {
	t := p.cur()
	switch t.kind {
	case tokNumber:
		p.advance()
		return numLit{v: t.num}, nil
	case tokString:
		p.advance()
		return strLit{v: t.text}, nil
	case tokTemplate:
		p.advance()
		return p.buildTemplate(t)
	case tokRegex:
		p.advance()
		re, err := NewRegExp(t.text, t.flags)
		if err != nil {
			return nil, p.errorf(t, "%s", err.Error())
		}
		return regexLit{pattern: t.text, flags: t.flags, re: re, pos: t.pos}, nil
	case tokIdent:
		switch t.text {
		case "true":
			p.advance()
			return boolLit{v: true}, nil
		case "false":
			p.advance()
			return boolLit{v: false}, nil
		case "null", "undefined":
			p.advance()
			return nullLit{}, nil
		case "function":
			return p.parseFunctionExpr()
		}
		if p.at(1).kind == tokPunct && p.at(1).text == "=>" {
			p.advance()
			p.advance()
			return p.parseArrowBody(t.pos, []pattern{identPattern{name: t.text}})
		}
		p.advance()
		return identExpr{name: t.text, pos: t.pos}, nil
	case tokPunct:
		switch t.text {
		case "(":
			if p.looksLikeArrow() {
				return p.parseArrow()
			}
			p.advance()
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
			return e, nil
		case "[":
			return p.parseArrayLit()
		case "{":
			return p.parseObjectLit()
		}
	}
	return nil, p.errorf(t, "unexpected token %s", t.describe())
}

func (p *parser) buildTemplate(t token) (expr, error) {
	lit := templateLit{}
	for _, part := range t.parts {
		lit.quasis = append(lit.quasis, part.lit)
		if len(part.expr) == 0 {
			continue
		}
		sub := &parser{toks: append(append([]token{}, part.expr...), token{kind: tokEOF, pos: t.pos})}
		e, err := sub.parseExpr()
		if err != nil {
			return nil, err
		}
		if sub.cur().kind != tokEOF {
			return nil, sub.errorf(sub.cur(), "unexpected token %s in template substitution", sub.cur().describe())
		}
		lit.exprs = append(lit.exprs, e)
	}
	return lit, nil
}

// looksLikeArrow reports whether the '(' at the cursor starts an arrow
// parameter list by scanning to the matching ')' and checking for '=>'.
func (p *parser) looksLikeArrow() bool {
	depth := 0
	for j := p.i; j < len(p.toks); j++ {
		t := p.toks[j]
		if t.kind != tokPunct {
			continue
		}
		switch t.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth == 0 {
				next := p.toks[j+1]
				return next.kind == tokPunct && next.text == "=>"
			}
		}
	}
	return false
}

func (p *parser) parseArrow() (expr, error) {
	pos := p.cur().pos
	p.advance() // (
	var params []pattern
	for !p.isPunct(")") {
		pat, err := p.parsePattern()
		if err != nil {
			return nil, err
		}
		params = append(params, pat)
		if !p.accept(",") {
			break
		}
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	if !p.isPunct("=>") {
		return nil, p.errorf(p.cur(), "expected \"=>\" but found %s", p.cur().describe())
	}
	p.advance()
	return p.parseArrowBody(pos, params)
}

func (p *parser) parseArrowBody(pos position, params []pattern) (expr, error) {
	def := &funcDef{params: params, isArrow: true, pos: pos}
	if p.isPunct("{") {
		body, err := p.parseBlock()
		if err != nil {
			return nil, err
		}
		def.body = body.(blockStmt).body
		return funcExpr{def: def}, nil
	}
	body, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	def.exprBody = body
	return funcExpr{def: def}, nil
}

func (p *parser) parseFunctionExpr() (expr, error) {
	pos := p.advance().pos // function
	def := &funcDef{pos: pos}
	if p.cur().kind == tokIdent && !p.isPunct("(") {
		def.name = p.advance().text
	}
	params, err := p.parseParameters()
	if err != nil {
		return nil, err
	}
	def.params = params
	body, err := p.parseBlock()
	if err != nil {
		return nil, err
	}
	def.body = body.(blockStmt).body
	return funcExpr{def: def}, nil
}

func (p *parser) parseParameters() ([]pattern, error) {
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	var params []pattern
	for !p.isPunct(")") {
		pat, err := p.parsePattern()
		if err != nil {
			return nil, err
		}
		params = append(params, pat)
		if !p.accept(",") {
			break
		}
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	return params, nil
}

func (p *parser) parsePattern() (pattern, error) {
	if p.isPunct("...") {
		p.advance()
		inner, err := p.parsePatternBinding()
		if err != nil {
			return nil, err
		}
		return restPattern{inner: inner}, nil
	}
	pat, err := p.parsePatternBinding()
	if err != nil {
		return nil, err
	}
	if p.accept("=") {
		def, err := p.parseAssign()
		if err != nil {
			return nil, err
		}
		return assignPattern{inner: pat, def: def}, nil
	}
	return pat, nil
}

func (p *parser) parsePatternBinding() (pattern, error) {
	t := p.cur()
	switch {
	case t.kind == tokPunct && t.text == "{":
		return p.parseObjectPattern()
	case t.kind == tokPunct && t.text == "[":
		return p.parseArrayPattern()
	case t.kind == tokIdent:
		p.advance()
		return identPattern{name: t.text}, nil
	}
	return nil, p.errorf(t, "expected binding pattern but found %s", t.describe())
}

func (p *parser) parseObjectPattern() (pattern, error) {
	p.advance() // {
	pat := objPattern{}
	for !p.isPunct("}") {
		if p.isPunct("...") {
			p.advance()
			inner, err := p.parsePatternBinding()
			if err != nil {
				return nil, err
			}
			pat.rest = inner
		} else {
			keyTok := p.cur()
			var key string
			switch keyTok.kind {
			case tokIdent, tokString:
				key = keyTok.text
			case tokNumber:
				key = formatNumber(keyTok.num)
			default:
				return nil, p.errorf(keyTok, "expected property name in object pattern but found %s", keyTok.describe())
			}
			p.advance()
			var valuePat pattern
			if p.accept(":") {
				v, err := p.parsePattern()
				if err != nil {
					return nil, err
				}
				valuePat = v
			} else if p.accept("=") {
				def, err := p.parseAssign()
				if err != nil {
					return nil, err
				}
				valuePat = assignPattern{inner: identPattern{name: key}, def: def}
			} else {
				valuePat = identPattern{name: key}
			}
			pat.props = append(pat.props, objPatternProp{key: key, pat: valuePat})
		}
		if !p.accept(",") {
			break
		}
	}
	if err := p.expectPunct("}"); err != nil {
		return nil, err
	}
	return pat, nil
}

func (p *parser) parseArrayPattern() (pattern, error) {
	p.advance() // [
	pat := arrPattern{}
	for !p.isPunct("]") {
		if p.isPunct("...") {
			p.advance()
			inner, err := p.parsePatternBinding()
			if err != nil {
				return nil, err
			}
			pat.rest = inner
			break
		}
		item, err := p.parsePattern()
		if err != nil {
			return nil, err
		}
		pat.items = append(pat.items, item)
		if !p.accept(",") {
			break
		}
	}
	if err := p.expectPunct("]"); err != nil {
		return nil, err
	}
	return pat, nil
}

func (p *parser) parseArrayLit() (expr, error) {
	p.advance() // [
	lit := arrayLit{}
	for !p.isPunct("]") {
		if p.isPunct(",") {
			p.advance()
			lit.elems = append(lit.elems, nullLit{})
			continue
		}
		if p.isPunct("...") {
			pos := p.advance().pos
			e, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			lit.elems = append(lit.elems, spreadExpr{x: e, pos: pos})
			if !p.accept(",") {
				break
			}
			continue
		}
		e, err := p.parseAssign()
		if err != nil {
			return nil, err
		}
		lit.elems = append(lit.elems, e)
		if !p.accept(",") {
			break
		}
	}
	if err := p.expectPunct("]"); err != nil {
		return nil, err
	}
	return lit, nil
}

func (p *parser) parseObjectLit() (expr, error) {
	pos := p.advance().pos // {
	lit := objectLit{pos: pos}
	for !p.isPunct("}") {
		if p.accept("...") {
			spread, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			lit.props = append(lit.props, objectProp{spread: spread})
			if !p.accept(",") {
				break
			}
			continue
		}
		if p.accept("[") {
			keyExpr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct("]"); err != nil {
				return nil, err
			}
			if err := p.expectPunct(":"); err != nil {
				return nil, err
			}
			val, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			lit.props = append(lit.props, objectProp{keyExpr: keyExpr, val: val})
			if !p.accept(",") {
				break
			}
			continue
		}
		keyTok := p.cur()
		var key string
		switch keyTok.kind {
		case tokIdent, tokString:
			key = keyTok.text
		case tokNumber:
			key = formatNumber(keyTok.num)
		default:
			return nil, p.errorf(keyTok, "expected property name but found %s", keyTok.describe())
		}
		p.advance()
		switch {
		case p.isPunct(":"):
			p.advance()
			val, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			lit.props = append(lit.props, objectProp{key: key, val: val})
		case p.isPunct("("):
			// Method shorthand: { name(a) { ... } }.
			params, err := p.parseParameters()
			if err != nil {
				return nil, err
			}
			body, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			def := &funcDef{name: key, params: params, body: body.(blockStmt).body, pos: keyTok.pos}
			lit.props = append(lit.props, objectProp{key: key, val: funcExpr{def: def}})
		case p.isPunct(",") || p.isPunct("}"):
			// Shorthand property: { title }.
			lit.props = append(lit.props, objectProp{key: key, val: identExpr{name: key, pos: keyTok.pos}})
		default:
			return nil, p.errorf(p.cur(), "expected \":\" or \",\" in object literal but found %s", p.cur().describe())
		}
		if !p.accept(",") {
			break
		}
	}
	if err := p.expectPunct("}"); err != nil {
		return nil, err
	}
	return lit, nil
}
