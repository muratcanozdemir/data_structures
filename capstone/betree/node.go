package betree

import (
	"bytes"
	"cmp"
	"errors"
	"slices"
	"sort"
)

// A message is a change on its way down to the leaf that holds its key. Seq
// orders the messages for one key: a larger one is newer.
type message struct {
	Key   string
	Seq   uint64
	Kind  kind
	Value []byte // what a put stores, or what an upsert is given
}

type kind uint8

const (
	put kind = iota
	del
	upsert
)

func compare(a, b message) int {
	return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Seq, b.Seq))
}

// A ref is a way to a child: where it is in the file, or the child itself if it
// has been changed since and not yet written.
type ref struct {
	at span
	n  *node
}

// A node is a leaf if it has no children. A leaf holds keys and values. An
// internal node holds pivots, children and a buffer: child i is for the keys
// from pivots[i-1] up to pivots[i], and the buffer holds the messages for all
// of them that have not yet moved down, sorted by key and then by age.
type node struct {
	keys   []string
	values [][]byte
	pivots []string
	kids   []ref
	buffer []message
	dirty  bool // changed since it was written, so owned by one parent and free to change
}

func (n *node) clone() *node {
	return &node{slices.Clone(n.keys), slices.Clone(n.values), slices.Clone(n.pivots),
		slices.Clone(n.kids), slices.Clone(n.buffer), false}
}

// route is the child that holds key.
func (n *node) route(key string) int {
	return sort.Search(len(n.pivots), func(i int) bool { return key < n.pivots[i] })
}

// run is the part of the buffer for key, as the bounds of a slice.
func (n *node) run(key string) (from, to int) {
	from = sort.Search(len(n.buffer), func(i int) bool { return n.buffer[i].Key >= key })
	to = from
	for to < len(n.buffer) && n.buffer[to].Key == key {
		to++
	}
	return from, to
}

// before is the first message of the buffer for a key of at least key.
func (n *node) before(key string) int {
	return sort.Search(len(n.buffer), func(i int) bool { return n.buffer[i].Key >= key })
}

var errNoMerge = errors.New("betree: an upsert needs Options.Merge")

// resolve applies messages, oldest first, to a value that may not exist.
func (t *Tree) resolve(value []byte, exists bool, msgs []message) ([]byte, bool, error) {
	for _, m := range msgs {
		switch m.Kind {
		case put:
			value, exists = m.Value, true
		case del:
			value, exists = nil, false
		case upsert:
			if t.merge == nil {
				return nil, false, errNoMerge
			}
			value, exists = t.merge(value, exists, m.Value), true
		}
	}
	return value, exists, nil
}

// A sibling is a node that a split of its neighbour made, with the first key
// that belongs to it.
type sibling struct {
	pivot string
	n     *node
}

// split says how to cut count things into pieces that each fit in max, and are
// well short of it, so that the pieces do not split again at once.
func split(count, max int) []int {
	target := max * 3 / 4
	if target < 2 {
		target = 2
	}
	parts := (count + target - 1) / target
	sizes := make([]int, parts)
	for i := range sizes {
		sizes[i] = count / parts
		if i < count%parts {
			sizes[i]++
		}
	}
	return sizes
}

// ANCHOR: add

// add puts messages, sorted by key and age, into n. A leaf applies them. An
// internal node keeps them in its buffer, and while the buffer is too full it
// empties the part of it for one child, the child that gets most, into that
// child. It returns the nodes that n had to split into, if it grew too big.
func (t *Tree) add(n *node, msgs []message) ([]sibling, error) {
	if len(n.kids) == 0 {
		return t.apply(n, msgs)
	}
	n.buffer = mergeSorted(n.buffer, msgs)
	for len(n.buffer) > t.bufferSize {
		i := n.heaviest()
		from, to := n.share(i)
		moving := slices.Clone(n.buffer[from:to])
		n.buffer = slices.Delete(n.buffer, from, to)
		child, err := t.edit(&n.kids[i])
		if err != nil {
			return nil, err
		}
		siblings, err := t.add(child, moving)
		if err != nil {
			return nil, err
		}
		flushes.Inc()
		for j, s := range siblings {
			n.kids = slices.Insert(n.kids, i+1+j, ref{n: s.n})
			n.pivots = slices.Insert(n.pivots, i+j, s.pivot)
		}
	}
	return t.splitInternal(n), nil
}

// ANCHOR_END: add

// heaviest is the child that the buffer holds most messages for.
func (n *node) heaviest() int {
	counts := make([]int, len(n.kids))
	for _, m := range n.buffer {
		counts[n.route(m.Key)]++
	}
	best := 0
	for i, c := range counts {
		if c > counts[best] {
			best = i
		}
	}
	return best
}

// share is the part of the buffer for child i.
func (n *node) share(i int) (from, to int) {
	from, to = 0, len(n.buffer)
	if i > 0 {
		from = n.before(n.pivots[i-1])
	}
	if i < len(n.pivots) {
		to = n.before(n.pivots[i])
	}
	return from, to
}

// mergeSorted merges two lists sorted by key and age.
func mergeSorted(a, b []message) []message {
	switch {
	case len(b) == 0:
		return a
	case len(a) == 0 || compare(a[len(a)-1], b[0]) < 0:
		return append(a, b...)
	}
	out := make([]message, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 {
		if compare(a[0], b[0]) < 0 {
			out, a = append(out, a[0]), a[1:]
		} else {
			out, b = append(out, b[0]), b[1:]
		}
	}
	return append(append(out, a...), b...)
}

// apply puts messages into a leaf, and splits the leaf if it grew too big.
func (t *Tree) apply(leaf *node, msgs []message) ([]sibling, error) {
	for _, m := range msgs {
		i, found := slices.BinarySearch(leaf.keys, m.Key)
		var old []byte
		if found {
			old = leaf.values[i]
		}
		value, exists, err := t.resolve(old, found, []message{m})
		if err != nil {
			return nil, err
		}
		switch {
		case exists && found:
			leaf.values[i] = value
		case exists:
			leaf.keys = slices.Insert(leaf.keys, i, m.Key)
			leaf.values = slices.Insert(leaf.values, i, value)
		case found:
			leaf.keys = slices.Delete(leaf.keys, i, i+1)
			leaf.values = slices.Delete(leaf.values, i, i+1)
		}
	}
	if len(leaf.keys) <= t.leafSize {
		return nil, nil
	}
	splits.Inc("leaf")
	keys, values := leaf.keys, leaf.values
	var siblings []sibling
	at := 0
	for j, size := range split(len(keys), t.leafSize) {
		piece := keys[at : at+size]
		if j == 0 {
			leaf.keys, leaf.values = slices.Clone(piece), slices.Clone(values[at:at+size])
		} else {
			siblings = append(siblings, sibling{piece[0], t.fresh(&node{keys: slices.Clone(piece), values: slices.Clone(values[at : at+size])})})
		}
		at += size
	}
	return siblings, nil
}

// splitInternal cuts an internal node with too many children into nodes that
// fit. The pivot between two pieces goes up to the parent, and the buffer is
// shared out by it.
func (t *Tree) splitInternal(n *node) []sibling {
	if len(n.kids) <= t.fanout {
		return nil
	}
	splits.Inc("internal")
	kids, pivots, buffer := n.kids, n.pivots, n.buffer
	var siblings []sibling
	at, from := 0, 0
	sizes := split(len(kids), t.fanout)
	for j, size := range sizes {
		last := j == len(sizes)-1
		to := len(buffer)
		var up string
		if !last {
			up = pivots[at+size-1]
			to = sort.Search(len(buffer), func(i int) bool { return buffer[i].Key >= up })
		}
		piece := &node{kids: slices.Clone(kids[at : at+size]), buffer: slices.Clone(buffer[from:to])}
		if last {
			piece.pivots = slices.Clone(pivots[at:])
		} else {
			piece.pivots = slices.Clone(pivots[at : at+size-1])
		}
		if j == 0 {
			n.kids, n.pivots, n.buffer = piece.kids, piece.pivots, piece.buffer
		} else {
			siblings = append(siblings, sibling{pivots[at-1], t.fresh(piece)})
		}
		at, from = at+size, to
	}
	return siblings
}

// fresh counts a node made now, which must be written at the next checkpoint.
func (t *Tree) fresh(n *node) *node {
	n.dirty = true
	t.changed++
	return n
}

// ANCHOR: lookup

// get finds the newest message for key on the way down. An upsert does not end
// the search, since it needs the value under it; a put or a delete does, and
// whatever is below is never read.
func (t *Tree) get(key string) ([]byte, bool, error) {
	var later []message // upserts met on the way, newest first
	n := t.root
	for depth := 0; len(n.kids) > 0; depth++ {
		if depth > maxDepth {
			return nil, false, corrupt("tree deeper than %d", maxDepth)
		}
		from, to := n.run(key)
		for j := to - 1; j >= from; j-- {
			m := n.buffer[j]
			if m.Kind != upsert {
				return t.finish(m.Value, m.Kind == put, later)
			}
			later = append(later, m)
		}
		var err error
		if n, err = t.load(&n.kids[n.route(key)]); err != nil {
			return nil, false, err
		}
	}
	i, found := slices.BinarySearch(n.keys, key)
	var value []byte
	if found {
		value = n.values[i]
	}
	return t.finish(value, found, later)
}

// ANCHOR_END: lookup

func (t *Tree) finish(value []byte, exists bool, newestFirst []message) ([]byte, bool, error) {
	slices.Reverse(newestFirst)
	value, exists, err := t.resolve(value, exists, newestFirst)
	return bytes.Clone(value), exists, err
}

// ANCHOR: scan

// scan calls emit for the keys of n from from up to, not including, to (or
// without end if end is set), in order, until emit says to stop. A node's
// buffer holds changes newer than everything below it, so each child's keys
// pass through the part of the buffer for its range on the way up, which
// changes them, removes them or adds keys that the child lacks.
func (t *Tree) scan(n *node, depth int, from, to string, end bool, emit func(string, []byte) bool) (bool, error) {
	if depth > maxDepth {
		return false, corrupt("tree deeper than %d", maxDepth)
	}
	if !end && from >= to {
		return true, nil
	}
	if len(n.kids) == 0 {
		for i := sort.SearchStrings(n.keys, from); i < len(n.keys); i++ {
			if !end && n.keys[i] >= to {
				break
			}
			if !emit(n.keys[i], n.values[i]) {
				return false, nil
			}
		}
		return true, nil
	}
	for i := n.route(from); i < len(n.kids); i++ {
		if !end && i > 0 && n.pivots[i-1] >= to {
			break
		}
		a, b, bEnd := from, to, end
		if i > 0 && n.pivots[i-1] > a {
			a = n.pivots[i-1]
		}
		if i < len(n.pivots) && (end || n.pivots[i] < to) {
			b, bEnd = n.pivots[i], false
		}
		pending := n.buffer[n.before(a):]
		if !bEnd {
			pending = n.buffer[n.before(a):n.before(b)]
		}
		var failed error
		// takeUntil resolves the keys of pending before key, which the child
		// does not hold (or, with key empty and last, all that remain).
		takeUntil := func(key string, last bool) bool {
			for len(pending) > 0 && (last || pending[0].Key < key) {
				size := 1
				for size < len(pending) && pending[size].Key == pending[0].Key {
					size++
				}
				value, exists, err := t.resolve(nil, false, pending[:size])
				if err != nil {
					failed = err
					return false
				}
				k := pending[0].Key
				pending = pending[size:]
				if exists && !emit(k, value) {
					return false
				}
			}
			return true
		}
		viaBuffer := func(key string, value []byte) bool {
			if !takeUntil(key, false) {
				return false
			}
			if len(pending) > 0 && pending[0].Key == key {
				size := 1
				for size < len(pending) && pending[size].Key == key {
					size++
				}
				v, exists, err := t.resolve(value, true, pending[:size])
				pending = pending[size:]
				if err != nil {
					failed = err
					return false
				}
				return !exists || emit(key, v)
			}
			return emit(key, value)
		}
		child, err := t.load(&n.kids[i])
		if err != nil {
			return false, err
		}
		more, err := t.scan(child, depth+1, a, b, bEnd, viaBuffer)
		switch {
		case failed != nil:
			return false, failed
		case err != nil:
			return false, err
		case !more:
			return false, nil
		case !takeUntil("", true):
			return false, failed
		}
	}
	return true, nil
}

// ANCHOR_END: scan
