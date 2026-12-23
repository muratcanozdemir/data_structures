# Capstone: transforming and routing messages

> **Patterns:** [exactly once](patterns.md#write-each-result-exactly-once), [consumers](patterns.md#share-work-among-consumers)

Applications that share a [message broker](broker.md) rarely agree on what a
message looks like, or on where it should go next. These handlers, for consumers
of the [client library](messaging_client.md), change messages on their way from
one topic to another.

## Architecture

| Piece | What it does here | Messaging pattern |
|---|---|---|
| a topic with a format | takes one type of data only | Datatype Channel |
| `Enrich` | adds what the sender did not know | Content Enricher |
| `Keep` | removes what readers have no use for | Content Filter |
| `Normalize` | turns many formats into one | Normalizer |
| `Canonical` | the one model they are turned into | Canonical Data Model |
| `Step` | sends a message along the route written on it | Routing Slip |

## One type to a topic

With `"formats": {"orders": "order/1"}` in the broker's configuration, the topic
takes only messages whose [format header](broker.md#headers-formats-and-expiry)
says `order/1`, however they are sent. A reader then knows what it will get:

```go
{{#include ../capstone/broker/server.go:format}}
```

## Changing what a message says

```go
{{#include ../capstone/transform/content.go:enrich}}
```

```go
{{#include ../capstone/transform/content.go:filter}}
```

A message that cannot be changed is [invalid](broker.md#channels-for-messages-that-fail)
and goes where the consumer sends those; a lookup that is merely down is tried
again.

## One model in the middle

With a translation from every format to every other, adding an application means
writing one for each that is there. With a model in the middle it means two, to
the model and from it:

```go
{{#include ../capstone/transform/canonical.go:canonical}}
```

## A route that travels with the message

A routing slip lists the topics still to be visited. Each step does its work and
sends the message to the next, knowing nothing of the route, so a new order of
steps needs no change to any of them:

```go
{{#include ../capstone/transform/slip.go:slip}}
```

## Assumptions and choices

**What it assumes**

- The values that are enriched or filtered are JSON objects.
- Senders mark their messages with a format.
- There is a consumer on each topic a routing slip names.

**Choices made**

- **A field the message has wins** over what a lookup says of it.
- **The broker checks the format header, not the value**, which only a reader of
  that format can judge.
- **Every transform is a handler**, so it gets the consumer's transactions,
  retries and channels for failures.

## Limitations

- A format is matched as a whole: there is no range of versions.
- The canonical model is one Go type, and a change to it is a change to every
  translation.
- A routing slip has no branches and no way back.
- A transform reads and writes a topic, which costs a hop each.
- There is no authentication or TLS.

The source is in
[`capstone/transform`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/transform).
