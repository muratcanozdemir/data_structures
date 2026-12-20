// Package modelcheck is an explicit-state model checker. It starts from the
// initial states of a system, follows every action that could happen next, and
// checks each state it reaches against a list of invariants. Where a test runs
// a few thousand schedules chosen at random, this visits every schedule within
// its bounds, and when an invariant fails it returns the shortest list of
// actions that breaks it.
//
// A pass is a proof only up to the bounds: that many nodes, that many
// campaigns, that many crashes. The result says whether the search finished or
// was cut short, and which goals no state ever reached, so that a model which
// cannot do anything does not pass by doing nothing.
package modelcheck

import (
	"fmt"
	"strings"
)

// Step is one action and the state it leads to.
type Step[S any] struct {
	Action string
	State  S
}

// Invariant must hold in every reachable state. Check returns nil if it does,
// and otherwise says what is wrong.
type Invariant[S any] struct {
	Name  string
	Check func(S) error
}

// Goal is a state that some run must reach. A model that never reaches its
// goals has probably been bounded into doing nothing.
type Goal[S any] struct {
	Name    string
	Reached func(S) bool
}

// Spec describes a system as a graph of states. Next must give the same steps
// in the same order for the same state, and Key must give equal strings for
// states that behave the same, and only those.
type Spec[S any] struct {
	Init       []S
	Next       func(S) []Step[S]
	Key        func(S) string
	Invariants []Invariant[S]
	Goals      []Goal[S]
	// MaxStates stops the search after that many distinct states: zero means a
	// million. MaxDepth does not expand states that many actions from the start:
	// zero means no limit.
	MaxStates int
	MaxDepth  int
}

// Violation is an invariant that failed, with the shortest way to get there.
type Violation struct {
	Invariant string
	Err       error
	Trace     []string // the actions, in order, from an initial state
}

func (v *Violation) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s violated: %v\n", v.Invariant, v.Err)
	for i, action := range v.Trace {
		fmt.Fprintf(&b, "%3d. %s\n", i+1, action)
	}
	return b.String()
}

// Result is what a search found.
type Result struct {
	States      int // distinct states reached
	Transitions int // actions followed, including those to states already seen
	Terminal    int // states from which nothing can happen
	Depth       int // actions in the longest of the shortest paths
	// Complete is true if the search ran out of states, rather than being cut
	// short by MaxStates or MaxDepth. Only then do the invariants hold in every
	// state within the system's own bounds.
	Complete  bool
	Violation *Violation // the first, and so a shortest, if any
	Unreached []string   // goals that no state met; empty if a violation stopped the search
}

func (r Result) String() string {
	status := "complete"
	if !r.Complete {
		status = "cut short"
	}
	s := fmt.Sprintf("%d states, %d transitions, depth %d, %s", r.States, r.Transitions, r.Depth, status)
	if r.Violation != nil {
		s += "\n" + r.Violation.String()
	}
	if len(r.Unreached) > 0 {
		s += "\nunreached: " + strings.Join(r.Unreached, ", ")
	}
	return s
}

type visit struct {
	parent int // index in the visited list, -1 for an initial state
	action string
}

// Check searches breadth first, so the first violation it meets is one with the
// fewest actions.
func Check[S any](spec Spec[S]) Result {
	limit := spec.MaxStates
	if limit == 0 {
		limit = 1_000_000
	}
	var (
		res     = Result{Complete: true}
		seen    = map[string]int{}
		visited []visit
		reached = make([]bool, len(spec.Goals))
		queue   []entry[S]
	)
	trace := func(i int) []string {
		var out []string
		for ; visited[i].parent >= 0; i = visited[i].parent {
			out = append(out, visited[i].action)
		}
		for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
			out[l], out[r] = out[r], out[l]
		}
		return out
	}
	// add records a state, and reports false if the search must stop.
	add := func(s S, parent int, action string, depth int) (ok bool) {
		key := spec.Key(s)
		if _, dup := seen[key]; dup {
			return true
		}
		if len(visited) >= limit {
			res.Complete = false
			return false
		}
		index := len(visited)
		seen[key] = index
		visited = append(visited, visit{parent, action})
		res.States, res.Depth = len(visited), max(res.Depth, depth)
		statesVisited.Inc()
		for _, inv := range spec.Invariants {
			if err := inv.Check(s); err != nil {
				res.Violation = &Violation{inv.Name, err, trace(index)}
				violations.Inc()
				return false
			}
		}
		for i, g := range spec.Goals {
			if !reached[i] && g.Reached(s) {
				reached[i] = true
			}
		}
		queue = append(queue, entry[S]{s, index, depth})
		return true
	}
	// ANCHOR: search
	for _, s := range spec.Init {
		if !add(s, -1, "", 0) {
			return res
		}
	}
	for head := 0; head < len(queue); head++ {
		e := queue[head]
		queue[head] = entry[S]{} // let the state go
		if spec.MaxDepth > 0 && e.depth >= spec.MaxDepth {
			res.Complete = false
			continue
		}
		steps := spec.Next(e.state)
		if len(steps) == 0 {
			res.Terminal++
		}
		for _, step := range steps {
			res.Transitions++
			if !add(step.State, e.index, step.Action, e.depth+1) {
				return res
			}
		}
	}
	// ANCHOR_END: search
	for i, g := range spec.Goals {
		if !reached[i] {
			res.Unreached = append(res.Unreached, g.Name)
		}
	}
	return res
}

type entry[S any] struct {
	state S
	index int
	depth int
}
