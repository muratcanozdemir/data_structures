// Command mpc computes with secrets shared among parties, each a goroutine: the
// total of their salaries, which of two has more, and whether two passwords are
// the same, without any party seeing another's number. With -values it totals
// those.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/mpc"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	values := flag.String("values", "", "one number for each party, to total")
	threshold := flag.Int("t", 1, "parties that may pool what they see")
	flag.Parse()
	if err := command(*values, *threshold, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "mpc:", err)
		os.Exit(1)
	}
}

func command(values string, threshold int, w io.Writer) error {
	if values != "" {
		var numbers []uint32
		for _, field := range strings.Split(values, ",") {
			n, err := strconv.ParseUint(strings.TrimSpace(field), 10, 32)
			if err != nil {
				return fmt.Errorf("%q is not a 32-bit number", field)
			}
			numbers = append(numbers, uint32(n))
		}
		return total(numbers, mpc.Config{Parties: len(numbers), Threshold: threshold}, w)
	}
	salaries := []uint32{81000, 67000, 124000, 93000, 70000}
	five := mpc.Config{Parties: 5, Threshold: 2}
	fmt.Fprintf(w, "five salaries, shared so that any 2 parties learn nothing:\n")
	if err := total(salaries, five, w); err != nil {
		return err
	}
	lying := mpc.Config{Parties: 7, Threshold: 2, Liars: []int{2, 6}}
	fmt.Fprintf(w, "seven parties, two of which lie when the total is opened:\n")
	if err := total(append(salaries, 88000, 77000), lying, w); err != nil {
		return err
	}
	fmt.Fprintf(w, "two millionaires among three parties:\n")
	if err := richer(4_200_000, 3_900_000, w); err != nil {
		return err
	}
	fmt.Fprintf(w, "are two passwords the same:\n")
	return same("correct horse", "correct house", w)
}

// input shares one value of each party.
func input(p *mpc.Party, values []uint32) []mpc.Share {
	var shares []mpc.Share
	for i, v := range values {
		var mine []mpc.Elem
		if p.ID == i+1 {
			mine = []mpc.Elem{mpc.Elem(v)}
		}
		shares = append(shares, p.Input(i+1, 1, mine)...)
	}
	return shares
}

func cost(w io.Writer, s mpc.Stats) {
	fmt.Fprintf(w, "  in %d rounds, %d numbers sent\n", s.Rounds, s.Sent)
}

func total(values []uint32, c mpc.Config, w io.Writer) error {
	out, stats, err := mpc.Run(c, func(p *mpc.Party) []mpc.Elem {
		var sum mpc.Share
		for _, s := range input(p, values) {
			sum = mpc.Add(sum, s)
		}
		return p.Open([]mpc.Share{sum})
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "  total %d, average %.0f\n", out[0], float64(out[0])/float64(len(values)))
	cost(w, stats)
	return nil
}

func richer(a, b uint32, w io.Writer) error {
	out, stats, err := mpc.Run(mpc.Config{Parties: 3, Threshold: 1}, func(p *mpc.Party) []mpc.Elem {
		bits := func(owner int, v uint32) []mpc.Share {
			var mine []mpc.Elem
			if p.ID == owner {
				for i := 31; i >= 0; i-- {
					mine = append(mine, mpc.Elem(v>>i&1))
				}
			}
			return p.Input(owner, 32, mine)
		}
		return p.Open([]mpc.Share{p.Less(bits(2, b), bits(1, a))})
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "  the first has more: %v\n", out[0] == 1)
	cost(w, stats)
	return nil
}

func same(a, b string, w io.Writer) error {
	// A number that stands for the text: here simply its bytes in base 257.
	number := func(s string) mpc.Elem {
		var n mpc.Elem
		for _, c := range []byte(s) {
			n = n.Mul(257).Add(mpc.Elem(c))
		}
		return n
	}
	var equal bool
	_, stats, err := mpc.Run(mpc.Config{Parties: 3, Threshold: 1}, func(p *mpc.Party) []mpc.Elem {
		share := func(owner int, s string) mpc.Share {
			var mine []mpc.Elem
			if p.ID == owner {
				mine = []mpc.Elem{number(s)}
			}
			return p.Input(owner, 1, mine)[0]
		}
		e := p.Equal(share(1, a), share(2, b))
		if p.ID == 1 {
			equal = e
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "  %v\n", equal)
	cost(w, stats)
	return nil
}
