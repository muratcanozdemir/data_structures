# Capstone: a lock service

> **Patterns:** [copies](patterns.md#keep-copies-that-agree), [fencing](patterns.md#stop-a-holder-that-stalled), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [failure detection](patterns.md#notice-a-failed-node)

Leases that other systems can use to elect a leader or guard a resource, in the
style of Chubby.

## Architecture

| Piece | What it does here | Background |
|---|---|---|
| `paxos` | agrees on the order of every acquire, renew and release | [Paxos](paxos.md) |
| `gossip` | chooses which node should try to lead | [Gossip](gossip.md) |
| `record` | keeps each node's promises and accepted values on disk | [Write-ahead log](wal.md) |

The [Paxos page](paxos.md) agrees on one value. This is **Multi-Paxos**: one
instance per slot of a log, where a leader runs the first phase once for all
future slots and then needs one round trip for each command.

## Run it

From `capstone/`, in three terminals:

```sh
go run ./cmd/lockd -id l1
go run ./cmd/lockd -id l2
go run ./cmd/lockd -id l3
```

```sh
curl -L -d '{"op":"acquire","owner":"alice","ttl_ms":30000}' localhost:8301/locks/db
curl -L -d '{"op":"acquire","owner":"bob","ttl_ms":30000}' localhost:8302/locks/db
```

The first answers with a `token`; the second with `409` and the holder's name.

## Why timeouts alone are not safe

A lock must expire, or a crashed holder keeps it forever. But a holder that is
merely *paused*, by garbage collection or a slow network, cannot tell that its
lease ran out. It wakes up and writes, while someone else holds the lock.

No timeout value fixes this. The resource has to take part. Every grant carries a
**fencing token** that only grows (here, the Paxos slot of the grant), and the
resource refuses any token older than one it has seen:

```go
{{#include ../capstone/lockd/fence.go:fence}}
```

## Expiry in a replicated machine

Replicas must agree on whether a lease had expired, but their clocks do not
agree, so no time goes into the log. The leader instead times each lease itself,
on a monotonic clock, from when it applied the grant:

```go
{{#include ../capstone/lockd/locks.go:lapsed}}
```

It puts the leases that have run out into the next command, and every replica
drops them at the same point in the log:

```go
{{#include ../capstone/lockd/locks.go:apply}}
```

A node applies a grant after the holder asked for it, so its count starts late,
never early. A new leader may be later still, and one that has restarted starts
every lease again. A lease can therefore outlast its length but not fall short of
it, unless the leader's clock runs fast, and then by no more than that rate.

The first version had the leader write its wall-clock time into each command, and
the table kept the latest it had seen. The [lab](correctness_lab.md#clocks)
showed both ways that goes wrong: with clocks apart, leases ended early, and
after a clock that ran ahead, the table's time stood still and an abandoned lock
stayed taken.

## What a new leader must do

Before proposing anything, a would-be leader asks a majority what they have
already accepted, and proposes those values again. Any value that might have been
chosen is therefore kept:

```go
{{#include ../capstone/paxos/paxos.go:promises}}
```

## Keeping the log short

Every so often a node replaces the slots it has applied with a snapshot of the
lock table. A node that has been away longer than that is sent the snapshot. So
is a would-be leader, which must not mistake discarded slots for empty ones and
fill them again. A snapshot of any size gets there, in parts, and the slots
after it follow a few MiB at a time.

## When to try

Only one node is meant to campaign: the first, in name order, that gossip
believes is alive. But whether the *leader* has gone is a different question,
and gossip cannot answer it. A follower waits for silence from the leader
itself:

```go
{{#include ../capstone/lockd/server.go:tick}}
```

An earlier version asked gossip instead, and the [correctness
lab](correctness_lab.md) found the service stuck for good. A node returning from
isolation had made the leader step down. The old leader was still running, so
the one node allowed to campaign went on waiting for it.

Gossip only decides who *tries* to lead. If it is wrong and two nodes try, they
delay each other, but they cannot cause two different values to be chosen.

## Assumptions and choices

**What it assumes**

- Servers stop, and never lie.
- Clocks may disagree, but each runs at close to the right rate.
- The protected resource checks the fencing token. A resource that does not is not protected.

**Beyond the basic algorithm**

- The [Paxos page](paxos.md) decides one value. This keeps a durable log of them, with snapshots.
- Fencing tokens, and leases that no difference between clocks can cut short.

**Choices made**

- **Multi-Paxos** rather than the repository's Raft, extending the single decision on the [Paxos page](paxos.md) to a log.
- **No time in the log.** The leader times leases and puts the lapsed ones in a command.
- **Gossip only suggests who should try to lead.** Being wrong costs time, never safety.

## Limitations

- Membership is fixed.
- There is no client library to renew leases, and no authentication: anyone can
  claim to be any owner.

The source is in
[`capstone/lockd`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lockd)
and
[`capstone/paxos`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/paxos).
