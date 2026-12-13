package raft

import (
	"fmt"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/record/damage"
)

func TestDamagedStorageIsNoticed(t *testing.T) {
	dir := t.TempDir()
	storage, err := OpenFileStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := Snapshot{Index: 2, Term: 1, Data: []byte("state so far"), Members: Membership{Voters: []string{"a", "b", "c"}}}
	for _, err := range []error{
		storage.SaveSnapshot(snapshot, HardState{Term: 1}, nil),
		storage.Append([]Entry{{Index: 3, Term: 1, Command: []byte("set x")}}),
		storage.SetHardState(HardState{Term: 2, Vote: "b"}),
		storage.Close(),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	damage.EveryBit(t, dir, func() (string, error) {
		s, err := OpenFileStorage(dir)
		if err != nil {
			return "", err
		}
		defer s.Close()
		state, snapshot, entries, err := s.Load()
		return fmt.Sprint(state, snapshot, entries), err
	})
}
