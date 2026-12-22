# Capstone: transactions agreed before they run

> **Patterns:** [copies](patterns.md#keep-copies-that-agree), [safe retry](patterns.md#a-retry-must-not-apply-twice)

[Spanner](spanner.md) runs a transaction first and agrees afterwards: it takes
locks, asks every shard to prepare, and commits by a vote, which costs messages
and holds locks while they are in flight. Calvin (Thomson, Diamond, Weng, Ren,
Shao and Abadi, 2012) turns that round. It **agrees on the order of the
transactions first**, and then runs them in that order. If the order is fixed,
and each transaction does the same thing whenever it runs, then the machines
that run them cannot disagree, and have nothing to vote on. `calvin` is the
design of that paper: a replicated log, a lock manager that follows it, and
partitions that pass each other the values they read.

## Run it

From `capstone/`:

```sh
go test -race ./calvin
go run ./cmd/calvin
```

```go
c, _ := calvin.New(calvin.Config{Replicas: 3, Partitions: 4, Procs: procs})

t, _ := c.Submit(0, calvin.Txn{
	ID: "t1", Proc: "transfer", Args: []byte("300"),
	Writes: []string{"alice", "bob"}, // every key it may touch, said in advance
})
res, _ := c.Wait(t, 1000)             // steps of simulated time, not seconds

c.Crash(2)                            // loses all its data
c.Recover(2)                          // runs the log again
```

## Architecture

```text
 clients ──► sequencer of replica 0 ─┐
 clients ──► sequencer of replica 1 ─┼─► the log: one Raft group, batches in order
 clients ──► sequencer of replica 2 ─┘          │
                                                ▼  every replica reads the whole log
   replica:  partition 0     partition 1     partition 2
             lock table      lock table      lock table      each takes the transactions
             data            data            data            that have a key of its own
                 └── values read ──┴── values read ──┘      sent between partitions of
                                                              one replica only
```

| Layer | What it does here | Background |
|---|---|---|
| Sequencer | collects the transactions its clients send for an epoch, and puts them in the log as one batch | below |
| Log | a [Raft](raft.md) group over the replicas; its order is the order of the database | [Raft](raft.md) |
| Scheduler | at each partition, asks for the locks of the transactions in log order, and starts a transaction when it has them | below |
| Storage | a map; a transaction is run by the partitions that write | below |

## The log is the agreement

A transaction goes to the sequencer of any replica. Every `Epoch` steps a
sequencer takes what it has collected and puts it in the log as a **batch**,
through the leader of the Raft group. One Raft round orders as many transactions
as arrived in the epoch, which is why a database of this kind can sustain far
more transactions than it can sustain Raft rounds. The epoch is a trade, and the
run below puts numbers to it.

A replica takes its batches from the log in order, drops any transaction whose
ID it has seen, and gives the others to its partitions, in order, each a
number: its place in the order.

```go
{{#include ../capstone/calvin/cluster.go:apply}}
```

This is the only place where the order is decided. Dropping a repeated ID is what
makes a retry safe: a client that is not sure its transaction was ordered may send it
again to any replica, and it will run once. A sequencer keeps a batch until it
sees it in the log, and proposes it again if that takes long, so a batch lost
with a leader is not lost.

## Locks in the order of the log

A transaction has to say, before it runs, every key it may read and every key it
may write. That is the price of the design, and it is what lets the scheduler
act before anything runs. A partition looks at the keys it owns, and asks for
all of the locks of one transaction at once, before it asks for those of the
next.

```go
{{#include ../capstone/calvin/locks.go:acquire}}
```

A lock manager that grants the first to ask makes an order that depends on
timing. This one is asked in the order of the log, and queues in the order it is
asked, so a lock goes to transactions in the order of the log, however the
messages fell. Two transactions that share a key run in log order, and those
that share none run side by side. There is no deadlock, because every
partition asks for the locks of the earlier transaction first, so no
transaction waits for a later one. Reads take shared locks and writes exclusive
ones.

## Several partitions, and nothing to vote on

A transaction that has keys on several partitions is run by those that **write**
(the active ones). When a partition holds all its locks, it reads its own keys
and sends the values to the active partitions. An active partition that has
received from all the others has every value the transaction declared, and runs
the procedure. It keeps only the writes of its own keys, since the others do the
same on theirs. A partition that only reads sends its values and lets go of its
locks at once.

```go
{{#include ../capstone/calvin/partition.go:advance}}
```

Everyone runs the same procedure on the same values, so all reach the same end,
commit or abort. A procedure that finds the balance short, say, aborts at every
partition, and no one has to be told. That is why there is no two-phase commit:
the vote is held in advance, by the log and by the procedure being deterministic.
A lock is held from when a transaction's turn comes until the values have gone
round once, and not for a round of prepare and a round of commit.

A procedure must be deterministic: no clock, no random numbers, and no walking a
map. It may read only the keys it declared, and one that reads or writes another
aborts with `ErrUndeclared`. What it reads is a copy of its own: changing those
bytes changes nothing, and only `Put` writes. The tests check that a procedure that panics aborts
too, and that its writes are not kept.

## When the keys depend on the data

Some transactions cannot name their keys until they have read something: "move
one from the account that `ptr` points to". Calvin runs these in two steps
(optimistic lock location prediction). A plain read of `ptr` makes a **plan**
that declares the keys. The transaction goes in the log with the plan, and its
procedure first checks that `ptr` is still what the plan assumed. If it is not,
it returns `ErrRestart`, which aborts it, the same at every replica, and the
client plans again.

```go
plan := func(read func(string) ([]byte, bool)) calvin.Txn {
	ptr, _ := read("ptr")
	return calvin.Txn{Args: ptr, Reads: []string{"ptr"}, Writes: []string{"acct" + string(ptr)}}
}
res, plans, err := c.Planned(0, "id", "follow", plan, 4, 1000)
```

A plan that keeps going stale gives up after a number of tries, as it would if
`ptr` were being changed faster than a transaction can be ordered.

## Recovery is replay

Because the log fixes the order and procedures are deterministic, a replica
needs nothing but the log to be rebuilt. `Crash` takes away everything in a
replica's memory, and keeps only its copy of the Raft log, as a disk would.
`Recover` starts it empty, the log is brought up to date from the others, and the
transactions in it run again. It reaches the state of the others, and the
results it reports for the old transactions are the results that were reported
before, which the cluster checks and counts in `Divergences`.

## What the tests show

- **Serial equivalence.** For several seeds, delays, epochs and numbers of
  partitions, every replica ends with exactly the data that running its log
  one transaction at a time gives (`Serial`). The random transactions cross
  partitions, abort, and only read.
- **Reads see whole transfers.** A read of two accounts, ordered among
  transfers between them on two partitions, always sees the same total.
- **The order is the agreement.** Let odd replicas take each batch in the
  other order and the replicas differ, so that the test above could fail.
- **Crash and replay,** of a follower, and of the leader of the log while
  batches are on their way to it. A transaction that was only in a crashed
  sequencer's buffer is lost, and sent again with its ID it runs once.
- **Dropped messages.** A quarter of the Raft messages are lost.
- **Same seed, same run.** The whole cluster, network included, is a function
  of its seed.

## What it costs

`go run ./cmd/calvin` counts events in simulated steps. These are from one run
(600 transfers, four arriving each step, three replicas, four partitions,
messages that take one to three steps):

| epoch | batches | log messages for each transaction | latency, in steps |
|---|---|---|---|
| 1 | 451 | 5.35 | 5.6 |
| 5 | 94 | 1.45 | 8.3 |
| 20 | 27 | 0.69 | 15.9 |
| 80 | 9 | 0.60 | 45.3 |

A longer epoch makes the cost of agreement almost vanish, as each Raft round
orders more, and the transaction waits for the epoch to end. The floor is the
heartbeats.

Transactions that cross partitions cost values sent between partitions, and
nothing for deciding. With all of the transfers crossing, each sent six values
(two for each of the three replicas), and waited for a lock more often, since a
lock is held until the values arrive. With one account in nine of ten of the
transfers, over a thousand more of them waited, and the mean latency rose by about
two steps while the worst stayed the same: waiting in the lock queue is
waiting for a transfer that is only one exchange of values long.

The numbers are of events, and not of time, as the machine is shared. A run
that must be believed as a timing should be done on a quiet machine.

## Choices and limits

- **One log, one Raft group.** The paper replicates each batch among the
  sequencers with Paxos, or asynchronously, and gives each sequencer's batch its
  place by epoch and sequencer. Here the Raft leader orders them, which is
  simpler and ties the order to one leader at a time, at the cost of that leader
  seeing every batch.
- **In one process.** The network is a queue with delays and drops, and the
  clock a counter. A replica crashes as a whole; a single partition that fails
  would stall its replica, and nothing here replaces it.
- **No checkpoints.** Recovery runs the whole log. The paper takes checkpoints
  while the system runs (a copy-on-write snapshot at a point in the order), so
  that recovery starts from one.
- **No disk.** Storage is a map; the paper's storage layer can be any store
  with get and put.
- **Keys are declared whole.** There are no range reads, so no phantom to
  guard; a scan needs a plan of the keys it found, and can go stale.
- **Execution is instant.** A procedure takes no time in the simulation, so a
  transaction on one partition never holds a lock past the step it ran, and
  only the exchange of values makes others wait.
- **Reads that see the past.** `Get` reads whatever a replica holds now, with no
  lock, for planning and for looking; it is no snapshot.

The source is in
[`capstone/calvin`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/calvin).
