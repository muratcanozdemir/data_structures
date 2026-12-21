package stm

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/lab"
)

func TestReadYourWrites(t *testing.T) {
	v := NewVar(1)
	got := Atomically(func(tx *Tx) int {
		v.Store(tx, 5)
		return v.Load(tx)
	})
	if got != 5 || v.Peek() != 5 {
		t.Fatalf("read %d, stored %d", got, v.Peek())
	}
}

func TestPanicDiscardsWrites(t *testing.T) {
	v := NewVar(1)
	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Fatalf("recovered %v", r)
			}
		}()
		Do(func(tx *Tx) {
			v.Store(tx, 2)
			panic("boom")
		})
	}()
	if v.Peek() != 1 {
		t.Fatalf("a panicking transaction left %d", v.Peek())
	}
	// and the variable is not stuck
	Do(func(tx *Tx) { v.Store(tx, 3) })
	if v.Peek() != 3 {
		t.Fatal("the variable could not be written afterwards")
	}
}

func TestAloneNothingAborts(t *testing.T) {
	before := Counts()
	a, b := NewVar(0), NewVar(0)
	for range 100 {
		Do(func(tx *Tx) { a.Store(tx, a.Load(tx)+1); b.Store(tx, a.Load(tx)) })
	}
	after := Counts()
	if after.Commits-before.Commits != 100 || after.ReadConflicts != before.ReadConflicts ||
		after.LockConflicts != before.LockConflicts || after.Invalid != before.Invalid {
		t.Fatalf("before %+v, after %+v", before, after)
	}
}

func TestReadOnlyDoesNotAdvanceClock(t *testing.T) {
	v := NewVar(7)
	c := clock.Load()
	for range 10 {
		if Atomically(func(tx *Tx) int { return v.Load(tx) }) != 7 {
			t.Fatal("wrong value")
		}
	}
	if clock.Load() != c {
		t.Fatal("a transaction that wrote nothing took a version")
	}
}

// ---- Bank: money moves and the total does not ----

func transfer(from, to *Var[int], amount int) bool {
	return Atomically(func(tx *Tx) bool {
		f := from.Load(tx)
		if f < amount {
			return false
		}
		from.Store(tx, f-amount)
		to.Store(tx, to.Load(tx)+amount)
		return true
	})
}

func TestBankKeepsItsTotal(t *testing.T) {
	const accounts, workers, each = 6, 6, 400
	acc := make([]*Var[int], accounts)
	for i := range acc {
		acc[i] = NewVar(100)
	}
	total := func(tx *Tx) int {
		sum := 0
		for _, a := range acc {
			sum += a.Load(tx)
		}
		return sum
	}
	var stop atomic.Bool
	var bad atomic.Int64
	var audits atomic.Int64
	var auditor sync.WaitGroup
	auditor.Add(1)
	go func() {
		defer auditor.Done()
		for !stop.Load() {
			if Atomically(total) != accounts*100 {
				bad.Add(1)
			}
			audits.Add(1)
			runtime.Gosched()
		}
	}()
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				// opposite directions between the same pair, to try for deadlock
				from, to := (w+i)%accounts, (w+2*i+1)%accounts
				if from != to {
					transfer(acc[from], acc[to], 1+i%30)
				}
			}
		}()
	}
	wg.Wait()
	stop.Store(true)
	auditor.Wait()
	if bad.Load() != 0 {
		t.Fatalf("%d of %d audits saw a total that was not the whole", bad.Load(), audits.Load())
	}
	if got := Atomically(total); got != accounts*100 {
		t.Fatalf("total %d", got)
	}
	if audits.Load() == 0 {
		t.Fatal("no audit ran")
	}
}

// ---- Opacity: no transaction, even one that will fail, sees a broken state ----

// pair is two variables that every writer keeps equal.
func watchPair(t *testing.T, readers int, d time.Duration) (violations int64) {
	x, y := NewVar(0), NewVar(0)
	var stop atomic.Bool
	var seen atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			Do(func(tx *Tx) {
				n := x.Load(tx) + 1
				x.Store(tx, n)
				y.Store(tx, n)
			})
		}
	}()
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				Do(func(tx *Tx) {
					a := x.Load(tx)
					runtime.Gosched() // time for a writer to commit between the two reads
					b := y.Load(tx)
					if a != b {
						seen.Add(1) // inside the transaction, whether or not it would have committed
					}
				})
			}
		}()
	}
	time.Sleep(d)
	stop.Store(true)
	wg.Wait()
	return seen.Load()
}

func TestOpacity(t *testing.T) {
	if n := watchPair(t, 3, 150*time.Millisecond); n != 0 {
		t.Fatalf("%d transactions saw the pair apart, while running", n)
	}
}

// Without the check at each read, a transaction that will abort still runs on
// a state that never was: the test above has teeth.
func TestOpacityFailsWithoutReadChecks(t *testing.T) {
	unsafe.reads = true
	t.Cleanup(func() { unsafe.reads = false })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if watchPair(t, 3, 100*time.Millisecond) > 0 {
			return
		}
	}
	t.Fatal("never saw the pair apart with the check off")
}

func counterRun(workers, each int) int {
	v := NewVar(0)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range each {
				Do(func(tx *Tx) {
					n := v.Load(tx)
					runtime.Gosched()
					v.Store(tx, n+1)
				})
			}
		}()
	}
	wg.Wait()
	return v.Peek()
}

func TestNoLostUpdates(t *testing.T) {
	if got := counterRun(4, 200); got != 800 {
		t.Fatalf("counter %d", got)
	}
}

// Without the check of the reads at commit, two increments that read the same
// number both write the next one.
func TestLostUpdatesWithoutCommitCheck(t *testing.T) {
	unsafe.commit = true
	t.Cleanup(func() { unsafe.commit = false })
	if got := counterRun(4, 200); got >= 800 {
		t.Fatalf("counter %d: no update was lost with the check off", got)
	}
}

// ---- Retry and OrElse ----

func TestRetryWaitsForAChange(t *testing.T) {
	flag := NewVar(false)
	before := Counts()
	done := make(chan int)
	go func() {
		done <- Atomically(func(tx *Tx) int {
			if !flag.Load(tx) {
				Retry(tx)
			}
			return 42
		})
	}()
	select {
	case <-done:
		t.Fatal("it did not wait")
	case <-time.After(30 * time.Millisecond):
	}
	Do(func(tx *Tx) { flag.Store(tx, true) })
	select {
	case n := <-done:
		if n != 42 {
			t.Fatal(n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it was not woken")
	}
	if Counts().Slept-before.Slept < 1 {
		t.Fatal("it never slept")
	}
}

// A change that lands between a transaction's read and its going to sleep
// must not be lost. Two goroutines pass a token back and forth, as fast as
// they can; one lost wakeup and the test times out.
func TestPingPongLosesNoWakeup(t *testing.T) {
	turn := NewVar(0)
	const rounds = 3000
	var wg sync.WaitGroup
	for side := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				Do(func(tx *Tx) {
					if turn.Load(tx) != side {
						Retry(tx)
					}
					turn.Store(tx, 1-side)
				})
			}
		}()
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("a wakeup was lost")
	}
}

func TestRetryWithNothingReadPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("it would have waited for ever")
		}
	}()
	Do(func(tx *Tx) { Retry(tx) })
}

func TestOrElseDiscardsTheFirstBranch(t *testing.T) {
	a, b := NewVar(0), NewVar(0)
	flag := NewVar(false)
	got := Atomically(func(tx *Tx) string {
		return OrElse(tx,
			func(tx *Tx) string {
				a.Store(tx, 1)
				if !flag.Load(tx) {
					Retry(tx)
				}
				return "first"
			},
			func(tx *Tx) string {
				b.Store(tx, 1)
				return "second"
			})
	})
	if got != "second" || a.Peek() != 0 || b.Peek() != 1 {
		t.Fatalf("%q, a=%d, b=%d", got, a.Peek(), b.Peek())
	}
	Do(func(tx *Tx) { flag.Store(tx, true) })
	got = Atomically(func(tx *Tx) string {
		return OrElse(tx, func(tx *Tx) string {
			a.Store(tx, 1)
			if !flag.Load(tx) {
				Retry(tx)
			}
			return "first"
		}, func(tx *Tx) string { return "second" })
	})
	if got != "first" || a.Peek() != 1 {
		t.Fatalf("%q, a=%d", got, a.Peek())
	}
}

func TestOrElseKeepsEarlierWrites(t *testing.T) {
	v := NewVar(0)
	got := Atomically(func(tx *Tx) int {
		v.Store(tx, 9) // before the OrElse, so undoing the first branch must not touch it
		return OrElse(tx,
			func(tx *Tx) int { v.Store(tx, 10); Retry(tx); return 0 },
			func(tx *Tx) int { return v.Load(tx) })
	})
	if got != 9 || v.Peek() != 9 {
		t.Fatalf("read %d, stored %d", got, v.Peek())
	}
}

// When both branches retry, the transaction waits for a change to what either
// read.
func TestOrElseWaitsOnBoth(t *testing.T) {
	for _, which := range []int{0, 1} {
		flags := [2]*Var[bool]{NewVar(false), NewVar(false)}
		done := make(chan int, 1)
		go func() {
			done <- Atomically(func(tx *Tx) int {
				return OrElse(tx,
					func(tx *Tx) int {
						if !flags[0].Load(tx) {
							Retry(tx)
						}
						return 0
					},
					func(tx *Tx) int {
						if !flags[1].Load(tx) {
							Retry(tx)
						}
						return 1
					})
			})
		}()
		time.Sleep(20 * time.Millisecond)
		Do(func(tx *Tx) { flags[which].Store(tx, true) })
		select {
		case got := <-done:
			if got != which {
				t.Fatalf("took branch %d, wanted %d", got, which)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("setting flag %d did not wake it", which)
		}
	}
}

// ---- Queue ----

func TestQueueOrderAndBounds(t *testing.T) {
	q := NewQueue[int](3)
	for i := 1; i <= 3; i++ {
		Do(func(tx *Tx) { q.Put(tx, i) })
	}
	full := Atomically(func(tx *Tx) bool {
		return OrElse(tx, func(tx *Tx) bool { q.Put(tx, 4); return false }, func(tx *Tx) bool { return true })
	})
	if !full || Atomically(q.Len) != 3 {
		t.Fatalf("a put to a full queue did not wait: full=%v len=%d", full, Atomically(q.Len))
	}
	for want := 1; want <= 3; want++ {
		if got := Atomically(q.Take); got != want {
			t.Fatalf("took %d, wanted %d", got, want)
		}
	}
	empty := Atomically(func(tx *Tx) bool {
		return OrElse(tx, func(tx *Tx) bool { q.Take(tx); return false }, func(tx *Tx) bool { return true })
	})
	if !empty {
		t.Fatal("a take from an empty queue did not wait")
	}
	for i := 10; i < 15; i++ { // wrap the ring
		Do(func(tx *Tx) { q.Put(tx, i) })
		if got := Atomically(q.Take); got != i {
			t.Fatalf("took %d, wanted %d", got, i)
		}
	}
}

func TestQueueNeedsRoom(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("a queue of no room was made")
		}
	}()
	NewQueue[int](0)
}

// Producers and consumers move every item exactly once through two small
// queues, and a consumer takes from whichever has something.
func TestQueuesDeliverEverythingOnce(t *testing.T) {
	const producers, each = 4, 300
	qs := [2]*Queue[int]{NewQueue[int](4), NewQueue[int](4)}
	var got sync.Map
	var taken atomic.Int64
	var wg sync.WaitGroup
	for p := range producers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				item := p*each + i
				Do(func(tx *Tx) { qs[item%2].Put(tx, item) })
			}
		}()
	}
	var cw sync.WaitGroup
	for range 3 {
		cw.Add(1)
		go func() {
			defer cw.Done()
			for {
				item := Atomically(func(tx *Tx) int {
					return OrElse(tx, qs[0].Take, qs[1].Take)
				})
				if item < 0 {
					return
				}
				if _, dup := got.LoadOrStore(item, true); dup {
					t.Errorf("item %d came twice", item)
				}
				taken.Add(1)
			}
		}()
	}
	wg.Wait()
	for taken.Load() < producers*each {
		time.Sleep(time.Millisecond)
	}
	for range 3 { // one stop sign for each consumer, once the queues are empty
		Do(func(tx *Tx) { qs[0].Put(tx, -1) })
	}
	cw.Wait()
	if taken.Load() != producers*each {
		t.Fatalf("took %d of %d", taken.Load(), producers*each)
	}
}

// ---- Linearizability, by the lab's checker ----

type recorder struct {
	clock atomic.Int64
	mu    sync.Mutex
	ops   []lab.Op
}

func (r *recorder) do(client int, input string, f func() any) {
	call := r.clock.Add(1)
	out := f()
	ret := r.clock.Add(1)
	r.mu.Lock()
	r.ops = append(r.ops, lab.Op{Client: client, Input: input, Output: out, Call: call, Return: ret})
	r.mu.Unlock()
}

// pairModel is two numbers. "bump" adds one to the first and two to the second;
// "swap" exchanges them; "snap" says what they are. Each is one transaction.
var pairModel = lab.Model{Initial: "0,0", Step: func(state string, op lab.Op) (string, bool) {
	var a, b int
	fmt.Sscanf(state, "%d,%d", &a, &b)
	switch op.Input.(string) {
	case "bump":
		return fmt.Sprintf("%d,%d", a+1, b+2), true
	case "swap":
		return fmt.Sprintf("%d,%d", b, a), true
	default:
		return state, op.Output.(string) == state
	}
}}

func TestTransactionsAreLinearizable(t *testing.T) {
	for round := range 100 {
		a, b := NewVar(0), NewVar(0)
		var rec recorder
		var wg sync.WaitGroup
		for w := range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 4 {
					switch (w + i) % 3 {
					case 0:
						rec.do(w, "bump", func() any {
							Do(func(tx *Tx) { a.Store(tx, a.Load(tx)+1); b.Store(tx, b.Load(tx)+2) })
							return nil
						})
					case 1:
						rec.do(w, "swap", func() any {
							Do(func(tx *Tx) { x, y := a.Load(tx), b.Load(tx); a.Store(tx, y); b.Store(tx, x) })
							return nil
						})
					default:
						rec.do(w, "snap", func() any {
							return Atomically(func(tx *Tx) string { return fmt.Sprintf("%d,%d", a.Load(tx), b.Load(tx)) })
						})
					}
				}
			}()
		}
		wg.Wait()
		if bad, ok := lab.Check(pairModel, rec.ops); !ok {
			t.Fatalf("round %d is not linearizable: %v", round, bad)
		}
	}
}

// The checker rejects a history in which a snapshot saw half a transaction.
func TestCheckerRejectsATornSnapshot(t *testing.T) {
	history := []lab.Op{
		{Client: 0, Input: "bump", Call: 1, Return: 2},
		{Client: 1, Input: "snap", Output: "1,0", Call: 3, Return: 4},
	}
	if _, ok := lab.Check(pairModel, history); ok {
		t.Fatal("a torn snapshot was accepted")
	}
}
