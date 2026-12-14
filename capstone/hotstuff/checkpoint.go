package hotstuff

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
)

// A replica would otherwise keep every block for ever. Instead, now and then,
// each signs the state the application is in after a certain block. A quorum's
// signatures make a checkpoint: what came before may be discarded, and a replica
// that needs it is given the state instead, which it can trust without trusting
// whoever sent it.

// recent is how many checkpoints not yet settled are remembered, of this
// replica's and of each other's.
const recent = 4

// Checkpoint is a committed block, the state of the application after it, and a
// quorum's word for both.
type Checkpoint struct {
	Block      Block
	QC         QC // certifies Block, for others to build on
	State      []byte
	Signatures map[string][]byte
}

// Path shows that a change of replicas committed: the block that carries it and
// those built on it, up to the one whose certificate committed it.
type Path struct {
	Blocks []Block
	QC     QC
}

// attested is what a replica signs of a checkpoint.
func attested(block, digest Hash) Hash {
	return sha256.Sum256(append(append([]byte{}, block[:]...), digest[:]...))
}

// Due reports whether the state after block, one that Committed returned, is to
// be checkpointed: the first block in every CheckpointEvery views is. All
// replicas pick the same ones.
func (n *Node) Due(block Block) bool {
	every := n.config.CheckpointEvery
	// Without the proof of every change so far, a checkpoint could not be
	// checked by one who starts from the first set.
	return every > 0 && block.Change == nil && block.Epoch == n.epoch && block.View/every > block.Justify.View/every &&
		(n.stable == nil || block.View > n.stable.Block.View) && uint64(len(n.state.Paths)) == n.epoch
}

// Checkpoint takes the application's state after a block for which Due was
// true, and tells the others. It is the same bytes on every honest replica.
func (n *Node) Checkpoint(block Block, state []byte) {
	if n.failed || !n.Member() || !n.Due(block) {
		return
	}
	hash := block.Hash()
	qc := n.certificate(hash)
	if qc == nil {
		return
	}
	n.pending = append(n.pending, &Checkpoint{Block: block, QC: *qc, State: state})
	n.pending = n.pending[max(0, len(n.pending)-recent):]
	n.attest(n.pending[len(n.pending)-1])
	n.settle()
}

// certificate returns one held for the block.
func (n *Node) certificate(hash Hash) *QC {
	if n.state.High.Block == hash {
		return &n.state.High
	}
	// The oldest block that carries one, so that the choice does not depend on
	// the order of the map.
	var found *Block
	for _, b := range n.blocks {
		if b.Justify.Block == hash && (found == nil || b.View < found.View) && n.validQC(b.Justify) {
			found = b
		}
	}
	if found == nil {
		return nil
	}
	return &found.Justify
}

// attest signs a checkpoint and sends the signature to all.
func (n *Node) attest(c *Checkpoint) {
	hash, digest := c.Block.Hash(), Hash(sha256.Sum256(c.State))
	n.broadcast(Message{Type: Attest, Epoch: n.epoch, View: c.Block.View, Hash: hash, Digest: digest,
		Signature: n.sign("checkpoint", c.Block.View, attested(hash, digest))})
}

func (n *Node) onAttest(m Message) {
	if !n.signedBy(m.From, "checkpoint", m.View, attested(m.Hash, m.Digest), m.Signature) {
		return
	}
	if n.attests[m.From] == nil {
		n.attests[m.From] = map[uint64]Message{}
	}
	n.attests[m.From][m.View] = m
	// Only the newest few, so that a liar cannot fill the memory.
	for len(n.attests[m.From]) > recent {
		delete(n.attests[m.From], slices.Min(slices.Collect(maps.Keys(n.attests[m.From]))))
	}
	n.settle()
}

// settle makes the newest of this replica's checkpoints that a quorum agrees on
// the stable one.
func (n *Node) settle() {
	for _, c := range slices.Backward(n.pending) {
		if c.Block.Epoch != n.epoch {
			continue
		}
		hash, digest := c.Block.Hash(), Hash(sha256.Sum256(c.State))
		signatures := map[string][]byte{n.config.ID: n.sign("checkpoint", c.Block.View, attested(hash, digest))}
		for from, views := range n.attests {
			if m, ok := views[c.Block.View]; ok && m.Epoch == n.epoch && m.Hash == hash && m.Digest == digest {
				signatures[from] = m.Signature
			}
		}
		if len(signatures) < n.Quorum() {
			continue
		}
		c.Signatures = signatures
		n.compact(c)
		return
	}
}

// compact keeps c in place of everything before it.
func (n *Node) compact(c *Checkpoint) {
	n.stable = c
	n.pending = slices.DeleteFunc(n.pending, func(p *Checkpoint) bool { return p.Block.View <= c.Block.View })
	// The block the epoch builds on stays: certificates may name it.
	maps.DeleteFunc(n.blocks, func(hash Hash, b *Block) bool { return b.View < c.Block.View && hash != n.base })
	var blocks []Block
	for _, b := range n.blocks {
		blocks = append(blocks, *b)
	}
	// The same order every time, so that the same run writes the same bytes.
	slices.SortFunc(blocks, func(a, b Block) int {
		x, y := a.Hash(), b.Hash()
		return cmp.Or(cmp.Compare(a.View, b.View), bytes.Compare(x[:], y[:]))
	})
	if err := n.config.Storage.Compact(n.state, *c, blocks); err != nil {
		if n.config.Fatal == nil {
			panic(fmt.Sprintf("hotstuff %s: storage failed: %v", n.config.ID, err))
		}
		n.failed = true
		n.config.Fatal(err)
		return
	}
	n.unsaved, n.dirty = nil, false
}

// Restored returns, once, the state the application is to take up in place of
// its own, if this replica has restarted from a checkpoint or been given one.
// The blocks that Committed then returns follow on from it.
func (n *Node) Restored() ([]byte, bool) {
	if n.failed || n.restore == nil {
		return nil, false
	}
	state := n.restore.State
	n.restore = nil
	return state, true
}

// ANCHOR: install

// install adopts a checkpoint that is ahead of this replica, after checking it
// with no more than the keys it already has and the administrator's.
func (n *Node) install(c *Checkpoint, paths []Path) {
	if c.Block.View <= n.committedView() || c.Block.Epoch < n.epoch || uint64(len(paths)) < c.Block.Epoch {
		return
	}
	// Each change since this replica's epoch must have committed, under the
	// keys that the one before it named.
	keys := n.replicas
	for epoch := n.epoch; epoch < c.Block.Epoch; epoch++ {
		path := paths[epoch]
		if !n.committedChange(path, epoch, keys) {
			return
		}
		keys = map[string]ed25519.PublicKey{}
		for id, m := range path.Blocks[0].Change.Members {
			keys[id] = m.Key
		}
	}
	hash, digest := c.Block.Hash(), Hash(sha256.Sum256(c.State))
	epoch := c.Block.Epoch
	if c.QC.Block != hash || c.QC.View != c.Block.View ||
		!signed(keys, c.QC.Signatures, "vote", epoch, c.QC.View, hash) ||
		!signed(keys, c.Signatures, "checkpoint", epoch, c.Block.View, attested(hash, digest)) {
		return
	}

	for n.epoch < epoch {
		path := paths[n.epoch]
		change := path.Blocks[0]
		n.blocks[change.Hash()] = &change
		n.state.Paths = append(slices.Clip(n.state.Paths), path)
		n.state.Proofs = append(slices.Clip(n.state.Proofs), path.QC)
		n.adopt(&change)
		n.startEpoch(&change)
	}
	block := c.Block
	n.blocks[hash] = &block
	n.state.Committed = hash
	if c.QC.View > n.state.Locked.View {
		n.state.Locked = c.QC
	}
	if c.QC.View > n.state.High.View {
		n.state.High = c.QC
	}
	n.decided, n.restore = nil, c
	n.enter(c.QC.View+1, nil)
	n.compact(c)
}

// ANCHOR_END: install

// committedChange checks a path made by the set of the given epoch: that its
// blocks are linked, and end in three with consecutive views, the last of them
// certified. That is what commits the first of the three and all before it.
func (n *Node) committedChange(path Path, epoch uint64, keys map[string]ed25519.PublicKey) bool {
	blocks := path.Blocks
	if len(blocks) < 3 || blocks[0].Change == nil || blocks[0].Change.Epoch != epoch ||
		blocks[0].Change.Verify(n.config.Admin) != nil {
		return false
	}
	for i, b := range blocks {
		if b.Epoch != epoch || i > 0 && (b.Justify.Block != blocks[i-1].Hash() || b.Justify.View != blocks[i-1].View) {
			return false
		}
	}
	first, second, last := blocks[len(blocks)-3], blocks[len(blocks)-2], blocks[len(blocks)-1]
	return second.View == first.View+1 && last.View == second.View+1 &&
		path.QC.Block == last.Hash() && path.QC.View == last.View &&
		signed(keys, path.QC.Signatures, "vote", epoch, last.View, path.QC.Block)
}

// path returns the blocks from the one at from to the one at to.
func (n *Node) path(from, to Hash) []Block {
	var blocks []Block
	for hash := to; ; {
		b := n.blocks[hash]
		if b == nil {
			return nil
		}
		blocks = append(blocks, *b)
		if hash == from {
			slices.Reverse(blocks)
			return blocks
		}
		hash = b.Justify.Block
	}
}
