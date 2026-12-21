# Capstone: Learned index

> **Patterns:** none from [the list](patterns.md)

A sorted array is searched by halving: compare with the middle key, go to the
half that may hold the key, and again. That takes about log2(n) comparisons,
18 for 200,000 keys, whatever the keys are. But the keys are not whatever
they are. If they are 1000, 1010, 1020 and so on, the key at position *i* is
`1000 + 10i`, and the position of a key is `(key - 1000) / 10`, with no
search. A **learned index** (Kraska and others, 2018) takes this literally: a
sorted array is a function from key to position (the cumulative distribution of
the keys, scaled), a model can be fitted to it, and a lookup is a guess from the
model and a short search around the guess for the distance that it may be wrong
by.

Two indexes are here, and a set made of one of them:

- **`PGM`** (Ferragina and Vinciguerra, 2020) is piecewise linear, and a guess
  is never off by more than a chosen `eps`.
- **`RMI`**, the recursive model index of the original paper, has two stages of
  lines, and guesses with no bound beforehand, only a measured one.
- **`Dynamic`** takes insertions, which neither does, with a buffer.

## Run it

From `capstone/`:

```sh
go test -race ./learned
go run ./cmd/learned -n 200000
```

```go
p, err := learned.NewPGM(keys, 32)  // keys: strictly increasing []uint64
pos, found := p.Search(k)           // the first position whose key is not below k
p.Ascend(k, func(key uint64) bool { return true })

m, err := learned.NewRMI(keys, 2000) // 2000 leaf models
d, _ := learned.NewDynamic(32)       // a set that takes Insert
d.Insert(k); d.Contains(k)
```

The command builds 200,000 keys of four kinds, and counts what each index
costs. *Cost* is keys compared in a lookup (the keys of the array, and of the
lines above it), averaged over looking up every key, and the worst of them;
*bytes* is what the lines or models take, not counting the keys they index.

```text
keys        index            bytes    B/key    mean  worst lines
sequential  binary               0     0.00   18.00     18     -
sequential  pgm eps=4           24     0.00    2.00      2     1
sequential  pgm eps=32          24     0.00    2.00      2     1
sequential  pgm eps=256         24     0.00    2.00      2     1
sequential  rmi              64024     0.32    2.00      2  2000
uniform     binary               0     0.00   18.00     18     -
uniform     pgm eps=4        86544     0.43   10.63     12  3587
uniform     pgm eps=32        1800     0.01   10.00     11    74
uniform     pgm eps=256         24     0.00    8.84      9     1
uniform     rmi              64024     0.32    3.73      6  2000
lognormal   binary               0     0.00   18.00     18     -
lognormal   pgm eps=4        86928     0.43   12.87     14  3581
lognormal   pgm eps=32        2544     0.01   13.63     16   103
lognormal   pgm eps=256        672     0.00   13.88     15    27
lognormal   rmi              63992     0.32    9.47     15  1999
bursts      binary               0     0.00   18.00     18     -
bursts      pgm eps=4        88848     0.45   10.26     11  3650
bursts      pgm eps=32        2736     0.01   10.08     11   113
bursts      pgm eps=256       1224     0.01   13.46     14    50
bursts      rmi              63896     0.32    7.58     12  1996
```

*Sequential* keys are one line. *Uniform* ones are random 64-bit numbers: a line
is the right model on the whole, but each key is off the line by a random
amount of the order of the square root of n, so a line needs `eps` of a few
hundred, or many lines for a small one. *Lognormal* has a long tail, which no
single line follows. *Bursts* are 50 runs of keys, far apart.

What the table shows, and what it does not:

- **Room.** Where the keys are regular the index is tens to thousands of bytes
  for 200,000 keys (24 bytes for evenly spaced ones), and a tree over the same keys would
  take a good part of the keys' own size again.
- **The cost of a lookup is not the window alone.** `pgm eps=4` has a window of
  11 positions and still takes ten comparisons on uniform keys, because it has
  three levels of lines (3,587 lines, then 18, then 1) and each searches a
  window. A smaller `eps` is not faster once it has more levels to search; it
  takes more room and more levels. With `eps=256` there is one line and one
  window of about 440 positions: nine comparisons.
- **The RMI compares fewer keys on average than the PGM**, on all three keys that
  are not evenly spaced, in 64 KB of models (2,000 leaves) against the PGM's
  few hundred bytes to 87 KB. It searches one window in the array, and the PGM one
  at each level. But nothing bounds it: on *bursts* its worst lookup is 12
  comparisons against 11 for the PGM with `eps=32`, and on keys that a line fits
  worse, a leaf's window is the error of its worst key, not of the one looked up.
- **Time is not shown.** Comparisons are what a machine-independent count can
  give, and a learned index's gain in time is claimed to come in part from fewer cache
  misses: the lines are few and can stay in cache, and a window is a short run of
  neighbouring keys. The numbers say how much work, not how long.

## The PGM-index

### The lines

A **segment** is a line from its first key and its first position, with a
slope, and every key it covers is placed by it within `eps` positions of where
it is. Where the keys do not follow a line within that, a new segment starts.

The fit is a sweep: the first point of a segment is on the line, and every
later point (key, position) narrows the **cone** of slopes that stay within
`eps` of all the points so far, to the greatest of the lower bounds
`(dy - eps) / dx` and the least of the upper bounds `(dy + eps) / dx`. The
segment ends at the point that would empty the cone, and its slope is the middle
of the cone before it. The slope is never negative, so that a line never
guesses that a larger key is earlier.

This is the *shrinking cone* of the FITing-tree (Galakatos and others, 2019).
The PGM paper's fit finds the fewest segments that can be had for an `eps`, with a
convex hull of the points, and the cone can need more. It is simpler, and the
lookup is the same.

### Levels

The segments' first keys are themselves a sorted array of keys, so the same fit
makes lines over them, and again, until there is one line. A lookup begins at
that line and goes down:

```text
seg := the one line at the top
for each level from the top:
    guess := the line's guess for key, held to the span of the line
    search the window guess ± (error of the level) in the level below for
        the last line whose first key is not above key
    that is the next line
in the keys: the same window, for the first key not below key
```

*Held to the span of the line* is a point easy to miss. A key between the
last key of one line and the first key of the next goes to the first
line, which, past its own keys, goes on up its slope and says something
nonsensical. The line does not guess past where the next one begins, and
within its span the bound holds, since the lines are never decreasing: a key
that lies between two keys that the line places within `eps` is placed between
the two guesses.

### The error

`eps` is the bound in exact arithmetic. The guesses are computed in `float64`, which has
53 bits of mantissa, and keys have 64. The distance from a segment's first key
is the thing multiplied, and it is exact if it is below 2^53, and rounded, by a
relative 2^-53, if it is not. So after the fit, each level **measures** its
largest error with the real `predict`, and the windows use that number (`Err`)
and not `eps`. The tests check that it is never over `eps + 1`, including for
keys at the very top of the range. (That test found a fault in the first version of
the fit: it narrowed the cone with the point that emptied it before checking, and took
the slope from an empty cone, so that the error was 3 for an `eps` of 1.)

The same function holds the guess to 2^53 before turning it to an integer. A key
far past a segment's end, such as the largest 64-bit number, times a slope of
a few, can be more than an `int` holds, and Go does not say what the conversion
gives then. (The first version of the tests found that too, with an answer one
too low for a key above all others.)

## The RMI

A line, fitted by least squares to the whole array (keys scaled to 0 to 1),
chooses one of `m` leaves, by where it says the key is (position times `m`
over `n`). Each leaf has a line fitted to the keys that went to it, and the
largest errors it made, above and below, on those keys.

A lookup guesses with the leaf's line and searches between the errors. This
is where the RMI differs from the PGM, and where the original paper was
vague: *a key that is not in the array can lie outside the window*, since the
errors are of the keys that were fitted, and a key that is between them, or
that goes to a leaf which has none, was never measured. So the lookup checks:
if the answer is at an edge of the window, it looks one key past it, and if
the answer is there, it goes on by doubling steps until the answer is
bracketed, and then searches. The answer is always right, and a bad fit costs
only time, in a gallop. The test on keys in eight bursts, with two leaves, makes
the windows hundreds of positions wide and checks every lookup.

## A set that takes insertions

Neither can take a key, since a new key moves all the positions after it, and
every line after it is wrong. `Dynamic` keeps the new keys in a small sorted
buffer and looks in both. When the buffer has an eighth as many keys as the
index (at least 32), the two are merged and the lines fitted again. An
insertion costs a slice insertion into the buffer and, now and then, a rebuild
that is linear in the set. The rebuild comes once in an eighth of the set's size
of insertions, so it costs a constant for each insertion, amortised.

The PGM paper's own dynamic index is a logarithmic series of indexes, as in the
[LSM tree](lsm_tree.md), so that a rebuild is of a part. This one is the simplest
that works, and its worst insertion is a rebuild of everything.

## How it is tested

- **Against binary search**, in six key spaces: evenly spaced, random in 64 bits,
  small numbers, lognormal, in eight bursts, and the top of the 64-bit range;
  for sets of 1, 2, 5, 100 and 5,000 keys, `eps` of 1, 2, 8 and 64, and 1, 7,
  100 and 4,000 leaves. The questions are the keys, those one above and one
  below them, 0 and the largest key, and random numbers. Every answer, the
  position and whether the key is there, is compared with `sort.Search`.
- **The bound**: the measured error of a PGM is at most `eps + 1`, and the
  top level is one segment.
- **The cost is bounded**: for every question, the keys compared are at most the number of
  levels times the log of the window, plus one for each.
- **Shape**: evenly spaced keys are a single line, and a larger `eps` gives
  strictly fewer lines.
- **A bad fit**: an RMI with two leaves on bursts is right, with a window at
  least ten times the PGM's.
- **The set** against a map, for 20,000 insertions of keys of widely different sizes: every
  `Insert` says whether the key was new, and `Len`, `Contains` and `Ascend` are
  compared with the model's, while merges happen.
- **A fuzz target** reads keys and a question from bytes, builds both indexes with
  a precision taken from a byte, and compares every question with binary search.

## Assumptions and choices

**What it assumes**

- Keys are unsigned 64-bit integers, strictly increasing. Equal keys are an error
  (`ErrOrder`), since a position cannot be told for them from a line. Strings
  would need a map to numbers that keeps their order, which is what some learned
  indexes for strings do, and what this one leaves out.
- A built index is read-only, so that any number of goroutines can search it. A `Dynamic`
  is not safe for concurrent use.

**Choices made**

- **The shrinking cone, not the optimal fit.** Described above.
- **The error is measured and not trusted**, because of floating point.
- **The RMI is checked and widened**, so that it is correct for any key.
- **Segments are 24 bytes** (a key, a slope and a position) for the count in
  the table, and an RMI leaf 32, counted and not measured.

## Limitations

There is no delete, and no update of a value: the indexes are of keys, and the
position is into an array that the caller keeps. The dynamic set rebuilds as a
whole. The fit is greedy. The RMI has two stages with lines for both, where the
paper allows deeper ones and small networks, and chooses the number of leaves by
being told. There is no comparison in time, for the reason given above; the
numbers of the table show work and room, and a reader who wants times should
run `go test -bench` on their own keys, which is what a learned index is
for: it does well or badly according to the data, and the first thing to know
about a data set is whether a line follows it.
