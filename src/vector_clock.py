"""Vector clocks: tell whether one event could have caused another."""


class VectorClock:
    """An immutable map from node name to the number of events seen from it."""

    def __init__(self, counts=None):
        self.counts = {n: c for n, c in (counts or {}).items() if c}

    def tick(self, node):
        """The clock after one more event on `node`."""
        return VectorClock({**self.counts, node: self.counts.get(node, 0) + 1})

    def merge(self, other):
        """The least clock that is after both."""
        nodes = self.counts.keys() | other.counts.keys()
        return VectorClock(
            {n: max(self.counts.get(n, 0), other.counts.get(n, 0)) for n in nodes}
        )

    def compare(self, other):
        """Return "equal", "before", "after" or "concurrent"."""
        nodes = self.counts.keys() | other.counts.keys()
        less = any(self.counts.get(n, 0) < other.counts.get(n, 0) for n in nodes)
        more = any(self.counts.get(n, 0) > other.counts.get(n, 0) for n in nodes)
        if less and more:
            return "concurrent"
        return "before" if less else "after" if more else "equal"

    def __eq__(self, other):
        return isinstance(other, VectorClock) and self.counts == other.counts

    def __hash__(self):
        return hash(frozenset(self.counts.items()))

    def __repr__(self):
        return f"VectorClock({self.counts})"
