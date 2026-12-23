# Introduction

Implementations of data structures and distributed-systems algorithms, written
to be read and experimented with.

Each topic is first told in Python, with only the standard library. The code
shows the basic idea, runs and is tested, but next to a system it reads like
pseudocode: most of it keeps everything in memory and trusts its caller. Under
**In Go**, each page links to the version the capstones use, and says what it
adds or leaves out.

Fifty-eight capstones, written in Go, put these to work. They are listed
here by the part of the book that each is in:

**Core structures**

- [persistent structures](persistent.md), a map and a sequence that an update does not change
  but extends into a new version, which shares with the old one all it did not touch

**Search and spatial**

- an [adaptive radix tree](adaptive_radix_tree.md) that spells keys out a byte at a time in
  nodes of four sizes, in the room of a binary tree
- a [learned index](learned_index.md) that finds a key by predicting its place in
  the sorted array, where a tree would search for it
- [cache-oblivious layouts](cache_oblivious.md): a search tree, a transpose and an
  ordered file with gaps that fetch few blocks from a slow memory, whatever the
  size of the block
- an [FM-index](fm_index.md) that finds a phrase in a text without
  scanning it, and gives the text back

**Storage and databases**

- a [Bε-tree](b_epsilon_tree.md) that buffers writes in its nodes and sends them down
  together, so that an insert costs a fraction of a page write
- a [SQL database](sql_database.md) with a cost-based optimizer and multi-version
  concurrency control, and a [columnar engine](columnar.md) beside it
- an [object store](object_store.md) that survives losing disks

**Machines and memory**

- a [memory allocator and garbage collector](memory_manager.md) that is checked
  against a model of itself
- [lock-free structures](lock_free.md): a stack, a queue and a sorted map that
  never block, with hazard pointers
- a [work-stealing scheduler](work_stealing.md) that shares forked tasks among workers, and
  moves only the few that an idle worker needs
- [transactional memory](software_transactional_memory.md): shared variables
  changed in transactions that take effect whole or not at all, with waiting
  that composes
- [virtual memory](virtual_memory.md): page tables, a TLB, paging to swap under
  three policies, and fork that copies only what is written
- a [journaling filesystem](journaling_filesystem.md) on a disk that loses power, cut
  at every write and checked against a model

**Languages and solvers**

- a [SAT solver](sat_solver.md) that proves its "no" answers, which solves
  Sudoku and counts queens
- [parsers from grammars](parser_generator.md): LALR(1) tables with
  precedence, and Earley's algorithm for any grammar
- [type inference](type_inference.md): Hindley and Milner, for a small
  functional language that is checked without being told any types
- [a bytecode virtual machine](bytecode_vm.md) with closures and tail calls,
  for that language
- [an optimizing back end](optimizing_compiler.md): SSA form, passes over it,
  and register allocation by graph colouring
- [symbolic execution](symbolic_execution.md) of zkvm programs, to find what
  their checks let through

**Replicated systems**

- a [Raft key-value store](capstone.md) that stays consistent
- a [leaderless store](dynamo.md) that stays writable, and an
  [experiment comparing the two](compare.md)
- a [lock service](lock_service.md) with leases and fencing tokens
- [distributed SQL](distributed_sql.md): sharded, with two-phase commit
- [transactions without a central clock](spanner.md): TrueTime, commit wait and
  wound-wait across Raft groups
- [transactions agreed before they run](calvin.md): a replicated log that fixes the
  order, locks that follow it, and no two-phase commit
- [consensus with no leader](epaxos.md): Egalitarian Paxos, which orders only
  the commands that interfere
- a [distributed hash table](kademlia.md): Kademlia, which finds the nodes for
  a key when nobody knows them all
- a [message broker](broker.md) with replicated partitions and consumer groups
- a [client for it](messaging_client.md): typed messages, workers, and
  transactions over what is read and what is sent
- [tools to watch and steer a topic](channel_operations.md) while it runs: taps,
  detours, a message store and test messages
- [transforms and routes](transforms.md) between topics: enriching, filtering,
  a canonical model and routing slips
- [adapters for what is outside](integration.md): files, a database, HTTP,
  another cluster, and a bus
- a [stream processor](stream_processor.md) that writes each result exactly once
- [incremental dataflow](dataflow.md) that keeps queries, fixed points among
  them, up to date as their input changes
- [graph processing](pregel.md) in the manner of Pregel: programs written for
  one vertex, run in supersteps, with checkpoints
- a [collaborative editor](editor.md) that keeps working offline

**Network services**

- a [reliable transport over UDP](reliable_udp.md) with Reno and BBR
- an [API gateway](gateway.md) with distributed rate limiting
- a [proximity and routing service](proximity.md) with a map in the browser
- a [search engine](search.md): crawler, index, PageRank and search by meaning
- [many streams on one connection](multiplexed_transport.md), after QUIC, so
  that a lost packet holds up only its own
- a [build and workflow engine](workflow.md) that skips unchanged work

**Trust and proofs**

- a [store replicated with HotStuff](byzantine.md) that stays correct while one
  of its servers lies
- a [transparency log](transparency_log.md) whose operator cannot quietly rewrite
  it
- [zero-knowledge proofs](zero_knowledge.md): hidden payments, and a
  [small STARK](stark.md)
- a [verified ledger](ledger.md) with a proof for every batch
- a [provable virtual machine](zkvm.md) and a [compiler](compiler.md) for it
- [computing on shared secrets](secret_sharing.md): sums, products and
  comparisons of numbers nobody sees
- [computing on encrypted numbers](homomorphic_encryption.md): sums and
  products by a server that holds no key
- [private information retrieval](private_retrieval.md), from two servers or,
  under encryption, from one
- [oblivious RAM](oblivious_ram.md), which hides what is read and written
  from whoever stores it
- [threshold signatures](threshold_signatures.md): BLS over a pairing, added
  up, and under keys shared so that any t+1 of n sign

**Machine learning**

- [training a transformer](training_a_transformer.md) from random numbers, on
  gradients computed from the calculation itself

**Verification**

- a [correctness lab](correctness_lab.md) that breaks many of these on purpose
- a [model checker](model_checker.md) that tries every order of events for Raft
  and Paxos

Each capstone ends with what it assumes, where it goes further than the basic
algorithm, and the main choices behind it.

| Topic | Answers the question |
|---|---|
| [LRU cache](lru_cache.md) | What should a full cache throw away? |
| [Binary heap](heap.md) | What is the smallest item right now? |
| [Skip list](skip_list.md) | How do I keep keys sorted without rebalancing? |
| [Union-find](union_find.md) | Are these two things connected? |
| [Graph algorithms](graph.md) | What order, and what shortest route? |
| [Trie](trie.md) | Which words start with this prefix? |
| [Quadtree](quadtree.md) | Which points are inside this rectangle? |
| [Geohash](geohash.md) | How do I turn a location into a sortable string? |
| [Bloom filter](bloom_filter.md) | Have I possibly seen this item? |
| [Count-min sketch](count_min_sketch.md) | Roughly how often have I seen it? |
| [HyperLogLog](hyperloglog.md) | Roughly how many different items were there? |
| [Write-ahead log](wal.md) | How do I not lose data in a crash? |
| [LSM tree](lsm_tree.md) | How do I make writes cheap? |
| [B+ tree](bplus_tree.md) | How do I find ranges of keys on disk? |
| [Consistent hashing](consistent_hashing.md) | Which server owns this key? |
| [Token bucket](token_bucket.md) | May this request go through, allowing bursts? |
| [Leaky bucket](leaky_bucket.md) | Is this client sending faster than I can drain? |
| [Vector clocks](vector_clock.md) | Did one event cause the other? |
| [CRDTs](crdt.md) | How can replicas write independently and still agree? |
| [Gossip](gossip.md) | How does news reach every node? |
| [Merkle tree](merkle_tree.md) | Which parts of two copies differ? |
| [Paxos](paxos.md) | How do unreliable nodes agree on one value? |
| [Raft](raft.md) | How do they agree on a whole log of commands? |

## Running the code

You need Python 3.10 or newer, Go 1.27 or newer for the capstones, and Node.js 22
or newer for the tests of the editor. From the
repository root:

```sh
python3 -m unittest discover -t . -s tests
(cd capstone && go test ./...)
```

To try an example from these pages, start Python inside `src/`:

```sh
cd src && python3
```

## Building this book

Install [mdBook](https://rust-lang.github.io/mdBook/), then run `mdbook serve --open`.
