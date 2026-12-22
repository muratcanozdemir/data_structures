package hotstuff

import (
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// What is saved and compacted is there when the storage is opened again.
func TestFileStorageReopens(t *testing.T) {
	dir := t.TempDir()
	var f *FileStorage
	reopen := func() (State, *Checkpoint, []Block) {
		t.Helper()
		if f != nil {
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		if f, err = OpenFileStorage(dir); err != nil {
			t.Fatal(err)
		}
		state, checkpoint, blocks, err := f.Load()
		if err != nil {
			t.Fatal(err)
		}
		return state, checkpoint, blocks
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	check(f.Save(State{View: 1}, []Block{{View: 1}}))
	check(f.Save(State{View: 2, Voted: 2}, []Block{{View: 2}}))
	state, checkpoint, blocks := reopen()
	if state.View != 2 || state.Voted != 2 || checkpoint != nil || len(blocks) != 2 {
		t.Fatalf("state %+v, checkpoint %v, %d blocks", state, checkpoint, len(blocks))
	}
	check(f.Compact(State{View: 3}, Checkpoint{State: []byte("at 3")}, []Block{{View: 3}}))
	check(f.Save(State{View: 4}, []Block{{View: 4}}))
	state, checkpoint, blocks = reopen()
	if state.View != 4 || checkpoint == nil || string(checkpoint.State) != "at 3" || len(blocks) != 2 || blocks[0].View != 3 {
		t.Fatalf("state %+v, checkpoint %v, blocks %v", state, checkpoint, blocks)
	}
	check(f.Close())
}

// A directory that cannot be made is an error, not a storage.
func TestFileStorageNeedsItsDirectory(t *testing.T) {
	d := disk.NewMem()
	file, err := d.OpenAppend("/file")
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	if _, err := OpenFileStorageOn(d, "/file/under"); err == nil {
		t.Fatal("opened storage under a file")
	}
}
