package sched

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

func ptr(v int) *int { return &v }

func stealAll(d *Deque[int]) (got []int) {
	for {
		p, res := d.Steal()
		switch res {
		case Stolen:
			got = append(got, *p)
		case Empty:
			return got
		}
	}
}

func TestOwnerTakesNewestAndThievesOldest(t *testing.T) {
	d := NewDeque[int](2)
	if d.Pop() != nil {
		t.Fatal("popped from an empty deque")
	}
	if _, res := d.Steal(); res != Empty {
		t.Fatal("stole from an empty deque")
	}
	for i := range 6 {
		d.Push(ptr(i))
	}
	if d.Len() != 6 {
		t.Error("length", d.Len())
	}
	if p, _ := d.Steal(); *p != 0 {
		t.Errorf("stole %d, want the oldest, 0", *p)
	}
	if p := d.Pop(); *p != 5 {
		t.Errorf("popped %d, want the newest, 5", *p)
	}
	if got := stealAll(d); !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Error(got)
	}
	if d.Pop() != nil {
		t.Error("the deque was not empty")
	}
}

// The ring doubles when full, from two slots to a thousand, and everything in
// it survives, whether it comes out at the top or the bottom.
func TestDequeGrows(t *testing.T) {
	d := NewDeque[int](1)
	for i := range 1000 {
		d.Push(ptr(i))
	}
	for i := range 300 {
		if p, _ := d.Steal(); *p != i {
			t.Fatalf("stole %d, want %d", *p, i)
		}
	}
	for i := 999; i >= 300; i-- {
		if p := d.Pop(); *p != i {
			t.Fatalf("popped %d, want %d", *p, i)
		}
	}
}

// The ring is reused as it wraps: a deque that stays small never grows, however
// many items go through it.
func TestDequeWrapsWithoutGrowing(t *testing.T) {
	d := NewDeque[int](2)
	for i := range 100 {
		d.Push(ptr(i))
		d.Push(ptr(-i))
		if p, _ := d.Steal(); *p != i {
			t.Fatalf("stole %d, want %d", *p, i)
		}
		if p := d.Pop(); *p != -i {
			t.Fatalf("popped %d, want %d", *p, -i)
		}
	}
	if n := len(d.buf.Load().slots); n != 4 {
		t.Errorf("the ring has %d slots", n)
	}
}

// Every item pushed is taken exactly once, by the owner or a thief, while the
// owner pushes, pops and grows the ring and four thieves steal.
func TestDequeLosesAndRepeatsNothing(t *testing.T) {
	const items, thieves = 20000, 4
	d := NewDeque[int](1)
	taken := make([][]int, thieves+1)
	var finished atomic.Bool
	var wg sync.WaitGroup
	for i := range thieves {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				p, res := d.Steal()
				if res == Stolen {
					taken[i+1] = append(taken[i+1], *p)
				} else if res == Empty && finished.Load() {
					return
				}
			}
		}()
	}
	for i := range items {
		d.Push(ptr(i))
		if i%3 == 0 {
			if p := d.Pop(); p != nil {
				taken[0] = append(taken[0], *p)
			}
		}
	}
	for p := d.Pop(); p != nil; p = d.Pop() {
		taken[0] = append(taken[0], *p)
	}
	finished.Store(true)
	wg.Wait()
	var all []int
	for _, got := range taken {
		all = append(all, got...)
	}
	slices.Sort(all)
	if len(all) != items {
		t.Fatalf("%d items taken, want %d", len(all), items)
	}
	for i, v := range all {
		if v != i {
			t.Fatalf("item %d is %d: lost or repeated", i, v)
		}
	}
	// What a thief took came out in the order it was pushed.
	for i, got := range taken[1:] {
		if !slices.IsSorted(got) {
			t.Errorf("thief %d stole out of order", i)
		}
	}
}

// The last item is the dangerous one: the owner's pop and a thief's steal both
// reach for it. A thief reads the item and is interrupted; the owner pops it;
// the thief wakes and tries to claim what is gone. The swap on top is what
// stops it. Without the owner's own swap, they both succeed.
func lastItemTakenTwice(plain bool) (taken int) {
	d := NewDeque[int](2)
	d.plain = plain
	d.Push(ptr(7))
	d.pause = func() {
		d.pause = nil
		if d.Pop() != nil {
			taken++
		}
	}
	if p, res := d.Steal(); res == Stolen && *p == 7 {
		taken++
	}
	return taken
}

func TestLastItemGoesToOneOfThem(t *testing.T) {
	if n := lastItemTakenTwice(false); n != 1 {
		t.Errorf("taken %d times", n)
	}
}

func TestWithoutTheSwapTheLastItemIsTakenTwice(t *testing.T) {
	if n := lastItemTakenTwice(true); n != 2 {
		t.Errorf("taken %d times, want 2, the duplicate", n)
	}
}

// ---- Linearizability, by the lab's checker ----

type dqOp struct {
	kind int // 0 push, 1 pop, 2 steal
	v    int
}

type dqOut struct {
	v  int
	ok bool
}

func ints(state string) (out []int) {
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

// dequeModel is a deque with no concurrency: the state lists it from the top,
// where thieves take, to the bottom, where the owner works.
var dequeModel = lab.Model{Step: func(state string, op lab.Op) (string, bool) {
	in, vs := op.Input.(dqOp), ints(state)
	if in.kind == 0 {
		return join(append(vs, in.v)), true
	}
	out := op.Output.(dqOut)
	if len(vs) == 0 {
		return state, !out.ok
	}
	if in.kind == 1 {
		return join(vs[:len(vs)-1]), out.ok && out.v == vs[len(vs)-1]
	}
	return join(vs[1:]), out.ok && out.v == vs[0]
}}

type recorder struct {
	clock atomic.Int64
	mu    sync.Mutex
	ops   []lab.Op
}

func (r *recorder) do(client int, input any, f func() any) {
	call := r.clock.Add(1)
	out := f()
	ret := r.clock.Add(1)
	r.mu.Lock()
	r.ops = append(r.ops, lab.Op{Client: client, Input: input, Output: out, Call: call, Return: ret})
	r.mu.Unlock()
}

func TestDequeIsLinearizable(t *testing.T) {
	for round := range 200 {
		d := NewDeque[int](1)
		var rec recorder
		var wg sync.WaitGroup
		for th := 1; th <= 2; th++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 3 {
					rec.do(th, dqOp{kind: 2}, func() any {
						for {
							p, res := d.Steal()
							if res == Abort {
								continue // not an answer: the deque was not looked at
							}
							if res == Stolen {
								return dqOut{*p, true}
							}
							return dqOut{}
						}
					})
				}
			}()
		}
		for i := range 6 {
			if i%3 == 2 {
				rec.do(0, dqOp{kind: 1}, func() any {
					if p := d.Pop(); p != nil {
						return dqOut{*p, true}
					}
					return dqOut{}
				})
			} else {
				rec.do(0, dqOp{v: i + 1}, func() any { d.Push(ptr(i + 1)); return nil })
			}
		}
		wg.Wait()
		if bad, ok := lab.Check(dequeModel, rec.ops); !ok {
			t.Fatalf("round %d is not linearizable: %v", round, fmt.Sprint(bad))
		}
	}
}

func TestCheckerRejectsAStealOfAnItemThatWasNeverPushed(t *testing.T) {
	history := []lab.Op{
		{Client: 0, Input: dqOp{v: 1}, Call: 1, Return: 2},
		{Client: 1, Input: dqOp{kind: 2}, Output: dqOut{2, true}, Call: 3, Return: 4},
	}
	if _, ok := lab.Check(dequeModel, history); ok {
		t.Error("accepted")
	}
}
