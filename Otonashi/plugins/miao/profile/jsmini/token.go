package jsmini

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// tokenKind enumerates the lexical categories produced by the lexer.
type tokenKind int

const (
	tokEOF tokenKind = iota
	tokNumber
	tokString
	tokTemplate
	tokRegex
	tokIdent
	tokPunct
)

// position is a 1-based line/column pair used for syntax and runtime errors.
type position struct {
	line int
	col  int
}

func (p position) String() string { return fmt.Sprintf("%d:%d", p.line, p.col) }

// templatePart is one chunk of a template literal: the decoded literal text
// plus the tokens of an optional ${...} substitution.
type templatePart struct {
	lit  string
	expr []token
}

// token is a single lexical unit. Template tokens carry their parts so that
// substitution expressions are lexed eagerly and parsed on demand.
type token struct {
	kind  tokenKind
	text  string
	flags string
	num   float64
	pos   position
	parts []templatePart
}

// describe renders the token for diagnostics such as "expected X but found Y".
func (t token) describe() string {
	switch t.kind {
	case tokEOF:
		return "end of input"
	case tokNumber:
		return "number " + formatNumber(t.num)
	case tokString:
		return "string " + strconv.Quote(t.text)
	case tokTemplate:
		return "template literal"
	case tokRegex:
		return "regex /" + t.text + "/" + t.flags
	default:
		return strconv.Quote(t.text)
	}
}

// SyntaxError reports a parse failure with its source position.
type SyntaxError struct {
	Line int
	Col  int
	Msg  string
}

func (e *SyntaxError) Error() string { return fmt.Sprintf("%d:%d: %s", e.Line, e.Col, e.Msg) }

// lexer turns source text into tokens.
type lexer struct {
	src          string
	off          int
	line         int
	col          int
	regexAllowed bool
}

func newLexer(src string) *lexer { return &lexer{src: src, line: 1, col: 1, regexAllowed: true} }

func (l *lexer) eof() bool { return l.off >= len(l.src) }

func (l *lexer) at(n int) byte {
	if l.off+n >= len(l.src) {
		return 0
	}
	return l.src[l.off+n]
}

// advance consumes one rune and keeps line/column bookkeeping correct.
func (l *lexer) advance() rune {
	if l.eof() {
		return 0
	}
	r, size := utf8.DecodeRuneInString(l.src[l.off:])
	l.off += size
	if r == '\n' {
		l.line++
		l.col = 1
	} else {
		l.col++
	}
	return r
}

func (l *lexer) errorf(pos position, format string, args ...any) error {
	return &SyntaxError{Line: pos.line, Col: pos.col, Msg: fmt.Sprintf(format, args...)}
}

// lexAll tokenizes the whole source eagerly so the parser can look ahead
// freely (arrow function detection needs that).
func lexAll(src string) ([]token, error) {
	l := newLexer(src)
	var out []token
	for {
		t, err := l.next()
		if err != nil {
			return nil, err
		}
		if t.kind == tokEOF {
			out = append(out, t)
			return out, nil
		}
		l.regexAllowed = regexAllowedAfter(t)
		out = append(out, t)
	}
}

func regexAllowedAfter(t token) bool {
	switch t.kind {
	case tokNumber, tokString, tokTemplate, tokRegex:
		return false
	case tokIdent:
		switch t.text {
		case "return", "throw", "typeof", "in", "of", "case", "else", "default", "export":
			return true
		}
		return false
	case tokPunct:
		switch t.text {
		case ")", "]", "++", "--":
			return false
		}
		return true
	}
	return true
}

func (l *lexer) next() (token, error) {
	if err := l.skipSpace(); err != nil {
		return token{}, err
	}
	pos := position{l.line, l.col}
	if l.eof() {
		return token{kind: tokEOF, pos: pos}, nil
	}
	c := l.src[l.off]
	switch {
	case c == '"' || c == '\'':
		s, err := l.readString(c, pos)
		if err != nil {
			return token{}, err
		}
		return token{kind: tokString, text: s, pos: pos}, nil
	case c == '`':
		return l.readTemplate(pos)
	case c == '/' && l.regexAllowed:
		return l.readRegex(pos)
	case isDigit(c) || (c == '.' && isDigit(l.at(1))):
		return l.readNumber(pos)
	case isIdentStart(l):
		start := l.off
		for !l.eof() && isIdentPart(l) {
			l.advance()
		}
		return token{kind: tokIdent, text: l.src[start:l.off], pos: pos}, nil
	}
	return l.readPunct(pos)
}

func (l *lexer) skipSpace() error {
	for !l.eof() {
		c := l.src[l.off]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f' {
			l.advance()
			continue
		}
		if c == '/' && l.at(1) == '/' {
			for !l.eof() && l.src[l.off] != '\n' {
				l.advance()
			}
			continue
		}
		if c == '/' && l.at(1) == '*' {
			pos := position{l.line, l.col}
			l.advance()
			l.advance()
			closed := false
			for !l.eof() {
				if l.src[l.off] == '*' && l.at(1) == '/' {
					l.advance()
					l.advance()
					closed = true
					break
				}
				l.advance()
			}
			if !closed {
				return l.errorf(pos, "unterminated block comment")
			}
			continue
		}
		return nil
	}
	return nil
}

var punct3 = []string{"===", "!==", "**=", "..."}

var punct2 = []string{
	"==", "!=", "<=", ">=", "&&", "||", "??", "=>", "**", "++", "--",
	"+=", "-=", "*=", "/=", "%=",
}

const punct1 = "+-*/%!=<>()[]{},;:?."

func (l *lexer) readPunct(pos position) (token, error) {
	rest := l.src[l.off:]
	if strings.HasPrefix(rest, "?.") && (len(rest) < 3 || !isDigit(rest[2])) {
		l.advance()
		l.advance()
		return token{kind: tokPunct, text: "?.", pos: pos}, nil
	}
	for _, p := range punct3 {
		if strings.HasPrefix(rest, p) {
			for range len(p) {
				l.advance()
			}
			return token{kind: tokPunct, text: p, pos: pos}, nil
		}
	}
	for _, p := range punct2 {
		if strings.HasPrefix(rest, p) {
			l.advance()
			l.advance()
			return token{kind: tokPunct, text: p, pos: pos}, nil
		}
	}
	if strings.IndexByte(punct1, l.src[l.off]) >= 0 {
		l.advance()
		return token{kind: tokPunct, text: rest[:1], pos: pos}, nil
	}
	return token{}, l.errorf(pos, "unexpected character %q", l.src[l.off])
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isIdentStart(l *lexer) bool {
	r, _ := utf8.DecodeRuneInString(l.src[l.off:])
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isIdentPart(l *lexer) bool {
	r, _ := utf8.DecodeRuneInString(l.src[l.off:])
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func (l *lexer) readNumber(pos position) (token, error) {
	start := l.off
	if l.src[l.off] == '0' && (l.at(1) == 'x' || l.at(1) == 'X') {
		l.advance()
		l.advance()
		for !l.eof() && isHexDigit(l.src[l.off]) {
			l.advance()
		}
		text := l.src[start:l.off]
		v, err := strconv.ParseUint(text[2:], 16, 64)
		if err != nil {
			return token{}, l.errorf(pos, "invalid hexadecimal literal %q", text)
		}
		return token{kind: tokNumber, num: float64(v), pos: pos}, nil
	}
	for !l.eof() && isDigit(l.src[l.off]) {
		l.advance()
	}
	if !l.eof() && l.src[l.off] == '.' {
		l.advance()
		for !l.eof() && isDigit(l.src[l.off]) {
			l.advance()
		}
	}
	if !l.eof() && (l.src[l.off] == 'e' || l.src[l.off] == 'E') {
		saveOff, saveLine, saveCol := l.off, l.line, l.col
		l.advance()
		if !l.eof() && (l.src[l.off] == '+' || l.src[l.off] == '-') {
			l.advance()
		}
		if !l.eof() && isDigit(l.src[l.off]) {
			for !l.eof() && isDigit(l.src[l.off]) {
				l.advance()
			}
		} else {
			l.off, l.line, l.col = saveOff, saveLine, saveCol
		}
	}
	text := l.src[start:l.off]
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return token{}, l.errorf(pos, "invalid numeric literal %q", text)
	}
	return token{kind: tokNumber, num: v, pos: pos}, nil
}

func (l *lexer) readString(quote byte, pos position) (string, error) {
	l.advance() // opening quote
	var b strings.Builder
	for {
		if l.eof() {
			return "", l.errorf(pos, "unterminated string literal")
		}
		c := l.src[l.off]
		switch c {
		case quote:
			l.advance()
			return b.String(), nil
		case '\\':
			s, err := l.readEscape()
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case '\n':
			return "", l.errorf(pos, "unterminated string literal")
		default:
			start := l.off
			for !l.eof() && l.src[l.off] != quote && l.src[l.off] != '\\' && l.src[l.off] != '\n' {
				l.advance()
			}
			b.WriteString(l.src[start:l.off])
		}
	}
}

// readEscape decodes one backslash escape sequence.
func (l *lexer) readEscape() (string, error) {
	pos := position{l.line, l.col}
	l.advance() // backslash
	if l.eof() {
		return "", l.errorf(pos, "unterminated escape sequence")
	}
	r, _ := utf8.DecodeRuneInString(l.src[l.off:])
	switch r {
	case 'n':
		l.advance()
		return "\n", nil
	case 't':
		l.advance()
		return "\t", nil
	case 'r':
		l.advance()
		return "\r", nil
	case 'b':
		l.advance()
		return "\b", nil
	case 'f':
		l.advance()
		return "\f", nil
	case 'v':
		l.advance()
		return "\v", nil
	case '0':
		l.advance()
		return "\x00", nil
	case '\\':
		l.advance()
		return "\\", nil
	case '\'':
		l.advance()
		return "'", nil
	case '"':
		l.advance()
		return "\"", nil
	case '`':
		l.advance()
		return "`", nil
	case '$':
		l.advance()
		return "$", nil
	case '\n':
		l.advance()
		return "", nil
	case 'x':
		l.advance()
		hex := ""
		for range 2 {
			if l.eof() || !isHexDigit(l.src[l.off]) {
				return "", l.errorf(pos, "invalid \\x escape sequence")
			}
			hex += string(l.src[l.off])
			l.advance()
		}
		v, err := strconv.ParseUint(hex, 16, 8)
		if err != nil {
			return "", l.errorf(pos, "invalid \\x escape sequence")
		}
		return string(rune(v)), nil
	case 'u':
		l.advance()
		hex := ""
		if !l.eof() && l.src[l.off] == '{' {
			l.advance()
			for !l.eof() && l.src[l.off] != '}' {
				if !isHexDigit(l.src[l.off]) {
					return "", l.errorf(pos, "invalid \\u escape sequence")
				}
				hex += string(l.src[l.off])
				l.advance()
			}
			if l.eof() {
				return "", l.errorf(pos, "invalid \\u escape sequence")
			}
			l.advance() // closing brace
		} else {
			for range 4 {
				if l.eof() || !isHexDigit(l.src[l.off]) {
					return "", l.errorf(pos, "invalid \\u escape sequence")
				}
				hex += string(l.src[l.off])
				l.advance()
			}
		}
		v, err := strconv.ParseUint(hex, 16, 32)
		if err != nil {
			return "", l.errorf(pos, "invalid \\u escape sequence")
		}
		return string(rune(v)), nil
	}
	l.advance()
	return string(r), nil
}

func (l *lexer) readTemplate(pos position) (token, error) {
	l.advance() // opening backtick
	var parts []templatePart
	var lit strings.Builder
	litStart := l.off
	for {
		if l.eof() {
			return token{}, l.errorf(pos, "unterminated template literal")
		}
		c := l.src[l.off]
		switch {
		case c == '`':
			lit.WriteString(l.src[litStart:l.off])
			l.advance()
			parts = append(parts, templatePart{lit: lit.String()})
			return token{kind: tokTemplate, pos: pos, parts: parts}, nil
		case c == '\\':
			lit.WriteString(l.src[litStart:l.off])
			s, err := l.readEscape()
			if err != nil {
				return token{}, err
			}
			lit.WriteString(s)
			litStart = l.off
		case c == '$' && l.at(1) == '{':
			lit.WriteString(l.src[litStart:l.off])
			l.advance()
			l.advance()
			exprToks, err := l.readTemplateExpr(pos)
			if err != nil {
				return token{}, err
			}
			parts = append(parts, templatePart{lit: lit.String(), expr: exprToks})
			lit.Reset()
			litStart = l.off
		default:
			l.advance()
		}
	}
}

func (l *lexer) readRegex(pos position) (token, error) {
	l.advance() // opening '/'
	start := l.off
	inClass := false
	for !l.eof() {
		c := l.src[l.off]
		if c == '\n' || c == '\r' {
			return token{}, l.errorf(pos, "unterminated regex literal")
		}
		if c == '\\' {
			l.advance()
			if l.eof() || l.src[l.off] == '\n' || l.src[l.off] == '\r' {
				return token{}, l.errorf(pos, "unterminated regex literal")
			}
			l.advance()
			continue
		}
		if c == '[' && !inClass {
			inClass = true
			l.advance()
			continue
		}
		if c == ']' && inClass {
			inClass = false
			l.advance()
			continue
		}
		if c == '/' && !inClass {
			pattern := l.src[start:l.off]
			l.advance()
			flagStart := l.off
			for !l.eof() && isIdentPart(l) {
				l.advance()
			}
			return token{kind: tokRegex, text: pattern, flags: l.src[flagStart:l.off], pos: pos}, nil
		}
		l.advance()
	}
	return token{}, l.errorf(pos, "unterminated regex literal")
}

// readTemplateExpr collects the tokens of one ${...} substitution, stopping at
// the brace that closes it.
func (l *lexer) readTemplateExpr(start position) ([]token, error) {
	var out []token
	depth := 0
	l.regexAllowed = true
	for {
		if l.eof() {
			return nil, l.errorf(start, "unterminated template substitution")
		}
		t, err := l.next()
		if err != nil {
			return nil, err
		}
		if t.kind == tokEOF {
			return nil, l.errorf(start, "unterminated template substitution")
		}
		l.regexAllowed = regexAllowedAfter(t)
		if t.kind == tokPunct {
			switch t.text {
			case "{":
				depth++
			case "}":
				if depth == 0 {
					return out, nil
				}
				depth--
			}
		}
		out = append(out, t)
	}
}
