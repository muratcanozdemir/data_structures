// Package poseidon is a hash made of field arithmetic, so that a STARK can
// prove it was computed. SHA-256 works on bits and would take tens of thousands
// of constraints; this takes a few hundred.
//
// It follows the design of Poseidon (Grassi, Khovratovich, Rechberger, Roy and
// Schofnegger) with constants of its own and every round a full one. It is not
// a standard instance and nobody has analysed it: use it for study.
package poseidon

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// ANCHOR: parameters

const (
	Width  = 12 // numbers in the state
	Rate   = 8  // of which are input; the rest start at zero and are never output
	Size   = 4  // numbers in a digest, 256 bits
	Rounds = 30
)

// Digest is a hash value.
type Digest [Size]stark.Elem

// constants are added before each round's S-box. They come from SHA-256, so
// that nobody could have chosen them to suit themselves.
var constants = func() (c [Rounds][Width]stark.Elem) {
	for r := range c {
		for i := range c[r] {
			sum := sha256.Sum256(fmt.Appendf(nil, "data_structures/poseidon %d %d", r, i))
			c[r][i] = stark.Elem(binary.BigEndian.Uint64(sum[:]) % stark.P)
		}
	}
	return c
}()

// mds mixes the state. It is a Cauchy matrix, 1/(i + Width + j), every square
// part of which is invertible: a change to k numbers changes at least
// Width-k+1 after mixing.
var mds = func() (m [Width][Width]stark.Elem) {
	for i := range m {
		for j := range m[i] {
			m[i][j] = stark.Elem(i + Width + j).Inv()
		}
	}
	return m
}()

// ANCHOR_END: parameters

// Constant is what is added to number i of the state in a round.
func Constant(round, i int) stark.Elem { return constants[round][i] }

// ANCHOR: round

// Round adds the constants, raises every number to the seventh power, which in
// this field can be undone and so loses nothing, and mixes. The constants are
// passed in so that a circuit can use the same function on any row.
func Round(state, constant []stark.Elem) (out [Width]stark.Elem) {
	var powered [Width]stark.Elem
	for i := range powered {
		x := state[i].Add(constant[i])
		cube := x.Mul(x).Mul(x)
		powered[i] = cube.Mul(cube).Mul(x)
	}
	for i := range out {
		for j, v := range powered {
			out[i] = out[i].Add(mds[i][j].Mul(v))
		}
	}
	return out
}

// Start is the state that hashes up to Rate numbers.
func Start(input ...stark.Elem) (state [Width]stark.Elem) {
	if len(input) > Rate {
		panic("poseidon: too much input")
	}
	copy(state[:], input)
	return state
}

// Permute runs every round.
func Permute(state [Width]stark.Elem) [Width]stark.Elem {
	for r := range Rounds {
		state = Round(state[:], constants[r][:])
	}
	return state
}

// Hash hashes up to Rate numbers. Inputs that differ only in trailing zeros
// hash alike, so callers must use inputs of one length.
func Hash(input ...stark.Elem) (d Digest) {
	out := Permute(Start(input...))
	copy(d[:], out[:])
	return d
}

// Pair hashes two digests into one, for Merkle trees.
func Pair(left, right Digest) Digest {
	return Hash(append(left[:], right[:]...)...)
}

// ANCHOR_END: round
