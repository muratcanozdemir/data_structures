package parsegen

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Symbol is a terminal or a nonterminal, by number. 0 is the end of input.
type Symbol int

const end Symbol = 0

type assoc uint8

const (
	left assoc = iota + 1
	right
	nonassoc
)

type precedence struct {
	level int
	assoc assoc
}

type rule struct {
	lhs  Symbol
	rhs  []Symbol
	prec precedence // of its last terminal, or of the one %prec names
}

// Grammar is a set of rules. Rule 0 is start' -> start.
type Grammar struct {
	names    []string
	numbers  map[string]Symbol
	terminal []bool
	rules    []rule
	byLHS    [][]int
	prec     map[Symbol]precedence

	nullable []bool
	empty    []int // of a nullable symbol, a rule by which it derives nothing
	first    []set // the terminals a string from the symbol can begin with
}

// maxRules and maxSymbols bound a grammar, and so the work of making a table.
const (
	maxRules   = 500
	maxSymbols = 500
)

// NewGrammar reads a grammar written as
//
//	%left + -
//	%left * /
//	E -> E + E | E * E | ( E ) | num ;
//
// A name on the left of some rule is a nonterminal, and any other word a
// terminal. The first rule's left side is where parsing starts. An empty
// alternative derives nothing. Precedence lines, which come first, go from the
// loosest to the tightest, and "%prec x" after an alternative gives it that of
// x. A line starting with # is a comment.
func NewGrammar(src string) (*Grammar, error) {
	var words []string
	g := &Grammar{numbers: map[string]Symbol{}, prec: map[Symbol]precedence{}}
	declared := map[string]precedence{}
	level := 0
	for line := range strings.SplitSeq(src, "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0 || strings.HasPrefix(fields[0], "#"):
		case fields[0] == "%left" || fields[0] == "%right" || fields[0] == "%nonassoc":
			level++
			a := map[string]assoc{"%left": left, "%right": right, "%nonassoc": nonassoc}[fields[0]]
			for _, w := range fields[1:] {
				declared[w] = precedence{level, a}
			}
		default:
			words = append(words, fields...)
		}
	}
	type alternative struct {
		lhs  string
		rhs  []string
		prec string
	}
	var alts []alternative
	for len(words) > 0 {
		if len(words) < 2 || words[1] != "->" {
			return nil, fmt.Errorf("parsegen: expected %q to be followed by ->", words[0])
		}
		lhs := words[0]
		words = words[2:]
		a := alternative{lhs: lhs}
		for {
			if len(words) == 0 {
				return nil, fmt.Errorf("parsegen: the rules for %s do not end with ;", lhs)
			}
			w := words[0]
			words = words[1:]
			switch w {
			case "|", ";":
				alts = append(alts, a)
				a = alternative{lhs: lhs}
			case "->":
				return nil, errors.New("parsegen: -> in the middle of a rule")
			case "%prec":
				if len(words) == 0 {
					return nil, errors.New("parsegen: %prec of nothing")
				}
				a.prec, words = words[0], words[1:]
			default:
				a.rhs = append(a.rhs, w)
			}
			if w == ";" {
				break
			}
		}
		if len(alts) > maxRules {
			return nil, errors.New("parsegen: too many rules")
		}
	}
	if len(alts) == 0 {
		return nil, errors.New("parsegen: no rules")
	}
	g.symbol("$", true)
	start := g.symbol("start'", false)
	for _, a := range alts {
		if a.lhs == "$" || a.lhs == "start'" {
			return nil, fmt.Errorf("parsegen: %q is reserved", a.lhs)
		}
		g.symbol(a.lhs, false)
	}
	g.rules = []rule{{lhs: start, rhs: []Symbol{g.numbers[alts[0].lhs]}}}
	for _, a := range alts {
		r := rule{lhs: g.numbers[a.lhs]}
		for _, w := range a.rhs {
			if w == "$" || w == "start'" {
				return nil, fmt.Errorf("parsegen: %q is reserved", w)
			}
			s := g.symbol(w, true)
			r.rhs = append(r.rhs, s)
			if g.terminal[s] {
				r.prec = declared[w] // none, if it has none
			}
		}
		if a.prec != "" {
			p, ok := declared[a.prec]
			if !ok {
				return nil, fmt.Errorf("parsegen: %%prec %s, which has no precedence", a.prec)
			}
			r.prec = p
		}
		g.rules = append(g.rules, r)
	}
	if len(g.names) > maxSymbols {
		return nil, errors.New("parsegen: too many symbols")
	}
	for w, p := range declared {
		if s, ok := g.numbers[w]; ok {
			g.prec[s] = p
		}
	}
	g.byLHS = make([][]int, len(g.names))
	for i, r := range g.rules {
		g.byLHS[r.lhs] = append(g.byLHS[r.lhs], i)
	}
	g.analyse()
	return g, nil
}

// symbol numbers a name. One seen on a left side is never a terminal.
func (g *Grammar) symbol(name string, terminal bool) Symbol {
	if s, ok := g.numbers[name]; ok {
		return s
	}
	s := Symbol(len(g.names))
	g.numbers[name] = s
	g.names = append(g.names, name)
	g.terminal = append(g.terminal, terminal)
	return s
}

// set is a set of terminals.
type set []bool

func (s set) add(other set) (grew bool) {
	for i, in := range other {
		if in && !s[i] {
			s[i], grew = true, true
		}
	}
	return grew
}

// ANCHOR: first

// analyse finds which symbols can derive nothing, and what each can begin with,
// by applying the rules until nothing more follows.
func (g *Grammar) analyse() {
	n := len(g.names)
	g.nullable = make([]bool, n)
	g.empty = make([]int, n)
	g.first = make([]set, n)
	for s := range n {
		g.first[s] = make(set, n)
		if g.terminal[s] {
			g.first[s][s] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for i, r := range g.rules {
			all := true
			for _, s := range r.rhs {
				changed = g.first[r.lhs].add(g.first[s]) || changed
				if !g.nullable[s] {
					all = false
					break
				}
			}
			if all && !g.nullable[r.lhs] {
				// Every symbol of this rule was found nullable before,
				// so following these rules cannot go in a circle.
				g.nullable[r.lhs], g.empty[r.lhs], changed = true, i, true
			}
		}
	}
}

// ANCHOR_END: first

// Name is a symbol's name.
func (g *Grammar) Name(s Symbol) string { return g.names[s] }

// show writes a rule with a dot before position at, or none if at is negative.
func (g *Grammar) show(r int, at int) string {
	words := []string{g.names[g.rules[r].lhs], "->"}
	for i, s := range g.rules[r].rhs {
		if i == at {
			words = append(words, ".")
		}
		words = append(words, g.names[s])
	}
	if at == len(g.rules[r].rhs) {
		words = append(words, ".")
	}
	return strings.Join(words, " ")
}

// terminals turns words into symbols.
func (g *Grammar) terminals(tokens []string) ([]Symbol, error) {
	out := make([]Symbol, len(tokens))
	for i, t := range tokens {
		s, ok := g.numbers[t]
		if !ok || !g.terminal[s] || s == end {
			return nil, &SyntaxError{At: i, Token: t}
		}
		out[i] = s
	}
	return out, nil
}

// SyntaxError says that the input is not of the grammar, and where that showed.
type SyntaxError struct {
	At       int // the token, from 0; the number of tokens if it ended too soon
	Token    string
	Expected []string
}

func (e *SyntaxError) Error() string {
	what := fmt.Sprintf("unexpected %q", e.Token)
	if e.Token == "" {
		what = "unexpected end"
	}
	if len(e.Expected) > 0 {
		slices.Sort(e.Expected)
		what += ", expected " + strings.Join(e.Expected, " or ")
	}
	return fmt.Sprintf("parsegen: token %d: %s", e.At+1, what)
}

// Tree is a parse: a token, or a rule's left side over the trees of its right.
type Tree struct {
	Symbol   string
	Children []*Tree // nil for a token
	Rule     int     // which rule, from 1, for a nonterminal
}

// emptyTree is a parse of nothing as a nullable symbol.
func (g *Grammar) emptyTree(s Symbol) *Tree {
	r := g.empty[s]
	t := &Tree{Symbol: g.names[s], Rule: r, Children: []*Tree{}}
	for _, x := range g.rules[r].rhs {
		t.Children = append(t.Children, g.emptyTree(x))
	}
	return t
}

// String writes a tree as nested lists: (E (E num) + (E num)).
func (t *Tree) String() string {
	if t.Rule == 0 {
		return t.Symbol
	}
	var out strings.Builder
	out.WriteString("(" + t.Symbol)
	for _, c := range t.Children {
		out.WriteString(" " + c.String())
	}
	out.WriteString(")")
	return out.String()
}
