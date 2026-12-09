# Capstone: a leaderless store

A key-value store in the style of Amazon's Dynamo. Where the
[Raft store](capstone.md) refuses a write it cannot make safely, this one accepts
it and sorts out the differences later.

## Architecture

Any node can coordinate a request. [Consistent hashing](consistent_hashing.md)
picks three replicas for each key; a write waits for two copies and a read for
two answers.

| Piece | What it does here | Background |
|---|---|---|
| `ring` | picks replicas, and stand-ins for unreachable ones | [Consistent hashing](consistent_hashing.md) |
| `lsm`, `record` | stores each node's data durably | [LSM tree](lsm_tree.md), [Write-ahead log](wal.md), [Bloom filter](bloom_filter.md) |
| `vclock` | tells concurrent writes from newer ones | [Vector clocks](vector_clock.md) |
| `crdt` | counters that merge without conflicts | [CRDTs](crdt.md) |
| `gossip` | guesses which nodes are down | [Gossip](gossip.md) |
| `merkle` | finds the keys on which replicas differ | [Merkle tree](merkle_tree.md) |

Replicas are repaired three ways:

- **Hinted handoff:** a stand-in keeps a write and passes it on later.
- **Read repair:** a read that notices a stale replica updates it.
- **Anti-entropy:** nodes periodically compare Merkle trees.

## Run it

From `capstone/`, start `d1` to `d5`, each in its own terminal:

```sh
go run ./cmd/dynamonode -id d1
```

```sh
curl -X PUT -d 'milk' localhost:8101/kv/cart
curl -i localhost:8103/kv/cart                # values are base64; note X-Context
curl -X PUT -H 'X-Context: ...' -d 'milk,eggs' localhost:8102/kv/cart
curl -X POST -d 1 localhost:8104/counter/visits
```

A write that sends back the `X-Context` of a read replaces what was read. A
write without it is treated as concurrent, and both values are kept.

## Why not plain vector clocks

Two clients can read the same value and both write through the same node. If the
node simply increments its clock twice, the second write looks newer and
silently erases the first. Each version therefore carries a *dot* naming the one
write that made it, separate from what its writer had seen:

```go
{{#include ../capstone/dynamo/record.go:version}}
```

## Limitations

- A successful write is **not** guaranteed to be visible to the next read.
  Stand-ins count towards the quorum, so a read may ask nodes that missed it.
- A write that reports failure may still have been stored, and will spread.
- Deletions leave tombstones for ever, and anti-entropy reads the whole store.
- Fixed membership, no authentication or TLS: **trusted networks only.**

The source is in
[`capstone/dynamo`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/dynamo).
