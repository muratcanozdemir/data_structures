// Package lab tests the replicated systems for linearizability: it runs real
// servers on a simulated network and clock, breaks them, and checks that what
// clients saw could have come from one correct copy handling one request at a
// time.
//
// The checker is here; the simulator is in the tests, since the fake clock it
// uses (testing/synctest) exists only there.
package lab

import (
	"math"
	"slices"
)

// Op is one request as its client saw it.
type Op struct {
	Client        int
	Key           string // operations on different keys are independent
	Input, Output any
	Call, Return  int64
	// Unknown means no reply said whether it happened. It may take effect at
	// any later time, or never, and Output means nothing.
	Unknown bool
}

// Model describes one correct, unreplicated copy of an object. Step reports
// whether the object in the given state could answer the operation as it was
// answered, and what state that leaves.
type Model struct {
	Initial string
	Step    func(state string, op Op) (next string, ok bool)
}

// Check looks for an order of each key's operations that the model accepts and
// that respects real time. If some key has none, it returns that key's history.
// This is the algorithm of Wing and Gong, with Lowe's memoisation.
func Check(model Model, history []Op) (bad []Op, ok bool) {
	defer func() {
		result := "linearizable"
		if !ok {
			result = "not linearizable"
		}
		checked.Inc(result)
	}()
	byKey := map[string][]Op{}
	var keys []string
	for _, op := range history {
		if _, seen := byKey[op.Key]; !seen {
			keys = append(keys, op.Key)
		}
		if op.Unknown {
			op.Return = math.MaxInt64
		}
		byKey[op.Key] = append(byKey[op.Key], op)
	}
	for _, key := range keys {
		ops := byKey[key]
		slices.SortStableFunc(ops, func(a, b Op) int { return int(a.Call - b.Call) })
		if !linearizable(model, ops) {
			return ops, false
		}
	}
	return nil, true
}

// ANCHOR: search

// linearizable searches depth first over which operation takes effect next.
func linearizable(model Model, ops []Op) bool {
	done := make([]byte, len(ops)) // 1 for each operation already placed
	remaining := 0                 // placed operations must include every known one
	for _, op := range ops {
		if !op.Unknown {
			remaining++
		}
	}
	seen := map[string]bool{}
	var search func(state string) bool
	search = func(state string) bool {
		if remaining == 0 {
			return true
		}
		// The same operations placed, leaving the same state, were tried.
		visit := string(done) + state
		if seen[visit] {
			return false
		}
		seen[visit] = true
		// An operation can come next only if nothing unplaced finished before
		// it began.
		first := int64(math.MaxInt64)
		for i, op := range ops {
			if done[i] == 0 {
				first = min(first, op.Return)
			}
		}
		for i, op := range ops {
			if op.Call > first {
				break // sorted by call, so no later one qualifies either
			}
			if done[i] == 1 {
				continue
			}
			next, ok := model.Step(state, op)
			if !ok {
				continue
			}
			done[i] = 1
			if !op.Unknown {
				remaining--
			}
			if search(next) {
				return true
			}
			done[i] = 0
			if !op.Unknown {
				remaining++
			}
		}
		return false
	}
	return search(model.Initial)
}

// ANCHOR_END: search
