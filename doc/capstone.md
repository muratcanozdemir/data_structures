# Capstone: a Raft key-value store

A sharded, replicated, persistent store that chooses consistency: see
[how it compares](compare.md) with the [leaderless one](dynamo.md). It is written in Go, using only the standard library: goroutines and
`net/http` suit a networked server, and the language's explicit error handling
suits code that must be careful about disks.

## Architecture

```text
 client ──HTTP──▶ any node
                    │  consistent hashing: which shard owns the key?
                    ▼
            leader of that shard's Raft group
                    │  replicate to a majority
                    ▼
         each replica applies it to its own LSM tree
```

| Package | Role | Background |
|---|---|---|
| `ring` | maps keys to shards | [Consistent hashing](consistent_hashing.md) |
| `raft` | replicates each shard's log | [Raft](raft.md) |
| `group` | runs the Raft groups over HTTP, as the [broker](broker.md) does too | |
| `lsm` | stores each replica's data | [LSM tree](lsm_tree.md), [Bloom filter](bloom_filter.md) |
| `record` | checksummed logs, atomic file replacement | [Write-ahead log](wal.md) |
| `kv` | state machine, routing, HTTP | |

## Run it

From `capstone/`, start the five nodes of `cluster.json`, each in its own
terminal:

```sh
go run ./cmd/kvnode -id n1    # then n2, n3, n4, n5
```

Then talk to any of them. `-L` follows the redirect to the right leader:

```sh
curl -L -X PUT -d 'hello' localhost:8001/kv/greeting
curl -L localhost:8004/kv/greeting
curl -L -X DELETE localhost:8002/kv/greeting
```

There are three shards, each on three nodes, so any one node can fail without
losing availability. Stop one and try again.

## Changing members

The nodes that hold a shard can be changed while it serves. To move shard `s1`
from `n1` to `n4`:

```sh
curl -L -X POST localhost:8001/shards/s1/add/n4       # as a learner
curl -L -X POST localhost:8001/shards/s1/promote/n4   # 409 until it has caught up
curl -L -X POST localhost:8001/shards/s1/remove/n1
curl localhost:8002/shards/s1                         # who is in it now
```

Every node listed in the configuration has a replica of every shard, empty and
silent until it is added, so a spare only needs to be listed.

The danger is that old and new members each form their own majority and commit
different things. Changing **one voter at a time** prevents it, since any
majority before and any majority after then share a server:

```go
{{#include ../capstone/raft/members.go:change}}
```

The membership is an entry in the log, used as soon as it is appended, and kept
in snapshots. Three further details matter:

- A new server starts as a **learner**, which receives the log but has no vote,
  so that a group waiting for it to catch up cannot lose availability.
- A leader that removes itself leads until that commits, without counting its
  own copy, then steps down.
- A server whose removal is **not yet committed** still stands for election. It
  may hold entries that the others lack, and then only it can win.

## Pre-vote

A server cut off from the rest keeps timing out. In plain Raft it raises its
term each time, and on return forces the healthy leader to step down. So it
first asks whether it could win, which changes nobody's state:

```go
{{#include ../capstone/raft/raft.go:prevote}}
```

Refusing while there is a leader also silences a removed server that never
learned it was removed. It needs a partner: a leader that hears from no quorum
for an election timeout steps down. Otherwise one whose messages get out, but
whose replies do not get back, would hold the group forever.

## What it guarantees

- A write answered with `204` is on disk on a majority of its shard.
- Reads are linearizable, because they go through the Raft log too.
- A node can crash at any point and recover from its disk. One that has fallen
  far behind is sent a snapshot.
- A retried write applies once, if the client sends `X-Client-Id` and an
  increasing `X-Seq`, one write at a time.
- A `504` means the outcome is unknown: the write may or may not happen.

## Design decisions

**Raft as a pure state machine.** The `raft` package has no goroutines, clock or
network. The server feeds it ticks and messages; tests do the same with a
simulated network that partitions, crashes and drops messages, checking after
every delivery that no two nodes disagree.

**Atomic apply.** Each write and the log index it came from go to the LSM tree
in one batch. After a restart, replayed entries that are already stored are
skipped.

**Reads through the log.** Simple and obviously correct, at the cost of a disk
write per read. Leader leases or ReadIndex would avoid it.

## Testing

```sh
go test -race ./...
```

The end-to-end test runs five real nodes on localhost, kills and restarts them,
and checks that nothing acknowledged is lost.

## Not implemented

- Changing the number of shards, or listing a new node without restarting each
  one with the new configuration.
- Choosing where shards go: every change is asked for by hand, and nothing stops
  an operator removing members until only one is left.
- Authentication and TLS: **use it only on a trusted network.**
- Transactions or scans across shards.
- Joint consensus, so two members cannot be swapped in one step.
- Batching of disk writes and snapshot streaming. A snapshot is sent
  as one message, which limits how large a shard can be.

## The state machine

```go
{{#include ../capstone/kv/machine.go}}
```

The rest of the source is in
[`capstone/`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone).
