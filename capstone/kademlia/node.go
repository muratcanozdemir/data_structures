package kademlia

import (
	"bytes"
	"maps"
	"slices"
)

type kind uint8

const (
	ping kind = iota + 1
	store
	findNode
	findValue
)

type request struct {
	kind    kind
	key     ID
	value   []byte
	expires int
	cached  bool
}

type response struct {
	from     ID
	contacts []ID
	value    []byte
	expires  int
	found    bool
}

type entry struct {
	value   []byte
	expires int
	heard   int  // when a STORE last brought it
	cached  bool // left by a reader: not passed on
}

type node struct {
	c         *Cluster
	id        ID
	up        bool
	table     table
	values    map[ID]entry
	published map[ID][]byte // what this node put, and keeps alive
	looked    [buckets]int  // when a lookup last went into each bucket
}

// observe updates the routing table with a node that has just been heard from.
func (n *node) observe(id ID) {
	if oldest, asking := n.table.observe(id); asking {
		n.call(oldest, request{kind: ping}, func(_ response, ok bool) {
			n.table.replace(oldest, id, ok)
		})
	}
}

// serve answers a request.
func (n *node) serve(from ID, req request) response {
	n.observe(from)
	r := response{from: n.id}
	switch req.kind {
	case store:
		n.keep(req)
	case findValue:
		if e, ok := n.values[req.key]; ok && e.expires > n.c.now {
			r.value, r.expires, r.found = bytes.Clone(e.value), e.expires, true
			return r
		}
		fallthrough
	case findNode:
		// One more than k, since the one asking is of no use to itself.
		near := n.table.closest(req.key, n.c.cfg.K+1)
		near = slices.DeleteFunc(near, func(id ID) bool { return id == from })
		r.contacts = near[:min(n.c.cfg.K, len(near))]
	}
	return r
}

func (n *node) keep(req request) {
	e, ok := n.values[req.key]
	// A reader's copy does not displace a real one.
	if ok && req.cached && !e.cached && e.expires > n.c.now {
		return
	}
	if ok && !req.cached {
		switch {
		case bytes.Equal(e.value, req.value): // the later of the two times
			req.expires = max(req.expires, e.expires)
		case !e.cached && e.expires > n.c.now && req.expires < e.expires:
			// An older value, passed on by a holder that the newer one did
			// not reach.
			return
		}
	}
	n.values[req.key] = entry{value: bytes.Clone(req.value), expires: req.expires, heard: n.c.now, cached: req.cached}
}

// spread stores a value on the k nodes closest to its key, of which this node
// may be one, and calls done with how many of them took it.
func (n *node) spread(req request, done func(int)) {
	lookups.Inc("store")
	n.lookup(req.key, false, func(f Found) {
		to := f.Closest
		own := len(to) < n.c.cfg.K || closer(req.key, n.id, to[len(to)-1])
		stored, left := 0, 0
		if own {
			n.keep(req)
			stored++
			to = to[:min(len(to), n.c.cfg.K-1)]
		}
		left = len(to)
		if left == 0 {
			done(stored)
			return
		}
		for _, id := range to {
			n.call(id, req, func(_ response, ok bool) {
				if ok {
					stored++
				}
				if left--; left == 0 {
					done(stored)
				}
			})
		}
	})
}

// ANCHOR: republish

// republish passes on what this node holds, so that a value moves to the nodes
// that are now closest to its key as others come and go. A value that another
// holder has just sent is left alone. It keeps its time of expiry: only the
// node that published it can give it a new one.
func (n *node) republish() {
	for _, key := range n.keys(n.values) {
		e := n.values[key]
		switch {
		case e.expires <= n.c.now:
			delete(n.values, key)
		case !e.cached && n.c.now-e.heard >= n.c.cfg.Republish:
			n.spread(request{kind: store, key: key, value: e.value, expires: e.expires}, func(int) {})
		}
	}
}

// renew gives the values this node published a new time of expiry.
func (n *node) renew() {
	for _, key := range slices.SortedFunc(maps.Keys(n.published), compare) {
		n.spread(request{kind: store, key: key, value: n.published[key], expires: n.c.now + n.c.cfg.Expire}, func(int) {})
	}
}

// ANCHOR_END: republish

func compare(a, b ID) int { return bytes.Compare(a[:], b[:]) }

// keys are the keys of what a node holds, in order, so that a run can be
// repeated.
func (n *node) keys(m map[ID]entry) []ID { return slices.SortedFunc(maps.Keys(m), compare) }

// refresh looks up a random identifier in each bucket that no lookup has gone
// into lately, from the nearest neighbour outwards. Buckets nearer than that
// are empty because no node is there.
func (n *node) refresh(since int) {
	near := n.table.closest(n.id, 1)
	if len(near) == 0 {
		return
	}
	for b := bucket(n.id, near[0]); b < buckets; b++ {
		if n.looked[b] > since {
			continue
		}
		n.looked[b] = n.c.now
		lookups.Inc("refresh")
		n.lookup(n.c.randomIn(n.id, b), false, func(Found) {})
	}
}
