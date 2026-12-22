# Capstone: transactions without a central clock

> **Patterns:** [copies](patterns.md#keep-copies-that-agree), [2PC](patterns.md#commit-across-shards), [isolation](patterns.md#isolate-concurrent-transactions), [partitioning](patterns.md#split-data-across-nodes), [safe retry](patterns.md#a-retry-must-not-apply-twice)

[Distributed SQL](distributed_sql.md) orders its transactions by asking a
replicated **oracle** for the next timestamp. That is simple and correct, and
every transaction in the cluster must go through the oracle's one group. Google's
Spanner (2012) does without it. Each machine reads its own clock, and the clock
says how wrong it may be. `spanner` is the design of that paper in a few
hundred lines: transactions across [Raft](raft.md) groups whose order agrees
with real time, and reads of the past that need no lock.

The property is **external consistency**: if a transaction finishes before
another begins, the first has the smaller timestamp, and so the second cannot
miss it. It is linearizability for transactions, and with a central oracle it
comes free. Without one, it has to be built from the clock.

## Architecture

```text
 client (coordinates its own transactions, has its own clock)
    │
    ├──► group g1 ─┐   each group: a Raft group whose state machine holds
    ├──► group g2  ├─  every version of every key, the locks, and what is
    └──► group g3 ─┘   known of each transaction
```

| Piece | What it does here | Background |
|---|---|---|
| `TrueTime` | an interval that holds the real time, and waiting until a time is certainly past | below |
| `Machine` | a deterministic state machine: versions, locks, transactions | [Raft](raft.md) |
| `DB` | routes keys to groups, coordinates a transaction, reads the past | [Consistent hashing](consistent_hashing.md) |
| `group` | runs the Raft groups | [Raft key-value store](capstone.md) |

## Run it

From `capstone/`:

```sh
go test -race ./spanner
go test ./spanner -run 'CommitWait|Beyond' -v   # what commit wait is for, and what it assumes
```

```go
db := spanner.Open(hosts, []string{"g1", "g2", "g3"}, spanner.TrueTime{Epsilon: 5 * time.Millisecond}, spanner.Options{})

ts, err := db.Update(ctx, func(tx *spanner.Txn) error {
    a, _, err := tx.Get("alice")
    if err != nil { return err }
    tx.Set("alice", debit(a))
    tx.Set("bob", []byte("..."))        // on another group: this commits by 2PC
    return nil
})                                       // ts: the commit timestamp

snap := db.ReadOnly(ctx)                 // no locks, any replica
v, ok, err := snap.Get("alice")
```

## TrueTime

A clock that returns one number hides its error. A `TrueTime` returns an
interval `[earliest, latest]` and promises that the real time is inside it:

- A timestamp above `latest` has **certainly not happened yet**.
- A timestamp below `earliest` has **certainly passed**.

Google keeps the interval a few milliseconds wide with GPS receivers and atomic
clocks in each data center. Here the clock is whatever the process is given, and
the width, `Epsilon`, is the caller's promise: the clock is wrong by no more.

```go
{{#include ../capstone/spanner/truetime.go:wait}}
```

## Timestamps, and commit wait

Each group's state machine is **deterministic**, so every replica holds the
same. That includes timestamps, which are not read from a clock inside it: a
command carries the clock's `latest` as a *floor*, and the machine gives
`max(floor, last + 1)`, where *last* is the last timestamp it has given. So the
timestamps a group gives only grow, whatever the clock of the client that asked,
and whichever replica is the leader.

A transaction that reads or writes several groups commits like this. Every
group where it holds a lock takes part, written or not: it may have been wounded
there since it read, and then what it writes elsewhere rests on a stale value.

1. **Acquire.** Each group takes the exclusive locks that the writes need, and
   says whether the transaction is still alive there.
2. **Prepare.** Each group but the coordinator promises to commit, at a
   timestamp *p* above everything it has given. It cannot now be wounded and
   holds its locks until told what happened.
3. **Decide.** The coordinator, one of the groups written, records the
   decision, in its Raft log, with timestamp *s* above the clock's latest
   reading, above every *p*, and above everything it has given.
4. **Commit wait.** The client waits until *s* is certainly past.
5. **Apply.** Every group writes its versions at *s*, if it has any, and lets go
   of the locks.

A transaction that only read needs steps 1 and 5 alone: if every group still
holds its locks, they were all held at once.

```go
{{#include ../capstone/spanner/machine.go:decide}}
```

```go
{{#include ../capstone/spanner/client.go:commit}}
```

The wait is why step 3's rule is enough. Say transaction T1 is reported
committed at real time *t*. It waited until *s₁* was certainly past, so *t* >
*s₁*. A transaction T2 that begins after that takes its timestamp from `latest`,
which is at least the real time, so above *t*, so above *s₁*. T2 is ordered
after T1, as it should be, and a reader at T2's timestamp sees what T1 wrote.
The wait lasts about twice `Epsilon`, once for each side of the interval, and
this is what the paper says is the price of having no oracle.

## Locks and wound-wait

A read takes a shared lock, and a write an exclusive lock, held to the end
(strict two-phase locking). Two transactions that take the same two locks in
opposite orders deadlock, so locks follow **wound-wait**. Each transaction has a
rank, the clock's latest reading when it began, kept when it is aborted and tries
again. When a transaction wants a lock held by another:

- If it is **older**, it **wounds** the holder: the holder is aborted and its
  locks go. A holder that is already prepared cannot be wounded, since it has
  promised, and the older one waits.
- If it is **younger**, it **waits**.

The oldest transaction therefore never waits for a younger, and no cycle of
waiting can form: a wait is on an older transaction, or on a prepared one, and
a prepared one waits for nothing. A transaction that is aborted retries at its
old rank and, growing relatively older, in the end wins.

```go
{{#include ../capstone/spanner/machine.go:contend}}
```

Locks are in the replicated state, so wounding is a decision all replicas make
the same.

## When the coordinator dies

The client is the coordinator, and a client can die. If it dies after the
decision to commit is logged in the coordinator group, but before the groups
have applied it, the groups hold their locks. If it dies after they prepared and
before the decision, they hold their locks too, and nothing yet says what is to
become of them.

Whoever waits for such a lock longer than `LockTimeout` settles it. A holder
that is not prepared is wounded, whatever its age: it is slow or dead, and
aborting a transaction that has not promised is always safe. A holder that is
prepared is **resolved**: the waiter asks its coordinator group to *decide*.
If it had logged the decision to commit, that is the answer, and the waiter
waits out the commit wait and applies it everywhere. If not, the group now
**logs a decision to abort**, and the answer is abort. A coordinator that was
only slow, and sends its commit afterwards, finds the commit refused. The two
cannot disagree, because the answer is one entry in one Raft log.

## Reads of the past

A read-only transaction takes no locks. It picks a timestamp, `latest` at its
start, and reads the newest version at or below it, from **any replica**. That
replica may be a follower that is behind, and must still answer correctly, so
each keeps a **safe time**: the timestamp up to which it knows everything that
will ever happen.

- Nothing will ever be given at or below the last timestamp given, so the safe
  time is no more than that.
- A prepared transaction may still commit at *p* or later, so the safe time is
  below the lowest *p* of those pending.

A read above the safe time is not answered. If a prepared transaction is the
reason, it waits for it, and after `LockTimeout` resolves it as above. If the
group has simply been idle, the reader asks the group to **advance**, a log
entry that raises its last timestamp to the reader's, and promises that nothing
below it will be given. Spanner's leaders do this on a timer.

```go
{{#include ../capstone/spanner/machine.go:readat}}
```

Because the timestamp is chosen once, a read of many keys across groups sees one
moment, and a transaction that moves money between them never appears half done.

## What the tests show

- **Snapshot sums.** Nine accounts on three groups, six goroutines moving money
  between random pairs, two readers adding up everything at one timestamp each,
  over and over. Every sum is the same.
- **External consistency.** Two clients, whose clocks are as far apart as
  `Epsilon` permits in opposite directions, take turns. One writes; when it
  returns, the other reads, and must see it, and the next commit must have a
  later timestamp.
- **Without commit wait it fails, and without a good clock.** With commit wait
  turned off, a reader whose clock is behind reads the past. A clock four times
  as wrong as promised does the same with commit wait on. The guarantee is the
  clock's promise, no more.
- **Coordinator death, both ways.** One test kills the coordinator after the
  decision and shows that the next reader finds the writes. Another kills it
  before, and shows that the next reader finds nothing and that the late commit
  is refused.
- **Wound-wait.** The older wounds the younger; the younger waits for the older;
  six clients taking two locks in opposite orders, with a lock timeout of a
  minute so that only wound-wait can end a deadlock, all finish.
- **A wounded reader.** A transaction wounded in a group it only read commits
  nothing, whether it writes elsewhere or only reads. It once did both.
- **A node lost and returned**, after the others have taken snapshots, holds the
  same versions as they do.
- **Linearizability per key**, with the [lab's](correctness_lab.md) checker, on
  histories of writes, snapshot reads and locked reads from clients with skewed
  clocks.
- **The state machine alone**, on thousands of random commands: two replicas,
  one restored from a snapshot every 250 commands, give the same reply to each
  and the locks always agree with the transactions that hold them. That test
  found a real bug, in which a lock freed by wounding its last holder was granted
  from a copy that no longer was in the table.
- **The tests can fail.** Skipping the safe time's rule for prepared
  transactions, committing below a participant's prepare timestamp, never
  wounding, and giving a prepare the clock's floor without the last timestamp
  each fail some of them.

## Assumptions and choices

**What it assumes**

- The clock is within `Epsilon` of the real time at every client, always.
- Each Raft group has a leader and a majority most of the time. A group
  without a majority is unavailable, and transactions that need it wait.
- The hosts are in one process. The replicas talk over HTTP as usual, but the
  client calls `Execute` on each host in turn to find the leader, as an RPC
  stub would.

**Beyond the basic algorithm**

- Coordinator recovery by resolving, which the paper leaves to the leader of the
  coordinator group.
- Metrics: commit wait, wounds, resolutions, snapshot reads, transactions by
  outcome (see [telemetry](telemetry.md)).

**Choices made**

- **Locks are replicated.** Spanner keeps them in the leader's memory, and
  loses them on a change of leader, which aborts transactions that were not
  prepared. Here every lock is a log entry, which costs a Raft round for each
  read in a read-write transaction, and makes failover simple: a new leader
  already has them.
- **Timestamps are decided inside the machine**, from a floor, in place of
  leader leases that keep two leaders from giving the same timestamp. A machine
  that applies the same log gives the same timestamps; no lease is needed.
- **The client coordinates**, so a coordinator's death is an ordinary event that
  the tests cause, and the decision is in the group, not in the client.
- **Point reads only.** No range scans, so no phantoms to guard.

## Limitations

Old versions and finished transactions are never removed. A group cannot be
split or moved: `distsql` can, and the two could be joined. There is no SQL on
top. The cost of commit wait and of replicated locks is not measured here, as
the machine is shared. A client whose clock lies about `Epsilon` breaks
external consistency, which the tests show, and nothing detects it. And as with
every other capstone there is no authentication.

The source is in
[`capstone/spanner`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/spanner).
