package infer

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestTypes(t *testing.T) {
	for src, want := range map[string]string{
		"1 + 2":                                  "int",
		"fun x -> x":                             "'a -> 'a",
		"fun x y -> x":                           "'a -> 'b -> 'a",
		"fun f g x -> f x (g x)":                 "('a -> 'b -> 'c) -> ('a -> 'b) -> 'a -> 'c",
		"fun f g x -> f (g x)":                   "('a -> 'b) -> ('c -> 'a) -> 'c -> 'b",
		"(1, true)":                              "int * bool",
		"((1, 2), [fun x -> x + 1])":             "(int * int) * (int -> int) list",
		"[[], [1]]":                              "int list list",
		"fun p -> (snd p, fst p)":                "'a * 'b -> 'b * 'a",
		"let id = fun x -> x in (id 1, id true)": "int * bool",
		"let rec map f xs = match xs with [] -> [] | h :: t -> f h :: map f t in map":           "('a -> 'b) -> 'a list -> 'b list",
		"let rec len xs = match xs with [] -> 0 | h :: t -> 1 + len t in (len [1], len [true])": "int * int",
		// The inner let may not generalize x's type, which belongs outside.
		"fun x -> let y = x in y + 1":                "int -> int",
		"fun x -> let f y = (x, y) in (f 1, f true)": "'a -> ('a * int) * ('a * bool)",
	} {
		p, err := Check(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
		} else if got := p.Type.String(); got != want {
			t.Errorf("%s: %s, want %s", src, got, want)
		}
	}
}

func TestRefused(t *testing.T) {
	for src, want := range map[string]string{
		"1 + true":     "1:3: an operand of +: a bool is not an int",
		"1 2":          "cannot apply",
		"fun x -> x x": "contain itself",
		"(fun id -> (id 1, id true)) (fun x -> x)":   "cannot apply", // an argument is used at one type
		"fun x -> let y = x in (y 1, y true)":        "cannot apply",
		"if 1 then 2 else 3":                         "the test of an if",
		"if true then 2 else false":                  "the branches of an if",
		"match 1 with [] -> 1 | h :: t -> 2":         "what a match takes apart",
		"match [] with [] -> 1 | h :: t -> true":     "the cases of a match",
		"[1, true]":                                  "the right of ::",
		"let rec f x = f x x in f":                   "contain itself",
		"nothing":                                    "nothing is not defined",
		"let x = 1 in\n  x +\n  y":                   "3:3: y is not defined",
		"let rec x = 1 in x":                         "only define a function",
		"(1":                                         `expected ")"`,
		"let = 1":                                    "expected a name",
		"fun -> 1":                                   "needs a parameter",
		"1 $ 2":                                      "unexpected",
		"1 ;; 2":                                     "expected the end",
		"99999999999999999999":                       "bad number",
		strings.Repeat("(", 1e5):                     "too deeply",
		"1" + strings.Repeat("+1", 1e5):              "too deeply",
		"f" + strings.Repeat(" x", 1e5):              "too deeply",
		strings.Repeat("1::", 1e5) + "[]":            "too deeply",
		"fun " + strings.Repeat("a ", 1e5) + "-> 1":  "too deeply",
		"let f " + strings.Repeat("a ", 1e5) + "= 1": "too deeply",
	} {
		if _, err := Check(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60s: %v, want %q", src, err, want)
		}
	}
}

func TestRun(t *testing.T) {
	for src, want := range map[string]string{
		`let rec range a b = if a < b then a :: range (a + 1) b else []
		 let rec map f xs = match xs with [] -> [] | h :: t -> f h :: map f t
		 let square x = x * x ;;
		 (map square (range 1 5), 7 / 2 - 1 == 2)   # a comment`: "([1, 4, 9, 16], true)",
		"let k = 3 ;; fun x -> x + k": "<function>",
		"[(fst (1, []), snd (1, 2))]": "[(1, 2)]",
		"[]":                          "[]",
		"let rec n x = x :: n x in 1": "1",
	} {
		p, err := Check(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		v, err := p.Run(10000)
		if err != nil || Format(v, p.Type) != want {
			t.Errorf("%s: %s, %v; want %s", src, Format(v, p.Type), err, want)
		}
	}
	for src, want := range map[string]error{
		"1 / 0":                        ErrZero,
		"let rec f x = f x in f 1":     ErrSteps,
		"let rec f x = 1 + f x ;; f 1": ErrSteps,
		"let d = 1 / 0":                ErrZero,
	} {
		p, err := Check(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if _, err := p.Run(1e6); !errors.Is(err, want) {
			t.Errorf("%s: %v", src, err)
		}
	}
}

// Each of these lets doubles the size of the type when written out. When the
// parts are shared, checking must take time for the program, not for that.
func TestHugeTypes(t *testing.T) {
	lets := func(first string) string {
		src := first
		for i := 1; i <= 60; i++ {
			src += fmt.Sprintf("let x%d = (x%d, x%d) in ", i, i-1, i-1)
		}
		return src
	}
	// a is one type throughout, so there is one of it, however often named.
	p, err := Check("fun a -> " + lets("let x0 = a in ") + "if true then x60 else x60")
	if err != nil {
		t.Fatal(err)
	}
	if s := p.Type.String(); len(s) != maxPrint+3 {
		t.Errorf("%d characters", len(s))
	}
	// Here every use has a type of its own, and there are 2 to the 60.
	if _, err := Check(lets("let x0 = fun a -> a in ") + "x60"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("got %v", err)
	}
}

// random writes a program of the given depth, with little regard to types.
func random(rng *rand.Rand, depth int, names []string) string {
	if depth == 0 || rng.IntN(4) == 0 {
		atoms := append([]string{"1", "0", "true", "[]", "fst", "snd"}, names...)
		if len(names) > 0 && rng.IntN(2) == 0 {
			return names[rng.IntN(len(names))]
		}
		return atoms[rng.IntN(len(atoms))]
	}
	sub := func(more ...string) string {
		return "(" + random(rng, depth-1, append(names[:len(names):len(names)], more...)) + ")"
	}
	v := fmt.Sprintf("v%d", len(names))
	switch rng.IntN(9) {
	case 0:
		return "fun " + v + " -> " + sub(v)
	case 1:
		return sub() + " " + sub()
	case 2:
		return "let " + v + " = " + sub() + " in " + sub(v)
	case 3:
		return "if " + sub() + " then " + sub() + " else " + sub()
	case 4:
		return sub() + []string{" + ", " - ", " / ", " == ", " < ", " :: "}[rng.IntN(6)] + sub()
	case 5:
		return "(" + sub() + ", " + sub() + ")"
	case 6:
		h, t := v, v+"t"
		return "match " + sub() + " with [] -> " + sub() + " | " + h + " :: " + t + " -> " + sub(h, t)
	case 7:
		p := v + "p"
		return "let rec " + v + " " + p + " = " + sub(v, p) + " in " + sub(v)
	default:
		return "(fun " + v + " -> " + sub(v) + ") " + sub()
	}
}

// fits reports whether a value is of a type.
func fits(v Value, t *Type) bool {
	t = find(t)
	switch t.name {
	case "":
		return true
	case "int":
		_, ok := v.(int)
		return ok
	case "bool":
		_, ok := v.(bool)
		return ok
	case "pair":
		p, ok := v.(Pair)
		return ok && fits(p.First, t.args[0]) && fits(p.Second, t.args[1])
	case "list":
		for v != nil {
			c, ok := v.(*Cell)
			if !ok || !fits(c.Head, t.args[0]) {
				return false
			}
			v = c.Tail
		}
		return true
	}
	switch v.(type) {
	case closure, builtin:
		return true
	}
	return false
}

// The point of the types: of programs written at random, those that pass Check
// never go wrong when run, and give a value of the type that was found.
func TestWellTypedProgramsDoNotGoWrong(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	typed, ran, wrong := 0, 0, 0
	for range 20000 {
		src := random(rng, 5, nil)
		p, err := Check(src)
		if err != nil {
			// The evaluator does meet wrong values in what is refused, so it
			// is able to see them.
			defs, last, perr := parse(src)
			if perr != nil {
				t.Fatalf("%s: %v", src, perr)
			}
			if _, err := (&Program{defs: defs, last: last}).Run(1000); errors.Is(err, ErrWrongType) {
				wrong++
			}
			continue
		}
		typed++
		v, err := p.Run(1000)
		switch {
		case errors.Is(err, ErrWrongType):
			t.Fatalf("passed Check and went wrong: %s : %s", src, p.Type)
		case err == nil:
			ran++
			if !fits(v, p.Type) {
				t.Fatalf("%s: %s does not fit %s", src, Format(v, p.Type), p.Type)
			}
		}
	}
	if typed < 1000 || ran < 800 || wrong < 1000 {
		t.Errorf("%d typed, %d ran to the end, %d refused ones went wrong: the test is too weak", typed, ran, wrong)
	}
}

func FuzzCheck(f *testing.F) {
	for _, src := range []string{"fun x -> x", "let rec f x = f in f", "[1, (true, [])]", "match [] with [] -> 1 | a :: b -> a"} {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 2000 {
			return
		}
		p, err := Check(src)
		if err != nil {
			return
		}
		v, err := p.Run(2000)
		if errors.Is(err, ErrWrongType) {
			t.Fatalf("passed Check and went wrong: %q", src)
		}
		if err == nil && p.Type != nil {
			Format(v, p.Type)
		}
	})
}
