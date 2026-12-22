# Capstone: an erasure-coded object store

> **Patterns:** [copies](patterns.md#keep-copies-that-agree), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [partitioning](patterns.md#split-data-across-nodes), [erasure coding](patterns.md#survive-lost-disks-without-full-copies), [failure detection](patterns.md#notice-a-failed-node), [membership change](patterns.md#change-members-while-serving)

Every store before this one survives a lost disk by keeping whole copies.
Three copies cost three times the space. This one cuts each object into four
pieces, adds two more, and survives losing any two of the six at one and a half
times the space.

## Architecture

```text
 client ──HTTP──▶ leader ──┬─ 1. register the version    ┐ Raft, on five
                           ├─ 2. send one shard to each  │ of the nodes
                           └─ 3. commit the manifest     ┘

 any number of other nodes keep shards too, and all find each other by gossip
 every node, now and then:  check my shards ──▶ rebuild what is missing
```

| Package | Role |
|---|---|
| `erasure` | the Reed-Solomon code |
| `objstore` | metadata, shards, the HTTP API, repair and relocation |
| `group`, `raft` | replicate the metadata, as for the [key-value store](capstone.md) |
| `gossip` | [who is running](gossip.md), and where |
| `ring` | [consistent hashing](consistent_hashing.md): which nodes get the shards |
| `record` | writes a file so that a crash leaves all of it or none |

## Run it

From `capstone/`:

```sh
go run ./cmd/objstore        # eight nodes, ports 8901 to 8908
curl -L -T photo.jpg localhost:8901/objects/photo.jpg
rm -r data/objstore/o2/shards data/objstore/o6/shards
curl -L localhost:8907/objects/photo.jpg -o copy.jpg
```

The copy is whole, and within half a minute the two disks are too. In another
terminal, a ninth node can join, and later be stopped:

```sh
go run ./cmd/objstore -id o9 -listen 127.0.0.1:8909
```

Ten minutes after it stops (`-dead-after`, given to the eight), its shards are
rebuilt elsewhere. Another can
[take over the metadata](#replacing-a-metadata-node) from one of the first five,
by hand or, half an hour after one stops, by itself.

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

## Nodes that come and go

The five nodes in the config keep the metadata at first. Any other node joins by
telling them its name and address. Heartbeats spread by gossip, carrying
addresses with them:

```go
{{#include ../capstone/objstore/members.go:gossip}}
```

A new version's shards go to the first six nodes clockwise round the
[ring](consistent_hashing.md), passing over those that seem to be down:

```go
{{#include ../capstone/objstore/members.go:place}}
```

Silence means two different things. After **ten seconds** a node gets no new
shards, which costs nothing if the guess is wrong. After **ten minutes** its
shards are moved. That costs reading four shards for each, so a restart or a
short partition must not cause it:

```go
{{#include ../capstone/objstore/scrub.go:relocate}}
```

Moving a shard only changes a line in the manifest. The new holder finds it
missing at its next scrub and rebuilds it, by the same repair as before. If the
old holder returns meanwhile, it keeps its copy until it sees that the new
holder has a good one.

Until then the old copy may be the only one, so it has to be readable. A read
or a repair first asks the nodes the manifest names, and if they cannot give
four good shards, asks all the others. The lab found what happens otherwise:
two shards were moved, a third holder died before either was rebuilt, and an
object with five shards on disk could not be read.


## Replacing a metadata node

Who keeps the metadata can change while the store serves, one node at a time, as
in the [key-value store](capstone.md#changing-members). To put `o9` in the place
of `o1` by hand:

```sh
curl -L -X POST localhost:8902/metadata/add/o9       # as a learner
curl -L -X POST localhost:8902/metadata/promote/o9   # 409 until it has caught up
curl -L -X POST localhost:8902/metadata/remove/o1
curl -L localhost:8902/metadata                      # who keeps it now
```

```go
{{#include ../capstone/objstore/metadata.go:change}}
```

Every node has a replica of the metadata, empty and silent until it is added, so
any node can take over. A replacement needs a name that was never used: a node
that comes back with an empty disk under an old one has forgotten how it voted.

The leader does the same by itself when a voter has been silent for half an hour
(`-replace-after`, `0` for never). This is longer than for shards, since a wrong
guess costs more than traffic: the node has to be put back by hand. Each scrub
takes one step:

```go
{{#include ../capstone/objstore/replace.go:next}}
```

```go
{{#include ../capstone/objstore/replace.go:replace}}
```

A wrong guess is safe, because a change commits only through a majority, and Raft
allows one at a time. The number of voters never falls below what it was, and
without a live spare nothing happens. If the silent node returns after the spare
was added but before it was removed, it stays, and there is one voter more than
before.

The config still lists the first five, which may be gone. So each node writes
down the addresses it has heard, and who kept the metadata at its last scrub:

```go
{{#include ../capstone/objstore/metadata.go:book}}
```

A node that does not vote sends its clients to one that does. That covers a node
removed while it was down, which may never be told: at its next scrub it learns
who keeps the metadata now. A **new** node knows only the config, so once all of
the first five are gone, list some running nodes there as `"seeds"`. Do not edit
`"nodes"`: it says who started the group.

Nodes with old ideas of who votes could, while there is no leader, send a client
back and forth between themselves. So each redirect is counted, and after four
the answer is 503: no leader yet, ask again.

## What survives

A write is acknowledged once **five** of the six shards are on disk.

- Right after the acknowledgement, the object survives losing **one** more disk.
- Once repair has placed the sixth, it survives **two**.
- Metadata is safe while three of the five nodes that keep it keep their Raft
  logs. Replacing a dead one restores the margin.
- A node that stays dead is made up for, if six others are left. The count of
  disks that may be lost starts again once its shards are rebuilt.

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
[correctness lab](correctness_lab.md) runs eight nodes under crashes,
partitions and lost messages. It also empties disks, flips bits and kills nodes
for good, one disk at a time, letting each loss be made up before the next. All
the while it swaps the nodes that keep the metadata, and leaves the dead ones for
the leader to replace. It checks
that what clients saw is linearizable, that four objects written once survive all
of it, and, at the end, that two more disks can be emptied and everything still
read. In forty seeds, disks were damaged 88 times, 29 of those by a node dying,
392 shards were moved, and the leader replaced 12 dead metadata nodes.

Twenty-four bugs were planted, one at a time, and the lab run on forty seeds
with each. Eleven are in storing and repair:

| Planted bug | Caught by the lab | Caught by a direct test |
|---|---|---|
| A rebuilt shard is never written | yes | yes |
| Damaged files pass the scrub | yes | yes |
| A scrub removes shards still being written | yes | yes |
| Acknowledged after three shards | yes | yes |
| Shards are moved without checking they can be rebuilt | **no** | yes |
| Shards are not checked against their hashes | **no** | yes |
| Files listed after the catalog | **no** | yes |
| An abandoned write can still commit | **no** | yes |
| A moved shard is removed before its new holder has it | **no** | yes |
| A node is given up as soon as it is suspected | **no** | yes |
| New shards go to nodes that seem down | **no** | yes |

Eight are in replacing metadata nodes:

| Planted bug | Caught by the lab | Caught by a direct test |
|---|---|---|
| Raft cannot find a node that joined | yes | yes |
| Clients are sent only to addresses in the config | yes | yes |
| A node asks only those it remembers as keeping the metadata | yes | yes |
| Heard addresses are forgotten on restart | **no** | yes |
| Nodes never learn who keeps the metadata now | **no** | yes |
| Clients are sent only to remembered keepers, up or down | **no** | yes |
| A node removed untold goes by its own Raft log | **no** | yes |
| Seeds in the config are ignored | **no** | yes |

And five are in the leader replacing them by itself:

| Planted bug | Caught by the lab | Caught by a direct test |
|---|---|---|
| The silent voter is removed before a spare is in | **no** | yes |
| A node is replaced as soon as it is suspected | **no** | yes |
| A node named in the config is picked as a spare | **no** | yes |
| A spare that is down is added | **no** | yes |
| A dead learner is never removed | **no** | yes |

The lab notices that Raft cannot find a node only because nothing gets replaced:
no client sees a wrong answer. Some bugs show late: shards removed while still
being written first at seed 24, and the early acknowledgement at 31. The four
seeds that `go test` runs by default miss both.

The first round of tests missed several of the eleven, and each got a test of its
own. The lab's damage also had to be fixed twice: at first it changed a file's
length, which the decoder rejects anyway, and later it mostly hit objects that
were overwritten before anything looked. The lab also used to catch shards moved
without a check. It no longer does, probably because a read now asks every node
for a shard, so forgetting where one was does less harm.

## Assumptions and choices

**What it assumes**

- Disks and nodes fail, and nodes do not lie.
- Disks fail independently enough for two spare shards to mean something.
- Objects are small: at most 8 MiB, held in memory.
- Anyone who can reach the network may join.

**Beyond the basic algorithm**

- Repair, relocation from dead nodes and replacement of metadata nodes, not only the erasure code.
- A write is acknowledged only with a shard to spare.

**Choices made**

- **Four data and two parity shards:** half the space of three copies, and [more likely to lose data](#what-the-space-buys).
- **Metadata through Raft, data not.** Shards are too large for the log, so the catalog records them and they are written directly.
- **Pending versions** make cleaning up certain, without guessing from the age of a file.
- **Ten seconds to stop writing to a node, ten minutes to move its shards**, since the two guesses cost differently.

## Limitations

- A silent voter is replaced only by a running node that the config does not
  name, so five nodes on their own keep their five votes.
- Nothing stops an operator removing voters until only one is left.
- A new node gets new objects and shards from dead ones. Nothing else moves to
  it, so disks stay uneven.
- **Anyone who can reach the nodes can join**, and would be sent shards.
- Every node hears about every other in every exchange, which does not scale to
  large clusters.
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
