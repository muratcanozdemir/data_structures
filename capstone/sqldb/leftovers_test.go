package sqldb

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// Opening removes what a checkpoint cut short by a crash left behind.
func TestLeftoversAreRemoved(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir)
	run(t, db, "CREATE TABLE t (id INT PRIMARY KEY)", "INSERT INTO t VALUES (1)")
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	want, err := disk.OS.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tree-999", "tree-7.tmp-1", "CURRENT.tmp-2", "wal.tmp-3"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db = open(t, dir)
	defer db.Close()
	got, err := disk.OS.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("the directory holds %v, want %v", got, want)
	}
}
