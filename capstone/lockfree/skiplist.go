package lockfree

import (
	"iter"
	"math/rand/v2"
	"sync/atomic"
)

const maxLevel = 20

// link is what a node's next pointer holds: the following node, and whether this
// node is being deleted. A link is never changed, only replaced, so that a
// compare-and-swap on the pointer to it checks both facts at once.
type link[V any] struct {
	to   *skipNode[V]
	dead bool
}

type skipNode[V any] struct {
	key   string
	value V
	next  []atomic.Pointer[link[V]] // one per level
}

// SkipList is a sorted map from strings to V that any number of goroutines may
// use at once, after Fraser and after Herlihy and Shavit. Insert and Delete
// never block; Get never waits or retries. Go's collector frees the nodes, so
// there are no hazard pointers here, and a node cannot be reused while a
// goroutine holds it. It must not be copied.
type SkipList[V any] struct {
	head skipNode[V]
	size atomic.Int64
}

// NewSkipList returns an empty list.
func NewSkipList[V any]() *SkipList[V] {
	l := &SkipList[V]{}
	l.head.next = make([]atomic.Pointer[link[V]], maxLevel)
	for i := range l.head.next {
		l.head.next[i].Store(&link[V]{})
	}
	return l
}

// Len returns the number of keys.
func (l *SkipList[V]) Len() int { return int(l.size.Load()) }

func randomLevel() int {
	level := 1
	for level < maxLevel && rand.Uint32()&1 == 0 {
		level++
	}
	return level
}

// ANCHOR: find
// find fills preds and succs with the nodes on either side of key at each
// level, and removes on the way every node it sees that is being deleted. It
// reports whether key is in the list.
func (l *SkipList[V]) find(key string, preds, succs *[maxLevel]*skipNode[V]) bool {
retry:
	pred := &l.head
	for level := maxLevel - 1; level >= 0; level-- {
		curr := pred.next[level].Load().to
		for curr != nil {
			cl := curr.next[level].Load()
			for cl.dead {
				old := pred.next[level].Load()
				if old.to != curr || old.dead {
					goto retry // pred changed or is itself being deleted
				}
				if !pred.next[level].CompareAndSwap(old, &link[V]{to: cl.to}) {
					goto retry
				}
				curr = cl.to
				if curr == nil {
					break
				}
				cl = curr.next[level].Load()
			}
			if curr == nil {
				break
			}
			if curr.key >= key {
				break
			}
			pred, curr = curr, cl.to
		}
		preds[level], succs[level] = pred, curr
	}
	return succs[0] != nil && succs[0].key == key
}

// ANCHOR_END: find

// Get returns the value of key. It changes nothing and never retries: it passes
// over nodes that are being deleted instead of removing them.
func (l *SkipList[V]) Get(key string) (v V, ok bool) {
	pred := &l.head
	var curr *skipNode[V]
	for level := maxLevel - 1; level >= 0; level-- {
		curr = pred.next[level].Load().to
		for curr != nil {
			cl := curr.next[level].Load()
			for cl.dead {
				curr = cl.to
				if curr == nil {
					break
				}
				cl = curr.next[level].Load()
			}
			if curr == nil || curr.key >= key {
				break
			}
			pred, curr = curr, cl.to
		}
	}
	if curr != nil && curr.key == key {
		return curr.value, true
	}
	return v, false
}

// ANCHOR: insert
// Insert adds key, and reports false, changing nothing, if it is there. The
// node is in the list from the moment the swap at level 0 succeeds; the higher
// levels only make it faster to find.
func (l *SkipList[V]) Insert(key string, value V) bool {
	top := randomLevel()
	n := &skipNode[V]{key: key, value: value, next: make([]atomic.Pointer[link[V]], top)}
	var preds, succs [maxLevel]*skipNode[V]
	for {
		if l.find(key, &preds, &succs) {
			return false
		}
		for i := range top {
			n.next[i].Store(&link[V]{to: succs[i]})
		}
		old := preds[0].next[0].Load()
		if old.to == succs[0] && !old.dead && preds[0].next[0].CompareAndSwap(old, &link[V]{to: n}) {
			break
		}
	}
	l.size.Add(1)
	for i := 1; i < top; i++ {
		for {
			cur := n.next[i].Load()
			if cur.dead {
				return true // a Delete got here first: do not link a dying node
			}
			if cur.to != succs[i] {
				if !n.next[i].CompareAndSwap(cur, &link[V]{to: succs[i]}) {
					continue
				}
			}
			old := preds[i].next[i].Load()
			if old.to == succs[i] && !old.dead && preds[i].next[i].CompareAndSwap(old, &link[V]{to: n}) {
				break
			}
			l.find(key, &preds, &succs)
			if succs[0] != n {
				return true // n was deleted meanwhile
			}
		}
	}
	return true
}

// ANCHOR_END: insert

// ANCHOR: delete
// Delete removes key, and reports false if it was not there. The goroutine that
// marks level 0 is the one that deleted the key; the others that tried report
// false.
func (l *SkipList[V]) Delete(key string) bool {
	var preds, succs [maxLevel]*skipNode[V]
	if !l.find(key, &preds, &succs) {
		return false
	}
	n := succs[0]
	for i := len(n.next) - 1; i >= 1; i-- {
		for {
			cl := n.next[i].Load()
			if cl.dead || n.next[i].CompareAndSwap(cl, &link[V]{to: cl.to, dead: true}) {
				break
			}
		}
	}
	for {
		cl := n.next[0].Load()
		if cl.dead {
			return false
		}
		if n.next[0].CompareAndSwap(cl, &link[V]{to: cl.to, dead: true}) {
			l.size.Add(-1)
			l.find(key, &preds, &succs) // unlink it at every level
			return true
		}
	}
}

// ANCHOR_END: delete

// All yields the keys in order. It is not a snapshot: a key inserted or deleted
// during the walk may or may not appear, but a key present throughout does.
func (l *SkipList[V]) All() iter.Seq2[string, V] {
	return func(yield func(string, V) bool) {
		for curr := l.head.next[0].Load().to; curr != nil; {
			cl := curr.next[0].Load()
			if !cl.dead && !yield(curr.key, curr.value) {
				return
			}
			curr = cl.to
		}
	}
}
