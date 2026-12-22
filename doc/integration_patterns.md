# Enterprise integration patterns

The 65 patterns of Hohpe and Woolf's
[*Enterprise Integration Patterns*](https://www.enterpriseintegrationpatterns.com/patterns/messaging/toc.html),
in the book's order, and which of them the capstones implement. It is a
checklist beside [Patterns](patterns.md), which starts from the problems.

- **Yes** (45): the code does what the pattern describes.
- **Partly** (15): a form of it, with the difference given.
- **No** (5): not implemented. A note says what is there instead, if anything.

Much of what is marked here is done with direct HTTP requests or inside one
process, not over message channels; the last column says which where it matters.
The marks come from reading the code. No test is written to check a pattern as
the book states it, and the capstones were not designed from this list.

## Integration styles

| Pattern | Here | Where, and how far |
|---|---|---|
| File Transfer | No |  |
| Shared Database | No |  |
| Remote Procedure Invocation | Yes | Clients and servers talk in JSON over HTTP (`jsonhttp`) |
| Messaging | Yes | The [stream processor](stream_processor.md) takes its input from the [broker](broker.md) and writes its results back to it |

## Messaging systems

| Pattern | Here | Where, and how far |
|---|---|---|
| Message Channel | Yes | A topic of the [broker](broker.md) |
| Message | Yes | `broker.Message`: offset, key, value and [headers](broker.md#headers-formats-and-expiry) |
| Pipes and Filters | Partly | The [stream processor](stream_processor.md) is one filter between two topics. The [ledger](ledger.md) is a chain of stages (replicas, prover, log, reader), joined by HTTP requests and not by channels. [Dataflow](dataflow.md) chains many operators, but inside one process |
| Message Router | Partly | The [broker](broker.md) picks a partition from the key. It does not choose between topics |
| Message Translator | Partly | `Map` in [dataflow](dataflow.md), inside one process |
| Message Endpoint | Yes | The [client library](messaging_client.md), which the [stream processor](stream_processor.md) uses too |

## Messaging channels

| Pattern | Here | Where, and how far |
|---|---|---|
| Point-to-Point Channel | Yes | A consumer group of the [broker](broker.md) gives each partition to one member. Only commits are fenced, so a message can be handled twice |
| Publish-Subscribe Channel | Yes | Every consumer group of the [broker](broker.md) reads the whole topic |
| Datatype Channel | Yes | A [broker](broker.md) topic may be set to take [one format only](transforms.md#one-type-to-a-topic) |
| Invalid Message Channel | Yes | The [stream processor](stream_processor.md#messages-that-are-not-events) sends what is not an event to a topic of its own |
| Dead Letter Channel | Yes | The [broker](broker.md#channels-for-messages-that-fail) moves expired messages to a topic named for them |
| Guaranteed Delivery | Yes | The [broker](broker.md) answers after a [Raft](raft.md) group has stored the message. It keeps a fixed number of messages in each partition, read or not. The [leaderless store](dynamo.md) also holds a write for a replica that is down until that replica has it |
| Channel Adapter | No |  |
| Messaging Bridge | No |  |
| Message Bus | No |  |

## Message construction

| Pattern | Here | Where, and how far |
|---|---|---|
| Command Message | Yes | The entries of the replicated logs, such as those of the broker's partitions and consumer groups |
| Document Message | Yes | The window results that the [stream processor](stream_processor.md) writes |
| Event Message | Yes | The timestamped events that the [stream processor](stream_processor.md) reads |
| Request-Reply | Yes | [Raft](raft.md) and [Paxos](paxos.md) send a request one way and get the answer as another message |
| Return Address | Yes | Consensus messages name their sender, and the answer goes there |
| Correlation Identifier | Yes | The [lock service](lock_service.md) gives each command a random ID and matches the applied log entry to the waiting request by it. The [Byzantine store](byzantine.md) does the same with client and sequence number. [Raft](raft.md) itself matches by term and log index |
| Message Sequence | Partly | A shard move in [distributed SQL](distributed_sql.md) sends the data in parts, each saying where the next begins. The parts have no numbers or total |
| Message Expiration | Yes | A message of the [broker](broker.md#headers-formats-and-expiry) may have a time to live, after which fetches leave it out. It stays in the log until trimmed |
| Format Indicator | Yes | The `format` [header](broker.md#headers-formats-and-expiry) names a format and version, and the [stream processor](stream_processor.md) refuses one it does not know |

## Message routing

| Pattern | Here | Where, and how far |
|---|---|---|
| Content-Based Router | Partly | The [API gateway](gateway.md) routes requests by path prefix, which is their address more than their content |
| Message Filter | Partly | `Filter` in [dataflow](dataflow.md), inside one process. The [stream processor](stream_processor.md) drops late events, and the [ledger](ledger.md) reader skips logged entries that consensus did not produce |
| Dynamic Router | Partly | [Distributed SQL](distributed_sql.md) routes a key by a shard map that changes while it runs. Shard moves change it; receivers do not announce their own rules |
| Recipient List | Yes | The [leaderless store](dynamo.md) computes from the key which replicas get a write. The sender does this itself, over HTTP, with no router between channels |
| Splitter | Partly | A commit in [distributed SQL](distributed_sql.md) splits a transaction into one part for each shard. The parts are requests, not messages on a channel |
| Aggregator | Yes | The windows of the [stream processor](stream_processor.md): grouped by key and time, and complete when event time has passed. The [ledger](ledger.md) prover collects replies until enough signatures match |
| Resequencer | Partly | [Reliable UDP](reliable_udp.md) and [multiplexed streams](multiplexed_transport.md) put bytes back in order, below the level of messages |
| Composed Message Processor | Partly | The two-phase commit of [distributed SQL](distributed_sql.md) splits by shard, sends each part and needs every answer to be a yes. It asks one shard at a time |
| Scatter-Gather | Yes | The client of the [Byzantine store](byzantine.md) asks every replica at once and waits for enough identical answers. The [object store](object_store.md) and [leaderless store](dynamo.md) do the like. All are direct HTTP requests, not channels |
| Routing Slip | Yes | The [transforms](transforms.md) send a message through the topics listed in its header |
| Process Manager | Partly | A leader in [distributed SQL](distributed_sql.md) drives a shard move through its steps, but records only the move, not the step reached, so a new leader starts over. The [workflow engine](workflow.md) keeps a saga's state, but runs commands instead of exchanging messages |
| Message Broker | Partly | Despite its name, the [broker](broker.md) is a partitioned log: it does not route between channels |

## Message transformation

| Pattern | Here | Where, and how far |
|---|---|---|
| Envelope Wrapper | Yes | The [lock service](lock_service.md) wraps a Paxos message with its sender and carries heartbeats in the same envelope |
| Content Enricher | Yes | `Enrich` of the [transforms](transforms.md) |
| Content Filter | Yes | `Keep` of the [transforms](transforms.md) keeps the fields named |
| Claim Check | Partly | The [object store](object_store.md) sends the data to the nodes directly, and only a manifest of hashes and places goes through the Raft log |
| Normalizer | Yes | `Normalize` of the [transforms](transforms.md) reads each format it was told of into one |
| Canonical Data Model | Yes | `Canonical` of the [transforms](transforms.md): each application gives a way in and a way out |

## Messaging endpoints

| Pattern | Here | Where, and how far |
|---|---|---|
| Messaging Gateway | Yes | `Gateway` in the [client library](messaging_client.md) offers `Send` and `Ask` in a program's own types |
| Messaging Mapper | Yes | `Mapper` in the [client library](messaging_client.md) |
| Transactional Client | Yes | A [transaction](broker.md#transactions) commits offsets and the messages sent, both or neither, without isolation |
| Polling Consumer | Yes | The [stream processor](stream_processor.md) asks for the next messages when it is ready, as do the [ledger](ledger.md) prover and reader |
| Event-Driven Consumer | Yes | A consensus node handles each message as it arrives |
| Competing Consumers | Yes | Members of a consumer group of the [broker](broker.md) share the work by partition, not message by message |
| Message Dispatcher | Yes | A consumer of the [client library](messaging_client.md) hands messages to workers, one key to one worker |
| Selective Consumer | Yes | A consumer of the [client library](messaging_client.md) takes what it selects and passes over the rest |
| Durable Subscriber | Yes | The [broker](broker.md) stores each group's offsets. Messages trimmed while it was away are lost |
| Idempotent Receiver | Yes | The [broker](broker.md) remembers each producer's last number, so a retry is not stored twice. The [key-value store](capstone.md) and the [Byzantine store](byzantine.md) remember each client's |
| Service Activator | Yes | `Activate` in the [client library](messaging_client.md) makes a handler of a plain function |

## System management

| Pattern | Here | Where, and how far |
|---|---|---|
| Control Bus | Partly | Changes of membership go through the same consensus as the data, in [Raft](raft.md) and [HotStuff](byzantine.md). There is no channel for monitoring or other control |
| Detour | Yes | `Detour` of the [topic tools](channel_operations.md), turned by messages on a control topic |
| Wire Tap | Yes | `Tap` of the [topic tools](channel_operations.md) copies what passes, in one transaction with passing it on |
| Message History | Partly | [Traces](telemetry.md) follow a request between processes; a stored message carries none |
| Message Store | Yes | `Store` of the [topic tools](channel_operations.md) keeps a searchable copy in a file |
| Smart Proxy | Yes | `Proxy` of the [topic tools](channel_operations.md) has answers sent to itself, times them and passes them on |
| Test Message | Yes | `Prober` and `SeparateTests` of the [topic tools](channel_operations.md) |
| Channel Purger | Yes | A purge of a [broker](broker.md) partition drops its old messages; `Purge` of the [topic tools](channel_operations.md) empties a topic |

## The missing patterns

A ninth roadmap, being built. Each feature below exists to fill patterns marked
**No** above, and every one of them appears once. The order puts first what later
stages build on.

| Stage | New feature | Missing patterns it maps to | Where it fits |
|---|---|---|---|
| 6 | Connecting what is outside the broker | File Transfer, Shared Database, Channel Adapter, Messaging Bridge, Message Bus | New package over files, the [SQL database](sql_database.md) and a second broker cluster |

The 16 marked **Partly** are not part of this.
