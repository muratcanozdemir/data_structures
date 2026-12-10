# Capstone: search engine

A crawler fetches pages, an indexer records which words each one holds and who
links to it, and a web page answers queries.

## Architecture

```text
 sites ──► crawler ──► pages (LSM) ──► indexer ──► index (LSM) ──► search page
```

| Piece | What it does here | Background |
|---|---|---|
| `limiter` | a token bucket for each host, so none is hurried | [Token bucket](token_bucket.md) |
| `heap` | which host may be asked next; the best ten results | [Binary heap](heap.md) |
| `bloom` | addresses already queued | [Bloom filter](bloom_filter.md) |
| `sketch` | counts distinct addresses and queries in 4 KiB each | [HyperLogLog](hyperloglog.md) |
| `lsm` | crawled pages and posting lists on disk | [LSM tree](lsm_tree.md) |
| `trie` | completes the word being typed | [Trie](trie.md) |

## Run it

From `capstone/`:

```sh
go run ./cmd/search               # then open http://127.0.0.1:8100
```

With no arguments it serves three small sites of its own on ports 8101 to 8103,
crawls them and indexes what it found. To crawl real sites, name where to start:

```sh
go run ./cmd/search -seeds https://example.com/ -max 200
```

The crawl never leaves the hosts of the seeds. `-crawl=false` serves the index
from the last run.

## Crawling politely

Each host gets at most one request at a time, one per second by default, or
fewer if its `robots.txt` asks for a longer `Crawl-delay` (up to a minute). A
host with no `robots.txt` allows everything; one that fails to produce it with a
server error is left alone entirely. Redirects are not followed blindly: the
target is queued like any other link, so it must pass the same rules.

## The index

For each word the index lists the documents holding it and the positions within
each. Positions are what make `"write ahead log"` match those words only in that
order. Lists are sorted, so they are stored as differences, mostly one byte
each.

A query needs all its words. The search starts from the rarest one, since no
result can be outside its list. Pages with identical title and text are indexed
once.

## Ranking

PageRank imagines a reader who follows a random link most of the time and
sometimes jumps to a random page. A page's rank is the share of time spent on
it.

```go
{{#include ../capstone/search/rank.go:pagerank}}
```

Words come first and links second: BM25 scores how well the text matches, then
popularity adds a little.

```go
{{#include ../capstone/search/query.go:score}}
```

## Limitations

- Every crawl starts over, and the index is rebuilt in memory, which suits
  thousands of pages rather than millions.
- A Bloom filter can mistake a new address for a seen one, so about one page in
  a thousand may be skipped on a large crawl.
- No stemming: `lock` does not find `locks`.
- No JavaScript is run, and the HTML scanner is not a full HTML5 parser.
- Pages over 1 MiB are cut short.

The source is in
[`capstone/search`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/search).
