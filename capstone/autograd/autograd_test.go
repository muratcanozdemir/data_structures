package autograd

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func random(rng *rand.Rand, rows, cols int) *Tensor {
	t := New(rows, cols)
	for i := range t.Data {
		t.Data[i] = rng.NormFloat64()
	}
	return t
}

// check compares the gradient Backward gives with that measured by moving each
// input a little and seeing how the result changes.
func check(t *testing.T, name string, inputs []*Tensor, sample int, f func(*Tape) *Tensor) {
	t.Helper()
	rng := rand.New(rand.NewPCG(9, 9))
	// Weigh the outputs unevenly, so that no error can cancel.
	var weights *Tensor
	loss := func(tape *Tape) *Tensor {
		out := f(tape)
		if weights == nil {
			weights = random(rng, out.Cols, 1)
		}
		rows := New(1, out.Rows)
		for i := range rows.Data {
			rows.Data[i] = 1 / float64(i+1)
		}
		return tape.MatMul(rows, tape.MatMul(out, weights))
	}
	for _, x := range inputs {
		clear(x.Grad)
	}
	tape := &Tape{}
	tape.Backward(loss(tape))
	for n, x := range inputs {
		places := rng.Perm(len(x.Data))
		for _, i := range places[:min(sample, len(places))] {
			const h = 1e-5
			was := x.Data[i]
			x.Data[i] = was + h
			up := loss(&Tape{}).Data[0]
			x.Data[i] = was - h
			down := loss(&Tape{}).Data[0]
			x.Data[i] = was
			want := (up - down) / (2 * h)
			if math.Abs(x.Grad[i]-want) > 1e-5*(1+math.Abs(want)) {
				t.Fatalf("%s: input %d element %d: gradient %g, measured %g", name, n, i, x.Grad[i], want)
			}
		}
	}
}

func TestGradients(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	a, b, c := random(rng, 4, 3), random(rng, 3, 5), random(rng, 4, 3)
	row, square := random(rng, 1, 3), random(rng, 4, 4)
	for name, f := range map[string]struct {
		in []*Tensor
		do func(*Tape) *Tensor
	}{
		"matmul":     {[]*Tensor{a, b}, func(t *Tape) *Tensor { return t.MatMul(a, b) }},
		"add":        {[]*Tensor{a, c}, func(t *Tape) *Tensor { return t.Add(a, c) }},
		"add a row":  {[]*Tensor{a, row}, func(t *Tape) *Tensor { return t.Add(a, row) }},
		"mul a row":  {[]*Tensor{a, row}, func(t *Tape) *Tensor { return t.Mul(a, row) }},
		"used twice": {[]*Tensor{a}, func(t *Tape) *Tensor { return t.Add(a, a) }},
		"scale":      {[]*Tensor{a}, func(t *Tape) *Tensor { return t.Scale(a, -2.5) }},
		"gelu":       {[]*Tensor{a}, func(t *Tape) *Tensor { return t.GELU(a) }},
		"transpose":  {[]*Tensor{a}, func(t *Tape) *Tensor { return t.Transpose(a) }},
		"join":       {[]*Tensor{a, c}, func(t *Tape) *Tensor { return t.Join([]*Tensor{a, c, a}) }},
		"lookup":     {[]*Tensor{a}, func(t *Tape) *Tensor { return t.Lookup(a, []int{2, 0, 2}) }},
		"normalize":  {[]*Tensor{a}, func(t *Tape) *Tensor { return t.Normalize(a) }},
		"softmax":    {[]*Tensor{square}, func(t *Tape) *Tensor { return t.CausalSoftmax(square) }},
		"loss":       {[]*Tensor{a}, func(t *Tape) *Tensor { return t.CrossEntropy(a, []int{2, -1, 0, 1}) }},
	} {
		check(t, name, f.in, 100, f.do)
	}
}

// And through the whole model, at a few places of every parameter.
func TestModelGradients(t *testing.T) {
	m, err := NewModel(Config{Vocabulary: 5, Context: 4, Dim: 6, Heads: 2, Layers: 2, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	check(t, "model", m.params, 4, func(tape *Tape) *Tensor {
		return tape.CrossEntropy(m.Forward(tape, []int{1, 4, 0, 2}), []int{4, 0, 2, 3})
	})
}

// A position's output must not depend on what comes after it.
func TestCausal(t *testing.T) {
	m, _ := NewModel(Config{Vocabulary: 7, Context: 8, Dim: 8, Heads: 2, Layers: 2})
	a := m.Forward(&Tape{}, []int{1, 2, 3, 4, 5})
	b := m.Forward(&Tape{}, []int{1, 2, 3, 6, 0})
	for i := range 3 {
		if !slices.Equal(a.row(i), b.row(i)) {
			t.Errorf("position %d saw the future", i)
		}
	}
	if slices.Equal(a.row(3), b.row(3)) {
		t.Error("position 3 did not see itself")
	}
}

const letters, length = 5, 3

// reversal is a string, a separator, and the string backwards; only the
// backwards part is to be predicted.
func reversal(rng *rand.Rand) Example {
	s := make([]int, length)
	for i := range s {
		s[i] = rng.IntN(letters)
	}
	full := append(append([]int{}, s...), letters)
	for i := range s {
		full = append(full, s[length-1-i])
	}
	e := Example{Tokens: full[:len(full)-1]}
	for i := range e.Tokens {
		target := -1
		if i >= length {
			target = full[i+1]
		}
		e.Targets = append(e.Targets, target)
	}
	return e
}

func train(t *testing.T, noAttention bool) (first, last, right float64) {
	t.Helper()
	m, err := NewModel(Config{Vocabulary: letters + 1, Context: 2 * length, Dim: 16, Heads: 2, Layers: 1, NoAttention: noAttention, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	tr := &Trainer{Model: m, Rate: 0.01}
	rng := rand.New(rand.NewPCG(2, 2))
	for step := range 150 {
		batch := make([]Example, 8)
		for i := range batch {
			batch[i] = reversal(rng)
		}
		loss, err := tr.Step(batch)
		if err != nil {
			t.Fatal(err)
		}
		if step == 0 {
			first = loss
		}
		last = loss
	}
	const trials = 100
	for range trials {
		e := reversal(rng)
		got := m.Generate(e.Tokens[:length+1], length, 0, nil)
		if slices.Equal(got, e.Targets[length:]) {
			right++
		}
	}
	return first, last, right / trials
}

// The model learns to reverse, and cannot without attention: the first letter
// to write is the last one read, and nothing else can carry it there.
func TestLearnsToReverse(t *testing.T) {
	first, last, right := train(t, false)
	t.Logf("loss %.2f to %.3f, %.0f%% right", first, last, 100*right)
	if last > 0.1 || right < 0.95 {
		t.Errorf("did not learn: loss %.3f, %.0f%% right", last, 100*right)
	}
	_, last, right = train(t, true)
	t.Logf("without attention: loss %.3f, %.0f%% right", last, 100*right)
	if right > 0.1 || last < 0.5 {
		t.Errorf("learned without attention: loss %.3f, %.0f%% right", last, 100*right)
	}
}

func TestGenerate(t *testing.T) {
	m, _ := NewModel(Config{Vocabulary: 4, Context: 2, Dim: 4, Heads: 1, Layers: 1})
	rng := rand.New(rand.NewPCG(5, 5))
	seen := map[int]bool{}
	// Longer than the context: only the end is looked at.
	for _, id := range m.Generate([]int{0, 1, 2}, 100, 10, rng) {
		seen[id] = true
	}
	if len(seen) != 4 {
		t.Error("at a high temperature, every token should turn up:", seen)
	}
}

func TestBadUse(t *testing.T) {
	if _, err := NewModel(Config{Vocabulary: 4, Context: 2, Dim: 5, Heads: 2}); err == nil {
		t.Error("5 numbers split between 2 heads")
	}
	m, _ := NewModel(Config{Vocabulary: 4, Context: 2, Dim: 4, Heads: 1})
	if _, err := (&Trainer{Model: m}).Step(nil); err == nil {
		t.Error("learned from nothing")
	}
	if m.Parameters() != 4*4+2*4+4+4+4*4 {
		t.Error(m.Parameters())
	}
	defer func() {
		if recover() == nil {
			t.Error("shapes that do not fit")
		}
	}()
	(&Tape{}).MatMul(New(2, 3), New(2, 3))
}
