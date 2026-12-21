// Command vmem runs four jobs on the virtual memory simulator and prints
// what each cost: Belady's string under each policy, three workloads under
// each policy, a TLB faced with working sets of growing size, and a fork
// whose child writes to a part of what it shares. The counts are of events,
// not times.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"

	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
	"github.com/muratcanozdemir/data_structures/capstone/vmem"
)

func main() {
	defer telemetry.Report()
	frames := flag.Int("frames", 8, "frames of memory for the policy comparison")
	pages := flag.Int("pages", 32, "pages in a process, for the policy comparison and the fork")
	n := flag.Int("n", 20000, "references in each workload")
	seed := flag.Uint64("seed", 1, "seed for the workloads")
	flag.Parse()
	if err := run(*frames, *pages, *n, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "vmem:", err)
		os.Exit(1)
	}
}

func run(frames, pages, n int, seed uint64, out io.Writer) error {
	if frames < 2 || pages <= frames || n < 1 {
		return fmt.Errorf("need at least 2 frames, more pages than frames and 1 reference (got %d, %d, %d)", frames, pages, n)
	}
	policies := []string{"fifo", "lru", "clock"}
	if err := belady(policies, out); err != nil {
		return err
	}
	if err := workloads(policies, frames, pages, n, seed, out); err != nil {
		return err
	}
	if err := reach(n, seed, out); err != nil {
		return err
	}
	return forking(pages, out)
}

func belady(policies []string, out io.Writer) error {
	refs := []int{1, 2, 3, 4, 1, 2, 5, 1, 2, 3, 4, 5}
	fmt.Fprintf(out, "belady: the string %v, faults with 3 frames and with 4\n", refs)
	for _, p := range policies {
		three, err := vmem.Replay(p, 3, refs)
		if err != nil {
			return err
		}
		four, err := vmem.Replay(p, 4, refs)
		if err != nil {
			return err
		}
		note := ""
		if four > three {
			note = "  <- more memory, more faults"
		}
		fmt.Fprintf(out, "  %-8s %2d %2d%s\n", p, three, four, note)
	}
	three, _ := vmem.Optimal(3, refs)
	four, _ := vmem.Optimal(4, refs)
	fmt.Fprintf(out, "  %-8s %2d %2d\n\n", "optimal", three, four)
	return nil
}

// workloads makes three strings of page numbers and counts the faults of
// each policy, and of the best that could be done, on each.
func workloads(policies []string, frames, pages, n int, seed uint64, out io.Writer) error {
	rng := rand.New(rand.NewPCG(seed, 1))
	loop := make([]int, n) // one page more than fits, over and over: the worst for LRU
	for i := range loop {
		loop[i] = i % (frames + 1)
	}
	hot := make([]int, n) // nine in ten to an eighth of the pages
	for i := range hot {
		if rng.IntN(10) < 9 {
			hot[i] = rng.IntN(max(pages/8, 1))
		} else {
			hot[i] = rng.IntN(pages)
		}
	}
	uniform := make([]int, n)
	for i := range uniform {
		uniform[i] = rng.IntN(pages)
	}
	fmt.Fprintf(out, "policies: %d references over %d pages, %d frames; faults\n", n, pages, frames)
	fmt.Fprintf(out, "  %-10s", "")
	for _, p := range append(append([]string{}, policies...), "optimal") {
		fmt.Fprintf(out, " %8s", p)
	}
	fmt.Fprintln(out)
	for _, w := range []struct {
		name string
		refs []int
	}{{"loop", loop}, {"hot/cold", hot}, {"uniform", uniform}} {
		fmt.Fprintf(out, "  %-10s", w.name)
		for _, p := range policies {
			f, err := vmem.Replay(p, frames, w.refs)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, " %8d", f)
		}
		best, err := vmem.Optimal(frames, w.refs)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, " %8d\n", best)
	}
	fmt.Fprintln(out)
	return nil
}

// reach has a process visit its pages at random, many times, with a TLB of
// 64 entries, and reports how many visits it caught.
func reach(n int, seed uint64, out io.Writer) error {
	fmt.Fprintf(out, "tlb: 64 entries, %d random accesses over a working set\n", n)
	for _, ws := range []int{16, 64, 128, 512} {
		m, err := vmem.New(vmem.Config{Frames: ws, TLBSets: 16, TLBWays: 4})
		if err != nil {
			return err
		}
		s := m.NewSpace()
		if err := s.Map(0, uint64(ws)*vmem.PageSize, true); err != nil {
			return err
		}
		rng := rand.New(rand.NewPCG(seed, 2))
		for range n {
			if err := s.Access(uint64(rng.IntN(ws))*vmem.PageSize, false); err != nil {
				return err
			}
		}
		st := m.Stats()
		fmt.Fprintf(out, "  %4d pages: %5.1f%% hit, %d page-table reads\n", ws, 100*float64(st.TLBHits)/float64(st.Accesses), st.WalkReads)
	}
	fmt.Fprintln(out)
	return nil
}

func forking(pages int, out io.Writer) error {
	m, err := vmem.New(vmem.Config{Frames: 2 * pages})
	if err != nil {
		return err
	}
	parent := m.NewSpace()
	if err := parent.Map(0, uint64(pages)*vmem.PageSize, true); err != nil {
		return err
	}
	for p := range pages {
		if err := parent.Write(uint64(p)*vmem.PageSize, []byte{byte(p)}); err != nil {
			return err
		}
	}
	used := 2*pages - m.FreeFrames()
	child, err := parent.Fork()
	if err != nil {
		return err
	}
	forked := 2*pages - m.FreeFrames()
	written := pages / 4
	for p := range written {
		if err := child.Write(uint64(p)*vmem.PageSize, []byte{255}); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "fork: a parent of %d pages uses %d frames; after the fork %d; the child writes %d pages: %d copies, %d frames\n",
		pages, used, forked, written, m.Stats().CowCopies, 2*pages-m.FreeFrames())
	return nil
}
