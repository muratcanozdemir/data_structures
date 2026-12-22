package modelcheck

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Peterson's lock for two threads. Each runs: set my flag, give the other the
// turn, wait until the other's flag is down or the turn is mine, enter the
// critical section, lower the flag.
type peterson struct {
	pc   [2]int // 0 idle, 1 flag up, 2 turn given, 3 critical
	flag [2]bool
	turn int
}

func (p peterson) key() string { return fmt.Sprint(p) }

// next lists what each thread could do. With broken set the turn is never
// given away, so each waits only on the other's flag.
func petersonNext(broken bool) func(peterson) []Step[peterson] {
	return func(p peterson) []Step[peterson] {
		var out []Step[peterson]
		for i := range 2 {
			other, q := 1-i, p
			switch p.pc[i] {
			case 0:
				q.flag[i], q.pc[i] = true, 1
			case 1:
				if !broken {
					q.turn = other
				}
				q.pc[i] = 2
			case 2:
				if p.flag[other] && p.turn == other {
					continue // waits
				}
				q.pc[i] = 3
			case 3:
				q.flag[i], q.pc[i] = false, 0
			}
			out = append(out, Step[peterson]{fmt.Sprintf("thread %d: step from %d", i, p.pc[i]), q})
		}
		return out
	}
}

func exclusion() Invariant[peterson] {
	return Invariant[peterson]{"mutual exclusion", func(p peterson) error {
		if p.pc[0] == 3 && p.pc[1] == 3 {
			return errors.New("both threads are in the critical section")
		}
		return nil
	}}
}

func TestPetersonLockHolds(t *testing.T) {
	res := Check(Spec[peterson]{
		Init: []peterson{{}}, Next: petersonNext(false), Key: peterson.key,
		Invariants: []Invariant[peterson]{exclusion()},
		Goals: []Goal[peterson]{
			{"thread 0 enters", func(p peterson) bool { return p.pc[0] == 3 }},
			{"thread 1 enters", func(p peterson) bool { return p.pc[1] == 3 }},
		},
	})
	if res.Violation != nil || !res.Complete || len(res.Unreached) > 0 {
		t.Fatal(res)
	}
	if res.Terminal != 0 {
		t.Fatalf("%d states where nothing can happen: the lock deadlocks", res.Terminal)
	}
}

func TestBrokenLockGivesShortestCounterexample(t *testing.T) {
	res := Check(Spec[peterson]{
		Init: []peterson{{}}, Next: petersonNext(true), Key: peterson.key,
		Invariants: []Invariant[peterson]{exclusion()},
	})
	if res.Violation == nil {
		t.Fatal("a lock without a turn kept the threads apart")
	}
	// Each thread needs 3 steps to get in, and none can be saved.
	if got := len(res.Violation.Trace); got != 6 {
		t.Fatalf("counterexample has %d steps, want the shortest, 6:\n%s", got, res.Violation)
	}
	if !strings.Contains(res.Violation.String(), "both threads") {
		t.Fatal(res.Violation)
	}
}

func TestUnreachedGoalIsReported(t *testing.T) {
	res := Check(Spec[int]{
		Init: []int{0}, Key: func(n int) string { return fmt.Sprint(n) },
		Next: func(n int) []Step[int] {
			if n >= 3 {
				return nil
			}
			return []Step[int]{{"up", n + 1}}
		},
		Goals: []Goal[int]{{"three", func(n int) bool { return n == 3 }}, {"five", func(n int) bool { return n == 5 }}},
	})
	if !res.Complete || res.States != 4 || res.Terminal != 1 || res.Depth != 3 {
		t.Fatal(res)
	}
	if fmt.Sprint(res.Unreached) != "[five]" {
		t.Fatalf("unreached %v, want [five]", res.Unreached)
	}
}

func TestBoundsCutTheSearchShort(t *testing.T) {
	counter := Spec[int]{
		Init: []int{0}, Key: func(n int) string { return fmt.Sprint(n) },
		Next: func(n int) []Step[int] { return []Step[int]{{"up", n + 1}} },
	}
	counter.MaxStates = 10
	if res := Check(counter); res.Complete || res.States != 10 {
		t.Fatalf("MaxStates: %v", res)
	}
	counter.MaxStates, counter.MaxDepth = 0, 4
	if res := Check(counter); res.Complete || res.States != 5 || res.Depth != 4 {
		t.Fatalf("MaxDepth: %v", res)
	}
}

// Rebuilding a world from its actions finds the same states as copying it.
func TestReplayFindsTheSameStates(t *testing.T) {
	direct := Check(Spec[peterson]{Init: []peterson{{}}, Next: petersonNext(false), Key: peterson.key})
	// The world is a Peterson state that can only be built by doing steps.
	type world struct{ p *peterson }
	sys := &System[world]{
		New: func() world { return world{&peterson{}} },
		Actions: func(w world) []string {
			var names []string
			for _, s := range petersonNext(false)(*w.p) {
				names = append(names, s.Action)
			}
			return names
		},
		Do: func(w world, action string) {
			for _, s := range petersonNext(false)(*w.p) {
				if s.Action == action {
					*w.p = s.State
					return
				}
			}
			panic("action not enabled: " + action)
		},
		Key: func(w world) string { return w.p.key() },
	}
	replayed := sys.Check()
	sys.Workers = 4
	if again := sys.Check(); again.States != replayed.States || again.Transitions != replayed.Transitions {
		t.Fatalf("with workers %v, without %v", again, replayed)
	}
	if replayed.States != direct.States || replayed.Transitions != direct.Transitions || replayed.Depth != direct.Depth {
		t.Fatalf("replayed %v, direct %v", replayed, direct)
	}
}

// petersonSystem is the lock above as a system that can only be moved forward.
func petersonSystem(broken bool) *System[*peterson] {
	step := petersonNext(broken)
	return &System[*peterson]{
		New: func() *peterson { return &peterson{} },
		Actions: func(p *peterson) []string {
			var names []string
			for _, s := range step(*p) {
				names = append(names, s.Action)
			}
			return names
		},
		Do: func(p *peterson, action string) {
			for _, s := range step(*p) {
				if s.Action == action {
					*p = s.State
					return
				}
			}
			panic("action not enabled: " + action)
		},
		Key:        func(p *peterson) string { return p.key() },
		Invariants: []Invariant[*peterson]{{"mutual exclusion", func(p *peterson) error { return exclusion().Check(*p) }}},
	}
}

func TestWalkFindsAndShrinksAViolation(t *testing.T) {
	res := petersonSystem(true).Walk(1, 200, 40)
	if res.Violation == nil {
		t.Fatal("200 random runs never put both threads in the critical section")
	}
	if got := len(res.Violation.Trace); got != 6 {
		t.Fatalf("shrunk to %d steps, want 6:\n%s", got, res.Violation)
	}
	again := petersonSystem(true).Walk(1, 200, 40)
	if !slices.Equal(again.Violation.Trace, res.Violation.Trace) {
		t.Fatal("the same seed found different things")
	}
}

func TestWalkCannotProveAnything(t *testing.T) {
	res := petersonSystem(false).Walk(1, 50, 40)
	if res.Violation != nil || res.Complete || res.States == 0 {
		t.Fatal(res)
	}
}

func TestResultSaysWhatWasNotFound(t *testing.T) {
	got := Result{States: 3, Transitions: 2, Depth: 1, Unreached: []string{"a", "b"}}.String()
	want := "3 states, 2 transitions, depth 1, cut short\nunreached: a, b"
	if got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
