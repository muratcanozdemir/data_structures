package compare

import "testing"

// The claims the book makes about the two designs.
func TestPartitionBehaviour(t *testing.T) {
	results, err := Run(20)
	if err != nil {
		t.Fatal(err)
	}
	raft, dynamo := results[0], results[1]
	t.Logf("raft   %+v", raft)
	t.Logf("dynamo %+v", dynamo)

	// Consistency first: nothing stale, no conflicts, but some writes refused.
	if raft.StaleReads != 0 || raft.Conflicts != 0 || raft.LostWrites != 0 {
		t.Errorf("raft broke a guarantee: %+v", raft)
	}
	if raft.SmallWrites+raft.LargeWrites >= 2*raft.Keys {
		t.Errorf("raft accepted every write despite the partition: %+v", raft)
	}
	// Availability first: every write accepted, none lost, but both stale reads
	// and conflicts for the application to resolve.
	if dynamo.SmallWrites != dynamo.Keys || dynamo.LargeWrites != dynamo.Keys {
		t.Errorf("dynamo refused writes: %+v", dynamo)
	}
	if dynamo.SmallReads != dynamo.Keys || dynamo.LargeReads != dynamo.Keys {
		t.Errorf("dynamo refused reads: %+v", dynamo)
	}
	if dynamo.LostWrites != 0 || dynamo.Conflicts != dynamo.Keys || dynamo.StaleReads == 0 {
		t.Errorf("dynamo: %+v", dynamo)
	}
}

// The two storage layouts must give the same answers; the book times them.
func TestRowsVsColumns(t *testing.T) {
	l, err := RowsVsColumns(3000)
	if err != nil {
		t.Fatal(err)
	}
	if l.EncodedBytes >= l.RawBytes {
		t.Errorf("encoding saved nothing: %+v", l)
	}
	if len(l.Queries) != len(engineQueries) {
		t.Fatalf("%d queries ran", len(l.Queries))
	}
	// day rises with id, so a two-day range sits in a few chunks.
	if q := l.Queries[1]; q.ChunksSkipped == 0 {
		t.Errorf("no chunk skipped: %+v", q)
	}
}
