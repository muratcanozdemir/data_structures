package stark

import (
	"encoding/binary"

	"github.com/muratcanozdemir/data_structures/capstone/mlog"
	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// Proof is what the prover sends.
type Proof struct {
	Trace   mlog.Hash   `json:"trace"`  // commitment to the extended trace
	Layers  []mlog.Hash `json:"layers"` // commitments to FRI's layers
	Final   Elem        `json:"final"`  // the constant that FRI ends with
	Queries []Query     `json:"queries"`
}

// Query is what the prover opens at one place.
type Query struct {
	Rows  [4]Row `json:"rows"` // at x, -x, and one step on from each
	Pairs []Pair `json:"pairs"`
}

// Row opens one point of the trace: the columns, then the mask. The salt keeps
// the unopened rows from being guessed from their hashes.
type Row struct {
	Values []Elem      `json:"values"`
	Salt   []byte      `json:"salt"`
	Path   []mlog.Hash `json:"path"`
}

// Pair opens a FRI layer at y and -y, which share a leaf.
type Pair struct {
	Values [2]Elem     `json:"values"`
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
