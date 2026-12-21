# Capstone: consensus with no leader

> **Patterns:** [copies](patterns.md#keep-copies-that-agree)

[Raft](raft.md) and [Multi-Paxos](paxos.md) put every command through one
leader. That makes the order easy, and has a price: the leader does more work
than the others, a client far from it pays for the distance, and when it stops
nothing happens until another is chosen. Egalitarian Paxos (Moraru, Andersen
and Kaminsky, 2013) has no leader. Any replica orders any command, and a command
that does not interfere with others is committed after one round trip to a
quorum. `epaxos` builds it: the two paths, recovery, and execution.

## Run it

From `capstone/`:

```sh
go test -race ./epaxos
go run ./cmd/epaxos
```

```go
c, _ := epaxos.New(epaxos.Config{Replicas: 5, MaxDelay: 3})

t, _ := c.Submit(2, epaxos.Command{Op: epaxos.Append, Key: "x", Value: "a"})
c.Settle(1000)                 // steps of simulated time, not seconds
fmt.Println(t.Done(), t.CommitLatency())

c.Crash(2)                     // keeps its log, loses the rest
c.Recover(2)                   // runs the log again
err := c.Check()               // did any two replicas disagree?
```

## Order only what interferes

A replicated log orders every command against every other. Most need no order:
two writes to different keys give the same result either way. EPaxos agrees, for
each command, on **which others it comes after**, and on nothing more.

Each replica has a row of **instances**, one for each command it leads. Two
commands interfere if they have the same key. The **dependencies** of a command
are one number for each row: it comes after every command on its key in that row
up to that slot. With them goes a **sequence number**, higher than that of every
command on the key that the replica has seen.

```text
 row 0:  0.0 set x   0.1 set y   0.2 set x
 row 1:  1.0 set x   1.1 set z                   1.0 depends on 0.0: deps (0, -1, -1)
 row 2:  2.0 set y                               2.0 depends on 0.1: deps (1, -1, -1)
```

## Two paths

The replica that takes a command, its **leader** for that one instance, writes
down the dependencies it knows and sends **PreAccept** to the others. Each adds
the interfering commands that it has seen and the leader did not, and replies.

* **Fast path.** If enough replies are exactly what the leader proposed, and the
  commands depended on are committed, the command is committed: one round trip.
  With 2F+1 replicas, F of which may stop, the quorum is F + ⌊(F+1)/2⌋,
  counting the leader: 2 of 3, 3 of 5, 5 of 7.
* **Slow path.** If not, the leader takes the union of the dependencies from a
  majority, and makes it stick with a round of ordinary [Paxos](paxos.md),
  **Accept**: two round trips.

```go
{{#include ../capstone/epaxos/replica.go:fast}}
```

Either way any two interfering commands are ordered: their quorums share a
replica, which saw one of them first and said so in its reply to the other.

## Recovery

A replica that waits too long for a command takes it over with a higher ballot,
and asks a majority what they hold. If any has it committed, or accepted by
Paxos, that is the answer. The difficulty is a command that may have been
committed on the fast path by a leader that stopped before telling anyone.

This package has each replica remember one fact with a pre-accepted command:
whether what it holds is **exactly what the leader proposed**. Only such a copy
can have counted toward the fast path, so there is only one value that may have
been committed. Then:

1. If the leader itself answers and has not committed, it never will on the fast
   path, because it has now promised the higher ballot.
2. Count the replicas that answered without that value. If those left are too
   few to have made a fast quorum, nothing was committed.

   ```go
   {{#include ../capstone/epaxos/replica.go:fastq}}
   ```

3. In both cases the command starts again: pre-accept it at the new ballot,
   and take the slow path.
4. Otherwise the value may have been committed, and it may not. **TryPreAccept**
   asks the other replicas to take it. One that holds an interfering command
   unordered with it refuses. If a majority holds the value, Paxos accepts it.
   If the command in the way is already committed, the fast path cannot have
   happened. If it is not, it has a timeout of its own, and the recovery is run
   again once it is decided.

If nobody in the majority has ever heard of the command, the slot gets a
**no-op**, so that whatever depends on the slot can run.

## Execution

Committing is not running. Commands that were sent at once may depend on each
other, so the graph of dependencies has cycles. Each replica finds its strongly
connected components, runs them with what they depend on first, and inside one
component runs the commands in order of sequence number. The committed graph is
the same everywhere, so the order is too.

A command waits until **every** slot up to each of its dependencies is
committed, because until then the replica does not know which of those slots are
on its key. This is the price of writing dependencies as one number for each
row: a stalled command on one key can delay another key.

## What it costs

`go run ./cmd/epaxos`, 600 commands over 5 replicas, messages taking up to 3
steps:

| Commands on one key | Committed in one round | Steps to commit | Messages for each |
|---|---|---|---|
| 0% | 100% | 3.6 | 12.4 |
| 10% | 98% | 3.8 | 12.6 |
| 50% | 52% | 6.0 | 16.3 |
| 100% | 0% | 8.3 | 20.4 |

The protocol is at its best when commands rarely touch the same thing. When they
all do, it pays two round trips and more messages than a leader would, and its
execution order must still be computed from a graph.

## How it is checked

The tests run random commands while replicas crash and return, the network
splits, and messages are delayed and lost, in clusters of 3, 5 and 7. After each
step they check that no instance is committed two ways and that no two replicas
ran the commands on a key in different orders, and at the end that the replicas
hold the same data and that a command finished before another was sent ran
before it. A recovery that skips the check for conflicts is built in as a fault,
and a test requires some schedule to catch it: a check that cannot fail shows
nothing.

That is testing, not proof. EPaxos is known for being subtle: an error in the
paper's recovery was found years later (Sutra, 2019). The rule above differs
from the paper's, and has not been model checked or proved.

## What is left out

* The log is kept in memory and survives a simulated crash; there is no disk,
  and the network is simulated in one process.
* Nothing is ever removed from the log: no snapshots or compaction.
* A client that gets no answer is not retried, so there is no
  [deduplication](patterns.md#a-retry-must-not-apply-twice).
* Every read is a command, and reads interfere with reads.
* No change of membership.
