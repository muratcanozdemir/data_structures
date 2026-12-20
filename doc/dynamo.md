# Capstone: a leaderless store

> **Patterns:** [writable in partition](patterns.md#stay-writable-during-a-partition), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [partitioning](patterns.md#split-data-across-nodes), [failure detection](patterns.md#notice-a-failed-node)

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
| `reconcile` | finds the keys on which replicas differ | [below](#anti-entropy) |

Replicas are repaired three ways:

- **Hinted handoff:** a stand-in keeps a write and passes it on later.
- **Read repair:** a read that notices a stale replica updates it.
- **Anti-entropy:** pairs of nodes periodically reconcile the keys both hold.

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

## Anti-entropy

Two replicas mostly agree, so finding the difference should cost little. Each
node keeps, for every peer, the keys both hold in a balanced tree, ordered, with
the sum of their hashes on every subtree. The sum over any range of keys is then
quick to find, and serves as the range's fingerprint.

One side sends the fingerprint of everything. The other compares it with its own:
if they are equal, they are done. If not, it splits the range into 16 parts and
sends their fingerprints back, and so on, until a range holds 16 keys or fewer
and is listed. This is
[range-based set reconciliation](https://arxiv.org/abs/2212.13567).

An earlier version compared [Merkle trees](merkle_tree.md) over 256 fixed
buckets. It built them by reading the whole store, several times per round, and
sent every record in a differing bucket. Bytes of message bodies for one round
between two replicas of 20,000 keys with 100-byte values:

| Keys that differ | Merkle, requests | Merkle, bytes | Ranges, requests | Ranges, bytes |
|--:|--:|--:|--:|--:|
| 0 | 1 | 159 | 1 | 593 |
| 1 | 10 | 20,916 | 3 | 5,272 |
| 10 | 10 | 200,492 | 3 | 26,478 |
| 100 | 10 | 1,524,519 | 3 | 155,349 |
| 1,000 | 10 | 4,818,683 | 3 | 657,165 |

When nothing differs, the new round costs more: its message describes a richer
structure than one tree node.

The buckets are fixed in number, so what one differing key costs the old way
grows with the store. A range is split until it is small, however large the
store is. `TestAntiEntropyBytes` in
[`capstone/dynamo`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/dynamo)
prints these figures.

## Why not plain vector clocks

Two clients can read the same value and both write through the same node. If the
node simply increments its clock twice, the second write looks newer and
silently erases the first. Each version therefore carries a *dot* naming the one
write that made it, separate from what its writer had seen:

```go
{{#include ../capstone/dynamo/record.go:version}}
```

A write returns a context too, standing for what its writer had seen and the
write itself. A vector clock cannot say "the second write of this node but not
the first": covering a dot covers every earlier one under the same name. So while
a node holds a value of its own that the writer has not seen, the write goes
under a second name, `d1#1`, and there are only ever as many names as there have
been such values at once. Before this, the writer's next write silently removed
the other value. The [correctness lab](correctness_lab.md#systems-that-promise-less)
found it.

## Assumptions and choices

**What it assumes**

- Nodes may stop or be cut off, and never lie.
- Clients send back the context they read, or accept that their write is kept next to the others.
- Keys and values are not chosen by someone trying to make fingerprints collide.
- The set of nodes is fixed, and the network is private.

**Beyond the basic algorithm**

- Dots keep writes through the same node from erasing each other, which plain vector clocks do not.
- Anti-entropy compares ranges of keys without reading the store, and what it sends is [measured](#anti-entropy).
- The [lab](correctness_lab.md#systems-that-promise-less) checks that no acknowledged value is lost unless a later write saw it.

**Choices made**

- **Availability over consistency:** any reachable node can stand in, so a read may miss a write just acknowledged.
- **Concurrent values are all kept** and left to the client, rather than the last writer winning by a clock.
- **Three replicas, waiting for two** on reads and writes.
- **A new package for reconciliation** instead of a bigger [Merkle tree](merkle_tree.md): splitting ranges as needed does not get costlier as the store grows.

## Limitations

- A successful write is **not** guaranteed to be visible to the next read.
  Stand-ins count towards the quorum, so a read may ask nodes that missed it.
- A write that reports failure may still have been stored, and will spread.
- Deletions leave tombstones for ever.
- The trees are kept in memory and rebuilt by reading the store when it opens.
- A sum of hashes is not safe against a client who chooses keys or values to
  make two different sets look equal.
- Fixed membership, no authentication or TLS: **trusted networks only.**

The [correctness lab](correctness_lab.md#systems-that-promise-less) checks what
survives partitions, power cuts and a damaged disk.

The source is in
[`capstone/dynamo`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/dynamo).
