package zkc

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

func build(t *testing.T, source string) zkvm.Program {
	t.Helper()
	p, err := Build(source)
	if err != nil {
		t.Fatalf("%v\n%s", err, source)
	}
	return p
}

func file(t *testing.T, name string) zkvm.Program {
	t.Helper()
	source, err := os.ReadFile("programs/" + name + ".zk")
	if err != nil {
		t.Fatal(err)
	}
	return build(t, string(source))
}

func run(t *testing.T, p zkvm.Program, inputs, secrets []uint32, want ...uint32) {
	t.Helper()
	got, err := p.Run(inputs, secrets)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("inputs %v, secrets %v: got %v, %v, want %v", inputs, secrets, got, err, want)
	}
}

func TestPrograms(t *testing.T) {
	fib := file(t, "fib")
	a, b := uint32(0), uint32(1)
	for n := range uint32(60) {
		run(t, fib, []uint32{n}, nil, a)
		a, b = b, a+b
	}

	factor := file(t, "factor")
	const n = 1009 * 2003
	run(t, factor, []uint32{n}, []uint32{1009, 2003}, 1)
	run(t, factor, []uint32{n}, []uint32{1009, 2002}, 0)
	run(t, factor, []uint32{n}, []uint32{1, n}, 0)
	run(t, factor, []uint32{2}, []uint32{3, 1431655766}, 0) // the product wraps round to 2

	median := file(t, "median")
	r := rand.New(rand.NewPCG(5, 6))
	for count := 1; count <= 16; count++ {
		numbers := make([]uint32, count)
		for i := range numbers {
			numbers[i] = r.Uint32N(40) * 0x05000000
		}
		ordered := slices.Sorted(slices.Values(numbers))
		run(t, median, []uint32{uint32(count)}, numbers, ordered[0], ordered[(count-1)/2], ordered[count-1])
	}
}

// Each of these is run against what Go says it does.
func TestStatements(t *testing.T) {
	gcd := build(t, `
		input a, b
		while a != b {
			if a < b { b = b - a } else { a = a - b }
		}
		output a`)
	run(t, gcd, []uint32{48, 18}, nil, 6)
	run(t, gcd, []uint32{17, 5}, nil, 1)

	collatz := build(t, `
		input n
		let steps = 0
		while n != 1 {
			// n is odd when it is not twice anything: count down by twos.
			let m = n
			let odd = false
			while 1 < m {
				m = m - 2
			}
			odd = m == 1
			if odd { n = n * 3 + 1 } else {
				let half = 0
				let k = 0
				while k < n { k = k + 2  half = half + 1 }
				n = half
			}
			steps = steps + 1
		}
		output steps`)
	run(t, collatz, []uint32{6}, nil, 8)
	run(t, collatz, []uint32{7}, nil, 16)

	// else if, and a bool that is flipped.
	grade := build(t, `
		input x
		let flag = false
		let g = 0
		if x < 10 { g = 1 } else if x < 20 { g = 2 } else if x == 20 { g = 3 } else { g = 4 }
		flag = !flag
		if flag && !(g == 4) { g = g + 10 }
		output g`)
	for x, want := range map[uint32]uint32{5: 11, 15: 12, 20: 13, 99: 4} {
		run(t, grade, []uint32{x}, nil, want)
	}

	// The outputs may come from anywhere and in any order; some are already in place.
	run(t, build(t, "input a, b, c\noutput c, b, a"), []uint32{1, 2, 3}, nil, 3, 2, 1)
	run(t, build(t, "input a, b, c\noutput b, c, a, a + b"), []uint32{1, 2, 3}, nil, 2, 3, 1, 3)
	run(t, build(t, "input a\nlet x = 7\noutput x, a, 1, 2, 3, 4"), []uint32{9}, nil, 7, 9, 1, 2, 3, 4)
	run(t, build(t, "output 1, 2, 3, 4, 5, 6, 7, 8"), nil, nil, 1, 2, 3, 4, 5, 6, 7, 8)
	run(t, build(t, "output 1 < 2, 2 < 1"), nil, nil, 1, 0)

	// A scope gives its registers back.
	run(t, build(t, `
		input a
		let total = 0
		let i = 0
		while i < 4 { let u = i * a  total = total + u  i = i + 1 }
		if a != 0 { let v = a  let w = v + v  total = total + w }
		let z = 5
		output total + z`), []uint32{3}, nil, 3*(0+1+2+3)+6+5)

	// Arrays after the first sit at an offset; elements are separate.
	run(t, build(t, `
		input n
		let p: [4]u32
		let q: [4]u32
		let i = 0
		while i < 4 { p[i] = i + 1  q[i] = p[i] * n  i = i + 1 }
		output p[0] + p[3], q[1], q[3] - q[0]`), []uint32{10}, nil, 5, 20, 30)

	// Wrapping, as the machine does.
	run(t, build(t, "input a\noutput a + 1, a * a, 0 - a"), []uint32{0xffffffff}, nil, 0, 1, 1)
}

// An expression of a few inputs, made at random, gives what Go computes.
func TestRandomExpressions(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	type value struct {
		text string
		eval func(env [3]uint32) uint32
	}
	b2u := func(b bool) uint32 {
		if b {
			return 1
		}
		return 0
	}
	var number, truth func(depth int) value
	number = func(depth int) value {
		switch k := r.IntN(8); {
		case depth == 0 || k == 0:
			if r.IntN(3) == 0 {
				c := []uint32{0, 1, 2, 65535, 0xffffffff, r.Uint32()}[r.IntN(6)]
				return value{fmt.Sprint(c), func([3]uint32) uint32 { return c }}
			}
			i := r.IntN(3)
			return value{string(rune('a' + i)), func(env [3]uint32) uint32 { return env[i] }}
		default:
			l, rt := number(depth-1), number(depth-1)
			op := []string{"+", "-", "*"}[r.IntN(3)]
			return value{"(" + l.text + " " + op + " " + rt.text + ")", func(env [3]uint32) uint32 {
				x, y := l.eval(env), rt.eval(env)
				return map[string]uint32{"+": x + y, "-": x - y, "*": x * y}[op]
			}}
		}
	}
	truth = func(depth int) value {
		if depth == 0 || r.IntN(4) == 0 {
			if r.IntN(5) == 0 {
				c := r.IntN(2) == 0
				return value{fmt.Sprint(c), func([3]uint32) uint32 { return b2u(c) }}
			}
			l, rt := number(depth), number(depth)
			op := []string{"==", "!=", "<", "<=", ">", ">="}[r.IntN(6)]
			if r.IntN(4) == 0 {
				rt = value{"0", func([3]uint32) uint32 { return 0 }}
			}
			return value{"(" + l.text + " " + op + " " + rt.text + ")", func(env [3]uint32) uint32 {
				x, y := l.eval(env), rt.eval(env)
				return b2u(map[string]bool{"==": x == y, "!=": x != y, "<": x < y, "<=": x <= y, ">": x > y, ">=": x >= y}[op])
			}}
		}
		if r.IntN(3) == 0 {
			x := truth(depth - 1)
			return value{"!" + x.text, func(env [3]uint32) uint32 { return 1 - x.eval(env) }}
		}
		l, rt := truth(depth-1), truth(depth-1)
		op := []string{"&&", "||", "==", "!="}[r.IntN(4)]
		return value{"(" + l.text + " " + op + " " + rt.text + ")", func(env [3]uint32) uint32 {
			x, y := l.eval(env), rt.eval(env)
			return b2u(map[string]bool{"&&": x&y == 1, "||": x|y == 1, "==": x == y, "!=": x != y}[op])
		}}
	}
	built, tooBig := 0, 0
	for range 400 {
		e, start := number(r.IntN(4)), "0"
		if r.IntN(2) == 0 {
			e, start = truth(r.IntN(4)), "false"
		}
		// Inside a loop and an if, which use registers of their own, and set to a variable.
		source := fmt.Sprintf("input a, b, c\nlet x = %s\nlet i = 0\nwhile i < 2 {\n\tif i == 1 { x = %s }\n\ti = i + 1\n}\noutput x, %s", start, e.text, e.text)
		p, err := Build(source)
		if err != nil {
			if !strings.Contains(err.Error(), "out of registers") && !strings.Contains(err.Error(), "too long") && !strings.Contains(err.Error(), "63 instructions") {
				t.Fatalf("%v\n%s", err, source)
			}
			tooBig++
			continue
		}
		built++
		for range 5 {
			env := [3]uint32{r.Uint32N(4), r.Uint32(), r.Uint32N(70000)}
			want := e.eval(env)
			run(t, p, env[:], nil, want, want)
			if t.Failed() {
				t.Fatalf("env %v\n%s", env, source)
			}
		}
	}
	if built < 200 {
		t.Fatalf("only %d of the expressions fit the machine, and %d did not", built, tooBig)
	}
}

func TestErrors(t *testing.T) {
	for source, want := range map[string]string{
		"input a\noutput a +":                           "line 2",
		"input a\nlet x = true\noutput a + x":           "expected u32, found bool",
		"input a\nlet x: bool = 1\noutput a":            "is bool, but this is u32",
		"input a\nif a { a = 1 }\noutput a":             "a condition must be bool",
		"input a\nlet x = 1\nlet x = 2\noutput a":       "declared twice",
		"input a\nb = 1\noutput a":                      `no variable "b"`,
		"input a\noutput b":                             `no variable "b"`,
		"input a, a\noutput a":                          "twice",
		"input a\nlet v: [4]u32\noutput v":              "is an array",
		"input a\nlet v: [4]u32\nv = 1\noutput a":       "is an array",
		"input a\noutput a[0]":                          "is not an array",
		"input a\nlet v: [4]u32\noutput v[4]":           "4 elements",
		"input a\nlet v: [4]u32\nv[true] = 1\noutput a": "expected u32",
		"input a\nlet v: [70000]u32\noutput a":          "out of memory",
		"input a\nlet x = 1\noutput a\nx = 2":           "output must be the last",
		"input a\noutput a\noutput a":                   "output must be the last",
		"input a\nif a == 0 { output a }\noutput a":     "output must be the last",
		"input a":                                           "no output",
		"input a\nwhile a < 3 {\n a = a + 1":                "not closed",
		"input a\noutput a # 2":                             "unexpected",
		"input a\nlet x = 99999999999\noutput x":            "32-bit",
		"input a\noutput a, a, a, a, a, a, a, a, a":         "at most 8 outputs",
		"input a, b, c, d, e, f, g, h, i\noutput a":         "at most 8 inputs",
		"input a\nif a == a { a = 1 } else a = 2\noutput a": "expected",
		"input a\nlet while = 1\noutput a":                  "expected a name",
		"input a\nlet x = (1 + 2\noutput x":                 `expected ")"`,
		"input a\nlet x = a == true\noutput x":              "expected u32, found bool",
		"input a\nlet x = true && 1\noutput a":              "expected bool, found u32",
		"input a, b, c, d\nlet e = 1\nlet f = 2\nlet g = 3\nlet h = 4\nlet i = 5\noutput a": "out of registers",
	} {
		_, err := Compile(source)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", source, err, want)
		}
	}
	// 63 instructions is all the machine takes.
	var long strings.Builder
	long.WriteString("input a\nlet x = 0\n")
	for range 70 {
		long.WriteString("x = x + a\n")
	}
	long.WriteString("output x")
	if _, err := Build(long.String()); err == nil || !strings.Contains(err.Error(), "63 instructions") {
		t.Errorf("a long program: %v", err)
	}
}

// What the compiler makes can be proved, and the proof says what the source computes.
func TestProve(t *testing.T) {
	p := file(t, "fib")
	claim, proof, err := zkvm.Prove(p, []uint32{20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(claim.Outputs, []uint32{6765}) {
		t.Fatalf("claim %+v", claim)
	}
	if err := zkvm.Verify(p, claim, proof); err != nil {
		t.Fatal(err)
	}
	claim.Outputs = []uint32{6766}
	if zkvm.Verify(p, claim, proof) == nil {
		t.Error("a false output verified")
	}

	// A secret stays out of the claim.
	factor := file(t, "factor")
	claim, proof, err = zkvm.Prove(factor, []uint32{1009 * 2003}, []uint32{1009, 2003})
	if err != nil || !slices.Equal(claim.Outputs, []uint32{1}) {
		t.Fatalf("%+v, %v", claim, err)
	}
	if err := zkvm.Verify(factor, claim, proof); err != nil {
		t.Fatal(err)
	}
}
