// Command compare partitions both key-value stores and prints what happened, or
// with -rows times the row store against the column store.
package main

import (
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/compare"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	keys := flag.Int("keys", 50, "number of keys to write")
	rows := flag.Int("rows", 0, "instead, load this many events into the row store and the column store and time five queries")
	flag.Parse()
	if *rows > 0 {
		engines(*rows)
		return
	}
	results, err := compare.Run(*keys)
	if err != nil {
		log.Fatal(err)
	}
	raft, dynamo := results[0], results[1]
	fmt.Printf("%d keys, nodes n1 and n2 cut off from n3, n4 and n5\n\n", *keys)
	fmt.Printf("%-28s %10s %10s\n", "", "raft", "dynamo")
	row := func(name string, a, b any) { fmt.Printf("%-28s %10v %10v\n", name, a, b) }
	row("writes accepted, n1+n2 side", raft.SmallWrites, dynamo.SmallWrites)
	row("writes accepted, n3-5 side", raft.LargeWrites, dynamo.LargeWrites)
	row("reads served, n1+n2 side", raft.SmallReads, dynamo.SmallReads)
	row("reads served, n3-5 side", raft.LargeReads, dynamo.LargeReads)
	row("reads missing a write", raft.StaleReads, dynamo.StaleReads)
	row("conflicting keys after heal", raft.Conflicts, dynamo.Conflicts)
	row("acknowledged writes lost", raft.LostWrites, dynamo.LostWrites)
	row("agreement after heal", raft.Healing.Round(time.Millisecond), dynamo.Healing.Round(time.Millisecond))
}

func engines(rows int) {
	l, err := compare.RowsVsColumns(rows)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%d events; the column store holds them in %d KiB encoded, %d KiB if stored as they are\n\n", l.Rows, l.EncodedBytes>>10, l.RawBytes>>10)
	fmt.Printf("%12s %12s %8s  %s\n", "rows (sqldb)", "columns", "skipped", "query")
	for _, q := range l.Queries {
		fmt.Printf("%12v %12v %4d/%-3d  %s\n", q.Row.Round(time.Microsecond), q.Column.Round(time.Microsecond), q.ChunksSkipped, q.Chunks, q.SQL)
	}
}
