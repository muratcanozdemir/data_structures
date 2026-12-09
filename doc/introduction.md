# Introduction

Small implementations of data structures and distributed-systems algorithms,
written in Python with only the standard library. They are meant for reading and
experimenting, not for production use.

| Topic | Answers the question |
|---|---|
| [Trie](trie.md) | Which words start with this prefix? |
| [Quadtree](quadtree.md) | Which points are inside this rectangle? |
| [Bloom filter](bloom_filter.md) | Have I possibly seen this item? |
| [Consistent hashing](consistent_hashing.md) | Which server owns this key? |
| [Geohash](geohash.md) | How do I turn a location into a sortable string? |
| [Token bucket](token_bucket.md) | May this request go through, allowing bursts? |
| [Leaky bucket](leaky_bucket.md) | Is this client sending faster than I can drain? |
| [Paxos](paxos.md) | How do unreliable nodes agree on one value? |
| [Raft](raft.md) | How do they agree on a whole log of commands? |

## Running the code

You need Python 3.10 or newer. From the repository root:

```sh
python3 -m unittest discover -t . -s tests
```

To try an example from these pages, start Python inside `src/`:

```sh
cd src && python3
```

## Building this book

Install [mdBook](https://rust-lang.github.io/mdBook/), then run `mdbook serve --open`.
