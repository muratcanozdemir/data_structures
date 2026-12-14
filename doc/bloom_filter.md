# Bloom filter

A Bloom filter is a set that answers "definitely not present" or "probably
present", using far less memory than storing the items.

## How it works

The filter is an array of bits, all zero at first. `add` hashes the item with
several functions and sets the bit at each resulting position. A membership test
checks the same positions: if any bit is zero the item was never added. If all
are one, it was added, or other items happened to set those bits.

Python integers have no fixed width, so one integer serves as the bit array:
`|` with `1 << index` sets a bit and `>> index & 1` reads it.

## Example

```python
from simple_bloom_filter import BloomFilter

bloom = BloomFilter(size=1000)
bloom.add("example")
assert "example" in bloom
assert "something else" not in bloom  # could be True, but only rarely
```

## Choosing the size

With *m* bits, *k* hash functions and *n* items, the false-positive rate is about
(1 − e<sup>−kn/m</sup>)<sup>k</sup>. For 1,000 bits, 2 hashes and 100 items that
is roughly 3%. The best *k* for a given size is (*m*/*n*) ln 2.

## Limitations

Items cannot be removed, because a bit may be shared. Updating one large Python
integer copies it, so `add` is O(*m*); a `bytearray` is better for big filters.

## Source

```python
{{#include ../src/simple_bloom_filter.py}}
```

## In Go

[`capstone/bloom`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/bloom) is sized from the number of items and the false
positive rate wanted, and its bits can be stored and loaded again. The
[search engine](search.md) remembers queued addresses with it, and each table of
the [LSM tree](lsm_tree.md) carries one.
