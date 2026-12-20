# Capstone: collaborative editor

> **Patterns:** [writable in partition](patterns.md#stay-writable-during-a-partition), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [failure detection](patterns.md#notice-a-failed-node)

Several people type in one document at once, from different servers, and may
carry on while disconnected. Nothing is locked and no edit is refused: the
document is a [CRDT](crdt.md), so everyone who has seen the same edits sees the
same text.

## Architecture

```text
 browser ◄──► server e1 ◄──gossip──► server e2 ◄──► browser
 CRDT           │  ▲                    │             CRDT
 IndexedDB      └──┴──── server e3 ─────┘             IndexedDB
```

| Piece | What it does here | Background |
|---|---|---|
| `crdt.mjs` | the text as a sequence CRDT, in the browser | [CRDTs](crdt.md) |
| `vclock` | what a replica has seen, so only the rest is sent | [Vector clocks](vector_clock.md) |
| `gossip` | picks a peer to level with, and notices dead ones | [Gossip](gossip.md) |
| `record` | checksummed log of operations on each server | [Write-ahead log](wal.md) |

The servers never work out what the text says. They keep operations and hand on
the ones that are missing.

## Run it

From `capstone/`:

```sh
go run ./cmd/editor        # three servers on ports 8500 to 8502
```

Open `http://127.0.0.1:8500` and `http://127.0.0.1:8501` side by side and type
in both. Tick **Work offline** in one, edit both, then untick it. To lose a
whole server, run each in its own terminal with `-id e1`, `-id e2`, `-id e3` and
stop one: its page keeps working, even after a reload.

## The sequence

A position such as "character 12" means something different once someone else
has typed above it. So every character gets a permanent name, the replica that
typed it and a count, and an insertion says which character it goes after. This
design is called a replicated growable array (RGA).

Two people may type after the same character. Both replicas must then choose the
same order, and a Lamport time with each operation decides it: newer first.

```js
{{#include ../capstone/editor/web/crdt.mjs:order}}
```

```js
{{#include ../capstone/editor/web/crdt.mjs:apply}}
```

Deleting only marks a character, because another replica may still be typing
after it.

## Synchronising

There is one exchange, used by browsers and by servers alike: "here is what I
have seen, and some operations you may lack." The other side stores the new ones
and answers the same way. Repeating it is harmless, and a server that has lost
its disk is simply sent everything again.

An operation is accepted only after the ones it depends on: the previous one of
the same author, and the character it refers to. What a server holds can
therefore always be applied.

A browser takes a new replica name each time the page loads. Reusing one would
be unsafe: two windows could give different edits the same name.

## Testing

The CRDT tests run replicas that edit and synchronise at random and check that
they converge. Another test starts three servers and has JavaScript clients
write through different ones. Both run under `go test`, and need Node.js.

## Assumptions and choices

**What it assumes**

- Everyone who can reach a server may edit.
- Replicas follow the protocol; a hostile one is not defended against.
- Documents are notes, not books.

**Beyond the basic algorithm**

- Editing continues offline, after a reload, and with a server down.
- An operation is accepted only after those it depends on, so what a server holds can always be applied.

**Choices made**

- **A CRDT (RGA)** instead of operational transformation, so that no server has to order the edits.
- **Servers never read the text.** They store operations and pass on the missing ones, which leaves one implementation of the CRDT, in JavaScript.
- **One exchange** for browser to server and server to server.
- **A new replica name on every page load**, trading longer vector clocks for never reusing a name.

## Limitations

- Deleted characters are kept forever, and a document's whole history is sent to
  every new page.
- Vector clocks gain an entry for every page load that edits.
- Words typed at the same place by two people stay whole when typed forwards,
  but can interleave if each is typed back to front.
- Finding a cursor position walks the whole text: fine for notes, not for books.
- No authentication, no shared cursors and no undo of other people's edits. The
  servers listen on localhost only.

The source is in
[`capstone/editor`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/editor).
