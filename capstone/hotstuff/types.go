package hotstuff

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// Hash names a block.
type Hash [sha256.Size]byte

// QC, a quorum certificate, is the votes of a quorum for one block.
type QC struct {
	View       uint64
	Block      Hash
	Signatures map[string][]byte
}

// TC, a timeout certificate, is a quorum saying a view has gone on too long.
type TC struct {
	View       uint64
	Signatures map[string][]byte
}

// Block is what a leader proposes. Its parent is the block Justify certifies.
type Block struct {
	Epoch    uint64
	View     uint64
	Justify  QC
	Commands [][]byte
	Change   *Change // ends the epoch once the block commits
}

// Hash covers everything but the signatures in Justify, which are checked on
// their own and differ with whoever collected them.
func (b *Block) Hash() Hash {
	data := binary.BigEndian.AppendUint64(nil, b.Epoch)
	data = binary.BigEndian.AppendUint64(data, b.View)
	data = binary.BigEndian.AppendUint64(data, b.Justify.View)
	data = append(data, b.Justify.Block[:]...)
	for _, c := range b.Commands {
		data = binary.BigEndian.AppendUint64(data, uint64(len(c)))
		data = append(data, c...)
	}
	if b.Change != nil {
		data = append(append(data, b.Change.signed()...), b.Change.Signature...)
	}
	return sha256.Sum256(data)
}

// MessageType says what a message is.
type MessageType uint8

const (
	Proposal MessageType = iota + 1 // a leader's block
	Vote                            // sent to the next leader
	Timeout                         // sent to everyone
	Fetch                           // asks for a block and its ancestors
	Chain                           // answers Fetch
	Behind                          // says the sender is in an earlier epoch than the receiver
	Handover                        // gives the certificate that ended an epoch
	Attest                          // signs a checkpoint
	Snapshot                        // gives a checkpoint in place of blocks discarded
)

// Message is everything one replica says to another.
type Message struct {
	Type     MessageType
	From, To string
	Epoch    uint64 // the sender's; in Chain and Handover, the receiver's
	View     uint64 // of the vote or timeout, or the asker's last commit in Fetch
	Block    *Block // Proposal
	Hash     Hash   // the block voted for, asked for or led up to
	HighQC   *QC    // Timeout: the newest certificate the sender knows; Handover
	TC       *TC    // why the sender is in its view, if the last one timed out
	Blocks   []Block
	// Digest is of the state in an Attest.
	Digest     Hash
	Checkpoint *Checkpoint // Snapshot
	Paths      []Path      // Snapshot: how each epoch before it ended
	// Signature is the sender's, on a proposal, vote, timeout or checkpoint.
	Signature []byte
}

// Statement is what a replica signs: kind is "propose", "vote", "timeout" or
// "checkpoint".
// The kind keeps one statement from being passed off as another, and the epoch
// keeps one replica set's from counting in another.
func Statement(kind string, epoch, view uint64, block Hash) []byte {
	return fmt.Appendf(nil, "hotstuff/%s\n%d\n%d\n%x\n", kind, epoch, view, block)
}
