package oblivious

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// check compares a with the model, and the array's bounds.
func check(t *testing.T, p *PMA, model map[uint64]bool) {
	t.Helper()
	var got []uint64
	p.Ascend(0, func(k uint64) bool { got = append(got, k); return true }, nil)
	want := make([]uint64, 0, len(model))
	for k := range model {
		want = append(want, k)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) || p.Len() != len(want) {
		t.Fatalf("keys %v (len %d), want %v", got, p.Len(), want)
	}
	c := p.Cap()
	if c < minCap || c&(c-1) != 0 || float64(p.Len()) > 0.75*float64(c) || (c > minCap && float64(p.Len()) < 0.25*float64(c)) {
		t.Fatalf("%d keys in %d slots", p.Len(), c)
	}
}

func TestPMAAgainstAMap(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for _, space := range []uint64{10, 200, 1 << 40} {
		p, model := NewPMA(), map[uint64]bool{}
		for step := 0; step < 6000; step++ {
			k := r.Uint64N(space)
			// grow for the first half, and shrink for the second
			if r.IntN(100) < 70-40*step/3000 {
				if p.Insert(k) == model[k] {
					t.Fatalf("insert %d: was there %v", k, model[k])
				}
				model[k] = true
			} else {
				if p.Delete(k) != model[k] {
					t.Fatalf("delete %d: was there %v", k, model[k])
				}
				delete(model, k)
			}
			if p.Contains(k, nil) != model[k] {
				t.Fatalf("contains %d", k)
			}
			if step%97 == 0 {
				check(t, p, model)
			}
		}
		check(t, p, model)
	}
}

func TestPMAFillsAndEmpties(t *testing.T) {
	p, model := NewPMA(), map[uint64]bool{}
	for i := uint64(0); i < 3000; i++ {
		p.Insert(i)
		model[i] = true
	}
	grown := p.Cap()
	check(t, p, model)
	for i := uint64(0); i < 3000; i++ {
		if !p.Delete(i) {
			t.Fatalf("%d not there", i)
		}
		delete(model, i)
		if i%50 == 0 {
			check(t, p, model)
		}
	}
	check(t, p, model)
	if p.Cap() != minCap || grown <= 3000 {
		t.Fatalf("grew to %d and came back to %d", grown, p.Cap())
	}
	if p.Delete(1) || p.Contains(1, nil) {
		t.Fatal("an empty set holds a key")
	}
}

func TestPMAAscendFrom(t *testing.T) {
	p := NewPMA()
	for _, k := range []uint64{50, 10, 30, 20, 40} {
		p.Insert(k)
	}
	var got []uint64
	p.Ascend(25, func(k uint64) bool { got = append(got, k); return k < 40 }, nil)
	if !slices.Equal(got, []uint64{30, 40}) {
		t.Fatalf("%v", got)
	}
}

// Amortised, a key moves a few times log²n others, whatever the order of the
// keys, including the order that hits one place every time.
func TestPMAMovesAreLogSquared(t *testing.T) {
	const n = 1 << 14
	r := rand.New(rand.NewPCG(7, 8))
	orders := map[string]func(i int) uint64{
		"ascending":  func(i int) uint64 { return uint64(i) },
		"descending": func(i int) uint64 { return uint64(n - i) },
		"random":     func(i int) uint64 { return r.Uint64() },
		"middle":     func(i int) uint64 { return uint64(n/2 + (i%2*2-1)*i/2) }, // out from the middle
	}
	logn := math.Log2(n)
	for name, key := range orders {
		p := NewPMA()
		for i := 0; i < n; i++ {
			p.Insert(key(i))
		}
		per := float64(p.Moves()) / float64(n)
		t.Logf("%-10s %6.1f moves a key, log² n is %.0f", name, per, logn*logn)
		if per > logn*logn {
			t.Errorf("%s: %.1f moves a key, over log² n", name, per)
		}
	}
}

func TestPMAScanReadsFewBlocks(t *testing.T) {
	p := NewPMA()
	const n = 1 << 13
	r := rand.New(rand.NewPCG(1, 1))
	for i := 0; i < n; i++ {
		p.Insert(r.Uint64())
	}
	c := NewCache(16, 256)
	p.Ascend(0, func(uint64) bool { return true }, c)
	// The slots are between 1/4 and 3/4 full, so a scan reads at most four times what a packed array would.
	if want := n / 16; c.Misses() > 4*want+4 {
		t.Fatalf("%d misses to scan %d keys, packed would be %d", c.Misses(), n, want)
	}
}

func FuzzPMA(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 200, 201, 5, 5, 5})
	f.Fuzz(func(t *testing.T, b []byte) {
		p, model := NewPMA(), map[uint64]bool{}
		for i, x := range b {
			k := uint64(x)
			if i%3 == 2 {
				if p.Delete(k) != model[k] {
					t.Fatal("delete")
				}
				delete(model, k)
			} else {
				if p.Insert(k) == model[k] {
					t.Fatal("insert")
				}
				model[k] = true
			}
		}
		check(t, p, model)
	})
}
