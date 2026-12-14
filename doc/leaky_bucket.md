# Leaky bucket

A rate limiter pictured as a bucket with a hole: requests pour water in, and it
drains at a constant rate. A request that would overflow the bucket is refused.

## How it works

`try_pour` first drains the amount that has leaked since the previous call, then
adds the new quantity if it fits.

This is the *meter* variant. It makes the same accept-or-refuse decisions as a
[token bucket](token_bucket.md) of equal capacity and rate, counting used space
instead of remaining tokens. The other variant, a *queue*, delays requests and
releases them at a steady pace; it is not implemented here.

## Example

```python
from leaky_bucket import LeakyBucket

now = [0.0]
bucket = LeakyBucket(capacity=10, leak_rate=2, clock=lambda: now[0])

assert bucket.try_pour(10)
assert not bucket.try_pour(1)  # full
now[0] = 1.0
assert bucket.try_pour(2)      # two units have drained
```

## Cost

O(1) time and space per bucket. Calls are thread-safe.

## Source

```python
{{#include ../src/leaky_bucket.py}}
```

## In Go

`LeakyBucket` in [`capstone/limiter`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/limiter) is given the time instead of
reading a clock, and tells a refused caller how long to wait. With equal
settings it accepts the same requests as the token bucket there.
