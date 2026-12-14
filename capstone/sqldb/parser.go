package sqldb

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// A Value is an int64 or a string.
type Value any

type column struct {
	Name string
	Text bool // otherwise INT
}

type condition struct {
	column, op string
	value      Value
}

type statement struct {
	kind    string // create, index, analyze, insert, select, update, delete
	table   string
	explain bool

	columns []column // create
	primary string
	index   string // column to index

	values []Value // insert

	fields  []field // select; empty means *
	joins   []join
	where   []condition // joined by AND
	groupBy []string
	orderBy *field
	desc    bool
	limit   int // -1 means none

	set map[string]Value // update
}

// field is a column, or an aggregate of one.
type field struct {
	function string // "", "count", "sum", "min" or "max"
	column   string // empty for COUNT(*)
}

func (f field) String() string {
	switch {
	case f.function == "":
		return f.column
	case f.column == "":
		return f.function
	}
	return f.function + "(" + f.column + ")"
}

type join struct {
	table string
	on    [][2]string // pairs of columns that must be equal
}

type parser struct {
	tokens []token
	at     int
	err    error
}

func (p *parser) peek() token {
	if p.at < len(p.tokens) {
		return p.tokens[p.at]
	}
	return token{}
}

func (p *parser) next() token {
	t := p.peek()
	p.at++
	return t
}

func (p *parser) fail(format string, args ...any) {
	if p.err == nil {
		p.err = fmt.Errorf(format, args...)
	}
}

// accept consumes the next token if it is the given keyword or punctuation.
func (p *parser) accept(text string) bool {
	t := p.peek()
	if (t.kind == 'w' || t.kind == 'p') && strings.EqualFold(t.text, text) {
		p.at++
		return true
	}
	return false
}

func (p *parser) expect(texts ...string) {
	for _, text := range texts {
		if !p.accept(text) {
			p.fail("expected %s near %q", strings.ToUpper(text), p.peek().text)
		}
	}
}

func (p *parser) name() string {
	t := p.next()
	if t.kind != 'w' {
		p.fail("expected a name, got %q", t.text)
	}
	return strings.ToLower(t.text)
}

func (p *parser) value() Value {
	t := p.next()
	switch t.kind {
	case 's':
		return t.text
	case 'n':
		n, err := strconv.ParseInt(t.text, 10, 64)
		if err != nil {
			p.fail("number out of range: %s", t.text)
		}
		return n
	}
	p.fail("expected a value, got %q", t.text)
	return nil
}

func (p *parser) field() field {
	name := p.name()
	if !slices.Contains([]string{"count", "sum", "min", "max"}, name) || !p.accept("(") {
		return field{column: name} // which may be a column called, say, count
	}
	f := field{function: name}
	if name == "count" {
		p.expect("*")
	} else {
		f.column = p.name()
	}
	p.expect(")")
	return f
}

// list parses items separated by commas.
func (p *parser) list(item func()) {
	for {
		item()
		if p.err != nil || !p.accept(",") {
			return
		}
	}
}

func (p *parser) where(s *statement) {
	if !p.accept("where") {
		return
	}
	for {
		c := condition{column: p.name()}
		c.op = p.next().text
		if !slices.Contains([]string{"=", "<", ">", "<=", ">="}, c.op) {
			p.fail("unknown operator %q", c.op)
		}
		c.value = p.value()
		s.where = append(s.where, c)
		if p.err != nil || !p.accept("and") {
			return
		}
	}
}

func parse(input string) (statement, error) {
	tokens, err := lex(input)
	if err != nil {
		return statement{}, err
	}
	p := &parser{tokens: tokens}
	s := statement{limit: -1, explain: p.accept("explain")}
	switch {
	case p.accept("create"):
		if p.accept("index") {
			s.kind = "index"
			p.expect("on")
			s.table = p.name()
			p.expect("(")
			s.index = p.name()
			p.expect(")")
			break
		}
		s.kind = "create"
		p.expect("table")
		s.table = p.name()
		p.expect("(")
		p.list(func() {
			c := column{Name: p.name()}
			switch kind := p.name(); kind {
			case "text":
				c.Text = true
			case "int":
			default:
				p.fail("unknown type %q", kind)
			}
			if p.accept("primary") {
				p.expect("key")
				if s.primary != "" {
					p.fail("only one primary key")
				}
				s.primary = c.Name
			}
			s.columns = append(s.columns, c)
		})
		p.expect(")")
	case p.accept("insert"):
		s.kind = "insert"
		p.expect("into")
		s.table = p.name()
		p.expect("values", "(")
		p.list(func() { s.values = append(s.values, p.value()) })
		p.expect(")")
	case p.accept("analyze"):
		s.kind = "analyze"
		s.table = p.name()
	case p.accept("select"):
		s.kind = "select"
		if !p.accept("*") {
			p.list(func() { s.fields = append(s.fields, p.field()) })
		}
		p.expect("from")
		s.table = p.name()
		for p.err == nil && p.accept("join") {
			j := join{table: p.name()}
			p.expect("on")
			for {
				left := p.name()
				p.expect("=")
				j.on = append(j.on, [2]string{left, p.name()})
				if p.err != nil || !p.accept("and") {
					break
				}
			}
			s.joins = append(s.joins, j)
		}
		p.where(&s)
		if p.accept("group") {
			p.expect("by")
			p.list(func() { s.groupBy = append(s.groupBy, p.name()) })
		}
		if p.accept("order") {
			p.expect("by")
			by := p.field()
			s.orderBy = &by
			s.desc = p.accept("desc")
			if !s.desc {
				p.accept("asc")
			}
		}
		if p.accept("limit") {
			n, ok := p.value().(int64)
			if !ok || n < 0 {
				p.fail("LIMIT needs a number")
			}
			s.limit = int(n)
		}
	case p.accept("update"):
		s.kind, s.set = "update", map[string]Value{}
		s.table = p.name()
		p.expect("set")
		p.list(func() {
			name := p.name()
			p.expect("=")
			s.set[name] = p.value()
		})
		p.where(&s)
	case p.accept("delete"):
		s.kind = "delete"
		p.expect("from")
		s.table = p.name()
		p.where(&s)
	default:
		return s, errors.New("expected CREATE, ANALYZE, INSERT, SELECT, UPDATE or DELETE")
	}
	p.accept(";")
	if p.err == nil && p.at < len(p.tokens) {
		p.fail("unexpected %q", p.peek().text)
	}
	return s, p.err
}
