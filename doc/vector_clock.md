# Vector clocks

Wall clocks disagree between machines. Vector clocks instead record *causality*:
whether one event could have influenced another.

## How it works

Each node counts its own events and remembers the highest count it has heard
from every other. A message carries the sender's clock, and the receiver merges
it before counting the receipt.

Clock A is *before* B if no entry of A exceeds B's and they differ. If each has
an entry the other lacks, the events are **concurrent**: neither knew of the
other, which is how replicated stores detect conflicting writes.

## Example

```python
from vector_clock import VectorClock

write = VectorClock().tick("alice")
reply = write.tick("bob")      # bob saw the write
other = write.tick("carol")    # carol saw it too, but not bob's reply
assert write.compare(reply) == "before"
assert reply.compare(other) == "concurrent"
```

## Limitations

A clock grows with the number of nodes that have ever written.

## Source

```python
{{#include ../src/vector_clock.py}}
```
