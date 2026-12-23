package lsm

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// Opening removes what a flush or compaction cut short by a crash left behind.
func TestLeftoversAreRemoved(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir)
	if err := db.Write(Op{Key: "a", Value: []byte("1")}); err != nil {
		t.Fatal(err)
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	want, err := disk.OS.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"999999.sst", "000009.sst.tmp-1", "MANIFEST.tmp-2", "wal.log.tmp-3"} {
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
	if value, ok, err := db.Get("a"); err != nil || !ok || string(value) != "1" {
		t.Errorf("Get = %q, %v, %v", value, ok, err)
	}
}
