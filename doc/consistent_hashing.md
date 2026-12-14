# Consistent hashing

With `hash(key) % servers`, changing the number of servers moves almost every
key. Consistent hashing moves only the keys that have to move.

## How it works

Nodes and keys are hashed onto the same circle of numbers. A key belongs to the
first node clockwise from it. Removing a node hands its keys to its neighbours
and leaves everything else in place.

One point per node gives very uneven shares, so each node is placed on the ring
many times (`replicas`, also called virtual nodes). Lookup is a binary search
over the sorted points.

## Example

```python
from consistent_hashing import ConsistentHashing

ring = ConsistentHashing(["node1", "node2", "node3"])
owner = ring.get_node("some_key")

other = next(n for n in sorted(ring.nodes) if n != owner)
ring.remove_node(other)
assert ring.get_node("some_key") == owner  # unaffected keys stay put
```

## Cost

With *N* nodes, *R* replicas and *P* = *NR* points: lookup is O(log *P*),
adding a node is O(*RP*) and removing one is O(*P*).

## Limitations

All nodes have equal weight, and there is no replication of keys to several
nodes.

## Source

```python
{{#include ../src/consistent_hashing.py}}
```

## In Go

A ring in [`capstone/ring`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/ring) cannot be changed, so it is safe to
share; a new set of shards means a new ring. It also lists the shards after a
key, which is where replicas go, and the stretches of the circle each shard
owns, which is what has to move. Six capstones use it.
