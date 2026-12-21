package spanner

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBasics(t *testing.T) {
	c := newCluster(t)
	db := c.db(2*time.Millisecond, 0, Options{})
	cx := ctx(t)
	var last int64
	for i, key := range []string{"a", "b", "c", "d", "e", "f"} {
		ts, err := db.Update(cx, func(tx *Txn) error {
			tx.Set(key, []byte{byte('0' + i)})
			tx.Set("all", []byte(key))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if ts <= last {
			t.Fatalf("timestamps went %d then %d", last, ts)
		}
		last = ts
	}
	snap := db.ReadOnly(cx)
	for i, key := range []string{"a", "b", "c", "d", "e", "f"} {
		v, ok, err := snap.Get(key)
		if err != nil || !ok || string(v) != string(rune('0'+i)) {
			t.Fatalf("%s: %q %v %v", key, v, ok, err)
		}
	}
	if v, _, _ := snap.Get("all"); string(v) != "f" {
		t.Fatalf("all = %q", v)
	}
	if _, ok, _ := snap.Get("missing"); ok {
		t.Fatal("a key nobody wrote")
	}
}

func get(tx *Txn, key string) (int, error) {
	v, ok, err := tx.Get(key)
	if err != nil || !ok {
		return 0, err
	}
	return strconv.Atoi(string(v))
}

func put(tx *Txn, key string, n int) { tx.Set(key, []byte(strconv.Itoa(n))) }

// Money moves between accounts on every group at once, while readers add up all
// of the accounts at one timestamp. However the transfers overlap and abort,
// every reader must find the same total.
func TestTransfersAndSnapshotSums(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	const accounts, each = 9, 100
	names := make([]string, accounts)
	setup := c.db(2*time.Millisecond, 0, Options{})
	for i := range names {
		names[i] = fmt.Sprintf("acct%d", i)
	}
	if _, err := setup.Update(cx, func(tx *Txn) error {
		for _, n := range names {
			put(tx, n, each)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	groups := map[string]bool{}
	for _, n := range names {
		groups[setup.shard(n)] = true
	}
	if len(groups) < 3 {
		t.Fatalf("accounts are on %d groups, not all three", len(groups))
	}

	var wg sync.WaitGroup
	var done atomic.Bool
	var bad atomic.Int32
	var sums atomic.Int32
	for r := range 2 {
		wg.Go(func() {
			db := c.db(2*time.Millisecond, 0, Options{})
			for !done.Load() {
				snap := db.ReadOnly(cx)
				total := 0
				for _, n := range names {
					v, _, err := snap.Get(n)
					if err != nil {
						t.Error(err)
						return
					}
					k, _ := strconv.Atoi(string(v))
					total += k
				}
				sums.Add(1)
				if total != accounts*each {
					bad.Add(1)
					t.Errorf("reader %d at %d found %d, not %d", r, snap.Ts(), total, accounts*each)
				}
			}
		})
	}
	var movers sync.WaitGroup
	for w := range 6 {
		movers.Go(func() {
			db := c.db(2*time.Millisecond, 0, Options{LockTimeout: 100 * time.Millisecond})
			rng := rand.New(rand.NewPCG(uint64(w), 1))
			for range 12 {
				from, to := rng.IntN(accounts), rng.IntN(accounts)
				if from == to {
					continue
				}
				amount := rng.IntN(30)
				_, err := db.Update(cx, func(tx *Txn) error {
					a, err := get(tx, names[from])
					if err != nil {
						return err
					}
					b, err := get(tx, names[to])
					if err != nil {
						return err
					}
					put(tx, names[from], a-amount)
					put(tx, names[to], b+amount)
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	movers.Wait()
	done.Store(true)
	wg.Wait()
	if sums.Load() < 5 {
		t.Fatalf("only %d sums were taken: the test does not overlap readers with writers", sums.Load())
	}
	total := 0
	snap := setup.ReadOnly(cx)
	for _, n := range names {
		v, _, _ := snap.Get(n)
		k, _ := strconv.Atoi(string(v))
		total += k
	}
	if total != accounts*each {
		t.Fatalf("total %d", total)
	}
}

// After one client's commit returns, another client, whose clock is as wrong
// as the bound allows in the other direction, must read it, and must give its
// own writes later timestamps.
func TestExternalConsistency(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	const eps = 8 * time.Millisecond
	fast := c.db(eps, eps, Options{})  // its clock runs ahead as far as it may
	slow := c.db(eps, -eps, Options{}) // and this one behind
	var last int64
	for i := range 30 {
		writer, reader := fast, slow
		if i%2 == 1 {
			writer, reader = slow, fast
		}
		want := strconv.Itoa(i)
		ts, err := writer.Update(cx, func(tx *Txn) error { tx.Set("x", []byte(want)); return nil })
		if err != nil {
			t.Fatal(err)
		}
		if ts <= last {
			t.Fatalf("write %d got timestamp %d, but an earlier write that finished first got %d", i, ts, last)
		}
		last = ts
		if v, _, err := reader.ReadOnly(cx).Get("x"); err != nil || string(v) != want {
			t.Fatalf("after write %d finished, a read found %q (%v)", i, v, err)
		}
	}
}

// staleReads writes from a client whose clock is ahead and reads at once from
// one whose clock is behind, and counts the reads that missed the write.
func staleReads(t *testing.T, eps, writerSkew, readerSkew time.Duration, opts Options) int {
	c := newCluster(t)
	cx := ctx(t)
	writer, reader := c.db(eps, writerSkew, opts), c.db(eps, readerSkew, Options{})
	stale := 0
	for i := range 12 {
		want := strconv.Itoa(i)
		if _, err := writer.Update(cx, func(tx *Txn) error { tx.Set("x", []byte(want)); return nil }); err != nil {
			t.Fatal(err)
		}
		if v, _, err := reader.ReadOnly(cx).Get("x"); err != nil {
			t.Fatal(err)
		} else if string(v) != want {
			stale++
		}
	}
	return stale
}

// Without commit wait the timestamp is in the future when the commit is
// reported, and a reader whose clock is behind reads from before it.
func TestCommitWaitIsWhatMakesItExternallyConsistent(t *testing.T) {
	const eps = 40 * time.Millisecond
	if n := staleReads(t, eps, eps, -eps, Options{NoCommitWait: true}); n == 0 {
		t.Fatal("no stale read without commit wait: the test shows nothing")
	}
	if n := staleReads(t, eps, eps, -eps, Options{}); n != 0 {
		t.Fatalf("%d stale reads with commit wait", n)
	}
}

// The guarantee is only as good as the bound on the clock. A reader that is
// more behind than the bound said it could be reads the past.
func TestClockBeyondEpsilonBreaksIt(t *testing.T) {
	const eps = 20 * time.Millisecond
	if n := staleReads(t, eps, 0, -4*eps, Options{}); n == 0 {
		t.Fatal("a clock four times as wrong as promised did no harm")
	}
}
