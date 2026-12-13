package sqldb

import (
	"fmt"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/record/damage"
)

func TestDamagedFilesAreNoticed(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	set := func(key, value string) {
		txn := db.Begin(false)
		txn.Set(key, []byte(value))
		if err := txn.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	set("a", "one")
	set("b", "two")
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	set("c", "three") // only in the log
	db.Close()
	damage.EveryBit(t, dir, func() (string, error) {
		db, err := Open(dir)
		if err != nil {
			return "", err
		}
		defer db.Close()
		txn := db.Begin(false)
		defer txn.Rollback()
		pairs, err := txn.Scan("", "z")
		return fmt.Sprint(pairs), err
	})
}
