# LRU cache

A fixed-size cache that, when full, evicts whatever was used longest ago.

## How it works

A dictionary finds an entry by key. A doubly linked list keeps entries in order
of use. Reading or writing a key moves it to the front, and eviction removes the
entry at the back. A sentinel node closes the list into a circle, which removes
every empty-list special case.

## Example

```python
from lru_cache import LRUCache

cache = LRUCache(2)
cache.put("a", 1)
cache.put("b", 2)
cache.get("a")     # "a" is now the most recent
cache.put("c", 3)  # so "b" is evicted
assert "a" in cache and "c" in cache and "b" not in cache
```

## Cost

`get` and `put` are O(1).

## Limitations

Not thread-safe. In production Python, use `functools.lru_cache` or
`OrderedDict`; this shows what they do.

## Source

```python
{{#include ../src/lru_cache.py}}
```

## In Go

[`capstone/lru`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lru) is the same design with type parameters, on the
standard library's linked list. The [broker](broker.md), the
[gateway](gateway.md) and the B+ tree's page cache use it.
