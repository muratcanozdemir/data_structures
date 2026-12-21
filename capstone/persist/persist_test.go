package persist

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func eqInt(a, b int) bool { return a == b }

// check verifies the shape of a map: bitmaps agree with the arrays, every
// entry is where its hash leads, no child is one that could be pulled up, a
// list of collisions is only where the hash is spent, and the count is right.
func (m Map[K, V]) check() error {
	count := 0
	var walk func(n *mnode[K, V], shift uint, path uint64, root bool) error
	walk = func(n *mnode[K, V], shift uint, path uint64, root bool) error {
		count += len(n.entries)
		if n.coll {
			if shift <= maxShift {
				return fmt.Errorf("collision node at shift %d, where the hash is not spent", shift)
			}
			if len(n.entries) < 2 || len(n.kids) != 0 {
				return fmt.Errorf("collision node with %d entries and %d children", len(n.entries), len(n.kids))
			}
			for _, e := range n.entries {
				if e.h != n.entries[0].h {
					return fmt.Errorf("collision node with different hashes")
				}
			}
			return nil
		}
		if shift > maxShift+branchBits {
			return fmt.Errorf("node past the end of the hash")
		}
		if popcount(n.dataMap) != len(n.entries) || popcount(n.nodeMap) != len(n.kids) {
			return fmt.Errorf("bitmaps %b %b against %d entries and %d children", n.dataMap, n.nodeMap, len(n.entries), len(n.kids))
		}
		if n.dataMap&n.nodeMap != 0 {
			return fmt.Errorf("a slot holds an entry and a child")
		}
		for i, e := range n.entries {
			if m.hash(e.key) != e.h {
				return fmt.Errorf("stored hash of %v is wrong", e.key)
			}
			if e.h&(1<<shift-1) != path {
				return fmt.Errorf("entry %v is in the wrong place", e.key)
			}
			if popcount(n.dataMap&(bit(e.h, shift)-1)) != i {
				return fmt.Errorf("entry %v is out of order", e.key)
			}
		}
		for i, c := range n.kids {
			if !root && false {
				return nil
			}
			if c.single() {
				return fmt.Errorf("a child with one entry was left below its parent")
			}
			if len(c.entries) == 0 && len(c.kids) == 0 {
				return fmt.Errorf("an empty child")
			}
			// the slot of the i-th child
			slot, seen := uint32(0), 0
			for b := uint32(0); b < branch; b++ {
				if n.nodeMap&(1<<b) != 0 {
					if seen == i {
						slot = b
					}
					seen++
				}
			}
			if err := walk(c, shift+branchBits, path|uint64(slot)<<shift, false); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(m.root, 0, 0, true); err != nil {
		return err
	}
	if count != m.n {
		return fmt.Errorf("count of %d against %d entries", m.n, count)
	}
	return nil
}

func popcount(x uint32) (n int) {
	for ; x != 0; x &= x - 1 {
		n++
	}
	return
}

func sameAs(m Map[int, int], want map[int]int) error {
	if m.Len() != len(want) {
		return fmt.Errorf("len %d, want %d", m.Len(), len(want))
	}
	for k, v := range want {
		if got, ok := m.Get(k); !ok || got != v {
			return fmt.Errorf("key %d: got %d %v, want %d", k, got, ok, v)
		}
	}
	n := 0
	m.Range(func(k, v int) bool {
		n++
		if want[k] != v {
			n = -1 << 30
		}
		return true
	})
	if n != len(want) {
		return fmt.Errorf("range found %d entries of %d", n, len(want))
	}
	return m.check()
}

// hashes: a good one, one with few bits so that slots and paths collide, and
// one that gives every key the same hash.
var hashes = map[string]func(int) uint64{
	"good":   func(k int) uint64 { return HashUint64(uint64(k)) },
	"narrow": func(k int) uint64 { return HashUint64(uint64(k)) & 0x3ff },
	"low":    func(k int) uint64 { return uint64(k % 40) },
	"same":   func(int) uint64 { return 7 },
	"top":    func(k int) uint64 { return uint64(k%9) << 59 }, // differ only in the last levels
}

func TestMapAgainstModel(t *testing.T) {
	for name, h := range hashes {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(1, 2))
			m, want := NewMap[int, int](h), map[int]int{}
			type snap struct {
				m    Map[int, int]
				want map[int]int
			}
			var snaps []snap
			for i := 0; i < 6000; i++ {
				k := r.IntN(600)
				if r.IntN(3) == 0 {
					m = m.Delete(k)
					delete(want, k)
				} else {
					m = m.Set(k, i)
					want[k] = i
				}
				if i%100 == 0 {
					if err := sameAs(m, want); err != nil {
						t.Fatalf("op %d: %v", i, err)
					}
					snaps = append(snaps, snap{m, maps(want)})
				}
			}
			// every old version is as it was
			for i, s := range snaps {
				if err := sameAs(s.m, s.want); err != nil {
					t.Fatalf("version %d changed: %v", i, err)
				}
			}
		})
	}
}

func maps(m map[int]int) map[int]int {
	c := make(map[int]int, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

func TestMapEmptyAndMissing(t *testing.T) {
	m := NewMap[string, int](HashString)
	if _, ok := m.Get("x"); ok || m.Len() != 0 {
		t.Fatal("empty map has an entry")
	}
	if m.Delete("x").Len() != 0 {
		t.Fatal("delete from empty")
	}
	m1 := m.Set("a", 1).Set("b", 2)
	if m1.Delete("zz").root != m1.root {
		t.Error("deleting a missing key copied nodes")
	}
	if m2 := m1.Set("a", 1); m2.root != m1.root {
		t.Error("setting the value that is there copied nodes")
	}
	if m2 := m1.Set("a", 9); m2.root == m1.root {
		t.Error("changed value did not copy")
	} else if v, _ := m1.Get("a"); v != 1 {
		t.Error("old version saw the change")
	}
	if got := m1.Delete("a").Delete("b"); got.Len() != 0 || got.check() != nil {
		t.Error("map not empty after deleting all")
	}
}

// Values that cannot be compared must not make Set panic.
func TestMapUncomparableValues(t *testing.T) {
	m := NewMap[int, []int](func(k int) uint64 { return HashUint64(uint64(k)) })
	m = m.Set(1, []int{1}).Set(1, []int{1}).Set(2, nil)
	if v, _ := m.Get(1); !slices.Equal(v, []int{1}) || m.Len() != 2 {
		t.Fatal("wrong")
	}
}

// The shape does not depend on the order: the same keys, put in and taken out
// in other orders, give maps that Equal accepts node by node.
func TestMapCanonical(t *testing.T) {
	for name, h := range hashes {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(3, 4))
			keys := r.Perm(400)
			keep := keys[:250]
			a := NewMap[int, int](h)
			for _, k := range keys {
				a = a.Set(k, k)
			}
			for _, k := range keys[250:] {
				a = a.Delete(k)
			}
			b := NewMap[int, int](h)
			for _, k := range r.Perm(500)[:0] {
				_ = k
			}
			for _, i := range r.Perm(len(keep)) {
				b = b.Set(keep[i], keep[i])
			}
			if !a.Equal(b, eqInt) || !b.Equal(a, eqInt) {
				t.Fatal("same keys, other orders: not equal")
			}
			if a.Stats() != b.Stats() {
				t.Fatalf("shapes differ: %+v %+v", a.Stats(), b.Stats())
			}
			c := b.Set(keep[0], -1)
			if a.Equal(c, eqInt) {
				t.Fatal("different value accepted")
			}
			if a.Equal(b.Delete(keep[0]), eqInt) {
				t.Fatal("missing key accepted")
			}
			if a.Equal(b.Delete(keep[0]).Set(1000, 1000), eqInt) {
				t.Fatal("other key accepted")
			}
		})
	}
}

func TestMapDiff(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for name, h := range hashes {
		a := NewMap[int, int](h)
		wa := map[int]int{}
		for i := 0; i < 500; i++ {
			k := r.IntN(800)
			a, wa[k] = a.Set(k, i), i
		}
		b, wb := a, maps(wa)
		for i := 0; i < 60; i++ {
			k := r.IntN(900)
			switch r.IntN(3) {
			case 0:
				b = b.Delete(k)
				delete(wb, k)
			default:
				b, wb[k] = b.Set(k, -i), -i
			}
		}
		got := map[int][4]int{}
		a.Diff(b, eqInt, func(k, av int, aHas bool, bv int, bHas bool) {
			x := [4]int{av, bv, 0, 0}
			if aHas {
				x[2] = 1
			}
			if bHas {
				x[3] = 1
			}
			got[k] = x
		})
		want := map[int][4]int{}
		for k := 0; k < 900; k++ {
			av, aHas := wa[k]
			bv, bHas := wb[k]
			if aHas != bHas || av != bv {
				x := [4]int{av, bv, 0, 0}
				if aHas {
					x[2] = 1
				}
				if bHas {
					x[3] = 1
				}
				want[k] = x
			}
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d differences, want %d", name, len(got), len(want))
		}
		for k, w := range want {
			if got[k] != w {
				t.Fatalf("%s: key %d: %v, want %v", name, k, got[k], w)
			}
		}
	}
}

// An update makes about as many nodes as the map is deep, and shares the rest.
func TestMapSharing(t *testing.T) {
	m := NewMap[int, int](hashes["good"])
	for i := 0; i < 50000; i++ {
		m = m.Set(i, i)
	}
	st := m.Stats()
	n := m.Set(12345, -1)
	shared, total := n.Shared(m)
	if fresh := total - shared; fresh > st.Depth {
		t.Fatalf("a set made %d nodes in a map %d deep", fresh, st.Depth)
	}
	n = m.Set(-5, 5)
	if shared, total = n.Shared(m); total-shared > st.Depth+1 {
		t.Fatalf("an insert made %d nodes", total-shared)
	}
	if st.Depth > 6 {
		t.Errorf("a map of 50000 entries is %d deep", st.Depth)
	}
	if st.Entries != 50000 {
		t.Errorf("stats count %d entries", st.Entries)
	}
}

func TestBuilder(t *testing.T) {
	for name, h := range hashes {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(7, 8))
			base := NewMap[int, int](h)
			for i := 0; i < 300; i++ {
				base = base.Set(i, i)
			}
			baseWant := map[int]int{}
			for i := 0; i < 300; i++ {
				baseWant[i] = i
			}
			b, want := base.Builder(), maps(baseWant)
			reused := steals.Value()
			for i := 0; i < 4000; i++ {
				k := r.IntN(500)
				if r.IntN(3) == 0 {
					b.Delete(k)
					delete(want, k)
				} else {
					b.Set(k, i)
					want[k] = i
				}
			}
			if b.Len() != len(want) {
				t.Fatalf("len %d, want %d", b.Len(), len(want))
			}
			if v, ok := b.Get(want[0]); ok && v != want[want[0]] {
				_ = v
			}
			m := b.Map()
			if err := sameAs(m, want); err != nil {
				t.Fatal(err)
			}
			if err := sameAs(base, baseWant); err != nil {
				t.Fatalf("the map the builder started from changed: %v", err)
			}
			if steals.Value() == reused {
				t.Error("the builder never changed a node in place")
			}
			// the map it made is persistent again
			m2 := m.Set(1000, 1)
			if err := sameAs(m, want); err != nil {
				t.Fatalf("a set after the builder changed the map: %v", err)
			}
			if m2.Len() != m.Len()+1 {
				t.Error("set after builder lost")
			}
			// a second builder from the same map does not touch the first's nodes
			b2 := m.Builder()
			b2.Set(1, -1)
			b2.Delete(2)
			if err := sameAs(m, want); err != nil {
				t.Fatalf("second builder changed the map: %v", err)
			}
			func() {
				defer func() {
					if recover() == nil {
						t.Error("a finished builder was used")
					}
				}()
				b.Set(1, 1)
			}()
		})
	}
}

func TestHashes(t *testing.T) {
	if HashString("a") == HashString("b") || HashString("") == HashString("a") {
		t.Error("hash of strings collides")
	}
	// the low bits, which the trie reads first, are spread
	seen := map[uint64]bool{}
	for i := 0; i < 1000; i++ {
		seen[HashString(fmt.Sprint("key", i))&0x1f] = true
		seen[HashUint64(uint64(i))&0x1f+100] = true
	}
	if len(seen) < 60 {
		t.Errorf("only %d of 64 low-bit values used", len(seen))
	}
}

func FuzzMap(f *testing.F) {
	f.Add([]byte{0, 1, 0, 2, 1, 1, 0, 3})
	f.Add([]byte{0, 0, 0, 1, 0, 2, 1, 0, 1, 1, 1, 2})
	f.Fuzz(func(t *testing.T, ops []byte) {
		for name, h := range hashes {
			m, want := NewMap[int, int](h), map[int]int{}
			var old []Map[int, int]
			var oldWant []map[int]int
			for i := 0; i+1 < len(ops); i += 2 {
				k := int(ops[i+1])
				if ops[i]%3 == 0 {
					m = m.Delete(k)
					delete(want, k)
				} else {
					m = m.Set(k, i)
					want[k] = i
				}
				if i%16 == 0 {
					old, oldWant = append(old, m), append(oldWant, maps(want))
				}
			}
			if err := sameAs(m, want); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for i := range old {
				if err := sameAs(old[i], oldWant[i]); err != nil {
					t.Fatalf("%s: old version: %v", name, err)
				}
			}
		}
	})
}
