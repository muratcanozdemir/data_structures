package sqldb

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
)

// plainTable is a table as the reference evaluator sees it: every row, and
// which column is the key.
type plainTable struct {
	name string
	cols []string
	rows [][]int64
}

// reference evaluates a query the obvious way, over every combination of rows.
type reference struct {
	tables []plainTable
	on     [][2][2]int // {table, column} = {table, column}
	where  []struct {
		at    [2]int
		op    string
		value int64
	}
}

func (r reference) rows() [][][]int64 {
	combos := [][][]int64{nil}
	for _, t := range r.tables {
		var next [][][]int64
		for _, c := range combos {
			for _, row := range t.rows {
				next = append(next, append(slices.Clip(c), row))
			}
		}
		combos = next
	}
	return slices.DeleteFunc(combos, func(c [][]int64) bool {
		for _, e := range r.on {
			if c[e[0][0]][e[0][1]] != c[e[1][0]][e[1][1]] {
				return true
			}
		}
		for _, w := range r.where {
			v := c[w.at[0]][w.at[1]]
			ok := map[string]bool{"=": v == w.value, "<": v < w.value, ">": v > w.value,
				"<=": v <= w.value, ">=": v >= w.value}[w.op]
			if !ok {
				return true
			}
		}
		return false
	})
}

func sortedRows(rows []string) []string {
	slices.Sort(rows)
	return rows
}

// Whatever plan is chosen, the answer is the one the obvious way gives.
func TestPlansAgreeWithReference(t *testing.T) {
	used := map[string]int{}
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 1))
		db := open(t, t.TempDir())
		var tables []plainTable
		for i := range 2 + rng.IntN(3) {
			table := plainTable{name: fmt.Sprint("t", i), cols: []string{"id", "a", "b"}}
			run(t, db, fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, a INT, b INT)", table.name))
			for _, column := range []string{"a", "b"} {
				if rng.IntN(2) == 0 {
					run(t, db, fmt.Sprintf("CREATE INDEX ON %s (%s)", table.name, column))
				}
			}
			spread := 1 + rng.Int64N(20)
			for id := range rng.IntN([]int{5, 25, 60}[rng.IntN(3)]) {
				row := []int64{int64(id), rng.Int64N(spread) - 3, rng.Int64N(5)}
				run(t, db, fmt.Sprintf("INSERT INTO %s VALUES (%d, %d, %d)", table.name, row[0], row[1], row[2]))
				table.rows = append(table.rows, row)
			}
			if rng.IntN(3) != 0 {
				run(t, db, "ANALYZE "+table.name)
			}
			tables = append(tables, table)
		}
		for range 40 {
			query, ref, columns, group, orderBy, desc := randomQuery(rng, tables)
			result := run(t, db, query)
			for _, step := range run(t, db, "EXPLAIN "+query).Plan {
				for _, kind := range []string{"nested loop join", "hash join", "merge join", "primary key lookup",
					"primary key range", "index ", "full scan", "sort by"} {
					if strings.HasPrefix(strings.TrimSpace(step), kind) {
						used[kind]++
					}
				}
			}
			var want []string
			joined := ref.rows()
			if group < 0 {
				for _, c := range joined {
					var out []int64
					for _, at := range columns {
						out = append(out, c[at[0]][at[1]])
					}
					want = append(want, fmt.Sprint(out))
				}
			} else {
				// COUNT, SUM, MIN and MAX of one column by another.
				groups := map[int64][]int64{}
				for _, c := range joined {
					key := c[columns[0][0]][columns[0][1]]
					groups[key] = append(groups[key], c[columns[1][0]][columns[1][1]])
				}
				for key, values := range groups {
					sum := int64(0)
					for _, v := range values {
						sum += v
					}
					want = append(want, fmt.Sprint([]int64{key, int64(len(values)), sum,
						slices.Min(values), slices.Max(values)}))
				}
			}
			var got []string
			for _, row := range result.Rows {
				got = append(got, fmt.Sprint(row))
			}
			if orderBy >= 0 && !slices.IsSortedFunc(result.Rows, func(a, b []Value) int {
				if desc {
					a, b = b, a
				}
				return cmp.Compare(a[orderBy].(int64), b[orderBy].(int64))
			}) {
				t.Fatalf("seed %d: %s\nout of order: %v\n%q", seed, query, result.Rows, run(t, db, "EXPLAIN "+query).Plan)
			}
			if !slices.Equal(sortedRows(got), sortedRows(want)) {
				t.Fatalf("seed %d: %s\n got %v\nwant %v\n%q", seed, query, got, want, run(t, db, "EXPLAIN "+query).Plan)
			}
		}
		db.Close()
	}
	t.Log(used)
	for _, kind := range []string{"nested loop join", "hash join", "merge join", "primary key lookup",
		"primary key range", "index ", "full scan", "sort by"} {
		if used[kind] < 20 {
			t.Errorf("%q was in only %d plans", kind, used[kind])
		}
	}
}

// randomQuery joins the tables in a chain or a star, in a random order of
// writing, and returns what the reference needs to answer it.
func randomQuery(rng *rand.Rand, all []plainTable) (query string, ref reference, columns [][2]int, group, orderBy int, desc bool) {
	order := rng.Perm(len(all))
	for _, i := range order {
		ref.tables = append(ref.tables, all[i])
	}
	column := func(at [2]int) string { return ref.tables[at[0]].name + "." + ref.tables[at[0]].cols[at[1]] }
	pick := func() [2]int { return [2]int{rng.IntN(len(ref.tables)), rng.IntN(3)} }
	var from strings.Builder
	from.WriteString(ref.tables[0].name)
	for i := 1; i < len(ref.tables); i++ {
		from.WriteString(" JOIN " + ref.tables[i].name + " ON ")
		for n := range 1 + rng.IntN(4)/3 {
			e := [2][2]int{{rng.IntN(i), rng.IntN(3)}, {i, rng.IntN(3)}}
			if n > 0 {
				from.WriteString(" AND ")
			}
			from.WriteString(column(e[0]) + " = " + column(e[1]))
			ref.on = append(ref.on, e)
		}
	}
	var where []string
	for range rng.IntN(4) {
		at, op, value := pick(), []string{"=", "<", ">", "<=", ">="}[rng.IntN(5)], rng.Int64N(14)-4
		where = append(where, fmt.Sprintf("%s %s %d", column(at), op, value))
		ref.where = append(ref.where, struct {
			at    [2]int
			op    string
			value int64
		}{at, op, value})
	}
	clause := ""
	if where != nil {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	group, orderBy, desc = -1, -1, rng.IntN(3) == 0
	direction := ""
	if desc {
		direction = " DESC"
	}
	if rng.IntN(3) == 0 {
		key, value := pick(), pick()
		columns, group = [][2]int{key, value}, 0
		v := column(value)
		query = fmt.Sprintf("SELECT %s, COUNT(*), SUM(%s), MIN(%s), MAX(%s) FROM %s%s GROUP BY %s",
			column(key), v, v, v, from.String(), clause, column(key))
		if rng.IntN(2) == 0 {
			orderBy = rng.IntN(2)
			query += " ORDER BY " + []string{column(key), "COUNT(*)"}[orderBy] + direction
		}
		return query, ref, columns, group, orderBy, desc
	}
	var names []string
	for range 1 + rng.IntN(3) {
		at := pick()
		columns, names = append(columns, at), append(names, column(at))
	}
	query = fmt.Sprintf("SELECT %s FROM %s%s", strings.Join(names, ", "), from.String(), clause)
	if rng.IntN(2) == 0 {
		orderBy = rng.IntN(len(columns))
		query += " ORDER BY " + names[orderBy] + direction
	}
	return query, ref, columns, group, orderBy, desc
}

// counting counts what a statement reads.
type counting struct {
	Store
	read int
}

func (c *counting) Get(key string) ([]byte, error) {
	c.read++
	return c.Store.Get(key)
}

func (c *counting) Scan(from, to string) ([]bptree.Pair, error) {
	pairs, err := c.Store.Scan(from, to)
	c.read += len(pairs)
	return pairs, err
}

// Statistics let the planner start from the few rows that matter, wherever
// their table is written in the query.
func TestStatisticsChooseTheOrder(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	run(t, db, "CREATE TABLE items (id INT PRIMARY KEY, sale INT, sku INT)",
		"CREATE TABLE sales (id INT PRIMARY KEY, shop INT)",
		"CREATE TABLE shops (id INT PRIMARY KEY, city TEXT)",
		"CREATE INDEX ON items (sale)", "CREATE INDEX ON sales (shop)")
	load := db.Begin(false)
	insert := func(format string, args ...any) {
		if _, err := load.Exec(fmt.Sprintf(format, args...)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 50 {
		city := "big"
		if i == 7 {
			city = "small"
		}
		insert("INSERT INTO shops VALUES (%d, '%s')", i, city)
	}
	for i := range 500 {
		insert("INSERT INTO sales VALUES (%d, %d)", i, i%50)
	}
	for i := range 2000 {
		insert("INSERT INTO items VALUES (%d, %d, %d)", i, i%500, i%11)
	}
	if err := load.Commit(); err != nil {
		t.Fatal(err)
	}
	const query = "SELECT COUNT(*) FROM items JOIN sales ON items.sale = sales.id " +
		"JOIN shops ON sales.shop = shops.id WHERE shops.city = 'small'"
	read := func() int {
		c := &counting{Store: db.Begin(false)}
		result, err := Execute(c, query)
		if err != nil || fmt.Sprint(result.Rows) != "[[40]]" {
			t.Fatal(result.Rows, err)
		}
		return c.read
	}
	before := read()
	run(t, db, "ANALYZE items", "ANALYZE sales", "ANALYZE shops")
	explains(t, db, query,
		"aggregate",
		"nested loop join on sales.id = items.sale",
		"  nested loop join on shops.id = sales.shop",
		"    full scan of shops",
		"    index shop on sales",
		"  index sale on items")
	after := read()
	t.Logf("%d keys read without statistics, %d with", before, after)
	if after*5 > before {
		t.Errorf("%d keys read with statistics, %d without", after, before)
	}
}

// Two tables already in order of the key are merged, not hashed.
func TestMergeJoinUsesTheOrder(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	run(t, db, "CREATE TABLE a (id INT PRIMARY KEY, x INT)", "CREATE TABLE b (id INT PRIMARY KEY, y INT)")
	for i := range 30 {
		run(t, db, fmt.Sprintf("INSERT INTO a VALUES (%d, %d)", i, -i), fmt.Sprintf("INSERT INTO b VALUES (%d, %d)", i*2, i))
	}
	run(t, db, "ANALYZE a", "ANALYZE b")
	const query = "SELECT a.id, y FROM a JOIN b ON a.id = b.id WHERE a.id < 7 AND b.id < 7 ORDER BY b.id"
	explains(t, db, "SELECT * FROM a JOIN b ON a.id = b.id ORDER BY b.id",
		"merge join on a.id = b.id", "  full scan of a", "  full scan of b")
	want(t, db, query, "[[0 0] [2 1] [4 2] [6 3]]")
}

func TestGroupBy(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	run(t, db, "CREATE TABLE t (id INT PRIMARY KEY, who TEXT, n INT)")
	want(t, db, "SELECT COUNT(*) FROM t", "[[0]]")
	want(t, db, "SELECT SUM(n) FROM t", "[]")
	want(t, db, "SELECT who, COUNT(*) FROM t GROUP BY who", "[]")
	run(t, db, "INSERT INTO t VALUES (1, 'b', 5)", "INSERT INTO t VALUES (2, 'a', -2)", "INSERT INTO t VALUES (3, 'b', 9)")
	want(t, db, "SELECT who, COUNT(*), SUM(n), MIN(n), MAX(who) FROM t GROUP BY who ORDER BY who",
		"[[a 1 -2 -2 a] [b 2 14 5 b]]")
	want(t, db, "SELECT who, SUM(n) FROM t GROUP BY who ORDER BY SUM(n) DESC LIMIT 1", "[[b 14]]")
	want(t, db, "SELECT COUNT(*), SUM(n) FROM t", "[[3 12]]")
	run(t, db, "INSERT INTO t VALUES (4, 'a', 9223372036854775807)", "INSERT INTO t VALUES (5, 'a', 100)")
	for _, bad := range []string{
		"SELECT SUM(n) FROM t", "SELECT SUM(who) FROM t", "SELECT who, COUNT(*) FROM t", "SELECT * FROM t GROUP BY who",
		"SELECT who FROM t GROUP BY who ORDER BY n", "SELECT who FROM t ORDER BY COUNT(*)", "SELECT MIN(*) FROM t",
		"ANALYZE missing", "SELECT * FROM t JOIN t ON t.id = t.id",
	} {
		tx := db.Begin(false)
		if _, err := tx.Exec(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
		tx.Rollback()
	}
}

func TestAsManyTablesAsAllowed(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	query := "SELECT COUNT(*) FROM t0"
	for i := range maxTables + 1 {
		run(t, db, fmt.Sprintf("CREATE TABLE t%d (id INT PRIMARY KEY, k INT)", i),
			fmt.Sprintf("INSERT INTO t%d VALUES (1, 1)", i))
		if i > 0 && i < maxTables {
			query += fmt.Sprintf(" JOIN t%d ON t%d.k = t0.id", i, i)
		}
	}
	want(t, db, query, "[[1]]")
	tx := db.Begin(false)
	defer tx.Rollback()
	if _, err := tx.Exec(query + fmt.Sprintf(" JOIN t%d ON t%d.k = t0.id", maxTables, maxTables)); err == nil {
		t.Error("joined more tables than allowed")
	}
}
