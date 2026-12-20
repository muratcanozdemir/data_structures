# Capstone: a columnar analytics engine

> **Patterns:** none from [the list](patterns.md)

The [SQL database](sql_database.md) keeps a row's values together, which suits
a query that wants one whole row. A query that sums one column over millions of
rows reads every other column too. A column store keeps each column on its own.

## Architecture

```text
 SELECT text ──► sqldb.ParseSelect ──► plan ──► for each chunk:
                                                  zone maps: skip the chunk?
                                                  filter → row numbers
                                                  gather needed columns only
                                                  fold into groups
```

Rows go into **chunks** of 4096. In a chunk each column is a **segment**:

| Column | Stored as |
|---|---|
| INT | the values, or `(value, end)` runs when that is smaller (run-length encoding) |
| TEXT | a sorted dictionary of the distinct strings, and a code for each row, itself run-length encoded when that is smaller |

Every segment also keeps its smallest and largest symbol, its **zone map**.

## Why it is fast

- **Only the columns a query names are read.** `sum(ms)` never touches `country`.
- **Zone maps skip chunks.** Rows arrive in time order, so `day` rises with the
  row number and `day = 70` can live in one chunk. The other chunks are ruled
  out from two integers each, without being read.
- **Text becomes integers.** The dictionary is sorted, so codes order like the
  strings. `country < 'g'` turns into one binary search in the dictionary and
  then `code < 3` over integers. A string that is not in the dictionary rules
  the whole chunk out.
- **A filter works on a batch.** Each condition narrows an array of row numbers
  in a tight loop of one operator. On a run-length segment the test runs once
  per run, however long.
- **Grouping looks up each distinct symbol once per chunk**, not once per row.

## Same dialect

The engine does not have a parser of its own. `sqldb.ParseSelect` hands it the
same single-table `SELECT` that the row store runs: conditions joined by
`AND`, `GROUP BY`, `COUNT`, `SUM`, `MIN`, `MAX`, `ORDER BY` and `LIMIT`. There
are no joins and no updates; a table only grows. Errors match too: `SUM` of
text, an ungrouped column beside an aggregate, and `SUM` overflowing are all
refused as `sqldb` refuses them.

```go
t, _ := columnar.NewTable("events",
    columnar.Column{Name: "id"}, columnar.Column{Name: "country", Text: true})
t.Insert(int64(1), "jp")
res, _ := t.Query("SELECT country, count(*) FROM events GROUP BY country")
```

## Checking it

`TestAgreesWithSQL` and `TestRandomQueriesAgree` load the same rows into both
engines and compare answers: fixed queries, and random conditions and
groupings over several seeds. Rows come back in whatever order each engine
finds them, so unordered answers are compared as sets.

## Experiment: rows against columns

```sh
cd capstone && go run ./cmd/compare -rows 200000
```

loads 200 000 events into both stores, checks that five queries agree, and
prints each engine's best of three runs, the size of the column store with and
without encoding, and how many chunks each query skipped. The numbers depend on
the machine, so they are not copied here; `go test -bench Query ./columnar`
times the column store alone, and the benchmark workflow runs it on a
runner of its own.

What to expect, and what to check: a query that aggregates one or two columns
should be much faster on the column store, and one that selects a few rows by
a condition on a rising column should skip nearly every chunk. The row store
has the advantage on `SELECT *` of a handful of rows by primary key, which the
column store does not index at all.

## Assumptions and choices

**What it assumes**

- A table fits in memory and only grows.
- The data repeats, or arrives in an order that zone maps can use. Otherwise there is little to gain.

**Beyond the basic algorithm**

- Run-length encoding, dictionaries and zone maps, with filters that work on the encoded data.
- Its answers are checked against the row store on the same rows.

**Choices made**

- **The SQL database's parser**, so that both engines can be given one query.
- **A dictionary per chunk**, not per table: a chunk can be read on its own, at the cost of repeating strings.
- **64-bit values throughout**, which keeps the loops simple.

## Limitations

Codes and values are stored as 64-bit integers even when a byte would do, so
the encoding saves on repeated values but not on narrow ones. A chunk's
dictionary is its own, so the same string is stored again in each chunk.
Nothing is written to disk.

The source is in
[`capstone/columnar`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/columnar).
