package epaxos

import (
	"cmp"
	"slices"
)

// executor runs committed commands. The log gives every replica the same
// graph, so every replica that follows these rules runs interfering commands
// in the same order.
type executor struct {
	done  []int             // in each row, every slot below this has been run
	ran   map[Instance]bool // run, at or above done
	data  map[string]string
	order map[string][]Instance // the commands run on each key, in order
}

func newExecutor(n int) executor {
	return executor{done: make([]int, n), ran: map[Instance]bool{}, data: map[string]string{}, order: map[string][]Instance{}}
}

func (e *executor) has(i Instance) bool { return i.Slot < e.done[i.Replica] || e.ran[i] }

// execute runs what can be run, and calls report with each command and what it
// read. A command can be run when everything it comes after is committed.
func (r *replica) execute(report func(Instance, Command, string)) {
	for again := true; again; {
		again = false
		// frontier[row] is the first slot of the row that is not committed: only
		// below it are the commands on a key all known.
		frontier := slices.Clone(r.exec.done)
		for row := range r.n {
			for r.isCommitted(Instance{row, frontier[row]}) {
				frontier[row]++
			}
		}
		for row := range r.n {
			for s := r.exec.done[row]; s < frontier[row]; s++ {
				if i := (Instance{row, s}); !r.exec.has(i) {
					g := graph{r: r, frontier: frontier, report: report, index: map[Instance]int{}, low: map[Instance]int{}, on: map[Instance]bool{}}
					g.visit(i)
					again = again || g.ran
				}
			}
			for r.exec.ran[Instance{row, r.exec.done[row]}] {
				delete(r.exec.ran, Instance{row, r.exec.done[row]})
				r.exec.done[row]++
			}
		}
	}
}

// graph is one search for strongly connected components (Tarjan, 1972).
type graph struct {
	r          *replica
	frontier   []int
	report     func(Instance, Command, string)
	index, low map[Instance]int
	on         map[Instance]bool
	stack      []Instance
	ran        bool
}

// visit returns false if i comes after a command that is not yet committed.
func (g *graph) visit(i Instance) bool {
	g.index[i] = len(g.index)
	g.low[i] = g.index[i]
	g.on[i] = true
	g.stack = append(g.stack, i)
	a := g.r.rows[i.Replica][i.Slot].attrs
	if a.Cmd.Op != Noop {
		for row, dep := range a.Deps {
			if dep >= g.frontier[row] {
				return false
			}
			slots := g.r.byKey[row][a.Cmd.Key]
			from, _ := slices.BinarySearch(slots, g.r.exec.done[row])
			for _, s := range slots[from:] {
				j := Instance{row, s}
				if s > dep {
					break
				}
				if j == i || g.r.exec.has(j) {
					continue
				}
				if _, seen := g.index[j]; !seen {
					if !g.visit(j) {
						return false
					}
					g.low[i] = min(g.low[i], g.low[j])
				} else if g.on[j] {
					g.low[i] = min(g.low[i], g.index[j])
				}
			}
		}
	}
	if g.low[i] != g.index[i] {
		return true
	}
	at := slices.Index(g.stack, i)
	component := slices.Clone(g.stack[at:])
	g.stack = g.stack[:at]
	seq := func(j Instance) int { return g.r.rows[j.Replica][j.Slot].attrs.Seq }
	slices.SortFunc(component, func(x, y Instance) int {
		return cmp.Or(cmp.Compare(seq(x), seq(y)), cmp.Compare(x.Replica, y.Replica), cmp.Compare(x.Slot, y.Slot))
	})
	for _, j := range component {
		g.on[j] = false
		g.apply(j)
	}
	return true
}

func (g *graph) apply(i Instance) {
	e := &g.r.exec
	cmd := g.r.rows[i.Replica][i.Slot].attrs.Cmd
	e.ran[i], g.ran = true, true
	read := ""
	switch cmd.Op {
	case Put:
		e.data[cmd.Key] = cmd.Value
	case Append:
		e.data[cmd.Key] += cmd.Value
	case Get:
		read = e.data[cmd.Key]
	}
	if cmd.Op != Noop {
		e.order[cmd.Key] = append(e.order[cmd.Key], i)
	}
	g.report(i, cmd, read)
}
