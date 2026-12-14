# Capstone: a SQL database

An embedded database with tables, indexes, joins and transactions that run
concurrently without blocking each other's reads.

## Architecture

```text
 SQL text ──► lexer ──► parser ──► planner/executor ──► transaction
                                                          │
                  reads: snapshot ◄── skip list of recent versions
                                  ◄── B+ tree file (LRU page cache, Bloom filter)
                  commit: check for conflicts ──► write-ahead log ──► skip list
```

| Piece | What it does here | Background |
|---|---|---|
| `record` | makes a commit durable before it becomes visible | [Write-ahead log](wal.md) |
| `skiplist` | holds recent versions in key order | [Skip list](skip_list.md) |
| `bptree` | holds everything older, on disk | [B+ tree](bplus_tree.md) |
| `lru` | caches the tree's pages | [LRU cache](lru_cache.md) |
| Bloom filter | answers most lookups of missing keys without reading a page | [Bloom filter](bloom_filter.md) |

## Run it

From `capstone/`:

```sh
go run ./cmd/sqldb
```

```sql
CREATE TABLE users (id INT PRIMARY KEY, name TEXT, age INT)
CREATE TABLE orders (id INT PRIMARY KEY, user_id INT, item TEXT)
CREATE INDEX ON users (age)
INSERT INTO users VALUES (1, 'ann', 41)
INSERT INTO orders VALUES (10, 1, 'tea')
SELECT name, item FROM users JOIN orders ON users.id = orders.user_id WHERE age > 30
EXPLAIN SELECT * FROM users WHERE age = 41
```

One statement per line. `BEGIN` or `BEGIN SERIALIZABLE`, then `COMMIT` or
`ROLLBACK`, groups several.

## How a query finds rows

Tables, rows and index entries all live in one ordered key space. Keys are
encoded so that byte order matches value order, which turns `WHERE id > 5` into a
range scan. The planner has three choices, in order of preference: a primary key
lookup or range, a secondary index, or a full scan. A join is a nested loop, and
each lookup on the inner table gets the same three choices. `EXPLAIN` shows
what was picked.

## MVCC and isolation

A commit does not overwrite: it adds a version. A transaction remembers the
newest commit that existed when it began and reads only that far, so readers
never wait for writers.

Two writers of the same key cannot both commit. The first wins and the second
gets a conflict, which prevents lost updates. That is **snapshot isolation**, and
it still allows *write skew*: two doctors each see that two are on call, and each
takes only themself off. They wrote different rows, so neither conflicts, and now
nobody is on call.

`BEGIN SERIALIZABLE` closes that gap. It also records every key range the
transaction read, including ranges that held nothing, and refuses to commit if
anyone else has since changed something inside them:

```go
{{#include ../capstone/sqldb/store.go:commit}}
```

Changing a table's definition is stricter at either level. Creating an index
conflicts with any concurrent write to that table, so no row can be left out of
it.

## Assumptions and choices

**What it assumes**

- One process uses the data directory.
- All data fits in memory while a checkpoint is written.
- Transactions are short enough that a checkpoint soon finds none open.

**Beyond the basic algorithm**

- Snapshot isolation, and a serializable level that also checks the ranges read, so write skew is refused.
- Commits are durable before they are visible, and a damaged file is noticed.

**Choices made**

- **One ordered key space** for tables, rows and indexes, so that range scans serve all three. This is also what let [distributed SQL](distributed_sql.md) reuse the executor.
- **Recent versions in memory, the rest in a read-only B+ tree** rewritten at checkpoints, instead of a tree updated in place or an LSM tree.
- **Conflicts are found at commit**, so no transaction waits for a lock.
- **A simple planner** with fixed preferences and nested-loop joins, with no statistics.

## Limitations

- The SQL is a small subset: two column types, no `NULL`, `OR`, `GROUP BY` or
  aggregates besides `COUNT(*)`, one join per query, and no `DROP`.
- A checkpoint rewrites the whole tree and holds all data in memory while doing
  so. It waits for a moment with no open transactions, so a long-running one
  lets the in-memory versions grow.
- One process at a time may use a data directory; a second is refused.

The source is in
[`capstone/sqldb`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/sqldb).
