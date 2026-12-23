# Capstone: a message broker

> **Patterns:** [copies](patterns.md#keep-copies-that-agree), [safe retry](patterns.md#a-retry-must-not-apply-twice), [consumers](patterns.md#share-work-among-consumers), [fencing](patterns.md#stop-a-holder-that-stalled), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [partitioning](patterns.md#split-data-across-nodes)

Topics split into partitions, each an ordered, replicated log that consumers read
at their own pace, in the style of Kafka.

## Architecture

| Piece | What it does here | Background |
|---|---|---|
| `raft`, `group` | replicates each partition, and the consumer-group state | [Raft](raft.md) |
| `record` | keeps each Raft log on disk | [Write-ahead log](wal.md) |
| `ring` | sends messages with the same key to the same partition | [Consistent hashing](consistent_hashing.md) |
| `limiter`, `lru` | limits each producer | [Token bucket](token_bucket.md), [LRU cache](lru_cache.md) |

Every partition is its own Raft group with its own leader. A request to the wrong
node is redirected.

## Run it

From `capstone/`, in three terminals:

```sh
go run ./cmd/broker -id b1
go run ./cmd/broker -id b2
go run ./cmd/broker -id b3
```

```sh
curl -L -d '{"producer":"p1","seq":1,"key":"user-7","value":"hello"}' localhost:8201/topics/jobs/messages
curl -L 'localhost:8201/topics/jobs/partitions/1?offset=0'
curl -L -d '{"member":"w1"}' localhost:8201/groups/workers/topics/jobs/join
```

## Delivery guarantees

**Appending is idempotent.** If a reply is lost, the producer cannot know whether
its message was stored. It sends the same `seq` again, and the partition returns
the original offset instead of appending twice. Reusing a number for a different
message, as a producer does if it restarts its count, is refused. The check runs inside the
replicated state machine, so it survives a change of leader:

```go
{{#include ../capstone/broker/machines.go:apply}}
```

**Consuming is at-least-once.** A consumer reads, processes, then commits an
offset. If it dies between the last two, its successor processes those messages
again. Committing first would give at-most-once instead.

A message goes to the partition its key hashes to, unless the producer names one
with `"partition"`. The [stream processor](stream_processor.md#a-quiet-partition)
does that to write into a partition that has gone quiet.

**Order holds within a partition,** not across a topic.

**Reads are current.** A leader confirms that it still leads before answering,
a fix that came out of the [correctness lab](correctness_lab.md).

## Headers, formats and expiry

A message may carry **headers**, names with values that are about the message and
not part of it, and a **time to live** in milliseconds:

```sh
curl -L -d '{"value":"{\"time\":1000,\"value\":7}","headers":{"format":"event/1"},"ttl_ms":60000}' localhost:8201/topics/events/messages
```

The `format` header is a format indicator: it says which format, and which
version of it, the value is in, so that a reader can refuse what it does not
understand instead of misreading it. The [stream processor](stream_processor.md)
counts an event in a format it does not know as a bad one.

A message whose time to live has run out is left out of fetches. It stays in the
log until retention trims it, so a consumer can see gaps in the offsets, and
`?expired=include` still returns it. A reader that must get the same answer
whenever it reads needs that: the stream processor's results are exact only
because its input does not change under it.

The leader stamps the time it took the message into the log entry, so every
replica works out the same expiry. Whether it has passed is judged by the clock
of whichever node leads when it is fetched, so servers whose clocks disagree
move the expiry by that much. At most 32 headers, of 4 KiB together, are taken.

## Channels for messages that fail

Two kinds of message need somewhere to go other than to be forgotten.

A **dead letter** is one the system could not deliver. With `"dead_letter"` set
to a topic in the configuration, a message whose time to live runs out is copied
there, with headers `x-reason` and `x-origin` saying why and from where. Each
partition's leader looks for them once a second, and moves them in two steps
through its Raft log, so that a leader lost on the way leaves the next one
knowing what remains:

```go
{{#include ../capstone/broker/deadletter.go:sweep}}
```

The copies are numbered when they are set aside, and the number goes with them
as a producer's sequence number does, so sending one twice stores it once. A
message that retention trims before it has expired is not a dead letter, and one
trimmed before the leader has seen it expired is lost.

An **invalid message** is one that arrived and made no sense to its reader. Only
the reader can tell, so it is the reader that passes it on: the
[stream processor](stream_processor.md#messages-that-are-not-events) does.

Between servers of one cluster, `outbox` sends what a consensus protocol will
say again if it has to, so it retries nothing. A message too large for one
request goes in parts, beside the small ones. It counts what it could not send
in `outbox_dead_letters_total`, and hands it to a caller that asks.

## Transactions

A consumer that answers a message has two things to do: send the answer, and
commit that it has read the message. `POST /transactions` takes both, and the
coordinator of the groups records them in **one entry** of its log, the messages
in an outbox:

```go
{{#include ../capstone/broker/transaction.go:transact}}
```

Its leader then passes the outbox on to the partitions, in order and numbered,
so that passing a message on twice, as a new leader may, stores it once. A
commit sent again is told apart by its offsets, which have all been reached, or
for a sender that reads nothing, by its own sequence number.

A transaction is all or nothing, and no message of it is seen before it has
committed. It is **not isolated**: the messages reach their partitions one after
another, so a reader may see one before the rest. The
[client library](messaging_client.md) builds on this.

Producer names beginning `broker/` are the broker's own, for the messages it
passes on, and are refused from a client.

## Consumer groups

Members of a group share the partitions of a topic. Calling `join` is also the
heartbeat: a member that stops is dropped and its partitions are handed out
again. Each change of membership starts a new **generation**, and a commit from
an older one is refused, so a consumer that stalled and woke up cannot move an
offset that now belongs to someone else.

A session is timed by the group coordinator's leader on its own monotonic clock,
like a [lock lease](lock_service.md#expiry-in-a-replicated-machine), so servers
whose clocks disagree cannot drop a member early.

## Assumptions and choices

**What it assumes**

- Servers stop, and never lie.
- A producer has one request in flight per partition, and counts its sequence numbers up.
- Consumers can process a message twice without harm.
- Retained messages fit in memory.
- Where messages expire, the servers' clocks agree closely enough.

**Beyond the basic algorithm**

- Appends are idempotent across a change of leader.
- A consumer that stalled cannot move an offset it no longer owns, and sessions are timed without comparing clocks.
- A fetch confirms that the leader still leads, so it does not answer with stale data.

**Choices made**

- **A Raft group per partition** instead of Kafka's in-sync replica set: the same replication code as the key-value store, at the cost of needing a majority.
- **At-least-once consumption**, leaving the order of processing and committing to the consumer.
- **Group state goes through Raft too**, rather than a separate coordinator service.

## Limitations

- The messages of a transaction become visible one at a time, and at most 10,000
  wait to be passed on; further transactions are turned away.
- A dead letter that the dead letter topic refuses, such as one for a topic that
  has since been removed, is logged and dropped.
- Partitions are held in memory and copied whole into snapshots. Retention is a
  number of messages; a time to live hides a message but frees nothing.
- Only a producer's latest sequence number is kept, so it must have one request
  in flight per partition. It is forgotten once that message has been trimmed,
  after which a very late retry would be appended again.
- Every fetch writes a log entry, to confirm the leader still leads.
- The set of nodes is fixed and every node holds every partition.
- The rate limit is per partition leader, not global as in the
  [API gateway](gateway.md).
- There is no authentication or TLS.

The source is in
[`capstone/broker`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/broker).
