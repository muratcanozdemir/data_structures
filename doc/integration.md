# Capstone: connecting what is outside the broker

> **Patterns:** [exactly once](patterns.md#write-each-result-exactly-once), [safe retry](patterns.md#a-retry-must-not-apply-twice), [isolation](patterns.md#isolate-concurrent-transactions), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file)

Most applications were not written for a [message broker](broker.md). Some can
only read and write files, some keep everything in a database, some speak HTTP,
and some sit behind another broker. This is how each is joined on.

## Architecture

| Piece | What it does here | Messaging pattern |
|---|---|---|
| `Export`, `Import` | moves messages to files and from them | File Transfer |
| `Shared` | a [SQL database](sql_database.md) several applications work in | Shared Database |
| `Outbox`, `Webhook`, `Call` | joins an application by its database or by HTTP | Channel Adapter |
| `Bridge` | copies a topic from one cluster to another | Messaging Bridge |
| `Bus` | joins applications that each speak their own format | Message Bus |

Beside [remote calls](patterns.md) and messaging, files and a shared database are
the other ways to integrate applications, and the only two here that need no
broker at all.

## Files

A file appears whole, by being renamed into place, and its name says which part
of which partition it holds, so an export that was stopped knows where to go on.
It removes what was half written, so only one export at a time works in a
directory:

```go
{{#include ../capstone/connect/files.go:export}}
```

An import numbers each line under a name that includes a digest of the file, so
one sent halfway and then again is stored once:

```go
{{#include ../capstone/connect/files.go:import}}
```

## A shared database

Applications that share a database are joined by its tables. The database's
serializable transactions keep them out of each other's way:

```go
{{#include ../capstone/connect/database.go:shared}}
```

## Adapters

An application that keeps its data in a database cannot change it and send a
message in one step. It writes the message into a table in the same transaction
as the change, and an adapter sends what is in the table:

```go
{{#include ../capstone/connect/database.go:add}}
```

One that can only make HTTP requests posts its messages, and may name each with
an `Idempotency-Key`:

```go
{{#include ../capstone/connect/http.go:webhook}}
```

```go
{{#include ../capstone/connect/http.go:call}}
```

## A bridge between clusters

```go
{{#include ../capstone/connect/bridge.go:bridge}}
```

Two bridges, one each way, keep a topic in both places. Each message carries the
cluster it came from, so it is not sent back.

## A bus

A bus is one topic in a [canonical model](transforms.md#one-model-in-the-middle),
with a pair of adapters for each application. Each writes and reads its own
format and knows none of the others:

```go
{{#include ../capstone/connect/bus.go:bus}}
```

## Assumptions and choices

**What it assumes**

- Files are renamed into place, never written where they are read.
- A database's outbox is drained under a broker that remembers its numbers.
- An application behind `Call` can be given a message twice.
- A bridge's clusters have names of their own.

**Choices made**

- **Every way in is numbered**, so that what is tried again is not stored again.
- **The outbox table names itself at random**, so a database made anew is not
  mistaken for the old one.
- **A bridge copies the time a message has left**, not the moment it ends, since
  the other cluster stamps its own.

## Limitations

- The broker forgets a producer once its last message is trimmed, so a file, a
  key or an outbox row sent again much later is stored again.
- A bridge keeps neither offsets nor the order between partitions.
- The shared database is one process's: it has no server of its own.
- A message that a bus cannot read goes to the dead letter topic; the sender is
  not told.
- There is no authentication or TLS, the webhook included.

The source is in
[`capstone/connect`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/connect).
