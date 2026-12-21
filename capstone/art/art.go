// Package art is a sorted map from string keys, an adaptive radix tree (Leis,
// Kemper and Neumann, 2013). A key is spelled out a byte at a time down the
// tree, so a lookup costs the length of the key, not the logarithm of the
// number of keys, and the order is the keys' own: scans and prefix queries
// walk the tree in order. What keeps a 256-way tree small is that a node has
// the size its children need: four, sixteen, 48 or 256 of them. Runs of bytes
// that every key below a node shares are kept in the node, and a key alone in
// its subtree is stored whole in a leaf.
package art

import (
	"strings"
)

// Tree is not safe for concurrent use.
type Tree[V any] struct {
	root *node[V]
	size int
}

// New returns an empty tree.
func New[V any]() *Tree[V] { return &Tree[V]{} }

// Len returns the number of keys.
func (t *Tree[V]) Len() int { return t.size }

// Get returns the value for key.
func (t *Tree[V]) Get(key string) (V, bool) {
	n, depth := t.root, 0
	for n != nil {
		if n.kind == leafKind {
			if n.key == key {
				return n.value, true
			}
			break
		}
		if !strings.HasPrefix(key[depth:], n.prefix) {
			break
		}
		depth += len(n.prefix)
		if depth == len(key) {
			if n.end != nil {
				return n.end.value, true
			}
			break
		}
		n = n.find(key[depth])
		depth++
	}
	var zero V
	return zero, false
}

// Put sets the value for key, and returns the value it replaced, if any.
func (t *Tree[V]) Put(key string, v V) (old V, replaced bool) {
	t.root = t.put(t.root, key, 0, v, &old, &replaced)
	if !replaced {
		t.size++
	}
	return old, replaced
}

// put adds key below n, where depth bytes of the key lead to n, and returns the
// node that takes n's place, which differs from n when n changes kind, is
// split, or is not there.
func (t *Tree[V]) put(n *node[V], key string, depth int, v V, old *V, replaced *bool) *node[V] {
	if n == nil {
		return newLeaf(key, v)
	}
	if n.kind == leafKind {
		if n.key == key {
			*old, *replaced, n.value = n.value, true, v
			return n
		}
		// Two keys where there was one: a node for what they share, and a
		// way on for each byte after it.
		shared := commonPrefix(n.key[depth:], key[depth:])
		parent := newInner[V](kind4, key[depth:depth+shared])
		parent.attach(n, depth+shared)
		parent.attach(newLeaf(key, v), depth+shared)
		return parent
	}
	shared := commonPrefix(n.prefix, key[depth:])
	if shared < len(n.prefix) {
		// The key leaves the path that n keeps: cut it, and hang n and the
		// new key from the cut.
		splits.Inc()
		parent := newInner[V](kind4, n.prefix[:shared])
		parent.set(n.prefix[shared], n)
		n.prefix = n.prefix[shared+1:]
		parent.attach(newLeaf(key, v), depth+shared)
		return parent
	}
	depth += shared
	if depth == len(key) {
		if n.end != nil {
			*old, *replaced, n.end.value = n.end.value, true, v
		} else {
			n.end = newLeaf(key, v)
		}
		return n
	}
	b := key[depth]
	if child := n.find(b); child != nil {
		n.set(b, t.put(child, key, depth+1, v, old, replaced))
		return n
	}
	if n.count == capacity[n.kind] {
		n = n.resized(n.kind + 1)
	}
	n.set(b, newLeaf(key, v))
	return n
}

// attach hangs a leaf below a node that has room, by the byte of its key at
// depth, or as the key that ends here.
func (n *node[V]) attach(leaf *node[V], depth int) {
	if len(leaf.key) == depth {
		n.end = leaf
	} else {
		n.set(leaf.key[depth], leaf)
	}
}

// Delete removes key and reports whether it was there.
func (t *Tree[V]) Delete(key string) bool {
	root, found := t.delete(t.root, key, 0)
	if found {
		t.root = root
		t.size--
	}
	return found
}

// delete removes key from below n and returns the node that takes n's place.
func (t *Tree[V]) delete(n *node[V], key string, depth int) (*node[V], bool) {
	if n == nil {
		return nil, false
	}
	if n.kind == leafKind {
		if n.key == key {
			return nil, true
		}
		return n, false
	}
	if !strings.HasPrefix(key[depth:], n.prefix) {
		return n, false
	}
	depth += len(n.prefix)
	if depth == len(key) {
		if n.end == nil {
			return n, false
		}
		n.end = nil
		return t.tidy(n), true
	}
	b := key[depth]
	child := n.find(b)
	if child == nil {
		return n, false
	}
	child, found := t.delete(child, key, depth+1)
	if !found {
		return n, false
	}
	if child != nil {
		n.set(b, child)
		return n, true
	}
	n.remove(b)
	return t.tidy(n), true
}

// tidy puts right a node that has lost a child or its own key: a node left with
// nothing but its own key becomes that key's leaf, a node with one way on and no
// key of its own is joined to the child, and a node with few children takes the
// next kind down.
func (t *Tree[V]) tidy(n *node[V]) *node[V] {
	switch {
	case n.count == 0:
		return n.end // nil if the node had nothing at all
	case n.count == 1 && n.end == nil:
		collapses.Inc()
		b, child := n.only()
		if child.kind != leafKind {
			child.prefix = n.prefix + oneByte(b) + child.prefix
		}
		return child
	case n.kind > kind4 && n.count <= shrinkAt[n.kind]:
		return n.resized(n.kind - 1)
	}
	return n
}

// Min returns the smallest key.
func (t *Tree[V]) Min() (string, V, bool) { return t.edge(false) }

// Max returns the largest key.
func (t *Tree[V]) Max() (string, V, bool) { return t.edge(true) }

func (t *Tree[V]) edge(last bool) (string, V, bool) {
	n := t.root
	for n != nil && n.kind != leafKind {
		var next *node[V]
		if last {
			n.each(func(_ byte, c *node[V]) bool { next = c; return true })
			if next == nil {
				next = n.end
			}
		} else {
			if next = n.end; next == nil {
				n.each(func(_ byte, c *node[V]) bool { next = c; return false })
			}
		}
		n = next
	}
	if n == nil {
		var zero V
		return "", zero, false
	}
	return n.key, n.value, true
}

// Scan calls visit for each key from from up to, not including, to, in order,
// until visit returns false. A to of "" means no end. visit must not change the
// tree.
func (t *Tree[V]) Scan(from, to string, visit func(key string, value V) bool) {
	if t.root != nil {
		scan(t.root, nil, from, to, visit)
	}
}

// Prefix calls visit for each key that starts with prefix, in order, until visit
// returns false. Only the part of the tree that has the prefix is visited.
func (t *Tree[V]) Prefix(prefix string, visit func(key string, value V) bool) {
	t.Scan(prefix, prefixEnd(prefix), visit)
}

// prefixEnd returns the smallest string greater than every string that starts
// with prefix, or "" if there is none.
func prefixEnd(prefix string) string {
	for i := len(prefix) - 1; i >= 0; i-- {
		if prefix[i] != 0xff {
			return prefix[:i] + oneByte(prefix[i]+1)
		}
	}
	return ""
}

// scan visits what is below n, whose parent's path, including the byte that
// led to n, is path. It reports whether to go on.
func scan[V any](n *node[V], path []byte, from, to string, visit func(string, V) bool) bool {
	if n.kind == leafKind {
		if n.key < from {
			return true
		}
		if to != "" && n.key >= to {
			return false
		}
		return visit(n.key, n.value)
	}
	path = append(path, n.prefix...)
	// Every key below n starts with path. If all of them are too small, or
	// too big, there is nothing to see: skip them, or stop, since what comes
	// later in the order is bigger still.
	if p := string(path); p < from && !strings.HasPrefix(from, p) {
		return true
	} else if to != "" && p >= to {
		return false
	}
	if n.end != nil && !scan(n.end, path, from, to, visit) {
		return false
	}
	return n.each(func(b byte, c *node[V]) bool {
		return scan(c, append(path, b), from, to, visit)
	})
}

func commonPrefix(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// oneByte is a string of the single byte b. string(b) would be the UTF-8 for
// the rune with that number.
func oneByte(b byte) string { return string([]byte{b}) }
