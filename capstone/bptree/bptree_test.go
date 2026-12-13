package bptree

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// pairs returns n sorted pairs with gaps between the keys, so that there are
// missing keys to ask for.
func pairs(n int) []Pair {
	out := make([]Pair, n)
	for i := range out {
		out[i] = Pair{fmt.Sprintf("k%06d", 2*i+1), []byte(fmt.Sprint(i))}
	}
	return out
}

func build(t *testing.T, in []Pair) (*Tree, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tree")
	if err := Write(path, in, 42); err != nil {
		t.Fatal(err)
	}
	tree, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tree.Close() })
	return tree, path
}

func keys(t *testing.T, scan func(func(Pair)) error) []string {
	t.Helper()
	var out []string
	if err := scan(func(p Pair) { out = append(out, p.Key) }); err != nil {
		t.Fatal(err)
	}
	return out
}

// The sizes are those at which a level is added or a page is left part full.
func TestGetScanAndAll(t *testing.T) {
	for _, n := range []int{0, 1, fanout - 1, fanout, fanout + 1, fanout * fanout, fanout*fanout + 1} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			in := pairs(n)
			tree, _ := build(t, in)
			if tree.Meta() != 42 {
				t.Errorf("meta %d", tree.Meta())
			}
			var want []string
			for _, p := range in {
				want = append(want, p.Key)
				value, ok, err := tree.Get(p.Key)
				if err != nil || !ok || string(value) != string(p.Value) {
					t.Fatalf("get %s: %q %v %v", p.Key, value, ok, err)
				}
			}
			for i := range n + 1 {
				missing := fmt.Sprintf("k%06d", 2*i)
				if _, ok, err := tree.Get(missing); ok || err != nil {
					t.Fatalf("get %s: %v %v", missing, ok, err)
				}
			}
			if got := keys(t, tree.All); !slices.Equal(got, want) {
				t.Errorf("All gave %d keys of %d", len(got), n)
			}
			// Bounds on, between and beyond the keys.
			for _, b := range [][2]int{{0, 2*n + 2}, {1, 2}, {2, 2*n - 1}, {n, n + 130}, {127, 129}, {9, 9}, {2 * n, 0}} {
				from, to := fmt.Sprintf("k%06d", b[0]), fmt.Sprintf("k%06d", b[1])
				var inRange []string
				for _, k := range want {
					if k >= from && k < to {
						inRange = append(inRange, k)
					}
				}
				got := keys(t, func(visit func(Pair)) error { return tree.Scan(from, to, visit) })
				if !slices.Equal(got, inRange) {
					t.Errorf("scan [%s, %s): %d keys, want %d", from, to, len(got), len(inRange))
				}
			}
		})
	}
}

func TestReadsFewPages(t *testing.T) {
	tree, _ := build(t, pairs(20_000))
	tree.Get("k000101")
	if tree.PagesRead != 3 {
		t.Errorf("one lookup in three levels read %d pages", tree.PagesRead)
	}
	tree.Get("k000101")
	if tree.PagesRead != 3 {
		t.Errorf("a cached lookup read %d pages in all", tree.PagesRead)
	}
	tree.PagesRead = 0
	for i := range 1000 {
		tree.Get(fmt.Sprintf("absent%d", i))
	}
	// The Bloom filter lets about one in a hundred through.
	if tree.PagesRead > 50 {
		t.Errorf("1000 missing keys read %d pages", tree.PagesRead)
	}
}

func TestEmptyValueIsPresent(t *testing.T) {
	tree, _ := build(t, []Pair{{"k", []byte{}}})
	value, ok, err := tree.Get("k")
	if err != nil || !ok || value == nil || len(value) != 0 {
		t.Errorf("%v %v %v", value, ok, err)
	}
}

func TestDamage(t *testing.T) {
	_, path := build(t, pairs(200))
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	footer := binary.BigEndian.Uint64(good[len(good)-8:])
	for name, data := range map[string][]byte{
		"empty":           {},
		"short":           good[:5],
		"cut off":         good[:len(good)-9],
		"a bad footer":    flip(good, int(footer)+10),
		"a wrong pointer": flip(good, len(good)-1),
		"a huge pointer":  flip(good, len(good)-8),
	} {
		os.WriteFile(path, data, 0o600)
		if tree, err := Open(path); err == nil {
			tree.Close()
			t.Errorf("opened a file that is %s", name)
		}
	}
	// A damaged page is found when it is read, not taken as an answer.
	os.WriteFile(path, flip(good, 20), 0o600)
	tree, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if _, _, err := tree.Get("k000001"); err == nil {
		t.Error("read a damaged page")
	}
	if err := tree.All(func(Pair) {}); err == nil {
		t.Error("listed a damaged page")
	}
	if err := tree.Scan("", "z", func(Pair) {}); err == nil {
		t.Error("scanned a damaged page")
	}
}

func flip(data []byte, at int) []byte {
	out := slices.Clone(data)
	out[at] ^= 0x80
	return out
}
