"""B+ tree: a shallow, wide search tree with linked leaves (in memory)."""

import bisect


class _Node:
    def __init__(self, leaf):
        self.leaf = leaf
        self.keys = []
        self.children = []  # internal nodes: len(keys) + 1 subtrees
        self.values = []    # leaves: one value per key
        self.next = None    # leaves: the leaf to the right


class BPlusTree:
    def __init__(self, order=32):
        """`order` is the most children an internal node may have."""
        if order < 3:
            raise ValueError("order must be at least 3")
        self.order = order
        self.root = _Node(leaf=True)
        self._size = 0

    def __len__(self):
        return self._size

    def get(self, key, default=None):
        leaf = self._leaf_for(key)
        index = bisect.bisect_left(leaf.keys, key)
        if index < len(leaf.keys) and leaf.keys[index] == key:
            return leaf.values[index]
        return default

    def insert(self, key, value):
        split = self._insert(self.root, key, value)
        if split:  # the root split, so the tree grows one level
            separator, right = split
            root = _Node(leaf=False)
            root.keys, root.children = [separator], [self.root, right]
            self.root = root

    def range(self, low, high):
        """Yield (key, value) for low <= key <= high, in key order."""
        leaf = self._leaf_for(low)
        while leaf:
            for key, value in zip(leaf.keys, leaf.values):
                if key > high:
                    return
                if key >= low:
                    yield key, value
            leaf = leaf.next

    def _leaf_for(self, key):
        node = self.root
        while not node.leaf:
            node = node.children[bisect.bisect_right(node.keys, key)]
        return node

    def _insert(self, node, key, value):
        """Insert below `node`; return (separator, new right sibling) if it split."""
        if node.leaf:
            index = bisect.bisect_left(node.keys, key)
            if index < len(node.keys) and node.keys[index] == key:
                node.values[index] = value
                return None
            node.keys.insert(index, key)
            node.values.insert(index, value)
            self._size += 1
        else:
            index = bisect.bisect_right(node.keys, key)
            split = self._insert(node.children[index], key, value)
            if split:
                node.keys.insert(index, split[0])
                node.children.insert(index + 1, split[1])
        if len(node.keys) < self.order:
            return None
        return self._split(node)

    @staticmethod
    def _split(node):
        middle = len(node.keys) // 2
        right = _Node(node.leaf)
        if node.leaf:  # the separator is copied up and stays in the leaf
            right.keys, node.keys = node.keys[middle:], node.keys[:middle]
            right.values, node.values = node.values[middle:], node.values[:middle]
            right.next, node.next = node.next, right
            return right.keys[0], right
        separator = node.keys[middle]  # internal separators move up
        right.keys, node.keys = node.keys[middle + 1:], node.keys[:middle]
        right.children = node.children[middle + 1:]
        node.children = node.children[:middle + 1]
        return separator, right
