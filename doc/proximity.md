# Capstone: proximity and routing

> **Patterns:** none from [the list](patterns.md)

A map service that answers three questions: what is near me, which place starts
with these letters, and how do I get there.

## Architecture

| Piece | What it does here | Background |
|---|---|---|
| `quadtree` | places within a radius, and the nearest street corner | [Quadtree](quadtree.md) |
| `trie` | search as you type | [Trie](trie.md) |
| `geohash` | a shareable code for each result | [Geohash](geohash.md) |
| `unionfind` | rejects unreachable destinations without searching | [Union-find](union_find.md) |
| `heap` | Dijkstra and A*, and nearest-neighbour search | [Binary heap](heap.md), [Graph algorithms](graph.md) |

The map is generated: a jittered grid of streets with some missing, and a river
crossed by two bridges. The same seed always gives the same city.

## Run it

From `capstone/`:

```sh
go run ./cmd/proximity            # then open http://127.0.0.1:8090
```

Click twice to route between two points. The page also reports how many street
corners each algorithm had to search.

## Dijkstra against A*

A* adds the straight-line distance to the goal to each corner's priority, so it
explores towards the destination before it explores away from it. Since that
estimate is never longer than the real route, the answer is still the shortest.

Over 200 random trips on a 30 × 30 city, A* settled 28,415 corners and Dijkstra
87,071, with identical route lengths.

```go
{{#include ../capstone/proximity/index.go:heuristic}}
```

## Assumptions and choices

**What it assumes**

- The map does not change after startup, and all of it fits in memory.
- The straight line to the goal is never longer than the road, which is what makes A* give shortest routes.

**Beyond the basic algorithm**

- Destinations that cannot be reached are refused before any search.
- Both searches are offered, with the number of corners each settled, so the gain can be seen.

**Choices made**

- **A generated city with a seed** instead of real map data: nothing to download, and the same seed gives the same graph in every test.
- **A separate structure for each question** (quadtree, trie, union-find) instead of one general index.

## Limitations

The map is flat and synthetic, streets are two-way with no speeds, and nothing
changes after startup.

The source is in
[`capstone/proximity`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/proximity).
