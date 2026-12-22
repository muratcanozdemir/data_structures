# Capstone: watching and steering a topic

> **Patterns:** [exactly once](patterns.md#write-each-result-exactly-once), [consumers](patterns.md#share-work-among-consumers), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file)

A running system on a [message broker](broker.md) has to be looked into and
adjusted without stopping it or changing its programs. These are tools for that,
built on the [client library](messaging_client.md).

## Architecture

| Piece | What it does here | Messaging pattern |
|---|---|---|
| `Tap` | copies everything that passes to a second topic | Wire Tap |
| `Detour`, `Switch` | sends messages through extra steps while a switch is on | Detour |
| `Store` | keeps a searchable copy of topics in a file | Message Store |
| `Proxy` | stands before a service and times its answers | Smart Proxy |
| `Prober`, `SeparateTests` | sends test messages and keeps them out of real output | Test Message |
| `Purge` | empties a topic | Channel Purger |

## Putting a tool into a running system

The broker does not let anything sit inside a topic. A tool goes in as a
consumer of the topic and writes to a second one, and whoever read the first is
moved to read the second. It moves messages on in
[transactions](broker.md#transactions), so none is lost or doubled on the way:

```go
{{#include ../capstone/mqops/route.go:tap}}
```

A detour is the same with a choice, made by a switch that messages on a control
topic turn. Every program that follows the topic turns with it, and one that
starts later reads where it stands:

```go
{{#include ../capstone/mqops/route.go:detour}}
```

## Timing a service

A smart proxy takes the requests meant for a service, has the answers sent to
itself, and passes them on. It must remember where each answer was wanted. It
writes that into the correlation identifier, which the service
[returns as it got it](messaging_client.md#a-service-that-knows-nothing-of-messaging),
so there is nothing to lose in a restart:

```go
{{#include ../capstone/mqops/proxy.go:proxy}}
```

## Test messages

A test message goes the whole way a real one does, marked with a `test` header.
Where a handler would write to real output, a wrapper writes to a topic for
tests instead:

```go
{{#include ../capstone/mqops/test.go:separate}}
```

## Keeping and removing messages

The message store reads by offset and belongs to no group, so it takes nothing
from anyone:

```go
{{#include ../capstone/mqops/store.go:collect}}
```

A purge is an entry in a partition's log that drops old messages from every
replica. Offsets are never used again. A consumer that had not got that far goes
on from the first message left, and one that must see every message, such as the
[stream processor](stream_processor.md), stops and says so:

```go
{{#include ../capstone/broker/purge.go:purge}}
```

## Assumptions and choices

**What it assumes**

- A service copies the correlation identifier to its answer.
- Whoever puts a tool in can move a topic's readers to the tool's output.
- The switch's control topic is small enough to read from the start.

**Choices made**

- **Tools are consumers**, so the broker needs nothing new for them, and only a
  purge changes it.
- **The proxy keeps no state**, at the price of a longer correlation identifier.
- **The store is a file of records**, searched by reading all of it.

## Limitations

- A tool adds a hop, and the order between partitions is not kept.
- The store holds everything in memory and never forgets.
- A switch turns each program when it next reads the control topic, not all at
  once.
- A proxy's counts start again with it, and times from two machines are only as
  good as their clocks.
- A message that loses its `test` header on the way is taken for real.
- Anyone who can reach the broker can purge it. There is no authentication or TLS.

The source is in
[`capstone/mqops`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/mqops).
