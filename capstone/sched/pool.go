// Package sched is a work-stealing scheduler: a pool of workers, each with a
// deque of tasks that it runs from one end while idle workers steal from the
// other (Blumofe and Leiserson, 1999; the deque is Chase and Lev's, 2005).
//
// A task may fork more tasks and wait for them. A waiting worker does not
// sleep: it runs other tasks until the one it waits for is done, so that no
// worker is idle while any task is ready, and the pool needs no more workers
// than there are cores.
package sched

import (
	"math/rand/v2"
	"runtime"
	"sync"
	"sync/atomic"
)

// Task is a function that the pool has been given to run, and what it found
// out when it did.
type Task struct {
	fn       func(*Worker)
	done     atomic.Bool
	fin      chan struct{} // closed when done; only for the tasks Do submits
	panicked bool
	failure  any
}

// Done reports whether the task has finished, or panicked.
func (t *Task) Done() bool { return t.done.Load() }

// Config sets up a pool.
type Config struct {
	// Workers is the number of goroutines that run tasks. Zero means one for
	// each core, as GOMAXPROCS says.
	Workers int
	// Seed starts each worker's choice of whom to steal from, so that two runs
	// with the same seed choose the same victims in the same order.
	Seed uint64
	// LogSize is the log of how many tasks each deque holds before it grows.
	// Zero means 6, which is 64.
	LogSize uint
}

// WorkerStats is what one worker did.
type WorkerStats struct {
	Own      int64 // tasks taken from its own deque
	Injected int64 // tasks taken from the shared queue that Do fills
	Stolen   int64 // tasks taken from another worker's deque
	Empty    int64 // steal attempts that found a deque empty
	Aborted  int64 // steal attempts that lost a race for the item
	Parks    int64 // times it slept for want of work
}

// Run is the number of tasks the worker ran.
func (s WorkerStats) Run() int64 { return s.Own + s.Injected + s.Stolen }

// Pool runs tasks on a fixed set of workers.
type Pool struct {
	workers []*Worker
	wg      sync.WaitGroup

	// Do's tasks come from goroutines that are not workers, and so cannot push
	// on a deque, which only its owner may do. They wait in this queue.
	inject struct {
		mu sync.Mutex
		q  []*Task
		n  atomic.Int64
	}

	mu       sync.Mutex
	cond     *sync.Cond
	sleeping atomic.Int32
	closed   atomic.Bool
}

// Worker is one of a pool's goroutines. The tasks it runs get it as their
// argument, and must use it, not a worker they find elsewhere, to fork and
// join.
type Worker struct {
	pool *Pool
	id   int
	dq   *Deque[Task]
	rng  *rand.Rand

	own, injected, stolen, empty, aborted, parks atomic.Int64
}

// New starts a pool.
func New(cfg Config) *Pool {
	if cfg.Workers < 1 {
		cfg.Workers = runtime.GOMAXPROCS(0)
	}
	if cfg.LogSize == 0 {
		cfg.LogSize = 6
	}
	p := &Pool{}
	p.cond = sync.NewCond(&p.mu)
	for i := range cfg.Workers {
		p.workers = append(p.workers, &Worker{
			pool: p, id: i,
			dq:  NewDeque[Task](cfg.LogSize),
			rng: victims(cfg.Seed, i),
		})
	}
	p.wg.Add(len(p.workers))
	for _, w := range p.workers {
		go w.loop()
	}
	return p
}

// victims is the random source that worker id chooses its victims with.
func victims(seed uint64, id int) *rand.Rand { return rand.New(rand.NewPCG(seed, uint64(id))) }

// Workers is the number of workers.
func (p *Pool) Workers() int { return len(p.workers) }

// Do runs fn on the pool and waits for it. If fn panics, so does Do.
func (p *Pool) Do(fn func(*Worker)) {
	if p.closed.Load() {
		panic("sched: Do on a closed pool")
	}
	t := &Task{fn: fn, fin: make(chan struct{})}
	p.inject.mu.Lock()
	p.inject.q = append(p.inject.q, t)
	p.inject.n.Store(int64(len(p.inject.q)))
	p.inject.mu.Unlock()
	p.wake()
	<-t.fin
	if t.panicked {
		panic(t.failure)
	}
}

// Stats returns what each worker has done so far.
func (p *Pool) Stats() []WorkerStats {
	out := make([]WorkerStats, len(p.workers))
	for i, w := range p.workers {
		out[i] = WorkerStats{w.own.Load(), w.injected.Load(), w.stolen.Load(), w.empty.Load(), w.aborted.Load(), w.parks.Load()}
	}
	return out
}

// Close stops the workers, once each has finished the task it is in, and adds
// what they did to the metrics. Tasks not yet started are dropped, so call it
// after the Do calls have returned.
func (p *Pool) Close() {
	if p.closed.Swap(true) {
		return
	}
	p.mu.Lock()
	p.cond.Broadcast()
	p.mu.Unlock()
	p.wg.Wait()
	for _, s := range p.Stats() {
		tasks.Add(float64(s.Own), "own")
		tasks.Add(float64(s.Injected), "shared")
		tasks.Add(float64(s.Stolen), "stolen")
		steals.Add(float64(s.Stolen), "stolen")
		steals.Add(float64(s.Empty), "empty")
		steals.Add(float64(s.Aborted), "aborted")
		parks.Add(float64(s.Parks))
	}
}

func (p *Pool) takeInjected() *Task {
	if p.inject.n.Load() == 0 {
		return nil
	}
	p.inject.mu.Lock()
	defer p.inject.mu.Unlock()
	if len(p.inject.q) == 0 {
		return nil
	}
	t := p.inject.q[0]
	p.inject.q = p.inject.q[1:]
	p.inject.n.Store(int64(len(p.inject.q)))
	return t
}

// ANCHOR: sleep

// wake rouses a sleeping worker, if there is one. Whoever calls it has just
// made a task visible; a worker about to sleep looks for tasks after it has
// been counted as sleeping (see park), so one of the two sees the other.
func (p *Pool) wake() {
	if p.sleeping.Load() > 0 {
		p.mu.Lock()
		p.cond.Signal()
		p.mu.Unlock()
	}
}

// park sleeps until woken. It returns false when the pool is closed.
func (w *Worker) park() bool {
	p := w.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sleeping.Add(1)
	defer p.sleeping.Add(-1)
	if p.closed.Load() {
		return false
	}
	if p.anyWork() { // a task came while this worker was looking elsewhere
		return true
	}
	w.parks.Add(1)
	p.cond.Wait()
	return !p.closed.Load()
}

// ANCHOR_END: sleep

func (p *Pool) anyWork() bool {
	if p.inject.n.Load() > 0 {
		return true
	}
	for _, w := range p.workers {
		if w.dq.Len() > 0 {
			return true
		}
	}
	return false
}

func (w *Worker) loop() {
	defer w.pool.wg.Done()
	for {
		if t := w.find(); t != nil {
			w.run(t)
		} else if !w.park() {
			return
		}
	}
}

// ID is the worker's place in the pool, from zero.
func (w *Worker) ID() int { return w.id }

// find looks for a task: first in the worker's own deque, where the newest is,
// whose data is likely still in its cache; then in the shared queue; then in
// the others' deques, taking the oldest, which is likely the biggest.
func (w *Worker) find() *Task {
	if t := w.dq.Pop(); t != nil {
		w.own.Add(1)
		return t
	}
	if t := w.pool.takeInjected(); t != nil {
		w.injected.Add(1)
		return t
	}
	return w.steal()
}

// ANCHOR: steal

// steal tries each other worker's deque, starting from a random one. A steal
// that loses a race is tried again on the same deque, for losing means that
// someone else took an item, so that it may hold more.
func (w *Worker) steal() *Task {
	n := len(w.pool.workers)
	start := w.rng.IntN(n)
	for i := range n {
		v := (start + i) % n
		if v == w.id {
			continue
		}
		for {
			t, res := w.pool.workers[v].dq.Steal()
			switch res {
			case Stolen:
				w.stolen.Add(1)
				return t
			case Abort:
				w.aborted.Add(1)
				continue
			}
			w.empty.Add(1)
			break
		}
	}
	return nil
}

// ANCHOR_END: steal

func (w *Worker) run(t *Task) {
	defer func() {
		if r := recover(); r != nil {
			t.panicked, t.failure = true, r
		}
		t.done.Store(true)
		if t.fin != nil {
			close(t.fin)
		}
	}()
	t.fn(w)
}

// Fork makes fn a task that any worker may run, and returns it to join. It
// goes on the bottom of this worker's deque, so that if no one steals it, Join
// will run it here at once, as a call, for the price of a push and a pop.
func (w *Worker) Fork(fn func(*Worker)) *Task {
	t := &Task{fn: fn}
	w.dq.Push(t)
	w.pool.wake()
	return t
}

// Join waits for a task that this worker forked. While it waits it runs other
// tasks, so a worker is never idle with work to find. If the task panicked,
// Join panics with the same value.
func (w *Worker) Join(t *Task) {
	for !t.done.Load() {
		if x := w.find(); x != nil {
			w.run(x)
		} else {
			runtime.Gosched()
		}
	}
	if t.panicked {
		panic(t.failure)
	}
}

// ANCHOR: for

// For calls body on [lo, hi) cut into pieces of at most grain indexes, by
// halving: it forks the right half, does the left, and joins. A piece that is
// stolen is a large one, and the thief splits it again, so the number of
// steals is about the number of workers, not the number of pieces.
func (w *Worker) For(lo, hi, grain int, body func(w *Worker, lo, hi int)) {
	grain = max(grain, 1)
	if hi-lo <= grain {
		if lo < hi {
			body(w, lo, hi)
		}
		return
	}
	mid := lo + (hi-lo)/2
	right := w.Fork(func(w *Worker) { w.For(mid, hi, grain, body) })
	w.For(lo, mid, grain, body)
	w.Join(right)
}

// ANCHOR_END: for
