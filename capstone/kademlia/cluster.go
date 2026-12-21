package kademlia

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"

	"github.com/muratcanozdemir/data_structures/capstone/heap"
)

// Config describes a network. Times are in steps of simulated time.
type Config struct {
	K         int     // copies of a value, and contacts in a bucket; 8 if zero
	Alpha     int     // requests a lookup has in the air; 3 if zero
	MaxDelay  int     // the longest a message takes; 10 if zero
	Loss      float64 // the chance that a message is lost
	Expire    int     // how long a value lasts without its publisher; 40000 if zero
	Republish int     // how often a holder passes a value on; Expire/20 if zero, never if negative
	Refresh   int     // how often a node refreshes idle buckets; Expire/4 if zero
	Cache     int     // how long a reader's copy lasts; Republish if zero, or Expire/20
	Seed      uint64
}

// Stats counts what a network has done.
type Stats struct{ Messages, Lost int }

type event struct {
	at, order int
	run       func()
}

// Cluster is some nodes and the network between them.
type Cluster struct {
	cfg        Config
	rng        *rand.Rand
	now, order int
	events     *heap.Heap[event]
	nodes      []*node
	byID       map[ID]*node
	stats      Stats
}

// New returns an empty network.
func New(cfg Config) (*Cluster, error) {
	if cfg.K < 0 || cfg.Alpha < 0 || cfg.MaxDelay < 0 || cfg.Expire < 0 || cfg.Refresh < 0 || cfg.Cache < 0 || cfg.Loss < 0 || cfg.Loss >= 1 {
		return nil, errors.New("kademlia: bad config")
	}
	def := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	def(&cfg.K, 8)
	def(&cfg.Alpha, 3)
	def(&cfg.MaxDelay, 10)
	def(&cfg.Expire, 40000)
	def(&cfg.Republish, max(cfg.Expire/20, 1))
	def(&cfg.Refresh, max(cfg.Expire/4, 1))
	def(&cfg.Cache, max(cfg.Expire/20, 1))
	return &Cluster{
		cfg: cfg, rng: rand.New(rand.NewPCG(cfg.Seed, 1)), byID: map[ID]*node{},
		events: heap.New(func(a, b event) bool { return a.at < b.at || a.at == b.at && a.order < b.order }),
	}, nil
}

func (c *Cluster) after(d int, run func()) {
	c.order++
	c.events.Push(event{c.now + d, c.order, run})
}

// every runs f again and again while the node is up, starting at a random
// point, so that nodes do not all act at once.
func (c *Cluster) every(n *node, period int, f func()) {
	var tick func()
	tick = func() {
		if n.up {
			f()
			c.after(period, tick)
		}
	}
	c.after(1+c.rng.IntN(period), tick)
}

func (c *Cluster) delay() int { return 1 + c.rng.IntN(c.cfg.MaxDelay) }

func (c *Cluster) lost() bool {
	c.stats.Messages++
	if c.rng.Float64() < c.cfg.Loss {
		c.stats.Lost++
		return true
	}
	return false
}

// call sends a request and calls done with the answer, or with false when none
// has come in the longest time there and back can take.
func (n *node) call(to ID, req request, done func(response, bool)) {
	c := n.c
	queries.Inc()
	settled := false
	settle := func(r response, ok bool) {
		if settled || !n.up {
			return
		}
		settled = true
		if ok {
			n.observe(to)
		} else {
			n.table.failed(to)
		}
		if done != nil {
			done(r, ok)
		}
	}
	if !c.lost() {
		c.after(c.delay(), func() {
			other := c.byID[to]
			if other == nil || !other.up {
				return
			}
			r := other.serve(n.id, req)
			if !c.lost() {
				c.after(c.delay(), func() { settle(r, true) })
			}
		})
	}
	c.after(2*c.cfg.MaxDelay+1, func() { settle(response{}, false) })
}

// step runs the next event.
func (c *Cluster) step() bool {
	e, ok := c.events.Pop()
	if ok {
		c.now = e.at
		e.run()
	}
	return ok
}

// Run lets the given time pass.
func (c *Cluster) Run(d int) {
	end := c.now + d
	stop := false
	c.after(d, func() { stop = true })
	for !stop && c.step() {
	}
	c.now = end
}

// until lets time pass until a call has its answer.
func (c *Cluster) until(done *bool) {
	for !*done && c.step() {
	}
}

func (c *Cluster) random() (id ID) {
	for i := 0; i < len(id); i += 4 {
		binary.BigEndian.PutUint32(id[i:], c.rng.Uint32())
	}
	return id
}

// randomIn is a random identifier in bucket b of a node.
func (c *Cluster) randomIn(self ID, b int) ID {
	id := c.random()
	at, bit := len(id)-1-b/8, byte(1)<<(b%8)
	copy(id[:at], self[:at])
	id[at] = self[at]&^(bit-1) ^ bit | id[at]&(bit-1)
	return id
}

// Add starts a node and returns its number. It knows one node that is already
// up, chosen at random, and finds its place by looking itself up.
func (c *Cluster) Add() int {
	n := &node{c: c, id: c.random(), up: true, values: map[ID]entry{}, published: map[ID][]byte{}}
	n.table = table{self: n.id, k: c.cfg.K}
	var live []*node
	for _, other := range c.nodes {
		if other.up {
			live = append(live, other)
		}
	}
	c.nodes = append(c.nodes, n)
	c.byID[n.id] = n
	if len(live) > 0 {
		n.observe(live[c.rng.IntN(len(live))].id)
		done := false
		lookups.Inc("join")
		n.lookup(n.id, false, func(Found) {
			done = true
			n.refresh(c.now - 1)
		})
		c.until(&done)
	}
	if c.cfg.Republish > 0 {
		c.every(n, c.cfg.Republish, n.republish)
	}
	c.every(n, max(c.cfg.Expire/2, 1), n.renew)
	c.every(n, c.cfg.Refresh, func() { n.refresh(c.now - c.cfg.Refresh) })
	return len(c.nodes) - 1
}

// Leave stops a node without a word to anyone.
func (c *Cluster) Leave(i int) {
	if i >= 0 && i < len(c.nodes) {
		c.nodes[i].up = false
	}
}

// Live lists the nodes that are up.
func (c *Cluster) Live() []int {
	var live []int
	for i, n := range c.nodes {
		if n.up {
			live = append(live, i)
		}
	}
	return live
}

// ID is a node's identifier.
func (c *Cluster) ID(i int) ID { return c.nodes[i].id }

// Stats returns what the network has done so far.
func (c *Cluster) Stats() Stats { return c.stats }

func (c *Cluster) node(i int) (*node, error) {
	if i < 0 || i >= len(c.nodes) || !c.nodes[i].up {
		return nil, fmt.Errorf("kademlia: no node %d", i)
	}
	return c.nodes[i], nil
}

// Put publishes a value from a node, which will keep it alive as long as the
// node is up, and returns how many nodes took it.
func (c *Cluster) Put(from int, name string, value []byte) (int, error) {
	n, err := c.node(from)
	if err != nil {
		return 0, err
	}
	key := Key(name)
	n.published[key] = append([]byte(nil), value...)
	stored, done := 0, false
	n.spread(request{kind: store, key: key, value: n.published[key], expires: c.now + c.cfg.Expire}, func(s int) {
		stored, done = s, true
	})
	c.until(&done)
	return stored, nil
}

// Get looks a value up from a node.
func (c *Cluster) Get(from int, name string) (Found, error) {
	n, err := c.node(from)
	if err != nil {
		return Found{}, err
	}
	key := Key(name)
	if e, ok := n.values[key]; ok && e.expires > c.now {
		return Found{Value: append([]byte(nil), e.value...), OK: true}, nil
	}
	var found Found
	done := false
	lookups.Inc("value")
	n.looked[max(bucket(n.id, key), 0)] = c.now
	n.lookup(key, true, func(f Found) { found, done = f, true })
	c.until(&done)
	return found, nil
}

// FindNode looks up the nodes closest to an identifier, from a node.
func (c *Cluster) FindNode(from int, target ID) (Found, error) {
	n, err := c.node(from)
	if err != nil {
		return Found{}, err
	}
	var found Found
	done := false
	lookups.Inc("node")
	n.lookup(target, false, func(f Found) { found, done = f, true })
	c.until(&done)
	return found, nil
}

// Holders counts the live nodes that keep a value, not counting readers'
// copies.
func (c *Cluster) Holders(name string) int {
	key, count := Key(name), 0
	for _, n := range c.nodes {
		if e, ok := n.values[key]; n.up && ok && !e.cached && e.expires > c.now {
			count++
		}
	}
	return count
}

// Contacts counts the other nodes in a node's routing table.
func (c *Cluster) Contacts(i int) (n int) {
	for _, b := range c.nodes[i].table.buckets {
		n += len(b)
	}
	return n
}
