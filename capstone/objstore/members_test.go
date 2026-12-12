package objstore

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// manifests is what the leader says exists.
func (c *cluster) manifests() []Manifest {
	c.t.Helper()
	leader, _ := c.leaderAndFollower()
	out, err := c.nodes[leader].execute(context.Background(), command{Op: opList})
	if err != nil {
		c.t.Fatal(err)
	}
	return out.Catalog.Objects
}

func (c *cluster) wipe(id string) {
	c.t.Helper()
	if err := os.RemoveAll(filepath.Join(c.dirs[id], "shards")); err != nil {
		c.t.Fatal(err)
	}
}

// storing puts objects and waits for all their shards.
func (c *cluster) storing(n int) map[string][]byte {
	c.t.Helper()
	objects := map[string][]byte{}
	for i := range n {
		name := "o" + string(rune('a'+i))
		objects[name] = object(uint64(i), 1000)
		c.put(name, objects[name])
	}
	c.settle(6 * n)
	return objects
}

// move stops a node and scrubs until the leader has given away its shards.
func (c *cluster) move(dead string) {
	c.t.Helper()
	c.stop(dead)
	c.waitFor("the dead node's shards to move", func() bool {
		leader, _ := c.leaderAndFollower()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c.nodes[leader].Scrub(ctx) // its own disk may need the others
		return !slices.ContainsFunc(c.manifests(), func(m Manifest) bool { return slices.Contains(m.Nodes, dead) })
	})
}

func TestJoinedNodesTakeShards(t *testing.T) {
	c := newCluster(t)
	c.join("g1", "g2")
	objects := c.storing(8)
	for _, id := range []string{"g1", "g2"} {
		if len(c.files(id)) == 0 {
			t.Errorf("%s holds nothing", id)
		}
	}
	// A node that keeps only shards sends clients to one that knows.
	response, err := http.Get("http://" + c.addresses["g1"] + "/objects/oa")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("asking a joined node: %s", response.Status)
	}
	// And it repairs its disk like the others.
	before := len(c.files("g1"))
	c.wipe("g1")
	if got := c.scrubAll(); got.Repaired != before {
		t.Errorf("repaired %d of %d", got.Repaired, before)
	}
	for name, data := range objects {
		c.wantObject(name, data)
	}
}

func TestShardsOfADeadNodeMove(t *testing.T) {
	c := newCluster(t)
	c.deadAfter = 2 * time.Second
	for _, id := range ids { // to take the shorter time
		c.stop(id)
		c.start(id)
	}
	c.join("g1", "g2")
	objects := c.storing(8)
	lost := len(c.files("g1"))
	if lost == 0 {
		t.Fatal("g1 holds nothing")
	}
	// Silence that is not yet long enough moves nothing.
	c.stop("g1")
	if got := c.scrubAll(); got.Moved != 0 {
		t.Fatalf("moved %d shards at once", got.Moved)
	}
	// Nor does silence that only keeps new shards away from a node.
	leader, _ := c.leaderAndFollower()
	c.waitFor("g1 to be suspected", func() bool { return !c.nodes[leader].alive("g1") })
	if got := c.scrubAll(); got.Moved != 0 {
		t.Fatalf("moved %d shards on suspicion", got.Moved)
	}
	c.move("g1")
	c.scrubAll()
	for _, m := range c.manifests() {
		for i, node := range m.Nodes {
			if _, err := os.Stat(filepath.Join(c.dirs[node], "shards", m.Version+"."+string(rune('0'+i)))); err != nil {
				t.Errorf("%s: shard %d is not on %s", m.Name, i, node)
			}
		}
	}
	// All six shards exist again, so two more disks can go.
	c.wipe("o1")
	c.wipe("g2")
	for name, data := range objects {
		c.wantObject(name, data)
	}
}

// A node that comes back keeps its shard until the one it was given to has it.
func TestReturningNode(t *testing.T) {
	c := newCluster(t)
	c.deadAfter = 2 * time.Second
	for _, id := range ids {
		c.stop(id)
		c.start(id)
	}
	c.join("g1", "g2")
	c.storing(8)
	held := len(c.files("g1"))
	c.move("g1") // only the leader has scrubbed: the new holders may have nothing
	c.start("g1")
	ctx := t.Context()
	// Its shards whose new holders lack them must stay.
	missing := 0
	for _, path := range c.files("g1") {
		for _, m := range c.manifests() {
			for i, node := range m.Nodes {
				if filepath.Base(path) == m.Version+"."+string(rune('0'+i)) {
					if _, err := os.Stat(filepath.Join(c.dirs[node], "shards", filepath.Base(path))); err != nil {
						missing++
					}
				}
			}
		}
	}
	if missing == 0 {
		t.Skip("every new holder had rebuilt already") // the leader was one of them
	}
	if _, err := c.nodes["g1"].Scrub(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(c.files("g1")); n < missing || n > held {
		t.Errorf("%d files kept, %d are still needed", n, missing)
	}
	c.scrubAll()
	c.scrubAll()
	c.settle(48)
}

// With too few shards to rebuild from, moving the list would only lose track
// of where the remaining ones are.
func TestNoMoveWithoutEnoughShards(t *testing.T) {
	c := newCluster(t)
	c.deadAfter = time.Second
	for _, id := range ids {
		c.stop(id)
		c.start(id)
	}
	c.join("g1", "g2")
	c.storing(1)
	m := c.manifests()[0]
	leader, _ := c.leaderAndFollower()
	// One holder dies and two others lose their disks: three shards are left.
	others := slices.DeleteFunc(slices.Clone(m.Nodes), func(id string) bool { return id == leader })
	c.stop(others[0])
	c.wipe(others[1])
	c.wipe(others[2])
	c.waitFor("the node to be given up", func() bool { return c.nodes[leader].dead(others[0]) })
	got, err := c.nodes[leader].Scrub(t.Context())
	if got.Moved != 0 || err == nil {
		t.Errorf("moved %d, %v", got.Moved, err)
	}
	if after := c.manifests()[0]; !slices.Equal(after.Nodes, m.Nodes) {
		t.Errorf("the manifest changed to %v", after.Nodes)
	}
}

func TestNewShardsAvoidNodesThatSeemDown(t *testing.T) {
	c := newCluster(t)
	c.join("g1", "g2")
	leader, _ := c.leaderAndFollower()
	c.stop("g1")
	c.waitFor("g1 to be suspected", func() bool { return !c.nodes[leader].alive("g1") })
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		c.put(name, object(1, 100))
	}
	for _, m := range c.manifests() {
		if slices.Contains(m.Nodes, "g1") {
			t.Errorf("%s was given to a node that is down", m.Name)
		}
	}
}
