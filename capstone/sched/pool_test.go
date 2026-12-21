package sched

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fib(w *Worker, n int) int {
	if n < 2 {
		return n
	}
	var a int
	t := w.Fork(func(w *Worker) { a = fib(w, n-1) })
	b := fib(w, n-2)
	w.Join(t)
	return a + b
}

func TestForkJoinComputes(t *testing.T) {
	p := New(Config{Workers: 4, Seed: 1})
	defer p.Close()
	var got int
	p.Do(func(w *Worker) { got = fib(w, 22) })
	if got != 17711 {
		t.Errorf("fib(22) = %d", got)
	}
	var run int64
	for _, s := range p.Stats() {
		run += s.Run()
	}
	// One task for the root, and one forked at each of the calls that reach
	// a fork: those of n of 2 or more.
	if want := int64(1 + 28656); run != want {
		t.Errorf("%d tasks run, want %d", run, want)
	}
}

func TestOneWorkerRunsEverythingItself(t *testing.T) {
	p := New(Config{Workers: 1})
	defer p.Close()
	var got int
	p.Do(func(w *Worker) { got = fib(w, 15) })
	s := p.Stats()[0]
	if got != 610 || s.Stolen != 0 || s.Empty != 0 {
		t.Errorf("fib(15) = %d, %+v", got, s)
	}
}

func TestForVisitsEachIndexOnce(t *testing.T) {
	p := New(Config{Workers: 4, Seed: 2})
	defer p.Close()
	for _, grain := range []int{0, 1, 7, 1000, 5000} {
		seen := make([]atomic.Int32, 3000)
		p.Do(func(w *Worker) {
			w.For(0, len(seen), grain, func(_ *Worker, lo, hi int) {
				for i := lo; i < hi; i++ {
					seen[i].Add(1)
				}
			})
		})
		for i := range seen {
			if seen[i].Load() != 1 {
				t.Fatalf("grain %d: index %d visited %d times", grain, i, seen[i].Load())
			}
		}
	}
	p.Do(func(w *Worker) { w.For(5, 5, 1, func(*Worker, int, int) { t.Error("an empty range ran") }) })
}

// The root forks tasks and then waits without running any, so the only way
// they can run is for the other worker to steal them, one by one.
func TestIdleWorkerStealsFromABusyOne(t *testing.T) {
	p := New(Config{Workers: 2})
	defer p.Close()
	const n = 50
	var left atomic.Int32
	left.Store(n)
	ranOn := make([]int, n)
	release := make(chan struct{})
	var root int
	p.Do(func(w *Worker) {
		root = w.ID()
		for i := range n {
			w.Fork(func(w *Worker) {
				ranOn[i] = w.ID()
				if left.Add(-1) == 0 {
					close(release)
				}
			})
		}
		<-release // blocks this worker; it takes no task
	})
	for i, id := range ranOn {
		if id == root {
			t.Fatalf("task %d ran on the blocked worker", i)
		}
	}
	if s := p.Stats()[1-root]; s.Stolen != n {
		t.Errorf("the other worker stole %d tasks, want %d", s.Stolen, n)
	}
}

// A worker that waits runs other tasks meanwhile. Here one worker is all there
// is, and the task it waits for has forked others that sit above it.
func TestJoinRunsOtherTasksWhileWaiting(t *testing.T) {
	p := New(Config{Workers: 1})
	defer p.Close()
	var order []string
	p.Do(func(w *Worker) {
		first := w.Fork(func(*Worker) { order = append(order, "first") })
		w.Fork(func(*Worker) { order = append(order, "second") })
		w.Join(first)
		order = append(order, "joined")
	})
	// The newest is taken first: "second" ran while waiting for "first".
	if !slices.Equal(order, []string{"second", "first", "joined"}) {
		t.Error(order)
	}
}

func TestWorkersSleepAndWakeAgain(t *testing.T) {
	p := New(Config{Workers: 4, Seed: 3})
	defer p.Close()
	for round := range 200 {
		var got int
		p.Do(func(w *Worker) { got = fib(w, 8) })
		if got != 21 {
			t.Fatalf("round %d: %d", round, got)
		}
		if round%50 == 0 {
			time.Sleep(10 * time.Millisecond) // long enough for all to park
		}
	}
	var parks int64
	for _, s := range p.Stats() {
		parks += s.Parks
	}
	if parks == 0 {
		t.Error("no worker ever slept")
	}
}

func TestManyCallersShareOnePool(t *testing.T) {
	p := New(Config{Workers: 3, Seed: 4})
	defer p.Close()
	var wg sync.WaitGroup
	for c := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				var got int
				p.Do(func(w *Worker) { got = fib(w, 10+c%3) })
				if want := []int{55, 89, 144}[c%3]; got != want {
					t.Errorf("caller %d: %d, want %d", c, got, want)
				}
			}
		}()
	}
	wg.Wait()
}

func TestAPanicReachesTheJoinAndTheCaller(t *testing.T) {
	p := New(Config{Workers: 2})
	defer p.Close()
	var seen any
	p.Do(func(w *Worker) {
		task := w.Fork(func(*Worker) { panic("boom") })
		func() {
			defer func() { seen = recover() }()
			w.Join(task)
		}()
		if !task.Done() {
			t.Error("a task that panicked is not done")
		}
	})
	if seen != "boom" {
		t.Errorf("join saw %v", seen)
	}
	func() {
		defer func() {
			if r := recover(); r != "bang" {
				t.Errorf("Do panicked with %v", r)
			}
		}()
		p.Do(func(*Worker) { panic("bang") })
	}()
	// The pool still works.
	var got int
	p.Do(func(w *Worker) { got = fib(w, 10) })
	if got != 55 {
		t.Error(got)
	}
}

func TestClose(t *testing.T) {
	p := New(Config{Workers: 2})
	before := tasks.Value("own") + tasks.Value("shared") + tasks.Value("stolen")
	p.Do(func(w *Worker) { fib(w, 12) })
	p.Close()
	p.Close()
	after := tasks.Value("own") + tasks.Value("shared") + tasks.Value("stolen")
	if after-before != 1+232 {
		t.Errorf("the metrics grew by %v", after-before)
	}
	defer func() {
		if recover() == nil {
			t.Error("Do on a closed pool returned")
		}
	}()
	p.Do(func(*Worker) {})
}

func TestDefaultsAndSeeds(t *testing.T) {
	p := New(Config{})
	defer p.Close()
	if p.Workers() < 1 {
		t.Error("no workers")
	}
	// One seed and one worker draw the same victims; another worker, others.
	a, b, c := victims(9, 1), victims(9, 1), victims(9, 2)
	same, differ := true, false
	for range 20 {
		x, y, z := a.IntN(1000), b.IntN(1000), c.IntN(1000)
		same = same && x == y
		differ = differ || x != z
	}
	if !same || !differ {
		t.Error("seeded draws are not repeatable, or not apart")
	}
}

func BenchmarkFib(b *testing.B) {
	p := New(Config{Workers: 4})
	defer p.Close()
	for b.Loop() {
		p.Do(func(w *Worker) { fib(w, 20) })
	}
}
