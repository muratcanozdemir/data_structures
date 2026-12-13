package reconcile

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
)

// replica is a set together with the digests it should hold.
type replica struct {
	set   Set
	items map[string]string
}

func (r *replica) put(key, digest string) {
	if r.items == nil {
		r.items = map[string]string{}
	}
	r.items[key] = digest
	r.set.Put(key, []byte(digest))
}

// reconcileBoth runs the protocol, letting the larger digest win a conflict.
func reconcileBoth(t *testing.T, a, b *replica) {
	t.Helper()
	sides := [2]*replica{a, b}
	ranges := a.set.Start()
	var values map[string]string
	var wanted []string
	for turn := 1; ; turn++ {
		if turn > 40 {
			t.Fatal("does not finish")
		}
		me := sides[turn%2]
		reply := map[string]string{}
		for key, value := range values {
			if value > me.items[key] {
				me.put(key, value)
			} else if value < me.items[key] {
				reply[key] = me.items[key]
			}
		}
		next, send, want := me.set.Answer(ranges)
		for _, key := range slices.Concat(send, wanted) {
			reply[key] = me.items[key]
		}
		ranges, values, wanted = next, reply, want
		if len(ranges)+len(values)+len(wanted) == 0 {
			return
		}
	}
}

func TestReconcilesRandomSets(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for trial := range 300 {
		var a, b replica
		keys := rng.IntN(2000)
		missing := rng.Float64() * rng.Float64() // usually few differences
		for i := range keys {
			key := fmt.Sprintf("k%d", i)
			if i == 0 {
				key = "" // the lowest possible key
			}
			switch {
			case rng.Float64() >= missing:
				a.put(key, "1")
				b.put(key, "1")
			case rng.IntN(3) == 0:
				a.put(key, "1")
			case rng.IntN(2) == 0:
				b.put(key, "1")
			default:
				a.put(key, "1")
				b.put(key, "2")
			}
		}
		want := maps.Clone(a.items)
		if want == nil {
			want = map[string]string{}
		}
		for key, value := range b.items {
			want[key] = max(want[key], value)
		}
		reconcileBoth(t, &a, &b)
		if !maps.Equal(a.items, want) || !maps.Equal(b.items, want) {
			t.Fatalf("trial %d: %d and %d items, want %d", trial, len(a.items), len(b.items), len(want))
		}
	}
}

// Range sums taken from the tree must match sums taken item by item.
func TestSpanMatchesScan(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	var r replica
	name := func() string { return fmt.Sprintf("%03d", rng.IntN(500)) }
	for range 3000 {
		r.put(name(), name())
		q := Range{Lo: name(), Hi: name()}
		if rng.IntN(10) == 0 {
			q.Hi = ""
		}
		count, total := 0, sum{}
		for key, digest := range r.items {
			if key >= q.Lo && (q.Hi == "" || key < q.Hi) {
				count, total = count+1, total.add(hash(key, []byte(digest)))
			}
		}
		first, end, got := r.set.span(q)
		if end-first != count || got != total {
			t.Fatalf("[%q, %q): %d items, want %d", q.Lo, q.Hi, end-first, count)
		}
	}
}

func TestEqualSetsNeedOneMessage(t *testing.T) {
	var a, b replica
	for i := range 1000 {
		a.put(fmt.Sprint(i), "1")
		b.put(fmt.Sprint(999-i), "1") // the order of insertion does not matter
	}
	reply, send, want := b.set.Answer(a.set.Start())
	if len(reply)+len(send)+len(want) != 0 {
		t.Fatal(len(reply), send, want)
	}
}
