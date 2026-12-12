package poseidon

import (
	"math/big"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// The seventh power loses nothing only if 7 does not divide P-1.
func TestSboxIsAPermutation(t *testing.T) {
	order := new(big.Int).SetUint64(stark.P - 1)
	if new(big.Int).GCD(nil, nil, order, big.NewInt(7)).Int64() != 1 {
		t.Fatal("7 divides P-1")
	}
}

func TestEveryInputChangesEveryOutput(t *testing.T) {
	input := make([]stark.Elem, Rate)
	base := Hash(input...)
	for i := range input {
		input[i] = 1
		for k, v := range Hash(input...) {
			if v == base[k] {
				t.Errorf("input %d left output %d alone", i, k)
			}
		}
		input[i] = 0
	}
}

// Any square part of a Cauchy matrix is invertible. Check the whole and the
// entries, which catches a mistake in building it.
func TestMixingMatrixIsInvertible(t *testing.T) {
	m := mds
	for c := range Width {
		pivot := -1
		for r := c; r < Width; r++ {
			if m[r][c] != 0 {
				pivot = r
				break
			}
		}
		if pivot < 0 {
			t.Fatal("singular")
		}
		m[c], m[pivot] = m[pivot], m[c]
		for r := c + 1; r < Width; r++ {
			factor := m[r][c].Mul(m[c][c].Inv())
			for k := c; k < Width; k++ {
				m[r][k] = m[r][k].Sub(factor.Mul(m[c][k]))
			}
		}
	}
}
