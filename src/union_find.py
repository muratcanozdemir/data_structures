"""Union-find (disjoint sets) with union by size and path halving."""


class UnionFind:
    def __init__(self, items=()):
        self._parent = {}
        self._size = {}
        self.count = 0  # number of disjoint sets
        for item in items:
            self.add(item)

    def add(self, item):
        if item not in self._parent:
            self._parent[item] = item
            self._size[item] = 1
            self.count += 1

    def find(self, item):
        """Return the representative of the set holding `item` (KeyError if none)."""
        parent = self._parent
        while parent[item] != item:
            parent[item] = parent[parent[item]]  # shorten the path as we go
            item = parent[item]
        return item

    def union(self, a, b):
        """Merge the two sets; return False if they were already one."""
        self.add(a)
        self.add(b)
        a, b = self.find(a), self.find(b)
        if a == b:
            return False
        if self._size[a] < self._size[b]:
            a, b = b, a
        self._parent[b] = a  # hang the smaller tree under the larger
        self._size[a] += self._size[b]
        self.count -= 1
        return True

    def connected(self, a, b):
        return self.find(a) == self.find(b)
