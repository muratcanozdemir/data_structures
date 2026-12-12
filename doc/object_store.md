# Capstone: an erasure-coded object store

Every store before this one survives a lost disk by keeping whole copies.
Three copies cost three times the space. This one cuts each object into four
pieces, adds two more, and survives losing any two of the six at one and a half
times the space.

## Architecture

```text
 client ──HTTP──▶ leader ──┬─ 1. register the version    ┐ Raft, on all six
                           ├─ 2. send one shard to each  │
                           └─ 3. commit the manifest     ┘

 every node, now and then:  check my shards ──▶ rebuild what is missing
```

| Package | Role |
|---|---|
| `erasure` | the Reed-Solomon code |
| `objstore` | metadata, shards, the HTTP API, scrubbing and repair |
| `group`, `raft` | replicate the metadata, as for the [key-value store](capstone.md) |
| `ring` | [consistent hashing](consistent_hashing.md): which node gets which shard |
| `record` | writes a file so that a crash leaves all of it or none |

## Run it

From `capstone/`:

```sh
go run ./cmd/objstore        # six nodes, ports 8901 to 8906
curl -L -T photo.jpg localhost:8901/objects/photo.jpg
rm -r data/objstore/o2/shards data/objstore/o5/shards
curl -L localhost:8903/objects/photo.jpg -o copy.jpg
```

The copy is whole, and within half a minute the two disks are too. `-id o1` runs
a single node.

## Any four of six

Think of four data bytes as unknowns. Each parity byte is a different weighted
sum of them. With four equations for four unknowns, any four of the six bytes
give the data back, provided no set of four equations repeats itself. A code is
that choice of weights.

The sums are not taken in ordinary integers, which would grow, but in a field
of 256 elements, where every result is again a byte and division still works:

```go
{{#include ../capstone/erasure/field.go:field}}
```

```go
{{#include ../capstone/erasure/code.go:code}}
```

Getting the data back is solving the equations:

```go
{{#include ../capstone/erasure/code.go:reconstruct}}
```

The code rebuilds what is **missing**. It cannot tell that a shard is **wrong**,
so every shard's SHA-256 is kept in the manifest, and one that does not match
counts as missing.

## Writing without losing or leaking

A write has three steps, and it can die between any two:

```go
{{#include ../capstone/objstore/server.go:put}}
```

The first step is what makes cleaning up safe. A version is in the catalog, as
pending, before its first shard is written, and once it leaves it never returns.
So a shard file whose version is neither pending nor live is rubbish for
certain, with no guess about how old it is:

```go
{{#include ../capstone/objstore/meta.go:machine}}
```

Readers see the old version until the commit:

```go
{{#include ../capstone/objstore/server.go:get}}
```

## Repair

Each node looks after its own disk. It needs no coordinator, only the catalog:

```go
{{#include ../capstone/objstore/scrub.go:scrub}}
```

The order in `Scrub` matters: files are listed **before** the catalog is read.
The other way round, a write finishing in between would look like rubbish.

## What it promises

A write is acknowledged once **five** of the six shards are on disk.

- Right after the acknowledgement, the object survives losing **one** more disk.
- Once repair has placed the sixth, it survives **two**.
- Metadata is safe while four of the six nodes keep their Raft logs.

## What the space buys

Suppose each disk independently fails with probability 1% before repair is done:

| Layout | Space used | Disks it survives | Chance of losing an object |
|---|---:|---:|---:|
| 2 copies | 2× | 1 | 1 in 10,000 |
| 3 copies | 3× | 2 | 1 in 1,000,000 |
| 4 + 2, as here | 1.5× | 2 | 1 in 51,000 |
| 10 + 4 | 1.4× | 4 | 1 in 5,400,000 |

Read the middle rows honestly: **4 + 2 is about twenty times as likely to lose
data as three copies**, although both survive two failures, because there are
more disks of which three can fail. It wins on space. A wider code wins on both,
and pays elsewhere: repairing one shard of a 4 + 2 object reads four others, and
of a 10 + 4 object, ten.

Real disks do not fail independently, so treat the last column as a comparison,
not a forecast.

## Testing

```sh
go test ./erasure ./objstore
go test ./lab -run TestObjectStore
```

`erasure` loses every possible set of shards for several shapes of code. The
[correctness lab](correctness_lab.md) runs six nodes under crashes, partitions
and lost messages, and also empties disks and flips bits, one disk at a time,
letting each be repaired before the next. It checks that what clients saw is
linearizable, that four objects written once survive all of it, and, at the end,
that two more disks can be emptied and everything still read. Fifty seeds
damaged disks 208 times.

Seven bugs were planted, one at a time:

| Planted bug | Caught by the lab | Caught by a direct test |
|---|---|---|
| A rebuilt shard is never written | yes | yes |
| Damaged files pass the scrub | yes | yes |
| A scrub removes shards still being written | yes | yes |
| Acknowledged after three shards | **no** | yes |
| Shards are not checked against their hashes | **no** | yes |
| Files listed after the catalog | **no** | yes |
| An abandoned write can still commit | **no** | yes |

The first version of the lab also missed damaged files passing the scrub: its
damage changed the file's length, which the decoder rejects anyway.

## Limitations

- **Six fixed nodes.** A dead one is replaced by a new one of the same name with
  an empty shard disk. Nothing moves objects to new nodes.
- A node that loses its **Raft log** as well cannot safely rejoin. The two are
  kept in separate directories, to go on separate disks.
- Every request passes through the leader, data included.
- Objects are held in memory and limited to 8 MiB. There is no streaming.
- A scrub reads every shard the node holds, and the whole catalog in one reply.
- No TLS or authentication: **use it only on a trusted network.**

The source is in
[`capstone/erasure`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/erasure)
and
[`capstone/objstore`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/objstore).
