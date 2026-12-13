package bftnode

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var four = []string{"r1", "r2", "r3", "r4"}

type cluster struct {
	t       *testing.T
	configs map[string]Config
	served  map[string]*atomic.Pointer[Node]
	nodes   map[string]*Node
	applied map[string]*[]string // guarded by the node's lock
}

func newCluster(t *testing.T) *cluster {
	c := &cluster{t: t, configs: map[string]Config{}, served: map[string]*atomic.Pointer[Node]{},
		nodes: map[string]*Node{}, applied: map[string]*[]string{}}
	addresses, public := map[string]string{}, map[string]ed25519.PublicKey{}
	keys := map[string]ed25519.PrivateKey{}
	for _, id := range four {
		node := &atomic.Pointer[Node]{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if n := node.Load(); n != nil {
				n.ServeHTTP(w, r)
				return
			}
			http.Error(w, "down", http.StatusServiceUnavailable)
		}))
		t.Cleanup(server.Close)
		c.served[id], addresses[id] = node, strings.TrimPrefix(server.URL, "http://")
		var err error
		if public[id], keys[id], err = ed25519.GenerateKey(nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range four {
		c.configs[id] = Config{ID: id, Nodes: addresses, Replicas: public, Key: keys[id],
			Dir: t.TempDir(), Tick: 20 * time.Millisecond}
		c.start(id)
	}
	t.Cleanup(func() {
		for _, id := range four {
			c.stop(id)
		}
	})
	return c
}

func (c *cluster) start(id string) {
	c.t.Helper()
	applied := &[]string{}
	config := c.configs[id]
	config.Apply = func(commands [][]byte) {
		for _, command := range commands {
			*applied = append(*applied, string(command))
		}
	}
	n, err := Open(config)
	if err != nil {
		c.t.Fatal(err)
	}
	c.nodes[id], c.applied[id] = n, applied
	c.served[id].Store(n)
}

func (c *cluster) stop(id string) {
	if n := c.nodes[id]; n != nil {
		c.served[id].Store(nil)
		if err := n.Close(); err != nil {
			c.t.Error(err)
		}
		delete(c.nodes, id)
	}
}

// commands is what a node has applied, each command once: one that is submitted
// again after it has committed is ordered again, as a client's retry would be.
func (c *cluster) commands(id string) (out []string) {
	c.nodes[id].Locked(func() {
		for _, command := range *c.applied[id] {
			if !slices.Contains(out, command) {
				out = append(out, command)
			}
		}
	})
	return out
}

// order submits a command to every running replica, as a client would, and
// waits for all of them to apply what is wanted.
func (c *cluster) order(command string, want ...string) {
	c.t.Helper()
	for _, n := range c.nodes {
		n.Locked(func() { n.Submit([]byte(command)) })
	}
	for id := range c.nodes {
		c.agree(id, want...)
	}
}

func (c *cluster) agree(id string, want ...string) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !slices.Equal(c.commands(id), want); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("%s applied %v, want %v", id, c.commands(id), want)
		}
	}
}

func TestOrderOverHTTP(t *testing.T) {
	c := newCluster(t)
	c.order("a", "a")
	c.order("b", "a", "b")
	// One of four may be missing.
	c.stop("r2")
	c.order("c", "a", "b", "c")
	// It is given the old blocks again, and fetches what it missed.
	c.start("r2")
	c.order("d", "a", "b", "c", "d")
}

func TestBadMessageAndClose(t *testing.T) {
	c := newCluster(t)
	n := c.nodes["r1"]
	w := httptest.NewRecorder()
	n.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hotstuff", strings.NewReader("junk")))
	if w.Code != http.StatusBadRequest {
		t.Errorf("rubbish: %d", w.Code)
	}
	select {
	case <-n.Done():
		t.Error("done while running")
	default:
	}
	c.stop("r1")
	<-n.Done()
	n.Locked(func() { t.Error("ran on a closed replica") })
}

func TestOpenRefusesTheWrongKey(t *testing.T) {
	public, _, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	if _, err := Open(Config{ID: "r1", Replicas: map[string]ed25519.PublicKey{"r1": public},
		Key: other, Dir: t.TempDir()}); err == nil {
		t.Error("opened with another's key")
	}
}
