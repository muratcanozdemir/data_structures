package persist

import "slices"

import "iter"

// Seq is a persistent sequence: a 2-3 finger tree (Hinze and Paterson, 2006)
// whose nodes know how many elements lie below them. Pushing and popping at
// either end, and looking at either end, take constant time in the amortised
// sense; indexing, splitting, and joining two sequences take time in the
// logarithm of their lengths. The zero value is the empty sequence.
//
// A tree is a spine of levels. Each level has a digit of one to four items at
// each end, and the level below holds, in the middle, nodes of two or three
// items of this level. So that the items of level 0 are the elements, the items
// of level 1 are nodes of two or three elements, and so on: the elements are
// near the ends, where they are reached, and the bulk is in the middle, deep.
type Seq[T any] struct{ root *tree }

// tree is empty when nil, a single item when pre is nil, and else deep.
type tree struct {
	size     int // elements below
	one      any
	pre, suf []any
	mid      *tree
}

// node holds two or three items, one level down. An element is never a *node,
// since the type is not exported, so an item is told from a node by its type.
type node struct {
	size  int
	items []any
}

func sizeOf(x any) int {
	if n, ok := x.(*node); ok {
		return n.size
	}
	return 1
}

func sizeAll(xs []any) (n int) {
	for _, x := range xs {
		n += sizeOf(x)
	}
	return
}

func (t *tree) len() int {
	if t == nil {
		return 0
	}
	return t.size
}

func mkNode(items ...any) *node {
	allocs.Inc("seq")
	return &node{size: sizeAll(items), items: items}
}

func single(x any) *tree {
	allocs.Inc("seq")
	return &tree{size: sizeOf(x), one: x}
}

func deep(pre []any, mid *tree, suf []any) *tree {
	allocs.Inc("seq")
	return &tree{size: sizeAll(pre) + mid.len() + sizeAll(suf), pre: pre, mid: mid, suf: suf}
}

// fromDigit makes a tree of up to four items.
func fromDigit(d []any) *tree {
	switch len(d) {
	case 0:
		return nil
	case 1:
		return single(d[0])
	case 2:
		return deep(d[:1:1], nil, d[1:])
	case 3:
		return deep(d[:2:2], nil, d[2:])
	}
	return deep(d[:2:2], nil, d[2:])
}

func prepend(x any, d []any) []any {
	return append([]any{x}, d...)
}

func appendTo(d []any, x any) []any {
	c := make([]any, len(d)+1)
	copy(c, d)
	c[len(d)] = x
	return c
}

func pushFront(t *tree, x any) *tree {
	switch {
	case t == nil:
		return single(x)
	case t.pre == nil:
		return deep([]any{x}, nil, []any{t.one})
	case len(t.pre) == 4:
		return deep([]any{x, t.pre[0]}, pushFront(t.mid, mkNode(t.pre[1], t.pre[2], t.pre[3])), t.suf)
	}
	return deep(prepend(x, t.pre), t.mid, t.suf)
}

func pushBack(t *tree, x any) *tree {
	switch {
	case t == nil:
		return single(x)
	case t.pre == nil:
		return deep([]any{t.one}, nil, []any{x})
	case len(t.suf) == 4:
		return deep(t.pre, pushBack(t.mid, mkNode(t.suf[0], t.suf[1], t.suf[2])), []any{t.suf[3], x})
	}
	return deep(t.pre, t.mid, appendTo(t.suf, x))
}

// popFront takes the first item off a tree that is not empty.
func popFront(t *tree) (x any, rest *tree) {
	if t.pre == nil {
		return t.one, nil
	}
	return t.pre[0], deepL(t.pre[1:], t.mid, t.suf)
}

func popBack(t *tree) (x any, rest *tree) {
	if t.pre == nil {
		return t.one, nil
	}
	return t.suf[len(t.suf)-1], deepR(t.pre, t.mid, t.suf[:len(t.suf)-1])
}

// deepL makes a deep tree whose front digit may be empty, and takes the
// missing items from the middle.
func deepL(pre []any, mid *tree, suf []any) *tree {
	switch {
	case len(pre) > 0:
		return deep(pre, mid, suf)
	case mid == nil:
		return fromDigit(suf)
	}
	n, rest := popFront(mid)
	return deep(n.(*node).items, rest, suf)
}

func deepR(pre []any, mid *tree, suf []any) *tree {
	switch {
	case len(suf) > 0:
		return deep(pre, mid, suf)
	case mid == nil:
		return fromDigit(pre)
	}
	n, rest := popBack(mid)
	return deep(pre, rest, n.(*node).items)
}

// PushFront returns the sequence with x before the others.
func (s Seq[T]) PushFront(x T) Seq[T] { return Seq[T]{pushFront(s.root, x)} }

// PushBack returns the sequence with x after the others.
func (s Seq[T]) PushBack(x T) Seq[T] { return Seq[T]{pushBack(s.root, x)} }

// Len is the number of elements.
func (s Seq[T]) Len() int { return s.root.len() }

// Front is the first element.
func (s Seq[T]) Front() (T, bool) {
	t := s.root
	var zero T
	switch {
	case t == nil:
		return zero, false
	case t.pre == nil:
		return elem[T](t.one), true
	}
	return elem[T](t.pre[0]), true
}

// Back is the last element.
func (s Seq[T]) Back() (T, bool) {
	t := s.root
	var zero T
	switch {
	case t == nil:
		return zero, false
	case t.pre == nil:
		return elem[T](t.one), true
	}
	return elem[T](t.suf[len(t.suf)-1]), true
}

// PopFront returns the sequence without its first element.
func (s Seq[T]) PopFront() Seq[T] {
	if s.root == nil {
		return s
	}
	_, rest := popFront(s.root)
	return Seq[T]{rest}
}

// PopBack returns the sequence without its last element.
func (s Seq[T]) PopBack() Seq[T] {
	if s.root == nil {
		return s
	}
	_, rest := popBack(s.root)
	return Seq[T]{rest}
}

// pick finds the item of a digit that holds position i, and i within it.
func pick(d []any, i int) (any, int) {
	for _, x := range d {
		if sz := sizeOf(x); i < sz {
			return x, i
		} else {
			i -= sz
		}
	}
	panic("persist: position past the end of a digit")
}

// drill goes down through nodes to the element at position i.
func drill(x any, i int) any {
	for {
		n, ok := x.(*node)
		if !ok {
			return x
		}
		x, i = pick(n.items, i)
	}
}

// At is the element at position i.
func (s Seq[T]) At(i int) (T, bool) {
	var zero T
	if i < 0 || i >= s.Len() {
		return zero, false
	}
	t := s.root
	for {
		if t.pre == nil {
			return elem[T](drill(t.one, i)), true
		}
		if sp := sizeAll(t.pre); i < sp {
			x, j := pick(t.pre, i)
			return elem[T](drill(x, j)), true
		} else {
			i -= sp
		}
		if i < t.mid.len() {
			t = t.mid
			continue
		}
		i -= t.mid.len()
		x, j := pick(t.suf, i)
		return elem[T](drill(x, j)), true
	}
}

// splitDigit cuts a digit at the item that holds position i.
func splitDigit(d []any, i int) (before []any, x any, after []any, within int) {
	for k, y := range d {
		if sz := sizeOf(y); i < sz {
			return d[:k:k], y, d[k+1:], i
		} else {
			i -= sz
		}
	}
	panic("persist: position past the end of a digit")
}

// split cuts a tree that is not empty at the item that holds position i: the
// items before it, it, and the items after it.
func split(t *tree, i int) (l *tree, x any, r *tree, within int) {
	if t.pre == nil {
		return nil, t.one, nil, i
	}
	if sp := sizeAll(t.pre); i < sp {
		before, x, after, w := splitDigit(t.pre, i)
		return fromDigit(before), x, deepL(after, t.mid, t.suf), w
	} else {
		i -= sp
	}
	if i < t.mid.len() {
		ml, nd, mr, w := split(t.mid, i)
		before, x, after, w := splitDigit(nd.(*node).items, w)
		return deepR(t.pre, ml, before), x, deepL(after, mr, t.suf), w
	}
	i -= t.mid.len()
	before, x, after, w := splitDigit(t.suf, i)
	return deepR(t.pre, t.mid, before), x, fromDigit(after), w
}

// elem turns an item back into an element. A nil interface is stored as nil,
// and comes back as the zero value of an interface type.
func elem[T any](x any) T {
	v, _ := x.(T)
	return v
}

// Split cuts the sequence in two: the first i elements, and the rest.
func (s Seq[T]) Split(i int) (Seq[T], Seq[T]) {
	switch {
	case i <= 0:
		return Seq[T]{}, s
	case i >= s.Len():
		return s, Seq[T]{}
	}
	l, x, r, _ := split(s.root, i)
	return Seq[T]{l}, Seq[T]{pushFront(r, x)}
}

// Concat joins two sequences.
func (s Seq[T]) Concat(o Seq[T]) Seq[T] { return Seq[T]{app3(s.root, nil, o.root)} }

// app3 joins two trees with some items between them, which are one level
// above the trees' own: they are the nodes that were made of the digits that
// met in the middle.
func app3(a *tree, between []any, b *tree) *tree {
	switch {
	case a == nil:
		for _, x := range slices.Backward(between) {
			b = pushFront(b, x)
		}
		return b
	case b == nil:
		for _, x := range between {
			a = pushBack(a, x)
		}
		return a
	case a.pre == nil:
		return pushFront(app3(nil, between, b), a.one)
	case b.pre == nil:
		return pushBack(app3(a, between, nil), b.one)
	}
	items := make([]any, 0, len(a.suf)+len(between)+len(b.pre))
	items = append(append(append(items, a.suf...), between...), b.pre...)
	return deep(a.pre, app3(a.mid, nodes(items), b.mid), b.suf)
}

// nodes groups two to twelve items into nodes of two or three.
func nodes(xs []any) []any {
	var out []any
	for len(xs) > 0 {
		switch len(xs) {
		case 2, 4:
			out = append(out, mkNode(xs[0], xs[1]))
			xs = xs[2:]
		default:
			out = append(out, mkNode(xs[0], xs[1], xs[2]))
			xs = xs[3:]
		}
	}
	return out
}

// Set returns the sequence with the element at i replaced. An i that is out of
// range gives the sequence back.
func (s Seq[T]) Set(i int, v T) Seq[T] {
	if i < 0 || i >= s.Len() {
		return s
	}
	l, _, r, _ := split(s.root, i)
	return Seq[T]{app3(pushBack(l, v), nil, r)}
}

// Insert returns the sequence with v put before the element at i; at Len it
// is put last.
func (s Seq[T]) Insert(i int, v T) Seq[T] {
	l, r := s.Split(i)
	return Seq[T]{app3(pushBack(l.root, v), nil, r.root)}
}

// Delete returns the sequence without the element at i.
func (s Seq[T]) Delete(i int) Seq[T] {
	if i < 0 || i >= s.Len() {
		return s
	}
	l, _, r, _ := split(s.root, i)
	return Seq[T]{app3(l, nil, r)}
}

// Range calls f on the elements in order until f says false.
func (s Seq[T]) Range(f func(T) bool) { s.root.each(func(x any) bool { return f(elem[T](x)) }) }

// All is Range as an iterator.
func (s Seq[T]) All() iter.Seq[T] { return func(yield func(T) bool) { s.Range(yield) } }

func eachItem(x any, f func(any) bool) bool {
	if n, ok := x.(*node); ok {
		for _, y := range n.items {
			if !eachItem(y, f) {
				return false
			}
		}
		return true
	}
	return f(x)
}

func (t *tree) each(f func(any) bool) bool {
	if t == nil {
		return true
	}
	if t.pre == nil {
		return eachItem(t.one, f)
	}
	for _, x := range t.pre {
		if !eachItem(x, f) {
			return false
		}
	}
	if !t.mid.each(f) {
		return false
	}
	for _, x := range t.suf {
		if !eachItem(x, f) {
			return false
		}
	}
	return true
}

// Slice is the elements in order.
func (s Seq[T]) Slice() []T {
	out := make([]T, 0, s.Len())
	s.Range(func(x T) bool { out = append(out, x); return true })
	return out
}

// SeqOf makes a sequence of the elements.
func SeqOf[T any](xs ...T) Seq[T] {
	var t *tree
	for _, x := range xs {
		t = pushBack(t, x)
	}
	return Seq[T]{t}
}

// SeqStats describes the shape of a sequence.
type SeqStats struct {
	Len    int
	Levels int // levels of the spine
	Nodes  int // trees and nodes
	Items  int // items in digits, which is where the elements are reached
}

// Stats walks the sequence.
func (s Seq[T]) Stats() SeqStats {
	st := SeqStats{Len: s.Len()}
	var walkNode func(x any)
	walkNode = func(x any) {
		if n, ok := x.(*node); ok {
			st.Nodes++
			for _, y := range n.items {
				walkNode(y)
			}
		}
	}
	for t := s.root; t != nil; t = t.mid {
		st.Levels++
		st.Nodes++
		if t.pre == nil {
			st.Items++
			walkNode(t.one)
			break
		}
		st.Items += len(t.pre) + len(t.suf)
		for _, x := range t.pre {
			walkNode(x)
		}
		for _, x := range t.suf {
			walkNode(x)
		}
	}
	return st
}

// Shared says how many of the trees and nodes of s are the very ones of o.
func (s Seq[T]) Shared(o Seq[T]) (shared, total int) {
	seen := map[any]bool{}
	var mark func(x any)
	mark = func(x any) {
		if n, ok := x.(*node); ok {
			seen[n] = true
			for _, y := range n.items {
				mark(y)
			}
		}
	}
	for t := o.root; t != nil; t = t.mid {
		seen[t] = true
		mark(t.one)
		for _, x := range t.pre {
			mark(x)
		}
		for _, x := range t.suf {
			mark(x)
		}
	}
	var count func(x any)
	count = func(x any) {
		if n, ok := x.(*node); ok {
			total++
			if seen[n] {
				shared++
			}
			for _, y := range n.items {
				count(y)
			}
		}
	}
	for t := s.root; t != nil; t = t.mid {
		total++
		if seen[t] {
			shared++
		}
		count(t.one)
		for _, x := range t.pre {
			count(x)
		}
		for _, x := range t.suf {
			count(x)
		}
	}
	return
}
