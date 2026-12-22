package symex

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/sat"
	"github.com/muratcanozdemir/data_structures/capstone/zkc"
	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

//go:fix inline
func ptr(n uint32) *uint32 { return new(n) }

func parse(t *testing.T, src string) zkvm.Program {
	t.Helper()
	p, err := zkvm.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func file(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

func interesting(rng *rand.Rand) uint32 {
	switch rng.IntN(4) {
	case 0:
		return uint32(rng.IntN(4))
	case 1:
		return ^uint32(rng.IntN(4))
	case 2:
		return 1 << rng.IntN(32)
	}
	return rng.Uint32()
}

// The circuits against the processor, both on constants, where they must fold
// away, and on unknowns that are then fixed, where the solver must agree.
func TestArithmetic(t *testing.T) {
	c := newCircuit()
	x, y := c.unknown(), c.unknown()
	operations := func(x, y word) []word {
		difference, borrow := c.sub(x, y)
		return []word{c.add(x, y), difference, c.mul(x, y), flag(borrow), flag(c.equal(x, y))}
	}
	symbolic := operations(x, y)
	rng := rand.New(rand.NewPCG(3, 3))
	for n := range 300 {
		a, b := interesting(rng), interesting(rng)
		if n%5 == 0 {
			b = a
		}
		bit01 := func(v bool) uint32 {
			if v {
				return 1
			}
			return 0
		}
		want := []uint32{a + b, a - b, a * b, bit01(a < b), bit01(a == b)}
		folded := operations(constant(a), constant(b))
		for i, w := range folded {
			if got, known := w.value(); !known || got != want[i] {
				t.Fatalf("operation %d on %d, %d: %d %v, want %d", i, a, b, got, known, want[i])
			}
		}
		if c.solver.Solve(c.equal(x, constant(a)), c.equal(y, constant(b))) != sat.Sat {
			t.Fatalf("%d, %d cannot be", a, b)
		}
		for i, w := range symbolic {
			if got := c.read(w); got != want[i] {
				t.Fatalf("operation %d on unknowns fixed to %d, %d: %d, want %d", i, a, b, got, want[i])
			}
		}
	}
}

// program writes a random program over two inputs and a secret, with branches
// forward and accesses to a little memory.
func program(rng *rand.Rand) string {
	var out strings.Builder
	out.WriteString("outputs 3\nsecret r2\nli r7, 3\n")
	register := func() int { return rng.IntN(6) }
	labels := 0
	var open []int
	for range 4 + rng.IntN(14) {
		d, a, b := register(), register(), register()
		switch rng.IntN(12) {
		case 0:
			fmt.Fprintf(&out, "li r%d, %d\n", d, interesting(rng))
		case 1:
			fmt.Fprintf(&out, "add r%d, r%d, r%d\n", d, a, b)
		case 2:
			fmt.Fprintf(&out, "sub r%d, r%d, r%d\n", d, a, b)
		case 3:
			fmt.Fprintf(&out, "mul r%d, r%d, r7\n", d, a)
		case 4:
			fmt.Fprintf(&out, "lt r%d, r%d, r%d\n", d, a, b)
		case 5:
			fmt.Fprintf(&out, "eq r%d, r%d, r%d\n", d, a, b)
		case 6, 7:
			fmt.Fprintf(&out, "%s r%d, l%d\n", []string{"jz", "jnz"}[rng.IntN(2)], a, labels)
			open = append(open, labels)
			labels++
		case 8:
			if len(open) > 0 {
				fmt.Fprintf(&out, "l%d:\n", open[len(open)-1])
				open = open[:len(open)-1]
			}
		case 9:
			// Mostly an address inside the memory, sometimes any at all.
			if rng.IntN(4) > 0 {
				fmt.Fprintf(&out, "lt r6, r%d, r7\nstore r6, r%d\n", a, b)
			} else {
				fmt.Fprintf(&out, "store r%d, r%d\n", a, b)
			}
		case 10:
			fmt.Fprintf(&out, "lt r6, r%d, r7\nload r%d, r6\n", a, d)
		case 11:
			fmt.Fprintf(&out, "secret r%d\n", d)
		}
	}
	for _, l := range open {
		fmt.Fprintf(&out, "l%d:\n", l)
	}
	return out.String()
}

// For any concrete inputs exactly one path's condition holds, and that path's
// outputs, or failure, are what running the program gives.
func TestAgainstRunning(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 4))
	programs, forked, faults := 0, 0, 0
	for n := range 250 {
		src := program(rng)
		p := parse(t, src)
		s, err := newSession([]*uint32{nil, nil}, Limits{Conflicts: 2000})
		if err != nil {
			t.Fatal(err)
		}
		found, complete, err := s.explore(p, nil)
		if errors.Is(err, ErrTooHard) {
			continue
		}
		if err != nil || !complete || len(found) == 0 {
			t.Fatalf("program %d: %d paths, %v %v\n%s", n, len(found), complete, err, src)
		}
		programs++
		if len(found) > 1 {
			forked++
		}
		check := func(inputs, secrets []uint32) {
			for len(secrets) < len(s.secrets) {
				secrets = append(secrets, interesting(rng))
			}
			fixed := []bit{}
			for i, w := range s.inputs {
				fixed = append(fixed, s.c.equal(w, constant(inputs[i])))
			}
			for i, w := range s.secrets {
				fixed = append(fixed, s.c.equal(w, constant(secrets[i])))
			}
			out, runErr := p.Run(inputs, secrets)
			taken := 0
			for _, path := range found {
				ok, err := s.possible(append(slices.Clone(path.condition), fixed...))
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					continue
				}
				taken++
				got := s.example(path.secrets, path.outputs).Outputs
				if (path.End == BadAddress) != (runErr != nil) || runErr == nil && !slices.Equal(got, out) {
					t.Fatalf("program %d on %v %v: path says %v %v, running %v %v\n%s", n, inputs, secrets, path.End, got, out, runErr, src)
				}
			}
			if taken != 1 {
				t.Fatalf("program %d on %v %v: %d paths\n%s", n, inputs, secrets, taken, src)
			}
		}
		for _, path := range found {
			if path.End == BadAddress {
				faults++
			}
			check(path.Example.Inputs, slices.Clone(path.Example.Secrets))
		}
		for range 4 {
			check([]uint32{interesting(rng), interesting(rng)}, nil)
		}
	}
	if programs < 200 || forked < 50 || faults < 10 {
		t.Errorf("%d programs, %d with several paths, %d faults: the test is too weak", programs, forked, faults)
	}
}

func TestFactor(t *testing.T) {
	source := file(t, "../zkvm/programs/factor.asm")
	p := parse(t, source)
	example, complete, err := Find(p, []*uint32{new(uint32(3127))}, []*uint32{new(uint32(1))}, Limits{})
	if err != nil || !complete || example == nil || example.Secrets[0]*example.Secrets[1] != 3127 || min(example.Secrets[0], example.Secrets[1]) != 53 {
		t.Fatalf("%+v %v %v", example, complete, err)
	}
	// A prime has none: no secrets whatever make the program say yes.
	example, complete, err = Find(p, []*uint32{new(uint32(251))}, []*uint32{new(uint32(1))}, Limits{})
	if err != nil || !complete || example != nil {
		t.Fatalf("251: %+v %v %v", example, complete, err)
	}
	// Forget to rule out 1, and the solver finds the hole: a "proof" of
	// factors that anyone can give.
	hole := parse(t, strings.NewReplacer("lt r5, r3, r1", "li r5, 1", "lt r5, r3, r2", "li r5, 1").Replace(source))
	example, _, err = Find(hole, []*uint32{new(uint32(251))}, []*uint32{new(uint32(1))}, Limits{})
	if err != nil || example == nil || !slices.Contains(example.Secrets, 1) {
		t.Fatalf("%+v %v", example, err)
	}
}

// The two compilers of zkc must give programs that agree on all secrets.
func TestCompilersAgree(t *testing.T) {
	for _, c := range []struct {
		name   string
		inputs []*uint32
	}{
		{"factor", []*uint32{nil}},
		{"fib", []*uint32{new(uint32(30))}},
		{"median", []*uint32{new(uint32(3))}},
	} {
		source := file(t, "../zkc/programs/"+c.name+".zk")
		direct, err := zkc.Compile(source)
		if err != nil {
			t.Fatal(err)
		}
		optimized, _, err := zkc.Optimized(source)
		if err != nil {
			t.Fatal(err)
		}
		d, complete, err := Compare(parse(t, direct), parse(t, optimized), c.inputs, Limits{})
		if err != nil || !complete || d != nil {
			t.Errorf("%s: %+v %v %v", c.name, d, complete, err)
		}
	}
}

func TestDifferences(t *testing.T) {
	const max = "lt r2, r0, r1\njz r2, done\nmov r0, r1\ndone:"
	// Wrong only where the two are equal and not zero.
	const wrong = "eq r3, r0, r1\njz r3, plain\njz r0, plain\nli r0, 0\nhalt\nplain:\n" + max
	d, _, err := Compare(parse(t, max), parse(t, wrong), []*uint32{nil, nil}, Limits{})
	if err != nil || d == nil || d.Inputs[0] != d.Inputs[1] || d.Inputs[0] == 0 || d.First.Example.Outputs[0] == d.Second.Example.Outputs[0] {
		t.Fatalf("%+v %v", d, err)
	}
	// One fails where the other does not.
	d, _, err = Compare(parse(t, "li r0, 1"), parse(t, "load r1, r0\nli r0, 1"), []*uint32{nil}, Limits{})
	if err != nil || d == nil || d.Second.End != BadAddress || d.Inputs[0] < zkvm.Addresses {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestLimits(t *testing.T) {
	// A loop with an unknown count has a path for every number: cut off.
	fib := parse(t, file(t, "../zkvm/programs/fib.asm"))
	found, complete, err := Explore(fib, []*uint32{nil}, Limits{Paths: 5})
	if err != nil || complete || len(found) != 5 {
		t.Fatalf("%d paths %v %v", len(found), complete, err)
	}
	// The shortest come first: n = 0, 1, 2 and so on.
	for n, path := range found {
		out, err := fib.Run(path.Example.Inputs, nil)
		if err != nil || path.End != Halted || path.Example.Inputs[0] != uint32(n) || !slices.Equal(out, path.Example.Outputs) {
			t.Fatalf("path %d, %v: %v %v", n, path.Example, out, err)
		}
	}
	found, complete, err = Explore(parse(t, "l:\njmp l"), nil, Limits{Steps: 10})
	if err != nil || complete || len(found) != 1 || found[0].End != TooLong || found[0].End.String() != "cut off" {
		t.Fatalf("%+v %v %v", found, complete, err)
	}
	// Two multipliers that are equal but not alike are hard to prove so.
	left := parse(t, "add r3, r1, r2\nmul r0, r0, r3")
	right := parse(t, "mul r3, r0, r1\nmul r4, r0, r2\nadd r0, r3, r4")
	if _, _, err := Compare(left, right, []*uint32{nil, nil, nil}, Limits{Conflicts: 100}); !errors.Is(err, ErrTooHard) {
		t.Errorf("%v", err)
	}
	one := parse(t, "halt")
	if _, _, err := Find(one, nil, []*uint32{nil, nil}, Limits{}); err == nil {
		t.Error("two outputs wanted of one")
	}
	if _, _, err := Compare(one, parse(t, "outputs 2"), nil, Limits{}); err == nil {
		t.Error("different outputs compared")
	}
	nine := make([]*uint32, 9)
	_, _, e1 := Explore(one, nine, Limits{})
	_, _, e2 := Find(one, nine, nil, Limits{})
	_, _, e3 := Compare(one, one, nine, Limits{})
	if e1 == nil || e2 == nil || e3 == nil {
		t.Error("nine inputs accepted")
	}
}
