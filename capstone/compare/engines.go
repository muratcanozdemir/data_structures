package compare

import (
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"context"
	"github.com/muratcanozdemir/data_structures/capstone/columnar"
	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

// Query is one analytic query run on both engines.
type Query struct {
	SQL           string
	Row, Column   time.Duration // best of several runs
	ChunksSkipped int
	Chunks        int
}

// Layout is what the experiment found.
type Layout struct {
	Rows                   int
	EncodedBytes, RawBytes int // of the columnar table
	Queries                []Query
}

var engineQueries = []string{
	"SELECT count(*), sum(bytes), min(ms), max(ms) FROM events",
	"SELECT count(*), sum(bytes) FROM events WHERE day >= 80 AND day < 83",
	"SELECT country, count(*), sum(bytes) FROM events GROUP BY country",
	"SELECT kind, country, count(*), max(ms) FROM events WHERE ms > 900 GROUP BY kind, country",
	"SELECT id, ms FROM events WHERE country = 'jp' AND kind = 'k3' AND ms > 990",
}

// RowsVsColumns loads one event log into the row store (sqldb) and the
// column store (columnar), checks that both answer five queries alike, and
// times them. Events arrive in time order, so day rises with id.
func RowsVsColumns(rows int) (_ Layout, err error) {
	_, end := layouts.Trace(context.Background())
	defer end(&err)
	dir, err := os.MkdirTemp("", "compare-")
	if err != nil {
		return Layout{}, err
	}
	defer os.RemoveAll(dir)
	db, err := sqldb.Open(dir)
	if err != nil {
		return Layout{}, err
	}
	defer db.Close()
	cols, err := columnar.NewTable("events",
		columnar.Column{Name: "id"}, columnar.Column{Name: "country", Text: true}, columnar.Column{Name: "day"},
		columnar.Column{Name: "ms"}, columnar.Column{Name: "bytes"}, columnar.Column{Name: "kind", Text: true})
	if err != nil {
		return Layout{}, err
	}
	run := func(sql string) (sqldb.Result, error) {
		tx := db.Begin(false)
		r, err := tx.Exec(sql)
		if err != nil {
			tx.Rollback()
			return r, err
		}
		return r, tx.Commit()
	}
	if _, err := run("CREATE TABLE events (id INT PRIMARY KEY, country TEXT, day INT, ms INT, bytes INT, kind TEXT)"); err != nil {
		return Layout{}, err
	}
	countries := []string{"de", "fr", "jp", "us", "br", "in", "za", "ca", "nl", "se", "pl", "mx"}
	rng := rand.New(rand.NewPCG(7, 7))
	tx := db.Begin(false)
	for i := range rows {
		row := []sqldb.Value{int64(i), countries[rng.IntN(len(countries))], int64(i / 1000), int64(rng.IntN(1000)), int64(rng.IntN(1 << 20)), fmt.Sprint("k", rng.IntN(5))}
		if err := cols.Insert(row...); err != nil {
			return Layout{}, err
		}
		q := fmt.Sprintf("INSERT INTO events VALUES (%d, '%s', %d, %d, %d, '%s')", row[0], row[1], row[2], row[3], row[4], row[5])
		if _, err := tx.Exec(q); err != nil {
			return Layout{}, err
		}
		if i%1000 == 999 || i == rows-1 {
			if err := tx.Commit(); err != nil {
				return Layout{}, err
			}
			tx = db.Begin(false)
		}
	}
	tx.Rollback()
	out := Layout{Rows: rows}
	out.EncodedBytes, out.RawBytes = cols.Size()
	for _, sql := range engineQueries {
		q := Query{SQL: sql}
		var want, got sqldb.Result
		best := func(f func() error) (time.Duration, error) {
			d := time.Duration(1 << 62)
			for range 3 {
				start := time.Now()
				if err := f(); err != nil {
					return 0, err
				}
				d = min(d, time.Since(start))
			}
			return d, nil
		}
		if q.Row, err = best(func() (err error) { want, err = run(sql); return }); err != nil {
			return out, fmt.Errorf("%s: %w", sql, err)
		}
		if q.Column, err = best(func() (err error) { got, err = cols.Query(sql); return }); err != nil {
			return out, fmt.Errorf("%s: %w", sql, err)
		}
		_, st, _ := cols.QueryStats(sql)
		q.Chunks, q.ChunksSkipped = st.Chunks, st.Skipped
		// Rows come in the order each engine finds them; the sets must agree.
		order := func(r [][]sqldb.Value) [][]sqldb.Value {
			r = slices.Clone(r)
			slices.SortFunc(r, func(a, b []sqldb.Value) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
			return r
		}
		if !reflect.DeepEqual(order(got.Rows), order(want.Rows)) {
			return out, fmt.Errorf("%s: the engines disagree:\n columnar %v\n sqldb    %v", sql, got.Rows, want.Rows)
		}
		out.Queries = append(out.Queries, q)
	}
	return out, nil
}
