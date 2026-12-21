package learned

import (
	"errors"
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"
)

func dedupe(k []uint64) []uint64 {
	slices.Sort(k)
	return slices.Compact(k)
}

// spaces are the key sets that the tests use: each is hard for a line in some
// other way.
var spaces = map[string]func(r *rand.Rand, n int) []uint64{
	"sequential": func(r *rand.Rand, n int) []uint64 {
		k := make([]uint64, n)
		for i := range k {
			k[i] = uint64(i)*3 + 7
		}
		return k
	},
	"uniform": func(r *rand.Rand, n int) []uint64 {
		k := make([]uint64, n)
		for i := range k {
			k[i] = r.Uint64()
		}
		return dedupe(k)
	},
	"small": func(r *rand.Rand, n int) []uint64 {
		k := make([]uint64, n)
		for i := range k {
			k[i] = uint64(r.IntN(n * 4))
		}
		return dedupe(k)
	},
	"lognormal": func(r *rand.Rand, n int) []uint64 {
		k := make([]uint64, n)
		for i := range k {
			k[i] = uint64(math.Exp(r.NormFloat64()*2 + 20))
		}
		return dedupe(k)
	},
	"clustered": func(r *rand.Rand, n int) []uint64 {
		k := make([]uint64, n)
		for i := range k {
			k[i] = uint64(r.IntN(8))<<60 + uint64(r.IntN(1000))
		}
		return dedupe(k)
	},
	"top": func(r *rand.Rand, n int) []uint64 { // up to the largest key, where float64 loses the low bits
		k := make([]uint64, n)
		for i := range k {
			k[i] = math.MaxUint64 - uint64(r.IntN(n*50))
		}
		return dedupe(k)
	},
}

type index interface {
	Search(uint64) (int, bool)
	Cost(uint64) int
	Len() int
}

// queries are the keys, those around them, and a few others.
func queries(r *rand.Rand, keys []uint64) []uint64 {
	q := []uint64{0, 1, math.MaxUint64, math.MaxUint64 - 1}
	for i, k := range keys {
		if i%7 == 0 {
			q = append(q, k, k-1, k+1)
		}
	}
	for range 200 {
		q = append(q, r.Uint64(), uint64(r.IntN(1<<20)))
	}
	if len(keys) > 0 {
		q = append(q, keys[0], keys[len(keys)-1], keys[0]-1, keys[len(keys)-1]+1)
	}
	return q
}

func agree(t *testing.T, name string, idx index, keys []uint64, q []uint64) {
	t.Helper()
	for _, k := range q {
		want := sort.Search(len(keys), func(i int) bool { return keys[i] >= k })
		got, found := idx.Search(k)
		if got != want || found != (want < len(keys) && keys[want] == k) {
			t.Fatalf("%s: Search(%d) = %d, %v; want %d", name, k, got, found, want)
		}
	}
}

func TestPGMAgreesWithBinarySearch(t *testing.T) {
	for name, make := range spaces {
		for _, n := range []int{1, 2, 5, 100, 5000} {
			for _, eps := range []int{1, 2, 8, 64} {
				r := rand.New(rand.NewPCG(uint64(n), uint64(eps)))
				keys := make(r, n)
				p, err := NewPGM(keys, eps)
				if err != nil {
					t.Fatal(err)
				}
				agree(t, name, p, keys, queries(r, keys))
				if p.Err() > eps+1 {
					t.Errorf("%s n=%d eps=%d: error of %d", name, n, eps, p.Err())
				}
				if segs := p.Segments(); segs[len(segs)-1] != 1 {
					t.Errorf("%s: top level has %d segments", name, segs[len(segs)-1])
				}
			}
		}
	}
}

func TestRMIAgreesWithBinarySearch(t *testing.T) {
	for name, make := range spaces {
		for _, n := range []int{1, 2, 5, 100, 5000} {
			for _, leaves := range []int{1, 7, 100, 4000} {
				r := rand.New(rand.NewPCG(uint64(n), uint64(leaves)))
				keys := make(r, n)
				m, err := NewRMI(keys, leaves)
				if err != nil {
					t.Fatal(err)
				}
				agree(t, name, m, keys, queries(r, keys))
			}
		}
	}
}

func TestEmpty(t *testing.T) {
	p, _ := NewPGM(nil, 4)
	m, _ := NewRMI(nil, 4)
	for _, idx := range []index{p, m} {
		if pos, ok := idx.Search(5); pos != 0 || ok {
			t.Errorf("empty index found %d, %v", pos, ok)
		}
	}
}

func TestBadInput(t *testing.T) {
	if _, err := NewPGM([]uint64{1, 2}, 0); err == nil {
		t.Error("eps of 0 accepted")
	}
	if _, err := NewRMI([]uint64{1, 2}, 0); err == nil {
		t.Error("no leaves accepted")
	}
	for _, bad := range [][]uint64{{2, 1}, {1, 1}, {1, 5, 4}} {
		if _, err := NewPGM(bad, 4); !errors.Is(err, ErrOrder) {
			t.Errorf("PGM took %v: %v", bad, err)
		}
		if _, err := NewRMI(bad, 4); !errors.Is(err, ErrOrder) {
			t.Errorf("RMI took %v: %v", bad, err)
		}
	}
}

// A line is enough for keys that are evenly spaced, however many.
func TestSequentialIsOneLine(t *testing.T) {
	keys := spaces["sequential"](nil, 100000)
	p, _ := NewPGM(keys, 4)
	if s := p.Segments(); len(s) != 1 || s[0] != 1 {
		t.Fatalf("segments %v", s)
	}
	if c := p.Cost(keys[5000]); c > bits.Len(uint(2*4+3)) {
		t.Errorf("cost %d", c)
	}
}

// The cost of any lookup is bounded by the levels and eps, whatever the keys.
func TestPGMCostIsBounded(t *testing.T) {
	for name, make := range spaces {
		for _, eps := range []int{1, 4, 32} {
			r := rand.New(rand.NewPCG(3, 3))
			keys := make(r, 20000)
			p, _ := NewPGM(keys, eps)
			bound := len(p.Segments()) * (bits.Len(uint(2*p.Err()+3)) + 1)
			for _, k := range queries(r, keys) {
				if c := p.Cost(k); c > bound {
					t.Fatalf("%s eps=%d: key %d cost %d, bound %d", name, eps, k, c, bound)
				}
			}
		}
	}
}

// A larger eps means fewer lines and a wider window.
func TestEpsTradesLinesForWindow(t *testing.T) {
	keys := spaces["lognormal"](rand.New(rand.NewPCG(1, 1)), 50000)
	var last int
	for i, eps := range []int{1, 4, 16, 64, 256} {
		p, _ := NewPGM(keys, eps)
		n := p.Segments()[0]
		if i > 0 && n >= last {
			t.Errorf("eps %d: %d lines, after %d", eps, n, last)
		}
		last = n
	}
}

// Where the RMI's fit is poor its windows are wide and it is never wrong, and
// the PGM's bound holds.
func TestRMIWidensAWrongWindow(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 5))
	keys := spaces["clustered"](r, 20000)
	m, _ := NewRMI(keys, 2)
	p, _ := NewPGM(keys, 4)
	agree(t, "rmi", m, keys, queries(r, keys))
	if m.Err() < 10*p.Err() {
		t.Errorf("the RMI's window of %d is not much wider than the PGM's %d", m.Err(), p.Err())
	}
}

func TestDynamicAgreesWithAModel(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 9))
	d, err := NewDynamic(8)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint64]bool{}
	sawMerge := false
	for i := range 20000 {
		k := uint64(r.IntN(30000)) << (r.Uint64() % 40)
		if r.IntN(3) == 0 {
			k = r.Uint64() >> 20
		}
		if d.Insert(k) == want[k] {
			t.Fatalf("Insert(%d) disagrees with the model", k)
		}
		want[k] = true
		if d.Len() != len(want) {
			t.Fatalf("Len %d, want %d", d.Len(), len(want))
		}
		if d.Buffered() == 0 && d.Index().Len() > 0 {
			sawMerge = true
		}
		if i%500 == 0 {
			for _, q := range queries(r, d.Index().keys) {
				if d.Contains(q) != want[q] {
					t.Fatalf("Contains(%d) disagrees", q)
				}
			}
			sorted := make([]uint64, 0, len(want))
			for k := range want {
				sorted = append(sorted, k)
			}
			slices.Sort(sorted)
			from := sorted[r.IntN(len(sorted))]
			var got []uint64
			d.Ascend(from, func(k uint64) bool { got = append(got, k); return len(got) < 100 })
			j, _ := slices.BinarySearch(sorted, from)
			if !slices.Equal(got, sorted[j:min(j+100, len(sorted))]) {
				t.Fatalf("Ascend(%d) = %v", from, got[:min(5, len(got))])
			}
		}
	}
	if !sawMerge {
		t.Error("the buffer was never merged")
	}
	if d.Buffered() > max(32, d.Index().Len()/8) {
		t.Errorf("%d buffered beside %d indexed", d.Buffered(), d.Index().Len())
	}
}

func TestAscendStops(t *testing.T) {
	keys := []uint64{2, 4, 6, 8}
	p, _ := NewPGM(keys, 1)
	var got []uint64
	p.Ascend(3, func(k uint64) bool { got = append(got, k); return k < 6 })
	if !slices.Equal(got, []uint64{4, 6}) {
		t.Errorf("got %v", got)
	}
	if _, err := NewDynamic(0); err == nil {
		t.Error("eps of 0 accepted")
	}
}
