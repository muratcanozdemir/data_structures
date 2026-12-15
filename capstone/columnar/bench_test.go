package columnar

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

func benchTable(b *testing.B, n int) *Table {
	rng := rand.New(rand.NewPCG(1, 1))
	tbl, _ := NewTable("events", schema...)
	for i := 0; i < n; i++ {
		tbl.Insert(int64(i), countries[rng.IntN(len(countries))], int64(i/1000), int64(rng.IntN(1000)), fmt.Sprint("k", rng.IntN(4)))
	}
	tbl.Flush()
	return tbl
}

func BenchmarkQuery(b *testing.B) {
	tbl := benchTable(b, 200_000)
	for name, q := range map[string]string{
		"sum":      "SELECT count(*), sum(ms) FROM events",
		"group":    "SELECT country, count(*), sum(ms) FROM events GROUP BY country",
		"filtered": "SELECT count(*), sum(ms) FROM events WHERE day >= 100 AND day < 103",
		"text":     "SELECT count(*) FROM events WHERE country = 'jp' AND ms > 900",
	} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if _, err := tbl.Query(q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
