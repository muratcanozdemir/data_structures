// Package sigma proves statements about secret numbers without revealing them:
// Schnorr proofs of knowledge, Pedersen commitments, proofs that a committed
// number is in a range, and a transfer of hidden amounts built from them.
//
// It uses math/big, which takes time that depends on the secrets. Do not use it
// to protect anything.
package sigma

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"math/big"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// ANCHOR: group

// The group is the squares modulo the 2048-bit prime of RFC 3526. That prime is
// 2q+1 with q prime, so the squares form a group of prime order q: every
// element but 1 generates it, and exponents are numbers modulo q.
var (
	p = hexInt(`
		FFFFFFFF FFFFFFFF C90FDAA2 2168C234 C4C6628B 80DC1CD1
		29024E08 8A67CC74 020BBEA6 3B139B22 514A0879 8E3404DD
		EF9519B3 CD3A431B 302B0A6D F25F1437 4FE1356D 6D51C245
		E485B576 625E7EC6 F44C42E9 A637ED6B 0BFF5CB6 F406B7ED
		EE386BFB 5A899FA5 AE9F2411 7C4B1FE6 49286651 ECE45B3D
		C2007CB8 A163BF05 98DA4836 1C55D39A 69163FA8 FD24CF5F
		83655D23 DCA3AD96 1C62F356 208552BB 9ED52907 7096966D
		670C354E 4ABC9804 F1746C08 CA18217C 32905E46 2E36CE3B
		E39E772C 180E8603 9B2783A2 EC07A28F B5C55DF0 6F4C52C9
		DE2BCBF6 95581718 3995497C EA956AE5 15D22618 98FA0510
		15728E5A 8AACAA68 FFFFFFFF FFFFFFFF`)
	q = new(big.Int).Rsh(p, 1)

	g = big.NewInt(4)
	// h is the second generator. Nobody may know x with g^x = h, so it comes
	// out of a hash, where anyone can see that it was not chosen.
	h = hashToGroup("data_structures/sigma h")
)

// hashToGroup squares a number drawn from a hash.
func hashToGroup(name string) *big.Int {
	var wide []byte
	for i := uint32(0); len(wide) < len(p.Bytes())+16; i++ {
		block := sha256.Sum256(binary.BigEndian.AppendUint32([]byte(name), i))
		wide = append(wide, block[:]...)
	}
	x := new(big.Int).SetBytes(wide)
	return x.Exp(x, big.NewInt(2), p)
}

func exp(base, e *big.Int) *big.Int { return new(big.Int).Exp(base, e, p) }

func mul(a, b *big.Int) *big.Int {
	x := new(big.Int).Mul(a, b)
	return x.Mod(x, p)
}

func div(a, b *big.Int) *big.Int { return mul(a, new(big.Int).ModInverse(b, p)) }

// isElement says whether x is in the group. Verifiers check this on everything
// they are sent: outside the group the equations prove nothing.
func isElement(x *big.Int) bool {
	return x != nil && x.Sign() > 0 && x.Cmp(p) < 0 && big.Jacobi(x, p) == 1
}

// ANCHOR_END: group

func isScalar(x *big.Int) bool { return x != nil && x.Sign() >= 0 && x.Cmp(q) < 0 }

// randomScalar is uniform below q.
func randomScalar() *big.Int {
	x, err := rand.Int(rand.Reader, q)
	if err != nil {
		panic(err) // the system's random source cannot be read
	}
	return x
}

// challenge is a scalar from the transcript. The extra 16 bytes make the bias
// of the reduction negligible.
func challenge(t *transcript.Transcript) *big.Int {
	x := new(big.Int).SetBytes(t.Challenge("c", len(q.Bytes())+16))
	return x.Mod(x, q)
}

func appendInts(t *transcript.Transcript, label string, values ...*big.Int) {
	for _, v := range values {
		t.Append(label, v.Bytes())
	}
}

func hexInt(text string) *big.Int {
	x, ok := new(big.Int).SetString(strings.Join(strings.Fields(text), ""), 16)
	if !ok {
		panic("bad constant")
	}
	return x
}
