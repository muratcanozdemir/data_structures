# Capstone: a distributed hash table

> **Patterns:** [partitioning](patterns.md#split-data-across-nodes)

[Consistent hashing](consistent_hashing.md) puts keys on nodes, and assumes that
whoever asks knows every node. In a network of thousands of machines that come
and go, nobody does. A distributed hash table finds the nodes for a key with
each node knowing only a few others. `kademlia` builds Kademlia (Maymounkov and
Mazières, 2002), the one that file sharing and Ethereum's peer discovery
descend from.

## Run it

From `capstone/`:

```sh
go test -race ./kademlia
go run ./cmd/kademlia
```

```go
c, _ := kademlia.New(kademlia.Config{K: 8})
for range 100 {
	c.Add()                          // joins through a node already there
}
c.Put(3, "name", []byte("value"))    // on the 8 nodes closest to its key
found, _ := c.Get(70, "name")
fmt.Println(found.OK, found.Hops)
```

## Distance

Nodes and keys have identifiers from one space, here 160 bits. The distance
between two is their **exclusive or**, read as a number. It is zero only for
equal identifiers, it is the same in both directions, and for any target no two
identifiers are equally far. A key's value lives on the **k** nodes closest to
it.

```go
{{#include ../capstone/kademlia/table.go:distance}}
```

## What a node knows

A node's **routing table** has a bucket for each bit: bucket *b* holds up to k
contacts whose distance from it is between 2^b and 2^(b+1). The far half of the
space gets one bucket, the far quarter another, and so on, so a node knows its
neighbourhood completely and distant regions thinly. In a network of n nodes
that is about k·log n contacts.

There is no separate maintenance protocol: every message a node receives tells
it of a contact. When a bucket is full, the newcomer does not push out the
oldest. The node asks the oldest whether it is still there, and drops it only if
it says nothing. A node that has been up for a long time is the one most likely
to stay up, and a flood of new identities cannot wash away the old ones.

```go
{{#include ../capstone/kademlia/table.go:observe}}
```

The buckets also answer "which of these are closest to a target?" almost
without sorting:

```go
{{#include ../capstone/kademlia/table.go:closest}}
```

## Lookup

To find the nodes closest to a target, a node asks the closest it knows, who
answer with the closest **they** know, and so on. Each round at least halves the
distance, so the rounds grow with the logarithm of the network. **Alpha**
requests are in the air at once, so that one dead node does not stall the whole
search.

```go
{{#include ../capstone/kademlia/lookup.go:step}}
```

A lookup for a value stops at the first node that has it, and leaves a
short-lived copy with the nearest node on the way that did not. Readers of a
popular key then find it sooner and spread over more nodes.

A node **joins** by looking up its own identifier through any node that is
already there. The answers fill its table, and the requests put it in the tables
of its new neighbours.

## Keeping values alive

The nodes closest to a key change as others come and go. So every holder now and
then stores what it has on whoever is closest today, unless someone else has
just done it. A value also expires, unless the node that published it renews it:
otherwise nothing could ever be removed.

```go
{{#include ../capstone/kademlia/node.go:republish}}
```

A holder that a new value did not reach will pass the old one on. A node that
has the newer one keeps it: of two values for a key, the one that expires later
was published later.

## What it costs

`go run ./cmd/kademlia`, with 8 contacts to a bucket:

| Nodes | Contacts for each node | Hops | Requests for a lookup |
|---|---|---|---|
| 100 | 35.4 | 2.1 | 9.2 |
| 400 | 51.9 | 2.7 | 11.1 |
| 1600 | 67.9 | 3.2 | 12.5 |

Sixteen times the nodes costs about one more hop.

With every node but the publisher replaced, one at a time, 100 of 100 values
stay readable when holders republish, and 4 of 100 when they do not.

With half of 400 nodes, the publisher perhaps among them, leaving at once:

| k | Values still readable, of 100 |
|---|---|
| 1 | 21 |
| 2 | 60 |
| 4 | 93 |
| 8 | 99 |

k is both the copies of a value and the contacts in a bucket, so a small k loses
copies and also makes the survivors harder to find.

## How it is checked

In a network of 500 nodes, 100 lookups must each return exactly the k closest
nodes, as worked out by something that knows them all. Further tests replace
every node and require that no value is lost, and that without republishing
values are lost, so that the first result means something. Expiry, loss of
messages, caching and the rule for full buckets have tests of their own.

## What is left out

* The network and clock are simulated in one process, and nothing is on disk.
* Nodes are honest. Nothing resists a node that lies about contacts or values,
  or one that picks identifiers to surround a key (a Sybil or eclipse attack).
* A node that joins is not handed the values it is now closest to; it gets them
  at the next republishing.
* Buckets are fixed at one for each bit, not split as they fill, and there is no
  list of replacements waiting for a place.
