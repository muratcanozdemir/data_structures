"""Skip list: a sorted map balanced by coin flips instead of rotations."""

import random


class _Node:
    def __init__(self, key, value, level):
        self.key, self.value = key, value
        self.next = [None] * level  # one forward pointer per level


class SkipList:
    MAX_LEVEL = 32

    def __init__(self, seed=None):
        self._random = random.Random(seed)
        self._head = _Node(None, None, self.MAX_LEVEL)
        self._level = 1
        self._size = 0

    def __len__(self):
        return self._size

    def __iter__(self):
        """Yield (key, value) pairs in key order."""
        node = self._head.next[0]
        while node:
            yield node.key, node.value
            node = node.next[0]

    def get(self, key, default=None):
        node = self._predecessors(key)[0].next[0]
        return node.value if node and node.key == key else default

    def insert(self, key, value):
        before = self._predecessors(key)
        node = before[0].next[0]
        if node and node.key == key:
            node.value = value
            return
        level = self._random_level()
        self._level = max(self._level, level)
        node = _Node(key, value, level)
        for i in range(level):
            node.next[i], before[i].next[i] = before[i].next[i], node
        self._size += 1

    def delete(self, key):
        """Return True if the key was present."""
        before = self._predecessors(key)
        node = before[0].next[0]
        if not node or node.key != key:
            return False
        for i in range(len(node.next)):
            before[i].next[i] = node.next[i]
        self._size -= 1
        return True

    def _predecessors(self, key):
        """For each level, the last node whose key is smaller than `key`."""
        before = [self._head] * self.MAX_LEVEL
        node = self._head
        for i in reversed(range(self._level)):
            while node.next[i] and node.next[i].key < key:
                node = node.next[i]
            before[i] = node
        return before

    def _random_level(self):
        level = 1
        while level < self.MAX_LEVEL and self._random.random() < 0.5:
            level += 1
        return level
