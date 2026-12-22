# Capstone: a stream processor

> **Patterns:** [exactly once](patterns.md#write-each-result-exactly-once), [safe retry](patterns.md#a-retry-must-not-apply-twice), [backoff](patterns.md#retry-without-piling-on)

Counts and sums the events on a [message broker](broker.md) topic in windows of
time, and writes each result to another topic exactly once, however often it
crashes.

## Architecture

| Piece | What it does here | Background |
|---|---|---|
| [`broker`](broker.md) | holds the input and the output, and drops what a producer sends twice | [Raft](raft.md) |
| [`objstore`](object_store.md) | keeps the checkpoint | [Erasure-coded object store](object_store.md) |
| `heap` | finds the window that closes next | [Binary heap](heap.md) |

## Run it

From `capstone/`, with the three brokers and the object store running:

```sh
go run ./cmd/broker -id b1     # and b2, b3
go run ./cmd/objstore
go run ./cmd/stream            # reads stream.json
```

An event is a message whose value gives a time in milliseconds and a number; its
key says what it is about. It may say that it is in the format `event/1`, in the
`format` [header](broker.md#headers-formats-and-expiry), and results are marked
`window/1`:

```sh
curl -L -d '{"key":"sensor-1","value":"{\"time\":1000,\"value\":7}"}' localhost:8201/topics/events/messages
curl -L 'localhost:8201/topics/windows/partitions/0'
```

The sample job sums each key over each minute. A result appears only once every
partition of the input has moved past the end of its window, or been given up on
for being quiet.

## Event time and watermarks

Events carry the time they happened, which is not the order they arrive in. A
window can be closed only by deciding that no more of its events are coming. The
**watermark** is that decision: every partition has reached some time, less the
lateness allowed, and windows ending by then are written out. An event older than
that is dropped.

```go
{{#include ../capstone/stream/window.go:add}}
```

## Messages that are not events

With `"invalid"` set to a topic, a message that is not an event, or is in a
format the job does not know, is sent on to it with headers saying why and where
it was. It is numbered by its place in the input, under the job's name, so
reading the input again stores nothing twice.

## A quiet partition

A partition that gets no events would hold back every window. Giving up on it
after a while is easy to do and hard to do exactly: *when* a partition went quiet
depends on who was looking. A job that restarted, or a second copy, would decide
differently, count different events as late, and number its results differently.

So the decision is made once and written down. A job that has seen nothing new in
a partition for `idle_ms`, while others have moved ahead of it, writes a marker
into that partition saying how far it is now taken to be. The marker is input
like any other:

```go
{{#include ../capstone/stream/job.go:idle}}
```

An event that turns up afterwards, older than the marker allows, is late.

## Exactly once

A job that dies after writing a result, and before recording that it did, writes
it again. Nothing can prevent that, so the second copy has to be recognised.

The [broker](broker.md#delivery-guarantees) already refuses a sequence number a
producer has used. What is needed is for a job to give the same result the same
number after a restart, although it may then read the partitions in another
order. Two rules above see to that:

- **Late is judged by the event's own partition.** Judged by the watermark of
  them all, an event could be late in one run and counted in the next, depending
  on which partition was read first.
- **Windows close in order of end time, then key.** No event that is counted can
  belong to a window already closed, so the list of all results is fixed by the
  input, and a result's number is its place in that list.

A job therefore needs no transaction and no lock. It reads from its checkpoint,
computes the same results, and sends them; the broker keeps those it did not
have:

```go
{{#include ../capstone/stream/job.go:step}}
```

A checkpoint is saved only when every result it counts has been stored. Two
copies of a job may run at once: whichever is ahead writes, and the other is
refused.

## Testing

The [correctness lab](correctness_lab.md) runs three brokers, three object store
nodes and two copies of one job, with lost and delayed messages, partitions,
crashes and power cuts. Afterwards it works out from the input logs, with none of
the processor's code, what the results should be, and requires the output topic
to hold exactly those, in order.

To check the check, four bugs were planted one at a time, and it caught each:

- sending results without a producer ID,
- restarting the numbering after a restore,
- judging lateness by the other partitions too,
- skipping a message after a restore.

## When a round fails

A round that cannot reach a broker or the store is tried again. Retrying at the
polling rate would keep knocking on a node that is trying to come back, so the
wait doubles while rounds keep failing, up to five seconds, and is picked at
random within a factor of two, so that copies of the job spread out:

```go
{{#include ../capstone/backoff/backoff.go:delay}}
```

The [workflow engine](workflow.md) spaces the retries of a failed task the same
way, and the [Byzantine-tolerant store](byzantine.md) its requests to change
replicas.

## Assumptions and choices

**What it assumes**

- Servers stop, and never lie.
- Only the job writes to its output topic.
- Others reading the input can tell a job's markers from events.
- The input is retained until the job has processed it.
- Events are no further out of order than the lateness allows; the rest are dropped.

**Beyond the basic algorithm**

- Output is written exactly once, including when two copies of the job run.
- A job that finds its input trimmed stops, instead of giving wrong totals.
- A job with changed settings does not take up the old one's checkpoint or numbering.

**Choices made**

- **Results that depend only on the input**, instead of a transaction across the output and the checkpoint, which the broker does not offer.
- **The watermark is the slowest partition**. A quiet one is moved on by a marker in the input, not by a clock in the job, so results still depend only on the input.
- **One checkpoint object**, holding offsets and open windows.

## Limitations

- A window stays open until later events, in some partition, close it. If all
  fall quiet, the last windows wait.
- A producer slower than `idle_ms` has its events counted late.
- One process reads every partition; there is no scaling out.
- Each result is written by a request of its own.
- The open windows must fit in one object of 8 MiB.
- Times are non-negative whole milliseconds, and sums wrap around if they overflow.
- There is no authentication or TLS.

The source is in
[`capstone/stream`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/stream).
