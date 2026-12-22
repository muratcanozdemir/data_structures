# Capstone: a client for the broker

> **Patterns:** [exactly once](patterns.md#write-each-result-exactly-once), [safe retry](patterns.md#a-retry-must-not-apply-twice), [consumers](patterns.md#share-work-among-consumers), [backoff](patterns.md#retry-without-piling-on)

What a program uses to talk to the [message broker](broker.md), so that the rest
of it need not know how. A program works with its own types; the library turns
them into messages, hands them out to workers, and commits what was read
together with what came of it.

## Architecture

| Piece | What it does here | Messaging pattern |
|---|---|---|
| `Client` | speaks the broker's interface, going from node to node | Message Endpoint |
| `Mapper` | turns a value into a message and back | Messaging Mapper |
| `Gateway` | offers `Send` and `Ask` in the program's own types | Messaging Gateway |
| `Consumer` | reads as a member of a group, taking what it selects | Selective Consumer, Message Dispatcher |
| `Activate` | calls a plain function for each message | Service Activator |
| `Commit` | moves the group on and sends the answers, or neither | Transactional Client |

The [stream processor](stream_processor.md) talks to the broker through it too.

## A service that knows nothing of messaging

A service is a function from a request to a response. `Activate` makes a handler
of it: the request is read by a mapper, and the answer goes to the topic the
request names in its `reply-to` header, carrying the request's
`correlation-id`:

```go
{{#include ../capstone/mq/gateway.go:activate}}
```

On the other side, a gateway hides that there are messages at all:

```go
{{#include ../capstone/mq/gateway.go:ask}}
```

A mapper marks what it writes with a [format](broker.md#headers-formats-and-expiry)
and refuses another, so that a later version of a type is not misread as this
one.

## Rounds of a consumer

```go
{{#include ../capstone/mq/consumer.go:poll}}
```

The messages of a round go to several workers. Those with the same key go to the
same worker, so they are handled in order; those the consumer does not select
are passed over, and the group's offset moves past them.

A message that fails is tried a few times, and then becomes a message to the
dead letter topic, or at once to the invalid message topic if no attempt could
succeed. That message is part of the transaction that moves past the original,
so it is neither lost nor kept twice. With nowhere to put it, the consumer stops
before it and tries again in the next round.

## Transactions

Committing an offset and sending an answer as two requests leaves a gap: a crash
between them loses the answer or sends it twice. The broker takes both in one
request, which its coordinator records in [one log entry](broker.md#transactions).

So each message leads to its answers **once**, though the handler may run more
than once: a round whose commit is refused, because the group changed, is read
again by its new owner. What a handler does besides returning messages, such as
writing to a database, must bear that.

## Assumptions and choices

**What it assumes**

- Each member of a group has a name of its own, and so does each sender, for all time.
- A handler can be run twice on a message.
- The reply topic keeps an answer until the one who asked has read it.

**Choices made**

- **A round commits each partition by itself**, so a failure in one does not
  hold back the others.
- **Asking waits its turn**: one gateway reads the reply topic for one question
  at a time. Use a gateway each for several at once.
- **A failed message goes into the transaction**, rather than being sent apart.

## Limitations

- Consumers poll; the broker pushes nothing.
- A round that outlasts the group's session is handled, then refused, and done
  again.
- A gateway reads every partition of its reply topic to find its answers.
- Answers to questions given up on stay in the reply topic.
- There is no authentication or TLS.

The source is in
[`capstone/mq`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/mq).
