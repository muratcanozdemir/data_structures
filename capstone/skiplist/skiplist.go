// Package skiplist is a sorted map with string keys.
package skiplist

import "math/rand/v2"

const maxLevel = 24

type node[V any] struct {
	key   string
	value V
	next  []*node[V]
}

// List is not safe for concurrent use.
type List[V any] struct {
	head node[V]
	size int
}

// New returns an empty list.
func New[V any]() *List[V] { return &List[V]{head: node[V]{next: make([]*node[V], maxLevel)}} }

// Len returns the number of keys.
func (l *List[V]) Len() int { return l.size }

// find returns the first node with a key >= key, filling before with the node
// preceding it on each level.
func (l *List[V]) find(key string, before []*node[V]) *node[V] {
	at := &l.head
	for level := maxLevel - 1; level >= 0; level-- {
		for at.next[level] != nil && at.next[level].key < key {
			at = at.next[level]
		}
		if before != nil {
			before[level] = at
		}
	}
	return at.next[0]
}

// Get returns the value stored under key.
func (l *List[V]) Get(key string) (value V, ok bool) {
	if n := l.find(key, nil); n != nil && n.key == key {
		return n.value, true
	}
	return value, false
}

// Set stores value under key.
func (l *List[V]) Set(key string, value V) {
	before := make([]*node[V], maxLevel)
	if n := l.find(key, before); n != nil && n.key == key {
		n.value = value
		return
	}
	level := 1
	for level < maxLevel && rand.IntN(2) == 0 {
		level++
	}
	n := &node[V]{key, value, make([]*node[V], level)}
	for i := range level {
		n.next[i], before[i].next[i] = before[i].next[i], n
	}
	l.size++
}

// Ascend calls visit for each key >= from, in order, until it returns false.
func (l *List[V]) Ascend(from string, visit func(key string, value V) bool) {
	for n := l.find(from, nil); n != nil && visit(n.key, n.value); n = n.next[0] {
	}
}
