# Capstone: distributed SQL

> **Patterns:** [copies](patterns.md#keep-copies-that-agree), [2PC](patterns.md#commit-across-shards), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [isolation](patterns.md#isolate-concurrent-transactions), [partitioning](patterns.md#split-data-across-nodes), [safe retry](patterns.md#a-retry-must-not-apply-twice)

The [SQL database](sql_database.md), spread over several
[Raft](capstone.md) groups. Each holds a part of the keys, and a transaction
that touches more than one is still all or nothing.

## Architecture

```text
 client ──► any node: parse, plan, coordinate the transaction
                │
                ├──► oracle group   hands out timestamps, keeps the shard map
                ├──► shard a ─┐
                ├──► shard b  ├─ each a Raft group holding versions and locks
                └──► shard c ─┘
```

| Piece | What it does here | Background |
|---|---|---|
| `sqldb` | the same lexer, parser and executor, over a different store | [SQL database](sql_database.md) |
| `group` | runs many Raft groups on each node | [Raft](raft.md) |
| `ring` | decides which shard holds a key at first | [Consistent hashing](consistent_hashing.md) |

The executor needs only to get, scan, set and delete keys, so it is written
against an interface with those operations. One node's transaction implements
it, and so does a cluster's.

## Run it

From `capstone/`, in three terminals:

```sh
go run ./cmd/distsql -id n1
go run ./cmd/distsql -id n2
go run ./cmd/distsql -id n3
```

A statement sent to `/sql` is a transaction by itself:

```sh
curl -d '{"sql":"CREATE TABLE accounts (id INT PRIMARY KEY, balance INT)"}' localhost:8401/sql
curl -d '{"sql":"INSERT INTO accounts VALUES (1, 100)"}' localhost:8402/sql
curl -d '{"sql":"INSERT INTO accounts VALUES (2, 100)"}' localhost:8403/sql
```

A longer one is opened on a node, and continued on the same node:

```sh
curl -X POST localhost:8401/tx                     # {"id":7}
curl -d '{"sql":"UPDATE accounts SET balance = 70 WHERE id = 1"}' localhost:8401/tx/7
curl -d '{"sql":"UPDATE accounts SET balance = 130 WHERE id = 2"}' localhost:8401/tx/7
curl -X POST localhost:8401/tx/7/commit
```

`409` means another transaction got there first and nothing was written. `504`
means the reply to the commit was lost, so it may or may not have happened.
[Numbering the request](#retrying-a-write) makes it safe to send again.

## Retrying a write

A client that gets `504`, or no reply at all, cannot tell whether its statement
was applied, and sending `INSERT INTO ...` again might apply it twice. So it may
name itself and number its requests:

```sh
curl -d '{"sql":"UPDATE accounts SET balance = 90 WHERE id = 1","client":"till-1","seq":7}' localhost:8401/sql
```

The name, the number and the reply are written as one more row of the same
transaction, so they are committed with the statement's writes or not at all,
and the row moves and survives like any other:

```go
{{#include ../capstone/distsql/once.go:once}}
```

Sent again, to any node, the request gets the reply it got the first time and
changes nothing. Two copies in flight at once both write the client's row, so
the first to commit wins and the other gets `409`; its retry finds the row. A
commit takes the same two fields, `POST /tx/7/commit`, and sent again after the
transaction is over answers `200` if that number committed. A client that ran
the whole transaction again under the same number has the new run discarded at
its commit.

A client keeps one numbered request in flight and raises the number for each new
one. An old number gets `410`, and a number used again for another statement
`422`. A statement that failed was not recorded, and runs again when sent again.

## Splitting and moving shards

At first each shard serves the stretches of the hash space that a consistent
hashing ring gives it. A shard listed under `spare` starts with none. While the
database is in use, a shard can hand half of its keys, or all of them, to
another:

```sh
curl -X POST localhost:8401/shards/a/split/d   # half of a's keys go to d
curl -X POST localhost:8401/shards/d/move/b    # everything d has goes to b
curl localhost:8401/shards                     # who serves what
```

The request answers `202` at once. The oracle group records the move, and its
leader carries it out: the source stops taking on transactions that touch what is
leaving, the ones already prepared are settled, the versions are copied, the
source lets go, the destination starts serving, and only then does the map
change.

```go
{{#include ../capstone/distsql/move.go:carry}}
```

The leader may die at any step, and the next one starts again from the top. So a
step can be asked for twice, or a copy of one can arrive long after the move is
over. Each shard remembers the number of the last move that changed it, and
ignores steps of that one or earlier:

```go
{{#include ../capstone/distsql/move.go:reshape}}
```

A node coordinating a transaction may have an old map. A shard it asks for one
key knows whether that key is still its own. A range of keys is harder, since
hashing may have put them anywhere, including on a shard the old map does not
mention. So a scan says which map it goes by, and a shard that has changed since
refuses it; the coordinator then fetches the new map and reads again. A
transaction that tried to lock a range by an old map aborts.

```go
{{#include ../capstone/distsql/move.go:takes}}
```

A shard's replicas can also be moved to other nodes, one
[membership change](raft.md) at a time:

```sh
curl -X POST localhost:8401/shards/a/add/n4      # n4 copies the log
curl -X POST localhost:8401/shards/a/promote/n4  # and gets a vote
curl -X POST localhost:8401/shards/a/remove/n1
```

## Reading a snapshot

A transaction takes a timestamp from the oracle when it begins and reads every
shard as of that moment, keeping its writes to itself until it commits. Before
answering, a shard's leader commits an empty log entry, which proves it has not
been replaced.

## Two-phase commit

```go
{{#include ../capstone/distsql/txn.go:commit}}
```

In the first phase each shard checks that nothing has changed under the
transaction, then holds what it needs so that committing cannot fail:

```go
{{#include ../capstone/distsql/shard.go:prepare}}
```

The textbook weakness of two-phase commit is a coordinator that dies between the
phases, leaving everyone waiting. Here the decision is not the coordinator's to
keep. It is an entry in the log of one shard, the **primary**, so anyone who
finds a lock can ask what happened, and abort a transaction that has been
undecided for too long. The primary's leader judges how long that is, on its own
monotonic clock, as the [lock service](lock_service.md#expiry-in-a-replicated-machine)
does:

```go
{{#include ../capstone/distsql/shard.go:decide}}
```

A shard also remembers what was aborted. Without that, a delayed copy of
`prepare` could lock it again after the other shards had been released, and half
the transaction might commit.

## Isolation

As in the single-node database, the default is snapshot isolation, and
`POST /tx?serializable=true` also checks what the transaction read. Preparing
then locks those ranges against writers, which prevents write skew across
shards.

## Checked against a specification

The [correctness lab](correctness_lab.md) judges a run by what its clients saw.
A [TLA+](https://lamport.azurewebsites.net/tla/tla.html) specification in
[`capstone/distsql/spec`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/distsql/spec)
asks two other questions: is the protocol right, and is it what the code does?

Its heart is a description of one shard, as a function from a state and a log
command to the next state and the answer. Preparing, for instance:

```text
{{#include ../capstone/distsql/spec/Shard.tla:prepare}}
```

**The protocol.** A model puts shards written this way together with
coordinators, anyone who finds a lock, and the mover. Every command ever sent
stays on the network, to be applied late, twice or never, and any lock may be
said to have waited too long. The TLC model checker then visits every state
that two transactions, two keys and two shards can reach, and requires in each:

| Property | Meaning |
|---|---|
| `OneOwner` | no key is served by two shards |
| `Durable` | a committed write is where its key is, or locked there, or on its way |
| `Atomic` | nothing is applied that its primary did not commit |
| `Snapshot` | a read sees what had committed when its transaction began |
| `FirstCommitterWins` | of two overlapping transactions, one writes a key |
| `NoWriteSkew` | with read locks, a transaction could have run at its commit |

**The code.** Shards can record every command they apply and every read they
answer. The lab's bank is run, with and without moving keys, and TLC replays the
record through the same description of a shard. Each command must be answered,
and leave the shard, as the specification says. Every replica must also have
done the same at each place in the log.

```sh
cd capstone
distsql/spec/fetch.sh       # the TLA+ tools; Java is needed too
distsql/spec/check.sh       # a few minutes, as on every push
distsql/spec/check.sh all   # with moving keys in the model: hours
```

To check the checks, bugs were planted in the Go code, one at a time, and the
lab's eight runs judged both ways:

| Planted bug | Lab alone | Replay |
|---|---|---|
| the first committer does not win | caught | caught |
| readers pass locks | caught | caught |
| a scan by an old map is served | caught | caught |
| frozen keys can still be written | caught | caught |
| commit time taken before the locks | missed | caught |
| a step of a finished move is carried out again | missed | caught |
| aborts are forgotten | missed | missed; the model catches it |
| a range is locked by an old map | missed | missed; the model catches it |
| keys are released while locked | missed | missed |

A replay can only judge what happened in the run, and the two it misses need a
command to arrive late at just the wrong moment. The model has every such
moment. The last check can never fail in a correct run, since the mover copies
only once nothing is locked and a frozen shard takes on no new locks, so
nothing is there to catch.

The model is small: a shard's log is taken to be one reliable log, which
[Raft](raft.md) is trusted to provide, and there is at most one move. The model
says nothing about progress, only that nothing wrong happens.

## Assumptions and choices

**What it assumes**

- Each Raft group gives one reliable log; servers stop, and never lie.
- Clocks run at close to the right rate, for deciding that a transaction has taken too long.
- The shard groups are listed in the configuration, and an operator decides when keys move.

**Beyond the basic algorithm**

- Transactions across shards survive the loss of their coordinator.
- A client that numbers its requests can retry them without applying them twice.
- Shards split and move while the database serves.
- The commit protocol is [specified in TLA+](#checked-against-a-specification), and runs of the Go code are replayed against it.

**Choices made**

- **Two-phase commit with the decision in one shard's log**, so there is no coordinator state to lose.
- **One group hands out timestamps** and keeps the shard map: easy to reason about, and a limit on throughput.
- **Hashing, not key ranges**, spreads keys evenly and makes every range scan ask every shard.
- **The single-node executor, over an interface**, instead of a second SQL engine.

## Limitations

- The groups are fixed by the configuration: splitting needs a spare one.
- Nothing decides to split or move; an operator asks. One move runs at a time,
  and cannot be called off.
- While keys are moving, writes to them abort, as do serializable transactions
  that scanned.
- Every node keeps a log for every group, in case it becomes a member.
- Hashing scatters neighbouring keys, so every range scan asks every shard.
- Shards live in memory and are rebuilt from snapshots and logs. Each snapshot
  writes the whole shard, and deleted keys are never reclaimed.
- Every transaction asks one oracle group for its timestamps, once or twice.
- An open transaction is lost, uncommitted, if its coordinator stops.
- One row is kept for each client name ever used, and is never removed. A
  numbered read writes it too.
- A commit sent again to a node that does not hold the transaction, while the
  first is still being carried out, may get `404`. Ask again.
- A transaction that outlives 100,000 later timestamps can no longer read.
- No authentication or TLS.

The source is in
[`capstone/distsql`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/distsql).
The [correctness lab](correctness_lab.md) runs a bank on it.
