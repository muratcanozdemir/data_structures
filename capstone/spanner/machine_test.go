package spanner

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
)

func do(t *testing.T, m *Machine, c Command) Reply {
	t.Helper()
	data, err := gobs.Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.Apply(1, data)
	if err != nil {
		t.Fatal(err)
	}
	return out.(Reply)
}

var (
	old, mid, young = TxnID{1, 1}, TxnID{2, 1}, TxnID{3, 1}
)

func lockWrite(t *testing.T, m *Machine, id TxnID, key string) Reply {
	t.Helper()
	return do(t, m, Command{Op: "acquire", Txn: id, Writes: []Write{{Key: key, Value: []byte(id.String())}}, Coord: "g"})
}

func (id TxnID) String() string { return string(rune('a'+id.Prio)) + string(rune('0'+id.N)) }

func TestWoundWaitRules(t *testing.T) {
	m := NewMachine()
	// The younger holds a lock; the older asks, and wounds it.
	if r := do(t, m, Command{Op: "read", Txn: young, Key: "x"}); r.Outcome != Done {
		t.Fatal(r)
	}
	if r := lockWrite(t, m, old, "x"); r.Outcome != Done {
		t.Fatalf("an older transaction waited for a younger: %+v", r)
	}
	if r := do(t, m, Command{Op: "read", Txn: young, Key: "y"}); r.Outcome != Gone {
		t.Fatalf("a wounded transaction was served: %+v", r)
	}
	// The younger asks for what the older holds: it waits, and is told for whom.
	r := do(t, m, Command{Op: "read", Txn: mid, Key: "x"})
	if r.Outcome != Wait || r.Holder != old || r.HolderState != Active {
		t.Fatalf("%+v", r)
	}
	// An older one cannot wound a prepared transaction, but waits for it.
	if r := do(t, m, Command{Op: "prepare", Txn: old, Floor: 50}); r.Ts != 50 {
		t.Fatalf("%+v", r)
	}
	first := TxnID{0, 1}
	r = do(t, m, Command{Op: "read", Txn: first, Key: "x"})
	if r.Outcome != Wait || r.Holder != old || r.HolderState != Prepared || r.HolderCoord != "g" {
		t.Fatalf("a prepared transaction was wounded, or hid: %+v", r)
	}
	// Shared locks share, and the older does not wait for them either.
	do(t, m, Command{Op: "read", Txn: mid, Key: "s"})
	if r := do(t, m, Command{Op: "read", Txn: young, Key: "s"}); r.Outcome != Gone {
		// young was wounded above and stays so
		t.Fatalf("%+v", r)
	}
	if r := do(t, m, Command{Op: "read", Txn: TxnID{9, 9}, Key: "s"}); r.Outcome != Done {
		t.Fatalf("two readers: %+v", r)
	}
	if r := lockWrite(t, m, TxnID{9, 9}, "s"); r.Outcome != Wait || r.Holder != mid {
		t.Fatalf("a writer behind an older reader: %+v", r)
	}
	// A reader may upgrade its own lock if it is alone.
	do(t, m, Command{Op: "read", Txn: TxnID{5, 5}, Key: "u"})
	if r := lockWrite(t, m, TxnID{5, 5}, "u"); r.Outcome != Done {
		t.Fatalf("upgrade: %+v", r)
	}
}

func TestTimestampsOnlyGrow(t *testing.T) {
	m := NewMachine()
	lockWrite(t, m, old, "a")
	lockWrite(t, m, mid, "b")
	p1 := do(t, m, Command{Op: "prepare", Txn: old, Floor: 100}).Ts
	p2 := do(t, m, Command{Op: "prepare", Txn: mid, Floor: 10}).Ts // a slow clock cannot go back
	if p1 != 100 || p2 <= p1 {
		t.Fatalf("prepared at %d, then %d", p1, p2)
	}
	if again := do(t, m, Command{Op: "prepare", Txn: old, Floor: 500}).Ts; again != p1 {
		t.Fatalf("preparing twice gave %d, then %d", p1, again)
	}
	lockWrite(t, m, young, "c")
	r := do(t, m, Command{Op: "commit", Txn: young, Floor: 20, MaxTs: 300, Parts: []string{"g"}})
	if r.Ts != 300 {
		t.Fatalf("the commit timestamp must exceed every prepare: %+v", r)
	}
	if again := do(t, m, Command{Op: "commit", Txn: young, Floor: 900}); again.Ts != 300 || len(again.Parts) != 1 {
		t.Fatalf("a repeated commit changed its mind: %+v", again)
	}
	if next := do(t, m, Command{Op: "advance", Floor: 1}); next.Outcome != Done || m.LastTs() != 301-1 {
		t.Fatalf("an advance to the past moved the clock: %d", m.LastTs())
	}
}

func TestSafeTimeAndSnapshotReads(t *testing.T) {
	m := NewMachine()
	if r := m.ReadAt("x", 5); r.Ready || r.Blocked {
		t.Fatalf("a group that has said nothing cannot answer: %+v", r)
	}
	do(t, m, Command{Op: "advance", Floor: 20})
	if r := m.ReadAt("x", 5); !r.Ready || r.Found {
		t.Fatalf("%+v", r)
	}
	lockWrite(t, m, old, "x")
	p := do(t, m, Command{Op: "prepare", Txn: old, Floor: 30}).Ts
	if r := m.ReadAt("x", p-1); !r.Ready {
		t.Fatalf("a read before the prepare timestamp had to wait: %+v", r)
	}
	if r := m.ReadAt("x", p); r.Ready || !r.Blocked || r.Blocker != old || r.BlockerCoord != "g" {
		t.Fatalf("a read that the prepared transaction may change did not wait: %+v", r)
	}
	do(t, m, Command{Op: "apply", Txn: old, Ok: true, Ts: p + 4})
	if r := m.ReadAt("x", p+3); !r.Ready || r.Found {
		t.Fatalf("a read before the commit saw it: %+v", r)
	}
	if r := m.ReadAt("x", p+4); !r.Ready || !r.Found || string(r.Value) != old.String() {
		t.Fatalf("%+v", r)
	}
	// A later write replaces it, and a deletion hides it, each only from its own time.
	lockWrite(t, m, mid, "x")
	do(t, m, Command{Op: "apply", Txn: mid, Ok: true, Ts: p + 10})
	do(t, m, Command{Op: "acquire", Txn: young, Writes: []Write{{Key: "x", Delete: true}}, Coord: "g"})
	do(t, m, Command{Op: "apply", Txn: young, Ok: true, Ts: p + 20})
	for ts, want := range map[int64]string{p + 4: old.String(), p + 9: old.String(), p + 10: mid.String(), p + 19: mid.String(), p + 20: ""} {
		if r := m.ReadAt("x", ts); !r.Ready || string(r.Value) != want || r.Found != (want != "") {
			t.Fatalf("at %d: %+v, want %q", ts, r, want)
		}
	}
}

func TestDecisionsAreFinal(t *testing.T) {
	m := NewMachine()
	// Nobody has heard of it: deciding makes it aborted, for good.
	if r := do(t, m, Command{Op: "decide", Txn: old}); r.Commit {
		t.Fatal("committed what never began")
	}
	if r := do(t, m, Command{Op: "commit", Txn: old, Floor: 5}); r.Outcome != Gone {
		t.Fatalf("a commit after an abort decision: %+v", r)
	}
	if r := lockWrite(t, m, old, "x"); r.Outcome != Gone {
		t.Fatalf("%+v", r)
	}
	// Committed: it stays so.
	lockWrite(t, m, mid, "x")
	s := do(t, m, Command{Op: "commit", Txn: mid, Floor: 7, Parts: []string{"g", "h"}}).Ts
	if r := do(t, m, Command{Op: "decide", Txn: mid}); !r.Commit || r.Ts != s || len(r.Parts) != 2 {
		t.Fatalf("%+v", r)
	}
	if r := do(t, m, Command{Op: "apply", Txn: mid}); r.Outcome != Refused {
		t.Fatalf("an abort of a committed transaction: %+v", r)
	}
	if r := do(t, m, Command{Op: "wound", Txn: mid}); r.Outcome != Refused {
		t.Fatalf("a committed transaction was wounded: %+v", r)
	}
	do(t, m, Command{Op: "apply", Txn: mid, Ok: true, Ts: s})
	do(t, m, Command{Op: "apply", Txn: mid, Ok: true, Ts: s}) // a repeat does no harm
	if r := m.ReadAt("x", s); !r.Found {
		t.Fatal("the write was lost")
	}
	if r := do(t, m, Command{Op: "apply", Txn: old, Ok: true, Ts: s + 1}); r.Outcome != Refused {
		t.Fatalf("a commit of an aborted transaction: %+v", r)
	}
	// Wounding what is unknown shuts the door on it.
	do(t, m, Command{Op: "wound", Txn: young})
	if r := do(t, m, Command{Op: "read", Txn: young, Key: "k"}); r.Outcome != Gone {
		t.Fatalf("%+v", r)
	}
	// Preparing a transaction that never took its locks aborts it.
	do(t, m, Command{Op: "read", Txn: TxnID{7, 7}, Key: "k"})
	if r := do(t, m, Command{Op: "prepare", Txn: TxnID{7, 7}, Floor: 1}); r.Outcome != Gone {
		t.Fatalf("%+v", r)
	}
	if _, err := m.Apply(1, []byte("not gob")); err == nil {
		t.Fatal("garbage was accepted")
	}
	if out, err := m.Apply(1, nil); out != nil || err != nil {
		t.Fatal("a no-op did something")
	}
	data, _ := gobs.Encode(Command{Op: "nonsense"})
	if _, err := m.Apply(1, data); err == nil {
		t.Fatal("an unknown command was accepted")
	}
}

// Replicas apply the same commands and must agree on every reply, including
// one that was started from a snapshot of the other half way.
func TestReplicasAgreeAcrossSnapshots(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	ids := []TxnID{{1, 1}, {2, 1}, {3, 1}, {4, 1}, {5, 1}, {6, 1}}
	keys := []string{"a", "b", "c"}
	ops := []string{"read", "acquire", "prepare", "commit", "apply", "wound", "decide", "advance"}
	a, b := NewMachine(), NewMachine()
	for i := range 4000 {
		c := Command{Op: ops[rng.IntN(len(ops))], Txn: ids[rng.IntN(len(ids))], Key: keys[rng.IntN(3)],
			Floor: int64(rng.IntN(5000)), MaxTs: int64(rng.IntN(5000)), Ok: rng.IntN(2) == 0, Ts: int64(rng.IntN(5000)), Coord: "g",
			Writes: []Write{{Key: keys[rng.IntN(3)], Value: []byte{byte(i)}}}}
		ra, rb := do(t, a, c), do(t, b, c)
		if !reflect.DeepEqual(ra, rb) {
			t.Fatalf("step %d, %+v: %+v and %+v", i, c, ra, rb)
		}
		if err := a.invariants(); err != nil {
			t.Fatalf("step %d, %+v: %v", i, c, err)
		}
		for _, k := range keys {
			if x, y := a.ReadAt(k, int64(i)), b.ReadAt(k, int64(i)); !reflect.DeepEqual(x, y) {
				t.Fatalf("step %d: reads differ: %+v and %+v", i, x, y)
			}
		}
		if i%250 == 249 {
			snap, err := b.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			b = NewMachine()
			if err := b.Restore(uint64(i), snap); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(a.Keys()) == 0 {
		t.Fatal("the commands never wrote anything")
	}
	if err := NewMachine().Restore(1, []byte("junk")); err == nil {
		t.Fatal("a junk snapshot was restored")
	}
	if a.Applied() != 0 || a.Close() != nil {
		t.Fatal("an in-memory machine is rebuilt from the log")
	}
}

// invariants checks that the locks and the transactions agree: every lock is
// held by a transaction that is not over, and says so; every transaction that
// is over holds nothing; and a lock is held exclusively or shared, not both.
func (m *Machine) invariants() error {
	for key, l := range m.locks {
		if len(l.Shared) == 0 && !l.HasExcl {
			return fmt.Errorf("an empty lock on %s is kept", key)
		}
		if l.HasExcl && len(l.Shared) > 0 && (len(l.Shared) > 1 || !l.Shared[l.Excl]) {
			return fmt.Errorf("%s is held both ways", key)
		}
		holders := slices.Collect(maps.Keys(l.Shared))
		if l.HasExcl {
			holders = append(holders, l.Excl)
		}
		for _, h := range holders {
			r := m.txns[h]
			if r == nil || r.State == Applied || r.State == Aborted || !slices.Contains(r.Held, key) {
				return fmt.Errorf("%v holds %s without a right to", h, key)
			}
		}
	}
	for id, r := range m.txns {
		if (r.State == Applied || r.State == Aborted) && (len(r.Held) > 0 || m.pending[id] != 0) {
			return fmt.Errorf("%v is over but holds %v", id, r.Held)
		}
		for _, key := range r.Held {
			l := m.locks[key]
			if l == nil || !(l.Shared[id] || l.HasExcl && l.Excl == id) {
				return fmt.Errorf("%v says it holds %s, which does not list it", id, key)
			}
		}
	}
	return nil
}
