package bls

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
)

// Share is one holder's part of a key.
type Share struct {
	ID  int // from 1
	Key SecretKey
}

// Partial is a holder's part of a signature.
type Partial struct {
	ID        int
	Signature Signature
}

// Group is what is public about a shared key.
type Group struct {
	Threshold int         // this many holders cannot sign; one more can
	Key       PublicKey   // what signatures verify under
	Holders   []PublicKey // of each holder's share, in order of ID
}

// ANCHOR: deal

// Deal is one party's contribution to a key: a random polynomial, committed to
// by its coefficients times g, and a point of it for each holder.
type Deal struct {
	Commitments []PublicKey
	Shares      []*big.Int // the i'th is for holder i+1, and for no one else
}

// NewDeal makes a contribution to a key of n holders.
func NewDeal(threshold, n int) (Deal, error) {
	if threshold < 0 || n <= threshold || n > 1000 {
		return Deal{}, fmt.Errorf("bls: cannot need %d of %d holders", threshold+1, n)
	}
	c := params()
	var d Deal
	coefficients := make([]*big.Int, threshold+1)
	for i := range coefficients {
		coefficients[i] = random()
		_, pk := keyOf(coefficients[i])
		d.Commitments = append(d.Commitments, pk)
	}
	for id := 1; id <= n; id++ {
		y := new(big.Int)
		for i := threshold; i >= 0; i-- {
			y.Mod(y.Mul(y, big.NewInt(int64(id))).Add(y, coefficients[i]), c.q)
		}
		d.Shares = append(d.Shares, y)
	}
	return d, nil
}

// at is the committed polynomial's value at id, times g.
func at(commitments []PublicKey, id int) point {
	c := params()
	var y point
	for _, commitment := range slices.Backward(commitments) {
		y = c.add(c.times(big.NewInt(int64(id)), y), commitment.p)
	}
	return y
}

// Check is what holder id does with a deal: see that its point is on the
// polynomial that everyone was shown the commitments of (Feldman, 1987).
func (d Deal) Check(id int) error {
	c := params()
	if id < 1 || id > len(d.Shares) || d.Shares[id-1] == nil || !c.times(d.Shares[id-1], c.g).equal(at(d.Commitments, id)) {
		return fmt.Errorf("bls: the share of holder %d does not match the commitments", id)
	}
	return nil
}

// ANCHOR_END: deal

// ANCHOR: generate

// Generate makes a shared key with no dealer who knows it: every holder deals,
// deals that fail anyone's check are thrown out, and the key is the sum of
// those left (Pedersen, 1991). Each holder's share is the sum of the points it
// was dealt, and the secret, the sum of all the constants, is never computed.
//
// It also returns which deals were thrown out.
func Generate(threshold int, deals []Deal) (Group, []Share, []int, error) {
	n := len(deals)
	if threshold < 0 || n <= threshold {
		return Group{}, nil, nil, fmt.Errorf("bls: cannot need %d of %d holders", threshold+1, n)
	}
	var good []Deal
	var rejected []int
	for i, d := range deals {
		ok := len(d.Commitments) == threshold+1 && len(d.Shares) == n
		for id := 1; ok && id <= n; id++ {
			ok = d.Check(id) == nil
		}
		if ok {
			good = append(good, d)
		} else {
			rejected = append(rejected, i+1)
		}
	}
	// With t or fewer deals, t holders could have made them all.
	if len(good) <= threshold {
		return Group{}, nil, rejected, errors.New("bls: too few honest deals")
	}
	c := params()
	commitments := make([]PublicKey, threshold+1)
	for _, d := range good {
		for i, commitment := range d.Commitments {
			commitments[i].p = c.add(commitments[i].p, commitment.p)
		}
	}
	group := Group{Threshold: threshold, Key: commitments[0]}
	var shares []Share
	for id := 1; id <= n; id++ {
		sum := new(big.Int)
		for _, d := range good {
			sum.Mod(sum.Add(sum, d.Shares[id-1]), c.q)
		}
		shares = append(shares, Share{id, SecretKey{sum}})
		group.Holders = append(group.Holders, PublicKey{at(commitments, id)})
	}
	return group, shares, rejected, nil
}

// ANCHOR_END: generate

// Sign is a holder's part of a signature.
func (s Share) Sign(message []byte) Partial { return Partial{s.ID, s.Key.Sign(message)} }

// VerifyPartial checks a holder's part, so that a bad one can be named.
func (g Group) VerifyPartial(message []byte, p Partial) error {
	if p.ID < 1 || p.ID > len(g.Holders) {
		return fmt.Errorf("bls: no holder %d", p.ID)
	}
	return Verify(g.Holders[p.ID-1], message, p.Signature)
}

// ANCHOR: combine

// Combine makes the group's signature from the parts of t+1 holders, ignoring
// any that do not verify. The parts are points of a polynomial "in the
// exponent": the weights that would recover the secret from its shares recover
// secret*H(m) from the partial signatures. Whichever holders take part, the
// signature is the same.
func (g Group) Combine(message []byte, parts []Partial) (Signature, error) {
	var good []Partial
	for _, p := range parts {
		if g.VerifyPartial(message, p) == nil && !slices.ContainsFunc(good, func(x Partial) bool { return x.ID == p.ID }) {
			good = append(good, p)
		}
	}
	if len(good) <= g.Threshold {
		return Signature{}, fmt.Errorf("bls: %d good parts, and %d are needed", len(good), g.Threshold+1)
	}
	good = good[:g.Threshold+1]
	c := params()
	var sum point
	for i, p := range good {
		// Lagrange's weight of this point, for the value at zero.
		top, bottom := big.NewInt(1), big.NewInt(1)
		for j, other := range good {
			if i != j {
				top.Mul(top, big.NewInt(int64(other.ID)))
				bottom.Mul(bottom, big.NewInt(int64(other.ID-p.ID)))
			}
		}
		weight := top.Mul(top, bottom.ModInverse(bottom.Mod(bottom, c.q), c.q))
		sum = c.add(sum, c.times(weight.Mod(weight, c.q), p.Signature.p))
	}
	return Signature{sum}, nil
}

// ANCHOR_END: combine
