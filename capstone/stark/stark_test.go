package stark

import (
	"encoding/json"
	"math/big"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestFieldAgainstBigIntegers(t *testing.T) {
	modulus := new(big.Int).SetUint64(P)
	if !modulus.ProbablyPrime(20) {
		t.Fatal("P is not prime")
	}
	check := func(name string, got Elem, want *big.Int) {
		if uint64(got) != want.Mod(want, modulus).Uint64() {
			t.Fatalf("%s = %d, want %d", name, got, want)
		}
	}
	edges := []Elem{0, 1, 2, 1 << 32, P - 2, P - 1}
	for range 200 {
		edges = append(edges, Elem(rand.Uint64N(P)))
	}
	for _, a := range edges {
		for _, b := range edges {
			x, y := new(big.Int).SetUint64(uint64(a)), new(big.Int).SetUint64(uint64(b))
			check("a+b", a.Add(b), new(big.Int).Add(x, y))
			check("a-b", a.Sub(b), new(big.Int).Sub(x, y))
			check("a*b", a.Mul(b), new(big.Int).Mul(x, y))
		}
		if a != 0 && a.Mul(a.Inv()) != 1 {
			t.Fatalf("1/%d is wrong", a)
		}
	}
	// The generator's order divides P-1 = 2^32 * 3 * 5 * 17 * 257 * 65537 and
	// no proper divisor of it.
	for _, factor := range []uint64{2, 3, 5, 17, 257, 65537} {
		if generator.Exp((P-1)/factor) == 1 {
			t.Fatalf("the generator's order lacks a factor %d", factor)
		}
	}
}

// The large field's multiplication, against polynomials in u with big integer
// coefficients, reduced by u^2 = 7.
func TestExtensionAgainstBigIntegers(t *testing.T) {
	modulus := new(big.Int).SetUint64(P)
	whole := func(x Elem) *big.Int { return new(big.Int).SetUint64(uint64(x)) }
	reduce := func(x *big.Int) Elem { return Elem(x.Mod(x, modulus).Uint64()) }
	product := func(x, y Elem) *big.Int { return new(big.Int).Mul(whole(x), whole(y)) }

	// u^2 - 7 has no root, which is what makes this a field.
	if big.Jacobi(whole(nonSquare), modulus) != -1 {
		t.Fatal("7 has a square root")
	}
	values := []Ext{{}, {1, 0}, {0, 1}, {P - 1, P - 1}}
	for range 100 {
		r := randomElems(2)
		values = append(values, Ext{r[0], r[1]})
	}
	for _, x := range values {
		for _, y := range values {
			a := product(x.B, y.B)
			a.Mul(a, whole(nonSquare)).Add(a, product(x.A, y.A))
			b := new(big.Int).Add(product(x.A, y.B), product(x.B, y.A))
			if got, want := x.Mul(y), (Ext{reduce(a), reduce(b)}); got != want {
				t.Fatalf("%v * %v = %v, want %v", x, y, got, want)
			}
			if x.Add(y).Sub(y) != x {
				t.Fatalf("%v + %v - %v is not %v", x, y, y, x)
			}
			if x.Scale(y.A) != x.Mul(Ext{y.A, 0}) {
				t.Fatalf("scaling %v by %d is wrong", x, y.A)
			}
		}
	}
}

func TestExtendEvaluatesThePolynomial(t *testing.T) {
	values := randomElems(16)
	coefficients := interpolate(values)
	for i, got := range extend(coefficients, 64, generator) {
		x, want := generator.Mul(rootOfUnity(64).Exp(uint64(i))), Elem(0)
		for _, coefficient := range slices.Backward(coefficients) {
			want = want.Mul(x).Add(coefficient)
		}
		if got != want {
			t.Fatalf("point %d is %d, want %d", i, got, want)
		}
	}
	if !slices.Equal(extend(coefficients, 16, 1), values) {
		t.Fatal("interpolation does not give the values back")
	}
}

// fibonacci has two columns, and claims where the sequence from 1, 1 gets to.
func fibonacci(length int) (AIR, [][]Elem) {
	a, b := Elem(1), Elem(1)
	var trace [][]Elem
	for range length {
		trace = append(trace, []Elem{a, b})
		a, b = b, a.Add(b)
	}
	return AIR{
		Name: "fibonacci", Width: 2, Degree: 1,
		Transition: func(row, next, _ []Elem) []Elem {
			return []Elem{next[0].Sub(row[1]), next[1].Sub(row[0].Add(row[1]))}
		},
		Boundary: []Boundary{
			{Row: 0, Column: 0, Value: 1}, {Row: 0, Column: 1, Value: 1},
			{Row: length - 1, Column: 1, Value: trace[length-1][1]},
		},
	}, trace
}

func TestProveAndVerify(t *testing.T) {
	for _, length := range []int{4, 64, 1024} {
		trace, result := PreimageTrace(12345, length)
		fib, fibTrace := fibonacci(length)
		for _, c := range []struct {
			air   AIR
			trace [][]Elem
		}{{Preimage(length, result), trace}, {fib, fibTrace}} {
			proof, err := Prove(c.air, c.trace)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(proof)
			if err != nil {
				t.Fatal(err)
			}
			received := &Proof{}
			if err := json.Unmarshal(data, received); err != nil {
				t.Fatal(err)
			}
			if err := Verify(c.air, length, received); err != nil {
				t.Fatalf("%s, %d rows: %v", c.air.Name, length, err)
			}
		}
	}
}

func TestOtherStatementsAreRejected(t *testing.T) {
	trace, result := PreimageTrace(7, 64)
	proof, err := Prove(Preimage(64, result), trace)
	if err != nil {
		t.Fatal(err)
	}
	renamed := Preimage(64, result)
	renamed.Name = "another"
	for name, err := range map[string]error{
		"another result": Verify(Preimage(64, result.Add(1)), 64, proof),
		"another length": Verify(Preimage(128, result), 128, proof),
		"another name":   Verify(renamed, 64, proof),
		"no proof":       Verify(Preimage(64, result), 64, nil),
		"empty proof":    Verify(Preimage(64, result), 64, &Proof{}),
		"bad length":     Verify(Preimage(63, result), 63, proof),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// prove skips the check on the trace, as a dishonest prover would.
func TestFalseTracesAreRejected(t *testing.T) {
	const length = 64
	trace, result := PreimageTrace(7, length)
	for name, spoil := range map[string]func([][]Elem) AIR{
		"one wrong step": func(tr [][]Elem) AIR {
			// Everything after row 30 follows from the wrong value, so only
			// one constraint of the 63 fails.
			x := tr[30][0].Add(1)
			for i := 30; i < length; i++ {
				tr[i][0], x = x, step(x)
			}
			return Preimage(length, tr[length-1][0])
		},
		"wrong result": func([][]Elem) AIR { return Preimage(length, result.Add(1)) },
		"noise": func(tr [][]Elem) AIR {
			for i := range length - 1 {
				tr[i][0] = randomElems(1)[0]
			}
			return Preimage(length, result)
		},
	} {
		cheat := make([][]Elem, length)
		for i, row := range trace {
			cheat[i] = slices.Clone(row)
		}
		air := spoil(cheat)
		if _, err := Prove(air, cheat); err == nil {
			t.Errorf("%s: Prove did not notice", name)
		}
		proof, err := prove(air, cheat)
		if err != nil {
			t.Fatal(err)
		}
		if Verify(air, length, proof) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEveryPartOfAProofMatters(t *testing.T) {
	trace, result := PreimageTrace(7, 16)
	air := Preimage(16, result)
	proof, err := Prove(air, trace)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	for name, damage := range map[string]func(*Proof){
		"trace root":    func(p *Proof) { p.Trace[0]++ },
		"layer root":    func(p *Proof) { p.Layers[2][0]++ },
		"a layer less":  func(p *Proof) { p.Layers = p.Layers[1:] },
		"final":         func(p *Proof) { p.Final.B = p.Final.B.Add(1) },
		"a query less":  func(p *Proof) { p.Queries = p.Queries[1:] },
		"row value":     func(p *Proof) { p.Queries[3].Rows[0].Values[0]++ },
		"next value":    func(p *Proof) { p.Queries[3].Rows[2].Values[0]++ },
		"mask root":     func(p *Proof) { p.Mask[0]++ },
		"mask value":    func(p *Proof) { p.Queries[3].Masks[1].Values[1]++ },
		"mask salt":     func(p *Proof) { p.Queries[3].Masks[0].Salt[0]++ },
		"mask path":     func(p *Proof) { p.Queries[3].Masks[0].Path[0][0]++ },
		"nonce":         func(p *Proof) { p.Nonce++ },
		"short row":     func(p *Proof) { p.Queries[3].Rows[1].Values = nil },
		"unreduced":     func(p *Proof) { p.Queries[3].Rows[1].Values[0] = P },
		"salt":          func(p *Proof) { p.Queries[3].Rows[0].Salt[0]++ },
		"row path":      func(p *Proof) { p.Queries[3].Rows[0].Path[0][0]++ },
		"pair value":    func(p *Proof) { p.Queries[5].Pairs[1].Values[0].A++ },
		"pair path":     func(p *Proof) { p.Queries[5].Pairs[1].Path[0][0]++ },
		"pairs missing": func(p *Proof) { p.Queries[5].Pairs = nil },
	} {
		damaged := &Proof{}
		if err := json.Unmarshal(data, damaged); err != nil {
			t.Fatal(err)
		}
		damage(damaged)
		if Verify(air, 16, damaged) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// No test can show that a proof tells nothing. This one checks that what is
// opened is neither the trace nor a fixed function of it.
func TestColumnsAreBlinded(t *testing.T) {
	trace, result := PreimageTrace(7, 16)
	s, err := sizesFor(Preimage(16, result), len(trace))
	if err != nil {
		t.Fatal(err)
	}
	first, second := extendTrace(s, 1, trace)[0], extendTrace(s, 1, trace)[0]
	for i := range first {
		if first[i] == second[i] {
			t.Fatalf("point %d is the same in two proofs", i)
		}
	}
	// On the trace's own points, the blinding vanishes.
	column := interpolate(extendTrace(s, 1, trace)[0]) // in x/generator
	for i, c := range column {
		column[i] = c.Mul(generator.Inv().Exp(uint64(i)))
	}
	onRows := extend(column, s.domain, 1)
	for i, row := range trace {
		if onRows[i*(s.domain/len(trace))] != row[0] {
			t.Fatalf("row %d is lost", i)
		}
	}
}

// Constraints say nothing unless the columns really are low-degree polynomials.
// One just over the bound still adds up to something FRI would accept, were it
// not also weighted by x^(composition-trace).
func TestColumnDegreeIsBounded(t *testing.T) {
	air := AIR{Name: "anything", Width: 1, Degree: 4,
		Transition: func(_, _, _ []Elem) []Elem { return nil }}
	s, err := sizesFor(air, 16)
	if err != nil {
		t.Fatal(err)
	}
	for degreeBound, want := range map[int]bool{s.trace: true, s.trace + 1: false, s.composition: false} {
		columns := [][]Elem{extend(randomElems(degreeBound), s.domain, generator)}
		err := Verify(air, 16, proveColumns(air, s, nil, columns))
		if (err == nil) != want {
			t.Errorf("degree below %d: %v", degreeBound, err)
		}
	}
}

// The soundness argument needs every column's next value to be weighted too,
// so that FRI agrees with the trace on both rows of each constraint.
func TestNextRowIsWeighted(t *testing.T) {
	air := AIR{Name: "anything", Width: 2, Degree: 1,
		Transition: func(_, _, _ []Elem) []Elem { return nil }}
	s, err := sizesFor(air, 16)
	if err != nil {
		t.Fatal(err)
	}
	c := newComposition(begin(air, 16), air, s, nil)
	at := func(next ...Elem) Ext { return c.at(c.pointAt(generator), []Elem{1, 2}, next, Ext{}) }
	if at(3, 4) == at(5, 4) || at(3, 4) == at(3, 5) {
		t.Fatal("a next value does not count")
	}
}

// halfDone is a prover that has committed everything but its answers.
func halfDone(t *testing.T, air AIR, trace [][]Elem, values func(*prover) []Ext) *prover {
	s, err := sizesFor(air, len(trace))
	if err != nil {
		t.Fatal(err)
	}
	p := newProver(air, s, nil, extendTrace(s, air.Width, trace))
	p.commit(values(p))
	return p
}

// The cheat: commit to a trace, then run FRI on something else that really is
// of low degree. Only the check that the first layer follows from the trace
// stands in the way.
func TestLayersMustComeFromTheTrace(t *testing.T) {
	trace, result := PreimageTrace(7, 16)
	air := Preimage(16, result.Add(1)) // false
	p := halfDone(t, air, trace, func(p *prover) []Ext { return make([]Ext, p.s.domain) })
	if Verify(air, 16, p.open(p.grind())) == nil {
		t.Fatal("a false claim is accepted")
	}
}

// Everything is right but the proof of work.
func TestWorkIsRequired(t *testing.T) {
	trace, result := PreimageTrace(7, 16)
	air := Preimage(16, result)
	p := halfDone(t, air, trace, func(p *prover) []Ext {
		return evaluate(p.composition, p.s, p.trace, nil, p.mask)
	})
	nonce := uint64(0)
	for worked(p.seed, nonce) {
		nonce++
	}
	if Verify(air, 16, p.open(nonce)) == nil {
		t.Fatal("accepted without the work")
	}
}

// The parameters are only as good as the sum in Soundness. Fewer queries or
// less work would show here.
func TestSoundnessTarget(t *testing.T) {
	const target = 80
	for degree := 1; degree <= maxDegree; degree++ {
		air := Preimage(4, 0)
		air.Degree = degree
		for length := 4; length <= maxLength; length *= 2 {
			bits, err := Soundness(air, length)
			if err != nil {
				t.Fatal(err)
			}
			if bits < target {
				t.Errorf("degree %d, %d rows: %.1f bits", degree, length, bits)
			}
		}
	}
	trace, result := PreimageTrace(7, 16)
	proof, err := Prove(Preimage(16, result), trace)
	if err != nil {
		t.Fatal(err)
	}
	proof.Queries = proof.Queries[:queries-1]
	if Verify(Preimage(16, result), 16, proof) == nil {
		t.Error("accepted with a query fewer than the target needs")
	}
}
