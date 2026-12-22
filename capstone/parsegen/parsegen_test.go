package parsegen

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func build(t *testing.T, src string) (*Grammar, *Table) {
	t.Helper()
	g, err := NewGrammar(src)
	if err != nil {
		t.Fatal(err)
	}
	table, err := NewTable(g)
	if err != nil {
		t.Fatal(err)
	}
	return g, table
}

const calculator = `
%nonassoc <
%left + -
%left * /
%right ^
%right negate
E -> E + E | E - E | E * E | E / E | E ^ E | E < E
   | - E %prec negate | ( E ) | num ;`

func TestPrecedence(t *testing.T) {
	_, table := build(t, calculator)
	if len(table.Conflicts) != 0 || table.Resolved == 0 {
		t.Fatalf("%d resolved, left: %v", table.Resolved, table.Conflicts)
	}
	for in, want := range map[string]string{
		"num + num * num": "(E (E num) + (E (E num) * (E num)))",
		"num - num - num": "(E (E (E num) - (E num)) - (E num))",
		"num ^ num ^ num": "(E (E num) ^ (E (E num) ^ (E num)))",
		"- num ^ num":     "(E (E - (E num)) ^ (E num))",
		"- num + num":     "(E (E - (E num)) + (E num))",
	} {
		tree, err := table.Parse(strings.Fields(in))
		if err != nil || tree.String() != want {
			t.Errorf("%s: %v %v, want %s", in, tree, err, want)
		}
	}
	// Comparisons do not chain.
	var syntax *SyntaxError
	if _, err := table.Parse(strings.Fields("num < num < num")); !errors.As(err, &syntax) || syntax.At != 3 {
		t.Errorf("chained comparison: %v", err)
	}
}

func TestLALRNotSLR(t *testing.T) {
	// The textbook grammar that needs lookaheads by state, not by symbol.
	_, table := build(t, "S -> L = R | R ; L -> * R | id ; R -> L ;")
	if len(table.Conflicts) != 0 || table.States() != 10 {
		t.Errorf("%d states, %v", table.States(), table.Conflicts)
	}
	// LR(1) but not LALR(1): merging states with the same items mixes their
	// lookaheads.
	_, table = build(t, "S -> a A d | b B d | a B e | b A e ; A -> c ; B -> c ;")
	if len(table.Conflicts) != 2 || table.Conflicts[0].Kind != "reduce/reduce" {
		t.Errorf("%v", table.Conflicts)
	}
}

func TestDanglingElse(t *testing.T) {
	g, table := build(t, "S -> if S | if S else S | x ;")
	if len(table.Conflicts) != 1 || table.Conflicts[0].Kind != "shift/reduce" || table.Conflicts[0].Token != "else" {
		t.Fatalf("%v", table.Conflicts)
	}
	in := strings.Fields("if if x else x")
	f, err := g.Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := f.Trees(); n != 2 {
		t.Errorf("%d parses", n)
	}
	// The shift is taken: else goes with the nearer if.
	tree, err := table.Parse(in)
	if err != nil || tree.String() != "(S if (S if (S x) else (S x)))" {
		t.Errorf("%v %v", tree, err)
	}
}

func TestAmbiguity(t *testing.T) {
	g, err := NewGrammar("E -> E + E | num ;")
	if err != nil {
		t.Fatal(err)
	}
	for terms, want := range map[int]int{1: 1, 2: 1, 3: 2, 4: 5, 5: 14, 6: 42, 12: MaxTrees} {
		f, err := g.Parse(strings.Fields("num" + strings.Repeat(" + num", terms-1)))
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := f.Trees(); n != want {
			t.Errorf("%d terms: %d parses, want %d", terms, n, want)
		}
	}
	// A rule that leads to itself gives parses without end.
	g, _ = NewGrammar("A -> A | a ;")
	f, err := g.Parse([]string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if n, tree := f.Trees(); n != MaxTrees || tree == nil {
		t.Errorf("%d %v", n, tree)
	}
}

func TestErrorMessages(t *testing.T) {
	g, table := build(t, "S -> ( S ) | x ;")
	for in, want := range map[string]string{
		"( x":   "token 3: unexpected end, expected )",
		"x )":   `token 2: unexpected ")"`,
		"( y )": `token 2: unexpected "y"`,
		"":      "expected ( or x",
	} {
		_, lalr := table.Parse(strings.Fields(in))
		_, earley := g.Parse(strings.Fields(in))
		for _, err := range []error{lalr, earley} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%q: %v, want %q", in, err, want)
			}
		}
	}
}

func TestBadGrammars(t *testing.T) {
	for _, src := range []string{"", "S", "S -> a", "S -> a -> b ;", "$ -> a ;", "S -> $ ;", "S -> a %prec ;",
		"S -> a %prec z ;", "S -> " + strings.Repeat("a | ", 600) + "a ;"} {
		if _, err := NewGrammar(src); err == nil {
			t.Errorf("%.40q was accepted", src)
		}
	}
}

// random writes a small grammar, with empty rules and loops.
func random(rng *rand.Rand) string {
	nonterminals := []string{"S", "A", "B"}[:1+rng.IntN(3)]
	symbols := append([]string{"a", "b", "c"}[:1+rng.IntN(3)], nonterminals...)
	var out strings.Builder
	for _, n := range nonterminals {
		var alts []string
		for range 1 + rng.IntN(3) {
			var rhs []string
			for range rng.IntN(4) {
				rhs = append(rhs, symbols[rng.IntN(len(symbols))])
			}
			alts = append(alts, strings.Join(rhs, " "))
		}
		out.WriteString(n + " -> " + strings.Join(alts, " | ") + " ;\n")
	}
	return out.String()
}

// language is every string of at most max tokens that the grammar derives,
// found by applying the rules to sets of strings until none grows.
func language(g *Grammar, max int) map[string]bool {
	sets := make([]map[string]bool, len(g.names))
	for s := range sets {
		sets[s] = map[string]bool{}
		if g.terminal[s] {
			sets[s][g.names[s]+" "] = true
		}
	}
	length := func(s string) int { return strings.Count(s, " ") }
	for changed := true; changed; {
		changed = false
		for _, r := range g.rules {
			made := []string{""}
			for _, x := range r.rhs {
				var longer []string
				for _, a := range made {
					for b := range sets[x] {
						if length(a)+length(b) <= max {
							longer = append(longer, a+b)
						}
					}
				}
				made = longer
			}
			for _, w := range made {
				if !sets[r.lhs][w] {
					sets[r.lhs][w], changed = true, true
				}
			}
		}
	}
	return sets[g.rules[0].rhs[0]]
}

func all(alphabet []string, max int) []string {
	out := []string{""}
	for from, n := 0, 0; n < max; n++ {
		to := len(out)
		for _, s := range out[from:to] {
			for _, a := range alphabet {
				out = append(out, s+a+" ")
			}
		}
		from = to
	}
	return out
}

// Both parsers against the definition. Earley must accept exactly the strings
// of the language, whatever the grammar. So must the table of a grammar without
// conflicts, and such a grammar gives each string one parse.
func TestAgainstTheLanguage(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	const max = 5
	tables, ambiguous := 0, 0
	for n := range 3000 {
		src := random(rng)
		g, table := build(t, src)
		want := language(g, max)
		var alphabet []string
		for s, name := range g.names {
			if g.terminal[s] && Symbol(s) != end {
				alphabet = append(alphabet, name)
			}
		}
		// A table is only promised for a grammar with no conflicts, in which
		// every nonterminal derives something.
		clean := len(table.Conflicts) == 0 && productive(g)
		if clean {
			tables++
		}
		for _, w := range all(alphabet, max) {
			tokens := strings.Fields(w)
			f, err := g.Parse(tokens)
			if (err == nil) != want[w] {
				t.Fatalf("grammar %d, %q: Earley says %v, the language %v\n%s", n, w, err, want[w], src)
			}
			trees := 0
			if f != nil {
				var tree *Tree
				trees, tree = f.Trees()
				if trees < 1 || tree == nil || leaves(tree) != w {
					t.Fatalf("grammar %d, %q: %d trees, %v\n%s", n, w, trees, tree, src)
				}
				if trees > 1 {
					ambiguous++
				}
			}
			if !clean {
				continue
			}
			tree, err := table.Parse(tokens)
			if (err == nil) != want[w] {
				t.Fatalf("grammar %d, %q: the table says %v, the language %v\n%s", n, w, err, want[w], src)
			}
			if err == nil && (leaves(tree) != w || trees != 1) {
				t.Fatalf("grammar %d, %q: %v, with %d parses, and no conflict\n%s", n, w, tree, trees, src)
			}
		}
	}
	if tables < 400 || ambiguous < 1000 {
		t.Errorf("%d grammars with tables, %d ambiguous strings: the test is too weak", tables, ambiguous)
	}
}

func leaves(t *Tree) string {
	if t.Rule == 0 {
		return t.Symbol + " "
	}
	out := ""
	for _, c := range t.Children {
		out += leaves(c)
	}
	return out
}

// productive reports whether every nonterminal derives some string.
func productive(g *Grammar) bool {
	ok := make([]bool, len(g.names))
	copy(ok, g.terminal)
	for range g.names {
		for _, r := range g.rules {
			all := true
			for _, s := range r.rhs {
				all = all && ok[s]
			}
			ok[r.lhs] = ok[r.lhs] || all
		}
	}
	for _, x := range ok {
		if !x {
			return false
		}
	}
	return true
}

func TestLongInput(t *testing.T) {
	g, table := build(t, "L -> L x | x ;")
	tokens := strings.Fields(strings.Repeat("x ", maxInput))
	if _, err := table.Parse(tokens); err != nil {
		t.Fatal(err)
	}
	f, err := g.Parse(tokens)
	if err != nil || f.Items > 10*maxInput {
		t.Fatalf("%v: items %s", err, strconv.Itoa(f.Items))
	}
	if _, err := g.Parse(append(tokens, "x")); err == nil {
		t.Error("too long an input was accepted")
	}
}

// A rule has the precedence of its last terminal, so one whose last terminal
// has none does not borrow that of an earlier one.
func TestRulePrecedenceIsTheLastTerminals(t *testing.T) {
	_, table := build(t, "%left +\nE -> E + E x E | E + E | n ;")
	for _, c := range table.Conflicts {
		if slices.Contains(c.Reducts, "E -> E + E x E") {
			return
		}
	}
	t.Fatalf("precedence settled it: conflicts %v", table.Conflicts)
}
