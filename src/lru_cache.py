"""Least-recently-used cache: a hash map plus a doubly linked list."""


class _Entry:
    __slots__ = ("key", "value", "prev", "next")

    def __init__(self, key=None, value=None):
        self.key, self.value = key, value
        self.prev = self.next = self


class LRUCache:
    def __init__(self, capacity):
        if capacity < 1:
            raise ValueError("capacity must be at least 1")
        self.capacity = capacity
        self._entries = {}
        # A circular list: the sentinel's next is newest, its prev is oldest.
        self._sentinel = _Entry()

    def __len__(self):
        return len(self._entries)

    def __contains__(self, key):
        """Membership alone does not count as a use."""
        return key in self._entries

    def get(self, key, default=None):
        entry = self._entries.get(key)
        if entry is None:
            return default
        self._unlink(entry)
        self._link_newest(entry)
        return entry.value

    def put(self, key, value):
        entry = self._entries.get(key)
        if entry is not None:
            entry.value = value
            self._unlink(entry)
        else:
            if len(self._entries) == self.capacity:
                oldest = self._sentinel.prev
                self._unlink(oldest)
                del self._entries[oldest.key]
            entry = self._entries[key] = _Entry(key, value)
        self._link_newest(entry)

    @staticmethod
    def _unlink(entry):
        entry.prev.next, entry.next.prev = entry.next, entry.prev

    def _link_newest(self, entry):
        entry.prev, entry.next = self._sentinel, self._sentinel.next
        entry.prev.next = entry.next.prev = entry
