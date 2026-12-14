package hotstuff

import (
	"crypto/ed25519"
	"crypto/sha256"
	"testing"
)

var adminKey = ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))

// standby adds a replica that is in no set yet.
func (c *cluster) standby(id string) {
	seed := sha256.Sum256([]byte(id))
	c.ids = append(c.ids, id)
	c.keys[id] = ed25519.NewKeyFromSeed(seed[:])
	c.storage[id] = &MemoryStorage{}
	c.start(id)
}

func (c *cluster) change(epoch uint64, ids ...string) Change {
	members := map[string]Member{}
	for _, id := range ids {
		members[id] = Member{Key: c.keys[id].Public().(ed25519.PublicKey)}
	}
	return Change{Epoch: epoch, Members: members}.Sign(adminKey)
}

// reconfigure asks every running replica for a change, as an administrator does.
func (c *cluster) reconfigure(epoch uint64, ids ...string) {
	c.t.Helper()
	change := c.change(epoch, ids...)
	asked := 0
	for _, id := range c.ids {
		if n := c.nodes[id]; n != nil && n.Epoch() == epoch {
			if err := n.Reconfigure(change); err != nil {
				c.t.Fatal(err)
			}
			asked++
			c.collect(id)
		}
	}
	if asked == 0 {
		c.t.Fatalf("no replica is in epoch %d", epoch)
	}
}

func (c *cluster) inEpoch(epoch uint64, ids ...string) {
	c.t.Helper()
	for _, id := range ids {
		if got := c.nodes[id].Epoch(); got != epoch {
			c.t.Errorf("%s is in epoch %d, want %d", id, got, epoch)
		}
	}
}

// executedBy is agree for some of the replicas.
func (c *cluster) executedBy(ids []string, want ...string) {
	c.t.Helper()
	all := c.ids
	c.ids = ids
	c.agree(want...)
	c.ids = all
}

func TestReplaceAReplica(t *testing.T) {
	c := newCluster(t, 4)
	c.standby("n5")
	c.submit("a")
	c.run(10)
	if c.nodes["n5"].Member() || len(c.executed["n5"]) != 0 {
		t.Fatal("a standby took part")
	}
	c.reconfigure(0, "n1", "n2", "n3", "n5")
	c.run(100)
	c.inEpoch(1, "n1", "n2", "n3", "n4", "n5")
	if c.nodes["n4"].Member() || !c.nodes["n5"].Member() {
		t.Error("n5 should have taken n4's place")
	}
	// The new set needs the newcomer as soon as one of the others stops.
	delete(c.nodes, "n2")
	c.submit("b")
	c.run(300)
	c.executedBy([]string{"n1", "n3", "n5"}, "a", "b")
	// And it can do without the one that left.
	c.start("n2")
	delete(c.nodes, "n4")
	c.submit("c")
	c.run(300)
	c.executedBy([]string{"n1", "n2", "n3", "n5"}, "a", "b", "c")
}

// Nothing of the old set remains, and the new one has never run.
func TestReplaceEveryReplica(t *testing.T) {
	c := newCluster(t, 4)
	for _, id := range []string{"m1", "m2", "m3", "m4"} {
		c.standby(id)
	}
	c.submit("a")
	c.run(10)
	c.reconfigure(0, "m1", "m2", "m3", "m4")
	c.run(200)
	c.inEpoch(1, c.ids...)
	for _, id := range []string{"n1", "n2", "n3", "n4"} {
		delete(c.nodes, id)
	}
	c.submit("b")
	c.run(100)
	c.agree("a", "b")
}

// A replica that was away for two changes follows them one at a time, and one
// that restarts finds its way from its own disk.
func TestCatchUpAcrossEpochs(t *testing.T) {
	c := newCluster(t, 4)
	c.standby("n5")
	c.standby("n6")
	delete(c.nodes, "n6")
	c.submit("a")
	c.run(10)
	delete(c.nodes, "n3")
	c.reconfigure(0, "n1", "n2", "n3", "n4", "n5")
	c.run(300)
	c.submit("b")
	c.run(100)
	c.reconfigure(1, "n1", "n3", "n5", "n6")
	c.run(300)
	c.submit("c")
	c.start("n6")
	c.run(300)
	c.start("n3")
	c.run(600)
	c.inEpoch(2, c.ids...)
	// Those still in the set have everything; those that left, what came before.
	stayed, left := []string{"n1", "n3", "n5", "n6"}, []string{"n2", "n4"}
	c.executedBy(stayed, "a", "b", "c")
	c.executedBy(left, "a", "b")
	for _, id := range c.ids {
		c.start(id)
		c.collect(id)
	}
	c.inEpoch(2, c.ids...)
	c.executedBy(stayed, "a", "b", "c")
	c.submit("d")
	c.run(100)
	c.executedBy(stayed, "a", "b", "c", "d")
}

func TestReconfigureRefuses(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	good := c.change(0, c.ids...)
	later := c.change(1, c.ids...)
	small := c.change(0, "n1", "n2", "n3")
	forged := c.change(0, c.ids...)
	forged.Signature = good.Sign(c.keys["n1"]).Signature
	altered := c.change(0, c.ids...)
	altered.Members["n1"] = Member{Key: altered.Members["n1"].Key, Address: "elsewhere"}
	// One liar under two names would have two votes.
	twice := c.change(0, c.ids...)
	twice.Members["n5"] = twice.Members["n4"]
	twice = twice.Sign(adminKey)
	for name, bad := range map[string]Change{"a later epoch's": later, "too small": small,
		"forged": forged, "altered": altered, "with a key twice": twice} {
		if n.Reconfigure(bad) == nil {
			t.Errorf("accepted a change %s", name)
		}
		// Nor does a lying leader get a vote for a block that carries it.
		b := c.block(1, c.genesis(), "a")
		b.Change = &bad
		if c.offer(n, b) {
			t.Errorf("voted for a block carrying a change %s", name)
		}
	}
	if err := n.Reconfigure(good); err != nil {
		t.Error(err)
	}
}

// The block with the change is the last of its epoch, even when the blocks that
// commit it go further.
func TestNothingAfterTheChangeCounts(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	change := c.change(0, c.ids...)
	one := c.block(1, c.genesis(), "a")
	one.Change = &change
	two := c.block(2, c.certify(one), "after")
	// The first three in a row start at view 8: committing that block commits
	// the two before it.
	three := c.block(8, c.certify(two), "after")
	four := c.block(9, c.certify(three), "after")
	five := c.block(10, c.certify(four), "after")
	six := c.block(11, c.certify(five), "after")
	for _, b := range []*Block{one, two, three, four, five, six} {
		c.offer(n, b)
	}
	got := n.Committed()
	if len(got) != 1 || got[0].Hash() != one.Hash() || n.Epoch() != 1 || n.View() != 2 {
		t.Fatalf("committed %d blocks, epoch %d, view %d; want the change alone, 1, 2", len(got), n.Epoch(), n.View())
	}
}

// What the old set signed counts for nothing in the new one, though the two may
// be the very same replicas.
func TestOldSignaturesDoNotCarryOver(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	change := c.change(0, c.ids...)
	one := c.block(1, c.genesis(), "a")
	one.Change = &change
	two := c.block(2, c.certify(one), "b")
	three := c.block(3, c.certify(two), "c")
	four := c.block(4, c.certify(three), "d")
	for _, b := range []*Block{one, two, three, four} {
		c.offer(n, b)
	}
	if n.Epoch() != 1 {
		t.Fatal("the change did not commit")
	}
	base := QC{View: 1, Block: one.Hash()}
	next := &Block{Epoch: 1, View: 2, Justify: base}
	old := Message{Type: Proposal, Epoch: 1, From: "n1", Block: next,
		Signature: ed25519.Sign(c.keys["n1"], Statement("propose", 0, 2, next.Hash()))}
	n.Step(old)
	if n.blocks[next.Hash()] != nil {
		t.Error("took a proposal signed for the old epoch")
	}
	old.Signature = ed25519.Sign(c.keys["n1"], Statement("propose", 1, 2, next.Hash()))
	n.Step(old)
	if n.state.Voted != 2 {
		t.Fatal("did not vote for the new epoch's first block")
	}
	// Votes of the old epoch make no certificate in the new one.
	after := &Block{Epoch: 1, View: 3, Justify: c.certify(next)}
	n.Step(Message{Type: Proposal, Epoch: 1, From: "n1", Block: after,
		Signature: ed25519.Sign(c.keys["n1"], Statement("propose", 1, 3, after.Hash()))})
	if n.blocks[after.Hash()] != nil {
		t.Error("took a certificate signed for the old epoch")
	}
}
