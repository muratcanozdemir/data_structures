package record

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// Only what an atomic write can have made is removed.
func TestRemoveTemporaries(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a", "a.tmp-12", "a.tmp-", "a.tmp-backup", "b.tmp-3"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveTemporaries(disk.OS, filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	got, err := disk.OS.ReadDir(dir)
	if want := []string{"a", "a.tmp-", "a.tmp-backup", "b.tmp-3"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("left %v, %v; want %v", got, err, want)
	}
}
