package betree

import (
	"fmt"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// FuzzRead opens a nodes file that is any bytes, with a head that says a root
// is where the fuzzer says: it must be refused or read, never panic or loop.
func FuzzRead(f *testing.F) {
	d := disk.NewMem()
	tree, _ := Open("/db", small(d))
	for i := range 60 {
		tree.Put(fmt.Sprintf("k%02d", i), []byte("v"))
	}
	tree.Close()
	data, _ := d.ReadFile("/db/nodes-0")
	h, _, _ := sealedHead(d, "/db/head")
	f.Add(data, h.Root.Offset, h.Root.Length)
	f.Add(data[:len(data)/2], int64(0), int64(20))
	f.Add([]byte{}, int64(0), int64(0))
	f.Fuzz(func(t *testing.T, nodes []byte, offset, length int64) {
		d := disk.NewMem()
		d.MkdirAll("/db")
		file, _ := d.OpenAppend("/db/nodes-0")
		file.Write(nodes)
		file.Sync()
		payload, _ := gobs.Encode(head{Size: int64(len(nodes)), Root: span{offset, length}})
		record.WriteSealedOn(d, "/db/head", payload)
		tree, err := Open("/db", small(d))
		if err != nil {
			return
		}
		tree.Scan("", "", func(string, []byte) bool { return true })
		tree.Get("k10")
		tree.Compact()
	})
}
