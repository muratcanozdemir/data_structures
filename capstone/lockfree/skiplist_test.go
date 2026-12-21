package lockfree

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/lab"
)

func keys(l *SkipList[int]) (out []string) {
	for k := range l.All() {
		out = append(out, k)
	}
	return out
}

// One goroutine, against a map: whatever the levels do, the answers are a map's.
func TestSkipListMatchesAMap(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	l := NewSkipList[int]()
	want := map[string]int{}
	for i := range 20000 {
		k := fmt.Sprintf("k%03d", r.IntN(200))
		switch r.IntN(3) {
		case 0:
			_, had := want[k]
			if l.Insert(k, i) == had {
				t.Fatalf("insert %s: had it %v", k, had)
			}
			if !had {
				want[k] = i
			}
		case 1:
			_, had := want[k]
			if l.Delete(k) != had {
				t.Fatalf("delete %s: had it %v", k, had)
			}
			delete(want, k)
		default:
			v, ok := l.Get(k)
			if w, had := want[k]; ok != had || v != w {
				t.Fatalf("get %s: %d, %v; want %d, %v", k, v, ok, w, had)
			}
		}
	}
	got := keys(l)
	if !slices.IsSorted(got) || len(got) != len(want) || l.Len() != len(want) {
		t.Errorf("%d keys, Len %d, sorted %v; want %d", len(got), l.Len(), slices.IsSorted(got), len(want))
	}
}

func TestSkipListStopsEarly(t *testing.T) {
	l := NewSkipList[int]()
	for i := range 5 {
		l.Insert(fmt.Sprint(i), i)
	}
	n := 0
	for range l.All() {
		if n++; n == 2 {
			break
		}
	}
	if n != 2 {
		t.Error(n)
	}
}

// Goroutines insert and delete the same few keys as fast as they can. For each
// key, the inserts that succeeded minus the deletes that succeeded is one if it
// is there at the end and zero if not, and the list is sorted with no repeats.
func TestSkipListUnderContention(t *testing.T) {
	l := NewSkipList[int]()
	const workers, ops, space = 8, 20000, 16
	var ins, del [space]atomic.Int64
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewPCG(uint64(w), 7))
			for range ops {
				i := r.IntN(space)
				k := fmt.Sprintf("k%02d", i)
				switch r.IntN(3) {
				case 0:
					if l.Insert(k, w) {
						ins[i].Add(1)
					}
				case 1:
					if l.Delete(k) {
						del[i].Add(1)
					}
				default:
					l.Get(k)
				}
			}
		}()
	}
	wg.Wait()
	present := 0
	for i := range space {
		_, ok := l.Get(fmt.Sprintf("k%02d", i))
		net := ins[i].Load() - del[i].Load()
		if net != 0 && net != 1 || (net == 1) != ok {
			t.Errorf("key %d: %d inserted, %d deleted, present %v", i, ins[i].Load(), del[i].Load(), ok)
		}
		if ok {
			present++
		}
	}
	got := keys(l)
	if !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) || len(got) != present || l.Len() != present {
		t.Errorf("keys %v, Len %d, want %d", got, l.Len(), present)
	}
}

// Disjoint keys from many goroutines: nothing is lost, and the walk is in order.
func TestSkipListKeepsEveryInsert(t *testing.T) {
	l := NewSkipList[int]()
	const workers, each = 8, 2000
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				if !l.Insert(fmt.Sprintf("%05d", i*workers+w), w) {
					t.Error("insert failed on a new key")
				}
			}
		}()
	}
	wg.Wait()
	got := keys(l)
	if len(got) != workers*each || !slices.IsSorted(got) || l.Len() != workers*each {
		t.Errorf("%d keys, Len %d", len(got), l.Len())
	}
}

// A set, one key at a time: the state is "0" or "1".
var setModel = lab.Model{Initial: "0", Step: func(state string, op lab.Op) (string, bool) {
	in, out := op.Input.(string), op.Output.(bool)
	switch in {
	case "insert":
		return "1", out == (state == "0")
	case "delete":
		return "0", out == (state == "1")
	}
	return state, out == (state == "1")
}}

func TestSkipListIsLinearizable(t *testing.T) {
	for round := range 150 {
		l := NewSkipList[int]()
		var rec recorder
		var wg sync.WaitGroup
		for w := range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := rand.New(rand.NewPCG(uint64(round), uint64(w)))
				for range 5 {
					k := fmt.Sprint(r.IntN(3))
					switch r.IntN(3) {
					case 0:
						rec.do(w, k, "insert", func() any { return l.Insert(k, w) })
					case 1:
						rec.do(w, k, "delete", func() any { return l.Delete(k) })
					default:
						rec.do(w, k, "get", func() any { _, ok := l.Get(k); return ok })
					}
				}
			}()
		}
		wg.Wait()
		if bad, ok := lab.Check(setModel, rec.ops); !ok {
			t.Fatalf("round %d is not linearizable: %v", round, bad)
		}
	}
}

func TestCheckerRejectsAGetThatMissesAFinishedInsert(t *testing.T) {
	history := []lab.Op{
		{Client: 1, Key: "a", Input: "insert", Output: true, Call: 1, Return: 2},
		{Client: 2, Key: "a", Input: "get", Output: false, Call: 3, Return: 4},
	}
	if _, ok := lab.Check(setModel, history); ok {
		t.Error("accepted")
	}
}
