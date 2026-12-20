# Count-min sketch

Estimates how often each item appears in a stream, in memory that does not grow
with the number of items.

## How it works

A grid of counters has one row per hash function. Adding an item increments one
counter in every row. Collisions only ever add, so the smallest of an item's
counters is the best estimate and is never too low.

Sketches of the same shape can be added together, so servers can count
separately and combine.

## Example

```python
from count_min_sketch import CountMinSketch

sketch = CountMinSketch(width=1000, depth=5)
for word in "to be or not to be".split():
    sketch.add(word)
assert sketch.estimate("to") >= 2
```

## Accuracy

With *N* total increments, width *w* and depth *d*, the overestimate exceeds
e·*N*/*w* with probability at most e<sup>−*d*</sup>. Rare items suffer most.

## Source

```python
{{#include ../src/count_min_sketch.py}}
```

## In Go

`CountMin` in [`capstone/sketch`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/sketch) has a fixed size and can check
the shape of a sketch received from another server. It has no `merge`. The
[gateway](gateway.md), the
[search engine](search.md) and the [SQL database](sql_database.md) use the
package.
