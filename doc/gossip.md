# Gossip

Spreads information through a large cluster with no coordinator: each node
periodically compares notes with a random peer.

## How it works

In every round, each node picks a peer and the two exchange whatever is newer
(*push-pull*). The number of informed nodes grows roughly exponentially, so an
update reaches everyone in O(log *n*) rounds, and lost messages or dead nodes
only slow it down.

Entries are versioned, and the higher version wins. Concurrent writes of the
same version are settled by writer name, which loses one of them; use
[vector clocks](vector_clock.md) or [CRDTs](crdt.md) when that matters.

## Example

```python
from gossip import GossipCluster

cluster = GossipCluster(size=100, seed=1)
cluster.nodes[0].set("version", "2.0")
rounds = cluster.run_until_converged()
assert rounds < 15
assert cluster.nodes[99].get("version") == "2.0"
```

## Limitations

A simulation: nodes compare their whole state, and there is no failure
detection or deletion.

## Source

```python
{{#include ../src/gossip.py}}
```

## In Go

[`capstone/gossip`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/gossip) does a different job with the same idea. It spreads
heartbeat counters, not data, and uses them to guess which nodes are down.
It does no networking itself. Six capstones use it.
