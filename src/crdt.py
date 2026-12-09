"""CRDTs: replicas update independently and merge without conflicts.

Every merge is commutative, associative and idempotent, so replicas that have
seen the same updates agree, whatever order the state arrived in.
"""

import uuid


class GCounter:
    """A counter that only grows."""

    def __init__(self, node):
        self.node = node
        self.counts = {}

    def increment(self, amount=1):
        if amount < 0:
            raise ValueError("a GCounter cannot decrease")
        self.counts[self.node] = self.counts.get(self.node, 0) + amount

    @property
    def value(self):
        return sum(self.counts.values())

    def merge(self, other):
        for node, count in other.counts.items():
            self.counts[node] = max(self.counts.get(node, 0), count)


class PNCounter:
    """Two grow-only counters: one for increments, one for decrements."""

    def __init__(self, node):
        self.up, self.down = GCounter(node), GCounter(node)

    def increment(self, amount=1):
        self.up.increment(amount)

    def decrement(self, amount=1):
        self.down.increment(amount)

    @property
    def value(self):
        return self.up.value - self.down.value

    def merge(self, other):
        self.up.merge(other.up)
        self.down.merge(other.down)


class ORSet:
    """Observed-remove set: a concurrent add beats a remove."""

    def __init__(self):
        self.added = set()    # (item, unique tag)
        self.removed = set()  # the pairs a remove has seen

    def add(self, item):
        self.added.add((item, uuid.uuid4().hex))

    def remove(self, item):
        self.removed |= {pair for pair in self.added if pair[0] == item}

    @property
    def value(self):
        return {item for item, _ in self.added - self.removed}

    def merge(self, other):
        self.added |= other.added
        self.removed |= other.removed
