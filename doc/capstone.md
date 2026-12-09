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

- Changing membership or the number of shards while running.
- Authentication and TLS: **use it only on a trusted network.**
- Transactions or scans across shards.
- Batching of disk writes, pre-vote and snapshot streaming. A snapshot is sent
  as one message, which limits how large a shard can be.

## The state machine

```go
{{#include ../capstone/kv/machine.go}}
```

The rest of the source is in
[`capstone/`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone).
