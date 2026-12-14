# CRDTs

Conflict-free replicated data types let every replica accept writes on its own,
even while disconnected, and still end up identical. No leader, no quorum.

## How it works

The trick is a `merge` that is commutative, associative and idempotent. Then
order and repetition of synchronisation cannot matter.

- **GCounter:** one slot per node; merge takes the maximum of each.
- **PNCounter:** a GCounter for increments and another for decrements.
- **ORSet:** every add gets a unique tag, and remove deletes only the tags it
  has seen. An add made concurrently with a remove therefore survives.

## Example

```python
from crdt import ORSet

phone, laptop = ORSet(), ORSet()
phone.add("milk")
laptop.merge(phone)

laptop.remove("milk")  # offline
phone.add("milk")      # offline, at the same time

phone.merge(laptop)
laptop.merge(phone)
assert phone.value == laptop.value == {"milk"}
```

## Consensus or CRDT?

[Raft](raft.md) gives one agreed order but needs a majority to make progress.
CRDTs stay available during partitions but can only express operations that
merge cleanly. A CRDT cannot, for instance, stop a balance going negative.

## Limitations

Removed tags are kept forever. These are state-based CRDTs that exchange whole
states.

## Source

```python
{{#include ../src/crdt.py}}
```

## In Go

[`capstone/crdt`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/crdt) has only the two counters, with no OR-set. The
[leaderless store](dynamo.md) and the [gateway](gateway.md) count with them. The
[collaborative editor](editor.md) has a CRDT of its own, for text.
