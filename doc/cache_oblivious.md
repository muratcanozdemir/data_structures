# Capstone: Cache-oblivious layouts

> **Patterns:** none from [the list](patterns.md)

A computer has a small fast memory and a large slow one, and moves data between
them in blocks, not words: reading one word takes the 64 bytes (a cache line)
or the 4 KB (a page, or a disk block) around it. What a program costs is then
less its operations than the blocks it fetches. A [B+ tree](bplus_tree.md) is
built for this: its nodes are the size of a block, so a search fetches
log_B(n) of them. But it is built for one *B*, and there are several in a
machine, at once, in the line, the page and the disk block.

A **cache-oblivious** structure (Frigo, Leiserson, Prokop and Ramachandran,
1999) is laid out so that it is good for every block size and every memory size
at once, without being told either. It works because of a recursive shape:
whatever *B* is, there is a level of the recursion where the pieces are about a
block large, and the pieces above and below it are no worse.

Three are here, with the cache that counts them:

- **`Tree`**, a static search tree in three layouts: sorted, by levels, and in
  van Emde Boas order.
- **`Transpose`**, which turns a matrix on its side by halving.
- **`PMA`**, a packed-memory array: an ordered set in an array with gaps, which
  takes insertions and is still scanned a block at a time.

## Run it

From `capstone/`:

```sh
go test -race ./oblivious
go run ./cmd/oblivious -n 262144
```

```go
c := oblivious.NewCache(16, 4096)           // blocks of 16 words, 4096 words of memory
t, _ := oblivious.NewTree(keys, oblivious.VEB) // keys: strictly increasing []uint64
rank, found := t.Search(k, c)               // the words it reads are counted in c
oblivious.Transpose(a, b, rows, cols, c)    // b = a transposed
p := oblivious.NewPMA()
p.Insert(k); p.Delete(k); p.Contains(k, c)
p.Ascend(from, func(k uint64) bool { return true }, c)
fmt.Println(c.Misses())
```

A `nil` cache counts nothing, so each of these is also what it says without it.

## The cache that counts

The model is the **ideal cache**: a fast memory of *M* words in blocks of *B*,
that holds any *M/B* blocks, and when it needs room drops the one used least
recently. (The model has the best block dropped, which an algorithm cannot know;
least recent is within a factor of two of that for a cache twice the size, so the
orders of growth are the same.) `Cache.Touch(addr)` is a read of a word: a
*hit* if its block is held, and a *miss*, which fetches it, if not. The
structures say which words they read, and nothing else is counted, so the
numbers are of the layout and not of the machine or the compiler. It is the
[LRU cache](lru_cache.md) of the book, keyed by block.

The size of *B* is chosen by whoever runs the structure, not by the structure:
nothing in `Tree`, `Transpose` or `PMA` takes it.

## Search tree

A binary search tree over *n* keys has log2(n) levels. Where its nodes are in
memory is a choice, and the three layouts are three answers:

- **Sorted.** The array, searched by halving. The first few probes are far
  apart, each in its own block, and the last few, within *B* of each other, share
  one. It fetches about log2(n) - log2(B) blocks, which is log2(n/B): better than
  log2(n), but a long way from log_B(n) = log2(n) / log2(B).
- **By levels** (BFS), as a heap is stored. A node's children are 2i and 2i+1:
  fine for the top, which stays in the cache, and each level below is a block of
  its own. It fetches about log2(n) minus the levels held.
- **Van Emde Boas** (vEB). Cut the tree in half by height: the top half, then each
  of the trees that hang from it, left to right, each laid out so again. With
  seven keys:

```text
tree:     4          by levels:  4 2 6 1 3 5 7
        /   \
       2     6       vEB:        4 2 1 3 6 5 7
      / \   / \                  - ----- -----
     1   3 5   7               top, left tree, right tree
```

The order is made by `place`: the node's top `H/2` levels, then the `2^(H/2)`
trees below it, in order, each placed the same way. A lookup follows it down
(`sub`): through the top, which says which tree below, and into that.

Why it works. Go down the recursion to the pieces that have at most *B* words
and are the largest that do: their height is more than log2(B)/2 and at most
log2(B), since a piece is cut in two by height. Each lies in one stretch of
memory, so in at most two blocks. A path from the root to a leaf passes through
at most log2(n) / (log2(B)/2) = 2 log_B(n) of them, and fetches at most 4 log_B(n)
blocks. That holds for every *B*, with no *B* in the code: whatever it is, the
pieces of that size are there to be found.

Each lookup in a BFS or vEB tree goes the whole way down, to a leaf, since
the tree is perfect: a set of keys that is not 2^h - 1 is padded at its top end
with copies of its largest key. The first key not below *k* is found by going
left when *k* is not above a node's key (and remembering the node), and right
otherwise; with ties going left, a copy of the largest key is never found
before the real one. The tree has no pointers: the position of a node is
calculated in the recursion.

The command counts, for 262,144 keys and a cache of 16,384 words, the blocks
fetched in a lookup of a random key:

```text
search: 262144 keys of a word each, a cache of 16384 words; blocks fetched per lookup, of random keys
    B   sorted      bfs      veb     log_B(n)
    2     5.49     5.50     4.82        18.00
    8     5.46     5.47     3.07         6.00
   32     5.47     5.49     2.25         3.60
  128     5.45     5.49     1.92         2.57
```

*B* is the block, in words. The last column is log_B(n), what a tree built for
that block would fetch with no cache at all; the cache holds the top of every
layout, and the three do better than it says.

- **vEB wins at every block size**, and gains more the larger the block: 12%
  fewer fetches than the sorted array at B=2, 44% at 8, 59% at 32, 65% at 128.
  Each of those is a number that the layout was not given.
- **Sorted and BFS are the same at every block size**, about 5.5 fetches. A bigger
  block puts more words in a fetch, and leaves fewer blocks in the cache
  (16,384 / *B*): the first lowers the probes that miss by log2(*B*) and the
  second raises them by the same, so what is left is log2(n / M) = 4, and the
  rest is the cache's imperfect hold of the top. Neither layout gains from a
  larger block, where vEB does, since it has the probes of a block in one place.
- **vEB is below log_B(n) at the larger blocks**, 1.92 against 2.57 at B=128,
  since the cache holds its top pieces. The bound is of the order of growth,
  with a constant of up to 4 and no cache at all.

## Transpose

Turning an *n×n* matrix into its transpose reads `a[i][j]` and writes
`b[j][i]`. By rows, the reads run along a row, a block at a time, and the
writes run down a column of `b`, one block per write: a column of *n* blocks has
gone from the cache before the next row comes back to it, unless the cache has
*n* blocks to spare.

The recursive version halves the larger side of what is left to do, and does
each half, until it is one element. After enough halvings the part to do is
a square of *B*×*B* or so, which a cache of *B* blocks holds both in `a` and in
`b`: every block of the part is read once, and not again. That is the **tall
cache** assumption of the model, *M* of at least *B²*, which the command
respects.

```text
transpose: 512 by 512 words, a cache of 4096 words; blocks fetched
    B    by rows by halving      floor
    4     131072     131072     131072
   16     278528      32768      32768
   64     266240      16256       8192
```

The matrix is 512×512, a cache of 4096 words, and *floor* is every block of `a`
and of `b` fetched exactly once.

- With 4 words to a block, a column of the matrix is 512 blocks and the cache has
  1024, so the rows are fine and the two are equal at the floor.
- At 16 the cache has 256 blocks, and the rows fetch 8.5 times the blocks of the
  recursive version, which is exactly at its floor.
- At 64 the cache has 64 blocks, the rows 16 times more than the recursive
  version, and that is twice its floor (the cache is as tall as *B²*, but only
  just: the model's constants).

The same halving does matrix multiplication and an FFT, and a funnelsort
(Frigo and others; Brodal and Fagerberg) does sorting in the best number of
transfers, with the same trick; none of these is here.

## Packed-memory array

A sorted array is a perfect scan and an awful insert: a key put in the middle
moves everything after it. A tree has a fast insert and a scan that jumps from
node to node. A **packed-memory array** (Itai, Konheim and Rodeh, 1981) leaves
gaps, so that an insert moves a few keys to the nearest gap, and the keys are
still in one array in order, so a scan reads it a block at a time. It is the
base of a cache-oblivious B-tree (Bender, Demaine and Farach-Colton, 2000),
with a vEB tree on top of it to say where to go.

**The invariant.** The array is cut in *segments* of about log2 of its size,
and the segments are the leaves of a binary tree, of which each node is a
*window* of the array. A window of level *l* (leaves are 0, the root the highest,
*L*) is held to a density, the keys in it over its width, between a lower and an
upper bound, which go from the leaf to the root:

| | leaf (level 0) | root (level L) |
|---|---|---|
| upper | 1 | 3/4 |
| lower | 1/8 | 1/4 |

**Insert.** Find the place by a binary search over the slots, going right to the
next key when the middle is a gap, and put the key in its neighbour's segment. If the
segment can hold it, spread its keys evenly over it. If not, go up to the first
window that can hold it within its upper bound, and spread the keys of that over
the whole window, evenly: the gaps are made again where they are wanted. If the
root cannot, the array doubles and all of it is spread.

**Delete** is the same turned over: a window below its lower bound is spread out
again with its neighbours, and an array below 1/4 full halves.

**Why it is cheap.** A window of level *l* that has just been spread is at a
density that is a step from the bounds of the levels around it, so it takes
a good number of inserts, of the order of its width over *L*, to break one
again. The cost of spreading a window is its width. Each insert pays toward the
windows above it, of which there are log n, at a cost of log n for each: O(log² n)
moves, amortised, whatever the order of the keys. The array's own slots are
between 1/4 and 3/4 full, so a scan reads at most four times what a packed array
does.

```text
packed-memory array: 262144 keys added; keys written to make room, for each
order          pma/key  slice/key    slots/key  scan B=16
ascending        146.7        0.0         2.00      32779
descending       159.1   131071.5         2.00      32779
middle           139.2    65535.5         2.00      32779
random            18.4    65596.2         2.00      32779
```

*pma/key* is the number of keys written to make room, for each key added;
*slice/key* is the same for a sorted slice (the keys that move up); *slots/key*
is the array's width over its keys; *scan* is the blocks that a scan of all
of it fetches (with B of 16, a packed array would be 16,384).

- The slice moves hundreds to thousands of times more keys than the PMA, in every
  order but ascending, which for it is an append and costs nothing. The PMA's 147
  there is the price of its gaps, and of not knowing the order that is coming.
- The orders that put every key in the same place, from the end, from the front and
  out from the middle, cost the PMA 140 to 160 moves a key; log² n is 324. The
  random order costs 18: the keys land all over the array, so most inserts stop at
  a segment, and the large windows are spread rarely.
- A scan fetches 32,779 blocks for 262,144 keys: two times a packed array's, for an
  array that is half full, just after a doubling.

## How it is tested

- **Against binary search**, for the three layouts, at sets of 0, 1, 2, 3, 4, 5,
  7, 8, 15, 16, 100, 1000 and 4097 keys, asking for each key, one below it and one
  above, and for 0, 1 and the largest number. The padding with copies of the
  largest key is checked at the top of the range, where a key equal to the pad
  is a real key.
- **The layout itself.** For seven keys the vEB and the BFS arrays are written out in the
  test, and for 5000 keys each layout has every key and no other.
- **The count.** The cache is checked on a scan (n/B misses), on the least recently
  used going first, and on a reset that keeps what is held. vEB is required to
  fetch fewer blocks than both others, for blocks of 2 to 32 words. Recursive transpose
  is required to be within twice its floor, and the rows at least four times
  that where the cache is too small for them.
- **The PMA against a map**, in 6000 random inserts and deletes over key spaces
  of 10, 200 and 2^40 (so that there are duplicates, missing deletes and
  full runs), with its keys, its length and its bounds checked every 97 steps;
  filled with 3000 ascending keys and emptied again, back to the smallest
  array; and moves at most log² n a key in four orders. A fuzz target does
  the same on bytes.

## Assumptions and choices

**What it assumes**

- Keys are 64-bit unsigned numbers, and a word is a key. The addresses that
  the cache counts are positions in the array (a rows×cols matrix of words
  takes rows×cols addresses, and `b` follows `a`).
- Everything is in one process's memory: the cache is a count, which the
  structures tell what they read. It does not move anything.
- A `Tree` is read-only, so that any number of goroutines can search it; a `PMA`
  is not safe for concurrent use.

**Choices made**

- **A tree is padded and not ragged.** A tree with `2^h - 1` places is all the
  recursion has to be, at the cost of up to twice the room: a tree of 262,145 keys
  takes 524,287 words.
- **Search walks the recursion** and does not look up where a node is, so that the
  words it reads are the keys' and a table is not hidden in the count.
- **The recursion goes to one element** in the transpose, where a real one would
  stop at a small block and do it with a loop, since the base is only a constant
  of time, and here time is not counted.
- **The PMA's bounds** (1, 3/4 and 1/8, 1/4) are in the range that the papers use,
  not tuned. The root's bounds are checked at every insert and delete, and not
  only when a window climbs to the root, since a root that is too sparse by a
  few keys, with its windows all in bounds, was found by the model test.

## Limitations

The PMA's search is a binary search over the slots, which is the log2(n) blocks of
the sorted array; the cache-oblivious B-tree puts a vEB tree over its segments to
make it log_B(n), and this does not. The tree is static: nothing is added to a
vEB tree, and the dynamic versions (the exponential structure of Bender and
others, and the cache-oblivious lookahead array) are not here. The bounds are
shown in the count of one ideal cache, and not measured on a real one, where
the associativity of the cache, the prefetcher and the TLB all matter, and
where the best layout for a few levels at the top (a wide node of one block)
is often faster. Funnelsort, matrix multiplication, and the cache-oblivious
priority queue are not built; the transpose is the one example of the
recursive halving.
