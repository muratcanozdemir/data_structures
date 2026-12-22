package bftkv

import (
	"bytes"
	"testing"
)

// A replica that takes another's checkpoint holds the same data, remembers
// which commands have run, and answers those who were waiting for them.
func TestSnapshotAndRestore(t *testing.T) {
	a := &Server{data: map[string][]byte{"k": []byte("v")},
		sessions: map[string]session{"c": {seq: 7, reply: Reply{Value: []byte("v"), Found: true}}}}
	snapshot := a.snapshot()
	overtaken, current, later := make(chan *Reply, 1), make(chan *Reply, 1), make(chan *Reply, 1)
	b := &Server{waiters: map[string][]waiter{"c": {{6, overtaken}, {7, current}, {8, later}}}}
	if err := b.restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.snapshot(), snapshot) {
		t.Fatalf("restored %s, not %s", b.snapshot(), snapshot)
	}
	if r := <-overtaken; r != nil {
		t.Errorf("an overtaken command was answered %v", r)
	}
	if r := <-current; r == nil || string(r.Value) != "v" {
		t.Errorf("the last command was answered %v", r)
	}
	if len(later) != 0 || len(b.waiters["c"]) != 1 {
		t.Error("a command that has not run was answered")
	}
	if err := b.restore([]byte("not a snapshot")); err == nil {
		t.Error("restored from rubbish")
	}
	if err := b.restore([]byte("{}")); err != nil || b.data == nil {
		t.Errorf("an empty checkpoint: %v", err)
	}
}
