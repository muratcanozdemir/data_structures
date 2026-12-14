# Geohash

A geohash turns a latitude and longitude into a short string. Locations that
share a prefix lie in the same cell, so an ordinary string index can find nearby
places.

## How it works

Start with the whole world. Alternately halve the longitude range and the
latitude range, writing a 1 when the point is in the upper half and a 0 when it
is in the lower. Every five bits become one character of a 32-symbol alphabet
(digits and letters without `a`, `i`, `l`, `o`).

## Example

```python
from geohash import geohash

assert geohash(37.4219999, -122.0840575) == "9q9hv"
assert geohash(57.64911, 10.40744, precision=11) == "u4pruydqqvj"
```

## Precision

| Characters | Approximate cell size at the equator |
|---|---|
| 3 | 156 km × 156 km |
| 5 | 4.9 km × 4.9 km |
| 7 | 153 m × 153 m |
| 9 | 4.8 m × 4.8 m |

## Limitations

Nearby points do not always share a prefix: two points either side of a cell
boundary can differ from the first character. Proximity searches should also
check the eight neighbouring cells. Decoding and neighbour lookup are not
implemented.

## Source

```python
{{#include ../src/geohash.py}}
```

## In Go

[`capstone/geohash`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/geohash) is the same algorithm, used by the
[proximity service](proximity.md).
