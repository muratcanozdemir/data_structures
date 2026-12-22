package ssa_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/ssa"
	"github.com/muratcanozdemir/data_structures/capstone/zkc"
	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

// generator writes random zkc programs that are sure to stop.
type generator struct {
	rng   *rand.Rand
	out   strings.Builder
	vars  []string // u32 variables in reach
	names int
}

func (g *generator) number(depth int) string {
	if depth == 0 || g.rng.IntN(3) == 0 {
		switch g.rng.IntN(6) {
		case 0:
			return fmt.Sprint(g.rng.IntN(4))
		case 1:
			return "a[" + fmt.Sprint(g.rng.IntN(4)) + "]"
		}
		return g.vars[g.rng.IntN(len(g.vars))]
	}
	op := []string{"+", "-", "*"}[g.rng.IntN(3)]
	return "(" + g.number(depth-1) + " " + op + " " + g.number(depth-1) + ")"
}

func (g *generator) condition(depth int) string {
	switch {
	case depth > 0 && g.rng.IntN(5) == 0:
		return "!(" + g.condition(depth-1) + ")"
	case depth > 0 && g.rng.IntN(5) == 0:
		return "(" + g.condition(depth-1) + []string{" && ", " || "}[g.rng.IntN(2)] + g.condition(depth-1) + ")"
	}
	op := []string{"==", "!=", "<", "<=", ">", ">="}[g.rng.IntN(6)]
	return g.number(depth) + " " + op + " " + g.number(depth)
}

func (g *generator) block(depth, statements int) {
	reach := len(g.vars)
	for range 1 + g.rng.IntN(statements) {
		switch g.rng.IntN(8) {
		case 0:
			g.names++
			name := fmt.Sprint("v", g.names)
			fmt.Fprintf(&g.out, "let %s = %s\n", name, g.number(2))
			g.vars = append(g.vars, name)
		case 1:
			fmt.Fprintf(&g.out, "a[%d] = %s\n", g.rng.IntN(4), g.number(2))
		case 2:
			if depth > 0 {
				fmt.Fprintf(&g.out, "if %s {\n", g.condition(1))
				g.block(depth-1, statements)
				if g.rng.IntN(2) == 0 {
					g.out.WriteString("} else {\n")
					g.block(depth-1, statements)
				}
				g.out.WriteString("}\n")
			}
		case 3:
			if depth > 0 { // the counter is not among the variables assigned
				g.names++
				i := fmt.Sprint("i", g.names)
				fmt.Fprintf(&g.out, "let %s = 0\nwhile %s < %d {\n", i, i, g.rng.IntN(4))
				g.block(depth-1, statements)
				fmt.Fprintf(&g.out, "%s = %s + 1\n}\n", i, i)
			}
		default:
			fmt.Fprintf(&g.out, "%s = %s\n", g.vars[g.rng.IntN(len(g.vars))], g.number(2))
		}
	}
	g.vars = g.vars[:reach]
}

func program(seed uint64, size int) string {
	g := &generator{rng: rand.New(rand.NewPCG(seed, 1)), vars: []string{"x", "y"}}
	g.out.WriteString("input x, y\nlet a: [4]u32\n")
	for i := range g.rng.IntN(size) {
		name := fmt.Sprint("s", i)
		fmt.Fprintf(&g.out, "let %s = %s\n", name, []string{"secret()", "x + y", "3", "x * x"}[g.rng.IntN(4)])
		g.vars = append(g.vars, name)
	}
	g.block(2, 1+size/2)
	var results []string
	for range 1 + g.rng.IntN(4) {
		results = append(results, g.number(2))
	}
	if g.rng.IntN(2) == 0 { // everything declared at the top is still wanted
		results[0] = strings.Join(g.vars, " + ")
	}
	fmt.Fprintf(&g.out, "output %s\n", strings.Join(results, ", "))
	return g.out.String()
}

var secrets = slices.Repeat([]uint32{7, 0, 1 << 31, 3, 12, 5}, 10)

// The function as built, the function after the passes, the assembly made from
// either, and the direct compiler must all give the same results.
func TestAgainstDirectCompiler(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 9))
	compared, direct, spills := 0, 0, 0
	for seed := range uint64(600) {
		src := program(seed, 2+int(seed%14))
		inputs := []uint32{rng.Uint32N(5), rng.Uint32()}
		f, err := zkc.Lower(src)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, src)
		}
		want, err := f.Run(inputs, secrets, 100_000)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, src)
		}
		check := func(how string, got []uint32, err error) {
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("seed %d, %s: %v %v, want %v\n%s\n%s", seed, how, got, err, want, src, f)
			}
		}
		// run assembles and runs, and skips what the machine is too small for.
		run := func(how, asm string) bool {
			p, err := zkvm.Parse(asm)
			if err != nil {
				if strings.Contains(err.Error(), "too long") {
					return false
				}
				t.Fatalf("seed %d, %s: %v\n%s\n%s", seed, how, err, src, asm)
			}
			got, err := p.Run(inputs, secrets)
			if err != nil && strings.Contains(err.Error(), "no halt") {
				return false
			}
			check(how+"\n"+asm, got, err)
			return true
		}
		if asm, _, err := ssa.Compile(f); err == nil {
			run("unoptimized", asm)
		}
		ssa.Optimize(f)
		got, err := f.Run(inputs, secrets, 100_000)
		check("after the passes", got, err)
		asm, stats, err := ssa.Compile(f)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, src)
		}
		if run("optimized", asm) {
			compared++
			spills += stats.Spills
		}
		if asm, err := zkc.Compile(src); err == nil && run("direct", asm) {
			direct++
		}
	}
	t.Logf("%d run, %d by the direct compiler too, %d spills", compared, direct, spills)
	if compared < 200 || direct < 80 || spills < 40 {
		t.Errorf("%d run, %d by the direct compiler, %d spills: the test is too weak", compared, direct, spills)
	}
}

func TestPrograms(t *testing.T) {
	for _, name := range []string{"factor", "fib", "median"} {
		src, err := os.ReadFile("../zkc/programs/" + name + ".zk")
		if err != nil {
			t.Fatal(err)
		}
		inputs, secret := []uint32{10}, []uint32{5, 9, 2, 8, 1, 7, 3, 6, 4, 0}
		if name == "factor" {
			inputs, secret = []uint32{91}, []uint32{7, 13}
		}
		run := func(asm string) []uint32 {
			p, err := zkvm.Parse(asm)
			if err != nil {
				t.Fatalf("%s: %v\n%s", name, err, asm)
			}
			out, err := p.Run(inputs, secret)
			if err != nil {
				t.Fatalf("%s: %v\n%s", name, err, asm)
			}
			return out
		}
		plain, err := zkc.Compile(string(src))
		if err != nil {
			t.Fatal(err)
		}
		better, stats, err := zkc.Optimized(string(src))
		if err != nil {
			t.Fatal(err)
		}
		if a, b := run(plain), run(better); !slices.Equal(a, b) {
			t.Errorf("%s: %v directly, %v optimized", name, a, b)
		}
		if count := strings.Count(plain, "\t"); stats.Instructions > count {
			t.Errorf("%s: %d instructions, %d directly:\n%s", name, stats.Instructions, count, better)
		}
	}
}

func optimized(t *testing.T, src string) *ssa.Func {
	t.Helper()
	f, err := zkc.Lower(src)
	if err != nil {
		t.Fatal(err)
	}
	ssa.Optimize(f)
	return f
}

func TestPasses(t *testing.T) {
	for what, c := range map[string]struct {
		src  string
		most int // instructions left
	}{
		"constants":         {"let a = 2 + 3 * 4\nlet b = a - 14\noutput b", 1},
		"identities":        {"input x\noutput (x + 0) * 1 - 0", 1},
		"dead code":         {"input x\nlet unused = x * x + 7\noutput x", 1},
		"computed twice":    {"input x, y\noutput x * y + y * x", 4},
		"a branch known":    {"input x\nlet a = x\nif 1 < 2 { a = 5 } else { a = x * x }\noutput a", 3},
		"a loop not run":    {"input x\nwhile false { x = x + 1 }\noutput x", 2},
		"same both ways":    {"input x\nlet a = 0\nif x < 3 { a = 1 } else { a = 1 }\noutput a", 4},
		"unchanged in loop": {"input x, n\nlet i = 0\nwhile i < n { x = x\ni = i + 1 }\noutput x", 7},
	} {
		if f := optimized(t, c.src); f.Count() > c.most {
			t.Errorf("%s: %d instructions, want %d at most\n%s", what, f.Count(), c.most, f)
		}
	}
	// A secret that nothing uses is still taken.
	f := optimized(t, "let skipped = secret()\noutput secret()")
	if got, err := f.Run(nil, []uint32{1, 2}, 10); err != nil || got[0] != 2 {
		t.Errorf("%v %v\n%s", got, err, f)
	}
	if !strings.Contains(f.String(), "secret") || !strings.Contains(f.String(), "return") {
		t.Error(f)
	}
}

// A load that may be outside the memory stops a run, so it stays even when
// nothing reads what it loads.
func TestUnusedLoadStillTraps(t *testing.T) {
	src := "let a: [4]u32\nlet unused = a[secret()]\noutput 1"
	f := optimized(t, src)
	if _, err := f.Run(nil, []uint32{1 << 20}, 10); err == nil {
		t.Errorf("the load is gone\n%s", f)
	}
	// One that is surely inside can go.
	if f := optimized(t, "let a: [4]u32\nlet unused = a[3]\noutput 1"); f.Count() > 1 {
		t.Errorf("an unused load is kept\n%s", f)
	}
}

// More variables than registers: the direct compiler gives up.
// Variables that trade places round a loop make copies that go in a circle.
func TestSwapInLoop(t *testing.T) {
	src := `input n
let a = 1
let b = 2
let c = 3
while n != 0 {
	let t = a
	a = b
	b = c
	c = t
	n = n - 1
}
output a, b, c`
	asm, _, err := zkc.Optimized(src)
	if err != nil {
		t.Fatal(err)
	}
	p, err := zkvm.Parse(asm)
	if err != nil {
		t.Fatal(err)
	}
	for n, want := range [][]uint32{{1, 2, 3}, {2, 3, 1}, {3, 1, 2}, {1, 2, 3}} {
		if got, err := p.Run([]uint32{uint32(n)}, nil); err != nil || !slices.Equal(got, want) {
			t.Errorf("%d turns: %v %v, want %v\n%s", n, got, err, want, asm)
		}
	}
}

func TestSpilling(t *testing.T) {
	var src strings.Builder
	var names []string
	for i := range 14 {
		fmt.Fprintf(&src, "let v%d = secret()\n", i)
		names = append(names, fmt.Sprint("v", i))
	}
	fmt.Fprintf(&src, "output %s\n", strings.Join(names, " + "))
	if _, err := zkc.Compile(src.String()); err == nil {
		t.Fatal("the direct compiler managed")
	}
	asm, stats, err := zkc.Optimized(src.String())
	if err != nil {
		t.Fatal(err)
	}
	p, err := zkvm.Parse(asm)
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Run(nil, secrets)
	want := uint32(0)
	for _, s := range secrets[:14] {
		want += s
	}
	if err != nil || out[0] != want || stats.Spills == 0 {
		t.Errorf("%v %v, want %d, with %d spills\n%s", out, err, want, stats.Spills, asm)
	}
}

func TestErrors(t *testing.T) {
	for _, src := range []string{"let", "output nothing", "output 1, 2, 3, 4, 5, 6, 7, 8, 9"} {
		if _, _, err := zkc.Optimized(src); err == nil {
			t.Errorf("%q was accepted", src)
		}
	}
	b := ssa.NewBuilder()
	if _, err := b.Finish(); err == nil {
		t.Error("an unfinished function was accepted")
	}
}
