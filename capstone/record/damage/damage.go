// Package damage checks, for tests, that a store notices when its files do not
// hold what it wrote.
package damage

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// ANCHOR: everybit

// EveryBit flips each bit of each file under dir in turn. After each flip read,
// which opens the store and describes what it holds, must fail or give the
// description it gave before. The files are put back between flips.
func EveryBit(t *testing.T, dir string, read func() (string, error)) {
	t.Helper()
	want, err := read()
	if err != nil {
		t.Fatal(err)
	}
	files := contents(t, dir)
	restore := func() {
		for path := range contents(t, dir) {
			if _, ok := files[path]; !ok {
				os.Remove(path)
			}
		}
		for path, data := range files {
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	flips, noticed := 0, 0
	for path, data := range files {
		for bit := range len(data) * 8 {
			bad := append([]byte(nil), data...)
			bad[bit/8] ^= 1 << (bit % 8)
			if err := os.WriteFile(path, bad, 0o600); err != nil {
				t.Fatal(err)
			}
			flips++
			if got, err := read(); err != nil {
				noticed++
			} else if got != want {
				t.Errorf("%s, byte %d, bit %d: read without complaint as\n%s\nand not\n%s",
					filepath.Base(path), bit/8, bit%8, got, want)
				restore()
				return
			}
			restore()
		}
	}
	if flips == 0 || noticed == 0 {
		t.Errorf("%d bits flipped, %d noticed: nothing was tested", flips, noticed)
	}
	t.Logf("%d files, %d bits flipped, %d refused, %d harmless", len(files), flips, noticed, flips-noticed)
}

// ANCHOR_END: everybit

func contents(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files[path], err = os.ReadFile(path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
