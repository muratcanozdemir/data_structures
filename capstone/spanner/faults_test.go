package spanner

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/lab"
)

// keysOn returns n keys that live on n different groups.
func keysOn(t *testing.T, db *DB, n int) []string {
	t.Helper()
	var keys []string
	used := map[string]bool{}
	for i := 0; len(keys) < n && i < 1000; i++ {
		k := fmt.Sprint("key", i)
		if g := db.shard(k); !used[g] {
			used[g] = true
			keys = append(keys, k)
		}
	}
	if len(keys) < n {
		t.Fatal("not enough groups")
	}
	return keys
}

// A coordinator that dies after deciding to commit, with nothing applied, has
// locked two groups. Another client that needs the keys finishes the job, and
// finds the writes there.
func TestCoordinatorDiesAfterDeciding(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	dead := c.db(2*time.Millisecond, 0, Options{})
	dead.afterDecide = func() error { return errors.New("killed") }
	keys := keysOn(t, dead, 2)
	_, err := dead.Update(cx, func(tx *Txn) error {
		tx.Set(keys[0], []byte("one"))
		tx.Set(keys[1], []byte("two"))
		return nil
	})
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("got %v", err)
	}
	before := resolved.Value("commit")

	other := c.db(2*time.Millisecond, 0, Options{LockTimeout: 40 * time.Millisecond})
	var got [2]string
	if _, err := other.Update(cx, func(tx *Txn) error {
		for i, k := range keys {
			v, _, err := tx.Get(k)
			if err != nil {
				return err
			}
			got[i] = string(v)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got != [2]string{"one", "two"} {
		t.Fatalf("read %v: the transaction was decided as committed", got)
	}
	if resolved.Value("commit") == before {
		t.Fatal("nobody finished it: the reader did not need to")
	}
}

// A coordinator that dies after its participants prepared, and before it
// decided, holds locks that nobody can tell are dead. The next client to be
// blocked decides for it: abort. If the coordinator was only slow, its late
// commit is refused, so that the two cannot disagree.
func TestCoordinatorDiesBeforeDeciding(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	slow := c.db(2*time.Millisecond, 0, Options{})
	slow.beforeDecide = func() error { return errors.New("stalled") }
	keys := keysOn(t, slow, 2)
	tx := slow.Begin(cx)
	tx.Set(keys[0], []byte("one"))
	tx.Set(keys[1], []byte("two"))
	if _, err := tx.Commit(); !errors.Is(err, ErrUnknown) {
		t.Fatalf("got %v", err)
	}

	other := c.db(2*time.Millisecond, 0, Options{LockTimeout: 40 * time.Millisecond})
	if _, err := other.Update(cx, func(tx *Txn) error {
		for _, k := range keys {
			if v, ok, err := tx.Get(k); err != nil || ok {
				return fmt.Errorf("%s = %q, %v, %v: an aborted transaction left something", k, v, ok, err)
			}
		}
		tx.Set(keys[0], []byte("mine"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	coord := slow.shard(keys[0])
	if keys[0] > keys[1] {
		coord = slow.shard(keys[1])
	}
	r, err := slow.exec(cx, coord, Command{Op: "commit", Txn: tx.id, Floor: slow.tt.Now().Latest})
	if err != nil || r.Outcome == Done {
		t.Fatalf("a commit that came too late was accepted: %+v, %v", r, err)
	}
	if v, _, _ := other.ReadOnly(cx).Get(keys[0]); string(v) != "mine" {
		t.Fatalf("got %q", v)
	}
}

// The older of two transactions wounds the younger that holds a lock it wants,
// and the younger finds that it has been aborted.
func TestOlderWoundsYounger(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	db := c.db(2*time.Millisecond, 0, Options{LockTimeout: time.Minute})
	old, young := db.begin(cx, 100), db.begin(cx, 200)
	if _, _, err := young.Get("x"); err != nil {
		t.Fatal(err)
	}
	old.Set("x", []byte("old"))
	if _, err := old.Commit(); err != nil {
		t.Fatalf("the older transaction should have wounded the other: %v", err)
	}
	young.Set("x", []byte("young"))
	if _, err := young.Commit(); !errors.Is(err, ErrAborted) {
		t.Fatalf("the wounded transaction got %v", err)
	}
	if v, _, _ := db.ReadOnly(cx).Get("x"); string(v) != "old" {
		t.Fatalf("x = %q", v)
	}
}

// A transaction wounded where it only read must not commit what it wrote
// elsewhere on the strength of that read, nor report that its reads hold
// together.
func TestWoundedReaderDoesNotCommit(t *testing.T) {
	c := newCluster(t)
	db := c.db(time.Millisecond, 0, Options{})
	keys := keysOn(t, db, 2)
	read, written := keys[0], keys[1]
	for _, writes := range []bool{true, false} {
		older := db.Begin(ctx(t))
		younger := db.Begin(ctx(t))
		if _, _, err := younger.Get(read); err != nil {
			t.Fatal(err)
		}
		older.Set(read, []byte("changed"))
		if _, err := older.Commit(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := younger.Get(written); err != nil {
			t.Fatal(err)
		}
		if writes {
			younger.Set(written, []byte("from a stale read"))
		}
		if _, err := younger.Commit(); !errors.Is(err, ErrAborted) {
			t.Errorf("writes %v: %v", writes, err)
		}
	}
}

// The younger waits for the older, and goes on when it is done.
func TestYoungerWaitsForOlder(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	db := c.db(2*time.Millisecond, 0, Options{LockTimeout: time.Minute})
	old, young := db.begin(cx, 100), db.begin(cx, 200)
	if _, _, err := old.Get("x"); err != nil {
		t.Fatal(err)
	}
	young.Set("x", []byte("young"))
	done := make(chan error, 1)
	go func() { _, err := young.Commit(); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("the younger transaction went on past a lock held by the older: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	old.Rollback()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Transactions that take the same two locks in opposite orders would deadlock.
// With a long lock timeout, which would otherwise break the tie, only
// wound-wait can save them.
func TestOppositeOrdersDoNotDeadlock(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	keys := keysOn(t, c.db(time.Millisecond, 0, Options{}), 2)
	var wg sync.WaitGroup
	var commits atomic.Int32
	for w := range 6 {
		wg.Go(func() {
			db := c.db(2*time.Millisecond, 0, Options{LockTimeout: time.Minute})
			first, second := keys[w%2], keys[1-w%2]
			for range 5 {
				_, err := db.Update(cx, func(tx *Txn) error {
					a, err := get(tx, first)
					if err != nil {
						return err
					}
					b, err := get(tx, second)
					if err != nil {
						return err
					}
					put(tx, first, a+1)
					put(tx, second, b+1)
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
				commits.Add(1)
			}
		})
	}
	wg.Wait()
	snap := c.db(time.Millisecond, 0, Options{}).ReadOnly(cx)
	for _, k := range keys {
		if v, _, _ := snap.Get(k); string(v) != strconv.Itoa(int(commits.Load())) {
			t.Fatalf("%s = %s after %d increments", k, v, commits.Load())
		}
	}
}

// A node is lost in the middle of the work and comes back. The transactions
// go on, and the replica that returns holds what the others do.
func TestNodeLossAndReturn(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	db := c.db(2*time.Millisecond, 0, Options{LockTimeout: 100 * time.Millisecond})
	keys := keysOn(t, db, 3)
	incr := func() error {
		_, err := db.Update(cx, func(tx *Txn) error {
			for _, k := range keys {
				n, err := get(tx, k)
				if err != nil {
					return err
				}
				put(tx, k, n+1)
			}
			return nil
		})
		return err
	}
	for range 10 {
		if err := incr(); err != nil {
			t.Fatal(err)
		}
	}
	c.stop("n1")
	for range 60 { // enough that the others take snapshots the lost node has not seen
		if err := incr(); err != nil {
			t.Fatal(err)
		}
	}
	c.start("n1")
	later := c.db(2*time.Millisecond, 0, Options{})
	if err := func() error {
		_, err := later.Update(cx, func(tx *Txn) error { _, _, err := tx.Get(keys[0]); return err })
		return err
	}(); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := incr(); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		same := true
		for _, g := range testGroups {
			a, b := c.versions("n1", g), c.versions("n2", g)
			same = same && reflect.DeepEqual(a, b)
		}
		if same {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the node that came back never caught up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	snap := later.ReadOnly(cx)
	for _, k := range keys {
		if v, _, _ := snap.Get(k); string(v) != "75" {
			t.Fatalf("%s = %s, want 75", k, v)
		}
	}
}

// Clients whose clocks differ by as much as the bound allows write and read
// three keys at once. Each key, on its own, must be linearizable: the lab's
// checker looks for an order of the operations that a single copy could have
// produced, consistent with when each began and ended.
func TestLinearizablePerKey(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	const eps = 5 * time.Millisecond
	var mu sync.Mutex
	var history []lab.Op
	record := func(op lab.Op) {
		mu.Lock()
		defer mu.Unlock()
		history = append(history, op)
	}
	var wg sync.WaitGroup
	for w := range 6 {
		wg.Go(func() {
			skew := []time.Duration{eps, -eps, 0}[w%3]
			db := c.db(eps, skew, Options{LockTimeout: 100 * time.Millisecond})
			for i := range 14 {
				key := fmt.Sprint("k", (w+i)%3)
				op := lab.Op{Client: w, Key: key, Call: time.Now().UnixNano()}
				switch i % 3 {
				case 0:
					v := fmt.Sprint(w, ".", i)
					op.Input = lab.Write{Value: v}
					if _, err := db.Update(cx, func(tx *Txn) error { tx.Set(key, []byte(v)); return nil }); err != nil {
						t.Error(err)
						return
					}
				case 1:
					op.Input = lab.Read{}
					v, _, err := db.ReadOnly(cx).Get(key)
					if err != nil {
						t.Error(err)
						return
					}
					op.Output = string(v)
				default:
					op.Input = lab.Read{}
					var got string
					if _, err := db.Update(cx, func(tx *Txn) error {
						v, _, err := tx.Get(key)
						got = string(v)
						return err
					}); err != nil {
						t.Error(err)
						return
					}
					op.Output = got
				}
				op.Return = time.Now().UnixNano()
				record(op)
			}
		})
	}
	wg.Wait()
	if bad, ok := lab.Check(lab.Register, history); !ok {
		t.Fatalf("not linearizable: %+v", bad)
	}
	if len(history) < 60 {
		t.Fatalf("only %d operations", len(history))
	}
}

// versions is what a node's replica of a group holds.
func (c *cluster) versions(node, g string) (v map[string][]version) {
	c.mu.Lock()
	h := c.hosts[node]
	c.mu.Unlock()
	h.Read(g, func(m group.Machine) { // copied while the replica is held still
		v = map[string][]version{}
		for k, vs := range m.(*Machine).versions {
			v[k] = slices.Clone(vs)
		}
	})
	return v
}
