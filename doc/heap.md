# Binary heap

A heap keeps the smallest item instantly available without fully sorting the
rest. It is the usual priority queue.

## How it works

The heap is a complete binary tree stored in a list: the children of index `i`
are at `2i + 1` and `2i + 2`. The only rule is that a parent is no larger than
its children.

- `push` appends, then moves the item up past larger parents.
- `pop` takes the root, moves the last item there, then sinks it below smaller
  children.

## Example

```python
from heap import MinHeap

heap = MinHeap([5, 1, 4])
heap.push(0)
assert [heap.pop() for _ in range(len(heap))] == [0, 1, 4, 5]
```

## Cost

`peek` is O(1), `push` and `pop` are O(log *n*), and building from a list is
O(*n*).

## Source

```python
{{#include ../src/heap.py}}
```

## In Go

[`capstone/heap`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/heap) takes the ordering as a function, so it holds any type.
It has no `peek` and no building from a list. The [search](search.md),
[proximity](proximity.md), [workflow](workflow.md),
[stream](stream_processor.md) and [transport](reliable_udp.md) capstones use it.
