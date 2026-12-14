# Token bucket

A rate limiter that permits bursts while holding the long-run average down.

## How it works

The bucket starts full with `capacity` tokens and gains `fill_rate` tokens per
second, never exceeding `capacity`. A request takes tokens; if there are not
enough it is refused and nothing is taken.

Refills are computed lazily from the time elapsed since the previous call, so no
timer is needed. The clock is monotonic (unaffected by system clock changes) and
can be replaced in tests.

## Example

```python
from token_bucket import TokenBucket

now = [0.0]
bucket = TokenBucket(capacity=10, fill_rate=1, clock=lambda: now[0])

assert bucket.try_consume(10)     # a full burst
assert not bucket.try_consume(1)  # empty
now[0] = 3.0
assert bucket.try_consume(3)      # three seconds, three tokens
```

## Cost

O(1) time and space per bucket. Calls are thread-safe.

## Limitations

State lives in one process; limiting across servers needs a shared store. For
the contrast with the other limiter, see [Leaky bucket](leaky_bucket.md).

## Source

```python
{{#include ../src/token_bucket.py}}
```

## In Go

[`capstone/limiter`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/limiter) is given the time instead of reading a clock,
and tells a refused caller how long to wait. Each request costs one token. The
[gateway](gateway.md), the [broker](broker.md) and the crawler use it.
