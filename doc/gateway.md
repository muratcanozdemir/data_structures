# Capstone: an API gateway

> **Patterns:** [shared limit](patterns.md#limit-a-client-across-several-instances), [caching](patterns.md#avoid-doing-the-same-work-twice), [failure detection](patterns.md#notice-a-failed-node), [circuit breaker](patterns.md#stop-calling-what-keeps-failing), [bulkhead](patterns.md#keep-one-slow-dependency-from-taking-the-rest)

A reverse proxy whose rate limits hold even when a client spreads its requests
over several instances.

## Architecture

| Piece | What it does here | Background |
|---|---|---|
| `limiter` | decides whether a request may pass | [Token bucket](token_bucket.md), [Leaky bucket](leaky_bucket.md) |
| `ring` | gives each client one owning gateway | [Consistent hashing](consistent_hashing.md) |
| `lru` | bounds the buckets and the response cache | [LRU cache](lru_cache.md) |
| `breaker` | stops calling an upstream that keeps failing | |
| `sketch` | finds heavy users, counts distinct ones | [Count-min](count_min_sketch.md), [HyperLogLog](hyperloglog.md) |
| `crdt`, `gossip` | combines statistics across instances | [CRDTs](crdt.md), [Gossip](gossip.md) |

A gateway that receives a request asks the client's **owner**, which holds the
only bucket for that client. That keeps the limit exact at the cost of one
internal call. If the owner is unreachable, the gateway decides on its own: it
*fails open*, and for that time a client may get an extra allowance.

## Run it

From `capstone/`, start an upstream and three gateways, each in its own terminal:

```sh
go run ./cmd/proximity                                   # something to proxy
go run ./cmd/gateway -id g1 -listen 127.0.0.1:8081
go run ./cmd/gateway -id g2 -listen 127.0.0.1:8082
go run ./cmd/gateway -id g3 -listen 127.0.0.1:8083
```

```sh
for i in $(seq 15); do
  curl -s -o /dev/null -w '%{http_code} ' -H 'X-API-Key: demo' localhost:808$((i%3+1))/
done
curl localhost:9101/stats
```

The first ten requests pass and the rest get `429` with `Retry-After`.

## A failing upstream

A rate limit protects the upstream from its clients. The gateway also needs
protection from the upstream: requests that wait on a slow one pile up, each
holding a connection, and the routes that are fine suffer with them. Each route
therefore has three guards of its own:

| Setting | Default | What happens |
|---|---|---|
| `timeout_ms` | 10000 | an upstream that says nothing for this long is given up on: `504` if it had not answered yet, a broken-off response if it had |
| `max_in_flight` | 100 | a request over the limit gets `503` at once, without queueing |
| `break_after`, `cooldown_ms` | 5, 5000 | after that many failures in a row the breaker opens and requests get `503` with `Retry-After`. After the cooldown one request is let through to probe |

A failure is a timeout, a connection that fails or breaks, or an answer of
`502`, `503` or `504`. A `500` is not: it is more often one request that the
application cannot handle than an upstream that is down.

The timeout runs only while the gateway waits on the upstream. A client that is
slow to send or to read, or that gives up, is not counted against the upstream,
or any client could open the breaker for everyone. Cached responses are still
served while a route is full or its breaker open.

```go
{{#include ../capstone/breaker/breaker.go:allow}}
```

## Statistics without a database

Each gateway counts what it sees. Everything it counts can be merged in any
order, so gossip alone gives every instance the cluster-wide picture:

```go
{{#include ../capstone/gateway/stats.go:state}}
```

A restarted gateway counts from zero, so under its old name merging would hide
its new requests behind the larger numbers the others remember. Each run
therefore counts under a name of its own. A counter's entry is a few bytes, but
a count-min sketch is not, so only the last four runs of a gateway keep theirs.

## Assumptions and choices

**What it assumes**

- The gateways trust each other, on a private network.
- An API key names a client. Nothing checks that it is genuine.
- Letting a request through by mistake is better than refusing everyone.

**Beyond the basic algorithm**

- The limit holds across instances, not only in one process.
- Cluster-wide statistics need no database, and survive restarts without double counting.

**Choices made**

- **One owner per client** holds the only bucket: an exact limit for one internal call, instead of shared storage or approximate counting.
- **Fail open** when the owner cannot be reached.
- **Refuse at once** when a route is full or broken: a queue would only move the pile-up.
- **Guards per route and per gateway**, with nothing shared: each gateway learns of a failing upstream from its own requests.
- **Mergeable state** (counters and sketches) for statistics, so gossip in any order is enough and no consensus is needed.

## Limitations

- API keys are **not verified**. A client that invents keys gets a fresh limit
  each time, so check them before relying on this against abuse.
- `max_in_flight` counts per gateway, so the upstream can see that many from each.
- The gateway does not time out its **clients**, so enough slow ones can fill a route's places.
- A streamed response that is silent for longer than `timeout_ms` is cut off.
  An upgraded connection, such as a WebSocket, is not timed, and holds its place
  until it closes.
- A bucket is lost when its owner restarts or it falls out of the LRU cache.
- The admin address (`/stats`, `/internal/`) has no authentication: keep it
  private.

The source is in
[`capstone/gateway`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/gateway).
