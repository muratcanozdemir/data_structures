package hotstuff

import (
	"crypto/ed25519"
	"testing"
)

// The safety rules, one at a time, against messages made by hand. Random faults
// rarely arrange the cases that matter here.

// block builds a proposal for view on top of the block justify certifies.
func (c *cluster) block(view uint64, justify QC, command string) *Block {
	return &Block{View: view, Justify: justify, Commands: [][]byte{[]byte(command)}}
}

// certify is the votes of the first three replicas.
func (c *cluster) certify(b *Block) QC {
	qc := QC{View: b.View, Block: b.Hash(), Signatures: map[string][]byte{}}
	for _, id := range c.ids[:3] {
		qc.Signatures[id] = ed25519.Sign(c.keys[id], Statement("vote", 0, qc.View, qc.Block))
	}
	return qc
}

// offer gives a replica a proposal from the view's leader, with a timeout
// certificate if the view does not follow the justified one. It reports whether
// the replica voted.
func (c *cluster) offer(n *Node, b *Block) bool {
	leader := n.Leader(b.View)
	m := Message{Type: Proposal, From: leader, Block: b,
		Signature: ed25519.Sign(c.keys[leader], Statement("propose", 0, b.View, b.Hash()))}
	if b.Justify.View+1 != b.View {
		gaveUp := b.View - 1 // the last view of the tenure before
		m.TC = &TC{View: gaveUp, Signatures: map[string][]byte{}}
		for _, id := range c.ids[:3] {
			m.TC.Signatures[id] = ed25519.Sign(c.keys[id], Statement("timeout", 0, gaveUp, Hash{}))
		}
	}
	before := n.state.Voted
	n.Step(m)
	voted := n.state.Voted > before
	for _, out := range n.Messages() {
		if out.Type == Vote && out.View == b.View && out.Hash != b.Hash() {
			c.t.Errorf("voted for another block in view %d", b.View)
		}
	}
	return voted
}

func (c *cluster) genesis() QC { return QC{Block: (&Block{}).Hash()} }

func TestOneVotePerView(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	if !c.offer(n, c.block(1, c.genesis(), "a")) {
		t.Fatal("did not vote for a good block")
	}
	m := c.block(1, c.genesis(), "b")
	n.Step(Message{Type: Proposal, From: "n1", Block: m,
		Signature: ed25519.Sign(c.keys["n1"], Statement("propose", 0, 1, m.Hash()))})
	for _, out := range n.Messages() {
		if out.Type == Vote {
			t.Error("voted twice in view 1")
		}
	}
}

func TestCommitNeedsThreeConsecutiveViews(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	one := c.block(1, c.genesis(), "a")
	two := c.block(2, c.certify(one), "b")
	three := c.block(3, c.certify(two), "c")
	four := c.block(4, c.certify(three), "d")
	for i, b := range []*Block{one, two, three} {
		c.offer(n, b)
		if got := n.Committed(); len(got) != 0 {
			t.Fatalf("committed %d blocks on seeing block %d", len(got), i+1)
		}
	}
	c.offer(n, four)
	if got := n.Committed(); len(got) != 1 || got[0].Hash() != one.Hash() {
		t.Fatalf("committed %d blocks, want the first", len(got))
	}

	// With a view missing in the middle, three certificates are not enough.
	n = c.nodes["n3"]
	one = c.block(1, c.genesis(), "a")
	two = c.block(2, c.certify(one), "b")
	later := c.block(4, c.certify(two), "c")
	last := c.block(5, c.certify(later), "d")
	for _, b := range []*Block{one, two, later, last} {
		c.offer(n, b)
	}
	if got := n.Committed(); len(got) != 0 {
		t.Errorf("committed %d blocks across a gap in views", len(got))
	}
}

func TestLock(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	one := c.block(1, c.genesis(), "a")
	two := c.block(2, c.certify(one), "b")
	three := c.block(3, c.certify(two), "c")
	for _, b := range []*Block{one, two, three} {
		c.offer(n, b)
	}
	// It is now locked on the first block. A later block that leaves that one
	// out, on the strength of nothing newer, gets no vote.
	if c.offer(n, c.block(4, c.genesis(), "fork")) {
		t.Error("voted against its lock")
	}
	if !c.offer(n, c.block(8, c.certify(two), "on")) {
		t.Error("did not vote for a block that keeps to the lock")
	}
}

func TestCertificateNeedsAQuorum(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	one := c.block(1, c.genesis(), "a")
	c.offer(n, one)
	thin := c.certify(one)
	delete(thin.Signatures, "n1")
	if c.offer(n, c.block(2, thin, "b")) {
		t.Error("accepted a certificate with two signatures of four")
	}
}

// A replica far behind a long run of blocks that never committed gets them in
// pieces, each going on from the last.
func TestCatchUpInPieces(t *testing.T) {
	c := newCluster(t, 4)
	holder, behind := c.nodes["n3"], c.nodes["n4"]
	justify, tip := c.genesis(), (*Block)(nil)
	for view := uint64(4); view <= 4*3*maxChain; view += 4 { // no two in a row
		tip = c.block(view, justify, "x")
		c.offer(holder, tip)
		justify = c.certify(tip)
	}
	c.offer(behind, tip)
	pending := []Message{{Type: Fetch, From: "n4", To: "n3", Hash: tip.Justify.Block}}
	for step := 0; len(pending) > 0 && step < 100; step++ {
		m := pending[0]
		to := c.nodes[m.To]
		to.Step(m)
		pending = pending[1:]
		for _, out := range to.Messages() {
			if out.Type == Fetch || out.Type == Chain {
				pending = append(pending, out)
			}
		}
	}
	if behind.blocks[tip.Hash()] == nil {
		t.Errorf("never caught up: holds %d of %d blocks", len(behind.blocks), len(holder.blocks))
	}
	if len(pending) > 0 {
		t.Error("still asking")
	}
}

// A message waits to be sent while the replica carries on, so it must not share
// anything with the replica that will change.
func TestQueuedTimeoutIsNotRewritten(t *testing.T) {
	c := newCluster(t, 4)
	n := c.nodes["n4"]
	n.giveUp(n.View())
	queued := n.Messages()
	one := c.block(1, c.genesis(), "a")
	c.offer(n, one)
	c.offer(n, c.block(2, c.certify(one), "b"))
	if n.state.High.View != 1 {
		t.Fatal("the replica did not move on")
	}
	for _, m := range queued {
		if m.HighQC.View != 0 {
			t.Errorf("the message to %s now carries a certificate for view %d", m.To, m.HighQC.View)
		}
	}
}
