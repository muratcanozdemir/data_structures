package hotstuff

import "crypto/ed25519"

func (n *Node) sign(kind string, view uint64, block Hash) []byte {
	return ed25519.Sign(n.config.Key, Statement(kind, n.epoch, view, block))
}

func (n *Node) signedBy(id, kind string, view uint64, block Hash, signature []byte) bool {
	key, ok := n.replicas[id]
	return ok && ed25519.Verify(key, Statement(kind, n.epoch, view, block), signature)
}

func (n *Node) quorumSigned(signatures map[string][]byte, kind string, view uint64, block Hash) bool {
	return signed(n.replicas, signatures, kind, n.epoch, view, block)
}

// signed reports whether a quorum of the replicas holding keys signed.
func signed(keys map[string]ed25519.PublicKey, signatures map[string][]byte, kind string, epoch, view uint64, block Hash) bool {
	valid := 0
	for id, signature := range signatures {
		if key, ok := keys[id]; ok && ed25519.Verify(key, Statement(kind, epoch, view, block), signature) {
			valid++
		}
	}
	return valid >= len(keys)-(len(keys)-1)/3
}

func (n *Node) validQC(qc QC) bool {
	// The block an epoch builds on was committed by the set before, and needs
	// no certificate from this one.
	if qc.Block == n.base {
		return qc.View == n.blocks[n.base].View
	}
	return n.quorumSigned(qc.Signatures, "vote", qc.View, qc.Block)
}

func (n *Node) validTC(tc *TC) bool {
	return n.quorumSigned(tc.Signatures, "timeout", tc.View, Hash{})
}
