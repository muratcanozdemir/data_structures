package modelcheck

import (
	"math/rand/v2"
	"slices"
)

// Walk follows random schedules, for systems whose every schedule is too many
// to visit. It starts runs worlds from scratch and does steps random actions in
// each, choosing among the enabled ones with a generator seeded from seed, so
// the same seed finds the same thing.
//
// A walk can find a violation but can never show there is none, so Complete is
// always false. States counts the distinct states it saw. The violation it
// returns has been shrunk by Shrink, so it is short, though not always the
// shortest.
func (sys *System[W]) Walk(seed uint64, runs, steps int) Result {
	rng := rand.New(rand.NewPCG(seed, 0x9e3779b97f4a7c15))
	seen := map[string]bool{}
	res := Result{}
	for range runs {
		w := sys.start()
		var path []string
		for range steps {
			actions := sys.Actions(w)
			if len(actions) == 0 {
				res.Terminal++
				break
			}
			action := actions[rng.IntN(len(actions))]
			sys.Do(w, action)
			path = append(path, action)
			res.Transitions++
			seen[sys.Key(w)] = true
			statesVisited.Inc()
			if v := sys.violated(w); v != nil {
				res.States = len(seen)
				v.Trace = sys.Shrink(path)
				violations.Inc()
				res.Violation = v
				return res
			}
		}
		res.Depth = max(res.Depth, len(path))
	}
	res.States = len(seen)
	return res
}

func (sys *System[W]) violated(w W) *Violation {
	for _, inv := range sys.Invariants {
		if err := inv.Check(w); err != nil {
			return &Violation{Invariant: inv.Name, Err: err}
		}
	}
	return nil
}

// Shrink takes actions that end in a violation and removes those that are not
// needed for it. It tries each action in turn, doing the rest in a new world
// and leaving out any that is no longer possible, and keeps the shorter run if
// an invariant still fails. It returns trace unchanged if it does not fail.
func (sys *System[W]) Shrink(trace []string) []string {
	best := slices.Clone(trace)
	if _, ok := sys.replay(best); !ok {
		return best
	}
	for improved := true; improved; {
		improved = false
		for i := 0; i < len(best); i++ {
			candidate := slices.Delete(slices.Clone(best), i, i+1)
			if used, ok := sys.replay(candidate); ok && len(used) < len(best) {
				best, improved = used, true
				i = -1
			}
		}
	}
	return best
}

// replay does the actions that are possible, in order, stopping at the first
// violation. It returns those it did, and whether there was one.
func (sys *System[W]) replay(trace []string) (done []string, violated bool) {
	w := sys.start()
	for _, action := range trace {
		if !slices.Contains(sys.Actions(w), action) {
			continue
		}
		sys.Do(w, action)
		done = append(done, action)
		if sys.violated(w) != nil {
			return done, true
		}
	}
	return done, false
}
