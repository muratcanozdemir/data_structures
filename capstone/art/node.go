package art

import "slices"

// A node is a leaf (a whole key and its value) or an inner node of one of four
// kinds, which differ in how they find the child for a byte. The kinds and
// their limits are the paper's (Leis, Kemper and Neumann, 2013).
type kind uint8

const (
	leafKind kind = iota
	kind4         // up to 4 children: sorted bytes, searched in order
	kind16        // 5 to 16: sorted bytes, searched by binary search (the paper uses SIMD)
	kind48        // 17 to 48: a 256-entry table of slots, and 48 slots
	kind256       // 49 to 256: a child for every byte
)

// Sizes at which a node changes kind. A node shrinks at a smaller count than
// the one at which it grew, so that a key added and removed again does not
// make a node change back and forth.
var (
	capacity = [...]int{kind4: 4, kind16: 16, kind48: 48, kind256: 256}
	shrinkAt = [...]int{kind16: 3, kind48: 12, kind256: 37}
)

type node[V any] struct {
	kind kind

	// A leaf holds the whole key, so that the tree need not store the part of
	// a key below the point where it is the only one (lazy expansion).
	key   string
	value V

	// An inner node holds the bytes every key below it shares, after the
	// bytes its parent used to find it (path compression); the leaf for the
	// key that ends exactly here, if there is one; and its children.
	prefix string
	end    *node[V]
	count  int
	keys   []byte     // kinds 4 and 16: the bytes, sorted; kind 48: 256 slots, 0 for none, else slot+1
	kids   []*node[V] // kinds 4 and 16: parallel to keys; kind 48: slots; kind 256: by byte
}

func newLeaf[V any](key string, v V) *node[V] { return &node[V]{kind: leafKind, key: key, value: v} }

func newInner[V any](k kind, prefix string) *node[V] {
	n := &node[V]{kind: k, prefix: prefix}
	switch k {
	case kind4, kind16:
		n.keys = make([]byte, 0, capacity[k])
		n.kids = make([]*node[V], 0, capacity[k])
	case kind48:
		n.keys = make([]byte, 256)
		n.kids = make([]*node[V], 48)
	case kind256:
		n.kids = make([]*node[V], 256)
	}
	return n
}

// find returns the child for byte b, or nil.
func (n *node[V]) find(b byte) *node[V] {
	switch n.kind {
	case kind4:
		for i, k := range n.keys {
			if k == b {
				return n.kids[i]
			}
		}
	case kind16:
		if i, ok := slices.BinarySearch(n.keys, b); ok {
			return n.kids[i]
		}
	case kind48:
		if s := n.keys[b]; s != 0 {
			return n.kids[s-1]
		}
	case kind256:
		return n.kids[b]
	}
	return nil
}

// set puts c where byte b leads. For a byte already there it replaces the
// child. For a new byte the node must have room.
func (n *node[V]) set(b byte, c *node[V]) {
	switch n.kind {
	case kind4, kind16:
		i, ok := slices.BinarySearch(n.keys, b)
		if ok {
			n.kids[i] = c
			return
		}
		n.keys = slices.Insert(n.keys, i, b)
		n.kids = slices.Insert(n.kids, i, c)
	case kind48:
		if s := n.keys[b]; s != 0 {
			n.kids[s-1] = c
			return
		}
		slot := slices.Index(n.kids, nil)
		n.kids[slot] = c
		n.keys[b] = byte(slot + 1)
	case kind256:
		if n.kids[b] == nil {
			n.count++
		}
		n.kids[b] = c
		return
	}
	n.count++
}

// remove takes away the child for byte b.
func (n *node[V]) remove(b byte) {
	switch n.kind {
	case kind4, kind16:
		i, _ := slices.BinarySearch(n.keys, b)
		n.keys = slices.Delete(n.keys, i, i+1)
		n.kids = slices.Delete(n.kids, i, i+1)
	case kind48:
		n.kids[n.keys[b]-1] = nil
		n.keys[b] = 0
	case kind256:
		n.kids[b] = nil
	}
	n.count--
}

// each calls visit for each child in the order of its byte, until it returns
// false, and reports whether it ran to the end.
func (n *node[V]) each(visit func(b byte, c *node[V]) bool) bool {
	switch n.kind {
	case kind4, kind16:
		for i, b := range n.keys {
			if !visit(b, n.kids[i]) {
				return false
			}
		}
	case kind48:
		for b, s := range n.keys {
			if s != 0 && !visit(byte(b), n.kids[s-1]) {
				return false
			}
		}
	case kind256:
		for b, c := range n.kids {
			if c != nil && !visit(byte(b), c) {
				return false
			}
		}
	}
	return true
}

// resized returns a node of kind k with the same path, key and children.
func (n *node[V]) resized(k kind) *node[V] {
	if k > n.kind {
		resizes.Inc("grow")
	} else {
		resizes.Inc("shrink")
	}
	m := newInner[V](k, n.prefix)
	m.end = n.end
	n.each(func(b byte, c *node[V]) bool { m.set(b, c); return true })
	return m
}

// only returns the one child of a node that has one, and its byte.
func (n *node[V]) only() (byte, *node[V]) {
	var at byte
	var child *node[V]
	n.each(func(b byte, c *node[V]) bool { at, child = b, c; return false })
	return at, child
}
