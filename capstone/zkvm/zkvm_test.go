package zkvm

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

func parse(t *testing.T, source string) Program {
	t.Helper()
	p, err := Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// everything uses each instruction, with carries, borrows, jumps both taken and
// not, and memory read before and after it is written.
const everything = `
	outputs 8
	li r1, 0xffffffff
	li r2, 2
	add r3, r1, r2      ; carries: 1
	sub r4, r2, r1      ; borrows: 3
	mul r5, r1, r1      ; 1
	mul r6, r2, r2      ; 4
	lt r7, r2, r1
	eq r0, r7, r5
	load r3, r6         ; never written: 0
	store r6, r1
	load r3, r6
	store r6, r2
	load r4, r6
	li r5, 65535
	store r5, r1
	load r7, r5
	secret r5
	li r0, 3
	li r1, 0
	li r2, 1
loop:
	add r1, r1, r0
	sub r0, r0, r2
	jnz r0, loop
	jz r0, over
	li r1, 100
over:
	jz r1, over         ; not taken
	jnz r0, over        ; not taken
	lt r6, r1, r2
	eq r2, r1, r0
	mov r0, r1
	jmp end
	li r0, 100
end:
	halt
`

var everythingOutputs = []uint32{6, 6, 0, 0xffffffff, 2, 77, 0, 0xffffffff}

func TestRun(t *testing.T) {
	got, err := parse(t, everything).Run(nil, []uint32{77})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, everythingOutputs) {
		t.Errorf("registers %v, want %v", got, everythingOutputs)
	}
}

func TestBadPrograms(t *testing.T) {
	for _, source := range []string{
		"nop", "li r1", "li r8, 1", "li x1, 1", "li r1, 4294967296", "li r1, -1",
		"jmp nowhere", "a:\na:", strings.Repeat("halt\n", maxProgram),
	} {
		if _, err := Parse(source); err == nil {
			t.Errorf("%q assembled", source)
		}
	}
	for _, source := range []string{
		"li r1, 65536\nload r0, r1", "li r1, 65536\nstore r1, r1", "secret r0", "a: \njmp a",
	} {
		if _, err := parse(t, source).Run(nil, nil); err == nil {
			t.Errorf("%q ran", source)
		}
	}
}

// check reads the claim off the last row, as a cheating prover would.
func (p Program) check(rows [][]stark.Elem, inputs []uint32) error {
	outputs := make([]uint32, p.outputs)
	for k := range outputs {
		outputs[k] = uint32(rows[len(rows)-1][len(p.code)+registers+k])
	}
	return stark.Check(p.air(len(rows), inputs, outputs), rows)
}

func TestHonestRunsSatisfyTheRules(t *testing.T) {
	p := parse(t, everything)
	steps, err := p.execute(nil, []uint32{77})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.check(p.trace(steps), nil); err != nil {
		t.Fatal(err)
	}
	// Random programs without jumps, over awkward numbers.
	r := rand.New(rand.NewPCG(1, 2))
	awkward := []uint32{0, 1, 2, 3, 65535, 65536, 1<<31 - 1, 1 << 31, 1<<32 - 2, 1<<32 - 1}
	for range 200 {
		var source strings.Builder
		for range 40 {
			d, a, b := r.IntN(8), r.IntN(8), r.IntN(8)
			switch op := []string{"li", "add", "sub", "mul", "lt", "eq", "mov", "load", "store"}[r.IntN(9)]; op {
			case "li":
				fmt.Fprintf(&source, "li r%d, %d\n", d, awkward[r.IntN(len(awkward))])
			case "mov":
				fmt.Fprintf(&source, "mov r%d, r%d\n", d, a)
			case "load", "store":
				// A low address, so that they meet.
				fmt.Fprintf(&source, "li r7, %d\n", r.IntN(3))
				if op == "load" {
					fmt.Fprintf(&source, "load r%d, r7\n", d)
				} else {
					fmt.Fprintf(&source, "store r7, r%d\n", a)
				}
			default:
				fmt.Fprintf(&source, "%s r%d, r%d, r%d\n", op, d, a, b)
			}
			if strings.Count(source.String(), "\n") >= maxProgram-3 {
				break
			}
		}
		q := parse(t, source.String())
		steps, err := q.execute(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := q.check(q.trace(steps), nil); err != nil {
			t.Fatalf("%v\n%s", err, source.String())
		}
	}
}

func TestProveAndVerify(t *testing.T) {
	p := parse(t, everything)
	claim, proof, err := Prove(p, []uint32{1, 2, 3}, []uint32{77})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(claim.Outputs, everythingOutputs) || claim.Steps != 64 {
		t.Fatalf("claim %+v", claim)
	}
	if err := Verify(p, claim, proof); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Program, *Claim){
		"an output":       func(_ *Program, c *Claim) { c.Outputs = slices.Clone(c.Outputs); c.Outputs[5]++ },
		"fewer outputs":   func(_ *Program, c *Claim) { c.Outputs = c.Outputs[:7] },
		"an input":        func(_ *Program, c *Claim) { c.Inputs = []uint32{1, 2, 4} },
		"fewer inputs":    func(_ *Program, c *Claim) { c.Inputs = c.Inputs[:2] },
		"the length":      func(_ *Program, c *Claim) { c.Steps = 128 },
		"a bad length":    func(_ *Program, c *Claim) { c.Steps = 65 },
		"another program": func(q *Program, _ *Claim) { *q = parse(t, strings.Replace(everything, "li r2, 2", "li r2, 3", 1)) },
	} {
		q, c := p, claim
		change(&q, &c)
		if Verify(q, c, proof) == nil {
			t.Errorf("%s changed: verified", name)
		}
	}
}

// Registers that are not outputs may hold anything at the end.
func TestSecretsStayOut(t *testing.T) {
	p := parse(t, "secret r1\nsecret r2\nmul r0, r1, r2")
	claim, proof, err := Prove(p, nil, []uint32{1009, 2003})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(claim.Outputs, []uint32{1009 * 2003}) || Verify(p, claim, proof) != nil {
		t.Errorf("claim %+v", claim)
	}
	// The same claim, whoever's factors.
	claim2, proof2, err := Prove(p, nil, []uint32{2003, 1009})
	if err != nil || Verify(p, claim, proof2) != nil || !slices.Equal(claim2.Outputs, claim.Outputs) {
		t.Errorf("%v, %+v", err, claim2)
	}
}
