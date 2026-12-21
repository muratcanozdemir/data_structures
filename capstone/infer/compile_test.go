package infer

import (
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/vm"
)

// The bytecode must do what walking the tree does.
func TestCompiledAgrees(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 2))
	compared := 0
	for range 10000 {
		src := random(rng, 6, nil)
		p, err := Check(src)
		if err != nil {
			continue
		}
		want, werr := p.Run(2000)
		got, _, gerr := p.RunVM(100_000)
		// The two count steps differently, so neither's limit can be compared.
		if errors.Is(werr, ErrSteps) || errors.Is(gerr, ErrSteps) {
			continue
		}
		compared++
		if !errors.Is(gerr, werr) || werr == nil && Format(got, p.Type) != Format(want, p.Type) {
			t.Fatalf("%s : %s\nwalked: %s %v\ncompiled: %s %v\n%s", src, p.Type,
				Format(want, p.Type), werr, Format(got, p.Type), gerr, p.Compile())
		}
	}
	if compared < 800 {
		t.Errorf("%d compared: the test is too weak", compared)
	}
}

func TestCompiledPrograms(t *testing.T) {
	for src, want := range map[string]string{
		"let rec sum n acc = if n == 0 then acc else sum (n - 1) (acc + n) ;; sum 100000 0": "5000050000",
		"let rec count n = if n == 0 then 0 else 1 + count (n - 1) ;; count 100000":         "100000",
		"let add a b = a + b let inc = add 1 ;; inc (inc 40)":                               "42",
		"let x = 1 let f y = x + y let x = 100 ;; (f x, x)":                                 "(101, 100)",
		"let rec f f = if f == 0 then 7 else 0 ;; f 0":                                      "7",
		"fun x -> x": "<function>",
		`let rec range a b = if a < b then a :: range (a + 1) b else []
		 let rec map f xs = match xs with [] -> [] | h :: t -> f h :: map f t
		 ;; map (fun p -> (snd p, fst p == 2)) (map (fun n -> (n, true)) (range 1 4))`: "[(true, false), (true, true), (true, false)]",
		"[]":        "[]",
		"let y = 1": "[]",
	} {
		p, err := Check(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		v, _, err := p.RunVM(10_000_000)
		typ := p.Type
		if typ == nil {
			typ = list(intType)
		}
		if err != nil || Format(v, typ) != want {
			t.Errorf("%s: %s, %v; want %s", src, Format(v, typ), err, want)
		}
	}
}

func TestCompiledFailures(t *testing.T) {
	for src, want := range map[string]error{
		"1 / 0":                               ErrZero,
		"let f n = 10 / n ;; (f 1, f 0)":      ErrZero,
		"let rec f x = f x ;; f 1":            ErrSteps,
		"let rec f x = 1 + f x ;; f 1":        ErrSteps,
		"let rec f x = x :: f (x + 1) ;; f 0": ErrSteps,
	} {
		p, err := Check(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if _, _, err := p.RunVM(1_000_000); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", src, err, want)
		}
	}
}

// A call in tail position reuses its frame: a loop runs in constant space.
func TestTailCalls(t *testing.T) {
	p, err := Check("let rec loop n = if n == 0 then 0 else loop (n - 1) ;; loop 1000000")
	if err != nil {
		t.Fatal(err)
	}
	if _, stats, err := p.RunVM(1e8); err != nil || stats.Deepest > 3 {
		t.Errorf("%d frames deep, %v", stats.Deepest, err)
	}
}

const fib = "let rec fib n = if n < 2 then n else fib (n - 1) + fib (n - 2) ;; fib 20"

func BenchmarkTree(b *testing.B) {
	p, _ := Check(fib)
	for b.Loop() {
		p.Run(1e9)
	}
}

func BenchmarkBytecode(b *testing.B) {
	p, _ := Check(fib)
	code := p.Compile()
	for b.Loop() {
		code.Run(vm.Limits{})
	}
}
