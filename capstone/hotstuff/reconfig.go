package hotstuff

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// The replica set changes by epochs. One set orders blocks until it commits a
// block carrying a Change. That block is the last of its epoch, and the new set
// builds on it. Every block and signature names its epoch, so nothing one set
// signs can pass for the work of another, and the two need not overlap.

// minReplicas is the fewest that can outvote a liar.
const minReplicas = 4

// Member is a replica in a new set.
type Member struct {
	Key     ed25519.PublicKey `json:"key"`
	Address string            `json:"address,omitempty"` // for the caller; not used here
}

// Change replaces the replica set of one epoch. It names the whole new set, and
// must be signed by the administrator: otherwise a lying leader could vote the
// honest replicas out.
type Change struct {
	Epoch     uint64            `json:"epoch"` // the one it ends
	Members   map[string]Member `json:"members"`
	Signature []byte            `json:"signature"`
}

func (c *Change) signed() []byte {
	data := fmt.Appendf(nil, "hotstuff/change\n%d\n", c.Epoch)
	for _, id := range slices.Sorted(maps.Keys(c.Members)) {
		data = fmt.Appendf(data, "%q %x %q\n", id, c.Members[id].Key, c.Members[id].Address)
	}
	return data
}

// Sign signs the change with the administrator's key.
func (c Change) Sign(key ed25519.PrivateKey) Change {
	c.Signature = ed25519.Sign(key, c.signed())
	return c
}

// Verify checks that the administrator issued the change and that the set it
// names can do its job: enough replicas, no two sharing a key.
func (c *Change) Verify(admin ed25519.PublicKey) error {
	if len(admin) != ed25519.PublicKeySize {
		return errors.New("the replica set is fixed: there is no administrator")
	}
	if len(c.Members) < minReplicas {
		return fmt.Errorf("a set needs at least %d replicas", minReplicas)
	}
	keys := map[string]bool{}
	for id, m := range c.Members {
		if id == "" || len(m.Key) != ed25519.PublicKeySize || keys[string(m.Key)] {
			return fmt.Errorf("replica %q needs a name and a key of its own", id)
		}
		keys[string(m.Key)] = true
	}
	if !ed25519.Verify(admin, c.signed(), c.Signature) {
		return errors.New("not signed by the administrator")
	}
	return nil
}

// Epoch returns how many times the replica set has changed.
func (n *Node) Epoch() uint64 { return n.epoch }

// Member reports whether this replica has a say in the current epoch.
func (n *Node) Member() bool {
	_, ok := n.replicas[n.config.ID]
	return ok
}

// Reconfigure queues a change to the replica set, to be proposed when this
// replica leads. Like a command, it must be given to every replica.
func (n *Node) Reconfigure(change Change) error {
	if change.Epoch != n.epoch {
		return fmt.Errorf("the change ends epoch %d, but this is epoch %d", change.Epoch, n.epoch)
	}
	if err := change.Verify(n.config.Admin); err != nil {
		return err
	}
	n.change = &change
	n.propose()
	return nil
}

// adopt makes the replica set named in a committed block the current one.
func (n *Node) adopt(block *Block) {
	n.epoch++
	n.base = block.Hash()
	replicas := map[string]ed25519.PublicKey{}
	for id, m := range block.Change.Members {
		replicas[id], n.known[id] = m.Key, true
	}
	n.replicas = replicas
	n.ids = slices.Sorted(maps.Keys(replicas))
	n.faults = (len(n.ids) - 1) / 3
	n.changes = append(n.changes, *block.Change)
}

// Changes returns the changes committed so far, oldest first.
func (n *Node) Changes() []Change { return slices.Clone(n.changes) }

// ANCHOR: handover

// handover starts the epoch that follows block, which has just committed on the
// strength of proof. Everything here follows from the block alone, so replicas
// that commit it at different times start alike. What was built on it in the
// old epoch is dropped; its commands are still queued and are proposed again.
func (n *Node) handover(block *Block, proof QC) {
	n.adopt(block)
	n.state.Proofs = append(slices.Clip(n.state.Proofs), proof)
	if path := n.path(n.base, proof.Block); path != nil && uint64(len(n.state.Paths)) == n.epoch-1 {
		n.state.Paths = append(slices.Clip(n.state.Paths), Path{path, proof})
	}
	n.waiting = nil
	n.startEpoch(block)
}

// startEpoch sets the replica to build on the block that ended the last one.
func (n *Node) startEpoch(block *Block) {
	first := QC{View: block.View, Block: n.base}
	n.state.View, n.state.Voted = block.View+1, block.View
	n.state.Locked, n.state.High = first, first
	n.dirty = true

	n.tc, n.change = nil, nil
	n.proposed, n.timedOut, n.failures, n.elapsed = 0, 0, 0, 0
	clear(n.votes)
	clear(n.timeouts)
}

// otherEpoch deals with a replica that is in another epoch. One that is behind
// is given the certificate that ended its epoch, which it can check with the
// keys it has: it commits the change like any block, fetching what it lacks. If
// this replica is the one behind, it says so, and is answered the same way.
func (n *Node) otherEpoch(m Message) {
	if m.Type == Handover || m.Type == Chain {
		return // answers are not answered
	}
	reply := Message{Type: Behind, From: n.config.ID, To: m.From, Epoch: n.epoch}
	if m.Epoch < n.epoch {
		reply.Type, reply.Epoch, reply.HighQC = Handover, m.Epoch, &n.state.Proofs[m.Epoch]
	}
	n.outbox = append(n.outbox, reply)
}

// ANCHOR_END: handover
