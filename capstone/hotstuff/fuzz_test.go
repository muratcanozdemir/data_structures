package hotstuff

import (
	"path/filepath"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// A log record that passes the checksum can still hold anything. Opening the
// storage gives an error for it, not a panic.
func FuzzOpenStorage(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("garbage"))
	f.Fuzz(func(t *testing.T, payload []byte) {
		d := disk.NewMem()
		if err := d.MkdirAll("/h"); err != nil {
			t.Fatal(err)
		}
		log, _, err := record.OpenOn(d, filepath.Join("/h", "log"))
		if err != nil {
			t.Fatal(err)
		}
		if err := log.Append(payload); err != nil {
			t.Skip(err) // such as an empty record
		}
		log.Close()
		if s, err := OpenFileStorageOn(d, "/h"); err == nil {
			s.Load()
		}
	})
}
