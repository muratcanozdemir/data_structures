package kademlia

import "slices"

type state uint8

const (
	unasked state = iota
	asking
	answered
	silent
)

type candidate struct {
	id    ID
	state state
	depth int // how many answers it took to learn of it
}

// lookup finds the k nodes closest to a target, or a value stored under it.
type lookup struct {
	n        *node
	target   ID
	value    bool // stop at the first node that has the value
	list     []candidate
	inflight int
	over     bool
	result   Found
	done     func(Found)
}

// Found is what a lookup learned.
type Found struct {
	Closest []ID // the nearest nodes that answered, nearest first
	Value   []byte
	OK      bool // the value was found
	Hops    int  // the length of the longest chain of answers that led to a node asked
	Queries int  // requests sent
}

func (n *node) lookup(target ID, value bool, done func(Found)) {
	l := &lookup{n: n, target: target, value: value, done: done}
	// More contacts go on the list than the k that will be asked: if the
	// nearest have gone, the next ones are there to try.
	for _, id := range n.table.closest(target, 3*n.c.cfg.K) {
		l.add(id, 1)
	}
	l.step()
}

func (l *lookup) add(id ID, depth int) {
	if id == l.n.id {
		return
	}
	at, found := slices.BinarySearchFunc(l.list, id, func(c candidate, id ID) int {
		switch {
		case c.id == id:
			return 0
		case closer(l.target, c.id, id):
			return -1
		}
		return 1
	})
	if !found {
		l.list = slices.Insert(l.list, at, candidate{id: id, depth: depth})
	}
}

func (l *lookup) at(id ID) *candidate {
	return &l.list[slices.IndexFunc(l.list, func(c candidate) bool { return c.id == id })]
}

// ANCHOR: step

// step asks the nearest nodes not yet asked, at most alpha at a time, until
// the k nearest that are not silent have all answered.
func (l *lookup) step() {
	if l.over {
		return
	}
	waiting, live := false, 0
	for i := 0; i < len(l.list) && live < l.n.c.cfg.K; i++ {
		c := &l.list[i]
		switch c.state {
		case silent:
			continue
		case unasked:
			waiting = true
			if l.inflight < l.n.c.cfg.Alpha {
				l.ask(c)
			}
		case asking:
			waiting = true
		}
		live++
	}
	if !waiting {
		l.finish()
	}
}

// ANCHOR_END: step

func (l *lookup) ask(c *candidate) {
	c.state = asking
	l.inflight++
	l.result.Queries++
	l.result.Hops = max(l.result.Hops, c.depth)
	id, depth := c.id, c.depth
	req := request{kind: findNode, key: l.target}
	if l.value {
		req.kind = findValue
	}
	l.n.call(id, req, func(r response, ok bool) {
		l.inflight--
		if l.over {
			return
		}
		if !ok {
			l.at(id).state = silent
			l.step()
			return
		}
		l.at(id).state = answered
		if r.found {
			l.result.Value, l.result.OK = r.value, true
			l.cache(r)
			l.finish()
			return
		}
		for _, other := range r.contacts {
			l.add(other, depth+1)
		}
		l.step()
	})
}

// cache leaves a copy of a value with the nearest node that was asked for it
// and did not have it, so that a popular key does not send every reader to the
// same k nodes. The copy does not live long.
func (l *lookup) cache(r response) {
	for _, c := range l.list {
		if c.state == answered && c.id != r.from {
			expires := min(r.expires, l.n.c.now+l.n.c.cfg.Cache)
			l.n.call(c.id, request{kind: store, key: l.target, value: r.value, expires: expires, cached: true}, nil)
			return
		}
	}
}

func (l *lookup) finish() {
	l.over = true
	for _, c := range l.list {
		if c.state == answered && len(l.result.Closest) < l.n.c.cfg.K {
			l.result.Closest = append(l.result.Closest, c.id)
		}
	}
	l.done(l.result)
}
