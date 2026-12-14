# Quadtree

A quadtree indexes points in two dimensions. Each node covers a rectangle and,
once it holds too many points, splits into four quadrants. A range query can
then skip every quadrant that does not overlap the search area.

## How it works

- A leaf stores up to `capacity` points.
- Inserting into a full leaf calls `subdivide`, which creates four children and
  moves the points down.
- A point on a dividing line goes to the east or north child, so each point has
  exactly one home.
- `insert` returns `False` for a point outside the tree. The outer edges count
  as inside.
- `query` returns the points within a rectangle, edges included.

After `max_depth` splits a leaf simply grows. Without that limit, more than
`capacity` identical points would subdivide forever.

## Example

```python
from quadtree import Node, Quadtree

tree = Quadtree(capacity=4, x_range=(0, 100), y_range=(0, 100))
for x, y, name in [(10, 10, "a"), (20, 20, "b"), (80, 90, "c")]:
    tree.insert(Node(x, y, name))

assert sorted(p.data for p in tree.query((0, 50), (0, 50))) == ["a", "b"]
assert not tree.insert(Node(101, 0))
```

## Cost

With evenly spread points, insertion is O(log *n*) and a small range query is
O(log *n* + *k*) for *k* results. Heavily clustered points make the tree deep
and unbalanced.

## Limitations

There is no deletion or nearest-neighbour search.

## Source

```python
{{#include ../src/quadtree.py}}
```

## In Go

[`capstone/quadtree`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/quadtree) answers different questions: which points are
within a distance, and which is nearest, searching the closest rectangles first
with a [heap](heap.md). It also bounds the depth, so that many identical points
cannot split it for ever. The [proximity service](proximity.md) uses it.
