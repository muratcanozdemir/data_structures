package parsegen

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// item is a rule with a dot: how far into it the parser is.
type item struct{ rule, dot int }

type state struct {
	kernel []item // those that are not at the start of a rule, or are rule 0
	next   map[Symbol]int
	look   []set // for each kernel item, the terminals that may follow its rule
}

type action struct {
	kind byte // 's' shift, 'r' reduce, 'a' accept, 'e' error by %nonassoc
	to   int  // the state, or the rule
}

// Conflict is two steps that the table could take in one state on one token.
type Conflict struct {
	State   int
	Token   string
	Kind    string // "shift/reduce" or "reduce/reduce"
	Reducts []string
}

func (c Conflict) String() string {
	return fmt.Sprintf("state %d, on %s: %s (%s)", c.State, c.Token, c.Kind, strings.Join(c.Reducts, "; "))
}

// Table is an LALR(1) parser.
type Table struct {
	g         *Grammar
	actions   []map[Symbol]action
	gotos     []map[Symbol]int
	Conflicts []Conflict // those no precedence settled; the shift, or the earlier rule, is taken
	Resolved  int        // those precedence did
}

// States is the number of states.
func (t *Table) States() int { return len(t.actions) }

const maxStates = 2000

// ANCHOR: closure

// closure1 adds to items that carry their lookaheads every rule that may begin
// where a dot is before a nonterminal, with what may follow it there.
func (g *Grammar) closure1(items map[item]set) {
	work := make([]item, 0, len(items))
	for it := range items {
		work = append(work, it)
	}
	for len(work) > 0 {
		it := work[len(work)-1]
		work = work[:len(work)-1]
		rhs := g.rules[it.rule].rhs
		if it.dot >= len(rhs) || g.terminal[rhs[it.dot]] {
			continue
		}
		// What may follow the nonterminal: what can begin the rest of the rule,
		// and, if the rest can be empty, what may follow the rule itself.
		follow := make(set, len(g.names))
		rest := true
		for _, s := range rhs[it.dot+1:] {
			follow.add(g.first[s])
			if !g.nullable[s] {
				rest = false
				break
			}
		}
		if rest {
			follow.add(items[it])
		}
		for _, r := range g.byLHS[rhs[it.dot]] {
			to := item{r, 0}
			have, ok := items[to]
			if !ok {
				have = make(set, len(g.names))
				items[to] = have
			}
			if have.add(follow) || !ok {
				work = append(work, to)
			}
		}
	}
}

// ANCHOR_END: closure

func compareItems(a, b item) int {
	if a.rule != b.rule {
		return a.rule - b.rule
	}
	return a.dot - b.dot
}

func sorted(items map[item]set) []item {
	out := make([]item, 0, len(items))
	for it := range items {
		out = append(out, it)
	}
	slices.SortFunc(out, compareItems)
	return out
}

// automaton builds the LR(0) states: the sets of items the parser can be in,
// and which token or nonterminal leads from one to another.
func (g *Grammar) automaton() ([]*state, error) {
	states := []*state{{kernel: []item{{0, 0}}}}
	known := map[string]int{fmt.Sprint(states[0].kernel): 0}
	for i := 0; i < len(states); i++ {
		s := states[i]
		closed := map[item]set{}
		for _, it := range s.kernel {
			closed[it] = make(set, len(g.names))
		}
		g.closure1(closed)
		kernels := map[Symbol][]item{}
		var symbols []Symbol
		for _, it := range sorted(closed) {
			if rhs := g.rules[it.rule].rhs; it.dot < len(rhs) {
				x := rhs[it.dot]
				if kernels[x] == nil {
					symbols = append(symbols, x)
				}
				kernels[x] = append(kernels[x], item{it.rule, it.dot + 1})
			}
		}
		slices.Sort(symbols)
		s.next = map[Symbol]int{}
		for _, x := range symbols {
			slices.SortFunc(kernels[x], compareItems)
			key := fmt.Sprint(kernels[x])
			to, ok := known[key]
			if !ok {
				to = len(states)
				if to >= maxStates {
					return nil, errors.New("parsegen: too many states")
				}
				known[key] = to
				states = append(states, &state{kernel: kernels[x]})
			}
			s.next[x] = to
		}
	}
	return states, nil
}

// ANCHOR: lookaheads

// lookaheads finds what may follow each item. A lookahead comes to an item
// either from a rule in the state before it, or along from the same rule there.
// Both are found by closing each state's items over what they have, and passing
// the result to the states they lead to, until nothing grows.
func (g *Grammar) lookaheads(states []*state) {
	for _, s := range states {
		s.look = make([]set, len(s.kernel))
		for i := range s.look {
			s.look[i] = make(set, len(g.names))
		}
	}
	states[0].look[0][end] = true
	for changed := true; changed; {
		changed = false
		for _, s := range states {
			closed := map[item]set{}
			for i, it := range s.kernel {
				closed[it] = slices.Clone(s.look[i])
			}
			g.closure1(closed)
			for it, look := range closed {
				rhs := g.rules[it.rule].rhs
				if it.dot == len(rhs) {
					continue
				}
				to := states[s.next[rhs[it.dot]]]
				i, _ := slices.BinarySearchFunc(to.kernel, item{it.rule, it.dot + 1}, compareItems)
				changed = to.look[i].add(look) || changed
			}
		}
	}
}

// ANCHOR_END: lookaheads

// NewTable makes the LALR(1) table of a grammar.
func NewTable(g *Grammar) (*Table, error) {
	states, err := g.automaton()
	if err != nil {
		return nil, err
	}
	g.lookaheads(states)
	t := &Table{g: g}
	for n, s := range states {
		actions, gotos := map[Symbol]action{}, map[Symbol]int{}
		t.actions, t.gotos = append(t.actions, actions), append(t.gotos, gotos)
		for x, to := range s.next {
			if g.terminal[x] {
				actions[x] = action{'s', to}
			} else {
				gotos[x] = to
			}
		}
		closed := map[item]set{}
		for i, it := range s.kernel {
			closed[it] = slices.Clone(s.look[i])
		}
		g.closure1(closed)
		for _, it := range sorted(closed) {
			if it.dot < len(g.rules[it.rule].rhs) {
				continue
			}
			for x, in := range closed[it] {
				if in {
					t.reduce(n, Symbol(x), it.rule)
				}
			}
		}
	}
	return t, nil
}

// ANCHOR: conflicts

// reduce enters a reduction in the table, or settles what is in the way. Rules
// come in order, so of two reductions the earlier rule is already there.
func (t *Table) reduce(n int, x Symbol, r int) {
	g := t.g
	new := action{'r', r}
	if r == 0 {
		new = action{kind: 'a'}
	}
	old, taken := t.actions[n][x]
	switch {
	case !taken:
		t.actions[n][x] = new
	case old.kind == 's':
		rule, token := g.rules[r].prec, g.prec[x]
		if rule.level == 0 || token.level == 0 {
			t.conflict(n, x, "shift/reduce", r)
			return
		}
		t.Resolved++
		switch {
		case rule.level > token.level || rule.level == token.level && token.assoc == left:
			t.actions[n][x] = new
		case rule.level == token.level && token.assoc == nonassoc:
			t.actions[n][x] = action{kind: 'e'}
		}
	case old.kind == 'e':
	default:
		t.conflict(n, x, "reduce/reduce", old.to, r)
	}
}

// ANCHOR_END: conflicts

func (t *Table) conflict(n int, x Symbol, kind string, rules ...int) {
	c := Conflict{State: n, Token: t.g.names[x], Kind: kind}
	for _, r := range rules {
		c.Reducts = append(c.Reducts, t.g.show(r, -1))
	}
	t.Conflicts = append(t.Conflicts, c)
}

// maxSteps bounds a parse: a table made despite conflicts can reduce for ever.
const maxSteps = 1 << 20

// ANCHOR: parse

// Parse runs the table over the tokens: it shifts them onto a stack, and when
// the top of the stack is the right side of a rule, reduces it to the left.
func (t *Table) Parse(tokens []string) (_ *Tree, err error) {
	defer func() {
		result := "parsed"
		if err != nil {
			result = "refused"
		}
		parses.Inc("lalr", result)
	}()
	input, err := t.g.terminals(tokens)
	if err != nil {
		return nil, err
	}
	states, trees := []int{0}, []*Tree{}
	for at, steps := 0, 0; ; steps++ {
		if steps > maxSteps+8*len(input) {
			return nil, errors.New("parsegen: the table goes round for ever on this input")
		}
		x := end
		if at < len(input) {
			x = input[at]
		}
		switch a := t.actions[states[len(states)-1]][x]; a.kind {
		case 's':
			trees = append(trees, &Tree{Symbol: tokens[at]})
			states = append(states, a.to)
			at++
		case 'r':
			r := t.g.rules[a.to]
			n := len(r.rhs)
			node := &Tree{Symbol: t.g.names[r.lhs], Rule: a.to, Children: slices.Clone(trees[len(trees)-n:])}
			trees = append(trees[:len(trees)-n], node)
			states = states[:len(states)-n]
			states = append(states, t.gotos[states[len(states)-1]][r.lhs])
		case 'a':
			return trees[0], nil
		default:
			return nil, t.refuse(states[len(states)-1], at, tokens)
		}
	}
}

// ANCHOR_END: parse

func (t *Table) refuse(state, at int, tokens []string) error {
	e := &SyntaxError{At: at}
	if at < len(tokens) {
		e.Token = tokens[at]
	}
	for x, a := range t.actions[state] {
		if a.kind == 'e' {
			continue
		}
		name := t.g.names[x]
		if x == end {
			name = "the end"
		}
		e.Expected = append(e.Expected, name)
	}
	return e
}
