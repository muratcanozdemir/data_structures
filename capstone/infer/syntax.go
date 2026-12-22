package infer

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Error is a fault in a program, with where it is.
type Error struct {
	Line, Column int
	Message      string
}

func (e *Error) Error() string { return fmt.Sprintf("%d:%d: %s", e.Line, e.Column, e.Message) }

type pos struct{ line, column int }

func (p pos) errorf(format string, args ...any) error {
	return &Error{p.line, p.column, fmt.Sprintf(format, args...)}
}

type token struct {
	text string // empty at the end of the program
	pos
}

func isName(r rune) bool { return r == '_' || r == '\'' || unicode.IsLetter(r) || unicode.IsDigit(r) }

var symbols = []string{";;", "->", "::", "==", "(", ")", "[", "]", ",", "=", "<", "+", "-", "*", "/", "|"}

func lex(src string) ([]token, error) {
	var out []token
	at := pos{1, 1}
	for len(src) > 0 {
		n := 0
		switch r := rune(src[0]); {
		case r == '\n':
			src, at = src[1:], pos{at.line + 1, 1}
			continue
		case r == ' ' || r == '\t' || r == '\r':
			src, at.column = src[1:], at.column+1
			continue
		case r == '#': // a comment, to the end of the line
			if end := strings.IndexByte(src, '\n'); end >= 0 {
				src = src[end:]
				continue
			}
			src = ""
			continue
		case r < 0x80 && isName(r) && r != '\'':
			for n < len(src) && src[n] < 0x80 && isName(rune(src[n])) {
				n++
			}
		default:
			for _, s := range symbols {
				if strings.HasPrefix(src, s) {
					n = len(s)
					break
				}
			}
			if n == 0 {
				return nil, at.errorf("unexpected %q", src[:1])
			}
		}
		out = append(out, token{src[:n], at})
		src, at.column = src[n:], at.column+n
	}
	return append(out, token{"", at}), nil
}

var keywords = map[string]bool{"fun": true, "let": true, "rec": true, "in": true, "if": true,
	"then": true, "else": true, "match": true, "with": true, "true": true, "false": true}

type expr interface{ at() pos }

type (
	number struct {
		pos
		value int
	}
	boolean struct {
		pos
		value bool
	}
	variable struct {
		pos
		name string
	}
	function struct {
		pos
		param string
		body  expr
	}
	apply struct {
		pos
		fun, arg expr
	}
	let struct {
		pos
		rec         bool
		name        string
		value, body expr // body is nil in a definition at the top level
	}
	cond struct {
		pos
		test, then, other expr
	}
	binary struct {
		pos
		op          string // + - * / == < :: or , for a pair
		left, right expr
	}
	empty struct{ pos }
	match struct {
		pos
		list, empty  expr
		head, tail   string
		notEmptyCase expr
	}
)

func (p pos) at() pos { return p }

// maxDepth bounds how deeply expressions may nest, so that a long program of
// brackets is refused and does not overflow the stack.
const maxDepth = 2000

type parser struct {
	tokens []token
	depth  int
}

func (p *parser) peek() token { return p.tokens[0] }

func (p *parser) next() token {
	t := p.tokens[0]
	if t.text != "" {
		p.tokens = p.tokens[1:]
	}
	return t
}

func (p *parser) accept(text string) bool {
	if p.peek().text == text {
		p.next()
		return true
	}
	return false
}

func (p *parser) expect(text string) error {
	if t := p.peek(); !p.accept(text) {
		return t.errorf("expected %q, found %q", text, t.text)
	}
	return nil
}

func (p *parser) name() (string, error) {
	t := p.next()
	if t.text == "" || keywords[t.text] || !unicode.IsLetter(rune(t.text[0])) && t.text[0] != '_' {
		return "", t.errorf("expected a name, found %q", t.text)
	}
	return t.text, nil
}

// parse reads a program: definitions, and perhaps a last expression.
func parse(src string) (defs []*let, last expr, err error) {
	tokens, err := lex(src)
	if err != nil {
		return nil, nil, err
	}
	p := &parser{tokens: tokens}
	for p.peek().text != "" && last == nil {
		e, err := p.expression()
		if err != nil {
			return nil, nil, err
		}
		if d, ok := e.(*let); ok && d.body == nil {
			defs = append(defs, d)
		} else {
			last = e
		}
		p.accept(";;")
	}
	if t := p.peek(); t.text != "" {
		return nil, nil, t.errorf("expected the end of the program, found %q", t.text)
	}
	return defs, last, nil
}

func (p *parser) expression() (expr, error) {
	if p.depth++; p.depth > maxDepth {
		return nil, p.peek().errorf("nested too deeply")
	}
	defer func() { p.depth-- }()
	switch t := p.peek(); t.text {
	case "let":
		return p.let()
	case "fun":
		p.next()
		defer func(depth int) { p.depth = depth }(p.depth)
		params, err := p.parameters("->")
		if err != nil {
			return nil, err
		}
		if len(params) == 0 {
			return nil, t.errorf("a function needs a parameter")
		}
		body, err := p.expression()
		if err != nil {
			return nil, err
		}
		return lambdas(t.pos, params, body), nil
	case "if":
		p.next()
		var parts [3]expr
		for i, word := range []string{"", "then", "else"} {
			if i > 0 {
				if err := p.expect(word); err != nil {
					return nil, err
				}
			}
			e, err := p.expression()
			if err != nil {
				return nil, err
			}
			parts[i] = e
		}
		return &cond{t.pos, parts[0], parts[1], parts[2]}, nil
	case "match":
		return p.match()
	}
	return p.operators(0)
}

// parameters reads names up to the word that ends them. Each makes a function
// around the body, so each counts as a level of nesting, which the caller takes
// back when it has read the body.
func (p *parser) parameters(end string) ([]string, error) {
	var params []string
	for !p.accept(end) {
		if p.depth++; p.depth > maxDepth {
			return nil, p.peek().errorf("nested too deeply")
		}
		name, err := p.name()
		if err != nil {
			return nil, err
		}
		params = append(params, name)
	}
	return params, nil
}

func lambdas(at pos, params []string, body expr) expr {
	for _, param := range slices.Backward(params) {
		body = &function{at, param, body}
	}
	return body
}

func (p *parser) let() (expr, error) {
	t := p.next()
	d := &let{pos: t.pos, rec: p.accept("rec")}
	var err error
	if d.name, err = p.name(); err != nil {
		return nil, err
	}
	depth := p.depth
	params, err := p.parameters("=")
	if err != nil {
		return nil, err
	}
	if d.value, err = p.expression(); err != nil {
		return nil, err
	}
	p.depth = depth // what follows "in" is not inside the parameters
	d.value = lambdas(t.pos, params, d.value)
	if _, ok := d.value.(*function); d.rec && !ok {
		return nil, t.errorf("let rec can only define a function")
	}
	if p.accept("in") {
		if d.body, err = p.expression(); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// match reads: match list with [] -> a | head :: tail -> b
func (p *parser) match() (expr, error) {
	t := p.next()
	m := &match{pos: t.pos}
	var err error
	if m.list, err = p.expression(); err != nil {
		return nil, err
	}
	for _, word := range []string{"with", "[", "]", "->"} {
		if err := p.expect(word); err != nil {
			return nil, err
		}
	}
	if m.empty, err = p.expression(); err != nil {
		return nil, err
	}
	if err := p.expect("|"); err != nil {
		return nil, err
	}
	if m.head, err = p.name(); err != nil {
		return nil, err
	}
	if err := p.expect("::"); err != nil {
		return nil, err
	}
	if m.tail, err = p.name(); err != nil {
		return nil, err
	}
	if err := p.expect("->"); err != nil {
		return nil, err
	}
	m.notEmptyCase, err = p.expression()
	return m, err
}

// levels are the binary operators from the loosest to the tightest.
var levels = []map[string]bool{{"==": true, "<": true}, {"::": true}, {"+": true, "-": true}, {"*": true, "/": true}}

func (p *parser) operators(level int) (expr, error) {
	if level == len(levels) {
		return p.application()
	}
	left, err := p.operators(level + 1)
	for n := 0; err == nil && levels[level][p.peek().text]; n++ {
		t := p.next()
		if p.depth+n > maxDepth {
			return nil, t.errorf("nested too deeply")
		}
		var right expr
		if t.text == "::" { // to the right: 1 :: 2 :: []
			if p.depth++; p.depth > maxDepth {
				return nil, t.errorf("nested too deeply")
			}
			right, err = p.operators(level)
			p.depth--
		} else {
			right, err = p.operators(level + 1)
		}
		left = &binary{t.pos, t.text, left, right}
	}
	return left, err
}

func startsAtom(t string) bool {
	return t != "" && (t == "(" || t == "[" || t == "true" || t == "false" || !keywords[t] && isName(rune(t[0])))
}

func (p *parser) application() (expr, error) {
	e, err := p.atom()
	for n := 0; err == nil && startsAtom(p.peek().text); n++ {
		t := p.peek()
		if p.depth+n > maxDepth {
			return nil, t.errorf("nested too deeply")
		}
		var arg expr
		arg, err = p.atom()
		e = &apply{t.pos, e, arg}
	}
	return e, err
}

func (p *parser) atom() (expr, error) {
	t := p.peek()
	switch {
	case p.accept("true"), p.accept("false"):
		return &boolean{t.pos, t.text == "true"}, nil
	case p.accept("("):
		e, err := p.expression()
		if err != nil {
			return nil, err
		}
		if p.accept(",") {
			second, err := p.expression()
			if err != nil {
				return nil, err
			}
			e = &binary{t.pos, ",", e, second}
		}
		return e, p.expect(")")
	case p.accept("["):
		var items []expr
		for !p.accept("]") {
			if len(items) > 0 {
				if err := p.expect(","); err != nil {
					return nil, err
				}
			}
			if len(items) >= maxDepth {
				return nil, t.errorf("list too long to write out")
			}
			item, err := p.expression()
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		var list expr = &empty{t.pos}
		for _, item := range slices.Backward(items) {
			list = &binary{t.pos, "::", item, list}
		}
		return list, nil
	case t.text != "" && unicode.IsDigit(rune(t.text[0])):
		p.next()
		n, err := strconv.Atoi(t.text)
		if err != nil {
			return nil, t.errorf("bad number %q", t.text)
		}
		return &number{t.pos, n}, nil
	}
	name, err := p.name()
	return &variable{t.pos, name}, err
}
