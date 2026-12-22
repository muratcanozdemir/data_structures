package bls

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
)

// SecretKey is a number below q.
type SecretKey struct{ k *big.Int }

// PublicKey is that number times the generator.
type PublicKey struct{ p point }

// Signature is that number times the message's point.
type Signature struct{ p point }

// ErrSignature means a signature does not verify.
var ErrSignature = errors.New("bls: the signature does not verify")

// Equal reports whether two public keys are one.
func (pk PublicKey) Equal(other PublicKey) bool { return pk.p.equal(other.p) }

// Equal reports whether two signatures are one.
func (s Signature) Equal(other Signature) bool { return s.p.equal(other.p) }

// random is a number from 0 to q-1.
func random() *big.Int {
	k, err := rand.Int(rand.Reader, params().q)
	if err != nil {
		panic(err) // the system has no randomness
	}
	return k
}

func keyOf(k *big.Int) (SecretKey, PublicKey) {
	c := params()
	return SecretKey{k}, PublicKey{c.times(k, c.g)}
}

// NewKey makes a key pair.
func NewKey() (SecretKey, PublicKey) {
	k := random()
	for k.Sign() == 0 {
		k = random()
	}
	return keyOf(k)
}

const (
	messages   = "bls message"
	possession = "bls possession"
)

// ANCHOR: sign

// Sign is one scalar multiplication. There is no randomness: a key and a
// message have one signature.
func (sk SecretKey) Sign(message []byte) Signature {
	c := params()
	return Signature{c.times(sk.k, c.hash(messages, message))}
}

// Verify checks e(signature, g) = e(H(message), public): both are
// e(H(message), g) raised to the secret key.
func Verify(pk PublicKey, message []byte, sig Signature) error {
	return verify(pk, messages, message, sig)
}

func verify(pk PublicKey, domain string, message []byte, sig Signature) error {
	c := params()
	if !c.valid(pk.p) || !c.valid(sig.p) || !c.pair(sig.p, c.g).equal(c.pair(c.hash(domain, message), pk.p)) {
		return ErrSignature
	}
	return nil
}

// ANCHOR_END: sign

// ANCHOR: aggregate

// Aggregate adds signatures into one, of the same size as one.
func Aggregate(signatures ...Signature) Signature {
	var sum point
	for _, s := range signatures {
		sum = params().add(sum, s.p)
	}
	return Signature{sum}
}

// VerifyAggregate checks one signature for many messages, each signed with the
// key at the same place: e(sum, g) is the product of e(H(m), pk).
//
// The messages must differ, or each key must have been shown to be held by
// someone: otherwise a key can be made that cancels another's.
func VerifyAggregate(pks []PublicKey, messagesSigned [][]byte, sig Signature) error {
	c := params()
	if len(pks) == 0 || len(pks) != len(messagesSigned) {
		return fmt.Errorf("bls: %d keys and %d messages", len(pks), len(messagesSigned))
	}
	product := one()
	for i, pk := range pks {
		if !c.valid(pk.p) {
			return ErrSignature
		}
		product = c.mul(product, c.pair(c.hash(messages, messagesSigned[i]), pk.p))
	}
	if !c.valid(sig.p) || !c.pair(sig.p, c.g).equal(product) {
		return ErrSignature
	}
	return nil
}

// Combined is the key under which an aggregate of signatures on one message
// verifies, with just two pairings. It is safe only for keys whose possession
// has been checked.
func Combined(pks ...PublicKey) PublicKey {
	var sum point
	for _, pk := range pks {
		sum = params().add(sum, pk.p)
	}
	return PublicKey{sum}
}

// ProvePossession signs one's own public key, apart from any message.
func (sk SecretKey) ProvePossession() Signature {
	c := params()
	_, pk := keyOf(sk.k)
	return Signature{c.times(sk.k, c.hash(possession, encode(pk.p)))}
}

// VerifyPossession checks that proof was made with the secret of pk.
func VerifyPossession(pk PublicKey, proof Signature) error {
	return verify(pk, possession, encode(pk.p), proof)
}

// ANCHOR_END: aggregate

func encode(a point) []byte {
	if a.zero() {
		return nil
	}
	size := (params().p.BitLen() + 7) / 8
	out := make([]byte, 2*size)
	a.x.FillBytes(out[:size])
	a.y.FillBytes(out[size:])
	return out
}
