# data_structures

Tested implementations of data structures and distributed-systems algorithms,
with a distributed key-value store that puts them together.

**Read the book:** <https://muratcanozdemir.github.io/data_structures/>

| Area | Topics |
|---|---|
| Core structures | LRU cache, binary heap, skip list, union-find, graph algorithms |
| Search and spatial | trie, quadtree, geohash |
| Probabilistic | Bloom filter, count-min sketch, HyperLogLog |
| Storage engines | write-ahead log, LSM tree, B+ tree |
| Partitioning and rate limiting | consistent hashing, token bucket, leaky bucket |
| Replication | vector clocks, CRDTs, gossip, Merkle tree |
| Consensus | Paxos, Raft |
| **Capstone** (Go) | sharded, replicated, persistent key-value store |

## Development

```sh
python3 -m unittest discover -t . -s tests   # Python, including doc examples
(cd capstone && go test -race ./...)         # Go
mdbook serve --open                          # preview the book
```

Python source is in `src/` and its tests in `tests/`, the capstone is in
`capstone/`, and the book is in `doc/`.
