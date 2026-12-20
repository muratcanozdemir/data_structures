package modelcheck

import (
	"fmt"
	"strings"
	"sync"
)

// Run is a world together with the actions that led to it.
type Run[W any] struct {
	Path  []string
	World W
}

// ANCHOR: system

// System is a real implementation that can only be driven forward: it has no
// way to be copied, so the checker makes each new world by building one from
// scratch and doing the same actions again. That costs time in proportion to
// the length of the path, and in return the code under test is the code that
// ships, with nothing rewritten as a model of itself.
//
// New, Actions and Do must be deterministic. Actions names what could happen
// next, and Do must accept each name again in a rebuilt world.
type System[W any] struct {
	New        func() W
	Actions    func(W) []string
	Do         func(W, string)
	Key        func(W) string
	Invariants []Invariant[W]
	Goals      []Goal[W]
	MaxStates  int
	MaxDepth   int
	// Setup is a scenario to start from, so that a search covers every order of
	// what happens after it, not of everything. Each step is the one enabled
	// action that starts with it; a step that starts none is given to Do as it
	// is, for things like a network losing messages that are not actions of
	// their own. Begin is called before the setup and End after it, so that a
	// world can leave what the setup does out of its limits.
	Setup      []string
	Begin, End func(W)
	// Workers is how many new worlds are built at once, for the actions of one
	// state: zero or one means one at a time. The worlds share nothing, so it
	// changes how long the search takes and not what it finds.
	Workers int

	resolved []string // the setup as actions, with a marker added once known
}

// ANCHOR_END: system

// start makes a world and does the setup in it. The steps are matched against
// the actions the first time, and the actions they came to are done each time
// after.
func (sys *System[W]) start() W {
	w := sys.New()
	if sys.Begin != nil {
		sys.Begin(w)
	}
	if sys.resolved == nil {
		for _, step := range sys.Setup {
			action := step
			var found []string
			for _, a := range sys.Actions(w) {
				if strings.HasPrefix(a, step) {
					found = append(found, a)
				}
			}
			switch len(found) {
			case 1:
				action = found[0]
			case 0:
			default:
				panic(fmt.Sprintf("modelcheck: setup step %q starts %q", step, found))
			}
			sys.Do(w, action)
			sys.resolved = append(sys.resolved, action)
		}
		sys.resolved = append(sys.resolved[:len(sys.resolved):len(sys.resolved)], "")
	} else {
		for _, action := range sys.resolved[:len(sys.resolved)-1] {
			sys.Do(w, action)
		}
	}
	if sys.End != nil {
		sys.End(w)
	}
	return w
}

// Check searches every order of the system's actions.
func (sys *System[W]) Check() Result {
	spec := Spec[Run[W]]{
		Init: []Run[W]{{World: sys.start()}},
		Next: func(r Run[W]) []Step[Run[W]] {
			actions := sys.Actions(r.World)
			steps := make([]Step[Run[W]], len(actions))
			build := func(i int) {
				w := sys.start()
				path := make([]string, 0, len(r.Path)+1)
				for _, past := range r.Path {
					sys.Do(w, past)
					path = append(path, past)
				}
				sys.Do(w, actions[i])
				steps[i] = Step[Run[W]]{actions[i], Run[W]{append(path, actions[i]), w}}
			}
			if sys.Workers <= 1 {
				for i := range actions {
					build(i)
				}
				return steps
			}
			var wg sync.WaitGroup
			slots := make(chan struct{}, sys.Workers)
			for i := range actions {
				slots <- struct{}{}
				wg.Add(1)
				go func() {
					defer wg.Done()
					build(i)
					<-slots
				}()
			}
			wg.Wait()
			return steps
		},
		Key:       func(r Run[W]) string { return sys.Key(r.World) },
		MaxStates: sys.MaxStates,
		MaxDepth:  sys.MaxDepth,
	}
	for _, inv := range sys.Invariants {
		spec.Invariants = append(spec.Invariants, Invariant[Run[W]]{inv.Name, func(r Run[W]) error { return inv.Check(r.World) }})
	}
	for _, g := range sys.Goals {
		spec.Goals = append(spec.Goals, Goal[Run[W]]{g.Name, func(r Run[W]) bool { return g.Reached(r.World) }})
	}
	return Check(spec)
}
