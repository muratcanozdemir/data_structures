// Command oram shows what a store learns from the way it is used: first from a
// plain array, encrypted or not, then from an oblivious RAM.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/oram"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	blocks := flag.Int("blocks", 1<<16, "blocks of 64 bytes")
	flag.Parse()
	if err := command(*blocks, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "oram:", err)
		os.Exit(1)
	}
}

func command(blocks int, w io.Writer) error {
	// The same eight accesses: block 3 over and over, and eight different ones.
	var store *oram.Memory
	o, err := oram.New(oram.Config{Blocks: 16, BlockSize: 8, NewStore: func(n int) oram.Store {
		store = oram.NewMemory(n)
		return store
	}})
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "what the store sees of 8 reads, among 16 blocks:")
	for _, run := range []struct {
		name string
		pick func(int) int
	}{{"the same block", func(int) int { return 3 }}, {"all different", func(i int) int { return i * 2 }}} {
		var plain, hidden []string
		for i := range 8 {
			store.Trace = nil
			if _, err := o.Read(run.pick(i)); err != nil {
				return err
			}
			plain = append(plain, fmt.Sprint(run.pick(i)))
			// The last bucket read is the leaf of the path.
			leaf := store.Trace[len(store.Trace)/2-1].Bucket - 15
			hidden = append(hidden, fmt.Sprint(leaf))
		}
		fmt.Fprintf(w, "  %-15s a plain array: %-24s  oram paths to leaves: %s\n", run.name, strings.Join(plain, " "), strings.Join(hidden, " "))
	}
	fmt.Fprintf(w, "\nthe price, with %d blocks of 64 bytes:\n", blocks)
	for _, keep := range []int{0, 256} {
		o, err := oram.New(oram.Config{Blocks: blocks, BlockSize: 64, Keep: keep})
		if err != nil {
			return err
		}
		for i := range 2000 {
			if err := o.Write(i*7919%blocks, []byte("secret")); err != nil {
				return err
			}
		}
		s := o.Stats()
		fmt.Fprintf(w, "  client holds %6d positions: %d tree(s), %d bytes moved for each 64, stash at most %d\n",
			s.Positions, s.Trees, s.Bytes, s.Stash)
	}
	return nil
}
