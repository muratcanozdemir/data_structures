# Capstone: oblivious RAM

Encrypt every block before storing it, and the store still learns a great deal:
which block is read often, which follow one another, that a search went left and
then right. **Oblivious RAM** hides that too. `oram` is Path ORAM (Stefanov and
others, 2013).

[Private retrieval](private_retrieval.md) reads one record of a public
database, and the server touches all of them. Here the data is your own, can be
written, and each access touches only a logarithmic part of it. The price is
that the client keeps state.

## Run it

From `capstone/`:

```sh
go test -race ./oram
go run ./cmd/oram
```

```text
  the same block  a plain array: 3 3 3 3 3 3 3 3       oram paths to leaves: 7 2 11 5 0 10 15 3
  all different   a plain array: 0 2 4 6 8 10 12 14    oram paths to leaves: 10 0 15 7 4 11 5 7
```

## A tree of buckets

The store holds a binary tree with a bucket of 4 blocks at each node. Each block
belongs to a random leaf, and is somewhere on the path from the root to that
leaf, or with the client in the **stash**.

To read or write a block: take the path to its leaf into the stash, give the
block a new random leaf, and write the same path back, putting each stashed block
as deep as its own path allows.

```go
{{#include ../capstone/oram/oram.go:access}}
```

The path read is one chosen at random at the block's last access, and never
shown since. So the store sees independent uniform paths, whatever the program
does.

Buckets are encrypted afresh at every write, full or empty:

```go
{{#include ../capstone/oram/oram.go:bucket}}
```

## Where is everything?

The client must know each block's leaf. That **position map** is small beside
the data, but it grows with it. So store it in another, smaller ORAM, and that
one's map in another:

```go
{{#include ../capstone/oram/oram.go:position}}
```

The store is a `Memory` here, which records what it is asked:

```go
{{#include ../capstone/oram/store.go:store}}
```

## What it costs

65536 blocks of 64 bytes:

| Client holds | Trees | Bytes moved for each access |
|---|---|---|
| 65536 positions | 1 | 10744 |
| 256 positions | 3 | 24648 |

A plain array moves 64. Hiding the pattern costs more than a hundredfold, and it
cannot be free: any ORAM must do work that grows with the logarithm of the size
(Goldreich and Ostrovsky, 1996).

## How it is checked

Random reads and writes agree with a plain array. The stash stays small through
forty passes over every block. Reading one block 32,000 times and reading all in
turn give paths whose leaves, and pairs of successive leaves, pass a chi-squared
test for uniformity. A bucket that is altered or moved is noticed.

## What is left out

* **Replay.** A store that gives back an older version of a bucket is not
  noticed. A [Merkle tree](merkle_tree.md) over the buckets would catch it.
* Timing, and how many accesses a program makes, still show.
* The client's own memory accesses are not hidden. Inside an enclave, where that
  matters, the stash must be scanned in full each time.
* One access at a time.
