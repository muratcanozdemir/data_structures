# Capstone: FM-index

> **Patterns:** none from [the list](patterns.md)

How many times does a phrase occur in a gigabyte of text, and where? Scanning
takes time proportional to the text. A search engine's inverted index answers
for *words* and cannot find half of one. A **suffix array**, the sorted list of
every suffix of the text, answers for any substring by binary search, but takes
four to eight bytes for every byte of text. The **FM-index** (Ferragina and
Manzini, 2000) answers the same questions in a space close to the text's own, and
does not need the text: it can give back any part of it. Genome aligners such as
Bowtie and BWA are built on it, since a human genome is three billion letters
and a laptop must hold its index.

`fmindex` builds one from three parts that are useful alone.

## Run it

From `capstone/`:

```sh
go test -race ./fmindex
go run ./cmd/fmindex -save book.idx ../doc/introduction.md "capstone" "lock"
go run ./cmd/fmindex -load book.idx "capstone"   # the file is no longer read
```

```go
x := fmindex.Build(text, 32)
x.Count([]byte("the"))           // how many, without finding them
x.Locate([]byte("the"))          // where, in increasing order
x.Extract(100, 140)              // text[100:140], read out of the index
```

## Rank and select

Everything rests on one question: how many ones are there among the first `i`
bits (**rank**), and its inverse, where is the `k`-th one (**select**)?
`BitVector` keeps a running total for each block of 512 bits, so a rank adds
that total to the ones in at most seven words and part of one, counted with the
processor's population-count instruction.

```go
{{#include ../capstone/fmindex/bitvector.go:rank}}
```

The totals cost 32 bits for every 512, six percent. Select binary-searches the
totals, then scans one block, in time logarithmic in the vector's length, which
is slower than the constant-time structures of the literature and does not
matter here, since the search path below uses only rank.

## A sequence that can be ranked

The same question for bytes: how many `e`s are there before position `i`?
A `Wavelet` answers it. It is a wavelet **matrix**, the pointer-free form of the
wavelet tree: one bit vector per bit of the byte, from the top. Level one holds
every byte's top bit, and the sequence is then stably sorted by that bit, zeros
first. Level two holds the second bit of the sorted sequence, and so on. To
rank `c`, follow its bits down: at each level the question "how many before
`i`?" becomes "how many of those had my next bit?", asked of the next vector,
which maps the range into the zeros or the ones. Eight levels, two ranks each.
Access and select are the same walk, forward and backward.

## Sorting suffixes in linear time

`SuffixArray` sorts them by induced sorting (SA-IS). Call a suffix *S-type* if it
is smaller than the one after it, and *L-type* if larger. The S-types that follow
an L-type are the **corners**. The sort order of the corners decides everything:
given them in their place at the ends of their buckets (one bucket per first
byte), a left-to-right sweep puts each L-type suffix right after the suffix that
follows it, and a right-to-left sweep does the same for the S-types.

```go
{{#include ../capstone/fmindex/sais.go:induce}}
```

The corners are sorted by sorting the stretches of text between them, naming the
stretches, and sorting the *string of names*, which is at most half as long: by
the same algorithm, called on itself. A pass of induction sorts the stretches
to begin with; a second, started from the corners in their true order, sorts
everything. Time and extra space are linear, where sorting suffixes by comparing
them takes quadratic time on a text like `aaaa…`.

## The transform

Write the suffixes in order, and under each the byte that comes **before** it.
That column is the **Burrows-Wheeler transform**. For "banana" with an end marker
`$`:

```
$        a       <- the suffix "$" is preceded by the last "a"
a$       n
ana$     n
anana$   b
banana$  $       <- the suffix at position 0 has no byte before it
na$      a
nana$    a
```

The column has long runs, because suffixes that share a start were mostly
preceded by the same few bytes (this is why bzip2 compresses well), and it can be
undone. The *i*-th occurrence of a byte in the last column is the same byte as
the *i*-th occurrence of it in the sorted first column: rows are in the same
order whether the byte leads the suffix or trails it. So `LF(row)`, the row of
the suffix that begins one byte earlier, is the count of rows that begin with a
smaller byte, plus the rank of this byte in the column up to this row. Only the
column and a table of 256 counts are stored. The end marker is not a byte, so
its row is kept apart and the rank adjusts for it, and any byte value, `0`
included, can be in the text.

## Searching backwards

The rows whose suffix begins with a pattern are adjacent, so they form a range.
Start with all rows, and take the pattern from its last byte. Given the range
for a suffix `P`, the range for `cP` is the rows of `c`-bytes in the column that
fall inside it, mapped by `LF`:

```go
{{#include ../capstone/fmindex/fmindex.go:backward}}
```

Two ranks per byte of pattern, whatever the text's length. The count is the
width of the range, found without visiting a match.

To say *where*, a row has to be turned into a text position. Keeping all of
them is the suffix array again. Instead one in `rate` positions is kept (those
divisible by it, marked in a bit vector), and a row walks `LF` back, one byte
earlier at each step, until it reaches a marked row, and adds the steps taken.
At most `rate - 1` steps are needed, since one in `rate` of the text positions
is a multiple. `Extract` is the same walk the other way: it starts at the first
kept position after the end of the wanted text, whose row is stored, and
emits the column's byte at each step, which is the byte before the suffix.

## What the tests show

- `SuffixArray` equals the result of sorting every suffix, on texts chosen to
  hurt: one repeated byte, a repeated short word, every byte value, two letters,
  four, and nothing at all.
- Rank, select and access of the bit vector and the wavelet matrix are checked at
  every position against counting, at lengths on either side of the word and the
  block, and at four densities.
- `Count`, `Locate` and `Extract` are compared to a scan, for patterns taken from
  the text, for patterns with one byte changed (nearly in the text), and for the
  empty one, at three sampling rates.
- A fuzz target does the same on any bytes it makes up.
- An index saved and loaded answers as before, and damage to the saved bytes is
  an error, never a wrong answer or a panic.

On this book's own text (315 kB) the index is 2.2 times the text with every
eighth position kept, 1.5 times at one in 32, and 1.3 times at one in 128. The
shortfall against the textbook "smaller than the text" is the wavelet matrix: it
keeps eight bit vectors where a compressed one keeps about as many bits as the
text has entropy.

## Assumptions and choices

**What it assumes**

- The text fits in memory, and in 31 bits: positions are `int32`.
- The text does not change. There is no insertion; a changed text is
  indexed again.

**Choices made**

- **A wavelet matrix over bytes**, not a Huffman-shaped tree over the alphabet
  of the text. The shaped tree does fewer ranks for common bytes and stores
  fewer bits. The matrix is simpler and has the same answers.
- **Plain bit vectors.** The entropy-compressed ones of Raman, Raman and Rao
  would bring the index below the text, and take a chapter of their own.
- **One sampling rate** for `Locate` and `Extract`, which the caller chooses: the
  time of each grows with it and the room shrinks.
- **The index is a gob** of the column and the samples, sealed with a checksum
  by the command. The counts of the bit vectors are worked out on loading,
  which is faster than storing them.

## Limitations

Exact matches only: no wildcards, no mismatches (those are searches over the
same ranges, branching at each byte), and no regular expressions. There is no
construction for texts larger than memory, and `Locate` walks `rate/2` steps on
average for each match, each of which is eight ranks, which is much slower than
a suffix array for a pattern with a million matches. No benchmark is given: on a
machine shared with other jobs the numbers would mean nothing.
