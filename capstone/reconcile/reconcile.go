// Package reconcile finds what differs between two sets of (key, digest) pairs
// by range-based set reconciliation (Meyer, 2022). The sides compare a
// fingerprint of a range of keys. Where the fingerprints differ, one splits the
// range and they compare the parts, until a range is small enough to list.
//
// A fingerprint is the sum of the items' hashes, so it can be kept up to date in
// a tree and does not depend on the order of insertion. Such a sum is not safe
// against someone who chooses keys or values to make two sets collide.
package reconcile

import (
	"crypto/sha256"
	"encoding/binary"
	"math/bits"
	"math/rand/v2"
	"slices"
)

const (
	// fanOut is the number of parts a differing range is split into.
	fanOut = 16
	// listAt is the size up to which a range is listed instead of split.
	listAt = 16
)

// sum is a 256-bit number; adding and subtracting wrap around.
type sum [4]uint64

func (a sum) add(b sum) sum {
	var carry uint64
	for i := range a {
		a[i], carry = bits.Add64(a[i], b[i], carry)
	}
	return a
}

func (a sum) sub(b sum) sum {
	var borrow uint64
	for i := range a {
		a[i], borrow = bits.Sub64(a[i], b[i], borrow)
	}
	return a
}

func (a sum) bytes() []byte {
	out := make([]byte, 0, 32)
	for _, word := range a {
		out = binary.LittleEndian.AppendUint64(out, word)
	}
	return out
}

func hash(key string, digest []byte) sum {
	data := binary.AppendUvarint(nil, uint64(len(key)))
	full := sha256.Sum256(append(append(data, key...), digest...))
	var s sum
	for i := range s {
		s[i] = binary.LittleEndian.Uint64(full[8*i:])
	}
	return s
}

// node is a node of a treap ordered by key. count and total cover its subtree.
type node struct {
	key         string
	digest      []byte
	own, total  sum
	count       int
	priority    uint64
	left, right *node
}

func (n *node) size() (int, sum) {
	if n == nil {
		return 0, sum{}
	}
	return n.count, n.total
}

func (n *node) update() *node {
	leftCount, leftSum := n.left.size()
	rightCount, rightSum := n.right.size()
	n.count = 1 + leftCount + rightCount
	n.total = n.own.add(leftSum).add(rightSum)
	return n
}

func put(n *node, key string, digest []byte) *node {
	switch {
	case n == nil:
		n = &node{key: key, digest: digest, own: hash(key, digest), priority: rand.Uint64()}
	case key < n.key:
		n.left = put(n.left, key, digest)
		if n.left.priority > n.priority { // rotate right
			top := n.left
			n.left = top.right
			top.right = n.update() // only now that n has its new child
			n = top
		}
	case key > n.key:
		n.right = put(n.right, key, digest)
		if n.right.priority > n.priority { // rotate left
			top := n.right
			n.right = top.left
			top.left = n.update() // only now that n has its new child
			n = top
		}
	default:
		n.digest, n.own = digest, hash(key, digest)
	}
	return n.update()
}

// Set is the items of one replica, ordered by key. It is not safe for
// concurrent use. The zero value is empty.
type Set struct{ root *node }

// Put adds key, or changes its digest.
func (s *Set) Put(key string, digest []byte) {
	s.root = put(s.root, key, slices.Clone(digest))
}

// below returns the number of keys less than key, and the sum of their hashes.
func (s *Set) below(key string) (count int, total sum) {
	for n := s.root; n != nil; {
		if key <= n.key {
			n = n.left
			continue
		}
		leftCount, leftSum := n.left.size()
		count, total = count+leftCount+1, total.add(leftSum).add(n.own)
		n = n.right
	}
	return count, total
}

// at returns the i-th smallest key.
func (s *Set) at(i int) string {
	n := s.root
	for {
		left, _ := n.left.size()
		switch {
		case i < left:
			n = n.left
		case i > left:
			n, i = n.right, i-left-1
		default:
			return n.key
		}
	}
}

// span returns the positions of the range's first key and of the first key
// after it, and the sum of the hashes between.
func (s *Set) span(r Range) (first, end int, total sum) {
	first, before := s.below(r.Lo)
	end, upTo := s.root.size()
	if r.Hi != "" {
		end, upTo = s.below(r.Hi)
	}
	if end <= first { // empty, or Hi is below Lo
		return first, first, sum{}
	}
	return first, end, upTo.sub(before)
}

// walk visits the items of a range in order.
func walk(n *node, r Range, visit func(*node)) {
	if n == nil {
		return
	}
	above, below := n.key >= r.Lo, r.Hi == "" || n.key < r.Hi
	if above {
		walk(n.left, r, visit)
	}
	if above && below {
		visit(n)
	}
	if below {
		walk(n.right, r, visit)
	}
}

// Item is one key and the digest of its value.
type Item struct {
	Key    string
	Digest []byte
}

// Range says what the sender holds in [Lo, Hi); an empty Hi means no upper
// bound. It is either listed item by item or summed up by Count and Sum.
type Range struct {
	Lo, Hi string
	Listed bool
	Items  []Item
	Count  int
	Sum    []byte
}

func (s *Set) summary(r Range) Range {
	first, end, total := s.span(r)
	return Range{Lo: r.Lo, Hi: r.Hi, Count: end - first, Sum: total.bytes()}
}

func (s *Set) list(r Range) Range {
	out := Range{Lo: r.Lo, Hi: r.Hi, Listed: true}
	walk(s.root, r, func(n *node) { out.Items = append(out.Items, Item{n.key, n.digest}) })
	return out
}

// Start is the first message of a reconciliation: a summary of everything.
func (s *Set) Start() []Range {
	return []Range{s.summary(Range{})}
}

// Answer compares the other side's ranges with this set. reply is to be answered
// in turn, send names the keys whose values the other side needs, and want the
// keys whose values this side needs. The sides agree once all three are empty
// and the values have been exchanged.
func (s *Set) Answer(ranges []Range) (reply []Range, send, want []string) {
	for _, theirs := range ranges {
		if theirs.Listed {
			digests := map[string][]byte{}
			for _, item := range theirs.Items {
				digests[item.Key] = item.Digest
			}
			walk(s.root, theirs, func(n *node) {
				if digest, ok := digests[n.key]; !ok || !slices.Equal(digest, n.digest) {
					send = append(send, n.key)
				}
				delete(digests, n.key)
			})
			for _, item := range theirs.Items { // in their order, not the map's
				if _, ok := digests[item.Key]; ok {
					want = append(want, item.Key)
				}
			}
			continue
		}
		first, end, total := s.span(theirs)
		count := end - first
		switch {
		case count == theirs.Count && slices.Equal(total.bytes(), theirs.Sum):
		case theirs.Count == 0: // they have nothing here, so need everything
			walk(s.root, theirs, func(n *node) { send = append(send, n.key) })
		case count <= listAt:
			reply = append(reply, s.list(theirs))
		default:
			lo := theirs.Lo
			for part := 1; part <= fanOut; part++ {
				hi := theirs.Hi
				if part < fanOut {
					hi = s.at(first + part*count/fanOut)
				}
				reply = append(reply, s.summary(Range{Lo: lo, Hi: hi}))
				lo = hi
			}
		}
	}
	return reply, send, want
}
