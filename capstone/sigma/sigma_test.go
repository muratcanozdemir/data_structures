package sigma

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

func add(a *big.Int, b int64) *big.Int { return new(big.Int).Add(a, big.NewInt(b)) }

func TestGroup(t *testing.T) {
	if !p.ProbablyPrime(20) || !q.ProbablyPrime(20) {
		t.Fatal("p and (p-1)/2 must be prime")
	}
	for _, x := range []*big.Int{g, h} {
		if !isElement(x) || x.Cmp(big.NewInt(1)) == 0 || exp(x, q).Cmp(big.NewInt(1)) != 0 {
			t.Fatal("a generator is not of order q")
		}
	}
	// -g is not a square, so not in the group.
	for _, x := range []*big.Int{nil, big.NewInt(0), p, new(big.Int).Sub(p, g)} {
		if isElement(x) {
			t.Errorf("%v is accepted as an element", x)
		}
	}
}

func TestSchnorr(t *testing.T) {
	key, other := NewKey(), NewKey()
	proof := key.Prove("login 7")
	if err := VerifyKey("login 7", key.Public, proof); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"another context": VerifyKey("login 8", key.Public, proof),
		"another key":     VerifyKey("login 7", other.Public, proof),
		"another commit":  VerifyKey("login 7", key.Public, Proof{mul(proof.Commit, g), proof.Response}),
		"another answer":  VerifyKey("login 7", key.Public, Proof{proof.Commit, add(proof.Response, 1)}),
		"unreduced":       VerifyKey("login 7", key.Public, Proof{proof.Commit, new(big.Int).Add(proof.Response, q)}),
		"empty":           VerifyKey("login 7", key.Public, Proof{}),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The warning in prove: with one nonce used twice, anyone can compute the key.
func TestNonceReuseGivesAwayTheKey(t *testing.T) {
	key, k := NewKey(), randomScalar()
	commit := exp(g, k)
	answer := func(context string) (c, response *big.Int) {
		c = schnorrChallenge(context, g, key.Public, commit)
		response = new(big.Int).Mul(c, key.secret)
		return c, response.Add(response, k).Mod(response, q)
	}
	c1, s1 := answer("monday")
	c2, s2 := answer("tuesday")
	// x = (s1 - s2) / (c1 - c2)
	inverse := new(big.Int).ModInverse(new(big.Int).Mod(new(big.Int).Sub(c1, c2), q), q)
	x := new(big.Int).Mul(new(big.Int).Sub(s1, s2), inverse)
	if x.Mod(x, q).Cmp(key.secret) != 0 {
		t.Fatal("expected to recover the secret")
	}
}

func TestCommitmentsHideAndAdd(t *testing.T) {
	a, openA := Commit(30)
	b, openB := Commit(12)
	again, _ := Commit(30)
	if a.Cmp(again) == 0 {
		t.Error("equal values look equal")
	}
	sum := Opening{42, new(big.Int).Add(openA.Blinding, openB.Blinding)}
	if sum.Commitment().Cmp(mul(a, b)) != 0 {
		t.Error("the product does not commit to the sum")
	}
}

func TestRange(t *testing.T) {
	const bits = 8
	for _, value := range []uint64{0, 1, 128, 255} {
		c, o := Commit(value)
		proof, err := ProveRange("x", o, bits)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyRange("x", c, bits, proof); err != nil {
			t.Fatalf("%d: %v", value, err)
		}
	}
	c, o := Commit(200)
	proof, _ := ProveRange("x", o, bits)
	other, _ := Commit(200)
	swapped := RangeProof{append([]BitProof{}, proof.Bits...)}
	swapped.Bits[0], swapped.Bits[1] = swapped.Bits[1], swapped.Bits[0]
	for name, err := range map[string]error{
		"another context":    VerifyRange("y", c, bits, proof),
		"another commitment": VerifyRange("x", other, bits, proof),
		"a narrower range":   VerifyRange("x", c, bits-1, proof),
		"bits swapped":       VerifyRange("x", c, bits, swapped),
		"no bits":            VerifyRange("x", c, bits, RangeProof{}),
		"empty bits":         VerifyRange("x", c, bits, RangeProof{make([]BitProof, bits)}),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ProveRange("x", Opening{256, o.Blinding}, bits); err == nil {
		t.Error("proved that 256 fits in 8 bits")
	}
}

// Honest proofs of the bits of 5, offered for a commitment to 1000.
func TestBitsMustAddUp(t *testing.T) {
	const bits = 8
	large, _ := Commit(1000)
	transcript := rangeTranscript("x", large, bits)
	var proof RangeProof
	for i := range bits {
		proof.Bits = append(proof.Bits, proveBit(transcript, 5>>i&1, randomScalar()))
	}
	if VerifyRange("x", large, bits, proof) == nil {
		t.Fatal("1000 passes for a number below 256")
	}
}

// If the challenge did not cover the statement, a forger could choose the proof
// first, and then work out a public key that it fits: g^s = commit * y^c.
func TestStatementIsHashed(t *testing.T) {
	commit, response := exp(g, randomScalar()), randomScalar()
	c := schnorrChallenge("x", g, g, commit) // a guess at the statement
	y := exp(div(exp(g, response), commit), new(big.Int).ModInverse(c, q))
	if VerifyKey("x", y, Proof{commit, response}) == nil {
		t.Fatal("proved knowledge of a key nobody knows")
	}
}

// A prover who commits to 2 in one place can run neither branch of the proof.
func TestABitMustBeZeroOrOne(t *testing.T) {
	for _, bit := range []uint64{0, 1} {
		proof := proveBit(transcript.New("t"), bit, randomScalar())
		if !verifyBit(transcript.New("t"), proof) {
			t.Fatalf("an honest %d is rejected", bit)
		}
		proof.Commit = mul(proof.Commit, mul(g, g))
		if verifyBit(transcript.New("t"), proof) {
			t.Fatalf("%d+2 is accepted", bit)
		}
	}
	// Both branches made up: each equation holds, but the challenges were not
	// drawn from the hash.
	blinding := randomScalar()
	forged := BitProof{Commit: mul(exp(g, big.NewInt(2)), exp(h, blinding))}
	for i, y := range statements(forged.Commit) {
		forged.Challenges[i], forged.Responses[i] = randomScalar(), randomScalar()
		forged.Nonces[i] = div(exp(h, forged.Responses[i]), exp(y, forged.Challenges[i]))
	}
	if verifyBit(transcript.New("t"), forged) {
		t.Fatal("a forged proof is accepted")
	}
}

func TestTransfer(t *testing.T) {
	_, first := Commit(70)
	_, second := Commit(30)
	tx, outputs, err := NewTransfer("block 1", []Opening{first, second}, []uint64{60, 39}, 1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	var received Transfer
	if err := json.Unmarshal(data, &received); err != nil {
		t.Fatal(err)
	}
	if err := received.Verify("block 1"); err != nil {
		t.Fatal(err)
	}
	for i, o := range outputs {
		if o.Commitment().Cmp(tx.Outputs[i]) != 0 {
			t.Errorf("opening %d does not open its output", i)
		}
	}
	if received.Verify("block 2") == nil {
		t.Error("accepted under another memo")
	}
	received.Fee = 0
	if received.Verify("block 1") == nil {
		t.Error("accepted with another fee")
	}
	if (&Transfer{}).Verify("block 1") == nil {
		t.Error("an empty transfer is accepted")
	}
	for name, bad := range map[string]struct {
		amounts []uint64
		fee     uint64
	}{
		"too much out": {[]uint64{101}, 0},
		"wrapping fee": {[]uint64{101}, ^uint64(0)},
		"too large":    {[]uint64{1 << AmountBits}, 0},
		"no outputs":   {nil, 100},
	} {
		if _, _, err := NewTransfer("", []Opening{first, second}, bad.amounts, bad.fee); err == nil {
			t.Errorf("%s: made", name)
		}
	}
}

// Why outputs need range proofs: modulo q, spending 10 into 1000 and -990
// balances, and creates 990 from nothing.
func TestNegativeOutputIsRejected(t *testing.T) {
	_, input := Commit(10)
	big1000, open := Commit(1000)
	negative := new(big.Int).Sub(q, big.NewInt(990)) // -990
	blinding := randomScalar()
	debt := mul(exp(g, negative), exp(h, blinding))

	tx := &Transfer{Inputs: []*big.Int{input.Commitment()}, Outputs: []*big.Int{big1000, debt}}
	context := tx.context("")
	first, err := ProveRange(context, open, AmountBits)
	if err != nil {
		t.Fatal(err)
	}
	// The best the cheat can do for the debt is a proof about some other number.
	second, err := ProveRange(context, Opening{0, blinding}, AmountBits)
	if err != nil {
		t.Fatal(err)
	}
	tx.Ranges = []RangeProof{first, second}
	excess := new(big.Int).Sub(input.Blinding, open.Blinding)
	excess.Sub(excess, blinding).Mod(excess, q)
	tx.Balance = prove(context, h, tx.excess(), excess)

	if err := verify(context, h, tx.excess(), tx.Balance); err != nil {
		t.Fatal("the amounts should balance:", err)
	}
	if tx.Verify("") == nil {
		t.Fatal("money was made out of nothing")
	}
}
