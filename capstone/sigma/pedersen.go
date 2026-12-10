package sigma

import "math/big"

// ANCHOR: commit

// Opening is what a commitment hides: the value, and the random blinding that
// hides it.
type Opening struct {
	Value    uint64
	Blinding *big.Int
}

// Commit locks in a value without revealing it.
func Commit(value uint64) (*big.Int, Opening) {
	o := Opening{value, randomScalar()}
	return o.Commitment(), o
}

// Commitment is g^value * h^blinding. Every commitment could hold any value,
// for some blinding, so it says nothing about the value. Opening it as another
// value would take the logarithm of h, which nobody knows.
//
// Multiplying two commitments commits to the sum of their values.
func (o Opening) Commitment() *big.Int {
	return mul(exp(g, new(big.Int).SetUint64(o.Value)), exp(h, o.Blinding))
}

// ANCHOR_END: commit
