// Command persist measures what an update costs in a persistent map and a
// persistent sequence, by counting the nodes that it makes, against the copy of
// the whole structure that a program without sharing would make. Counts, not
// times, so that the numbers are the same on every machine.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/muratcanozdemir/data_structures/capstone/persist"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 100000, "entries in the largest structure")
	flag.Parse()
	if err := run(*n, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "persist:", err)
		os.Exit(1)
	}
}

// made counts what f allocates, in nodes, of one kind of structure.
func made(kind string, f func()) float64 {
	before := persist.Allocated(kind)
	f()
	return persist.Allocated(kind) - before
}

func run(n int, out io.Writer) error {
	if n < 100 {
		return fmt.Errorf("n of %d is too few to show anything", n)
	}
	const updates = 1000
	fmt.Fprintf(out, "map: the nodes made by %d updates of a map of n entries, each kept as a new version\n\n", updates)
	fmt.Fprintf(out, "%9s %6s %8s %10s %12s %12s %14s\n", "n", "depth", "nodes", "new/set", "new/insert", "new/delete", "copy would be")
	var last persist.Map[int, int]
	for size := 100; size <= n; size *= 10 {
		m := persist.NewMap[int, int](func(k int) uint64 { return persist.HashUint64(uint64(k)) })
		b := m.Builder()
		for i := 0; i < size; i++ {
			b.Set(i, i)
		}
		m = b.Map()
		st := m.Stats()
		set := made("map", func() {
			for i := 0; i < updates; i++ {
				_ = m.Set(i*7%size, -1)
			}
		})
		ins := made("map", func() {
			for i := 0; i < updates; i++ {
				_ = m.Set(size+i, -1)
			}
		})
		del := made("map", func() {
			for i := 0; i < updates; i++ {
				_ = m.Delete(i * 7 % size)
			}
		})
		fmt.Fprintf(out, "%9d %6d %8d %10.2f %12.2f %12.2f %14d\n", size, st.Depth, st.Nodes,
			set/updates, ins/updates, del/updates, size)
		last = m
	}
	size := last.Len()
	persistent := made("map", func() {
		m := persist.NewMap[int, int](func(k int) uint64 { return persist.HashUint64(uint64(k)) })
		for i := 0; i < size; i++ {
			m = m.Set(i, i)
		}
	})
	builder := made("map", func() {
		b := persist.NewMap[int, int](func(k int) uint64 { return persist.HashUint64(uint64(k)) }).Builder()
		for i := 0; i < size; i++ {
			b.Set(i, i)
		}
		b.Map()
	})
	fmt.Fprintf(out, "\nbuilding %d entries: %.0f nodes made by Set, %.0f by a Builder\n", size, persistent, builder)

	fmt.Fprintf(out, "\nsequence: nodes made by one operation on a sequence of n elements\n\n")
	fmt.Fprintf(out, "%9s %6s %8s %10s %10s %10s %10s\n", "n", "levels", "nodes", "push", "pop", "split mid", "join")
	for size := 100; size <= n; size *= 10 {
		var s persist.Seq[int]
		for i := 0; i < size; i++ {
			s = s.PushBack(i)
		}
		st := s.Stats()
		push := made("seq", func() {
			for i := 0; i < updates; i++ {
				_ = s.PushFront(i)
			}
		})
		pop := made("seq", func() {
			for i := 0; i < updates; i++ {
				_ = s.PopFront()
			}
		})
		var l, r persist.Seq[int]
		cut := made("seq", func() { l, r = s.Split(size / 2) })
		join := made("seq", func() { _ = l.Concat(r) })
		fmt.Fprintf(out, "%9d %6d %8d %10.2f %10.2f %10.0f %10.0f\n", size, st.Levels, st.Nodes, push/updates, pop/updates, cut, join)
	}
	return nil
}
