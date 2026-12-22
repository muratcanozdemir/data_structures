// Command vm compiles a program of the infer language to bytecode and runs it.
// Given a file it prints the bytecode and the result. With none it runs a few
// programs both by walking their trees and as bytecode, and compares what the
// two cost.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/infer"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	flag.Parse()
	if err := command(flag.Args(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "vm:", err)
		os.Exit(1)
	}
}

func command(files []string, w io.Writer) error {
	switch len(files) {
	case 0:
		return compare(w)
	case 1:
		src, err := os.ReadFile(files[0])
		if err != nil {
			return err
		}
		return show(string(src), w)
	}
	return errors.New("want one file")
}

func show(src string, w io.Writer) error {
	p, err := infer.Check(src)
	if err != nil {
		return err
	}
	fmt.Fprint(w, p.Compile())
	v, stats, err := p.RunVM(1 << 30)
	if err != nil {
		return err
	}
	if p.Type != nil {
		fmt.Fprintf(w, "%s : %s\n", infer.Format(v, p.Type), p.Type)
	}
	fmt.Fprintf(w, "%d instructions, %d objects, %d frames at most\n", stats.Steps, stats.Objects, stats.Deepest)
	return nil
}

var programs = []struct{ name, source string }{
	{"fib 24", "let rec fib n = if n < 2 then n else fib (n - 1) + fib (n - 2) ;; fib 24"},
	{"loop", "let rec loop n acc = if n == 0 then acc else loop (n - 1) (acc + n) ;; loop 9000 0"},
	{"lists", `let rec range a b = if a < b then a :: range (a + 1) b else []
let rec map f xs = match xs with [] -> [] | h :: t -> f h :: map f t
let rec sum xs = match xs with [] -> 0 | h :: t -> h + sum t
let rec again k = if k == 0 then 0 else sum (map (fun x -> x * k) (range 0 500)) + again (k - 1)
;; again 200`},
	{"deep", "let rec count n = if n == 0 then 0 else 1 + count (n - 1) ;; count 100000"},
}

// timed runs f and says what it gave and how long it took.
func timed(f func() (infer.Value, error), t *infer.Type) string {
	start := time.Now()
	v, err := f()
	took := time.Since(start).Round(10 * time.Microsecond)
	if err != nil {
		return "gave up"
	}
	return fmt.Sprintf("%s in %v", infer.Format(v, t), took)
}

func compare(w io.Writer) error {
	const steps = 1 << 30
	fmt.Fprintf(w, "  %-8s %-28s %-28s %12s\n", "", "walking the tree", "bytecode", "instructions")
	for _, prog := range programs {
		p, err := infer.Check(prog.source)
		if err != nil {
			return err
		}
		walked := timed(func() (infer.Value, error) { return p.Run(steps) }, p.Type)
		var instructions int
		compiled := timed(func() (infer.Value, error) {
			v, stats, err := p.RunVM(steps)
			instructions = stats.Steps
			return v, err
		}, p.Type)
		fmt.Fprintf(w, "  %-8s %-28s %-28s %12d\n", prog.name, walked, compiled, instructions)
	}
	return nil
}
