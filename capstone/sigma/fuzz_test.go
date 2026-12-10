package sigma

import (
	"math/big"
	"testing"
)

// No made-up numbers pass for a proof of knowledge.
func FuzzVerifyKey(f *testing.F) {
	key := NewKey()
	f.Add([]byte{1}, []byte{0})
	f.Add(g.Bytes(), q.Bytes())
	f.Add(p.Bytes(), []byte{})
	f.Fuzz(func(t *testing.T, commit, response []byte) {
		proof := Proof{new(big.Int).SetBytes(commit), new(big.Int).SetBytes(response)}
		if VerifyKey("fuzz", key.Public, proof) == nil {
			t.Fatal("accepted")
		}
	})
}

// Change any one number of a good range proof, and it must be refused.
func FuzzDamagedRange(f *testing.F) {
	commitment, opening := Commit(5)
	proof, err := ProveRange("fuzz", opening, 3)
	if err != nil {
		f.Fatal(err)
	}
	var places []*big.Int
	for _, b := range proof.Bits {
		places = append(places, b.Commit, b.Nonces[0], b.Nonces[1],
			b.Challenges[0], b.Challenges[1], b.Responses[0], b.Responses[1])
	}
	for i := range places {
		f.Add(uint(i), int64(1))
	}
	f.Fuzz(func(t *testing.T, place uint, change int64) {
		v := places[place%uint(len(places))]
		old := new(big.Int).Set(v)
		defer v.Set(old)
		v.Add(v, big.NewInt(change))
		if change != 0 && VerifyRange("fuzz", commitment, 3, proof) == nil {
			t.Fatalf("accepted with place %d changed by %d", place%uint(len(places)), change)
		}
	})
}
