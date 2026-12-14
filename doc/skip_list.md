# Skip list

A sorted map with the performance of a balanced tree and the code of a linked
list.

## How it works

The bottom level is an ordinary sorted linked list. Each node is also promoted
to the level above with probability ½, then again, and so on, forming express
lanes. A search starts at the top, runs right until the next key is too big,
and drops down a level.

No rebalancing is needed: randomness keeps the levels well proportioned. This
is why concurrent stores, including Redis sorted sets and many LSM memtables,
like skip lists.

## Example

```python
from skip_list import SkipList

skips = SkipList(seed=1)
for key in (30, 10, 20):
    skips.insert(key, str(key))
assert [key for key, _ in skips] == [10, 20, 30]
assert skips.delete(20) and skips.get(20) is None
```

## Cost

Search, insert and delete are O(log *n*) expected, O(*n*) in the very unlikely
worst case. Each node has two pointers on average.

## Source

```python
{{#include ../src/skip_list.py}}
```

The [SQL database](sql_database.md) uses a Go version for recent writes.

## In Go

[`capstone/skiplist`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/skiplist) has string keys and values of any type, and visits
keys in order from a starting point. It has no deletion: the
[SQL database](sql_database.md), which uses it, never needs one.
