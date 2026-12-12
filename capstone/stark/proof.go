package stark

import (
	"crypto/sha256"
	"encoding/binary"
	"math/bits"

	"github.com/muratcanozdemir/data_structures/capstone/mlog"
	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// Proof is what the prover sends.
type Proof struct {
	Trace   mlog.Hash   `json:"trace"`  // commitment to the extended trace
	Mask    mlog.Hash   `json:"mask"`   // commitment to the mask
	Extra   mlog.Hash   `json:"extra"`  // commitment to the extra columns, if any
	Layers  []mlog.Hash `json:"layers"` // commitments to FRI's layers
	Final   Ext         `json:"final"`  // the constant that FRI ends with
	Nonce   uint64      `json:"nonce"`  // the proof of work
	Queries []Query     `json:"queries"`
}

// Query is what the prover opens at one place.
type Query struct {
	Rows  [4]Row `json:"rows"`  // the trace at x, -x, and one step on from each
	Masks [2]Row `json:"masks"` // the mask at x and -x only
	Extra []Row  `json:"extra"` // the extra columns, where Rows are
	Pairs []Pair `json:"pairs"`
}

// Row opens one point of the trace, or of the mask. The salt keeps the
// unopened rows from being guessed from their hashes.
type Row struct {
	Values []Elem      `json:"values"`
	Salt   []byte      `json:"salt"`
	Path   []mlog.Hash `json:"path"`
}

// Pair opens a FRI layer at y and -y, which share a leaf.
type Pair struct {
	Values [2]Ext      `json:"values"`
	Path   []mlog.Hash `json:"path"`
}

const saltSize = 16

func leaf(salt []byte, values ...Elem) []byte {
	out := append([]byte(nil), salt...)
	for _, v := range values {
		out = binary.BigEndian.AppendUint64(out, uint64(v))
	}
	return out
}

// pairLeaf is the leaf of a FRI layer.
func pairLeaf(pair [2]Ext) []byte {
	return leaf(nil, pair[0].A, pair[0].B, pair[1].A, pair[1].B)
}

// ANCHOR: grinding

// worked says whether the nonce is a proof of work for this transcript. Each
// attempt a forger makes at luckier query positions costs 2^grindingBits
// hashes.
func worked(seed []byte, nonce uint64) bool {
	sum := sha256.Sum256(binary.BigEndian.AppendUint64(append([]byte(nil), seed...), nonce))
	return bits.LeadingZeros64(binary.BigEndian.Uint64(sum[:])) >= grindingBits
}

// ANCHOR_END: grinding

// positions are where the four rows of a query are, for a first-half index.
func (s sizes) positions(index int) [4]int {
	step := s.domain / s.length // one row of the trace, on the larger domain
	other := index + s.domain/2
	return [4]int{index, other, (index + step) % s.domain, (other + step) % s.domain}
}

// queryIndexes are drawn last, when the prover can no longer change anything.
func queryIndexes(t *transcript.Transcript, s sizes) []int {
	out := make([]int, queries)
	for i := range out {
		// The domain is a power of two, so the remainder is uniform.
		out[i] = int(binary.BigEndian.Uint64(t.Challenge("query", 8)) % uint64(s.domain/2))
	}
	return out
}
