package columnar

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

var schema = []Column{{"id", false}, {"country", true}, {"day", false}, {"ms", false}, {"kind", true}}

var countries = []string{"de", "fr", "jp", "us", "br", "in", "za", "ca", "zz-long-name", ""}

// events builds the same rows in a columnar table and in sqldb. Day only rises
// (so it run-length encodes and zone-maps well), country is low in cardinality
// and ms is noise.
func events(t testing.TB, n int, seed uint64) (*Table, *sqldb.DB, [][]sqldb.Value) {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 1))
	tbl, err := NewTable("events", schema...)
	if err != nil {
		t.Fatal(err)
	}
	tbl.ChunkRows = 256
	db, err := sqldb.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	exec(t, db, "CREATE TABLE events (id INT PRIMARY KEY, country TEXT, day INT, ms INT, kind TEXT)")
	var all [][]sqldb.Value
	tx := db.Begin(false)
	for i := range n {
		row := []sqldb.Value{int64(i), countries[rng.IntN(len(countries))], int64(i / 30), int64(rng.IntN(1000) - 200), fmt.Sprint("k", rng.IntN(4))}
		if err := tbl.Insert(row...); err != nil {
			t.Fatal(err)
		}
		all = append(all, row)
		q := fmt.Sprintf("INSERT INTO events VALUES (%d, '%s', %d, %d, '%s')", row[0], row[1], row[2], row[3], row[4])
		if _, err := tx.Exec(q); err != nil {
			t.Fatal(err)
		}
		if i%500 == 499 {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			tx = db.Begin(false)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return tbl, db, all
}

func exec(t testing.TB, db *sqldb.DB, sql string) (sqldb.Result, error) {
	tx := db.Begin(false)
	r, err := tx.Exec(sql)
	if err != nil {
		tx.Rollback()
		return r, err
	}
	return r, tx.Commit()
}

func sorted(rows [][]sqldb.Value) [][]sqldb.Value {
	rows = slices.Clone(rows)
	slices.SortFunc(rows, func(a, b []sqldb.Value) int {
		return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
	})
	return rows
}

// The queries the two engines must answer alike. Ordered ones end in a unique
// column or a total order, so ties cannot differ.
var queries = []string{
	"SELECT * FROM events WHERE id < 25",
	"SELECT id, ms FROM events WHERE ms > 700 AND day >= 3 AND day <= 6",
	"SELECT id FROM events WHERE country = 'jp' AND kind = 'k2'",
	"SELECT id FROM events WHERE country = 'nowhere'",
	"SELECT id FROM events WHERE country < 'g'",
	"SELECT id FROM events WHERE country > 'g' AND country <= 'jp'",
	"SELECT id FROM events WHERE country >= ''",
	"SELECT id FROM events WHERE day = 7 ORDER BY id DESC LIMIT 5",
	"SELECT id, ms FROM events ORDER BY id DESC LIMIT 10",
	"SELECT count(*) FROM events",
	"SELECT count(*), sum(ms), min(ms), max(ms) FROM events WHERE day < 5",
	"SELECT count(*), min(country), max(country) FROM events",
	"SELECT count(*) FROM events WHERE day > 1000",
	"SELECT country, count(*), sum(ms) FROM events GROUP BY country",
	"SELECT kind, country, count(*), max(ms) FROM events WHERE ms > 0 GROUP BY kind, country",
	"SELECT day, sum(ms) FROM events GROUP BY day ORDER BY day DESC LIMIT 3",
	"SELECT country, count(*) FROM events GROUP BY country ORDER BY country",
	"SELECT kind, min(country) FROM events WHERE day >= 2 GROUP BY kind",
}

func TestAgreesWithSQL(t *testing.T) {
	tbl, db, _ := events(t, 3*256+100, 1) // three full chunks and a short one
	for _, q := range queries {
		want, err := exec(t, db, q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		got, err := tbl.Query(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if !reflect.DeepEqual(got.Columns, want.Columns) {
			t.Errorf("%s: columns %v, want %v", q, got.Columns, want.Columns)
		}
		g, w := got.Rows, want.Rows
		if !strings.Contains(q, "ORDER BY") {
			g, w = sorted(g), sorted(w)
		}
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s:\n got %v\nwant %v", q, head(g), head(w))
		}
	}
}

func prefix(s string, n int) string { return s[:min(n, len(s))] }

func head(rows [][]sqldb.Value) any {
	if len(rows) > 6 {
		return fmt.Sprint(rows[:6], "... of ", len(rows))
	}
	return rows
}

// Random conditions and groupings, against sqldb, over several seeds.
func TestRandomQueriesAgree(t *testing.T) {
	for seed := uint64(1); seed <= 3; seed++ {
		tbl, db, _ := events(t, 2*256+123, seed)
		rng := rand.New(rand.NewPCG(seed, 99))
		ops := []string{"=", "<", ">", "<=", ">="}
		for range 60 {
			var where []string
			for range rng.IntN(3) {
				switch rng.IntN(4) {
				case 0:
					where = append(where, fmt.Sprintf("country %s '%s'", ops[rng.IntN(5)], prefix(countries[rng.IntN(len(countries))], 1+rng.IntN(2))))
				case 1:
					where = append(where, fmt.Sprintf("ms %s %d", ops[rng.IntN(5)], rng.IntN(1000)-250))
				case 2:
					where = append(where, fmt.Sprintf("day %s %d", ops[rng.IntN(5)], rng.IntN(40)-2))
				default:
					where = append(where, fmt.Sprintf("kind %s 'k%d'", ops[rng.IntN(5)], rng.IntN(5)))
				}
			}
			cond := ""
			if where != nil {
				cond = " WHERE " + strings.Join(where, " AND ")
			}
			by := []string{"country", "kind", "day", "country, kind"}[rng.IntN(4)]
			q := fmt.Sprintf("SELECT %s, count(*), sum(ms), min(ms), max(kind) FROM events%s GROUP BY %s", by, cond, by)
			if rng.IntN(3) == 0 {
				q = "SELECT count(*), sum(ms), min(country) FROM events" + cond
			}
			if rng.IntN(3) == 0 {
				q = "SELECT id, country, ms FROM events" + cond
			}
			want, werr := exec(t, db, q)
			got, gerr := tbl.Query(q)
			if (werr == nil) != (gerr == nil) {
				t.Fatalf("%s: sqldb %v, columnar %v", q, werr, gerr)
			}
			if !reflect.DeepEqual(sorted(got.Rows), sorted(want.Rows)) {
				t.Fatalf("seed %d: %s:\n got %v\nwant %v", seed, q, head(sorted(got.Rows)), head(sorted(want.Rows)))
			}
		}
	}
}

func TestZoneMapsSkipChunks(t *testing.T) {
	tbl, _, _ := events(t, 10*256, 2)
	// day rises with id, so a narrow range of days lives in one or two chunks.
	_, st, err := tbl.QueryStats("SELECT count(*) FROM events WHERE day = 70")
	if err != nil {
		t.Fatal(err)
	}
	if st.Chunks != 10 || st.Skipped < 8 {
		t.Errorf("read too much: %+v", st)
	}
	// A string no dictionary holds rules every chunk out without a scan.
	_, st, _ = tbl.QueryStats("SELECT count(*) FROM events WHERE country = 'atlantis'")
	if st.Skipped != st.Chunks || st.Matched != 0 {
		t.Errorf("%+v", st)
	}
}

func TestEncodings(t *testing.T) {
	// A sorted column is a few runs; noise stays plain.
	days, noise := make([]int64, 4096), make([]int64, 4096)
	for i := range days {
		days[i], noise[i] = int64(i/1000), int64(i*7919%1013)
	}
	if s := encodeInts(days); !s.rle || len(s.vals) != 5 {
		t.Errorf("days: rle=%v runs=%d", s.rle, len(s.vals))
	}
	if s := encodeInts(noise); s.rle {
		t.Error("noise run-length encoded")
	}
	text := encodeText([]string{"b", "b", "a", "a", "a", "c"})
	if !slices.Equal(text.dict, []string{"a", "b", "c"}) {
		t.Fatalf("dict %v", text.dict)
	}
	for i, want := range []string{"b", "b", "a", "a", "a", "c"} {
		if got := text.value(text.at(i)); got != want {
			t.Errorf("row %d: %v, want %v", i, got, want)
		}
	}
	tbl, _, _ := events(t, 4*256, 3)
	enc, plain := tbl.Size()
	if enc*10 > plain*7 {
		t.Errorf("encoding saved little: %d of %d bytes", enc, plain)
	}
}

func TestErrors(t *testing.T) {
	tbl, _, _ := events(t, 10, 4)
	for _, q := range []string{
		"SELECT nope FROM events",
		"SELECT id FROM other",
		"SELECT id FROM events WHERE country = 3",
		"SELECT id FROM events WHERE ms = 'x'",
		"SELECT sum(country) FROM events",
		"SELECT country, count(*) FROM events",
		"SELECT * FROM events GROUP BY day",
		"SELECT day, count(*) FROM events GROUP BY day ORDER BY ms",
		"SELECT id FROM events ORDER BY count(*)",
		"SELECT a.id FROM events JOIN events ON id = id",
		"UPDATE events SET ms = 1",
		"SELEC",
	} {
		if _, err := tbl.Query(q); err == nil {
			t.Errorf("%s: no error", q)
		}
	}
	if err := tbl.Insert(int64(1)); err == nil {
		t.Error("short row accepted")
	}
	if err := tbl.Insert("x", "x", int64(1), int64(1), "x"); err == nil {
		t.Error("wrong type accepted")
	}
	if _, err := NewTable("t", Column{"a", false}, Column{"a", true}); err == nil {
		t.Error("repeated column accepted")
	}
}

// A query may name the table with its columns, as it may of the row store.
func TestQualifiedNames(t *testing.T) {
	tbl, err := NewTable("t", Column{Name: "k", Text: true}, Column{Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := tbl.Insert("a", int64(1)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"SELECT t.k FROM t WHERE t.x = 1 ORDER BY t.k",
		"SELECT k, sum(t.x) FROM t GROUP BY t.k ORDER BY sum(x)",
		"SELECT t.k, count(*) FROM t GROUP BY k ORDER BY t.k",
	} {
		if r, err := tbl.Query(query); err != nil || len(r.Rows) != 1 {
			t.Errorf("%s: %v, %v", query, r.Rows, err)
		}
	}
	if _, err := tbl.Query("SELECT u.k FROM t"); err == nil {
		t.Error("accepted another table's column")
	}
}

func TestSumOverflow(t *testing.T) {
	tbl, _ := NewTable("t", Column{"x", false})
	for _, v := range []int64{1 << 62, 1 << 62, 1 << 62} {
		tbl.Insert(v)
	}
	if _, err := tbl.Query("SELECT sum(x) FROM t"); err == nil {
		t.Error("overflow not reported")
	}
}

func TestEmpty(t *testing.T) {
	tbl, _ := NewTable("t", Column{"x", false}, Column{"s", true})
	r, err := tbl.Query("SELECT count(*) FROM t")
	if err != nil || !reflect.DeepEqual(r.Rows, [][]sqldb.Value{{int64(0)}}) {
		t.Errorf("%v %v", r, err)
	}
	r, _ = tbl.Query("SELECT sum(x) FROM t")
	if r.Rows != nil {
		t.Errorf("sum of nothing: %v", r.Rows)
	}
	r, _ = tbl.Query("SELECT * FROM t")
	if r.Rows != nil {
		t.Errorf("%v", r.Rows)
	}
}
