package hotstuff

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
)

type cluster struct {
	t        *testing.T
	ids      []string
	keys     map[string]ed25519.PrivateKey
	public   map[string]ed25519.PublicKey
	storage  map[string]*MemoryStorage
	nodes    map[string]*Node // without those that are down
	executed map[string][]string
	queue    []Message
	every    uint64         // views between checkpoints
	restored map[string]int // how often each took up a checkpoint's state
}

func newCluster(t *testing.T, size int) *cluster {
	c := &cluster{t: t, keys: map[string]ed25519.PrivateKey{}, public: map[string]ed25519.PublicKey{},
		storage: map[string]*MemoryStorage{}, nodes: map[string]*Node{}, executed: map[string][]string{},
		every: 8, restored: map[string]int{}}
	for i := range size {
		id := fmt.Sprint("n", i+1)
		seed := sha256.Sum256([]byte(id))
		c.ids = append(c.ids, id)
		c.keys[id] = ed25519.NewKeyFromSeed(seed[:])
		c.public[id] = c.keys[id].Public().(ed25519.PublicKey)
		c.storage[id] = &MemoryStorage{}
	}
	for _, id := range c.ids {
		c.start(id)
	}
	return c
}

func (c *cluster) start(id string) {
	n, err := New(Config{ID: id, Replicas: c.public, Key: c.keys[id],
		Admin: adminKey.Public().(ed25519.PublicKey), Storage: c.storage[id], CheckpointEvery: c.every})
	if err != nil {
		c.t.Fatal(err)
	}
	c.nodes[id], c.executed[id] = n, nil
}

func (c *cluster) collect(id string) {
	n := c.nodes[id]
	c.queue = append(c.queue, n.Messages()...)
	if state, ok := n.Restored(); ok {
		var executed []string
		if err := json.Unmarshal(state, &executed); err != nil {
			c.t.Fatal(err)
		}
		c.executed[id] = executed
		c.restored[id]++
	}
	for _, b := range n.Committed() {
		for _, command := range b.Commands {
			c.executed[id] = append(c.executed[id], string(command))
		}
		if n.Due(b) {
			// The state is the commands run, under the name of no replica, so
			// that all give the same bytes.
			state, err := json.Marshal(c.executed[id])
			if err != nil {
				c.t.Fatal(err)
			}
			n.Checkpoint(b, state)
		}
	}
	c.queue = append(c.queue, n.Messages()...)
}

// run ticks every node, delivering all messages between ticks.
func (c *cluster) run(ticks int) {
	for range ticks {
		for _, id := range c.ids {
			if n := c.nodes[id]; n != nil {
				n.Tick()
				c.collect(id)
			}
		}
		due := c.queue
		c.queue = nil
		for _, m := range due {
			if n := c.nodes[m.To]; n != nil && c.nodes[m.From] != nil {
				n.Step(m)
				c.collect(m.To)
			}
		}
	}
}

func (c *cluster) submit(command string) {
	for _, id := range c.ids {
		if n := c.nodes[id]; n != nil {
			n.Submit([]byte(command))
			c.collect(id)
		}
	}
}

// agree checks that every running node executed exactly these commands.
func (c *cluster) agree(want ...string) {
	c.t.Helper()
	for _, id := range c.ids {
		if c.nodes[id] != nil && fmt.Sprint(c.executed[id]) != fmt.Sprint(want) {
			c.t.Errorf("%s executed %v, want %v (view %d)", id, c.executed[id], want, c.nodes[id].View())
		}
	}
}

func TestCommit(t *testing.T) {
	c := newCluster(t, 4)
	c.submit("a")
	c.run(10)
	c.submit("b")
	c.run(10)
	c.agree("a", "b")
}

// With one of four silent, its turns as leader time out and the rest carry on,
// whichever of them it is.
func TestOneReplicaDown(t *testing.T) {
	for _, down := range []string{"n1", "n2", "n3", "n4"} {
		c := newCluster(t, 4)
		c.run(5)
		delete(c.nodes, down)
		var want []string
		for i := range 20 {
			command := fmt.Sprint("c", i)
			want = append(want, command)
			c.submit(command)
			c.run(60)
			c.agree(want...)
			if t.Failed() {
				t.Fatalf("with %s down, stuck at command %d", down, i)
			}
		}
	}
}

func TestNoQuorumNoCommit(t *testing.T) {
	c := newCluster(t, 4)
	delete(c.nodes, "n3")
	delete(c.nodes, "n4")
	c.submit("a")
	c.run(500)
	c.agree()
	c.start("n3")
	c.run(500)
	c.agree("a")
}

func TestRestartAndCatchUp(t *testing.T) {
	c := newCluster(t, 4)
	c.submit("a")
	c.run(10)
	delete(c.nodes, "n2")
	var want = []string{"a"}
	for i := range 5 {
		command := fmt.Sprint("c", i)
		want = append(want, command)
		c.submit(command)
		c.run(60)
	}
	c.start("n2")
	c.run(200)
	c.agree(want...)
}
