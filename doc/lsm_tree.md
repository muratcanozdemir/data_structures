# LSM tree

The log-structured merge tree is the design behind LevelDB, RocksDB and
Cassandra. It makes writes cheap by never updating data in place.

## How it works

1. A write goes to the [write-ahead log](wal.md), then to an in-memory table.
2. When that table is full, it is written to disk as an immutable sorted file,
   an **SSTable**, and the log is emptied.
3. A read checks memory, then SSTables from newest to oldest. A
   [Bloom filter](bloom_filter.md) per table skips most of those without the key.
4. A delete writes a *tombstone* that hides older values.
5. **Compaction** merges SSTables and drops overwritten values and tombstones.

A manifest lists the live SSTables and is replaced atomically, so a crash during
a flush or compaction leaves either the old set or the new one. Opening the
store removes the tables the manifest does not list, which such a crash leaves
behind.

SSTables and the manifest carry a checksum, so a damaged one stops the store
from opening instead of answering with wrong data.

## Example

```python
import tempfile
from lsm_tree import LSMTree

with tempfile.TemporaryDirectory() as directory:
    store = LSMTree(directory, memtable_limit=2)
    store.put("a", "1")
    store.put("b", "2")  # the memtable is full: flushed to disk
    store.delete("a")
    store.close()

    store = LSMTree(directory)
    assert store.get("a") is None and store.get("b") == "2"
    store.close()
```

## The trade-off

| | Write | Point read | Disk use |
|---|---|---|---|
| LSM tree | sequential appends | may check several files | holds stale data until compaction |
| [B+ tree](bplus_tree.md) | random page updates | one path to a leaf | pages partly empty |

## Limitations

SSTables are JSON and loaded whole, and compaction merges everything at once.

## Source

```python
{{#include ../src/lsm_tree.py}}
```

## In Go

[`capstone/lsm`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lsm) writes several changes atomically, keeps tables in a
binary format with a sparse index and reads blocks as they are needed. It still
merges all tables at once. The key-value store, the leaderless store and the
search engine keep their data in it.
