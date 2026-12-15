// Package zkc is a small typed language that compiles to the zkvm's assembly,
// so that a program written in it can be run and proved.
//
//	input n
//	let a = 0
//	let b = 1
//	while n != 0 {
//		let t = a + b
//		a = b
//		b = t
//		n = n - 1
//	}
//	output a
//
// There are two types, u32 and bool, and arrays of u32 of a size fixed when
// they are declared. Everything else (no functions, no division) follows from
// what the machine has: eight registers, 63 instructions, one halt.
package zkc

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

type kind int

const (
	u32 kind = iota
	boolean
)

func (k kind) String() string { return [...]string{"u32", "bool"}[k] }

// Expressions.
type (
	expr   interface{ at() int }
	pos    int // the source line
	numLit struct {
		pos
		v uint32
	}
	boolLit struct {
		pos
		v bool
	}
	ident struct {
		pos
		name string
	}
	index struct {
		pos
		name string
		i    expr
	}
	secretCall struct{ pos }
	not        struct {
		pos
		x expr
	}
	binary struct {
		pos
		op   string
		l, r expr
	}
)

func (p pos) at() int { return int(p) }

// Statements.
type (
	stmt interface{ at() int }
	let  struct {
		pos
		name  string
		typ   *kind // the declared type, if there is one
		size  int   // of an array, else 0
		value expr
	}
	assign struct {
		pos
		name  string
		index expr // nil unless an element
		value expr
	}
	ifStmt struct {
		pos
		cond      expr
		then, els []stmt
	}
	while struct {
		pos
		cond expr
		body []stmt
	}
	output struct {
		pos
		values []expr
	}
)

type tree struct {
	inputs []string
	body   []stmt
}

type token struct {
	text string
	line int
}

type parser struct {
	tokens []token
	next   int
}

type syntaxError struct{ error }

func lex(source string) ([]token, error) {
	var out []token
	line := 1
	runes := []rune(source)
	for i := 0; i < len(runes); {
		c := runes[i]
		switch {
		case c == '\n':
			line++
			i++
		case unicode.IsSpace(c):
			i++
		case c == '/' && i+1 < len(runes) && runes[i+1] == '/':
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
		case unicode.IsLetter(c) || c == '_' || unicode.IsDigit(c):
			j := i
			for j < len(runes) && (unicode.IsLetter(runes[j]) || unicode.IsDigit(runes[j]) || runes[j] == '_') {
				j++
			}
			out = append(out, token{string(runes[i:j]), line})
			i = j
		default:
			two := ""
			if i+1 < len(runes) {
				two = string(runes[i : i+2])
			}
			switch two {
			case "==", "!=", "<=", ">=", "&&", "||":
				out = append(out, token{two, line})
				i += 2
				continue
			}
			if !strings.ContainsRune("+-*<>!=(){}[],:", c) {
				return nil, fmt.Errorf("zkc: line %d: unexpected %q", line, c)
			}
			out = append(out, token{string(c), line})
			i++
		}
	}
	return out, nil
}

func parseSource(source string) (t tree, err error) {
	tokens, err := lex(source)
	if err != nil {
		return tree{}, err
	}
	p := &parser{tokens: tokens}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(syntaxError)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	if p.peek() == "input" {
		p.next++
		for {
			t.inputs = append(t.inputs, p.name())
			if !p.accept(",") {
				break
			}
		}
	}
	for p.peek() != "" {
		t.body = append(t.body, p.statement())
	}
	return t, nil
}

func (p *parser) line() int {
	if p.next < len(p.tokens) {
		return p.tokens[p.next].line
	}
	if len(p.tokens) > 0 {
		return p.tokens[len(p.tokens)-1].line
	}
	return 1
}

func (p *parser) fail(format string, args ...any) {
	panic(syntaxError{fmt.Errorf("zkc: line %d: "+format, append([]any{p.line()}, args...)...)})
}

func (p *parser) peek() string {
	if p.next < len(p.tokens) {
		return p.tokens[p.next].text
	}
	return ""
}

func (p *parser) accept(text string) bool {
	if p.peek() == text {
		p.next++
		return true
	}
	return false
}

func (p *parser) expect(text string) {
	if !p.accept(text) {
		p.fail("expected %q, found %q", text, p.peek())
	}
}

var keywords = map[string]bool{
	"input": true, "let": true, "if": true, "else": true, "while": true, "output": true,
	"true": true, "false": true, "secret": true, "u32": true, "bool": true,
}

func (p *parser) name() string {
	w := p.peek()
	if w == "" || keywords[w] || !(unicode.IsLetter(rune(w[0])) || w[0] == '_') {
		p.fail("expected a name, found %q", w)
	}
	p.next++
	return w
}

func (p *parser) typeName() kind {
	switch w := p.peek(); w {
	case "u32":
		p.next++
		return u32
	case "bool":
		p.next++
		return boolean
	default:
		p.fail("expected u32 or bool, found %q", w)
		return 0
	}
}

func (p *parser) block() []stmt {
	p.expect("{")
	var body []stmt
	for p.peek() != "}" {
		if p.peek() == "" {
			p.fail("a block is not closed")
		}
		body = append(body, p.statement())
	}
	p.next++
	return body
}

func (p *parser) statement() stmt {
	at := pos(p.line())
	switch p.peek() {
	case "let":
		p.next++
		s := let{pos: at, name: p.name()}
		if p.accept(":") {
			if p.accept("[") {
				n, err := strconv.Atoi(p.peek())
				if err != nil || n < 1 {
					p.fail("an array needs a size, found %q", p.peek())
				}
				p.next++
				p.expect("]")
				if p.typeName() != u32 {
					p.fail("arrays hold u32")
				}
				s.size = n
				return s
			}
			k := p.typeName()
			s.typ = &k
		}
		p.expect("=")
		s.value = p.expression()
		return s
	case "if":
		p.next++
		s := ifStmt{pos: at, cond: p.expression(), then: p.block()}
		if p.accept("else") {
			if p.peek() == "if" {
				s.els = []stmt{p.statement()}
			} else {
				s.els = p.block()
			}
		}
		return s
	case "while":
		p.next++
		return while{pos: at, cond: p.expression(), body: p.block()}
	case "output":
		p.next++
		s := output{pos: at}
		for {
			s.values = append(s.values, p.expression())
			if !p.accept(",") {
				return s
			}
		}
	}
	s := assign{pos: at, name: p.name()}
	if p.accept("[") {
		s.index = p.expression()
		p.expect("]")
	}
	p.expect("=")
	s.value = p.expression()
	return s
}

// Binary operators, loosest first.
var levels = [][]string{{"||"}, {"&&"}, {"==", "!="}, {"<", "<=", ">", ">="}, {"+", "-"}, {"*"}}

func (p *parser) expression() expr { return p.level(0) }

func (p *parser) level(n int) expr {
	if n == len(levels) {
		return p.unary()
	}
	left := p.level(n + 1)
	for {
		op := ""
		for _, candidate := range levels[n] {
			if p.peek() == candidate {
				op = candidate
			}
		}
		if op == "" {
			return left
		}
		at := pos(p.line())
		p.next++
		left = fold(binary{at, op, left, p.level(n + 1)})
	}
}

// fold computes arithmetic on two numbers now, as the machine would.
func fold(b binary) expr {
	l, lok := b.l.(numLit)
	r, rok := b.r.(numLit)
	if !lok || !rok {
		return b
	}
	switch b.op {
	case "+":
		return numLit{b.pos, l.v + r.v}
	case "-":
		return numLit{b.pos, l.v - r.v}
	case "*":
		return numLit{b.pos, l.v * r.v}
	}
	return b
}

func (p *parser) unary() expr {
	at := pos(p.line())
	if p.accept("!") {
		return not{at, p.unary()}
	}
	if p.accept("(") {
		e := p.expression()
		p.expect(")")
		return e
	}
	w := p.peek()
	switch {
	case w == "true" || w == "false":
		p.next++
		return boolLit{at, w == "true"}
	case w == "secret":
		p.next++
		p.expect("(")
		p.expect(")")
		return secretCall{at}
	case w != "" && unicode.IsDigit(rune(w[0])):
		n, err := strconv.ParseUint(w, 0, 32)
		if err != nil {
			p.fail("%q is not a 32-bit number", w)
		}
		p.next++
		return numLit{at, uint32(n)}
	}
	name := p.name()
	if p.accept("[") {
		i := p.expression()
		p.expect("]")
		return index{at, name, i}
	}
	return ident{at, name}
}
