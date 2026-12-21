package parsegen

import (
	"errors"
	"slices"
)

// entry is an item with where in the input its rule began.
type entry struct {
	item
	from int
}

// maxInput bounds the input of Earley's algorithm, whose work can grow with the
// cube of it.
const maxInput = 2000

// how records the way an item was first reached: from which item, by moving
// over a token, over a nonterminal that another item finished, or over one that
// is empty. All of those were there before it, so following them back ends.
type how struct {
	at, item int  // the item before this one
	kind     byte // 't' token, 'c' completed, 'e' empty
	child    int  // for 'c', the item that finished, in the same set as this
}

// Forest is what Earley's algorithm found: all the parses of an input.
type Forest struct {
	g      *Grammar
	tokens []string
	input  []Symbol
	sets   [][]entry
	back   [][]how
	start  int // the finished item in the last set
	// done[s][i] lists the places where a string of nonterminal s beginning at
	// i may end.
	done  map[Symbol]map[int][]int
	Items int // made, a measure of the work
}

// ANCHOR: earley

// Parse finds every parse of the tokens. There is one set of items for each
// place in the input, holding every rule that could be under way there. Three
// steps fill them: predict adds the rules of a nonterminal that is wanted, scan
// moves over a token, and complete moves on the items that were waiting for a
// nonterminal that has just been finished.
func (g *Grammar) Parse(tokens []string) (_ *Forest, err error) {
	defer func() {
		result := "parsed"
		if err != nil {
			result = "refused"
		}
		parses.Inc("earley", result)
	}()
	input, err := g.terminals(tokens)
	if err != nil {
		return nil, err
	}
	if len(input) > maxInput {
		return nil, errors.New("parsegen: the input is too long")
	}
	f := &Forest{g: g, tokens: tokens, input: input, done: map[Symbol]map[int][]int{},
		sets: make([][]entry, len(input)+1), back: make([][]how, len(input)+1)}
	seen := make([]map[entry]int, len(input)+1)
	for i := range seen {
		seen[i] = map[entry]int{}
	}
	add := func(at int, e entry, h how) {
		if _, ok := seen[at][e]; !ok {
			seen[at][e] = len(f.sets[at])
			f.sets[at] = append(f.sets[at], e)
			f.back[at] = append(f.back[at], h)
			f.Items++
		}
	}
	finished := map[[3]int]bool{}
	add(0, entry{item{0, 0}, 0}, how{})
	for at := range f.sets {
		for i := 0; i < len(f.sets[at]); i++ { // the set grows as it is read
			e := f.sets[at][i]
			rhs := g.rules[e.rule].rhs
			switch {
			case e.dot < len(rhs) && !g.terminal[rhs[e.dot]]:
				for _, r := range g.byLHS[rhs[e.dot]] { // predict
					add(at, entry{item{r, 0}, at}, how{})
				}
				// A nonterminal that can be empty may be skipped at once: its
				// completion here can come before this item (Aycock and
				// Horspool, 2002).
				if g.nullable[rhs[e.dot]] {
					add(at, entry{item{e.rule, e.dot + 1}, e.from}, how{at, i, 'e', 0})
				}
			case e.dot < len(rhs):
				if at < len(input) && input[at] == rhs[e.dot] { // scan
					add(at+1, entry{item{e.rule, e.dot + 1}, e.from}, how{at, i, 't', 0})
				}
			default: // complete
				lhs := g.rules[e.rule].lhs
				if key := [3]int{int(lhs), e.from, at}; !finished[key] {
					finished[key] = true
					if f.done[lhs] == nil {
						f.done[lhs] = map[int][]int{}
					}
					f.done[lhs][e.from] = append(f.done[lhs][e.from], at)
				}
				for j := 0; j < len(f.sets[e.from]); j++ {
					w := f.sets[e.from][j]
					if r := g.rules[w.rule].rhs; w.dot < len(r) && r[w.dot] == lhs {
						add(at, entry{item{w.rule, w.dot + 1}, w.from}, how{e.from, j, 'c', i})
					}
				}
			}
		}
		if at < len(input) && len(f.sets[at+1]) == 0 {
			return nil, g.expected(f.sets[at], at, tokens)
		}
	}
	var ok bool
	if f.start, ok = seen[len(input)][entry{item{0, 1}, 0}]; !ok {
		return nil, g.expected(f.sets[len(input)], len(input), tokens)
	}
	return f, nil
}

// ANCHOR_END: earley

// tree builds the parse that the item i of set at stands for, by going back to
// where its rule began.
func (f *Forest) tree(at, i int) *Tree {
	e := f.sets[at][i]
	rhs := f.g.rules[e.rule].rhs
	children := make([]*Tree, e.dot)
	for dot := e.dot; dot > 0; dot-- {
		h := f.back[at][i]
		switch h.kind {
		case 't':
			children[dot-1] = &Tree{Symbol: f.tokens[h.at]}
		case 'c':
			children[dot-1] = f.tree(at, h.child)
		case 'e':
			children[dot-1] = f.g.emptyTree(rhs[dot-1])
		}
		at, i = h.at, h.item
	}
	return &Tree{Symbol: f.g.names[f.g.rules[e.rule].lhs], Rule: e.rule, Children: children}
}

func (g *Grammar) expected(set []entry, at int, tokens []string) error {
	e := &SyntaxError{At: at}
	if at < len(tokens) {
		e.Token = tokens[at]
	}
	seen := map[Symbol]bool{}
	for _, it := range set {
		if rhs := g.rules[it.rule].rhs; it.dot < len(rhs) && g.terminal[rhs[it.dot]] && !seen[rhs[it.dot]] {
			seen[rhs[it.dot]] = true
			e.Expected = append(e.Expected, g.names[rhs[it.dot]])
		}
	}
	return e
}

// MaxTrees is where counting stops: an ambiguous grammar can have more parses
// of a short input than there is time to count, or infinitely many.
const MaxTrees = 1000

type span struct {
	s        Symbol
	from, to int
}

// counter counts parses over spans, remembering each.
type counter struct {
	f    *Forest
	memo map[span]int
	open map[span]bool // being counted
}

// ANCHOR: count

// count is the number of trees of symbol s over the tokens from i to j. A span
// that needs itself has infinitely many.
func (c *counter) count(k span) int {
	if c.f.g.terminal[k.s] {
		if k.to == k.from+1 && k.from < len(c.f.input) && c.f.input[k.from] == k.s {
			return 1
		}
		return 0
	}
	if n, ok := c.memo[k]; ok {
		return n
	}
	if c.open[k] {
		return MaxTrees
	}
	c.open[k] = true
	total := 0
	for _, r := range c.f.g.byLHS[k.s] {
		total = min(total+c.sequence(c.f.g.rules[r].rhs, k.from, k.to, map[[2]int]int{}), MaxTrees)
	}
	delete(c.open, k)
	c.memo[k] = total
	return total
}

// sequence counts the ways a right side can cover a span.
func (c *counter) sequence(rhs []Symbol, from, to int, memo map[[2]int]int) int {
	if len(rhs) == 0 {
		if from == to {
			return 1
		}
		return 0
	}
	key := [2]int{len(rhs), from}
	if total, known := memo[key]; known {
		return total
	}
	var ends []int
	switch s := rhs[0]; {
	case c.f.g.terminal[s]:
		if from < to {
			ends = []int{from + 1}
		}
	default:
		ends = c.f.done[s][from]
		// An empty string of s is found by prediction, and may not be listed.
		if c.f.g.nullable[s] && !slices.Contains(ends, from) {
			ends = append([]int{from}, ends...)
		}
	}
	total := 0
	for _, mid := range ends {
		if mid > to {
			continue
		}
		// The rest first: if it cannot be done, what s covers is not asked.
		if rest := c.sequence(rhs[1:], mid, to, memo); rest > 0 {
			total = min(total+c.count(span{rhs[0], from, mid})*rest, MaxTrees)
		}
	}
	memo[key] = total
	return total
}

// ANCHOR_END: count

// Trees is how many ways the input can be parsed, up to MaxTrees, and one of
// them.
func (f *Forest) Trees() (int, *Tree) {
	c := &counter{f: f, memo: map[span]int{}, open: map[span]bool{}}
	n := c.count(span{f.g.rules[0].rhs[0], 0, len(f.input)})
	// The finished start' -> start . holds the tree of the start symbol.
	return n, f.tree(len(f.input), f.start).Children[0]
}
