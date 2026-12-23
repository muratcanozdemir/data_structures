package sqldb

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
	"github.com/muratcanozdemir/data_structures/capstone/skiplist"
)

func open(t *testing.T, dir string) *DB {
	t.Helper()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// run executes statements, each in its own transaction, returning the last.
func run(t *testing.T, db *DB, statements ...string) (last Result) {
	t.Helper()
	for _, s := range statements {
		tx := db.Begin(false)
		result, err := tx.Exec(s)
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		last = result
	}
	return last
}

func want(t *testing.T, db *DB, query, rows string) {
	t.Helper()
	if got := fmt.Sprint(run(t, db, query).Rows); got != rows {
		t.Fatalf("%s\n got %s\nwant %s", query, got, rows)
	}
}

// explains checks the steps of a plan, whatever it expects them to cost.
func explains(t *testing.T, db *DB, query string, steps ...string) {
	t.Helper()
	got := run(t, db, "EXPLAIN "+query).Plan
	for i := range got {
		got[i], _, _ = strings.Cut(got[i], " (rows=")
	}
	if !slices.Equal(got, steps) {
		t.Errorf("%s\n got %q\nwant %q", query, got, steps)
	}
}

func TestSQL(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir)
	run(t, db,
		"CREATE TABLE users (id INT PRIMARY KEY, name TEXT, age INT)",
		"CREATE TABLE orders (id INT PRIMARY KEY, user_id INT, item TEXT)",
		"INSERT INTO users VALUES (1, 'ann', 41)",
		"INSERT INTO users VALUES (-5, 'bob', 17)",
		"INSERT INTO users VALUES (2, 'o''neil', 30)",
		"INSERT INTO orders VALUES (10, 1, 'tea')",
		"INSERT INTO orders VALUES (11, 2, 'jam')",
		"INSERT INTO orders VALUES (12, 1, 'oats')",
		"CREATE INDEX ON users (age)",
		"CREATE INDEX ON orders (user_id)")
	check := func() {
		t.Helper()
		want(t, db, "SELECT id FROM users", "[[-5] [1] [2]]")
		want(t, db, "SELECT name FROM users WHERE id > -5 AND id <= 1", "[[ann]]")
		want(t, db, "SELECT name FROM users WHERE age >= 18 ORDER BY name DESC", "[[o'neil] [ann]]")
		want(t, db, "SELECT name, item FROM users JOIN orders ON users.id = orders.user_id WHERE age > 35 ORDER BY item",
			"[[ann oats] [ann tea]]")
		want(t, db, "SELECT COUNT(*) FROM orders WHERE user_id = 1", "[[2]]")
		explains(t, db, "SELECT * FROM users WHERE id = 1", "primary key lookup on users")
		explains(t, db, "SELECT * FROM users WHERE age = 30", "index age on users")
		explains(t, db, "SELECT * FROM users WHERE name = 'ann'", "full scan of users")
	}
	check()
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	check() // from the B+ tree
	db.Close()
	db = open(t, dir)
	defer db.Close()
	check()
	run(t, db, "UPDATE users SET age = 18 WHERE users.name = 'bob'", "DELETE FROM users WHERE users.id = 2")
	want(t, db, "SELECT name FROM users WHERE age >= 18 AND age < 40", "[[bob]]")
	want(t, db, "SELECT COUNT(*) FROM users WHERE age = 17", "[[0]]")
}

func TestErrors(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	run(t, db, "CREATE TABLE t (id INT PRIMARY KEY, name TEXT)", "INSERT INTO t VALUES (1, 'a')")
	for _, bad := range []string{
		"INSERT INTO t VALUES (1, 'b')", "INSERT INTO t VALUES ('x', 'b')", "INSERT INTO t VALUES (2)",
		"SELECT * FROM missing", "SELECT nope FROM t", "SELECT * FROM t WHERE id = 'a'",
		"UPDATE t SET id = 2", "SELECT * FROM t LIMIT -1", "SELECT * FROM t WHERE", "DROP TABLE t",
		"SELECT 'unterminated", "CREATE TABLE u (a INT)",
	} {
		tx := db.Begin(false)
		if _, err := tx.Exec(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
		tx.Rollback()
	}
}

func TestIsolation(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	run(t, db, "CREATE TABLE doctors (id INT PRIMARY KEY, oncall INT)",
		"INSERT INTO doctors VALUES (1, 1)", "INSERT INTO doctors VALUES (2, 1)")

	// A snapshot does not move, and two writers of one row cannot both commit.
	reader, a, b := db.Begin(false), db.Begin(false), db.Begin(false)
	a.Exec("UPDATE doctors SET oncall = 5 WHERE id = 1")
	b.Exec("UPDATE doctors SET oncall = 7 WHERE id = 1")
	if err := a.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := b.Commit(); !errors.Is(err, ErrConflict) {
		t.Fatalf("lost update allowed: %v", err)
	}
	if r, _ := reader.Exec("SELECT oncall FROM doctors WHERE id = 1"); fmt.Sprint(r.Rows) != "[[1]]" {
		t.Fatalf("snapshot moved: %v", r.Rows)
	}
	reader.Rollback()
	run(t, db, "UPDATE doctors SET oncall = 1")

	// Write skew: each doctor sees two on call and leaves, touching only their
	// own row. Snapshot isolation allows it; serializable does not.
	for _, serializable := range []bool{false, true} {
		run(t, db, "UPDATE doctors SET oncall = 1")
		first, second := db.Begin(serializable), db.Begin(serializable)
		for i, tx := range []*Txn{first, second} {
			r, err := tx.Exec("SELECT COUNT(*) FROM doctors WHERE oncall = 1")
			if err != nil || fmt.Sprint(r.Rows) != "[[2]]" {
				t.Fatal(r.Rows, err)
			}
			if _, err := tx.Exec(fmt.Sprintf("UPDATE doctors SET oncall = 0 WHERE id = %d", i+1)); err != nil {
				t.Fatal(err)
			}
		}
		if err := first.Commit(); err != nil {
			t.Fatal(err)
		}
		err := second.Commit()
		if serializable != errors.Is(err, ErrConflict) {
			t.Fatalf("serializable=%v: %v", serializable, err)
		}
	}
}

func TestStoreMatchesMapAcrossCheckpointsAndRestarts(t *testing.T) {
	dir, model, rng := t.TempDir(), map[string]string{}, rand.New(rand.NewPCG(1, 2))
	db := open(t, dir)
	for step := range 600 {
		tx := db.Begin(false)
		key := fmt.Sprintf("k%03d", rng.IntN(300))
		if rng.IntN(4) == 0 {
			tx.Delete(key)
			delete(model, key)
		} else {
			tx.Set(key, fmt.Append(nil, step))
			model[key] = fmt.Sprint(step)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if step%97 == 0 {
			if err := db.Checkpoint(); err != nil {
				t.Fatal(err)
			}
		}
		if step%151 == 0 {
			db.Close()
			db = open(t, dir)
		}
	}
	defer db.Close()
	tx := db.Begin(false)
	pairs, err := tx.Scan("k", "l")
	if err != nil || len(pairs) != len(model) {
		t.Fatalf("%d pairs, want %d: %v", len(pairs), len(model), err)
	}
	for _, p := range pairs {
		if model[p.Key] != string(p.Value) {
			t.Fatalf("%s = %s, want %s", p.Key, p.Value, model[p.Key])
		}
	}
}

func TestTreeAndSkipList(t *testing.T) {
	var pairs []bptree.Pair
	list := skiplist.New[int]()
	for i := range 20_000 {
		pairs = append(pairs, bptree.Pair{Key: fmt.Sprintf("%06d", i*2), Value: fmt.Append(nil, i)})
	}
	for _, i := range rand.Perm(1000) {
		list.Set(pairs[i].Key, i)
	}
	var keys []string
	list.Ascend("", func(k string, _ int) bool { keys = append(keys, k); return true })
	if list.Len() != 1000 || !slices.IsSorted(keys) {
		t.Fatal("skip list out of order")
	}

	path := t.TempDir() + "/tree"
	if err := bptree.Write(path, pairs, 7); err != nil {
		t.Fatal(err)
	}
	tree, err := bptree.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	for i := 0; i < len(pairs); i += 37 {
		v, ok, err := tree.Get(pairs[i].Key)
		if err != nil || !ok || string(v) != fmt.Sprint(i) {
			t.Fatal(pairs[i].Key, string(v), ok, err)
		}
	}
	before := tree.PagesRead
	for i := 1; i < 20_000; i += 2 {
		if _, ok, _ := tree.Get(fmt.Sprintf("%06d", i)); ok {
			t.Fatal("found a missing key")
		}
	}
	t.Logf("%d misses read %d pages", 10_000, tree.PagesRead-before)
	var got []string
	if err := tree.Scan("000100", "000120", func(p bptree.Pair) { got = append(got, p.Key) }); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != "[000100 000102 000104 000106 000108 000110 000112 000114 000116 000118]" {
		t.Fatal(got)
	}
}

func TestCheckpointKeepsAnyKey(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	keys := []string{"", "a", "\x7f", "\xff\xff"}
	for _, key := range keys {
		tx := db.Begin(false)
		tx.Set(key, []byte("v"))
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // the second one reads the tree the first one wrote
		if err := db.Checkpoint(); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range keys {
		tx := db.Begin(false)
		if v, err := tx.Get(key); err != nil || string(v) != "v" {
			t.Errorf("lost %q: %v", key, err)
		}
		tx.Rollback()
	}
}

// An index built while another transaction writes must not miss its row.
func TestIndexCreatedDuringInsert(t *testing.T) {
	for _, insertFirst := range []bool{true, false} {
		db := open(t, t.TempDir())
		run(t, db, "CREATE TABLE t (id INT PRIMARY KEY, n INT)")
		ddl, dml := db.Begin(false), db.Begin(false)
		ddl.Exec("CREATE INDEX ON t (n)")
		dml.Exec("INSERT INTO t VALUES (1, 7)")
		first, second := ddl, dml
		if insertFirst {
			first, second = dml, ddl
		}
		e1, e2 := first.Commit(), second.Commit()
		all := run(t, db, "SELECT COUNT(*) FROM t").Rows
		indexed := run(t, db, "SELECT COUNT(*) FROM t WHERE n = 7").Rows
		if fmt.Sprint(all) != fmt.Sprint(indexed) {
			t.Errorf("insertFirst=%v: %v rows, index finds %v (commit errors %v, %v)", insertFirst, all, indexed, e1, e2)
		}
		db.Close()
	}
}

func TestExtremeIndexedValues(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	run(t, db, "CREATE TABLE t (id INT PRIMARY KEY, n INT)", "CREATE INDEX ON t (n)",
		"INSERT INTO t VALUES (9223372036854775807, 9223372036854775807)")
	want(t, db, "SELECT COUNT(*) FROM t WHERE n > 5", "[[1]]")
}

func TestEmptyValueSurvivesCheckpoints(t *testing.T) {
	db := open(t, t.TempDir())
	defer db.Close()
	tx := db.Begin(false)
	tx.Set("k", []byte{})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if i > 0 {
			if err := db.Checkpoint(); err != nil {
				t.Fatal(err)
			}
		}
		tx := db.Begin(false)
		if v, err := tx.Get("k"); err != nil || v == nil {
			t.Errorf("gone after %d checkpoints: %v", i, err)
		}
		tx.Rollback()
	}
}

func TestSecondOpenIsRefused(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir)
	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("opened twice: %v", err)
	}
	db.Close()
	open(t, dir).Close()
}

// The last byte of an integer's key can be anything, including one that is not
// valid text.
func TestRangeAfterAnyKey(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run(t, db, "CREATE TABLE t (id INT PRIMARY KEY)")
	for i := range 300 {
		run(t, db, fmt.Sprintf("INSERT INTO t VALUES (%d)", i))
	}
	for _, at := range []int{0, 127, 128, 200, 254, 255, 256} {
		for op, want := range map[string]int{"=": 1, ">": 299 - at, ">=": 300 - at, "<": at, "<=": at + 1} {
			where := fmt.Sprintf("SELECT * FROM t WHERE id %s %d", op, at)
			if got := len(run(t, db, where).Rows); got != want {
				t.Errorf("%s: %d rows, want %d", where, got, want)
			}
		}
	}
}
