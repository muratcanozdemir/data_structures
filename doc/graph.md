# Graph algorithms

Two classics: ordering tasks by dependency, and finding shortest paths.

## Topological sort

Given edges meaning "must come before", Kahn's algorithm repeatedly takes a node
with no unmet predecessors and removes its outgoing edges. If nodes remain that
all still have predecessors, there is a cycle.

## Dijkstra's shortest paths

Keep a tentative distance to each node and always settle the closest unsettled
one next, using a [binary heap](heap.md). With non-negative weights, nothing
found later can improve a settled distance.

Instead of lowering an entry already in the heap, the code pushes a new one and
skips stale entries when they surface.

## Example

```python
from graph import shortest_path, topological_sort

assert topological_sort({"shirt": ["tie"], "tie": ["jacket"]}) == [
    "shirt", "tie", "jacket"]

roads = {"a": {"b": 4, "c": 1}, "c": {"b": 2}}
assert shortest_path(roads, "a", "b") == ["a", "c", "b"]
```

## Cost

Topological sort is O(*V* + *E*). Dijkstra is O((*V* + *E*) log *E*).

## Limitations

Negative weights are rejected; they need Bellman-Ford.

## Source

```python
{{#include ../src/graph.py}}
```

The [build engine](workflow.md) orders its tasks topologically, in Go.
