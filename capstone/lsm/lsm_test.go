package lsm

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func open(t *testing.T, dir string) *DB {
	t.Helper()
	db, err := Open(dir, Options{MemtableBytes: 600, MaxTables: 3})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func check(t *testing.T, db *DB, key string, model map[string]string) {
	t.Helper()
	value, ok, err := db.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	want, exists := model[key]
	if ok != exists || (ok && string(value) != want) {
		t.Fatalf("Get(%q) = %q, %v; want %q, %v", key, value, ok, want, exists)
	}
}

func TestMatchesMapAcrossRestarts(t *testing.T) {
	dir, model, rng := t.TempDir(), map[string]string{}, rand.New(rand.NewPCG(1, 2))
	db := open(t, dir)
	for step := range 600 {
		key := fmt.Sprintf("k%03d", rng.IntN(120))
		op := Op{Key: key, Value: fmt.Appendf(nil, "v%d", step)}
		if rng.IntN(4) == 0 {
			op = Op{Key: key, Delete: true}
			delete(model, key)
		} else {
			model[key] = string(op.Value)
		}
		if err := db.Write(op); err != nil {
			t.Fatal(err)
		}
		if step%83 == 0 {
			db.Close()
			db = open(t, dir)
		}
		check(t, db, key, model)
	}
	for i := range 121 {
		check(t, db, fmt.Sprintf("k%03d", i), model)
	}
	dump, err := db.Dump()
	if err != nil || len(dump) != len(model) {
		t.Fatalf("Dump has %d keys, want %d (%v)", len(dump), len(model), err)
	}
	if len(db.tables) > 3 {
		t.Fatalf("compaction did not run: %d tables", len(db.tables))
	}
	db.Close()
}

func TestReplaceSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir)
	if err := db.Write(Op{Key: "old", Value: []byte("1")}); err != nil {
		t.Fatal(err)
	}
	if err := db.Replace(map[string][]byte{"new": []byte("2")}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db = open(t, dir)
	defer db.Close()
	check(t, db, "old", map[string]string{})
	check(t, db, "new", map[string]string{"new": "2"})
}

func TestTornWriteIsDropped(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir)
	db.Write(Op{Key: "a", Value: []byte("1")})
	db.Write(Op{Key: "b", Value: []byte("2")}, Op{Key: "c", Value: []byte("3")})
	db.Close()
	log := filepath.Join(dir, "wal.log")
	info, err := os.Stat(log)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(log, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	db = open(t, dir)
	defer db.Close()
	model := map[string]string{"a": "1"} // the torn batch is gone entirely
	for _, key := range []string{"a", "b", "c"} {
		check(t, db, key, model)
	}
}
