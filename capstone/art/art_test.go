package art

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// model is the sorted map the tree must agree with.
type model map[string]int

func (m model) sorted() []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (m model) scan(from, to string) []string {
	var out []string
	for _, k := range m.sorted() {
		if k >= from && (to == "" || k < to) {
			out = append(out, k)
		}
	}
	return out
}

func scanned(t *Tree[int], from, to string) []string {
	var out []string
	t.Scan(from, to, func(k string, _ int) bool { out = append(out, k); return true })
	return out
}

// keyspaces are the kinds of key a tree meets: each stresses another part of it.
var keyspaces = map[string]func(r *rand.Rand) string{
	// four bytes of a counter: dense, so nodes fill up to 256 ways
	"dense": func(r *rand.Rand) string {
		return string(binary.BigEndian.AppendUint32(nil, uint32(r.IntN(3000))))
	},
	// few letters, any length: many keys are prefixes of others
	"prefixes": func(r *rand.Rand) string {
		b := make([]byte, r.IntN(7))
		for i := range b {
			b[i] = "ab"[r.IntN(2)]
		}
		return string(b)
	},
	// any bytes, zero and 0xff among them, since they are edges of the order
	"binary": func(r *rand.Rand) string {
		b := make([]byte, r.IntN(5))
		for i := range b {
			b[i] = []byte{0, 1, 0x7f, 0x80, 0xfe, 0xff}[r.IntN(6)]
		}
		return string(b)
	},
	// long shared paths with a short tail
	"paths": func(r *rand.Rand) string {
		return fmt.Sprintf("/usr/local/lib/%d/%s", r.IntN(4), strings.Repeat("x", r.IntN(3))+fmt.Sprint(r.IntN(40)))
	},
	"random": func(r *rand.Rand) string {
		b := make([]byte, 1+r.IntN(10))
		for i := range b {
			b[i] = byte(r.Uint32())
		}
		return string(b)
	},
}

func TestAgainstModel(t *testing.T) {
	for name, gen := range keyspaces {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(7, 7))
			tree, want := New[int](), model{}
			for i := range 20000 {
				k := gen(r)
				// The tree grows for a while and then is cut back, so that
				// nodes both grow and shrink.
				removing := (i/4000)%2 == 1
				switch op := r.IntN(10); {
				case op < 5 && !removing, op < 2:
					old, replaced := tree.Put(k, i)
					wantOld, had := want[k]
					if replaced != had || old != wantOld {
						t.Fatalf("Put(%q) replaced %v, %d; want %v, %d", k, replaced, old, had, wantOld)
					}
					want[k] = i
				case op < 8:
					_, had := want[k]
					if got := tree.Delete(k); got != had {
						t.Fatalf("Delete(%q) = %v, want %v", k, got, had)
					}
					delete(want, k)
				default:
					v, ok := tree.Get(k)
					if wv, wok := want[k]; ok != wok || v != wv {
						t.Fatalf("Get(%q) = %d, %v; want %d, %v", k, v, ok, wv, wok)
					}
				}
				if tree.Len() != len(want) {
					t.Fatalf("Len %d, want %d", tree.Len(), len(want))
				}
				if i%97 == 0 {
					if err := tree.check(); err != nil {
						t.Fatalf("after %d operations: %v", i, err)
					}
				}
				if i%501 == 0 {
					from, to := gen(r), gen(r)
					if got, want := scanned(tree, from, to), want.scan(from, to); !slices.Equal(got, want) {
						t.Fatalf("Scan(%q, %q) = %q, want %q", from, to, got, want)
					}
					p := gen(r)
					var got []string
					tree.Prefix(p, func(k string, _ int) bool { got = append(got, k); return true })
					var wantKeys []string
					for _, k := range want.sorted() {
						if strings.HasPrefix(k, p) {
							wantKeys = append(wantKeys, k)
						}
					}
					if !slices.Equal(got, wantKeys) {
						t.Fatalf("Prefix(%q) = %q, want %q", p, got, wantKeys)
					}
					if keys := want.sorted(); len(keys) > 0 {
						lo, _, _ := tree.Min()
						hi, _, _ := tree.Max()
						if lo != keys[0] || hi != keys[len(keys)-1] {
							t.Fatalf("Min, Max = %q, %q; want %q, %q", lo, hi, keys[0], keys[len(keys)-1])
						}
					}
				}
			}
			if got := scanned(tree, "", ""); !slices.Equal(got, want.sorted()) {
				t.Fatalf("the whole scan differs: %d keys, want %d", len(got), len(want))
			}
		})
	}
}

// Nodes take the next size up when full, and the next size down well before they
// would be full of the smaller kind again.
func TestNodesGrowAndShrink(t *testing.T) {
	tree := New[int]()
	kindAt := func() kind { return tree.root.kind }
	for i := range 256 {
		tree.Put(string([]byte{byte(i)}), i)
		var want kind
		switch n := i + 1; {
		case n == 1:
			want = leafKind // a single key is a leaf
		case n <= 4:
			want = kind4
		case n <= 16:
			want = kind16
		case n <= 48:
			want = kind48
		default:
			want = kind256
		}
		if kindAt() != want {
			t.Fatalf("%d children: kind %d, want %d", i+1, kindAt(), want)
		}
	}
	// Going down: a node keeps its kind until the count is well under the
	// kind below's limit.
	for n := 256; n > 4; n-- {
		tree.Delete(string([]byte{byte(n - 1)}))
		want := kind256
		switch left := n - 1; {
		case left <= 12:
			want = kind16
		case left <= 37:
			want = kind48
		}
		if err := tree.check(); err != nil {
			t.Fatal(err)
		}
		if left := n - 1; left > 3 && kindAt() != want {
			t.Fatalf("%d children left: kind %d, want %d", left, kindAt(), want)
		}
	}
	for i := 3; i >= 1; i-- {
		tree.Delete(string([]byte{byte(i)}))
	}
	if tree.root.kind != leafKind || tree.Len() != 1 {
		t.Fatalf("one key left, but the root is of kind %d", tree.root.kind)
	}
	tree.Delete("\x00")
	if tree.root != nil || tree.Len() != 0 {
		t.Fatal("an empty tree has a root")
	}
}

// Adding and removing one key at the edge of a size must not change the node
// back and forth.
func TestNoFlapping(t *testing.T) {
	tree := New[int]()
	for i := range 17 {
		tree.Put(string([]byte{byte(i)}), i)
	}
	before := resizes.Value("grow") + resizes.Value("shrink")
	for range 50 {
		tree.Delete("\x10")
		tree.Put("\x10", 1)
	}
	if got := resizes.Value("grow") + resizes.Value("shrink"); got != before {
		t.Fatalf("%v resizes for a key put and deleted 50 times", got-before)
	}
}

func TestPathCompression(t *testing.T) {
	tree := New[int]()
	tree.Put("a/long/shared/path/one", 1)
	if s := tree.Stats(); s.Keys != 1 || s.Inner != [4]int{} {
		t.Fatalf("one key: %+v", s)
	}
	tree.Put("a/long/shared/path/two", 2)
	s := tree.Stats()
	if s.Inner != [4]int{1} || s.Levels != 1 || tree.root.prefix != "a/long/shared/path/" {
		t.Fatalf("two keys: %+v, path %q", s, tree.root.prefix)
	}
	// A key that leaves the path cuts it.
	tree.Put("a/other", 3)
	if s := tree.Stats(); s.Inner != [4]int{2} || tree.root.prefix != "a/" {
		t.Fatalf("a key leaving the path: %+v, path %q", s, tree.root.prefix)
	}
	// And its removal joins the path again.
	tree.Delete("a/other")
	if s := tree.Stats(); s.Inner != [4]int{1} || tree.root.prefix != "a/long/shared/path/" {
		t.Fatalf("after removing it: %+v, path %q", s, tree.root.prefix)
	}
	if err := tree.check(); err != nil {
		t.Fatal(err)
	}
}

func TestKeysThatArePrefixes(t *testing.T) {
	tree := New[int]()
	keys := []string{"", "a", "ab", "abc", "abd", "b"}
	for i, k := range keys {
		tree.Put(k, i)
	}
	if got := scanned(tree, "", ""); !slices.Equal(got, keys) {
		t.Fatalf("scan = %q", got)
	}
	for i, k := range keys {
		if v, ok := tree.Get(k); !ok || v != i {
			t.Fatalf("Get(%q) = %d, %v", k, v, ok)
		}
	}
	for _, k := range []string{"abcd", "c", "\x00"} {
		if _, ok := tree.Get(k); ok {
			t.Fatalf("%q was found", k)
		}
	}
	// Removed in an order that leaves a node holding only a key of its own.
	for _, k := range []string{"abc", "abd", "ab", "", "a"} {
		if !tree.Delete(k) {
			t.Fatalf("Delete(%q) failed", k)
		}
		if err := tree.check(); err != nil {
			t.Fatalf("after deleting %q: %v", k, err)
		}
	}
	if k, _, _ := tree.Min(); k != "b" || tree.Len() != 1 {
		t.Fatalf("what is left: %q, %d keys", k, tree.Len())
	}
}

func TestBoundsAndStopping(t *testing.T) {
	tree := New[int]()
	for _, k := range []string{"a", "b", "c", "d"} {
		tree.Put(k, 0)
	}
	if got := scanned(tree, "b", "d"); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("[b, d) = %q", got)
	}
	if got := scanned(tree, "e", ""); got != nil {
		t.Fatalf("past the end: %q", got)
	}
	if got := scanned(tree, "", "a"); got != nil {
		t.Fatalf("before the start: %q", got)
	}
	var seen int
	tree.Scan("", "", func(string, int) bool { seen++; return seen < 2 })
	if seen != 2 {
		t.Fatalf("visit saw %d keys after saying stop at 2", seen)
	}
	if _, _, ok := New[int]().Min(); ok {
		t.Fatal("an empty tree has a Min")
	}
	if prefixEnd("a\xff\xff") != "b" || prefixEnd("\xff\xff") != "" || prefixEnd("") != "" {
		t.Fatal("prefixEnd")
	}
	var all []string
	tree.Prefix("", func(k string, _ int) bool { all = append(all, k); return true })
	if len(all) != 4 {
		t.Fatalf("the empty prefix matched %q", all)
	}
	tree.Put("\xff\xffz", 1)
	all = nil
	tree.Prefix("\xff", func(k string, _ int) bool { all = append(all, k); return true })
	if !slices.Equal(all, []string{"\xff\xffz"}) {
		t.Fatalf("a prefix of 0xff bytes matched %q", all)
	}
}

// The tree takes less room than a 256-way trie that has neither compression nor
// nodes of different sizes, by a wide margin for keys that are not dense.
func TestSmallerThanAPlainTrie(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	tree := New[int]()
	for range 5000 {
		tree.Put(string(binary.BigEndian.AppendUint64(nil, r.Uint64())), 0)
	}
	s := tree.Stats()
	plain := plainTrieBytes(scanned(tree, "", ""))
	if s.Bytes*10 > plain {
		t.Fatalf("%d bytes, against %d for a plain trie", s.Bytes, plain)
	}
	if s.Inner[0] == 0 || s.Mean > 3 {
		t.Fatalf("random 8-byte keys: %+v", s)
	}
}

func TestCheckFindsFaults(t *testing.T) {
	build := func() *Tree[int] {
		tree := New[int]()
		for i := range 30 {
			tree.Put(fmt.Sprintf("k%02d", i), i)
		}
		return tree
	}
	if err := build().check(); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*Tree[int], *node[int]){
		"size":    func(t *Tree[int], n *node[int]) { t.size++ },
		"count":   func(t *Tree[int], n *node[int]) { n.count++ },
		"kind":    func(t *Tree[int], n *node[int]) { n.kind = kind4 },
		"order":   func(t *Tree[int], n *node[int]) { n.keys[0], n.keys[1] = n.keys[1], n.keys[0] },
		"leafkey": func(t *Tree[int], n *node[int]) { n.kids[0].key = "zzz" },
	} {
		tree := build()
		// Three nodes of ten children each, under a root for the shared "k".
		spoil(tree, tree.root.find('0'))
		if tree.check() == nil {
			t.Errorf("a spoiled %s was not found", name)
		}
	}
}

func plainTrieBytes(sorted []string) int {
	nodes, prev := 1, ""
	for _, k := range sorted {
		nodes += len(k) - commonPrefix(prev, k)
		prev = k
	}
	return nodes * 256 * 8
}
