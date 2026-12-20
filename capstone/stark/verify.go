package stark

import (
	"encoding/binary"
	"errors"

	"context"
	"github.com/muratcanozdemir/data_structures/capstone/mlog"
)

// ErrProof means a proof does not show what it claims to.
var ErrProof = errors.New("stark: proof does not verify")

// ANCHOR: verify

// Verify checks that the prover had a trace of this length satisfying the AIR.
// Its work grows with the square of the logarithm of the length.
func Verify(air AIR, length int, proof *Proof) (err error) {
	_, end := verifications.Trace(context.Background())
	defer end(&err)
	s, err := sizesFor(air, length)
	if err != nil {
		return err
	}
	if proof == nil || len(proof.Layers) != s.folds-1 || len(proof.Queries) != queries ||
		!reducedExt(proof.Final) {
		return ErrProof
	}

	// Replay the transcript, to get the challenges the prover got.
	t := begin(air, length)
	t.Append("trace", proof.Trace[:])
	t.Append("mask", proof.Mask[:])
	random := challenges(t, air)
	if air.Extra != nil {
		t.Append("extra", proof.Extra[:])
	} else if proof.Extra != (mlog.Hash{}) {
		return ErrProof
	}
	c := newComposition(t, air, s, random)
	var betas []Ext
	for fold := range s.folds {
		if fold > 0 {
			t.Append("layer", proof.Layers[fold-1][:])
		}
		betas = append(betas, challengeExt(t))
	}
	t.Append("final", leaf(nil, proof.Final.A, proof.Final.B))
	if !worked(t.Challenge("work", 32), proof.Nonce) {
		return ErrProof
	}
	t.Append("nonce", binary.BigEndian.AppendUint64(nil, proof.Nonce))

	for i, index := range queryIndexes(t, s) {
		if !verifyQuery(c, s, proof, &proof.Queries[i], betas, index) {
			return ErrProof
		}
	}
	return nil
}

// verifyQuery follows one point from the trace down to the final constant.
func verifyQuery(c *composition, s sizes, proof *Proof, q *Query, betas []Ext, index int) bool {
	want := 0
	if c.air.Extra != nil {
		want = len(q.Rows)
	}
	if len(q.Pairs) != s.folds-1 || len(q.Extra) != want {
		return false
	}
	positions := s.positions(index)
	for k, i := range positions {
		if !opens(q.Rows[k], c.air.Width, i, s, proof.Trace) {
			return false
		}
	}
	for k, i := range positions[:2] {
		if !opens(q.Masks[k], 2, i, s, proof.Mask) {
			return false
		}
	}
	var rows [4][]Elem // of both tables
	for k, i := range positions {
		rows[k] = q.Rows[k].Values
		if want > 0 {
			if !opens(q.Extra[k], c.air.Extra.Width, i, s, proof.Extra) {
				return false
			}
			rows[k] = append(append([]Elem(nil), rows[k]...), q.Extra[k].Values...)
		}
	}
	// The composition at x and -x is not committed: it follows from the trace.
	x := generator.Mul(rootOfUnity(s.domain).Exp(uint64(index)))
	var values [2]Ext
	for k, point := range [2]Elem{x, Elem(0).Sub(x)} {
		mask := Ext{q.Masks[k].Values[0], q.Masks[k].Values[1]}
		values[k] = c.at(c.pointAt(point), rows[k], rows[k+2], mask)
	}
	value := fold(values[0], values[1], x.Inv(), betas[0])

	// Each layer must hold what the one before folds into.
	position, size, offset := index, s.domain/2, generator.Mul(generator)
	for l, pair := range q.Pairs {
		half := size / 2
		side, place := position/half, position%half
		if !reducedExt(pair.Values[:]...) || pair.Values[side] != value ||
			!mlog.VerifyInclusion(mlog.LeafHash(pairLeaf(pair.Values)),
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

// opens checks one row against its commitment.
func opens(row Row, width, position int, s sizes, root mlog.Hash) bool {
	return len(row.Values) == width && len(row.Salt) == saltSize && reduced(row.Values...) &&
		mlog.VerifyInclusion(mlog.LeafHash(leaf(row.Salt, row.Values...)),
			uint64(position), uint64(s.domain), row.Path, root)
}

func reducedExt(values ...Ext) bool {
	for _, v := range values {
		if !reduced(v.A, v.B) {
			return false
		}
	}
	return true
}

func reduced(values ...Elem) bool {
	for _, v := range values {
		if v >= P {
			return false
		}
	}
	return true
}
