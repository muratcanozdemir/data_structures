package stark

import (
	"errors"

	"github.com/muratcanozdemir/data_structures/capstone/mlog"
)

// ErrProof means a proof does not show what it claims to.
var ErrProof = errors.New("stark: proof does not verify")

// ANCHOR: verify

// Verify checks that the prover had a trace of this length satisfying the AIR.
// Its work grows with the square of the logarithm of the length.
func Verify(air AIR, length int, proof *Proof) error {
	s, err := sizesFor(air, length)
	if err != nil {
		return err
	}
	if proof == nil || len(proof.Layers) != s.folds-1 || len(proof.Queries) != queries || proof.Final >= P {
		return ErrProof
	}

	// Replay the transcript, to get the challenges the prover got.
	t := begin(air, length)
	t.Append("trace", proof.Trace[:])
	c := newComposition(t, air, s)
	var betas []Elem
	for fold := range s.folds {
		if fold > 0 {
			t.Append("layer", proof.Layers[fold-1][:])
		}
		betas = append(betas, challengeElem(t))
	}
	t.Append("final", leaf(nil, proof.Final))

	for i, index := range queryIndexes(t, s) {
		if !verifyQuery(c, s, proof, &proof.Queries[i], betas, index) {
			return ErrProof
		}
	}
	return nil
}

// verifyQuery follows one point from the trace down to the final constant.
func verifyQuery(c *composition, s sizes, proof *Proof, q *Query, betas []Elem, index int) bool {
	if len(q.Pairs) != s.folds-1 {
		return false
	}
	for k, i := range s.positions(index) {
		row := q.Rows[k]
		if len(row.Values) != c.air.Width+1 || len(row.Salt) != saltSize || !reduced(row.Values...) ||
			!mlog.VerifyInclusion(mlog.LeafHash(leaf(row.Salt, row.Values...)),
				uint64(i), uint64(s.domain), row.Path, proof.Trace) {
			return false
		}
	}
	// The composition at x and -x is not committed: it follows from the trace.
	width := c.air.Width
	x := generator.Mul(rootOfUnity(s.domain).Exp(uint64(index)))
	var values [2]Elem
	for k, point := range [2]Elem{x, Elem(0).Sub(x)} {
		row, next := q.Rows[k].Values, q.Rows[k+2].Values
		values[k] = c.at(c.pointAt(point), row[:width], next[:width], row[width])
	}
	value := fold(values[0], values[1], x.Inv(), betas[0])

	// Each layer must hold what the one before folds into.
	position, size, offset := index, s.domain/2, generator.Mul(generator)
	for l, pair := range q.Pairs {
		half := size / 2
		side, place := position/half, position%half
		if !reduced(pair.Values[:]...) || pair.Values[side] != value ||
			!mlog.VerifyInclusion(mlog.LeafHash(leaf(nil, pair.Values[:]...)),
				uint64(place), uint64(half), pair.Path, proof.Layers[l]) {
			return false
		}
		y := offset.Mul(rootOfUnity(size).Exp(uint64(place)))
		value = fold(pair.Values[0], pair.Values[1], y.Inv(), betas[l+1])
		position, size, offset = place, half, offset.Mul(offset)
	}
	return value == proof.Final
}

// ANCHOR_END: verify

func reduced(values ...Elem) bool {
	for _, v := range values {
		if v >= P {
			return false
		}
	}
	return true
}
