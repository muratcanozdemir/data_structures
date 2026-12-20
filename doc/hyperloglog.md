# HyperLogLog

Counts *distinct* items, such as unique visitors, without remembering them.

## How it works

Hash each item. Seeing a hash that starts with *r* zeros suggests about 2<sup>r</sup>
distinct items have gone by. One such observation is very noisy, so the first
bits of the hash pick one of many registers, each keeping its own maximum, and
the registers are averaged harmonically. Small counts use the number of empty
registers instead.

Merging takes the larger of each pair of registers, which gives exactly the
sketch of the combined stream.

## Example

```python
from hyperloglog import HyperLogLog

visitors = HyperLogLog(precision=12)  # 4 KiB
for i in range(10_000):
    visitors.add(f"user-{i % 5_000}")
assert 4_700 < visitors.count() < 5_300
```

## Accuracy

The standard error is about 1.04/√*m* for *m* registers: 1.6% at 4,096.

## Source

```python
{{#include ../src/hyperloglog.py}}
```

## In Go

`HyperLogLog` in [`capstone/sketch`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/sketch) is a slice of 4096 registers,
so it can be sent as it is and merged. The [gateway](gateway.md), the
[search engine](search.md) and the [SQL database](sql_database.md) use the
package.
