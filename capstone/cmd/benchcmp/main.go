// Command benchcmp compares two runs of `go test -bench`, as a table of each
// benchmark's median time and how it changed. With -fail it exits 1 if any
// got slower by more than that many percent:
//
//	go run ./cmd/benchcmp -fail 25 base.txt head.txt
//
// It takes the median of the runs of each benchmark, which a noisy runner moves
// less than the mean, and says nothing of significance: for that, run more
// counts, or use a statistics tool of your own. Only the time per operation is
// compared.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var line = regexp.MustCompile(`^(Benchmark\S+?)(?:-\d+)?\s+\d+\s+([0-9.]+) ns/op`)

// read returns the times of each benchmark, by its package and name.
func read(r io.Reader) map[string][]float64 {
	times := map[string][]float64{}
	pkg := ""
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		text := scanner.Text()
		if rest, ok := strings.CutPrefix(text, "pkg: "); ok {
			pkg = rest
		}
		if m := line.FindStringSubmatch(text); m != nil {
			t, err := strconv.ParseFloat(m[2], 64)
			if err == nil {
				times[pkg+" "+m[1]] = append(times[pkg+" "+m[1]], t)
			}
		}
	}
	return times
}

func median(xs []float64) float64 {
	xs = slices.Sorted(slices.Values(xs))
	if n := len(xs); n%2 == 0 {
		return (xs[n/2-1] + xs[n/2]) / 2
	}
	return xs[len(xs)/2]
}

// compare writes the table, and returns the benchmarks that slowed by more than
// limit percent, if that is above zero.
func compare(w io.Writer, base, head map[string][]float64, limit float64) (slower []string) {
	fmt.Fprintf(w, "| Benchmark | Base ns/op | Head ns/op | Change |\n|---|---|---|---|\n")
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for name := range head {
			if base[name] != nil && !yield(name) {
				return
			}
		}
	}) {
		before, after := median(base[name]), median(head[name])
		change := (after - before) / before * 100
		fmt.Fprintf(w, "| %s | %.4g | %.4g | %+.1f%% |\n", name, before, after, change)
		if limit > 0 && change > limit {
			slower = append(slower, name)
		}
	}
	return slower
}

func open(path string) map[string][]float64 {
	f, err := os.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	return read(f)
}

func main() {
	limit := flag.Float64("fail", 0, "exit 1 if a benchmark is slower by more than this many percent; 0 never")
	flag.Parse()
	if flag.NArg() != 2 {
		log.Fatal("usage: benchcmp [-fail percent] base.txt head.txt")
	}
	slower := compare(os.Stdout, open(flag.Arg(0)), open(flag.Arg(1)), *limit)
	if len(slower) > 0 {
		fmt.Fprintf(os.Stderr, "slower by more than %g%%: %s\n", *limit, strings.Join(slower, ", "))
		os.Exit(1)
	}
}
