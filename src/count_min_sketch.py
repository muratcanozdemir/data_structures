"""Count-min sketch: approximate frequencies in fixed memory."""

import hashlib


class CountMinSketch:
    def __init__(self, width=2000, depth=5):
        if width < 1 or depth < 1:
            raise ValueError("width and depth must be positive")
        self.width, self.depth = width, depth
        self.rows = [[0] * width for _ in range(depth)]

    def add(self, item, count=1):
        if count < 0:
            raise ValueError("count must not be negative")
        for row, column in zip(self.rows, self._columns(item)):
            row[column] += count

    def estimate(self, item):
        """Never less than the true count; collisions can only add to it."""
        return min(row[c] for row, c in zip(self.rows, self._columns(item)))

    def merge(self, other):
        """Add another sketch of the same shape, as if both saw one stream."""
        if (self.width, self.depth) != (other.width, other.depth):
            raise ValueError("sketches differ in shape")
        for mine, theirs in zip(self.rows, other.rows):
            for column, count in enumerate(theirs):
                mine[column] += count

    def _columns(self, item):
        data = item.encode("utf-8")
        return [
            int.from_bytes(
                hashlib.blake2b(data, digest_size=8, salt=row.to_bytes(8, "big")).digest(),
                "big",
            ) % self.width
            for row in range(self.depth)
        ]
