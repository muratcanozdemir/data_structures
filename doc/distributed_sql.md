# Capstone: distributed SQL

The [SQL database](sql_database.md), spread over several
[Raft](capstone.md) groups. Each holds a part of the keys, and a transaction
that touches more than one is still all or nothing.

## Architecture

```text
 client ──► any node: parse, plan, coordinate the transaction
                │
                ├──► oracle group   hands out timestamps
                ├──► shard a ─┐
                ├──► shard b  ├─ each a Raft group holding versions and locks
                └──► shard c ─┘
```

| Piece | What it does here | Background |
|---|---|---|
| `sqldb` | the same lexer, parser and executor, over a different store | [SQL database](sql_database.md) |
| `group` | runs many Raft groups on each node | [Raft](raft.md) |
| `ring` | decides which shard holds a key | [Consistent hashing](consistent_hashing.md) |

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

## Limitations

- The shards are fixed by the configuration. There is no moving or splitting.
- Hashing scatters neighbouring keys, so every range scan asks every shard.
- Shards live in memory and are rebuilt from snapshots and logs. Each snapshot
  writes the whole shard, and deleted keys are never reclaimed.
- Every transaction asks one oracle group for its timestamps, once or twice.
- An open transaction is lost, uncommitted, if its coordinator stops.
- A transaction that outlives 100,000 later timestamps can no longer read.
- No authentication or TLS.

The source is in
[`capstone/distsql`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/distsql).
The [correctness lab](correctness_lab.md) runs a bank on it.
