# Capstone: work-stealing scheduler

> **Patterns:** none from [the list](patterns.md)

A program that forks tasks needs something to say which core runs which. The
two plain answers each fail. Cut the work into equal parts in advance, and a
part that turns out dearer than the rest leaves every other core idle at the
end. Put all tasks in one queue that every core takes from, and the queue's
lock is the bottleneck, and each task is run far from the one that made it, with
none of its data in cache.

**Work stealing** (Blumofe and Leiserson, 1999) gives each worker its own
queue. A worker runs the tasks it forks itself, from its own queue, which costs
no one else anything. Only a worker that has run out looks at the others' queues
and **steals** a task. Work gets shared exactly when some worker has none, and
a busy worker is almost never disturbed.

`sched` has the queue, `Deque`, and the pool that uses it, with `Fork`, `Join`
and a parallel `For`.

## Run it

From `capstone/`:

```sh
go test -race ./sched
go run ./cmd/sched -n 20000 -workers 8
```

```go
p := sched.New(sched.Config{Workers: 4})
defer p.Close()

func fib(w *sched.Worker, n int) int {
	if n < 2 {
		return n
	}
	var a int
	t := w.Fork(func(w *sched.Worker) { a = fib(w, n-1) })
	b := fib(w, n-2)
	w.Join(t)
	return a + b
}

var got int
p.Do(func(w *sched.Worker) { got = fib(w, 30) })
```

## The deque

Each worker owns a double-ended queue of tasks. The owner **pushes and pops at
the bottom**, so that it runs the newest task first, which is the one most
likely to have its data in the cache. A thief **steals from the top**, the
oldest task, which in a computation that splits its work is the biggest, so a
steal brings back a lot of work for one trip.

The deque of Chase and Lev (2005) is two counters and a ring of slots. `top`
and `bottom` only ever rise, and an item's place in the ring is its counter
modulo the ring's length. Only the owner writes `bottom`; thieves move `top`,
and always by compare-and-swap. Nearly all the time the two ends are far apart
and the owner never touches `top` except to read it.

```go
{{#include ../capstone/sched/deque.go:steal}}
```

A thief reads the item first and claims it second, by swapping `top` from `t`
to `t+1`. If the swap fails, someone else moved `top` and the item that was read
is not the thief's, so it is dropped, and the thief reports `Abort`, which
unlike `Empty` says that the deque may still hold more. Reading before claiming
is safe because the ring is never fuller than its length: if the owner had
pushed far enough to write the slot again, `top` would already have moved past
`t`, and the swap would fail.

```go
{{#include ../capstone/sched/deque.go:pop}}
```

The owner's pop is the tricky one. It first **lowers `bottom`**, and only then
reads `top`. With two or more items left, no thief can be reaching for the one
at the bottom, and the pop is done with no swap. With exactly one, the owner and
a thief both want it, and they settle it the same way: whoever moves `top` from
`t` to `t+1` has it. The loser gets nothing, and the owner, if it lost, restores
`bottom`.

The order of the store to `bottom` and the load of `top` is the whole point. If
a thief could read the old `bottom` after the owner had read `top`, both would
think that the last item was theirs. C and C++ need a full fence there, which is
what Lê, Pop, Cohen and Zappa Nardelli (2013) worked out for weak memory. Go's
atomics are all sequentially consistent, so the two plain calls are enough.

When the ring is full the owner copies the live items into one twice as big
and swaps the pointer. A thief that is still reading the old ring reads items
that are still right, since the old ring is not changed and the garbage
collector keeps it as long as anyone holds it. (A C program must free it with
care; this is the one place where Go makes the algorithm easier.) A deque does
not shrink.

### Checking it

The tests keep to what can go wrong:

- a stress test, in which the owner pushes and pops while four thieves steal and
  the ring grows from two slots, and every item must be taken exactly once and
  each thief's items must come out in the order they were pushed,
- the last item, played out in one goroutine. The thief reads it and is
  interrupted, the owner pops it, the thief wakes and swaps. With the swap in
  the owner's pop the item goes to one of them; the test
  `TestWithoutTheSwapTheLastItemIsTakenTwice` takes the swap out and shows it
  go to both,
- linearizability, by the checker of [the lab](correctness_lab.md): the
  history of 200 small concurrent runs must fit a deque that has no
  concurrency, in which pop takes the bottom and steal the top.

## The pool

A pool starts a goroutine for each worker. A worker's loop is: find a task, run
it; if there is none anywhere, sleep.

Finding a task goes in this order: the worker's own deque; a shared queue; and
then the other workers' deques. The shared queue is there because `Do`, which
submits a task from outside the pool, is not a worker and so may not push on a
deque, which only its owner may do. The queue has a lock, and so does cost
something, but it is used once for each call of `Do`, not once for each task.

```go
{{#include ../capstone/sched/pool.go:steal}}
```

Stealing starts at a random worker, so that thieves do not all go for the same
victim, and goes round the others. The random source is seeded from
`Config.Seed` and the worker's number, so that two runs with one seed choose in
the same order (the interleaving still differs, so the results do not).

### Fork and join

`Fork` pushes a task on the bottom of the caller's deque and returns it. If no
one steals it, `Join` will pop it straight back and run it as if it had been
called, for the price of a push and a pop. This is why a program can fork
without counting the cost: a fork that is not stolen is nearly free. The
alternative, forking only when it is likely to be worth it, is a cut-off that
every parallel program must tune; here the steals do it, and only when a
worker is idle.

`Join` does not sleep. A worker that waits for a task keeps finding and running
others, which may well be the one it waits for, on top of its own deque, or one
that it must steal. A pool of as many workers as cores, and no more, is
therefore enough, and a deep recursion does not need a thread for each level,
as it would if waiting blocked.

```go
{{#include ../capstone/sched/pool.go:for}}
```

`For` cuts a range by halving: it forks the right half and does the left. A
thief takes the oldest task on the deque, which is the biggest piece, and
splits it again for itself. So a loop of twenty thousand items with sixteen to
a piece, run by eight workers, is not stolen piece by piece: the steals
number in the dozens (the table below).

### Sleeping without losing a wakeup

A worker that finds nothing must sleep, or an idle pool would burn every core,
and it must not sleep through a task that arrives at that moment. The two sides
agree like this:

```go
{{#include ../capstone/sched/pool.go:sleep}}
```

The worker is counted as sleeping **before** it looks once more for tasks, and
under the lock. A forker makes its task visible **before** it reads the count.
Either the forker sees the sleeper and signals it (and its lock blocks until the
sleeper is in `Wait`, so that the signal is not lost), or the sleeper's last
look sees the task. Both cannot miss. The test that sleeps the pool for ten
milliseconds between rounds, two hundred rounds, is there for this.

## What it does

A loop of 20000 items in which item *i* costs *i*/8 steps, so that the last
items are dearest. Cut in advance into equal numbers of items, the last
worker's part is much more than its share. The table shows each worker's
load as a multiple of an even share, so that 1.00 is perfect.

```text
loop: 20000 items, item i costing i/8 steps; the load is the work each worker did, as a multiple of an even share

 workers cut in advance  work stealing   stolen   parks
       1           1.00           1.00        0       1
       2           1.50           1.00        7       2
       4           1.75           1.02       31       4
       8           1.87           1.28       60      13
```

The cut-in-advance column is arithmetic and does not change. The other is
measured, and varies from run to run, and more on a machine with other work
on it. With eight workers on a machine with fewer free cores than that, some
workers were not running while the rest finished, and the number
(1.28 here) is worse than the pool's.

The second job is a tree of 20000 nodes with an uneven shape, one task for each
node, so that no division in advance could be even:

```text
tree: 20000 nodes, 27 deep, one task for each, forked by its parent

 workers    tasks      own   stolen    empty  aborted    parks
       1    20000    20000        0        0        0        1
       2    20000    19996        4        3        0        2
       4    20000    19975       25       90        0        4
       8    20000    19857      143      356       22        8
```

Of twenty thousand tasks, 143 moved between workers even with eight of them,
and the rest ran where they were forked. The theorem behind this: in a
computation in which each task joins only the tasks it forked, with *P*
workers and a longest chain of dependent work *T*<sub>∞</sub>, the number of
steals is expected to be of order *P*·*T*<sub>∞</sub>, no matter how much work
there is in all. A bigger tree costs no more steals, if it is no deeper.

The scheduler also counts what it did in `sched_tasks_total` (by where each
task was found), `sched_steal_attempts_total` (by what the attempt found) and
`sched_parks_total`, added when a pool is closed.

## What it leaves out

- **A task that blocks takes its worker with it.** `Join` helps, but a task that
  waits on a channel, a lock or a disk does not, and a pool of four workers with
  four blocked tasks is stopped. A pool for such tasks needs more workers than
  cores, or the runtime's help.
- **Child stealing.** `Fork` makes the child available and the parent goes on.
  Cilk does the reverse, running the child at once and leaving the parent's
  continuation to be stolen, which needs the compiler's help to capture the
  rest of the function. It is why Cilk's bounds on space are tighter: this pool
  may run ahead of the join and hold many tasks at once.
- **One task a steal.** Some schedulers take half a deque, which pays when tasks
  are small and many.
- **A task that is forked and never joined.** If it panics, no one hears of it;
  and `Close` drops tasks not yet run.
- **No shrinking** of a deque that once held a lot, no priorities, and no
  placement of tasks near the memory they use.
- **Idle workers that wait for the deque** do so with `runtime.Gosched` in
  `Join`, which gives the core away but is not a sleep. A worker that joins
  while all the others are busy spins politely until its task is done.
