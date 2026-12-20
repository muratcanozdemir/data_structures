package lockfree

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/lab"
)

func drain(h *StackHandle[int]) (all []int) {
	for {
		v, ok := h.Pop()
		if !ok {
			return all
		}
		all = append(all, v)
	}
}

func TestStackIsLastInFirstOut(t *testing.T) {
	s := NewStack[int]()
	h := s.Join()
	defer h.Leave()
	if _, ok := h.Pop(); ok {
		t.Fatal("popped from an empty stack")
	}
	for i := range 5 {
		h.Push(i)
	}
	if got := drain(h); !slices.Equal(got, []int{4, 3, 2, 1, 0}) {
		t.Error(got)
	}
}

// Every value pushed is popped exactly once, though the goroutines recycle each
// other's nodes as fast as the hazard pointers allow.
func TestStackLosesAndRepeatsNothing(t *testing.T) {
	s := NewStack[int]()
	s.dom.threshold = 1
	const workers, each = 8, 2000
	popped := make([][]int, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := s.Join()
			defer h.Leave()
			for i := range each {
				h.Push(w*each + i)
				if v, ok := h.Pop(); ok {
					popped[w] = append(popped[w], v)
				}
			}
		}()
	}
	wg.Wait()
	h := s.Join()
	defer h.Leave()
	all := drain(h)
	for _, p := range popped {
		all = append(all, p...)
	}
	slices.Sort(all)
	if len(all) != workers*each {
		t.Fatalf("%d values, want %d", len(all), workers*each)
	}
	for i, v := range all {
		if v != i {
			t.Fatalf("value %d is %d: lost or repeated", i, v)
		}
	}
}

// ABA, played out in one goroutine. B reads the top (node 1, whose next is node
// 2) and is interrupted. A pops 1 and 2, then pushes a value: the node that was
// freed first comes back as the top. B's swap, if it were allowed, would put
// the freed node 2 back on the stack.
func abaPopsAfterInterruption(unsafe bool) (popsB int, rest []int) {
	s := NewStack[int]()
	s.dom.unsafe = unsafe
	s.dom.threshold = 1
	a, b := s.Join(), s.Join()
	for _, v := range []int{3, 2, 1} {
		a.Push(v)
	}
	s.pause = func() {
		s.pause = nil
		a.Pop() // 1
		a.Pop() // 2
		a.Push(9)
	}
	popsB, _ = b.Pop()
	return popsB, drain(a)
}

func TestHazardPointersStopABA(t *testing.T) {
	got, rest := abaPopsAfterInterruption(false)
	if got != 9 || !slices.Equal(rest, []int{3}) {
		t.Errorf("popped %d, then %v: want 9, then [3]", got, rest)
	}
}

func TestWithoutHazardPointersABACorruptsTheStack(t *testing.T) {
	got, rest := abaPopsAfterInterruption(true)
	// B gets 9, as it should. But its swap put the freed node 2 back on top,
	// and value 2, which the interruption had popped, comes out again.
	if got != 9 || !slices.Equal(rest, []int{2, 3}) {
		t.Errorf("popped %d, then %v: want 9, then [2 3], the ABA corruption", got, rest)
	}
}

func TestStackRetriesAreCounted(t *testing.T) {
	s := NewStack[int]()
	h := s.Join()
	h.Push(1)
	h.retries = 3
	before, free := retries.Value("stack"), reclaimed.Value("stack")
	h.Pop()
	h.Leave()
	if retries.Value("stack") != before+3 || reclaimed.Value("stack") < free {
		t.Error(retries.Value("stack") - before)
	}
}

// ---- Linearizability, by the lab's checker ----

// recorder timestamps each call with a counter shared by all goroutines, so
// that if one call returned before another began, the stamps say so.
type recorder struct {
	clock atomic.Int64
	mu    sync.Mutex
	ops   []lab.Op
}

func (r *recorder) do(client int, key string, input any, f func() any) {
	call := r.clock.Add(1)
	out := f()
	ret := r.clock.Add(1)
	r.mu.Lock()
	r.ops = append(r.ops, lab.Op{Client: client, Key: key, Input: input, Output: out, Call: call, Return: ret})
	r.mu.Unlock()
}

type seqOp struct {
	put bool // push or enqueue; otherwise pop or dequeue
	v   int
}

type seqOut struct {
	v  int
	ok bool
}

func ints(state string) []int {
	var out []int
	for f := range strings.SplitSeq(state, ",") {
		if f != "" {
			n, _ := strconv.Atoi(f)
			out = append(out, n)
		}
	}
	return out
}

func join(vs []int) string {
	s := make([]string, len(vs))
	for i, v := range vs {
		s[i] = strconv.Itoa(v)
	}
	return strings.Join(s, ",")
}

// seqModel is a stack (top first) or a queue (head first) with no concurrency.
func seqModel(fifo bool) lab.Model {
	return lab.Model{Step: func(state string, op lab.Op) (string, bool) {
		in, vs := op.Input.(seqOp), ints(state)
		if in.put {
			if fifo {
				return join(append(vs, in.v)), true
			}
			return join(append([]int{in.v}, vs...)), true
		}
		out := op.Output.(seqOut)
		if len(vs) == 0 {
			return state, !out.ok
		}
		return join(vs[1:]), out.ok && out.v == vs[0]
	}}
}

func TestStackIsLinearizable(t *testing.T) {
	for round := range 150 {
		s := NewStack[int]()
		s.dom.threshold = 1
		var rec recorder
		var wg sync.WaitGroup
		for w := range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h := s.Join()
				defer h.Leave()
				for i := range 4 {
					if (w+i)%2 == 0 {
						v := w*10 + i
						rec.do(w, "", seqOp{put: true, v: v}, func() any { h.Push(v); return nil })
					} else {
						rec.do(w, "", seqOp{}, func() any { v, ok := h.Pop(); return seqOut{v, ok} })
					}
				}
			}()
		}
		wg.Wait()
		if bad, ok := lab.Check(seqModel(false), rec.ops); !ok {
			t.Fatalf("round %d is not linearizable: %v", round, fmt.Sprint(bad))
		}
	}
}

func TestCheckerRejectsAStackThatReturnsAValueItNeverHad(t *testing.T) {
	history := []lab.Op{
		{Client: 1, Input: seqOp{put: true, v: 1}, Call: 1, Return: 2},
		{Client: 1, Input: seqOp{}, Output: seqOut{2, true}, Call: 3, Return: 4},
	}
	if _, ok := lab.Check(seqModel(false), history); ok {
		t.Error("accepted")
	}
}
