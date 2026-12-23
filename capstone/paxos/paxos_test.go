package paxos

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type cluster struct {
	t     *testing.T
	rng   *rand.Rand
	dir   string
	ids   []string
	nodes map[string]*Node
	down  map[string]bool
	side  map[string]int
	loss  float64
	queue []Message
	log   []string // the value first seen chosen in each slot
	seen  map[string]uint64
}

// state is what a node that has applied the first slot values would hold.
func (c *cluster) state(slot uint64) string { return strings.Join(c.log[:slot], "|") }

func newCluster(t *testing.T, size int, seed uint64) *cluster {
	c := &cluster{t: t, rng: rand.New(rand.NewPCG(seed, 3)), dir: t.TempDir(),
		nodes: map[string]*Node{}, down: map[string]bool{}, side: map[string]int{}, seen: map[string]uint64{}}
	for i := range size {
		c.ids = append(c.ids, fmt.Sprintf("n%d", i))
	}
	for _, id := range c.ids {
		c.start(id)
	}
	t.Cleanup(func() {
		for _, n := range c.nodes {
			n.Close()
		}
	})
	return c
}

// start recovers a node from disk, forgetting everything else.
func (c *cluster) start(id string) {
	if old := c.nodes[id]; old != nil {
		old.Close()
	}
	peers := slices.DeleteFunc(slices.Clone(c.ids), func(o string) bool { return o == id })
	n, err := Open(id, peers, filepath.Join(c.dir, id))
	if err != nil {
		c.t.Fatal(err)
	}
	c.nodes[id], c.down[id], c.seen[id] = n, false, 0
	c.collect(id)
}

// collect checks that no two nodes ever see different values in a slot.
func (c *cluster) collect(id string) {
	n := c.nodes[id]
	c.queue = append(c.queue, n.Messages()...)
	snapshot, entries := n.Chosen()
	if snapshot != nil {
		if int(snapshot.Slot) > len(c.log) || string(snapshot.Data) != c.state(snapshot.Slot) {
			c.t.Fatalf("%s: wrong snapshot at slot %d", id, snapshot.Slot)
		}
		c.seen[id] = snapshot.Slot
	}
	for _, e := range entries {
		if e.Slot != c.seen[id]+1 {
			c.t.Fatalf("%s skipped to slot %d", id, e.Slot)
		}
		c.seen[id] = e.Slot
		if int(e.Slot) > len(c.log) {
			c.log = append(c.log, string(e.Value))
		} else if c.log[e.Slot-1] != string(e.Value) {
			c.t.Fatalf("slot %d: %s chose %q, another chose %q", e.Slot, id, e.Value, c.log[e.Slot-1])
		}
	}
}

func (c *cluster) run(ticks int) {
	for range ticks {
		for _, id := range c.ids {
			if !c.down[id] {
				c.nodes[id].Tick()
				c.collect(id)
			}
		}
		for delivered := 0; len(c.queue) > 0; delivered++ {
			if delivered > 100_000 {
				c.t.Fatal("messages never stop")
			}
			m := c.queue[0]
			c.queue = c.queue[1:]
			if c.down[m.To] || c.side[m.From] != c.side[m.To] || c.rng.Float64() < c.loss {
				continue
			}
			c.nodes[m.To].Step(m)
			c.collect(m.To)
		}
	}
}

func TestChaosNeverDisagrees(t *testing.T) {
	for seed := range uint64(15) {
		c := newCluster(t, 5, seed)
		for step := range 60 {
			id := c.ids[c.rng.IntN(5)]
			if n := c.nodes[id]; !c.down[id] && c.rng.IntN(3) == 0 && c.seen[id] > n.SnapshotSlot() {
				if err := n.Compact(c.seen[id], []byte(c.state(c.seen[id]))); err != nil {
					c.t.Fatal(err)
				}
			}
			switch c.rng.IntN(7) {
			case 0:
				for _, id := range c.ids {
					c.side[id] = c.rng.IntN(2)
				}
			case 1:
				clear(c.side)
			case 2:
				c.down[id] = true
			case 3:
				if c.down[id] {
					c.start(id)
				}
			case 4:
				c.loss = c.rng.Float64() * 0.3
			default:
				if !c.down[id] {
					c.nodes[id].Campaign() // duelling leaders are allowed
					c.collect(id)
				}
			}
			c.run(c.rng.IntN(6))
			for _, id := range c.ids {
				if !c.down[id] {
					c.nodes[id].Propose(fmt.Appendf(nil, "v%d-%s", step, id))
					c.collect(id)
				}
			}
		}
		clear(c.side)
		c.loss = 0
		for _, id := range c.ids {
			c.start(id)
		}
		// A rejected campaign teaches the node the higher ballot, so retry.
		for range 3 {
			if !c.nodes["n0"].IsLeader() {
				c.nodes["n0"].Campaign()
				c.collect("n0")
				c.run(5)
			}
		}
		c.run(20)
		c.nodes["n0"].Propose([]byte("last"))
		c.collect("n0")
		c.run(20)
		for _, id := range c.ids {
			if c.seen[id] != uint64(len(c.log)) || c.log[len(c.log)-1] != "last" {
				t.Fatalf("seed %d: %s stopped at slot %d of %d", seed, id, c.seen[id], len(c.log))
			}
		}
	}
}

func TestCompactionKeepsThePromise(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	open := func() *Node {
		n, err := Open("n0", []string{"n1", "n2"}, path)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := open()
	n.Step(Message{Type: Accept, From: "n1", Ballot: Ballot{1, "n1"}, Slot: 1, Value: []byte("x")})
	n.Step(Message{Type: Heartbeat, From: "n1", Ballot: Ballot{1, "n1"}, Slot: 1})
	n.Step(Message{Type: Prepare, From: "n2", Ballot: Ballot{5, "n2"}, Slot: 1})
	n.Chosen()
	if err := n.Compact(1, []byte("x")); err != nil {
		t.Fatal(err)
	}
	n.Close()
	n = open()
	defer n.Close()
	if snapshot, _ := n.Chosen(); snapshot == nil || string(snapshot.Data) != "x" {
		t.Fatal("snapshot lost")
	}
	n.Messages()
	n.Step(Message{Type: Accept, From: "n1", Ballot: Ballot{1, "n1"}, Slot: 2, Value: []byte("y")})
	if reply := n.Messages(); len(reply) != 1 || !reply[0].Reject {
		t.Fatalf("a ballot below the promise was accepted: %+v", reply)
	}
}

// A node far behind learns large values a few at a time.
func TestLearnIsBoundedBySize(t *testing.T) {
	c := newCluster(t, 3, 1)
	c.side["n2"] = 1
	c.nodes["n0"].Campaign()
	c.run(5)
	value := []byte(strings.Repeat("x", fetchBytes/4))
	for range 10 {
		if _, ok := c.nodes["n0"].Propose(value); !ok {
			t.Fatal("not leader")
		}
		c.run(1)
	}
	c.nodes["n0"].Step(Message{Type: Fetch, From: "n2", To: "n0"})
	var learnt []Entry
	for _, m := range c.nodes["n0"].Messages() {
		if m.Type == Learn {
			learnt = m.Entries
		}
	}
	size := 0
	for _, e := range learnt {
		size += len(e.Value)
	}
	if len(learnt) == 0 || size > fetchBytes {
		t.Fatalf("one Learn carries %d slots of %d bytes", len(learnt), size)
	}
	c.side["n2"] = 0
	c.run(100)
	if c.seen["n2"] != c.seen["n0"] {
		t.Fatalf("n2 is at slot %d, n0 at %d", c.seen["n2"], c.seen["n0"])
	}
}
