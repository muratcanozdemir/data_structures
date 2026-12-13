package raft

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

// change proposes a membership change at the leader and runs until it commits.
func (c *cluster) change(kind ChangeType, id string) {
	c.t.Helper()
	for range 500 {
		leader := c.elect(0)
		index, _, err := leader.node.ProposeChange(Change{kind, id})
		c.collect(leader.node.config.ID)
		if err == nil {
			for range 500 {
				if leader.node.commit >= index {
					return
				}
				c.step()
			}
			c.t.Fatalf("change %d of %s never committed", kind, id)
		}
		if errors.Is(err, ErrBadChange) {
			c.t.Fatal(err)
		}
		c.step()
	}
	c.t.Fatalf("change %d of %s never accepted", kind, id)
}

func (c *cluster) wantVoters(on string, want ...string) {
	c.t.Helper()
	if got := c.peers[on].node.Members().Voters; !slices.Equal(got, want) {
		c.t.Fatalf("%s has voters %v, want %v", on, got, want)
	}
}

func TestReplaceEveryServer(t *testing.T) {
	c := newClusterWithSpares(t, 3, 3, 1)
	c.propose(c.elect(0), "a")
	c.run(10)
	c.compact(c.elect(0).node.config.ID) // so that newcomers need a snapshot
	for i := range 3 {
		old, fresh := fmt.Sprintf("n%d", i), fmt.Sprintf("n%d", i+3)
		c.change(AddLearner, fresh)
		c.change(Promote, fresh)
		c.change(Remove, old) // at some point this is the leader itself
		c.peers[old].down = true
		c.propose(c.elect(0), fresh)
		c.run(20)
	}
	c.wantVoters("n5", "n3", "n4", "n5")
	for _, id := range []string{"n3", "n4", "n5"} {
		c.start(id) // membership must come back from disk
	}
	c.run(100)
	c.propose(c.elect(0), "last")
	c.run(100)
	c.wantVoters("n3", "n3", "n4", "n5")
	for _, id := range []string{"n3", "n4", "n5"} {
		if want := []string{"a", "n3", "n4", "n5", "last"}; !slices.Equal(c.peers[id].applied, want) {
			t.Fatalf("%s applied %v", id, c.peers[id].applied)
		}
	}
}

func TestLearnerDoesNotCountTowardsQuorum(t *testing.T) {
	c := newClusterWithSpares(t, 3, 1, 2)
	c.change(AddLearner, "n3")
	leader := c.elect(0)
	for _, id := range c.ids[:3] {
		if id != leader.node.config.ID {
			c.peers[id].down = true
		}
	}
	before := leader.node.commit
	c.propose(leader, "a")
	c.run(5)
	if leader.node.commit != before {
		t.Fatal("committed with one voter of three and a learner")
	}
}

func TestOneChangeAtATime(t *testing.T) {
	c := newClusterWithSpares(t, 3, 2, 3)
	leader := c.elect(0)
	c.run(10)
	propose := func(change Change) error {
		_, _, err := leader.node.ProposeChange(change)
		return err
	}
	if err := propose(Change{AddLearner, "n3"}); err != nil {
		t.Fatal(err)
	}
	if err := propose(Change{AddLearner, "n4"}); !errors.Is(err, ErrChangePending) {
		t.Fatalf("second change while the first is uncommitted: %v", err)
	}
	c.peers["n3"].down = true
	c.collect(leader.node.config.ID)
	c.run(10)
	c.propose(leader, "a")
	c.run(10)
	if err := propose(Change{Promote, "n3"}); !errors.Is(err, ErrCatchingUp) {
		t.Fatalf("promoting a learner that is behind: %v", err)
	}
	for _, bad := range []Change{{Promote, "n4"}, {AddLearner, "n0"}, {Remove, "n4"}, {Remove, ""}} {
		if err := propose(bad); !errors.Is(err, ErrBadChange) {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

// Without this rule a change from an earlier term can still take effect after a
// later one, and the two differ by two voters.
func TestNewLeaderMustCommitBeforeChanging(t *testing.T) {
	c := newClusterWithSpares(t, 3, 1, 4)
	leader := c.elect(0)
	for _, id := range c.ids {
		c.side[id] = 1
	}
	c.side[leader.node.config.ID] = 0
	c.queue = nil
	node := leader.node
	node.commit = 0 // as if its first entry had not been acknowledged yet
	if _, _, err := node.ProposeChange(Change{AddLearner, "n3"}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("got %v", err)
	}
}

// TestRemovedServerDoesNotDisturb also covers one cut off and then reconnected:
// neither raises the term or unseats the leader.
func TestRemovedServerDoesNotDisturb(t *testing.T) {
	c := newCluster(t, 5, 5)
	leader := c.elect(0)
	c.run(10)
	var others []string
	for _, id := range c.ids {
		if id != leader.node.config.ID {
			others = append(others, id)
		}
	}
	removed, cut := others[0], others[1]
	c.side[removed] = 1 // so it never learns of its removal
	c.change(Remove, removed)
	c.side[cut] = 2
	term := leader.node.Term()
	c.run(300)
	clear(c.side)
	c.run(300)
	if leader.node.Role() != Leader || leader.node.Term() != term {
		t.Fatalf("leader disturbed: role %d, term %d was %d", leader.node.Role(), leader.node.Term(), term)
	}
	if got := c.peers[cut].node.Term(); got != term {
		t.Fatalf("the cut off server is in term %d, not %d", got, term)
	}
}

// One broken link: the follower cannot hear the leader, but the third server
// hears both, and must not help it take over.
func TestPreVoteIsRefusedWhileThereIsALeader(t *testing.T) {
	c := newCluster(t, 3, 8)
	leader := c.elect(0)
	c.run(10)
	id, term := leader.node.config.ID, leader.node.Term()
	other := c.ids[0]
	if other == id {
		other = c.ids[1]
	}
	c.cut[[2]string{id, other}], c.cut[[2]string{other, id}] = true, true
	c.run(300)
	if leader.node.Role() != Leader || leader.node.Term() != term {
		t.Fatalf("leader disturbed: role %d, term %d was %d", leader.node.Role(), leader.node.Term(), term)
	}
}

func TestLeaderThatRemovesItselfStepsDown(t *testing.T) {
	c := newCluster(t, 3, 9)
	old := c.elect(0)
	c.run(10)
	id := old.node.config.ID
	c.change(Remove, id)
	c.run(100)
	if old.node.Role() == Leader {
		t.Fatal("still leading a group it is not in")
	}
	if next := c.elect(0); next.node.config.ID == id || next.node.Members().Contains(id) {
		t.Fatalf("leader %s has members %v", next.node.config.ID, next.node.Members())
	}
}

func TestLeaderWithoutQuorumStepsDown(t *testing.T) {
	c := newCluster(t, 3, 6)
	old := c.elect(0)
	c.side[old.node.config.ID] = 1
	c.run(30)
	if old.node.Role() == Leader {
		t.Fatal("still leading, alone")
	}
}

// The leader removes itself, the entry reaches nobody, and it restarts. The
// other voter's log is shorter, so only the removed server can win.
func TestUncommittedSelfRemovalDoesNotStall(t *testing.T) {
	c := newCluster(t, 2, 7)
	leader := c.elect(0)
	c.run(10)
	id := leader.node.config.ID
	if _, _, err := leader.node.ProposeChange(Change{Remove, id}); err != nil {
		t.Fatal(err)
	}
	leader.node.Messages() // lost
	c.start(id)
	other := c.ids[0]
	if other == id {
		other = c.ids[1]
	}
	c.run(200)
	c.propose(c.elect(0), "a")
	c.run(20)
	c.wantVoters(other, other)
	if !slices.Equal(c.peers[other].applied, []string{"a"}) {
		t.Fatalf("applied %v", c.peers[other].applied)
	}
}

// TestChaosWithChanges is TestChaos while servers are being added and removed.
func TestChaosWithChanges(t *testing.T) {
	changed := 0
	for seed := range uint64(400) {
		c := newClusterWithSpares(t, 3, 3, seed)
		for step := range 120 {
			id := c.ids[c.rng.IntN(len(c.ids))]
			switch c.rng.IntN(10) {
			case 0:
				for _, id := range c.ids {
					c.side[id] = c.rng.IntN(2)
				}
			case 1:
				clear(c.side)
			case 2:
				c.peers[id].down = true
			case 3:
				if c.peers[id].down {
					c.start(id)
				}
			case 4:
				if !c.peers[id].down {
					c.compact(id)
				}
			case 5:
				c.loss = c.rng.Float64() * 0.3
			default: // ask every leader, including stale ones
				for _, at := range c.ids {
					p := c.peers[at]
					if p.down || p.node.Role() != Leader {
						continue
					}
					kind := ChangeType(1 + c.rng.IntN(3))
					if _, _, err := p.node.ProposeChange(Change{kind, id}); err == nil {
						changed++
					}
					c.collect(at)
				}
			}
			c.run(c.rng.IntN(12))
			for side := range 2 {
				if leader := c.leader(side); leader != nil {
					c.propose(leader, fmt.Sprintf("c%d-%d", step, side))
				}
			}
		}
		clear(c.side)
		c.loss = 0
		for _, id := range c.ids {
			if c.peers[id].down {
				c.start(id)
			}
		}
		c.run(200)
		leader := c.elect(0)
		c.propose(leader, "last")
		c.run(100)
		for _, id := range leader.node.Members().Voters {
			if !slices.Equal(c.peers[id].applied, c.committed) || c.committed[len(c.committed)-1] != "last" {
				t.Fatalf("seed %d: %s did not catch up", seed, id)
			}
		}
	}
	if changed < 2000 {
		t.Fatalf("only %d changes were accepted, too few to mean much", changed)
	}
	t.Logf("%d changes accepted", changed)
}
