"""Topological sort and Dijkstra's shortest paths."""

from collections import deque

from heap import MinHeap


class CycleError(ValueError):
    """The graph has a cycle, so it cannot be ordered."""


def topological_sort(graph):
    """Order nodes so every edge points forwards. `graph` maps node -> successors."""
    incoming = {node: 0 for node in graph}
    for successors in graph.values():
        for node in successors:
            incoming[node] = incoming.get(node, 0) + 1
    ready = deque(node for node, count in incoming.items() if count == 0)
    order = []
    while ready:
        node = ready.popleft()
        order.append(node)
        for successor in graph.get(node, ()):
            incoming[successor] -= 1
            if incoming[successor] == 0:
                ready.append(successor)
    if len(order) != len(incoming):
        raise CycleError("graph contains a cycle")
    return order


def dijkstra(graph, source):
    """Shortest distances and paths from `source`.

    `graph` maps node -> {neighbour: non-negative weight}. Returns
    (distances, previous), covering only reachable nodes.
    """
    if any(w < 0 for edges in graph.values() for w in edges.values()):
        raise ValueError("weights must not be negative")
    distances, previous = {source: 0}, {}
    queue = MinHeap([(0, 0, source)])
    pushes = 1  # a tie-breaker, so nodes themselves are never compared
    while queue:
        distance, _, node = queue.pop()
        if distance > distances[node]:
            continue  # a stale entry for a node already improved
        for neighbour, weight in graph.get(node, {}).items():
            candidate = distance + weight
            if neighbour not in distances or candidate < distances[neighbour]:
                distances[neighbour] = candidate
                previous[neighbour] = node
                queue.push((candidate, pushes, neighbour))
                pushes += 1
    return distances, previous


def shortest_path(graph, source, target):
    """The nodes from `source` to `target`, or None if unreachable."""
    distances, previous = dijkstra(graph, source)
    if target not in distances:
        return None
    path = [target]
    while path[-1] != source:
        path.append(previous[path[-1]])
    return path[::-1]
