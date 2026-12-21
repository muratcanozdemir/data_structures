package ssa

import (
	"fmt"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

// physical registers are numbered 0 to k-1 among the virtual ones.
const k = zkvm.Registers

// mov is the instruction that only moves; it has no place in SSA form.
const mov Op = Phi + 1

// line is an instruction with virtual registers. d is -1 if it writes none.
type line struct {
	op   Op
	imm  uint32
	d    int
	args []int
}

type chunk struct {
	lines   []line
	kind    Kind
	control int   // the register a branch tests
	results []int // the registers a return keeps
	succs   []int
}

type code struct {
	chunks []*chunk
	next   int          // the next virtual register
	short  map[int]bool // made by spilling: not to be spilled again
}

func (c *code) register() int {
	c.next++
	return c.next - 1
}

// ANCHOR: lower

// lower takes a function out of SSA form. Each value gets a virtual register,
// and each phi becomes copies at the ends of the blocks that lead to it. An
// edge from a block with two ways out to one with two ways in gets a block of
// its own, to hold the copies for that edge only.
func lower(f *Func) *code {
	c := &code{next: k, short: map[int]bool{}}
	registers := map[*Value]int{}
	register := func(v *Value) int {
		r, ok := registers[v]
		if !ok {
			r = c.register()
			registers[v] = r
		}
		return r
	}
	blocks := order(f)
	index := map[*Block]int{}
	for i, b := range blocks {
		index[b] = i
		c.chunks = append(c.chunks, &chunk{kind: b.Kind})
	}
	var inputs []*Value
	for _, b := range blocks {
		to := c.chunks[index[b]]
		for _, v := range b.Values {
			switch v.Op {
			case Phi: // handled from the predecessors
			case Input:
				inputs = append(inputs, v)
			default:
				l := line{op: v.Op, imm: v.Imm, d: -1}
				for _, a := range v.Args {
					l.args = append(l.args, register(a))
				}
				if v.Op != Store {
					l.d = register(v)
				}
				to.lines = append(to.lines, l)
			}
		}
		if b.Control != nil {
			to.control = register(b.Control)
		}
		for _, s := range b.Succs {
			to.succs = append(to.succs, index[s])
		}
	}
	// The inputs are in the first registers when the program starts.
	var entry []line
	for _, v := range inputs {
		entry = append(entry, line{op: mov, d: register(v), args: []int{int(v.Imm)}})
	}
	c.chunks[0].lines = append(entry, c.chunks[0].lines...)

	for i, b := range blocks {
		if len(b.Preds) == 0 {
			continue
		}
		for n, p := range b.Preds {
			var copies []line
			for _, v := range b.Values {
				if v.Op == Phi {
					copies = append(copies, line{op: mov, d: register(v), args: []int{register(v.Args[n])}})
				}
			}
			copies = c.sequence(copies)
			if len(copies) == 0 {
				continue
			}
			from := c.chunks[index[p]]
			if len(from.succs) > 1 {
				edge := &chunk{kind: Jump, succs: []int{i}}
				c.chunks = append(c.chunks, edge)
				from.succs[slices.Index(from.succs, i)] = len(c.chunks) - 1
				from = edge
			}
			from.lines = append(from.lines, copies...)
		}
	}
	// Outputs go to the first registers.
	for i, b := range blocks {
		if b.Kind != Return {
			continue
		}
		to := c.chunks[i]
		var moves []line
		for n, r := range b.Results {
			moves = append(moves, line{op: mov, d: n, args: []int{register(r)}})
			to.results = append(to.results, n)
		}
		to.lines = append(to.lines, c.sequence(moves)...)
	}
	return c
}

// ANCHOR_END: lower

// liveness finds, for each chunk, the registers whose values are still to be
// read when it ends.
func (c *code) liveness() []map[int]bool {
	in := make([]map[int]bool, len(c.chunks))
	out := make([]map[int]bool, len(c.chunks))
	for i := range in {
		in[i], out[i] = map[int]bool{}, map[int]bool{}
	}
	for changed := true; changed; {
		changed = false
		for i := len(c.chunks) - 1; i >= 0; i-- {
			ch := c.chunks[i]
			for _, s := range ch.succs {
				for r := range in[s] {
					out[i][r] = true
				}
			}
			live := map[int]bool{}
			for r := range out[i] {
				live[r] = true
			}
			if ch.kind == Branch {
				live[ch.control] = true
			}
			for _, r := range ch.results {
				live[r] = true
			}
			for j := len(ch.lines) - 1; j >= 0; j-- {
				l := ch.lines[j]
				delete(live, l.d)
				for _, a := range l.args {
					live[a] = true
				}
			}
			for r := range live {
				if !in[i][r] {
					in[i][r], changed = true, true
				}
			}
		}
	}
	return out
}

// ANCHOR: sequence

// sequence orders moves that are to happen all at once. One whose destination
// no other still has to read can go now. When every destination is still to be
// read, they go in circles, and one value is set aside to break the circle.
func (c *code) sequence(moves []line) (out []line) {
	moves = slices.DeleteFunc(moves, func(m line) bool { return m.d == m.args[0] })
	for len(moves) > 0 {
		at := slices.IndexFunc(moves, func(m line) bool {
			return !slices.ContainsFunc(moves, func(other line) bool { return other.args[0] == m.d })
		})
		if at >= 0 {
			out = append(out, moves[at])
			moves = slices.Delete(moves, at, at+1)
			continue
		}
		t := c.register()
		out = append(out, line{op: mov, d: t, args: []int{moves[0].d}})
		for i := range moves {
			if moves[i].args[0] == moves[0].d {
				moves[i].args = []int{t}
			}
		}
	}
	return out
}

// ANCHOR_END: sequence

// ANCHOR: coalesce

// coalesce gives the two sides of a move one register, so that the move goes,
// wherever that cannot make the graph harder to colour: either the joined node
// has fewer than k neighbours that are themselves hard to colour (Briggs), or,
// joining with a physical register, each neighbour of the other side already
// conflicts with it or is easy to colour (George).
func (c *code) coalesce() {
	g := c.graph()
	for again := true; again; {
		again = false
		safe := func(a, b int) bool {
			if a < k {
				for t := range g[b] {
					if t >= k && len(g[t]) >= k && !g[t][a] {
						return false
					}
				}
				return true
			}
			hard := 0
			seen := map[int]bool{}
			for _, x := range []int{a, b} {
				for t := range g[x] {
					if !seen[t] && (t < k || len(g[t]) >= k) {
						hard++
					}
					seen[t] = true
				}
			}
			return hard < k
		}
	search:
		for _, ch := range c.chunks {
			for _, l := range ch.lines {
				if l.op != mov {
					continue
				}
				a, b := min(l.d, l.args[0]), max(l.d, l.args[0])
				if a != b && b >= k && !g[a][b] && !c.short[a] && !c.short[b] && safe(a, b) {
					c.rename(b, a)
					// The joined node conflicts with what either did.
					for t := range g[b] {
						delete(g[t], b)
						g[t][a], g[a][t] = true, true
					}
					clear(g[b])
					again = true
					break search // the lines have changed
				}
			}
		}
	}
}

func (c *code) rename(from, to int) {
	swap := func(r *int) {
		if *r == from {
			*r = to
		}
	}
	for _, ch := range c.chunks {
		swap(&ch.control)
		for i := range ch.lines {
			swap(&ch.lines[i].d)
			for j := range ch.lines[i].args {
				swap(&ch.lines[i].args[j])
			}
		}
		ch.lines = slices.DeleteFunc(ch.lines, func(l line) bool { return l.op == mov && l.d == l.args[0] })
	}
}

// ANCHOR_END: coalesce

// ANCHOR: colour

// graph has an edge between two registers whose values are needed at once.
func (c *code) graph() []map[int]bool {
	g := make([]map[int]bool, c.next)
	for i := range g {
		g[i] = map[int]bool{}
	}
	join := func(a, b int) {
		if a != b {
			g[a][b], g[b][a] = true, true
		}
	}
	out := c.liveness()
	for i, ch := range c.chunks {
		live := out[i]
		if ch.kind == Branch {
			live[ch.control] = true
		}
		for _, r := range ch.results {
			live[r] = true
		}
		for j := len(ch.lines) - 1; j >= 0; j-- {
			l := ch.lines[j]
			if l.d >= 0 {
				for r := range live {
					// The two sides of a move hold the same value, and may
					// share a register.
					if l.op != mov || r != l.args[0] {
						join(l.d, r)
					}
				}
				delete(live, l.d)
			}
			for _, a := range l.args {
				live[a] = true
			}
		}
	}
	return g
}

// colour gives each virtual register one of the k physical ones, or lists those
// that must be spilled. A node with fewer than k neighbours can always be
// coloured, so it is taken out of the graph and coloured last. When none is
// left, one is taken out in hope: its neighbours may turn out to share colours.
func (c *code) colour() (colours []int, spill []int) {
	g := c.graph()
	uses := make([]int, c.next)
	used := make([]bool, c.next)
	for _, ch := range c.chunks {
		if ch.kind == Branch {
			uses[ch.control]++
			used[ch.control] = true
		}
		for _, l := range ch.lines {
			for _, a := range l.args {
				uses[a]++
				used[a] = true
			}
			if l.d >= 0 {
				used[l.d] = true
			}
		}
	}
	degree := make([]int, c.next)
	removed := make([]bool, c.next)
	for r := k; r < c.next; r++ {
		degree[r], removed[r] = len(g[r]), !used[r]
	}
	var stack []int
	for {
		pick, best := -1, 0.0
		for r := k; r < c.next; r++ {
			if removed[r] {
				continue
			}
			if degree[r] < k {
				pick = r
				break
			}
			// The cheapest to spill for the room it makes.
			cost := float64(uses[r]+1) / float64(degree[r])
			if c.short[r] {
				cost += 1e9
			}
			if pick < 0 || cost < best {
				pick, best = r, cost
			}
		}
		if pick < 0 {
			break
		}
		removed[pick] = true
		stack = append(stack, pick)
		for n := range g[pick] {
			degree[n]--
		}
	}
	colours = make([]int, c.next)
	for r := range colours {
		colours[r] = -1
		if r < k {
			colours[r] = r
		}
	}
	for i := len(stack) - 1; i >= 0; i-- {
		r := stack[i]
		var taken [k]bool
		for n := range g[r] {
			if colours[n] >= 0 {
				taken[colours[n]] = true
			}
		}
		// From the top, to leave the registers that inputs and outputs use.
		choose := -1
		for x := k - 1; choose < 0 && x >= 0; x-- {
			if !taken[x] {
				choose = x
			}
		}
		if choose < 0 {
			spill = append(spill, r)
			continue
		}
		colours[r] = choose
	}
	return colours, spill
}

// ANCHOR_END: colour

// ANCHOR: spill

// spill keeps a register's value at an address instead: it is stored after it
// is computed and loaded again before each use, so that it is in a register
// only for an instant. A constant need not be stored: it is made again.
func (c *code) spill(r int, address uint32) {
	var constant *line
	defs := 0
	for _, ch := range c.chunks {
		for i := range ch.lines {
			if ch.lines[i].d == r {
				defs++
				if ch.lines[i].op == Const {
					l := ch.lines[i]
					constant = &l
				}
			}
		}
	}
	remake := defs == 1 && constant != nil
	short := func() int {
		t := c.register()
		c.short[t] = true
		return t
	}
	reload := func(out []line) ([]line, int) {
		t := short()
		if remake {
			return append(out, line{op: Const, imm: constant.imm, d: t}), t
		}
		a := short()
		return append(out, line{op: Const, imm: address, d: a}, line{op: Load, d: t, args: []int{a}}), t
	}
	for _, ch := range c.chunks {
		var out []line
		for _, l := range ch.lines {
			if remake && l.d == r {
				continue
			}
			if slices.Contains(l.args, r) {
				var t int
				out, t = reload(out)
				l.args = slices.Clone(l.args)
				for i := range l.args {
					if l.args[i] == r {
						l.args[i] = t
					}
				}
			}
			if l.d == r {
				t, a := short(), short()
				l.d = t
				out = append(out, l, line{op: Const, imm: address, d: a}, line{op: Store, d: -1, args: []int{a, t}})
				continue
			}
			out = append(out, l)
		}
		if ch.kind == Branch && ch.control == r {
			out, ch.control = reload(out)
		}
		ch.lines = out
	}
}

// ANCHOR_END: spill

// Stats says what compiling a function came to.
type Stats struct {
	Instructions int // of assembly
	Spills       int // values kept in memory
}

// Compile turns a function into zkvm assembly. The function is not changed.
func Compile(f *Func) (string, Stats, error) {
	var stats Stats
	compiles.Inc()
	results := 0
	for _, b := range f.Blocks {
		results = max(results, len(b.Results))
	}
	if results > k {
		return "", stats, fmt.Errorf("ssa: %d results, and %d registers", results, k)
	}
	c := lower(f)
	c.coalesce()
	address := uint32(zkvm.Addresses)
	for {
		colours, spill := c.colour()
		if len(spill) == 0 {
			asm, n := c.assemble(colours, results)
			stats.Instructions = n
			spilled.Add(float64(stats.Spills))
			return asm, stats, nil
		}
		// One at a time: spilling one often makes room for the others.
		r := spill[len(spill)-1]
		if c.short[r] || r < k || int(address) <= f.Reserved {
			return "", stats, fmt.Errorf("ssa: the program needs more registers than there are")
		}
		address--
		c.spill(r, address)
		stats.Spills++
	}
}
