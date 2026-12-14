# Union-find

Tracks which items belong to the same group as groups are merged. It answers
"are these two connected?" for networks, image regions or spanning trees.

## How it works

Each set is a tree, and its root stands for the whole set. `find` walks up to
the root; `union` links one root under another. Two tricks keep trees flat:
hang the smaller tree under the larger (*union by size*), and shorten paths
while walking them (*path halving*).

## Example

```python
from union_find import UnionFind

sets = UnionFind(["a", "b", "c", "d"])
sets.union("a", "b")
sets.union("c", "d")
assert sets.connected("a", "b") and not sets.connected("a", "c")
assert sets.count == 2
```

## Cost

Amortised time per operation is O(α(*n*)), the inverse Ackermann function,
which is at most 4 for any input that fits in a computer.

## Limitations

Sets can be merged but never split.

## Source

```python
{{#include ../src/union_find.py}}
```

## In Go

[`capstone/unionfind`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/unionfind) works on the integers 0 to *n*-1, fixed when it
is made. The [proximity service](proximity.md) and the
[build engine](workflow.md) use it.
