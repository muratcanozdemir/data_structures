package record

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

var written = [][]byte{[]byte("first"), []byte("2"), []byte("third")}

// filled returns a closed log holding written, and its bytes.
func filled(t *testing.T) (string, []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log")
	log, records := open(t, path)
	if len(records) != 0 {
		t.Fatalf("a new log holds %d records", len(records))
	}
	for _, r := range written {
		if err := log.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	log.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, data
}

func open(t *testing.T, path string) (*Log, [][]byte) {
	t.Helper()
	log, records, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return log, records
}

func same(a, b [][]byte) bool { return slices.EqualFunc(a, b, bytes.Equal) }

// A crash can cut the file at any byte. What was whole is kept, the rest is cut
// off, and the log carries on from there.
func TestTornAnywhere(t *testing.T) {
	path, data := filled(t)
	for length := range len(data) + 1 {
		whole, end := 0, 0
		for _, r := range written {
			if end+overhead+len(r) > length {
				break
			}
			end += overhead + len(r)
			whole++
		}
		os.WriteFile(path, data[:length], 0o600)
		log, records := open(t, path)
		if !same(records, written[:whole]) {
			t.Fatalf("cut at %d: %q", length, records)
		}
		if err := log.Append([]byte("after")); err != nil {
			t.Fatal(err)
		}
		log.Close()
		log, records = open(t, path)
		log.Close()
		if want := append(slices.Clip(written[:whole]), []byte("after")); !same(records, want) {
			t.Fatalf("cut at %d, then appended: %q", length, records)
		}
	}
}

func TestZeroTail(t *testing.T) {
	path, data := filled(t)
	for _, zeros := range []int{1, headerSize, 3*headerSize + 1} {
		os.WriteFile(path, append(slices.Clip(data), make([]byte, zeros)...), 0o600)
		log, records := open(t, path)
		log.Close()
		if !same(records, written) {
			t.Fatalf("%d zeros: %q", zeros, records)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
			t.Fatalf("%d zeros were not cut off", zeros)
		}
	}
}

func TestEmptyRecordRefused(t *testing.T) {
	path, _ := filled(t)
	log, _ := open(t, path)
	if log.Append(nil) == nil {
		t.Error("appended an empty record")
	}
	// Refusing it does not break the log.
	if err := log.Append([]byte("next")); err != nil {
		t.Error(err)
	}
	log.Close()
}

func TestDamage(t *testing.T) {
	path, data := filled(t)
	// Damage is refused in the last record too: a torn write looks otherwise.
	bad := slices.Clone(data)
	bad[len(bad)-2] ^= 1
	os.WriteFile(path, bad, 0o600)
	if _, _, err := Open(path); !errors.Is(err, ErrCorrupt) {
		t.Errorf("opening a log with a damaged last record: %v", err)
	}
	// Before other records likewise, and nothing is thrown away.
	bad = slices.Clone(data)
	bad[headerSize] ^= 1
	os.WriteFile(path, bad, 0o600)
	if _, _, err := Open(path); !errors.Is(err, ErrCorrupt) {
		t.Errorf("opening a damaged log: %v", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, bad) {
		t.Error("the damaged log was changed")
	}
}

func TestResetAndFailure(t *testing.T) {
	path, _ := filled(t)
	log, _ := open(t, path)
	if err := log.Reset(); err != nil {
		t.Fatal(err)
	}
	log.Append([]byte("new"))
	log.Close()
	// Once a write has failed, the log refuses the rest.
	first := log.Append([]byte("lost"))
	if first == nil || log.Append(nil) != first || log.Reset() != first {
		t.Errorf("a broken log: %v", first)
	}
	log, records := open(t, path)
	log.Close()
	if !same(records, [][]byte{[]byte("new")}) {
		t.Errorf("%q", records)
	}
}

func TestWriteFileReplacesWhole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	var writers sync.WaitGroup
	for i := range 8 {
		writers.Go(func() {
			if err := WriteFile(path, bytes.Repeat([]byte{'a' + byte(i)}, 10_000)); err != nil {
				t.Error(err)
			}
		})
	}
	writers.Wait()
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 10_000 || bytes.Count(data, data[:1]) != len(data) {
		t.Errorf("a mixture of writes: %d bytes, %v", len(data), err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("%d files are left", len(left))
	}
	if err := WriteFile(filepath.Join(dir, "none", "file"), nil); err == nil {
		t.Error("wrote into a directory that is not there")
	}
}
