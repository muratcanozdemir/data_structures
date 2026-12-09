"""Consistent hashing with virtual nodes."""

import bisect
import hashlib


class ConsistentHashing:
    def __init__(self, nodes=(), replicas=100):
        """Each node is placed on the ring `replicas` times to even out the load."""
        if replicas <= 0:
            raise ValueError("replicas must be positive")
        self.replicas = replicas
        self.nodes = set()
        self._ring = []  # sorted (hash, node) pairs
        for node in nodes:
            self.add_node(node)

    def add_node(self, node):
        if node in self.nodes:
            return
        self.nodes.add(node)
        for point in self._points(node):
            bisect.insort(self._ring, (point, node))

    def remove_node(self, node):
        """Raise KeyError if `node` is not on the ring."""
        self.nodes.remove(node)
        self._ring = [entry for entry in self._ring if entry[1] != node]

    def get_node(self, string_key):
        """Return the first node clockwise from the key, or None if there are none."""
        if not self._ring:
            return None
        index = bisect.bisect_left(self._ring, (self._hash(string_key),))
        return self._ring[index % len(self._ring)][1]  # wrap past the top

    def _points(self, node):
        return (self._hash(f"{node}#{i}") for i in range(self.replicas))

    @staticmethod
    def _hash(key):
        # MD5 is used for distribution, not security.
        return int.from_bytes(hashlib.md5(key.encode("utf-8")).digest(), "big")
