package hotstuff

import "slices"

func (n *Node) fetch(m Message, hash Hash) {
	n.waiting = &m
	n.ask(m.From, hash, n.committedView())
}

// ask requests a block and those before it that are newer than view.
func (n *Node) ask(from string, hash Hash, view uint64) {
	n.outbox = append(n.outbox, Message{Type: Fetch, Epoch: n.epoch, From: n.config.ID, To: from,
		View: view, Hash: hash})
}

func (n *Node) onFetch(m Message) {
	if !n.known[m.From] {
		return
	}
	// One who has not come as far as the checkpoint may need blocks that are
	// gone, and is given the state in their place.
	if c := n.stable; c != nil && m.View < c.Block.View {
		n.outbox = append(n.outbox, Message{Type: Snapshot, Epoch: m.Epoch, From: n.config.ID, To: m.From,
			Checkpoint: c, Paths: n.state.Paths[:c.Block.Epoch]})
		return
	}
	var chain []Block
	for b := n.blocks[m.Hash]; b != nil && b.View > m.View; b = n.blocks[b.Justify.Block] {
		chain = append(chain, *b)
	}
	if len(chain) == 0 {
		return
	}
	slices.Reverse(chain)
	// The oldest first, so that they connect. The asker can come back for more.
	n.outbox = append(n.outbox, Message{Type: Chain, Epoch: m.Epoch, From: n.config.ID, To: m.From, Hash: m.Hash,
		Blocks: firstBlocks(chain)})
}

// firstBlocks is the start of chain that goes in one message.
func firstBlocks(chain []Block) []Block {
	size := 0
	for i, b := range chain {
		for _, c := range b.Commands {
			size += len(c)
		}
		if i == maxChain || (i > 0 && size > maxBytes) {
			return chain[:i]
		}
	}
	return chain
}

// onChain needs no signature from the sender: each block is checked against its
// certificate, and was asked for by its hash. Only a reply that brings
// something new leads to anything more, so that asking cannot go on for ever.
func (n *Node) onChain(m Message) {
	added, last, epoch := false, uint64(0), n.epoch
	for _, b := range m.Blocks {
		hash := b.Hash()
		if n.blocks[hash] != nil {
			continue
		}
		parent := n.blocks[b.Justify.Block]
		if b.Epoch != n.epoch || parent == nil || parent.View != b.Justify.View ||
			b.View <= parent.View || !n.validQC(b.Justify) {
			continue
		}
		n.add(hash, &b)
		n.certified(b.Justify)
		added, last = true, b.View
	}
	switch {
	case !added || n.epoch != epoch:
	case n.blocks[m.Hash] == nil: // there was too much for one reply
		n.ask(m.From, m.Hash, last)
	case n.waiting != nil:
		waiting := *n.waiting
		n.waiting = nil
		n.Step(waiting)
	}
}

func (n *Node) add(hash Hash, block *Block) {
	if n.blocks[hash] == nil {
		n.blocks[hash] = block
		n.unsaved, n.dirty = append(n.unsaved, *block), true
	}
}

// extends reports whether ancestor is the block or one of those before it.
func (n *Node) extends(block, ancestor Hash) bool {
	floor := n.blocks[ancestor].View
	for b := n.blocks[block]; b != nil && b.View >= floor; b = n.blocks[block] {
		if block == ancestor {
			return true
		}
		block = b.Justify.Block
	}
	return false
}
