# data_structures

Small, tested implementations of data structures and distributed-systems
algorithms in Python (standard library only).

**Read the book:** <https://muratcanozdemir.github.io/data_structures/>

- Data structures: trie, quadtree, Bloom filter
- Partitioning and indexing: consistent hashing, geohash
- Rate limiting: token bucket, leaky bucket
- Consensus: Paxos, Raft

## Development

```sh
python3 -m unittest discover -t . -s tests   # tests, including doc examples
mdbook serve --open                          # preview the book
```

Source is in `src/`, documentation in `doc/`, tests in `tests/`.
