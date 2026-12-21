// Command parsegen makes parsers from a grammar. Given a file with a grammar it
// reports the size of the LALR(1) table and its conflicts, and, given tokens
// after it, parses them both with the table and by Earley's algorithm. With no
// arguments it works through three grammars.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/parsegen"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	flag.Parse()
	if err := command(flag.Args(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "parsegen:", err)
		os.Exit(1)
	}
}

var examples = []struct{ name, grammar, input string }{
	{"a calculator, with precedence", `%left + -
%left * /
E -> E + E | E - E | E * E | E / E | ( E ) | num ;`, "num - num - num * ( num + num )"},
	{"the dangling else", "S -> if S | if S else S | x ;", "if if x else x"},
	{"an ambiguous grammar", "E -> E + E | num ;", "num + num + num + num + num"},
}

func command(args []string, w io.Writer) error {
	if len(args) == 0 {
		for _, e := range examples {
			fmt.Fprintf(w, "%s:\n", e.name)
			if err := report(e.grammar, strings.Fields(e.input), w); err != nil {
				return err
			}
		}
		return nil
	}
	src, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	return report(string(src), args[1:], w)
}

func report(src string, tokens []string, w io.Writer) error {
	g, err := parsegen.NewGrammar(src)
	if err != nil {
		return err
	}
	table, err := parsegen.NewTable(g)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "  table: %d states, %d conflicts, %d settled by precedence\n", table.States(), len(table.Conflicts), table.Resolved)
	for i, c := range table.Conflicts {
		if i == 5 {
			fmt.Fprintln(w, "  ...")
			break
		}
		fmt.Fprintln(w, "  conflict:", c)
	}
	if len(tokens) == 0 {
		return nil
	}
	fmt.Fprintln(w, "  input:", strings.Join(tokens, " "))
	tree, err := table.Parse(tokens)
	var syntax *parsegen.SyntaxError
	switch {
	case errors.As(err, &syntax):
		fmt.Fprintln(w, "  by the table:", err)
	case err != nil:
		return err
	default:
		fmt.Fprintln(w, "  by the table:", tree)
	}
	forest, err := g.Parse(tokens)
	if err != nil {
		fmt.Fprintln(w, "  by Earley:", err)
		return nil
	}
	n, one := forest.Trees()
	fmt.Fprintf(w, "  by Earley: %d parses, %d items; one: %s\n", n, forest.Items, one)
	return nil
}
