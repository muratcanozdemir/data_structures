"""Binary min-heap stored in a list."""


class MinHeap:
    def __init__(self, items=()):
        self._items = list(items)
        # Sifting from the last parent upwards builds the heap in O(n).
        for index in reversed(range(len(self._items) // 2)):
            self._sift_down(index)

    def __len__(self):
        return len(self._items)

    def push(self, item):
        self._items.append(item)
        self._sift_up(len(self._items) - 1)

    def peek(self):
        if not self._items:
            raise IndexError("peek at an empty heap")
        return self._items[0]

    def pop(self):
        """Remove and return the smallest item."""
        if not self._items:
            raise IndexError("pop from an empty heap")
        smallest = self._items[0]
        last = self._items.pop()
        if self._items:
            self._items[0] = last
            self._sift_down(0)
        return smallest

    def _sift_up(self, index):
        items = self._items
        item = items[index]
        while index:
            parent = (index - 1) // 2
            if not item < items[parent]:
                break
            items[index] = items[parent]
            index = parent
        items[index] = item

    def _sift_down(self, index):
        items = self._items
        item, size = items[index], len(items)
        while (child := 2 * index + 1) < size:
            if child + 1 < size and items[child + 1] < items[child]:
                child += 1
            if not items[child] < item:
                break
            items[index] = items[child]
            index = child
        items[index] = item
