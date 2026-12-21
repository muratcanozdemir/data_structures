package oblivious

import (
	"errors"
	"math/bits"
)

// Layout is the order in which a tree's keys are stored.
type Layout int

const (
	// Sorted is the array itself, searched by halving.
	Sorted Layout = iota
	// BFS is a binary search tree with its levels one after another, as a heap is stored.
	BFS
	// VEB is the same tree in van Emde Boas order: the top half of its levels,
	// then each subtree below them, each laid out so again.
	VEB
)

func (l Layout) String() string { return [...]string{"sorted", "bfs", "veb"}[l] }

// ErrOrder is returned for keys that are not strictly increasing.
var ErrOrder = errors.New("oblivious: keys must be strictly increasing")

// Tree is a static set of keys that can be searched, in one of three layouts.
// A BFS or VEB tree is a perfect binary tree, and a set that is not the right
// size is padded at its top end with copies of its largest key.
type Tree struct {
	layout Layout
	n, h   int      // keys, and levels of the perfect tree
	slots  []uint64 // in the layout's order
}

func size(h int) int { return 1<<h - 1 }

// NewTree lays out keys, which must be strictly increasing.
func NewTree(keys []uint64, l Layout) (*Tree, error) {
	for i := 1; i < len(keys); i++ {
		if keys[i] <= keys[i-1] {
			return nil, ErrOrder
		}
	}
	t := &Tree{layout: l, n: len(keys)}
	if len(keys) == 0 {
		return t, nil
	}
	if l == Sorted {
		t.slots = append([]uint64(nil), keys...)
		return t, nil
	}
	t.h = 1
	for size(t.h) < len(keys) {
		t.h++
	}
	t.slots = make([]uint64, size(t.h))
	key := func(bfs uint64) uint64 { return keys[min(rankOf(bfs, t.h), len(keys)-1)] }
	if l == BFS {
		for i := range t.slots {
			t.slots[i] = key(uint64(i + 1))
		}
		return t, nil
	}
	place(0, t.h, 1, func(bfs uint64, pos int) { t.slots[pos] = key(bfs) })
	return t, nil
}

// rankOf is the place, in the sorted keys, of the node that is the bfs-th of a
// perfect tree of h levels (the root is the first, its children the second and
// third): a node on level d, p places from the left, has the p*2^(h-d) keys of
// the nodes before it in its level and below them, and the half of its own.
func rankOf(bfs uint64, h int) int {
	d := bits.Len64(bfs) - 1
	p := bfs - 1<<d
	return int(p<<(h-d)) + 1<<(h-d-1) - 1
}

// place tells emit where in the van Emde Boas order each node of the subtree
// of H levels that has the abstract number root goes, from offset off: the
// top H/2 levels, and then each tree that hangs from them.
func place(off, H int, root uint64, emit func(bfs uint64, pos int)) {
	if H == 1 {
		emit(root, off)
		return
	}
	top := H / 2
	bot := H - top
	place(off, top, root, emit)
	for j := 0; j < 1<<top; j++ {
		place(off+size(top)+j*size(bot), bot, root<<top+uint64(j), emit)
	}
}

// Len is the number of keys.
func (t *Tree) Len() int { return t.n }

// Words is the number of words the layout takes, with its padding.
func (t *Tree) Words() int { return len(t.slots) }

// Layout is how the keys are stored.
func (t *Tree) Layout() Layout { return t.layout }

// Search finds the first key not below k: its place among the keys, and
// whether it is k. It reads the words that it reads through c, which may be nil.
func (t *Tree) Search(k uint64, c *Cache) (rank int, found bool) {
	lookups.Inc(t.layout.String())
	if t.n == 0 {
		return 0, false
	}
	if t.layout == Sorted {
		lo, hi := 0, t.n
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			c.Touch(mid)
			if t.slots[mid] < k {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		return lo, lo < t.n && t.slots[lo] == k
	}
	w := walker{t: t, c: c, k: k}
	if t.layout == BFS {
		for i := uint64(1); i < 1<<t.h; {
			i = w.visit(int(i-1), i)
		}
	} else {
		w.sub(0, t.h, 1)
	}
	if w.cand == 0 {
		return t.n, false
	}
	rank = rankOf(w.cand, t.h)
	return rank, rank < t.n && w.candKey == k
}

// A walker goes down a perfect tree from its root, to the first key not below
// k: at each node it remembers the node if k is not above it, and goes left,
// or goes right if it is.
type walker struct {
	t       *Tree
	c       *Cache
	k       uint64
	cand    uint64 // the last node that k was not above, or 0
	candKey uint64
}

func (w *walker) visit(pos int, bfs uint64) uint64 {
	w.c.Touch(pos)
	x := w.t.slots[pos]
	if w.k <= x {
		w.cand, w.candKey = bfs, x
		return 2 * bfs
	}
	return 2*bfs + 1
}

// sub goes down the subtree of H levels that is the abstract node root and
// everything under it, stored from off, and returns the node that it leaves
// by. The same split as in place: down the top levels, which says which of the
// trees below to go on in, and down that.
func (w *walker) sub(off, H int, root uint64) uint64 {
	if H == 1 {
		return w.visit(off, root)
	}
	top := H / 2
	bot := H - top
	next := w.sub(off, top, root)
	j := int(next - root<<top)
	return w.sub(off+size(top)+j*size(bot), bot, next)
}
