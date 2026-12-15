package disk

import (
	"errors"
	"io/fs"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func write(t *testing.T, d FS, path, text string, sync bool) {
	t.Helper()
	f, err := d.OpenAppend(path)
	if err == nil {
		_, err = f.Write([]byte(text))
	}
	if err == nil && sync {
		err = f.Sync()
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestOS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b")
	for range 2 {
		if err := OS.MkdirAll(path); err != nil {
			t.Fatal(err)
		}
	}
	write(t, OS, filepath.Join(path, "f"), "x", true)
	if data, err := OS.ReadFile(filepath.Join(path, "f")); err != nil || string(data) != "x" {
		t.Fatal(data, err)
	}
	if f, err := OS.Open(filepath.Join(path, "none")); f != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(f, err)
	}
}

// Over many cuts, what was synced is always there, and everything else is
// sometimes there and sometimes not.
func TestCut(t *testing.T) {
	d := NewMem()
	if err := d.MkdirAll("/d"); err != nil {
		t.Fatal(err)
	}
	write(t, d, "/d/kept", "safe", true)
	write(t, d, "/d/old", "old", true)
	if err := d.SyncDir("/d"); err != nil {
		t.Fatal(err)
	}
	write(t, d, "/d/kept", "tail", false)
	write(t, d, "/d/new", "new", true) // synced, but the directory is not
	if err := d.Rename("/d/new", "/d/old"); err != nil {
		t.Fatal(err)
	}

	kept, old := map[string]bool{}, map[string]bool{}
	for seed := range uint64(500) {
		after := d.Cut(rand.New(rand.NewPCG(seed, 0)))
		data, err := after.ReadFile("/d/kept")
		if err != nil || !strings.HasPrefix(string(data), "safe") {
			t.Fatal(string(data), err)
		}
		kept[string(data)] = true
		data, err = after.ReadFile("/d/old")
		if err != nil {
			t.Fatal("a rename lost both the old file and the new:", err)
		}
		old[string(data)] = true
	}
	for _, want := range []string{"safe", "safeta", "safetail", "safe\x00\x00\x00\x00"} {
		if !kept[want] {
			t.Errorf("never left %q", want)
		}
	}
	if !old["old"] || !old["new"] || len(old) != 2 {
		t.Error("after an unsynced rename:", old)
	}
}

func TestAfter(t *testing.T) {
	d := NewMem()
	var cut *Mem
	d.After(2, func() { cut = d.Cut(rand.New(rand.NewPCG(1, 1))) })
	write(t, d, "/f", "x", false) // creates, then writes
	if cut == nil {
		t.Fatal("not called after the second change")
	}
}

// A failed sync loses what was waiting, but leaves it to be read: syncing again
// succeeds and saves nothing. A failed write leaves part, and a full disk takes
// nothing new.
func TestFail(t *testing.T) {
	d := NewMem()
	write(t, d, "/f", "safe", true)
	if err := d.SyncDir("/"); err != nil {
		t.Fatal(err)
	}
	f, err := d.OpenAppend("/f")
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("gone"))
	failed := false
	d.Fail(1, syscall.EIO, func() { failed = true })
	if err := f.Sync(); !errors.Is(err, syscall.EIO) || !failed {
		t.Fatal("sync:", err, failed)
	}
	write(t, d, "/f", "kept", true)
	if data, _ := d.ReadFile("/f"); string(data) != "safegonekept" {
		t.Fatalf("read %q", data)
	}
	after := d.Cut(rand.New(rand.NewPCG(1, 1)))
	if data, _ := after.ReadFile("/f"); string(data) != "safe\x00\x00\x00\x00kept" {
		t.Fatalf("after a power cut, %q", data)
	}

	d.FailRead(2, syscall.EIO, nil)
	if _, err := d.ReadFile("/f"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ReadFile("/f"); !errors.Is(err, syscall.EIO) {
		t.Fatal("read:", err)
	}

	d.Fail(1, syscall.EIO, nil)
	if n, err := f.Write([]byte("half")); n != 2 || !errors.Is(err, syscall.EIO) {
		t.Fatal("write:", n, err)
	}
	d.SetFull(true)
	if _, err := f.Write([]byte("no")); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal("write when full:", err)
	}
	if _, err := d.CreateTemp("/", "t-*"); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal("create when full:", err)
	}
}
