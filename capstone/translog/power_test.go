package translog

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// The power goes after each change to the disk in turn. The log keeps every
// entry it took, and the witness everything it remembered.
func TestPowerCuts(t *testing.T) {
	const writes = 8
	_, key := newKey(t)
	for n := 1; ; n++ {
		d := disk.NewMem()
		var after *disk.Mem
		reported, atCut := 0, 0
		d.After(n, func() { after, atCut = d.Cut(rand.New(rand.NewPCG(uint64(n), 0))), reported })
		if err := d.MkdirAll("/d"); err != nil {
			t.Fatal(err)
		}
		open := func(d disk.FS) (*Log, *Witness) {
			l, err := OpenLogOn(d, "/d", Trust{}, key, nil)
			if err != nil {
				t.Fatalf("after change %d: %v", n, err)
			}
			w, err := OpenWitnessOn(d, "/d", "w", Trust{}, key, "", nil)
			if err != nil {
				t.Fatalf("after change %d: %v", n, err)
			}
			return l, w
		}
		l, w := open(d)
		for i := 1; i <= writes; i++ {
			if _, err := l.Add([]byte(fmt.Sprint("entry ", i))); err != nil {
				t.Fatal(err)
			}
			m := w.memory
			m.Latest.Head.Size = uint64(i)
			if err := w.save(m); err != nil {
				t.Fatal(err)
			}
			reported = i
		}
		l.Close()
		if after == nil { // there were fewer than n changes
			t.Logf("cut after each of %d changes", n-1)
			return
		}
		l, w = open(after)
		kept, size := len(l.entries), int(w.Latest().Head.Size)
		if kept < atCut || kept > atCut+1 || size < atCut || size > atCut+1 {
			t.Fatalf("after change %d, with %d reported: %d entries, witness at %d", n, atCut, kept, size)
		}
		for i, entry := range l.entries {
			if string(entry) != fmt.Sprint("entry ", i+1) {
				t.Fatalf("after change %d: entry %d is %q", n, i, entry)
			}
		}
		l.Close()
	}
}
