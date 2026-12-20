# Metrics and tracing

A system that retries, breaks circuits and changes leaders hides its trouble
well. The [`telemetry`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/telemetry)
package makes it visible. It uses only the standard library and keeps
everything in the process's memory.

## What there is

- **Metrics** are counters, gauges and histograms of durations, written in the
  Prometheus text format.
- **Traces** are trees of timed spans. A request carries its trace to the next
  server in the W3C `traceparent` header.
- **Operations** are both at once: a step is counted by its result, timed, and
  where it is worth seeing, given a span.

Every server answers `GET /debug/metrics` and `GET /debug/traces`, the latter
with the latest 1024 spans as JSON. The gateway's client address is the
exception, since all its paths belong to the upstreams: ask its address in the
config instead.

```sh
go run ./cmd/kvnode -id n1
curl localhost:8001/debug/metrics
```

A command prints its spans and metrics to standard error when it ends if
`CAPSTONE_TELEMETRY` is set:

```sh
CAPSTONE_TELEMETRY=1 go run ./cmd/zk
```

## Where the numbers come from

| Source | What it gives |
|---|---|
| `serve` | requests by route and status, their time, how many are in flight, and a span for each |
| HTTP clients | requests sent by status, the time to an answer, and a span inside a traced request |
| Each capstone | its own steps: commits, proofs, scrubs, retransmissions and so on, named after the package |

## Limits

- Nothing is stored or sent anywhere. A restart forgets it all, and seeing one
  trace across processes means asking each for its spans.
- The debug addresses have no access control, like the rest of the capstone.
- Messages that servers send each other on their own, such as Raft's and
  gossip, are counted but start no traces. Nor does a trace follow a command
  through a replicated log: it shows the wait, not what each replica did.
- Spans record the route that matched, not the path, so that keys stay out of
  them.
- Metrics belong to a process. Nodes that share one, as in a demonstration,
  share their numbers.
