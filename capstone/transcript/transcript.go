// Package transcript makes interactive proofs non-interactive, by the
// Fiat-Shamir transform: the verifier's random challenges are replaced by a
// hash of everything said before them. Prover and verifier each keep a
// transcript, and get the same challenges only if they saw the same messages.
package transcript

import (
	"crypto/sha256"
	"encoding/binary"
)

// ANCHOR: transcript

// Transcript is a running hash of a conversation.
type Transcript struct{ state [sha256.Size]byte }

// New starts a transcript. The protocol's name keeps a proof made for one
// purpose from being accepted for another.
func New(protocol string) *Transcript {
	t := &Transcript{}
	t.Append("protocol", []byte(protocol))
	return t
}

// Append adds a message. The lengths are hashed too, so that no two different
// sequences of messages run together into the same bytes.
func (t *Transcript) Append(label string, data []byte) {
	h := sha256.New()
	h.Write(t.state[:])
	for _, part := range [][]byte{[]byte(label), data} {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(part))))
		h.Write(part)
	}
	h.Sum(t.state[:0])
}

// Challenge returns n bytes that depend on everything appended so far, and
// changes the state, so that the next challenge differs.
func (t *Transcript) Challenge(label string, n int) []byte {
	t.Append("challenge", []byte(label))
	var out []byte
	for i := uint64(0); len(out) < n; i++ {
		block := sha256.Sum256(binary.BigEndian.AppendUint64(t.state[:], i))
		out = append(out, block[:]...)
	}
	return out[:n]
}

// ANCHOR_END: transcript
