package record

import (
	"math/rand/v2"
	"slices"
	"syscall"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// Whatever is read from a log that has just been opened is on the disk, even if
// it was written by a process whose sync failed: a node acts on what it reads.
func TestOpenAfterFailedSync(t *testing.T) {
	d := disk.NewMem()
	log, _, err := OpenOn(d, "/log")
	if err == nil {
		err = log.Append([]byte("one"))
	}
	if err != nil {
		t.Fatal(err)
	}
	d.Fail(2, syscall.EIO, nil) // the write is the first change, the sync the second
	if err := log.Append([]byte("two")); err == nil {
		t.Fatal("a failed sync went unreported")
	}
	log, read, err := OpenOn(d, "/log")
	if err != nil {
		t.Fatal(err)
	}
	log.Close()
	for seed := range uint64(20) {
		_, after, err := OpenOn(d.Cut(rand.New(rand.NewPCG(seed, 0))), "/log")
		if err != nil || !slices.EqualFunc(read, after, slices.Equal) {
			t.Fatalf("read %q, but after a power cut %q: %v", read, after, err)
		}
	}
}
