// Command betree inserts the same random keys into trees whose buffers hold
// different numbers of messages, and prints what each tree cost: bytes written
// for each insert, nodes read for a lookup from a cold cache, and how deep the
// tree is. A buffer of one is a B-tree in all but name.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"

	"github.com/muratcanozdemir/data_structures/capstone/betree"
	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 20000, "keys to insert")
	fanout := flag.Int("fanout", 8, "children of a node, at most")
	leaf := flag.Int("leaf", 16, "pairs in a leaf, at most")
	memory := flag.Int("memory", 40, "changed nodes kept in memory between checkpoints")
	flag.Parse()
	if err := run(*n, *fanout, *leaf, *memory, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "betree:", err)
		os.Exit(1)
	}
}

func run(n, fanout, leaf, memory int, out io.Writer) error {
	if n < 100 {
		return fmt.Errorf("n of %d is too few to show anything", n)
	}
	fmt.Fprintf(out, "%d random inserts, fanout %d, leaf %d, %d changed nodes in memory\n\n", n, fanout, leaf, memory)
	fmt.Fprintf(out, "%8s %14s %14s %8s\n", "buffer", "bytes/insert", "reads/lookup", "levels")
	for _, buffer := range []int{1, 4, 16, 64, 256} {
		d := disk.NewMem()
		opts := betree.Options{FS: d, Fanout: fanout, Buffer: buffer, Leaf: leaf, Memory: memory, Cache: 16}
		tree, err := betree.Open("/db", opts)
		if err != nil {
			return err
		}
		rng := rand.New(rand.NewPCG(1, 1))
		keys := make([]string, n)
		for i := range keys {
			keys[i] = fmt.Sprintf("%012d", rng.Uint64()%1e12)
			if err := tree.Put(keys[i], make([]byte, 24)); err != nil {
				return err
			}
		}
		if err := tree.Close(); err != nil {
			return err
		}
		written := tree.Stats().BytesWritten
		if tree, err = betree.Open("/db", opts); err != nil {
			return err
		}
		before, probes := tree.Stats().NodesRead, 500
		for i := range probes {
			if _, ok, err := tree.Get(keys[i*(n/probes)]); err != nil || !ok {
				return fmt.Errorf("lost %q: %v", keys[i*(n/probes)], err)
			}
		}
		fmt.Fprintf(out, "%8d %14.0f %14.2f %8d\n", buffer, float64(written)/float64(n),
			float64(tree.Stats().NodesRead-before)/float64(probes), tree.Levels())
		tree.Close()
	}
	return nil
}
