// Command sat reads a formula in DIMACS CNF format, from the file named or from
// standard input, and prints what a solver competition expects: a line "s
// SATISFIABLE" and the model as "v" lines, or "s UNSATISFIABLE". With -check an
// answer is verified before it is printed: a model against every clause, and a
// refutation by replaying its proof.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/sat"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	check := flag.Bool("check", false, "verify the answer: the model, or the proof of unsatisfiability")
	limit := flag.Int("conflicts", 0, "give up after this many conflicts (0 for no limit)")
	flag.Parse()
	if err := run(flag.Args(), *check, *limit, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "sat:", err)
		os.Exit(1)
	}
}

func run(args []string, check bool, limit int, stdin io.Reader, out io.Writer) error {
	in := stdin
	if len(args) > 1 {
		return fmt.Errorf("one file at most")
	}
	if len(args) == 1 {
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	s, err := sat.ParseDIMACS(in)
	if err != nil {
		return err
	}
	s.ConflictLimit = limit
	res := s.Solve()
	if check {
		if err := verify(s, res); err != nil {
			return err
		}
	}
	st := s.Stats()
	fmt.Fprintf(out, "c %d variables, %d clauses, %d conflicts, %d decisions, %d restarts\n",
		s.NumVars(), s.NumClauses(), st.Conflicts, st.Decisions, st.Restarts)
	fmt.Fprintf(out, "s %v\n", res)
	if res == sat.Sat {
		var line strings.Builder
		for _, l := range s.Model() {
			if s := fmt.Sprintf(" %d", l); line.Len()+len(s) > 78 {
				fmt.Fprintf(out, "v%s\n", line.String())
				line.Reset()
				line.WriteString(s)
			} else {
				line.WriteString(s)
			}
		}
		fmt.Fprintf(out, "v%s 0\n", line.String())
	}
	return nil
}

func verify(s *sat.Solver, res sat.Result) error {
	switch res {
	case sat.Sat:
		val := map[int]bool{}
		for _, l := range s.Model() {
			val[l] = true
		}
	clauses:
		for i, c := range s.Clauses() {
			for _, l := range c {
				if val[l] {
					continue clauses
				}
			}
			return fmt.Errorf("check failed: the model leaves clause %d false", i+1)
		}
	case sat.Unsat:
		if err := sat.CheckProof(s.Clauses(), s.Proof()); err != nil {
			return fmt.Errorf("check failed: %w", err)
		}
	}
	return nil
}
