// Command art builds an adaptive radix tree from four kinds of key and prints
// its shape: how many nodes of each size it needed, how deep a key lies, and
// what the nodes would take in the paper's layout, next to what a plain
// 256-way trie would take for the same keys. Counts and bytes, not times, so
// the numbers are the same on every machine.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/art"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 100000, "keys of each kind")
	flag.Parse()
	if err := run(*n, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "art:", err)
		os.Exit(1)
	}
}

type keys struct {
	name string
	make func(r *rand.Rand, i int) string
}

var kinds = []keys{
	{"counter", func(r *rand.Rand, i int) string { return string(binary.BigEndian.AppendUint32(nil, uint32(i))) }},
	{"random", func(r *rand.Rand, i int) string { return string(binary.BigEndian.AppendUint64(nil, r.Uint64())) }},
	{"words", func(r *rand.Rand, i int) string {
		syllables := []string{"ka", "lo", "mi", "ne", "ru", "sa", "to", "vi", "an", "el", "or", "ik", "bo", "de", "fa", "gi", "hu", "ja", "pe", "qu", "ti", "ul", "wa", "ze"}
		b := make([]byte, 0, 12)
		for range 2 + r.IntN(4) {
			b = append(b, syllables[r.IntN(len(syllables))]...)
		}
		return string(b)
	}},
	{"urls", func(r *rand.Rand, i int) string {
		return fmt.Sprintf("https://www.example.com/%s/%d/item-%d", []string{"blog", "shop", "docs"}[r.IntN(3)], r.IntN(50), i)
	}},
}

func run(n int, out io.Writer) error {
	if n < 10 {
		return fmt.Errorf("n of %d is too few to show anything", n)
	}
	fmt.Fprintf(out, "%d keys of each kind\n\n", n)
	fmt.Fprintf(out, "%-8s %7s %7s %7s %7s %6s %7s %10s %10s\n",
		"keys", "n4", "n16", "n48", "n256", "depth", "mean", "art B/key", "trie B/key")
	for _, kind := range kinds {
		r := rand.New(rand.NewPCG(1, 1))
		tree := art.New[int]()
		for i := range n {
			tree.Put(kind.make(r, i), i)
		}
		var sorted []string
		tree.Scan("", "", func(k string, _ int) bool { sorted = append(sorted, k); return true })
		if len(sorted) != tree.Len() || !slices.IsSorted(sorted) {
			return fmt.Errorf("%s: scan is not the keys in order", kind.name)
		}
		s := tree.Stats()
		fmt.Fprintf(out, "%-8s %7d %7d %7d %7d %6d %7.2f %10.1f %10.1f\n", kind.name,
			s.Inner[0], s.Inner[1], s.Inner[2], s.Inner[3], s.Levels, s.Mean,
			float64(s.Bytes)/float64(len(sorted)), float64(plainTrieBytes(sorted))/float64(len(sorted)))
	}
	return nil
}

// plainTrieBytes is what a trie would take that has a table of 256 eight-byte
// pointers in each node, one node for each distinct prefix of a key, and
// nothing else: no paths kept in a node, no keys kept whole, no smaller nodes.
func plainTrieBytes(sorted []string) int {
	nodes, prev := 1, ""
	for _, k := range sorted {
		shared := 0
		for shared < min(len(prev), len(k)) && prev[shared] == k[shared] {
			shared++
		}
		nodes += len(k) - shared
		prev = k
	}
	return nodes * 256 * 8
}
