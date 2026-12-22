// Command symex runs zkvm programs on unknown values. Given a program it lists
// its paths, each with values that take it; the inputs follow the file, a number
// or ? for unknown. With -want it looks for secrets that give an output, and
// with -same it looks for a run on which another program differs. With no
// arguments it shows each of these.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/symex"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

func main() {
	defer telemetry.Report()
	want := flag.String("want", "", "look for a run whose first output is this")
	same := flag.String("same", "", "a second program, to compare with")
	paths := flag.Int("paths", 8, "paths to follow")
	flag.Parse()
	if err := command(flag.Args(), *want, *same, symex.Limits{Paths: *paths}, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "symex:", err)
		os.Exit(1)
	}
}

func command(args []string, want, same string, limits symex.Limits, w io.Writer) error {
	if len(args) == 0 {
		return demo(w)
	}
	p, err := load(args[0])
	if err != nil {
		return err
	}
	inputs := make([]*uint32, len(args)-1)
	for i, arg := range args[1:] {
		if arg != "?" {
			if inputs[i], err = number(arg); err != nil {
				return err
			}
		}
	}
	switch {
	case want != "":
		wanted, err := number(want)
		if err != nil {
			return err
		}
		return find(p, inputs, *wanted, limits, w)
	case same != "":
		q, err := load(same)
		if err != nil {
			return err
		}
		return compare(p, q, inputs, limits, w)
	}
	return list(p, inputs, limits, w)
}

func number(s string) (*uint32, error) {
	n, err := strconv.ParseUint(s, 0, 32)
	if err != nil {
		return nil, fmt.Errorf("%q is not a 32-bit number", s)
	}
	v := uint32(n)
	return &v, nil
}

func load(path string) (zkvm.Program, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return zkvm.Program{}, err
	}
	return zkvm.Parse(string(src))
}

// seen says how much an answer covers.
func seen(complete bool) string {
	if complete {
		return ""
	}
	return " (not every path was followed to its end)"
}

func list(p zkvm.Program, inputs []*uint32, limits symex.Limits, w io.Writer) error {
	found, complete, err := symex.Explore(p, inputs, limits)
	if err != nil {
		return err
	}
	for _, path := range found {
		e := path.Example
		fmt.Fprintf(w, "  %-11s after %3d steps: inputs %v, secrets %v", path.End, path.Steps, e.Inputs, e.Secrets)
		if path.End == symex.Halted {
			fmt.Fprintf(w, " -> %v", e.Outputs)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "  %d paths%s\n", len(found), seen(complete))
	return nil
}

func find(p zkvm.Program, inputs []*uint32, want uint32, limits symex.Limits, w io.Writer) error {
	e, complete, err := symex.Find(p, inputs, []*uint32{&want}, limits)
	if err != nil {
		return err
	}
	if e == nil {
		fmt.Fprintf(w, "  no run gives %d%s\n", want, seen(complete))
		return nil
	}
	fmt.Fprintf(w, "  inputs %v, secrets %v give %v\n", e.Inputs, e.Secrets, e.Outputs)
	return nil
}

func compare(p, q zkvm.Program, inputs []*uint32, limits symex.Limits, w io.Writer) error {
	d, complete, err := symex.Compare(p, q, inputs, limits)
	if err != nil {
		return err
	}
	if d == nil {
		fmt.Fprintf(w, "  no run tells them apart%s\n", seen(complete))
		return nil
	}
	fmt.Fprintf(w, "  they differ on inputs %v, secrets %v: the first %s %v, the second %s %v\n",
		d.Inputs, d.Secrets, d.First.End, d.First.Example.Outputs, d.Second.End, d.Second.Example.Outputs)
	return nil
}

// factor claims that its prover knows two factors of the input.
const factor = `secret r1
secret r2
li r3, 65536
lt r4, r1, r3
lt r5, r2, r3
mul r4, r4, r5
li r3, 1
lt r5, r3, r1       ; p is not 1
mul r4, r4, r5
lt r5, r3, r2       ; q is not 1
mul r4, r4, r5
mul r5, r1, r2
eq r5, r5, r0
mul r0, r4, r5`

const larger = `lt r2, r0, r1
jz r2, done
mov r0, r1
done:`

// largerButOne is wrong in one case only.
const largerButOne = `li r2, 1000
eq r3, r0, r2
jz r3, plain
mov r0, r1
halt
plain:
` + larger

func demo(w io.Writer) error {
	parse := func(src string) zkvm.Program {
		p, err := zkvm.Parse(src)
		if err != nil {
			panic(err) // the programs above
		}
		return p
	}
	hole := strings.Replace(factor, "lt r5, r3, r1", "li r5, 1", 1)
	hole = strings.Replace(hole, "lt r5, r3, r2", "li r5, 1", 1)
	unknown := []*uint32{nil, nil}
	n := func(v uint32) []*uint32 { return []*uint32{&v} }
	for _, step := range []struct {
		title string
		run   func() error
	}{
		{"the paths of the larger of two numbers", func() error { return list(parse(larger), unknown, symex.Limits{}, w) }},
		{"secrets that show 3127 to be a product", func() error { return find(parse(factor), n(3127), 1, symex.Limits{}, w) }},
		{"and 251, which is prime", func() error { return find(parse(factor), n(251), 1, symex.Limits{}, w) }},
		{"251 again, where the program forgot to rule out 1", func() error { return find(parse(hole), n(251), 1, symex.Limits{}, w) }},
		{"a version of the larger that is wrong somewhere", func() error { return compare(parse(larger), parse(largerButOne), unknown, symex.Limits{}, w) }},
	} {
		fmt.Fprintf(w, "%s:\n", step.title)
		if err := step.run(); err != nil && !errors.Is(err, symex.ErrTooHard) {
			return err
		}
	}
	return nil
}
