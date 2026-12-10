package sigma

import (
	"errors"
	"math/big"

	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// MaxBits is the widest range that can be proven.
const MaxBits = 64

// ANCHOR: bit

// BitProof shows that a commitment holds 0 or 1, without saying which. Such a
// commitment C is h^r, or else C/g is h^r. The prover runs a real Schnorr proof
// for the one that is true and makes up the other, which is easy when its
// challenge is chosen first. The two challenges must add up to the hash, so
// only one of them can have been chosen.
type BitProof struct {
	Commit     *big.Int    `json:"commit"`
	Nonces     [2]*big.Int `json:"nonces"`
	Challenges [2]*big.Int `json:"challenges"`
	Responses  [2]*big.Int `json:"responses"`
}

// statements are the two things of which one must be a power of h.
func statements(commit *big.Int) [2]*big.Int { return [2]*big.Int{commit, div(commit, g)} }

func proveBit(t *transcript.Transcript, bit uint64, blinding *big.Int) BitProof {
	real, fake := int(bit), 1-int(bit)
	proof := BitProof{Commit: exp(h, blinding)}
	if bit == 1 {
		proof.Commit = mul(proof.Commit, g)
	}
	y := statements(proof.Commit)

	// Made up: pick the answers, then the nonce that makes them right.
	proof.Challenges[fake], proof.Responses[fake] = randomScalar(), randomScalar()
	proof.Nonces[fake] = div(exp(h, proof.Responses[fake]), exp(y[fake], proof.Challenges[fake]))
	// Real: nonce first, as in Schnorr.
	k := randomScalar()
	proof.Nonces[real] = exp(h, k)

	appendInts(t, "bit", proof.Commit, proof.Nonces[0], proof.Nonces[1])
	c := new(big.Int).Sub(challenge(t), proof.Challenges[fake])
	proof.Challenges[real] = c.Mod(c, q)
	response := new(big.Int).Mul(c, blinding)
	proof.Responses[real] = response.Add(response, k).Mod(response, q)
	return proof
}

func verifyBit(t *transcript.Transcript, proof BitProof) bool {
	if !isElement(proof.Commit) {
		return false
	}
	for i := range 2 {
		if !isElement(proof.Nonces[i]) || !isScalar(proof.Challenges[i]) || !isScalar(proof.Responses[i]) {
			return false
		}
	}
	appendInts(t, "bit", proof.Commit, proof.Nonces[0], proof.Nonces[1])
	sum := new(big.Int).Add(proof.Challenges[0], proof.Challenges[1])
	if sum.Mod(sum, q).Cmp(challenge(t)) != 0 {
		return false
	}
	for i, y := range statements(proof.Commit) {
		if exp(h, proof.Responses[i]).Cmp(mul(proof.Nonces[i], exp(y, proof.Challenges[i]))) != 0 {
			return false
		}
	}
	return true
}

// ANCHOR_END: bit

// ANCHOR: range

// RangeProof shows that a commitment holds a number below 2^len(Bits): it is
// made of that many bits, each proven to be one.
type RangeProof struct {
	Bits []BitProof `json:"bits"`
}

func rangeTranscript(context string, commitment *big.Int, bits int) *transcript.Transcript {
	t := transcript.New("data_structures/range")
	t.Append("context", []byte(context))
	t.Append("bits", []byte{byte(bits)})
	appendInts(t, "commitment", commitment)
	return t
}

// ProveRange shows that the committed value is below 2^bits.
func ProveRange(context string, o Opening, bits int) (RangeProof, error) {
	if bits < 1 || bits > MaxBits || bits < 64 && o.Value>>bits != 0 {
		return RangeProof{}, errors.New("sigma: value is outside the range")
	}
	// The bits' blindings are random, except that weighted by 1, 2, 4, ... they
	// must add up to the value's. The first one makes up the difference.
	blindings := make([]*big.Int, bits)
	blindings[0] = new(big.Int).Set(o.Blinding)
	for i := 1; i < bits; i++ {
		blindings[i] = randomScalar()
		blindings[0].Sub(blindings[0], new(big.Int).Lsh(blindings[i], uint(i)))
	}
	blindings[0].Mod(blindings[0], q)

	t := rangeTranscript(context, o.Commitment(), bits)
	var proof RangeProof
	for i, blinding := range blindings {
		proof.Bits = append(proof.Bits, proveBit(t, o.Value>>i&1, blinding))
	}
	return proof, nil
}

// VerifyRange checks that the commitment holds a number below 2^bits.
func VerifyRange(context string, commitment *big.Int, bits int, proof RangeProof) error {
	if bits < 1 || bits > MaxBits || len(proof.Bits) != bits || !isElement(commitment) {
		return ErrProof
	}
	t := rangeTranscript(context, commitment, bits)
	product := big.NewInt(1)
	for _, bit := range proof.Bits {
		if !verifyBit(t, bit) {
			return ErrProof
		}
	}
	// The bits, weighted, must be the number that was committed to.
	for i := bits - 1; i >= 0; i-- {
		product = mul(mul(product, product), proof.Bits[i].Commit)
	}
	if product.Cmp(commitment) != 0 {
		return ErrProof
	}
	return nil
}

// ANCHOR_END: range
