# data_structures

Tested implementations of data structures and distributed-systems algorithms,
with fifty-eight systems built from them.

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

## Capstones (Go, standard library only)

| Capstone | What it is |
|---|---|
| Raft key-value store | sharded, replicated, persistent; consistency first |
| Leaderless store | Dynamo-style; stays writable during partitions |
| API gateway | rate limits that hold across instances |
| Proximity and routing | nearby search, autocomplete, shortest paths on a map |
| SQL database | cost-based join order, hash and merge joins, MVCC with snapshot and serializable isolation |
| Columnar engine | dictionary and run-length encoding, zone maps, batch scans, the SQL database's dialect |
| Message broker | Kafka-style replicated partitions and consumer groups |
| Broker client | typed messages, request and reply, workers by key, and transactions over offsets and what is sent |
| Topic tools | wire tap, detour, message store, timing proxy, test messages and purge for a live topic |
| Message transforms | typed topics, enricher, content filter, normalizer to a canonical model, routing slip |
| Integration | files in and out, a shared database, database and HTTP adapters, a bridge between clusters and a message bus |
| Build and workflow engine | parallel task graph that skips unchanged work and undoes failed pipelines |
| Lock service | Chubby-style leases on Multi-Paxos, with fencing tokens |
| Distributed SQL | the SQL database on Raft shards, with two-phase commit |
| Spanner-style transactions | TrueTime and commit wait, wound-wait locks and lock-free snapshot reads across Raft groups, no central oracle |
| Deterministic transactions | Calvin: the order of transactions agreed in a Raft log before they run, locks granted in that order, values passed between partitions in place of two-phase commit, planned transactions, and recovery by replaying the log |
| Leaderless consensus | Egalitarian Paxos: any replica orders a command, one round trip when nothing interferes, recovery of unfinished commands, and execution from the dependency graph |
| Distributed hash table | Kademlia: XOR distance, k-buckets, iterative lookup, joining, caching, and values republished so that they outlive the nodes that held them |
| Incremental dataflow | queries kept up to date from changes: map, join, aggregates and fixed points that stay right under deletions |
| Graph processing | Pregel: vertex programs in supersteps, combiners, aggregators, PageRank and shortest paths, and recovery from checkpoints |
| Parser generator | LALR(1) tables with conflict reports and precedence, and an Earley parser for any context-free grammar that counts the parses |
| Type inference | Hindley-Milner for a small functional language: unification, let-polymorphism, errors with positions, and an evaluator that shows what the types promise |
| Multiplexed transport | many independent streams over one UDP connection, after QUIC: loss detection, flow control for each and all |
| Autograd and a transformer | reverse-mode automatic differentiation, and a small GPT trained with it from random numbers |
| Threshold signatures | BLS signatures over a pairing: aggregation, the rogue key attack and its defence, and key generation with no dealer |
| Oblivious RAM | Path ORAM with a recursive position map, so that the store cannot tell which blocks are used |
| Private information retrieval | fetching a record without the server knowing which, by XOR from two servers or under homomorphic encryption from one |
| Homomorphic encryption | BFV: adding and multiplying encrypted numbers, 2048 at a time, with relinearization and a noise budget |
| Secret sharing and MPC | Shamir shares with correction of wrong ones, and sums, products and comparisons computed by parties that see none of the inputs |
| Symbolic execution | runs zkvm programs on unknown inputs and secrets, finds what makes them say yes, and compares two programs, with the SAT solver |
| Bytecode VM | a stack machine with closures and tail calls, and the compiler from the typed functional language to it |
| Optimizing back end | SSA form built from zkc, constant folding, value numbering, dead code removal, and register allocation by graph colouring with coalescing and spilling |
| Search engine | polite crawler, inverted index, PageRank, search by meaning and hybrid ranking by rank fusion |
| Collaborative editor | a sequence CRDT in browsers, offline editing, gossiping servers |
| Correctness lab | replayable crashes and partitions, with a linearizability checker |
| Transparency log | an append-only Merkle log that witnesses keep honest |
| Byzantine-tolerant store | HotStuff replication that stays correct while one server lies, and can replace it while serving |
| Zero-knowledge proofs | Schnorr, Pedersen range proofs and a small STARK |
| Verified ledger | HotStuff ordering, a transparency log, and a STARK for every batch |
| Object store | Reed-Solomon shards, repair, and relocation from dead nodes, at 1.5 times the space |
| Provable VM | an assembler and processor with RAM, and a STARK that a program ran |
| Compiler to the VM | a typed language with registers allocated for a machine that has eight, so its programs can be proved |
| Stream processor | event-time windows over a topic, checkpoints, exactly-once output |
| Reliable UDP | retransmission, flow control, Reno and BBR, compared with TCP |
| Allocator and GC | slab and page allocator, precise mark-sweep, checked against a model and by fuzzing |
| Bε-tree | a tree whose nodes buffer changes and pass them down together, with upserts that read nothing, checkpoints by copy-on-write and a power cut tested after every disk change |
| Adaptive radix tree | a trie with nodes of four sizes, compressed paths and keys kept whole when alone, scanned in order and by prefix |
| Learned index | a line fitted through the keys that says where a key lies, to within a bound, in a PGM-index, beside a two-stage model index that has no bound, and a set that takes insertions |
| Persistent structures | a hash trie and a finger tree that are never changed in place: an update makes a new version that shares all it can with the old one, and a builder that changes its own nodes in place |
| Cache-oblivious layouts | a search tree in van Emde Boas order, a transpose that halves its larger side, and a packed-memory array, with a simulated cache that counts the blocks each one fetches, for any block size |
| Work-stealing scheduler | a Chase-Lev deque, and a pool of workers that run what they fork and steal only when idle, with fork, join and a parallel loop |
| Transactional memory | transactions on shared variables that take effect whole or not at all, with a version clock so that no transaction sees a broken state, and waiting and choosing that compose |
| Virtual memory | a three-level page table, a TLB with address space numbers, demand paging to swap under FIFO, LRU and clock, and fork that copies a page only when it is written, with a replay of reference strings against Belady's best |
| Journaling filesystem | inodes, bitmaps and directories on a disk that loses power, with a journal in three modes, recovery by replay, a checker and repairer, and a test that cuts the power at every write and flush of a workload |
| Lock-free structures | Treiber stack, Michael-Scott queue, lock-free skip list, hazard pointers, checked for linearizability |
| FM-index | substring search in a space near the text's own: suffix array by induced sorting, wavelet matrix, rank and select |
| SAT solver | conflict-driven clause learning, with proofs of unsatisfiability that a separate checker replays |
| Model checker | every order of events for the real Raft and Paxos nodes, with the shortest counterexample |

`cd capstone && go run ./cmd/compare` partitions both stores and prints what
clients experienced, and `-rows 200000` times the SQL database against the
columnar engine on one query set.

## Development

`make help` lists the targets below, and `make test` runs both test suites.

```sh
python3 -m unittest discover -t . -s tests   # Python, including doc examples
(cd capstone && go test -race ./...)         # Go
mdbook serve --open                          # preview the book
```

The editor's tests also need Node.js 22 or newer. [doc/packages.md](doc/packages.md) maps the Go packages, and [CONTRIBUTING.md](CONTRIBUTING.md) says how to add one.

Python source is in `src/` and its tests in `tests/`, the capstone is in
`capstone/`, and the book is in `doc/`.

## License

[MIT](LICENSE)
