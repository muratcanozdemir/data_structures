# Raft

Raft keeps a replicated log identical across servers, so each can apply the same
commands in the same order. See the [paper](https://raft.github.io/raft.pdf) and
the [visualisation](https://thesecretlivesofdata.com/raft/).

## The simulation

`Cluster` holds the nodes and a message queue. `step` advances one tick and
delivers the messages produced. There are no threads or real clocks, and a seed
fixes all randomness, so any run can be repeated exactly.

## Leader election

Time is divided into *terms*, each with at most one leader. A follower that
hears nothing for a random timeout becomes a candidate, starts a new term and
requests votes. A node votes once per term, and only for a candidate whose log
is at least as up to date as its own. A majority makes the candidate leader.
Anyone who sees a higher term steps down to follower.

## Log replication

The leader sends `AppendEntries` messages, which double as heartbeats. Each names
the entry preceding the new ones. A follower that lacks it refuses, and the
leader steps back one entry and retries until the logs match; conflicting
entries are then overwritten.

An entry is **committed** once a majority stores it, and only then applied. A
leader counts replicas only for entries from its own term, so it appends a no-op
on election to bring older entries along.

## Example

```python
from raft import Cluster

cluster = Cluster(size=5, seed=1)
old = cluster.run_until_leader()
others = [n.node_id for n in cluster.nodes if n is not old]
minority, majority = [old.node_id, others[0]], others[1:]

cluster.partition(minority, majority)
old.propose("lost")  # cannot reach a majority
new = cluster.run_until_leader(among=majority)
new.propose("kept")
cluster.run(10)

cluster.heal()
cluster.run(100)
assert all(node.applied == ["kept"] for node in cluster.nodes)
```

A leader returning an index from `propose` does not mean the command will
survive: check that it is committed.

## Limitations

A node that lies, rather than stops, can
[make two leaders commit different logs](byzantine.md#one-liar-breaks-raft).
Nothing is written to disk, so crash recovery is not modelled (a partition
stands in for an unreachable node). Snapshots, log compaction and membership
changes are not implemented.

## Source

```python
{{#include ../src/raft.py}}
```

## In Go

[`capstone/raft`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/raft) is a state machine with no clock or network of its own,
like this simulation, but it writes to disk, takes snapshots, changes its
members one at a time and votes before it campaigns.
[`capstone/group`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/group) runs it over HTTP, for the key-value store, the
broker, distributed SQL and the object store.

A follower far behind cannot be sent everything at once. One message carries at
most 256 entries and 4 MiB of commands, and a snapshot, which has no such bound,
travels in parts of 8 MiB beside the other messages, so that heartbeats are not
held up behind it. The leader waits for an answer before it sends either again.
