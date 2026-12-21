package kademlia

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"math/bits"
	"slices"
)

// ID names a node or a key.
type ID [20]byte

// Key is the identifier of a named value.
func Key(name string) ID {
	sum := sha256.Sum256([]byte(name))
	return ID(sum[:len(ID{})])
}

func (i ID) String() string { return hex.EncodeToString(i[:4]) }

// ANCHOR: distance

// closer reports whether a is closer to target than b is, where the distance
// between two identifiers is their exclusive or, read as a number.
func closer(target, a, b ID) bool {
	for i := range target {
		if x, y := a[i]^target[i], b[i]^target[i]; x != y {
			return x < y
		}
	}
	return false
}

// bucket is the position of the highest bit in which two identifiers differ:
// every identifier in bucket b of a node is between 2^b and 2^(b+1) from it.
// It is -1 for a node and itself.
func bucket(a, b ID) int {
	for i := range a {
		if x := a[i] ^ b[i]; x != 0 {
			return 8*(len(a)-i-1) + bits.Len8(x) - 1
		}
	}
	return -1
}

// ANCHOR_END: distance

const buckets = 8 * len(ID{})

func sortByDistance(target ID, ids []ID) {
	slices.SortFunc(ids, func(a, b ID) int {
		var x, y ID
		for i := range target {
			x[i], y[i] = a[i]^target[i], b[i]^target[i]
		}
		return bytes.Compare(x[:], y[:])
	})
}

// contact is another node, and how many requests to it have failed in a row.
type contact struct {
	id    ID
	fails int
}

// table is a node's routing table. In each bucket the contact heard from
// longest ago comes first.
type table struct {
	self    ID
	k       int
	buckets [buckets][]contact
	pinging [buckets]bool // the oldest is being asked whether it is still there
}

func (t *table) find(id ID) (b, at int) {
	b = bucket(t.self, id)
	if b < 0 {
		return b, -1
	}
	return b, slices.IndexFunc(t.buckets[b], func(c contact) bool { return c.id == id })
}

// ANCHOR: observe

// observe records that id has just been heard from. If it is new and its
// bucket is full, it returns the oldest contact there, which is to be asked
// whether it is still alive: an old contact that answers is kept in preference
// to a new one.
func (t *table) observe(id ID) (oldest ID, ping bool) {
	b, at := t.find(id)
	switch {
	case b < 0:
	case at >= 0:
		t.buckets[b] = append(slices.Delete(t.buckets[b], at, at+1), contact{id: id})
	case len(t.buckets[b]) < t.k:
		t.buckets[b] = append(t.buckets[b], contact{id: id})
	case !t.pinging[b]:
		t.pinging[b] = true
		return t.buckets[b][0].id, true
	}
	return ID{}, false
}

// replace ends the asking: if the oldest did not answer, the newcomer takes
// its place.
func (t *table) replace(oldest, newcomer ID, answered bool) {
	b := bucket(t.self, oldest)
	t.pinging[b] = false
	if answered {
		return // hearing its answer has already moved it to the end
	}
	t.remove(oldest)
	if len(t.buckets[b]) < t.k {
		t.observe(newcomer)
	}
}

// ANCHOR_END: observe

// failed counts a request that got no answer. One lost message does not mean a
// node is gone, so it takes several in a row.
func (t *table) failed(id ID) {
	if b, at := t.find(id); at >= 0 {
		if t.buckets[b][at].fails++; t.buckets[b][at].fails >= maxFails {
			t.remove(id)
		}
	}
}

const maxFails = 3

func (t *table) remove(id ID) {
	if b, at := t.find(id); at >= 0 {
		t.buckets[b] = slices.Delete(t.buckets[b], at, at+1)
		evicted.Inc()
	}
}

// ANCHOR: closest

// closest returns the n contacts nearest to target. The buckets are already
// nearly in that order. With the target in bucket b, those in b are nearer to
// it than any other; then come those in all the buckets below b; then bucket
// b+1, b+2 and so on. Only as many groups are sorted as are needed.
func (t *table) closest(target ID, n int) []ID {
	var all []ID
	take := func(from, to int) {
		start := len(all)
		for _, b := range t.buckets[from:to] {
			for _, c := range b {
				all = append(all, c.id)
			}
		}
		sortByDistance(target, all[start:])
	}
	b := bucket(t.self, target)
	if b >= 0 {
		take(b, b+1)
		if len(all) < n {
			take(0, b)
		}
	}
	for above := b + 1; above < buckets && len(all) < n; above++ {
		take(above, above+1)
	}
	return all[:min(n, len(all))]
}

// ANCHOR_END: closest
