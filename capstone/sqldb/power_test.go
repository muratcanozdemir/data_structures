package sqldb

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// The power goes after each change to the disk in turn, while transactions are
// committed and checkpoints taken. Every commit that was reported is there, and
// no transaction is there in part.
func TestPowerCuts(t *testing.T) {
	const commits = 9
	for n := 1; ; n++ {
		d := disk.NewMem()
		var after *disk.Mem
		reported, atCut := 0, 0
		d.After(n, func() { after, atCut = d.Cut(rand.New(rand.NewPCG(uint64(n), 0))), reported })
		db, err := OpenOn(d, "/db")
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= commits; i++ {
			txn := db.Begin(false)
			txn.Set("a", []byte(fmt.Sprint(i)))
			txn.Set(fmt.Sprint("k", i), []byte("x"))
			if err := txn.Commit(); err != nil {
				t.Fatal(err)
			}
			reported = i
			if i%3 == 0 {
				if err := db.Checkpoint(); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if after == nil { // there were fewer than n changes
			t.Logf("cut after each of %d changes", n-1)
			return
		}
		db, err = OpenOn(after, "/db")
		if err != nil {
			t.Fatalf("after change %d: %v", n, err)
		}
		pairs, err := db.Begin(false).Scan("", "z")
		if err != nil {
			t.Fatalf("after change %d: %v", n, err)
		}
		found := len(pairs) - 1 // all but "a" are one to a commit
		if len(pairs) == 0 {
			found = 0
		}
		if found < atCut || found > atCut+1 || found > 0 && string(pairs[0].Value) != fmt.Sprint(found) {
			t.Fatalf("after change %d, with %d commits reported: %v", n, atCut, pairs)
		}
		db.Close()
	}
}
