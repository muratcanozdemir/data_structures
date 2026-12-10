package sigma

import (
	"errors"
	"math/big"

	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// ErrProof means a proof does not show what it claims to.
var ErrProof = errors.New("sigma: proof does not verify")

// ANCHOR: schnorr

// Proof shows knowledge of x with base^x = y, and nothing else about x.
type Proof struct {
	Commit   *big.Int `json:"commit"`   // base^k, for a random k
	Response *big.Int `json:"response"` // k + c*x, for the challenge c
}

// schnorrChallenge hashes the whole statement, not just the commitment.
// Otherwise a forger could pick the proof first and solve for a statement.
func schnorrChallenge(context string, base, y, commit *big.Int) *big.Int {
	t := transcript.New("data_structures/schnorr")
	t.Append("context", []byte(context))
	appendInts(t, "statement", base, y)
	appendInts(t, "commit", commit)
	return challenge(t)
}

// prove needs y = base^x. The context says what the proof is for, and it
// verifies under no other.
func prove(context string, base, y, x *big.Int) Proof {
	// A k used twice gives x away: two responses and two challenges are two
	// equations in two unknowns.
	k := randomScalar()
	commit := exp(base, k)
	response := new(big.Int).Mul(schnorrChallenge(context, base, y, commit), x)
	response.Add(response, k).Mod(response, q)
	return Proof{commit, response}
}

// verify checks base^response = commit * y^c.
func verify(context string, base, y *big.Int, proof Proof) error {
	if !isElement(y) || !isElement(proof.Commit) || !isScalar(proof.Response) {
		return ErrProof
	}
	c := schnorrChallenge(context, base, y, proof.Commit)
	if exp(base, proof.Response).Cmp(mul(proof.Commit, exp(y, c))) != 0 {
		return ErrProof
	}
	return nil
}

// ANCHOR_END: schnorr

// Key is a private key: a secret exponent and its public half.
type Key struct{ secret, Public *big.Int }

// NewKey makes a random key.
func NewKey() Key {
	x := randomScalar()
	return Key{x, exp(g, x)}
}

// Prove shows that the holder knows the secret behind Public.
func (k Key) Prove(context string) Proof { return prove(context, g, k.Public, k.secret) }

// VerifyKey checks a proof made by Prove.
func VerifyKey(context string, public *big.Int, proof Proof) error {
	return verify(context, g, public, proof)
}
