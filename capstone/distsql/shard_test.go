package distsql

import (
	"math"
	"testing"
	"time"
)

// Retries mean a shard may see a prepare again, long after the first copy.
func TestAnAbortedTransactionStaysAborted(t *testing.T) {
	s := newShard(func() time.Duration { return 0 }, []arc{{Lo: 0, Hi: math.MaxUint64}})
	p := prepared{Start: 10, Primary: "a", Writes: []write{{Key: "k", Value: []byte("v")}}}
	if !s.prepare(p).OK {
		t.Fatal("prepare refused")
	}
	s.decide(command{Op: "resolve", Txn: prepared{Start: 10}}) // someone aborts it
	if s.prepare(p).OK {
		t.Fatal("a late copy of prepare locked it again")
	}
	if s.decide(command{Op: "commit", Txn: prepared{Start: 10}, Commit: 11}).OK {
		t.Fatal("committed after it was aborted")
	}

	// Asking after a transaction the shard has not seen also settles it.
	s.decide(command{Op: "status", Txn: prepared{Start: 20}})
	if s.prepare(prepared{Start: 20, Primary: "a", Writes: p.Writes}).OK {
		t.Fatal("prepared after others were told it had aborted")
	}
}
