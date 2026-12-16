package disk

import (
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
)

// The real filesystem and the model of it must agree on every operation the
// interface offers, or a test on one says nothing about the other.
func TestSameOnBoth(t *testing.T) {
	for name, fsys := range map[string]FS{"os": OS, "mem": NewMem()} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "d")
			if err := fsys.MkdirAll(dir); err != nil {
				t.Fatal(err)
			}
			write(t, fsys, filepath.Join(dir, "b"), "hello", true)
			write(t, fsys, filepath.Join(dir, "a"), "x", true)
			if names, err := fsys.ReadDir(dir); err != nil || !slices.Equal(names, []string{"a", "b"}) {
				t.Fatal(names, err)
			}
			if _, err := fsys.ReadDir(filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			f, err := fsys.Open(filepath.Join(dir, "b"))
			if err != nil {
				t.Fatal(err)
			}
			if size, err := f.Size(); err != nil || size != 5 {
				t.Fatal(size, err)
			}
			buf := make([]byte, 3)
			if n, err := f.ReadAt(buf, 3); n != 2 || err != io.EOF || string(buf[:n]) != "lo" {
				t.Fatal(n, err)
			}
			if f.Name() == "" || f.Close() != nil {
				t.Fatal("name or close")
			}
			w, err := fsys.OpenAppend(filepath.Join(dir, "b"))
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Truncate(2); err != nil {
				t.Fatal(err)
			}
			w.Close()
			if data, _ := fsys.ReadFile(filepath.Join(dir, "b")); string(data) != "he" {
				t.Fatalf("truncated to %q", data)
			}
			tmp, err := fsys.CreateTemp(dir, "t-*")
			if err != nil {
				t.Fatal(err)
			}
			tmp.Close()
			if err := fsys.Rename(tmp.Name(), filepath.Join(dir, "c")); err != nil {
				t.Fatal(err)
			}
			if err := fsys.Remove(filepath.Join(dir, "c")); err != nil {
				t.Fatal(err)
			}
			if err := fsys.Remove(filepath.Join(dir, "c")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			if err := fsys.SyncDir(dir); err != nil {
				t.Fatal(err)
			}
		})
	}
	if Or(nil) != OS || Or(NewMem()) == OS {
		t.Fatal("Or")
	}
}

func TestDamage(t *testing.T) {
	d := NewMem()
	if err := d.MkdirAll("/d"); err != nil {
		t.Fatal(err)
	}
	if got := d.Rot(rand.New(rand.NewPCG(1, 1))); got != "" {
		t.Fatal("rot of nothing:", got)
	}
	write(t, d, "/d/f", "\x00\x00", true)
	if got := d.Rot(rand.New(rand.NewPCG(1, 1))); got != "/d/f" {
		t.Fatal("rot:", got)
	}
	data, _ := d.ReadFile("/d/f")
	if data[0]|data[1] == 0 {
		t.Fatal("nothing flipped")
	}
	if err := d.Flip("/d/f", 0); err != nil {
		t.Fatal(err)
	}
	if err := d.Flip("/d/none", 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := d.Flip("/d/f", 1000); err != nil { // beyond the end: nothing to flip
		t.Fatal(err)
	}
	d.Lose("/d")
	if _, err := d.ReadFile("/d/f"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the directory survived being lost:", err)
	}
}

func TestInjectedFailures(t *testing.T) {
	d := NewMem()
	d.MkdirAll("/d")
	write(t, d, "/d/f", "abc", true)
	boom := errors.New("boom")
	d.FailRead(1, boom, nil)
	if _, err := d.ReadDir("/d"); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	d.FailRead(1, boom, nil)
	f, _ := d.Open("/d/f")
	if _, err := f.ReadAt(make([]byte, 1), 0); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	d.Fail(1, boom, nil)
	if err := d.Remove("/d/f"); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	d.Fail(1, boom, nil)
	if err := d.Rename("/d/f", "/d/g"); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	d.Fail(1, boom, nil)
	if _, err := d.CreateTemp("/d", "x*"); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	w, _ := d.OpenAppend("/d/f")
	d.Fail(1, boom, nil)
	if err := w.Truncate(1); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	d.SetFull(true)
	if _, err := w.Write([]byte("zz")); err == nil {
		t.Fatal("a full disk accepted a write")
	}
	d.SetFull(false)
	// A failed sync leaves what it covered at the mercy of the next cut.
	write(t, d, "/d/f", "tail", false)
	d.Fail(1, boom, nil)
	if err := w.Sync(); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	for seed := range uint64(20) {
		d.Cut(rand.New(rand.NewPCG(seed, 2))) // must not panic
	}
}
