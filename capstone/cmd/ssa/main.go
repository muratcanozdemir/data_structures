// Command ssa compiles zkc programs to the zkvm's assembly by way of static
// single assignment form. Given a file it prints the program in that form, as
// built and after the passes, and the assembly. With none it compares, on a few
// programs, how long the code is with that of zkc's direct compiler.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/ssa"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
	"github.com/muratcanozdemir/data_structures/capstone/zkc"
	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

func main() {
	defer telemetry.Report()
	flag.Parse()
	if err := command(flag.Args(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ssa:", err)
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
	f, err := zkc.Lower(src)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "as built:\n%s", f)
	ssa.Optimize(f)
	fmt.Fprintf(w, "after the passes:\n%s", f)
	asm, stats, err := ssa.Compile(f)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "assembly, %d instructions, %d values in memory:\n%s", stats.Instructions, stats.Spills, asm)
	return nil
}

var programs = []struct{ name, source string }{
	{"fibonacci", `input n
let a = 0
let b = 1
while n != 0 {
	let t = a + b
	a = b
	b = t
	n = n - 1
}
output a`},
	{"repeated work", `input x, y
let width = 4 * 8
let a = x * y + width
let b = y * x + width
let unused = a * a
output a, b - a, width * 2 + 0`},
	{"a test known", `input x
let debug = false
let y = x
if debug { y = x * x } else { y = x + 1 }
output y`},
	{"ten variables", `input n
let a = n + 1
let b = n + 2
let c = n + 3
let d = n + 4
let e = n + 5
let f = n + 6
let g = n + 7
let h = n + 8
let i = n + 9
output a * b + c * d + e * f + g * h + i * a`},
}

// length is the instructions in a program's assembly, if the machine takes it.
func length(asm string) string {
	if _, err := zkvm.Parse(asm); err != nil {
		return "too long"
	}
	return fmt.Sprint(strings.Count(asm, "\t"))
}

func compare(w io.Writer) error {
	fmt.Fprintln(w, "instructions of assembly, of which the machine takes 63:")
	fmt.Fprintf(w, "  %-14s %18s %8s %18s\n", "", "direct", "ssa", "values in memory")
	for _, p := range programs {
		direct := "out of registers"
		if asm, err := zkc.Compile(p.source); err == nil {
			direct = length(asm)
		}
		asm, stats, err := zkc.Optimized(p.source)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "  %-14s %18s %8s %18d\n", p.name, direct, length(asm), stats.Spills)
	}
	return nil
}
