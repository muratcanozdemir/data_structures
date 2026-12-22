package bls

import (
	"errors"
	"math/big"
	"math/rand/v2"
	"testing"
)

func TestParameters(t *testing.T) {
	c := params()
	if c.p.BitLen() < 500 || c.q.BitLen() != 160 || c.p.Bit(0) != 1 || c.p.Bit(1) != 1 {
		t.Fatal(c.p.BitLen(), c.q.BitLen())
	}
	// p+1 = h*q.
	if new(big.Int).Mul(c.h, c.q).Cmp(new(big.Int).Add(c.p, big.NewInt(1))) != 0 {
		t.Fatal("the curve's order")
	}
	if !c.valid(c.g) || !c.times(c.q, c.g).zero() {
		t.Fatal("the generator")
	}
}

func TestGroupLaw(t *testing.T) {
	c := params()
	for range 10 {
		a, b := random(), random()
		A, B := c.times(a, c.g), c.times(b, c.g)
		sum := c.times(new(big.Int).Add(a, b), c.g)
		if !c.add(A, B).equal(sum) || !c.add(B, A).equal(sum) {
			t.Fatal("aG + bG")
		}
		if !c.add(A, c.neg(A)).zero() || !c.add(A, point{}).equal(A) || !c.add(A, A).equal(c.times(big.NewInt(2), A)) {
			t.Fatal("identity, inverse or double")
		}
	}
	if !c.neg(point{}).zero() {
		t.Fatal("minus zero")
	}
}

// The property everything rests on: e(aP, bQ) = e(P, Q)^(ab), and not 1.
func TestBilinear(t *testing.T) {
	c := params()
	base := c.pair(c.g, c.g)
	if base.equal(one()) || !c.power(base, c.q).equal(one()) {
		t.Fatal("e(g, g) is not of order q")
	}
	P, Q := c.hash("test", []byte("P")), c.hash("test", []byte("Q"))
	e := c.pair(P, Q)
	if !c.pair(Q, P).equal(e) {
		t.Error("not symmetric")
	}
	for range 8 {
		a, b := random(), random()
		got := c.pair(c.times(a, P), c.times(b, Q))
		if !got.equal(c.power(e, new(big.Int).Mul(a, b))) {
			t.Fatalf("a %v b %v", a, b)
		}
	}
	if !c.pair(point{}, Q).equal(one()) || !c.pair(P, point{}).equal(one()) {
		t.Error("e(0, Q)")
	}
}

func TestSign(t *testing.T) {
	sk, pk := NewKey()
	_, other := NewKey()
	message := []byte("pay 10 to Ada")
	sig := sk.Sign(message)
	if err := Verify(pk, message, sig); err != nil {
		t.Fatal(err)
	}
	if !sig.Equal(sk.Sign(message)) {
		t.Error("two signatures of one message")
	}
	c := params()
	// A point on the curve that is not in the group of order q.
	var stray point
	for x := int64(2); stray.zero(); x++ {
		square := c.mod(big.NewInt(x*x*x + x))
		y := new(big.Int).ModSqrt(square, c.p)
		if y != nil && !c.times(c.q, point{big.NewInt(x), y}).zero() {
			stray = point{big.NewInt(x), y}
		}
	}
	for name, err := range map[string]error{
		"another message": Verify(pk, []byte("pay 99 to Ada"), sig),
		"another key":     Verify(other, message, sig),
		"no signature":    Verify(pk, message, Signature{}),
		"no key":          Verify(PublicKey{}, message, sig),
		"off the curve":   Verify(pk, message, Signature{point{big.NewInt(1), big.NewInt(1)}}),
		"out of group":    Verify(pk, message, Signature{stray}),
		"changed":         Verify(pk, message, Signature{c.add(sig.p, c.g)}),
	} {
		if !errors.Is(err, ErrSignature) {
			t.Error(name, err)
		}
	}
}

func TestAggregate(t *testing.T) {
	var pks []PublicKey
	var msgs [][]byte
	var sigs, sameSigs []Signature
	for i := range 4 {
		sk, pk := NewKey()
		if err := VerifyPossession(pk, sk.ProvePossession()); err != nil {
			t.Fatal(err)
		}
		m := []byte{byte(i)}
		pks, msgs = append(pks, pk), append(msgs, m)
		sigs, sameSigs = append(sigs, sk.Sign(m)), append(sameSigs, sk.Sign([]byte("block 7")))
	}
	all := Aggregate(sigs...)
	if err := VerifyAggregate(pks, msgs, all); err != nil {
		t.Fatal(err)
	}
	if err := Verify(Combined(pks...), []byte("block 7"), Aggregate(sameSigs...)); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"one missing":      VerifyAggregate(pks, msgs, Aggregate(sigs[1:]...)),
		"messages swapped": VerifyAggregate(pks, [][]byte{msgs[1], msgs[0], msgs[2], msgs[3]}, all),
		"a bad key":        VerifyAggregate([]PublicKey{{}}, msgs[:1], all),
		"nothing":          VerifyAggregate(nil, nil, all),
		"of none":          Verify(Combined(), []byte("x"), Aggregate()),
	} {
		if err == nil {
			t.Error(name)
		}
	}
}

// The rogue key: an attacker publishes xG - victim, and can then "show" that the
// two of them signed, alone. Proof of possession stops it, since the attacker
// does not know the secret of that key.
func TestRogueKey(t *testing.T) {
	c := params()
	_, victim := NewKey()
	x, xg := NewKey()
	rogue := PublicKey{c.add(xg.p, c.neg(victim.p))}
	message := []byte("the victim agrees")
	if err := Verify(Combined(victim, rogue), message, x.Sign(message)); err != nil {
		t.Fatal("the attack should work without the check:", err)
	}
	proof := Signature{c.times(x.k, c.hash(possession, encode(rogue.p)))}
	if VerifyPossession(rogue, proof) == nil {
		t.Error("possession of a rogue key was accepted")
	}
}

func deals(t *testing.T, threshold, n int) []Deal {
	t.Helper()
	var out []Deal
	for range n {
		d, err := NewDeal(threshold, n)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func TestThreshold(t *testing.T) {
	const threshold, n = 2, 5
	ds := deals(t, threshold, n)
	// Dealer 2 gives holder 4 a wrong share, and dealer 5 commits to less.
	ds[1].Shares[3] = new(big.Int).Add(ds[1].Shares[3], big.NewInt(1))
	ds[4].Commitments = ds[4].Commitments[:2]
	group, shares, rejected, err := Generate(threshold, ds)
	if err != nil || len(rejected) != 2 || rejected[0] != 2 || rejected[1] != 5 {
		t.Fatal(rejected, err)
	}
	message := []byte("release the funds")
	var parts []Partial
	for _, s := range shares {
		p := s.Sign(message)
		if err := group.VerifyPartial(message, p); err != nil {
			t.Fatal(s.ID, err)
		}
		parts = append(parts, p)
	}
	rng := rand.New(rand.NewPCG(1, 1))
	var first Signature
	for trial := range 5 {
		rng.Shuffle(n, func(i, j int) { parts[i], parts[j] = parts[j], parts[i] })
		sig, err := group.Combine(message, parts[:threshold+1])
		if err != nil || Verify(group.Key, message, sig) != nil {
			t.Fatal(err)
		}
		if trial > 0 && !sig.Equal(first) {
			t.Fatal("different holders, different signature")
		}
		first = sig
	}
	// t parts are not enough, however they are repeated or padded with bad ones.
	bad := Partial{parts[2].ID, parts[3].Signature}
	stranger := Partial{9, parts[2].Signature}
	if _, err := group.Combine(message, []Partial{parts[0], parts[1], parts[0], bad, stranger}); err == nil {
		t.Error("two holders signed for three")
	}
	// And interpolating them as if the threshold were lower gives no signature.
	low := group
	low.Threshold = threshold - 1
	if sig, err := low.Combine(message, parts[:threshold]); err != nil || Verify(group.Key, message, sig) == nil {
		t.Error("t shares made a signature", err)
	}
}

func TestThresholdBadUse(t *testing.T) {
	for _, p := range [][2]int{{-1, 3}, {3, 3}, {1, 2000}} {
		if _, err := NewDeal(p[0], p[1]); err == nil {
			t.Error(p)
		}
	}
	if _, _, _, err := Generate(3, deals(t, 0, 3)); err == nil {
		t.Error("more needed than there are")
	}
	ds := deals(t, 1, 3)
	ds[0].Shares[0], ds[1].Shares[0] = nil, big.NewInt(1)
	if _, _, rejected, err := Generate(1, ds); err == nil || len(rejected) != 2 {
		t.Error("one honest deal of three was enough:", rejected)
	}
	if ds[2].Check(0) == nil || ds[2].Check(4) == nil {
		t.Error("a holder who is not")
	}
}
