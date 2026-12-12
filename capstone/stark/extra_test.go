package stark

import (
	"slices"
	"testing"
)

// shuffled claims that the second column holds the first's values in another
// order. The extra columns are the running product of (gamma - first) over
// (gamma - second), which ends at one if so.
func shuffled(length int) AIR {
	first := make([]Elem, length)
	first[0] = 1
	return AIR{
		Name: "shuffled", Width: 2, Degree: 3, Public: [][]Elem{first},
		Transition: func(_, _, _ []Elem) []Elem { return nil },
		Boundary:   []Boundary{{length - 1, 2, 1}, {length - 1, 3, 0}},
		Extra: &Extra{
			Width: 2, Challenges: 1,
			Columns: func(trace [][]Elem, challenges []Ext) [][]Elem {
				gamma, product := challenges[0], Ext{1, 0}
				out := make([][]Elem, len(trace))
				for i, row := range trace {
					product = product.Mul(gamma.Sub(Ext{row[0], 0})).Mul(inverse(gamma.Sub(Ext{row[1], 0})))
					out[i] = []Elem{product.A, product.B}
				}
				return out
			},
			Transition: func(row, next, extra, nextExtra, public []Elem, challenges []Ext) []Ext {
				gamma, z, after := challenges[0], Ext{extra[0], extra[1]}, Ext{nextExtra[0], nextExtra[1]}
				start := z.Mul(gamma.Sub(Ext{row[1], 0})).Sub(gamma.Sub(Ext{row[0], 0}))
				return []Ext{
					start.Scale(public[0]),
					after.Mul(gamma.Sub(Ext{next[1], 0})).Sub(z.Mul(gamma.Sub(Ext{next[0], 0}))),
				}
			},
		},
	}
}

// inverse in the large field: the conjugate over the norm.
func inverse(x Ext) Ext {
	norm := x.A.Mul(x.A).Sub(nonSquare.Mul(x.B.Mul(x.B))).Inv()
	return Ext{x.A.Mul(norm), Elem(0).Sub(x.B).Mul(norm)}
}

func TestSecondRound(t *testing.T) {
	const length = 16
	air := shuffled(length)
	trace := make([][]Elem, length)
	for i := range trace {
		trace[i] = []Elem{Elem(i + 5), Elem((i*7)%length + 5)}
	}
	proof, err := Prove(air, trace)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(air, length, proof); err != nil {
		t.Fatal(err)
	}

	// Not a shuffle: one value twice, another missing.
	wrong := slices.Clone(trace)
	wrong[3] = []Elem{wrong[3][0], wrong[4][1]}
	if Check(air, wrong) == nil {
		t.Error("the check missed it")
	}
	cheat, err := prove(air, wrong)
	if err != nil {
		t.Fatal(err)
	}
	if Verify(air, length, cheat) == nil {
		t.Error("a false claim verified")
	}

	// Extra columns that claim success regardless break their own rules.
	lying := shuffled(length)
	honest := lying.Extra.Columns
	lying.Extra.Columns = func(trace [][]Elem, challenges []Ext) [][]Elem {
		out := honest(trace, challenges)
		out[length-1] = []Elem{1, 0}
		return out
	}
	if cheat, err = prove(lying, wrong); err != nil {
		t.Fatal(err)
	}
	if Verify(air, length, cheat) == nil {
		t.Error("made-up extra columns verified")
	}

	for name, damage := range map[string]func(*Proof){
		"extra root":    func(p *Proof) { p.Extra[0]++ },
		"extra value":   func(p *Proof) { p.Queries[0].Extra[0].Values[0] ^= 1 },
		"missing extra": func(p *Proof) { p.Queries[0].Extra = nil },
	} {
		damaged, err := Prove(air, trace)
		if err != nil {
			t.Fatal(err)
		}
		damage(damaged)
		if Verify(air, length, damaged) == nil {
			t.Errorf("%s: verified", name)
		}
	}
}
