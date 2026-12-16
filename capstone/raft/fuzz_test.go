package raft

import (
	"path/filepath"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// Files that pass the checksum can still hold anything: a snapshot or a log
// record from another version, or from a bug. Loading them gives an error, not
// a panic.
func FuzzLoad(f *testing.F) {
	f.Add([]byte{}, []byte{})
	f.Add([]byte("garbage"), []byte{0, 1, 2})
	f.Fuzz(func(t *testing.T, snapshot, entry []byte) {
		d := disk.NewMem()
		dir := "/raft"
		if err := d.MkdirAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := record.WriteSealedOn(d, filepath.Join(dir, "snapshot"), snapshot); err != nil {
			t.Fatal(err)
		}
		log, _, err := record.OpenOn(d, filepath.Join(dir, "log"))
		if err != nil {
			t.Fatal(err)
		}
		if err := log.Append(entry); err != nil {
			t.Skip(err) // such as an empty record
		}
		log.Close()
		if s, err := OpenFileStorageOn(d, dir); err == nil {
			s.Load()
		}
	})
}
