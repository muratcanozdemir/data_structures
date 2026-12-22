package oram

import (
	"bytes"
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func build(t testing.TB, c Config) *ORAM {
	t.Helper()
	o, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// It must behave as an array, however it is arranged.
func TestAgainstArray(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	for _, c := range []Config{
		{Blocks: 1, BlockSize: 1},
		{Blocks: 2, BlockSize: 8, Z: 1},
		{Blocks: 100, BlockSize: 8},
		{Blocks: 257, BlockSize: 4, Keep: 4},
		{Blocks: 600, BlockSize: 16, Keep: 1},
		{Blocks: 64, BlockSize: 4, Z: 2},
	} {
		o := build(t, c)
		want := make([][]byte, c.Blocks)
		for i := range want {
			want[i] = make([]byte, c.BlockSize)
		}
		for op := range 2000 {
			id := rng.IntN(c.Blocks)
			if rng.IntN(2) == 0 {
				value := make([]byte, rng.IntN(c.BlockSize+1))
				for i := range value {
					value[i] = byte(rng.Uint32())
				}
				clear(want[id])
				copy(want[id], value)
				if err := o.Write(id, value); err != nil {
					t.Fatal(err)
				}
				continue
			}
			got, err := o.Read(id)
			if err != nil || !bytes.Equal(got, want[id]) {
				t.Fatalf("%+v, operation %d, block %d: %x %v, want %x", c, op, id, got, err, want[id])
			}
			got[0]++ // what is returned is a copy
		}
		s := o.Stats()
		if c.Keep > 0 && (s.Trees < 3 || s.Positions > c.Keep) || c.Keep == 0 && s.Trees != 1 {
			t.Errorf("%+v: %+v", c, s)
		}
	}
}

// With four blocks to a bucket the stash stays small however long it runs, and
// whatever is done, even going round all the blocks in order.
func TestStash(t *testing.T) {
	const n = 1 << 10
	o := build(t, Config{Blocks: n, BlockSize: 1})
	for i := range 40 * n {
		if err := o.Write(i%n, []byte{1}); err != nil {
			t.Fatal(err)
		}
	}
	if got := o.Stats().Stash; got > 60 {
		t.Errorf("the stash reached %d", got)
	}
}

// leaves is the path each access took, as the store saw it: the deepest bucket
// read. It also checks the shape, which is the same for every access.
func leaves(t *testing.T, trace []Seen, levels int) []int {
	t.Helper()
	per := 2 * (levels + 1)
	var out []int
	for ; len(trace) >= per; trace = trace[per:] {
		read, written := trace[:levels+1], trace[levels+1:per]
		for i, s := range read {
			w := written[levels-i]
			below := i == 0 && s.Bucket == 0 || i > 0 && (s.Bucket-1)/2 == read[i-1].Bucket
			if s.Write || !w.Write || w.Bucket != s.Bucket || !below {
				t.Fatalf("an access that is not a path read and written: %v", trace[:per])
			}
		}
		out = append(out, read[levels].Bucket-(1<<levels-1))
	}
	if len(trace) != 0 {
		t.Fatal("part of an access")
	}
	return out
}

// What the store sees must not depend on what is done: reading one block over
// and over, and reading them all in turn, both look like random paths.
func TestStoreSeesRandomPaths(t *testing.T) {
	const levels, n, trials = 5, 1 << 5, 32000
	for name, pick := range map[string]func(int) int{
		"one block": func(int) int { return 7 },
		"in turn":   func(i int) int { return i % n },
	} {
		var store *Memory
		o := build(t, Config{Blocks: n, BlockSize: 4, NewStore: func(b int) Store {
			store = NewMemory(b)
			return store
		}})
		for i := range trials {
			if _, err := o.Read(pick(i)); err != nil {
				t.Fatal(err)
			}
		}
		seen := leaves(t, store.Trace, levels)
		if len(seen) != trials {
			t.Fatal(len(seen))
		}
		// Each leaf, and each pair of leaves one access apart, about as often.
		var single [n]int
		var pair [n * n]int
		for i, l := range seen {
			single[l]++
			if i > 0 {
				pair[seen[i-1]*n+l]++
			}
		}
		for what, counts := range map[string][]int{"leaves": single[:], "pairs": pair[:]} {
			total := 0
			for _, c := range counts {
				total += c
			}
			mean, chi := float64(total)/float64(len(counts)), 0.0
			for _, c := range counts {
				chi += (float64(c) - mean) * (float64(c) - mean) / mean
			}
			// The statistic has mean d and deviation sqrt(2d).
			d := float64(len(counts) - 1)
			if chi > d+6*math.Sqrt(2*d) {
				t.Errorf("%s, %s: chi-squared %.0f with %.0f degrees of freedom", name, what, chi, d)
			}
		}
	}
}

func TestTampering(t *testing.T) {
	for name, change := range map[string]func(*Memory){
		"a bit flipped": func(m *Memory) { m.Buckets[0] = append([]byte{m.Buckets[0][0] ^ 1}, m.Buckets[0][1:]...) },
		"cut short":     func(m *Memory) { m.Buckets[0] = m.Buckets[0][:3] },
		"moved":         func(m *Memory) { m.Buckets[0] = slices.Clone(m.Buckets[1]) },
	} {
		var stores []*Memory
		o := build(t, Config{Blocks: 2, BlockSize: 4, NewStore: func(b int) Store {
			stores = append(stores, NewMemory(b))
			return stores[len(stores)-1]
		}})
		for i := range 40 {
			if err := o.Write(i%2, []byte("data")); err != nil {
				t.Fatal(err)
			}
		}
		change(stores[0])
		_, err := o.Read(0)
		if !errors.Is(err, ErrTampered) {
			t.Errorf("%s: %v", name, err)
		}
		if err2 := o.Write(1, nil); err2 != err {
			t.Errorf("%s: went on after %v: %v", name, err, err2)
		}
	}
}

// broken fails after a number of calls.
type broken struct {
	Store
	calls *int
}

var errBroken = errors.New("broken")

func (b broken) Read(i int) ([]byte, error) {
	if *b.calls--; *b.calls < 0 {
		return nil, errBroken
	}
	return b.Store.Read(i)
}

func (b broken) Write(i int, data []byte) error {
	if *b.calls--; *b.calls < 0 {
		return errBroken
	}
	return b.Store.Write(i, data)
}

func TestStoreFailures(t *testing.T) {
	for after := range 14 {
		calls := after
		o := build(t, Config{Blocks: 8, BlockSize: 4, Keep: 1, NewStore: func(b int) Store {
			return broken{NewMemory(b), &calls}
		}})
		var err error
		for i := 0; err == nil && i < 8; i++ {
			_, err = o.Read(i)
		}
		if !errors.Is(err, errBroken) {
			t.Fatal(after, err)
		}
	}
	m := NewMemory(1)
	if _, err := m.Read(1); err == nil {
		t.Error("read past the end")
	}
	if err := m.Write(-1, nil); err == nil {
		t.Error("wrote before the start")
	}
}

func TestBadUse(t *testing.T) {
	for _, c := range []Config{{}, {Blocks: 1}, {Blocks: 1, BlockSize: 1, Z: 99}, {Blocks: 1, BlockSize: 1, Keep: -1}} {
		if _, err := New(c); err == nil {
			t.Error(c)
		}
	}
	o := build(t, Config{Blocks: 4, BlockSize: 2})
	if _, err := o.Read(4); err == nil {
		t.Error("read past the end")
	}
	if err := o.Write(-1, nil); err == nil {
		t.Error("wrote before the start")
	}
	if err := o.Write(0, []byte("abc")); err == nil {
		t.Error("too long a value")
	}
}

func BenchmarkAccess(b *testing.B) {
	o := build(b, Config{Blocks: 1 << 16, BlockSize: 64, Keep: 256})
	i := 0
	for b.Loop() {
		o.Read(i % (1 << 16))
		i++
	}
}
