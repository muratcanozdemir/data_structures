package art

import (
	"fmt"
	"slices"
)

// Stats describes the shape of a tree.
type Stats struct {
	Keys   int
	Inner  [4]int // inner nodes by size: 4, 16, 48 and 256 children
	Levels int    // inner nodes on the longest path to a key
	Mean   float64
	// Bytes is what the nodes would take in the paper's layout: a header of 16
	// bytes, the bytes of the path, and the tables and 8-byte pointers of each
	// kind, with a leaf's key and an 8-byte value. It is not what Go's slices
	// and pointers take, which depends on the version.
	Bytes int
}

var tableBytes = [4]int{4 + 4*8, 16 + 16*8, 256 + 48*8, 256 * 8}

// Stats walks the tree.
func (t *Tree[V]) Stats() Stats {
	var s Stats
	var depths int
	var walk func(n *node[V], depth int)
	walk = func(n *node[V], depth int) {
		if n == nil {
			return
		}
		if n.kind == leafKind {
			s.Keys++
			depths += depth
			s.Levels = max(s.Levels, depth)
			s.Bytes += 8 + len(n.key)
			return
		}
		s.Inner[n.kind-kind4]++
		s.Bytes += 16 + len(n.prefix) + tableBytes[n.kind-kind4]
		walk(n.end, depth+1)
		n.each(func(_ byte, c *node[V]) bool { walk(c, depth+1); return true })
	}
	walk(t.root, 0)
	if s.Keys > 0 {
		s.Mean = float64(depths) / float64(s.Keys)
	}
	return s
}

// check verifies the shape of the tree and returns the first fault: every
// node holds the kind its count calls for, tables agree with counts and are in
// order, no node has a way on that a path could have swallowed, and a key is
// where its bytes lead.
func (t *Tree[V]) check() error {
	keys := 0
	var walk func(n *node[V], path string) error
	walk = func(n *node[V], path string) error {
		if n.kind == leafKind {
			keys++
			if len(n.key) < len(path) || n.key[:len(path)] != path {
				return fmt.Errorf("leaf %q is under %q", n.key, path)
			}
			return nil
		}
		path += n.prefix
		count, last := 0, -1
		var fault error
		if n.end != nil {
			if n.end.kind != leafKind || n.end.key != path {
				return fmt.Errorf("node %q holds the end %q", path, n.end.key)
			}
			keys++
		}
		n.each(func(b byte, c *node[V]) bool {
			if int(b) <= last {
				fault = fmt.Errorf("node %q: bytes out of order at %d", path, b)
			}
			last = int(b)
			count++
			if fault == nil {
				fault = walk(c, path+oneByte(b))
			}
			return fault == nil
		})
		if fault != nil {
			return fault
		}
		if count != n.count {
			return fmt.Errorf("node %q counts %d children and has %d", path, n.count, count)
		}
		if n.kind == kind4 || n.kind == kind16 {
			if len(n.keys) != count || len(n.kids) != count || !slices.IsSorted(n.keys) {
				return fmt.Errorf("node %q: table of %d bytes and %d children for %d", path, len(n.keys), len(n.kids), count)
			}
		}
		if count > capacity[n.kind] || n.kind > kind4 && count <= shrinkAt[n.kind] {
			return fmt.Errorf("node %q has %d children and is of kind %d", path, count, n.kind)
		}
		if count == 0 || count == 1 && n.end == nil {
			return fmt.Errorf("node %q has %d children and no reason to exist", path, count)
		}
		return nil
	}
	if t.root != nil {
		if err := walk(t.root, ""); err != nil {
			return err
		}
	}
	if keys != t.size {
		return fmt.Errorf("%d keys found, size says %d", keys, t.size)
	}
	return nil
}
