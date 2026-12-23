# Capstone: a SQL database

> **Patterns:** [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [isolation](patterns.md#isolate-concurrent-transactions), [caching](patterns.md#avoid-doing-the-same-work-twice)

An embedded database with tables, indexes, a cost-based query optimizer and
transactions that run concurrently without blocking each other's reads.

## Architecture

```text
 SQL text ──► lexer ──► parser ──► optimizer ──► executor ──► transaction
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
| `sketch` | counts values and distinct values for `ANALYZE` | [Count-min sketch](count_min_sketch.md), [HyperLogLog](hyperloglog.md) |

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
ANALYZE users
ANALYZE orders
SELECT name, item FROM users JOIN orders ON users.id = orders.user_id WHERE age > 30
SELECT name, COUNT(*) FROM users JOIN orders ON users.id = orders.user_id GROUP BY name
EXPLAIN SELECT * FROM users WHERE age = 41
```

One statement per line. `BEGIN` or `BEGIN SERIALIZABLE`, then `COMMIT` or
`ROLLBACK`, groups several.

## How a query finds rows

Tables, rows and index entries all live in one ordered key space. Keys are
encoded so that byte order matches value order, which turns `WHERE id > 5` into a
range scan. A table can be read by a primary key lookup or range, through a
secondary index, or in full. `EXPLAIN` shows the plan, with the rows each step is
expected to produce and its expected cost.

## Statistics

Which way is cheapest depends on the data. An index helps when it finds few rows,
and costs more than reading everything when it finds most. `ANALYZE` reads a
table and keeps, for each column, a few kilobytes however many rows there are:

```go
{{#include ../capstone/sqldb/stats.go:stats}}
```

From these the planner estimates what fraction of rows meets each condition, and
how many pairs a join produces: the two sizes multiplied, divided by the number
of distinct keys. A table that was never analyzed is assumed to be middling.
Statistics that are out of date can make a plan slow, never wrong.

## Joins

Two sets of rows can be joined in three ways, and which is cheapest depends on
their sizes and order:

- **nested loop:** look up each row of one in a table, good when the one is small;
- **hash:** build a table of one side by key, and probe it with the other;
- **merge:** walk both in order of the key, good when both already are.

```go
{{#include ../capstone/sqldb/query.go:merge}}
```

```go
{{#include ../capstone/sqldb/plan.go:join}}
```

## Join order

With several tables, the order matters more than the method: starting from the
one row that matches beats starting from a million and discarding almost all.
There are too many orders to try one by one, but the best way to join a set of
tables is built from the best ways to join its parts, so each set need only be
solved once:

```go
{{#include ../capstone/sqldb/plan.go:search}}
```

A dearer plan is kept when its rows come out sorted in a way a later merge join or
`ORDER BY` can use, an idea that goes back to IBM's System R. In one test, a query
over three tables reads 2556 keys without statistics and 156 with them.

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

A checkpoint writes a new tree, then replaces the file that names the current
one. A crash in between leaves a tree nothing points to, which opening the
database removes.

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
- The join order, the join method and the way each table is read are chosen by estimated cost, from statistics of fixed size.
- Commits are durable before they are visible, and a damaged file is noticed.

**Choices made**

- **One ordered key space** for tables, rows and indexes, so that range scans serve all three. This is also what let [distributed SQL](distributed_sql.md) reuse the executor.
- **Recent versions in memory, the rest in a read-only B+ tree** rewritten at checkpoints, instead of a tree updated in place or an LSM tree.
- **Conflicts are found at commit**, so no transaction waits for a lock.
- **Statistics only when asked for.** `ANALYZE` reads the whole table; writes pay nothing to keep them current.
- **A crude cost model:** rows read, plus a fixed price for each search. It knows nothing of pages or the cache.

## Limitations

- The SQL is a small subset: two column types, no `NULL`, `OR`, subqueries,
  `AVG`, `HAVING` or `DROP`, at most eight tables, and `ORDER BY` one item.
- Columns are assumed independent of each other, and values of an `INT` range
  evenly spread. Data that is neither can lead to a poor plan.
- Joins and groups are built in memory, a step at a time.
- With no rows and no `GROUP BY`, `COUNT(*)` alone gives zero; with `SUM`, `MIN`
  or `MAX` there is no row, since there is no `NULL`.
- A checkpoint rewrites the whole tree and holds all data in memory while doing
  so. It waits for a moment with no open transactions, so a long-running one
  lets the in-memory versions grow.
- One process at a time may use a data directory; a second is refused.

The source is in
[`capstone/sqldb`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/sqldb).
