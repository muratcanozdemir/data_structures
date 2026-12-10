# Introduction

Implementations of data structures and distributed-systems algorithms, written
to be read and experimented with. The individual topics are in Python with only
the standard library. Fifteen capstones, written in Go, put them to work:

- a [Raft key-value store](capstone.md) that stays consistent,
- a [leaderless store](dynamo.md) that stays writable, and an
  [experiment comparing the two](compare.md),
- an [API gateway](gateway.md) with distributed rate limiting,
- a [proximity and routing service](proximity.md) with a map in the browser,
- a [SQL database](sql_database.md) with multi-version concurrency control,
- a [message broker](broker.md) with replicated partitions and consumer groups,
- a [build and workflow engine](workflow.md) that skips unchanged work,
- a [lock service](lock_service.md) with leases and fencing tokens,
- [distributed SQL](distributed_sql.md): sharded, with two-phase commit,
- a [search engine](search.md): crawler, index and PageRank,
- a [collaborative editor](editor.md) that keeps working offline,
- a [correctness lab](correctness_lab.md) that breaks four of these on purpose,
- a [transparency log](transparency_log.md) whose operator cannot quietly rewrite
  it,
- a [store replicated with HotStuff](byzantine.md) that stays correct while one
  of its servers lies,
- [zero-knowledge proofs](zero_knowledge.md): hidden payments, and a
  [small STARK](stark.md).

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

You need Python 3.10 or newer, Go 1.26 or newer for the capstones, and Node.js 22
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
