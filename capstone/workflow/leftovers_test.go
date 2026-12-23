package workflow

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Half written files are removed by a run that has the cache to itself, and
// left alone while another may be writing them.
func TestLeftoversWaitForTheCacheToBeFree(t *testing.T) {
	dir := t.TempDir()
	if _, err := newCache(dir); err != nil {
		t.Fatal(err)
	}
	other, err := holdCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	left := []string{filepath.Join(dir, "objects", "abc.tmp-1"), filepath.Join(dir, "journal.tmp-2")}
	for _, path := range left {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, free := range []bool{false, true} {
		if free {
			other()
		}
		release, err := holdCache(dir)
		if err != nil {
			t.Fatal(err)
		}
		release()
		for _, path := range left {
			if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) != free {
				t.Errorf("cache free %v: %s: %v", free, path, err)
			}
		}
	}
}
