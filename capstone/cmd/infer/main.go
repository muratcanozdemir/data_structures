// Command infer reads a program in a small functional language, prints the type
// of everything it defines without having been told any, and runs it. With no
// file it works through a demonstration.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/muratcanozdemir/data_structures/capstone/infer"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	steps := flag.Int("steps", 1_000_000, "steps the program may take")
	flag.Parse()
	if err := command(flag.Args(), *steps, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "infer:", err)
		os.Exit(1)
	}
}

// command runs the demonstration, or the program in the one file named.
func command(files []string, steps int, w io.Writer) error {
	switch len(files) {
	case 0:
		demo(w)
		return nil
	case 1:
		src, err := os.ReadFile(files[0])
		if err != nil {
			return err
		}
		return run(string(src), steps, w)
	}
	return errors.New("want one file")
}

func run(src string, steps int, w io.Writer) error {
	p, err := infer.Check(src)
	if err != nil {
		return err
	}
	for _, b := range p.Bindings {
		fmt.Fprintf(w, "%s : %s\n", b.Name, b.Type)
	}
	v, err := p.Run(steps)
	if err != nil {
		return err
	}
	if p.Type != nil {
		fmt.Fprintf(w, "%s : %s\n", infer.Format(v, p.Type), p.Type)
	}
	return nil
}

const program = `let rec map f xs = match xs with [] -> [] | h :: t -> f h :: map f t
let rec fold f z xs = match xs with [] -> z | h :: t -> fold f (f z h) t
let rec range a b = if a < b then a :: range (a + 1) b else []
let compose f g x = f (g x)
let sum = fold (fun a b -> a + b) 0
let twice f = compose f f
;;
(sum (map (twice (fun n -> n * n)) (range 1 6)), map (fun n -> n < 3) (range 1 6))
`

var refused = []string{
	"1 + true",
	"fun x -> x x",
	"if true then [] else 0",
	"(fun id -> (id 1, id true)) (fun x -> x)",
}

func demo(w io.Writer) {
	fmt.Fprint(w, program, "\n")
	if err := run(program, 1_000_000, w); err != nil {
		fmt.Fprintln(w, err)
	}
	fmt.Fprintln(w, "\nrefused:")
	for _, src := range refused {
		_, err := infer.Check(src)
		fmt.Fprintf(w, "  %-42s %v\n", src, err)
	}
}
