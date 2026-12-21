# Capstone: transactional memory

> **Patterns:** none from [the list](patterns.md)

Locks make a program correct by hand. To move money between two accounts, a
program must take both locks, and in the same order as every other part of the
program that takes both, or two transfers in opposite directions wait for each
other for ever. A function that is right alone, `withdraw` and `deposit`, is
wrong when called one after the other, since another thread sees the money in
neither account. And two correct pieces cannot be joined into a third without
reading how each locks.

**Transactional memory** takes the locks away from the caller. Code reads and
writes shared variables inside a transaction, and the transaction takes effect
all at once or not at all. Two transactions never see each other's half-done
work, and a transaction can be built out of others.

`stm` has the variable, `Var`, and the transaction, `Atomically`, with `Retry`
and `OrElse` to wait and to choose, and a bounded `Queue` built from them.

## Run it

From `capstone/`:

```sh
go test -race ./stm
go run ./cmd/stm
```

```go
from, to := stm.NewVar(100), stm.NewVar(0)

moved := stm.Atomically(func(tx *stm.Tx) bool {
	f := from.Load(tx)
	if f < 30 {
		return false
	}
	from.Store(tx, f-30)
	to.Store(tx, to.Load(tx)+30)
	return true
})
```

The function may run more than once, so it must change nothing but variables.
It does not lock; no other transaction can see `from` reduced and `to` not yet
raised.

## How it works

The design is TL2 (Dice, Shalev and Shavit, 2006). It is optimistic: a
transaction runs without taking anything, on its own copies, and finds out at
the end whether it could have. There is one **version clock**, a counter that
only rises. Each variable has a **version**: the number of the commit that last
wrote it, with a lock bit beside it. A transaction begins by reading the clock;
that number, `rv`, names the snapshot it will run against.

### Reading

```go
{{#include ../capstone/stm/stm.go:read}}
```

A read first looks in the transaction's own writes, so that it sees what it has
stored. Otherwise it reads the version, then the value, then the version again.
If the two versions differ or the lock bit is set, a commit was writing the
variable at that moment, and the value may be half of one state and half of
another. And if the version is greater than `rv`, the variable was written after
the snapshot. In either case the attempt **gives up now**, and starts again with
a new snapshot.

Giving up at the read, not at the end, is what the design is for. Suppose two
variables are kept equal, and a transaction reads the first, then a writer
commits both, then it reads the second. With no check at the read, it holds two
values that were never true together, and goes on: it may divide by their
difference, or follow a pointer that no longer points anywhere, and would only
be found wrong when it came to commit. With the check, the second read fails,
since the variable's version is newer than `rv`. A transaction never acts on a
state that did not exist. This is **opacity**, and it is why the function can be
ordinary code with no defence against a state that should not happen.

### Committing

```go
{{#include ../capstone/stm/commit.go:commit}}
```

A transaction that wrote nothing is done: each read was checked against the
snapshot, so what it saw was the state at `rv`. It touches no lock and not the
clock, which is why reading is cheap, and why many readers do not slow one
another.

One that wrote does four things:

1. **Lock the variables it wrote**, in the order of their numbers. The order
   is what keeps two commits that share variables from each holding what the
   other wants. A lock that is already held is not waited for: the commit gives
   up, and that is the whole of the deadlock story, since a commit never waits
   while it holds.
2. **Take a version** from the clock, by adding one.
3. **Check the reads**: each variable it read must still have a version no
   greater than `rv`, and must not be locked by another commit. If the clock
   moved by exactly one, it was this commit that moved it and no one has
   committed since the snapshot, so there is nothing to check.
4. **Write**, and release each lock by storing the new version, which is the
   moment the commit becomes visible to readers.

A variable that was only written, never read, is not checked: the transaction
did not depend on its old value. That is what lets two transactions that write
the same variable from nothing but their own inputs both commit.

### Waiting: `Retry`

A transaction that finds its condition false, a full queue to put into or an
empty one to take from, can call `Retry`.

```go
{{#include ../capstone/stm/commit.go:retry}}
```

It abandons the attempt, but unlike an abort it does not run again at once. It
goes to sleep until a variable that it read changes, which is exactly when its
answer could be different, and then runs again. The caller says nothing of
which variables, or of condition variables to signal: **what it read is what it
waits on**.

A lost wakeup is the danger, as in [the scheduler](work_stealing.md). The
sleeper lists itself with every variable it read **first**, and only then
looks at their versions again; a commit stamps the new versions **before** it
looks for sleepers. So a change either shows in the second look, and the
transaction does not sleep, or finds the sleeper listed, and wakes it. The
`stm_retry_waits_total` counter says which happened.

### Choosing: `OrElse`

```go
{{#include ../capstone/stm/commit.go:orelse}}
```

`OrElse(tx, a, b)` runs `a`. If `a` calls `Retry`, what `a` wrote is thrown
away, and `b` runs in its place. If `b` retries too, the whole transaction
does, and it sleeps on **everything either read**: it wakes when either could
have become ready.

This is what locks cannot do. Taking from the first of two queues that has
something, `OrElse(tx, q1.Take, q2.Take)`, is one line, and `Take` was written
without knowing it would be used so. With locks and condition variables, waiting
on either of two queues means rewriting both for the purpose.

## Checking it

The tests keep to what can go wrong, and for two of them show that the test
fails when the thing it tests is taken out:

- a bank, with workers moving money in opposite directions between the same
  accounts, and an auditor adding up every account inside one transaction while
  they work. The total must be the whole, every time,
- **opacity**: writers keep two variables equal, readers read one, give up the
  processor, read the other, and count each time they see them differ, inside
  the transaction, whether it would have committed or not. The count must be
  zero. `TestOpacityFailsWithoutReadChecks` takes the check out of `Load` and
  waits for the count to rise,
- **lost updates**: four goroutines add one to a counter. The total must be
  exact. `TestLostUpdatesWithoutCommitCheck` takes out step 3 of the commit, and
  shows the total fall short,
- a token passed back and forth between two sleeping transactions, three
  thousand times each way, which hangs if one wakeup is ever lost,
- `OrElse` throws away only the first branch's writes, keeps the writes made
  before it, and waits on both branches' reads,
- producers and consumers moving every item exactly once through two queues,
- linearizability, by the checker of [the lab](correctness_lab.md): three
  goroutines run transactions that add to two variables, swap them and read both,
  and every one of a hundred histories must fit a single copy of the pair in
  which each transaction is one step. A snapshot that saw half of a transaction
  is rejected, which the last test shows on a history written by hand.

## What it does

`go run ./cmd/stm` makes the bank's workers move money at random, with the
auditor running beside them, and then runs the two-queue pipeline.

```text
bank: 8 accounts, 4 workers: 5458 transfers made, 1551 refused for lack of funds
  total 800 at the end, from 800 at the start; 570 audits ran beside the transfers, 0 saw another total
  5458 writing commits; attempts thrown away: 1349 at a read, 439 at the locks, 334 at the check
pipeline: 4 producers, 2 consumers, two queues of 4: 8000 items taken, sum 31996000 (should be 31996000)
  3812 sleeps on Retry, and 603 Retry calls that found at once that something had changed
```

The audits are the point: 570 transactions each read all eight accounts while
transfers were committing, and not one saw a total other than 800. The work the
design wastes is in the third line: about one attempt in four was thrown away
and run again. That is the price of optimism, and it rises with contention:
eight accounts and four workers is a lot of contention. With locks, the cost
would be waiting instead, and a program to get right. The counts are of events,
so they vary from run to run and with the machine's load, and not in what they
mean.

## What it leaves out

- **Starvation.** A long transaction that reads much and is overtaken by short
  ones that write it may be thrown away again and again. The pause between
  attempts grows, but there is no promise. Real systems add a way for a
  transaction that has failed often to go on alone.
- **Effects outside variables.** A transaction that prints, sends or writes a
  file does it once for each attempt. Nothing stops it, nothing warns.
- **Nesting.** A transaction inside `Atomically` inside another is a separate
  transaction, not a part of the outer one, and it commits alone. There is
  also no `Tx` check: using one after its function has returned is a bug that
  nothing catches.
- **One global clock.** Every writing commit adds to the same counter, which is
  the bottleneck on a machine with many cores. TL2's own paper and later ones
  have ways to loosen it.
- **A long list of readers on a hot variable.** Each commit wakes all the
  sleepers on a variable, and most of them go back to sleep, which is
  wasteful where the wait is for a particular value.
- **No hardware help.** Processors with transactional instructions run the
  same idea with the cache doing the tracking. This one is all software, so a
  read costs a map entry.
- **Opacity is for the variables only.** It says nothing about a pointer that a
  transaction takes out of a variable and uses outside, after it commits: what
  it points to is the caller's to keep still.
