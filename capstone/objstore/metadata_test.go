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

// change asks for a change of who keeps the metadata, until it has been made.
func (c *cluster) change(verb, node string) {
	c.t.Helper()
	done := func() bool {
		leader, _ := c.leaderAndFollower()
		m := c.nodes[leader].host.Members(metadata)
		switch verb {
		case "add":
			return m.Contains(node)
		case "promote":
			return m.Voter(node)
		}
		return !m.Contains(node)
	}
	c.waitFor(verb+" "+node, func() bool {
		// Asked of any node, which sends the request on to the leader.
		for _, id := range c.all {
			if c.nodes[id] == nil {
				continue
			}
			response, err := http.Post("http://"+c.addresses[id]+"/metadata/"+verb+"/"+node, "", nil)
			if err != nil {
				c.t.Fatal(err)
			}
			response.Body.Close()
			break
		}
		return done()
	})
}

func (c *cluster) replace(old, new string) {
	c.t.Helper()
	c.change("add", new)
	c.change("promote", new)
	c.change("remove", old)
}

func (c *cluster) voters() []string {
	c.t.Helper()
	leader, _ := c.leaderAndFollower()
	return c.nodes[leader].host.Members(metadata).Voters
}

// A dead metadata node is replaced, which restores the margin: as many more can
// then be lost as before. One that was removed while down does not know it, and
// still serves clients once it is back.
func TestReplaceDeadMetadataNode(t *testing.T) {
	c := newCluster(t)
	c.join("g1", "g2", "g3")
	data := object(1, 1000)
	c.put("x", data)

	c.stop("o1")
	c.replace("o1", "g1")
	if got, want := c.voters(), []string{"g1", "o2", "o3", "o4", "o5", "o6"}; !slices.Equal(got, want) {
		t.Fatalf("voters %v, not %v", got, want)
	}
	// Four of the six voters are left, which is enough only with g1 one of them.
	// Only what is written now is sure to be readable: x may have too many of
	// its shards on the three that are down.
	c.stop("o2")
	c.stop("o3")
	c.put("y", data)
	c.wantObject("y", data)

	c.start("o2")
	c.start("o3")
	c.start("o1")
	c.acquaint()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c.waitFor("o1 to hear who keeps the metadata now", func() bool {
		c.nodes["o1"].Scrub(ctx)
		return slices.Equal(c.nodes["o1"].keepers(), c.voters())
	})
	c.waitFor("o1 to serve a client", func() bool {
		response, err := http.Get("http://" + c.addresses["o1"] + "/objects/x")
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode == http.StatusOK
	})
}

// Every node that was in the config can be replaced, shards and all. The others
// remember each other across a restart of the whole store, and a new node finds
// them through a seed.
func TestReplaceEveryFirstNode(t *testing.T) {
	c := newCluster(t)
	joiners := []string{"g1", "g2", "g3", "g4", "g5", "g6"}
	c.join(joiners...)
	data := object(2, 1000)
	c.put("x", data)
	c.settle(6)
	for i, old := range ids {
		c.replace(old, joiners[i])
		c.move(old)
		c.scrubAll()
	}
	if got := c.voters(); !slices.Equal(got, joiners) {
		t.Fatalf("voters %v", got)
	}
	c.wantObject("x", data)

	// One has a damaged book, which it throws away: the others still call.
	for _, id := range joiners {
		c.stop(id)
	}
	if err := os.WriteFile(filepath.Join(c.dirs["g1"], "meta", "book"), []byte("bit rot"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range joiners {
		c.start(id)
	}
	c.wantObject("x", data)
	c.put("y", data)

	c.config.Seeds = map[string]string{"g2": c.addresses["g2"]}
	c.joinLate("g7")
	c.waitFor("the new node to serve a client", func() bool {
		response, err := http.Get("http://" + c.addresses["g7"] + "/objects/x")
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode == http.StatusOK
	})
}

// joinLate joins a node when the first ones are gone for good, so that not all of
// those listed can be heard of.
func (c *cluster) joinLate(id string) {
	c.t.Helper()
	c.listen(id)
	c.start(id)
	c.waitFor(id+" to hear of the others", func() bool {
		for _, other := range c.all {
			if s := c.nodes[other]; s != nil && (s.address(id) == "" || c.nodes[id].address(other) == "") {
				return false
			}
		}
		return true
	})
}

// A node that was away while every node it remembers as keeping the metadata
// was replaced asks the others it knows of.
func TestAwayThroughReplacement(t *testing.T) {
	c := newCluster(t)
	joiners := []string{"g1", "g2", "g3", "g4", "g5", "g6"}
	c.join(append(joiners, "away")...)
	c.stop("away")
	for i, old := range ids {
		c.replace(old, joiners[i])
		c.stop(old)
	}
	c.start("away")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c.waitFor("the node to find the leader", func() bool {
		_, err := c.nodes["away"].catalog(ctx)
		return err == nil
	})
	if got := c.nodes["away"].keepers(); !slices.Equal(got, joiners) {
		t.Errorf("it thinks %v keep the metadata", got)
	}
}

func TestBadChanges(t *testing.T) {
	c := newCluster(t)
	leader, _ := c.leaderAndFollower()
	for path, want := range map[string]int{
		"/metadata/add/nobody":  http.StatusBadRequest,
		"/metadata/add/o1":      http.StatusBadRequest, // already one
		"/metadata/promote/o1":  http.StatusBadRequest,
		"/metadata/rename/o1":   http.StatusNotFound,
		"/metadata/remove/zero": http.StatusBadRequest,
	} {
		// A leader that has only just been elected answers that it is not
		// ready, and to ask again.
		var response *http.Response
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var err error
			response, err = http.Post("http://"+c.addresses[leader]+path, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusConflict || time.Now().After(deadline) {
				break
			}
		}
		if response.StatusCode != want && response.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s: %d, not %d", path, response.StatusCode, want)
		}
	}
}

// Nodes that neither vote nor hear from a leader send a client on to whoever
// might know better. With the voters gone, that is each other, and it must end
// in an answer the client can act on, not in going round.
func TestNoLeaderNoLoop(t *testing.T) {
	c := newCluster(t)
	c.join("g1", "g2")
	for _, id := range ids {
		c.stop(id)
	}
	c.waitFor("the two to see that only they are left", func() bool {
		return c.nodes["g1"].alive("g2") && c.nodes["g2"].alive("g1") &&
			!slices.ContainsFunc(ids, func(id string) bool { return c.nodes["g1"].alive(id) || c.nodes["g2"].alive(id) })
	})
	response, err := http.Get("http://" + c.addresses["g1"] + "/objects/x")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") == "" {
		t.Errorf("%s", response.Status)
	}
}
