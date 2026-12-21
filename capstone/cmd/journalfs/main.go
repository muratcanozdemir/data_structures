// Command journalfs cuts the power to a filesystem at every step of a workload
// and prints what was left: for each way of journaling, how many cuts left a
// disk that disagreed with itself, how many left files that were wrong, and
// what the writes and flushes that bought this came to. Then it prints what it
// costs to find out, after a crash, that a disk is whole: replaying a journal,
// against checking the disk from end to end. The counts are of blocks and
// events, not times.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"

	"github.com/muratcanozdemir/data_structures/capstone/journalfs"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	ops := flag.Int("ops", 120, "operations in the workload")
	samples := flag.Int("samples", 3, "power cuts tried at each write and flush")
	seed := flag.Uint64("seed", 1, "seed for the workload and the cuts")
	flag.Parse()
	if err := run(*ops, *samples, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "journalfs:", err)
		os.Exit(1)
	}
}

func run(n, samples int, seed uint64, out io.Writer) error {
	if n < 10 || samples < 1 {
		return fmt.Errorf("need at least 10 operations and 1 cut at each step (got %d, %d)", n, samples)
	}
	if err := survey(n, samples, seed, out); err != nil {
		return err
	}
	return recovery(seed, out)
}

func survey(n, samples int, seed uint64, out io.Writer) error {
	ops := journalfs.RandomOps(rand.New(rand.NewPCG(seed, 1)), n)
	fmt.Fprintf(out, "cuts: %d operations, the power cut %d times at every write and flush\n", n, samples)
	fmt.Fprintf(out, "%-16s %7s %7s %7s %8s %8s %8s\n", "", "writes", "flushes", "cuts", "broken", "wrong", "unmended")
	for _, c := range []struct {
		name string
		opts journalfs.Options
	}{
		{"none", journalfs.Options{Mode: journalfs.None}},
		{"writeback", journalfs.Options{Mode: journalfs.Writeback}},
		{"ordered", journalfs.Options{Mode: journalfs.Ordered}},
		{"data", journalfs.Options{Mode: journalfs.Data}},
		{"data, async", journalfs.Options{Mode: journalfs.Data, Async: true}},
	} {
		r, err := journalfs.Explore(c.opts, ops, samples, seed)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%-16s %7d %7d %7d %8d %8d %8d\n", c.name, r.Writes, r.Flushes, r.Crashes, r.Corrupt, r.Stale, r.Unrepaired)
	}
	fmt.Fprintln(out, "  broken: the disk disagreed with itself after the mount (for none, before it was repaired)")
	fmt.Fprintln(out, "  wrong: whole, but not the state after some whole number of operations, or from before a sync")
	return nil
}

// recovery builds filesystems of growing size, cuts the power just after a sync,
// and counts the blocks that a mount reads, and the blocks that a check does.
func recovery(seed uint64, out io.Writer) error {
	fmt.Fprintln(out, "\nrecovery: blocks read to be sure of the disk after a cut")
	fmt.Fprintf(out, "%8s %8s %8s\n", "files", "mount", "check")
	for _, files := range []int{20, 100, 400} {
		dev := journalfs.NewDevice(4096)
		if err := journalfs.Mkfs(dev, 512, 64); err != nil {
			return err
		}
		fs, err := journalfs.Mount(dev, journalfs.Options{Mode: journalfs.Ordered})
		if err != nil {
			return err
		}
		for i := range files {
			if err := fs.WriteFile(fmt.Sprintf("f%d", i), bytes.Repeat([]byte{'x'}, 900)); err != nil {
				return err
			}
			if i%10 == 9 {
				if err := fs.Sync(); err != nil {
					return err
				}
			}
		}
		if err := fs.Sync(); err != nil {
			return err
		}
		cut := dev.Crash(rand.New(rand.NewPCG(seed, 9)))
		m, err := journalfs.Mount(cut, journalfs.Options{Mode: journalfs.Ordered})
		if err != nil {
			return err
		}
		before := cut.Reads
		if problems, err := journalfs.Fsck(cut); err != nil || len(problems) > 0 {
			return fmt.Errorf("a journaled disk checked badly after a mount: %v, %v", problems, err)
		}
		fmt.Fprintf(out, "%8d %8d %8d\n", files, m.Stats.MountReads, cut.Reads-before)
	}
	fmt.Fprintln(out, "  the mount reads the journal, which has a fixed size; the check reads what the disk holds")
	return nil
}
