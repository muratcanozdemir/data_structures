# B+ tree

The index structure of most relational databases. Nodes are wide, so even
billions of keys are only a few levels deep.

## How it works

- Internal nodes hold separator keys that direct the search.
- All values live in the leaves, which are linked left to right.
- A node that overflows splits in two and hands a separator to its parent. The
  tree grows only when the root splits, so every leaf stays at the same depth.

The leaf links make range queries cheap: find the first key, then walk right.

## Example

```python
from bplus_tree import BPlusTree

tree = BPlusTree(order=4)
for n in range(100):
    tree.insert(n, n * n)
assert tree.get(12) == 144
assert [k for k, _ in tree.range(40, 43)] == [40, 41, 42, 43]
```

## Cost

Lookup and insert are O(log *n*) comparisons and visit O(log<sub>*order*</sub> *n*)
nodes. A range of *k* keys costs O(log *n* + *k*).

## Limitations

In memory only, with no deletion. On disk each node would be one page. Compare
the [LSM tree](lsm_tree.md).

## Source

```python
{{#include ../src/bplus_tree.py}}
```

## In Go

[`capstone/bptree`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/bptree) is on disk but read-only: it is built in one pass
from sorted pairs and replaced as a whole, so it has no insert and nothing ever
splits. It caches pages and keeps a [Bloom filter](bloom_filter.md) of its own.
The [SQL database](sql_database.md) uses it.
