// Package persist has structures that are never changed in place: an update
// returns a new version and leaves the old one as it was, and the two share
// everything that the update did not touch. A map (a compressed hash array
// mapped trie) and a sequence (a finger tree) are here.
package persist

import (
	"math/bits"
)

const (
	branchBits = 5
	branch     = 1 << branchBits
	maxShift   = 60 // the 64-bit hash is spent after 12 levels of 5 bits and one of 4
)

// Map is a persistent map from K to V. The zero value is not usable: make one
// with NewMap. A Map is a value, and any number of goroutines may read it and
// derive new maps from it.
//
// It is a CHAMP (Steindorfer and Vinju, 2015): each node has two bitmaps of 32
// bits, one for the slots that hold an entry and one for the slots that hold a
// child, and keeps entries and children in two packed arrays. Entries sit as
// high as they can, and a child with a single entry is pulled up into its
// parent, so that the shape depends only on which keys are in the map and not
// on the order of the updates. Two maps with the same keys have the same shape,
// which is what makes Equal cheap.
type Map[K comparable, V any] struct {
	root *mnode[K, V]
	hash func(K) uint64
	n    int
}

type entry[K comparable, V any] struct {
	key K
	val V
	h   uint64
}

// mnode is a node. At the last level it holds a list of entries whose hashes
// are all equal, in coll.
type mnode[K comparable, V any] struct {
	dataMap, nodeMap uint32
	entries          []entry[K, V]
	kids             []*mnode[K, V]
	coll             bool
	owner            *token // set when a Builder made the node, and may change it
}

type token struct{ _ byte }

// NewMap makes an empty map. The hash must give equal keys equal values, and
// should spread the bits well: the trie takes five at a time, from the low end.
func NewMap[K comparable, V any](hash func(K) uint64) Map[K, V] {
	return Map[K, V]{root: &mnode[K, V]{}, hash: hash}
}

// Len is the number of entries.
func (m Map[K, V]) Len() int { return m.n }

func index(h uint64, shift uint) uint32 { return uint32(h>>shift) & (branch - 1) }
func bit(h uint64, shift uint) uint32   { return 1 << index(h, shift) }

// Get finds a key.
func (m Map[K, V]) Get(k K) (V, bool) {
	h := m.hash(k)
	n := m.root
	for shift := uint(0); ; shift += branchBits {
		if n.coll {
			for _, e := range n.entries {
				if e.key == k {
					return e.val, true
				}
			}
			break
		}
		b := bit(h, shift)
		if n.dataMap&b != 0 {
			e := n.entries[bits.OnesCount32(n.dataMap&(b-1))]
			if e.key == k {
				return e.val, true
			}
			break
		}
		if n.nodeMap&b == 0 {
			break
		}
		n = n.kids[bits.OnesCount32(n.nodeMap&(b-1))]
	}
	var zero V
	return zero, false
}

// Set returns a map with k set to v. The receiver is not changed.
func (m Map[K, V]) Set(k K, v V) Map[K, V] {
	root, added := set(m.root, nil, entry[K, V]{k, v, m.hash(k)}, 0)
	if !added && root == m.root {
		return m
	}
	m.root = root
	if added {
		m.n++
	}
	return m
}

// Delete returns a map without k.
func (m Map[K, V]) Delete(k K) Map[K, V] {
	root, removed := del(m.root, nil, k, m.hash(k), 0)
	if !removed {
		return m
	}
	m.root = root
	m.n--
	return m
}

// edit gives the node that an update may write to: the node itself if the
// builder made it, and else a copy.
func (n *mnode[K, V]) edit(own *token, extra int) *mnode[K, V] {
	if own != nil && n.owner == own {
		steals.Inc()
		return n
	}
	allocs.Inc("map")
	c := &mnode[K, V]{dataMap: n.dataMap, nodeMap: n.nodeMap, coll: n.coll, owner: own}
	c.entries = make([]entry[K, V], len(n.entries), len(n.entries)+max(extra, 0))
	copy(c.entries, n.entries)
	c.kids = make([]*mnode[K, V], len(n.kids), len(n.kids)+max(extra, 0))
	copy(c.kids, n.kids)
	return c
}

func insertAt[T any](s []T, i int, x T) []T {
	var zero T
	s = append(s, zero)
	copy(s[i+1:], s[i:])
	s[i] = x
	return s
}

func removeAt[T any](s []T, i int) []T {
	copy(s[i:], s[i+1:])
	var zero T
	s[len(s)-1] = zero
	return s[:len(s)-1]
}

func set[K comparable, V any](n *mnode[K, V], own *token, e entry[K, V], shift uint) (*mnode[K, V], bool) {
	if n.coll {
		for i, c := range n.entries {
			if c.key == e.key {
				if equalValues(c.val, e.val) {
					return n, false
				}
				n = n.edit(own, 0)
				n.entries[i] = e
				return n, false
			}
		}
		n = n.edit(own, 1)
		n.entries = append(n.entries, e)
		return n, true
	}
	b := bit(e.h, shift)
	switch {
	case n.dataMap&b != 0:
		i := bits.OnesCount32(n.dataMap & (b - 1))
		old := n.entries[i]
		if old.key == e.key {
			if equalValues(old.val, e.val) {
				return n, false
			}
			n = n.edit(own, 0)
			n.entries[i] = e
			return n, false
		}
		// two keys want the slot: both move into a child
		child := pair(old, e, shift+branchBits, own)
		n = n.edit(own, 1)
		n.entries = removeAt(n.entries, i)
		n.dataMap &^= b
		n.kids = insertAt(n.kids, bits.OnesCount32(n.nodeMap&(b-1)), child)
		n.nodeMap |= b
		return n, true
	case n.nodeMap&b != 0:
		i := bits.OnesCount32(n.nodeMap & (b - 1))
		child, added := set(n.kids[i], own, e, shift+branchBits)
		if child == n.kids[i] {
			return n, added // changed in place, by a builder, or not changed
		}
		n = n.edit(own, 0)
		n.kids[i] = child
		return n, added
	}
	n = n.edit(own, 1)
	n.entries = insertAt(n.entries, bits.OnesCount32(n.dataMap&(b-1)), e)
	n.dataMap |= b
	return n, true
}

// equalValues says whether setting a value would change nothing. Values are
// any, so only those that can be compared are: for the others it says no.
func equalValues[V any](a, b V) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return any(a) == any(b)
}

// pair makes the node that holds two entries whose keys differ, and whose
// hashes agree on the levels above shift.
func pair[K comparable, V any](a, b entry[K, V], shift uint, own *token) *mnode[K, V] {
	allocs.Inc("map")
	if shift > maxShift {
		return &mnode[K, V]{coll: true, entries: []entry[K, V]{a, b}, owner: own}
	}
	ia, ib := index(a.h, shift), index(b.h, shift)
	if ia == ib {
		return &mnode[K, V]{nodeMap: 1 << ia, kids: []*mnode[K, V]{pair(a, b, shift+branchBits, own)}, owner: own}
	}
	if ia > ib {
		a, b = b, a
	}
	return &mnode[K, V]{dataMap: 1<<index(a.h, shift) | 1<<index(b.h, shift), entries: []entry[K, V]{a, b}, owner: own}
}

func del[K comparable, V any](n *mnode[K, V], own *token, k K, h uint64, shift uint) (*mnode[K, V], bool) {
	if n.coll {
		for i, c := range n.entries {
			if c.key == k {
				n = n.edit(own, 0)
				n.entries = removeAt(n.entries, i)
				return n, true
			}
		}
		return n, false
	}
	b := bit(h, shift)
	switch {
	case n.dataMap&b != 0:
		i := bits.OnesCount32(n.dataMap & (b - 1))
		if n.entries[i].key != k {
			return n, false
		}
		n = n.edit(own, 0)
		n.entries = removeAt(n.entries, i)
		n.dataMap &^= b
		return n, true
	case n.nodeMap&b != 0:
		i := bits.OnesCount32(n.nodeMap & (b - 1))
		child, removed := del(n.kids[i], own, k, h, shift+branchBits)
		if !removed {
			return n, false
		}
		n = n.edit(own, 1)
		if child.single() {
			// the child is down to one entry: keep it here, where it belongs
			n.kids = removeAt(n.kids, i)
			n.nodeMap &^= b
			n.entries = insertAt(n.entries, bits.OnesCount32(n.dataMap&(b-1)), child.entries[0])
			n.dataMap |= b
		} else {
			n.kids[i] = child
		}
		return n, true
	}
	return n, false
}

// single says that a node holds one entry and nothing else, so that its parent
// should hold the entry itself. (Not the root, which has no parent to ask.)
func (n *mnode[K, V]) single() bool { return len(n.entries) == 1 && len(n.kids) == 0 }

// Range calls f on every entry, in no order that the caller should rely on,
// until f says false.
func (m Map[K, V]) Range(f func(K, V) bool) { m.root.each(f) }

func (n *mnode[K, V]) each(f func(K, V) bool) bool {
	for _, e := range n.entries {
		if !f(e.key, e.val) {
			return false
		}
	}
	for _, c := range n.kids {
		if !c.each(f) {
			return false
		}
	}
	return true
}

// Equal says whether two maps hold the same keys with the same values (compared
// with eq). It skips every subtree that the maps share, so that two versions
// that differ by a few updates are compared in time that depends on the few.
func (m Map[K, V]) Equal(o Map[K, V], eq func(a, b V) bool) bool {
	return m.n == o.n && sameNode(m.root, o.root, eq)
}

func sameNode[K comparable, V any](a, b *mnode[K, V], eq func(x, y V) bool) bool {
	if a == b {
		return true
	}
	if a.coll || b.coll {
		return a.coll && b.coll && sameCollision(a, b, eq)
	}
	// the shape is canonical, so maps with the same keys have nodes with the same bitmaps
	if a.dataMap != b.dataMap || a.nodeMap != b.nodeMap {
		return false
	}
	for i, e := range a.entries {
		if e.key != b.entries[i].key || !eq(e.val, b.entries[i].val) {
			return false
		}
	}
	for i, c := range a.kids {
		if !sameNode(c, b.kids[i], eq) {
			return false
		}
	}
	return true
}

// sameCollision compares two lists whose entries may be in different orders.
func sameCollision[K comparable, V any](a, b *mnode[K, V], eq func(x, y V) bool) bool {
	if len(a.entries) != len(b.entries) {
		return false
	}
	for _, e := range a.entries {
		found := false
		for _, f := range b.entries {
			if e.key == f.key {
				found = eq(e.val, f.val)
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Diff calls f for each key whose value differs between m and o, with the
// value in each and whether each has the key. Subtrees that both maps share
// are not visited, nor are entries that are the same in nodes of the same shape.
func (m Map[K, V]) Diff(o Map[K, V], eq func(a, b V) bool, f func(k K, mv V, mHas bool, ov V, oHas bool)) {
	left, right := map[K]V{}, map[K]V{}
	diffNodes(m.root, o.root, eq, left, right)
	for k, v := range left {
		if w, ok := right[k]; !ok {
			var zero V
			f(k, v, true, zero, false)
		} else if !eq(v, w) {
			f(k, v, true, w, true)
		}
	}
	for k, w := range right {
		if _, ok := left[k]; !ok {
			var zero V
			f(k, zero, false, w, true)
		}
	}
}

// diffNodes descends two tries together while their shapes agree, and gathers
// the entries of the nodes below which something may differ.
func diffNodes[K comparable, V any](a, b *mnode[K, V], eq func(x, y V) bool, left, right map[K]V) {
	if a == b {
		return
	}
	if a.coll || b.coll || a.dataMap != b.dataMap || a.nodeMap != b.nodeMap {
		a.each(func(k K, v V) bool { left[k] = v; return true })
		b.each(func(k K, v V) bool { right[k] = v; return true })
		return
	}
	for i, e := range a.entries {
		if f := b.entries[i]; e.key != f.key || !eq(e.val, f.val) {
			left[e.key], right[f.key] = e.val, f.val
		}
	}
	for i, c := range a.kids {
		diffNodes(c, b.kids[i], eq, left, right)
	}
}

// A Builder makes a map by many updates that nobody sees between. It changes
// the nodes that it made itself in place, and copies only the nodes that came
// with the map it started from, so that building a map of n entries copies
// about n nodes and not n paths. Map ends it, and the builder is not used after.
type Builder[K comparable, V any] struct {
	m   Map[K, V]
	own *token
}

// Builder starts a builder from the map.
func (m Map[K, V]) Builder() *Builder[K, V] { return &Builder[K, V]{m: m, own: new(token)} }

func (b *Builder[K, V]) live() {
	if b.own == nil {
		panic("persist: builder used after Map")
	}
}

// Len is the number of entries so far.
func (b *Builder[K, V]) Len() int { return b.m.n }

// Get finds a key.
func (b *Builder[K, V]) Get(k K) (V, bool) { return b.m.Get(k) }

// Set sets a key, in place.
func (b *Builder[K, V]) Set(k K, v V) {
	b.live()
	root, added := set(b.m.root, b.own, entry[K, V]{k, v, b.m.hash(k)}, 0)
	b.m.root = root
	if added {
		b.m.n++
	}
}

// Delete removes a key, in place.
func (b *Builder[K, V]) Delete(k K) {
	b.live()
	root, removed := del(b.m.root, b.own, k, b.m.hash(k), 0)
	b.m.root = root
	if removed {
		b.m.n--
	}
}

// Map ends the builder and returns what it made.
func (b *Builder[K, V]) Map() Map[K, V] {
	b.live()
	b.own = nil
	return b.m
}

// HashUint64 mixes an integer into a hash (the finalizer of splitmix64).
func HashUint64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}

// HashString hashes a string (FNV-1a, then mixed, since FNV's low bits are weak).
func HashString(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * 1099511628211
	}
	return HashUint64(h)
}

// MapStats describes the shape of a map.
type MapStats struct {
	Entries    int
	Nodes      int
	Collisions int // nodes that hold keys whose whole hashes are equal
	Depth      int // nodes on the longest path
}

// Stats walks the map.
func (m Map[K, V]) Stats() MapStats {
	var s MapStats
	var walk func(n *mnode[K, V], depth int)
	walk = func(n *mnode[K, V], depth int) {
		s.Nodes++
		s.Entries += len(n.entries)
		s.Depth = max(s.Depth, depth)
		if n.coll {
			s.Collisions++
		}
		for _, c := range n.kids {
			walk(c, depth+1)
		}
	}
	walk(m.root, 1)
	return s
}

// Shared says how many of the nodes of m are the very nodes of o, and how many
// m has: what two versions have in common, in memory.
func (m Map[K, V]) Shared(o Map[K, V]) (shared, total int) {
	seen := map[*mnode[K, V]]bool{}
	var mark func(n *mnode[K, V])
	mark = func(n *mnode[K, V]) {
		seen[n] = true
		for _, c := range n.kids {
			mark(c)
		}
	}
	mark(o.root)
	var count func(n *mnode[K, V])
	count = func(n *mnode[K, V]) {
		total++
		if seen[n] {
			shared++ // and so are all the nodes below it, which are counted on the way down
		}
		for _, c := range n.kids {
			count(c)
		}
	}
	count(m.root)
	return
}
