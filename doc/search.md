# Capstone: search engine

> **Patterns:** [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [circuit breaker](patterns.md#stop-calling-what-keeps-failing)

A crawler fetches pages, an indexer records which words each one holds and who
links to it, and a web page answers queries, by keyword or by meaning.

## Architecture

```text
 sites ──► crawler ──► pages (LSM) ──► indexer ──► index (LSM) ──► search page
```

| Piece | What it does here | Background |
|---|---|---|
| `limiter` | a token bucket for each host, so none is hurried | [Token bucket](token_bucket.md) |
| `heap` | which host may be asked next; the best ten results | [Binary heap](heap.md) |
| `breaker` | stops asking a host that stays down | [below](#crawling-politely) |
| `bloom` | addresses already queued | [Bloom filter](bloom_filter.md) |
| `sketch` | counts distinct addresses and queries in 4 KiB each | [HyperLogLog](hyperloglog.md) |
| `lsm` | crawled pages and posting lists on disk | [LSM tree](lsm_tree.md) |
| `trie` | completes the word being typed | [Trie](trie.md) |
| `minilm` | turns text into a vector that stands for its meaning | [below](#searching-by-meaning) |
| `hnsw` | finds the pages whose vectors are nearest | [below](#searching-by-meaning) |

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

A host may stop answering in the middle of a crawl, and each of its queued pages
would then wait out the timeout. Each host has a circuit breaker. After three
page requests in a row that time out, fail to connect, or are answered `429`,
`502`, `503` or `504`, the host is left alone for ten seconds, then tried with
one page. If two such tries fail as well, its remaining pages are dropped and
counted.

```go
{{#include ../capstone/search/crawl.go:breaker}}
```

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

## Searching by meaning

A keyword search needs every word, so `car` never finds a page about an
automobile, and it cannot say which pages are like this one. For both, each
stretch of a page is also turned into a vector of 384 numbers by a small
language model, [all-MiniLM-L6-v2](https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2).
Texts that mean alike get vectors pointing alike. The model was trained by
others; what is written here runs it, with no library.

```sh
minilm/fetch.sh        # once: about 90 MB, at a pinned revision, checked
go run ./cmd/search    # then choose "words and meaning" or "meaning only"
```

Without the model the engine runs as before, by keyword only.

### From text to a vector

The text is cut into the pieces the model knows, an unknown word becoming
several parts of words:

```go
{{#include ../capstone/minilm/tokenizer.go:wordpiece}}
```

Each piece starts as a fixed vector for itself and its place. Six times over,
every piece then looks at every other and takes on some of what it finds there:

```go
{{#include ../capstone/minilm/encode.go:attention}}
```

```go
{{#include ../capstone/minilm/encode.go:encode}}
```

The model reads at most 256 pieces at once, so a longer page is read in
stretches, each with the title in front, and the graph holds them all:

```go
{{#include ../capstone/search/vectors.go:graph}}
```

A test compares the token numbers and vectors with those of the official
implementation.

### Is it worth having?

One run of 50 queries over 237 crawled pages of the author's own sites, each
query saying what a page is about in other words than the page uses:

| | right page first | in the first five |
|---|---|---|
| keyword search, all words | 0 | 0 |
| BM25 accepting any of the words | 14 | 30 |
| hashed word counts as vectors | 3 | 9 |
| the model | 31 | 45 |

The queries were written to avoid the pages' words, which is where meaning
helps most, so this says nothing about queries that use them: keyword search
remains the default.

### Words and meaning together

Neither list is enough alone: keywords miss a paraphrase, and meaning can
rank a page that merely sounds near above one that holds the exact term.
`Hybrid` (`mode=hybrid`) runs both and merges them by reciprocal rank fusion:
a page scores the sum of `1/(60+rank)` over the lists that hold it. A BM25
score and a cosine share no scale, so only ranks are compared, and nothing
needs tuning. A page found by both beats one found by either, and a page found
by one is kept. It is 50 deep in each list, and the score shown is the fused
one. The test checks the ordering on a small site with a stand-in model; no
measurement on real pages has been made, so whether it beats either list alone
there is not claimed.

### Finding the nearest without looking at all of them

Comparing a query with every vector takes time in proportion to their number.
HNSW keeps a graph instead, each vector linked to some near ones. A search
starts somewhere and keeps moving to whatever is closest to the query:

```go
{{#include ../capstone/hnsw/hnsw.go:layer}}
```

On one layer that would take many short steps to cross the set, so there are
several. Each holds about a sixteenth of the vectors of the layer below, and a
search runs down from the top, where steps are long, like a
[skip list](skip_list.md). A new vector is linked in by searching for it:

```go
{{#include ../capstone/hnsw/hnsw.go:add}}
```

Which neighbours to link matters. Taking only the closest would leave a tight
cluster linked to itself alone, with no way in:

```go
{{#include ../capstone/hnsw/hnsw.go:choose}}
```

Equal vectors need separate care: they would fill each other's lists and cut
the graph into pieces, so the graph holds only one of each.

### What it costs in missed results

`go run ./cmd/hnsw` asks for the ten nearest of 20,000 vectors of 64 numbers,
and checks the answers against comparing with all of them. `ef` is how many
candidates a search keeps. One run on an 18-thread machine, one search at a
time:

| | clustered: found | speed-up | uniform: found | speed-up |
|---|---|---|---|---|
| every vector | 100% | 1x | 100% | 1x |
| ef 10 | 95.5% | 27x | 26.2% | 18x |
| ef 40 | 100% | 14x | 61.3% | 6.9x |
| ef 160 | 100% | 5.0x | 93.1% | 2.1x |
| ef 640 | 100% | 1.1x | 99.9% | 0.6x |

Clustered vectors gather around a hundred centres, as documents gather around
topics, and the index does well. Uniform ones point every way alike: nothing
is much nearer than anything else, the graph has little to follow, and finding
nearly everything costs more than looking at all of it. The times depend on the
machine; the shares found do not.

## Assumptions and choices

**What it assumes**

- A few thousand pages: the index is rebuilt in memory.
- Pages are mostly English.
- The sites crawled publish their rules in `robots.txt`.

**Beyond the basic algorithm**

- Search by meaning next to keywords, with the graph's recall and speed measured against comparing everything.
- The crawler rate-limits each host and follows redirects only through the same rules as links.

**Choices made**

- **A pretrained model run by this project's own Go code**, so that there is real meaning to search by and still no dependency. It is slow on a CPU.
- **Words first, links second:** BM25, nudged by PageRank.
- **Crawled pages and posting lists on disk, everything derived in memory**, which keeps the formats few.

## Limitations

- A page that failed is not asked for again, and a host given up on stays so for
  the rest of the crawl.
- Every crawl starts over, and the index is rebuilt in memory, which suits
  thousands of pages rather than millions.
- A Bloom filter can mistake a new address for a seen one, so about one page in
  a thousand may be skipped on a large crawl.
- No stemming: `lock` does not find `locks`.
- The model reads English. It runs on the CPU at about a second and a half for
  each stretch of text on one core, so the first indexing of a few hundred
  pages takes minutes. Unchanged pages are not read again.
- Accents are removed only from letters that have them built in, and no other
  Unicode normalisation is done.
- The graph is built in memory each time the index is opened, and no vector can
  be removed; a new crawl builds it again.
- The measurements above are of made-up vectors, not of crawled pages, and a
  few thousand pages are few enough to compare with all of them.
- No JavaScript is run, and the HTML scanner is not a full HTML5 parser.
- Pages over 1 MiB are cut short.

The source is in
[`capstone/search`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/search).
