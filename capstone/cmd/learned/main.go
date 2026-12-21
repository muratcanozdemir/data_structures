// Command learned builds the same sorted keys into a binary search, PGM-indexes
// of three precisions and a recursive model index, and prints what each cost:
// the bytes of its lines or models, and the keys it compared in a lookup, on
// average and at worst. Counts, not times, so that the numbers are the same on
// every machine.
package main

import (
	"flag"
	"fmt"
	"io"
	"math"
	"math/bits"
	"math/rand/v2"
	"os"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/learned"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 200000, "keys of each kind")
	flag.Parse()
	if err := run(*n, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "learned:", err)
		os.Exit(1)
	}
}

type space struct {
	name string
	make func(r *rand.Rand, i int) uint64
}

var spaces = []space{
	{"sequential", func(r *rand.Rand, i int) uint64 { return uint64(i)*10 + 1000 }},
	{"uniform", func(r *rand.Rand, i int) uint64 { return r.Uint64() }},
	{"lognormal", func(r *rand.Rand, i int) uint64 { return uint64(math.Exp(r.NormFloat64()*2 + 20)) }},
	{"bursts", func(r *rand.Rand, i int) uint64 { return uint64(r.IntN(50))<<56 + uint64(r.IntN(1<<20)) }},
}

type finder interface {
	Cost(uint64) int
	Bytes() int
}

type binary struct{ n int }

func (b binary) Bytes() int      { return 0 }
func (b binary) Cost(uint64) int { return bits.Len(uint(b.n)) }

func run(n int, out io.Writer) error {
	if n < 100 {
		return fmt.Errorf("n of %d is too few to show anything", n)
	}
	fmt.Fprintf(out, "%d keys of each kind, 8 bytes each; cost is keys compared in a lookup\n\n", n)
	fmt.Fprintf(out, "%-11s %-12s %9s %8s %7s %6s %5s\n", "keys", "index", "bytes", "B/key", "mean", "worst", "lines")
	for _, sp := range spaces {
		r := rand.New(rand.NewPCG(1, 1))
		keys := make([]uint64, n)
		for i := range keys {
			keys[i] = sp.make(r, i)
		}
		slices.Sort(keys)
		keys = slices.Compact(keys)
		type row struct {
			name  string
			f     finder
			lines string
		}
		rows := []row{{"binary", binary{len(keys)}, "-"}}
		for _, eps := range []int{4, 32, 256} {
			p, err := learned.NewPGM(keys, eps)
			if err != nil {
				return err
			}
			rows = append(rows, row{fmt.Sprintf("pgm eps=%d", eps), p, fmt.Sprint(p.Segments()[0])})
		}
		m, err := learned.NewRMI(keys, max(1, len(keys)/100))
		if err != nil {
			return err
		}
		rows = append(rows, row{"rmi", m, fmt.Sprint(len(keys) / 100)})
		for _, rw := range rows {
			var total, worst int
			for _, k := range keys {
				c := rw.f.Cost(k)
				total, worst = total+c, max(worst, c)
			}
			fmt.Fprintf(out, "%-11s %-12s %9d %8.2f %7.2f %6d %5s\n", sp.name, rw.name,
				rw.f.Bytes(), float64(rw.f.Bytes())/float64(len(keys)), float64(total)/float64(len(keys)), worst, rw.lines)
		}
	}
	return nil
}
