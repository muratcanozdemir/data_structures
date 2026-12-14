# Paxos

Paxos lets a group of nodes agree on a single value even when some of them are
down and several proposers compete. This is *single-decree* Paxos: one decision.

## Roles

- `PaxosNode` is an **acceptor**: it remembers the highest proposal number it has
  promised and the last proposal it accepted.
- `PaxosProposer` tries to get a value chosen.

## The two phases

1. **Prepare.** The proposer picks a number and asks the acceptors to promise to
   ignore anything lower. Each promise reports the proposal the acceptor has
   already accepted, if any.
2. **Accept.** With promises from a majority, the proposer asks the acceptors to
   accept a value. It *must* use the value of the highest-numbered proposal
   reported in phase 1, and may use its own only if there was none.

A value is chosen once a majority accepts it. Any two majorities overlap, so
every later proposer learns of it and re-proposes it.

Proposal numbers are `(round, proposer_id)` pairs, which makes them ordered and
unique. After a failure the proposer jumps past the highest round it saw and
waits a random time.

## Example

```python
from paxos import PaxosNode, PaxosProposer

nodes = [PaxosNode(i) for i in range(5)]
nodes[0].available = False  # a minority may fail

assert PaxosProposer(1, nodes).propose_value("blue") == "blue"
assert PaxosProposer(2, nodes).propose_value("green") == "blue"  # already decided
```

Without a majority, `propose_value` raises `ConsensusError`.

## Limitations

Nodes are method calls in one process: no real network, message reordering or
disk. A real acceptor must persist its promise and accepted proposal before
replying. Paxos guarantees safety but not progress: duelling proposers can keep
pre-empting each other, which backoff makes unlikely rather than impossible.
Agreeing on a sequence of values (Multi-Paxos) is not covered; see
[Raft](raft.md).

## Source

```python
{{#include ../src/paxos.py}}
```

## In Go

[`capstone/paxos`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/paxos) is Multi-Paxos: a sequence of values, written to disk,
with snapshots, driven by ticks and messages. The
[lock service](lock_service.md) runs on it.
