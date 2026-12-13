package lsm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/record"
	"github.com/muratcanozdemir/data_structures/capstone/record/damage"
)

// filledStore has a table on disk and a write still only in the log.
func filledStore(t *testing.T) (string, *DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if err := db.Write(Op{Key: fmt.Sprintf("k%02d", i), Value: []byte{byte(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(Op{Key: "k03", Delete: true}); err != nil {
		t.Fatal(err)
	}
	return dir, db
}

func TestDamagedFilesAreNoticed(t *testing.T) {
	dir, db := filledStore(t)
	db.Close()
	damage.EveryBit(t, dir, func() (string, error) {
		db, err := Open(dir, Options{})
		if err != nil {
			return "", err
		}
		defer db.Close()
		all, err := db.Dump()
		return fmt.Sprint(all), err
	})
}

func TestDamageUnderAnOpenTable(t *testing.T) {
	dir, db := filledStore(t)
	defer db.Close()
	path := filepath.Join(dir, "000001.sst")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[5] ^= 1
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.Get("k00"); !errors.Is(err, record.ErrCorrupt) {
		t.Errorf("reading a damaged block: %v", err)
	}
	if _, err := db.Dump(); !errors.Is(err, record.ErrCorrupt) {
		t.Errorf("dumping a damaged table: %v", err)
	}
}
