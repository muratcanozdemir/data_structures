# Capstone: a store that survives a liar

[Raft](raft.md) and [Paxos](paxos.md) survive servers that stop. They assume
that a server which does answer tells the truth. Here one does not.

## One liar breaks Raft

The [correctness lab](correctness_lab.md) runs the
[Raft store](capstone.md) on three nodes, and replaces one with a program that
says yes to everything:

```go
{{#include ../capstone/lab/byzantine_test.go:yesman}}
```

Then it cuts the two honest nodes off from each other, leaving both able to
reach the liar. Each has a majority: itself and the liar. Each elects itself,
accepts writes and commits them, and clients read values that are already stale.

```sh
go test ./lab -run TestRaftWithAYesMan -v   # prints the history no order explains
go test ./lab -run TestRaftUnderTheSameCut  # same cut, three honest nodes: passes
```

If the network then heals, it gets worse. The two honest nodes find that their
committed logs disagree, which Raft promises can never happen, and one of them
crashes.

## Why four, and why three rounds

A majority is not enough, because the one node two majorities share may be the
liar. With *n* replicas of which *f* lie, any two **quorums** must share an
honest one, and progress must not need the liars. That takes *n* ≥ 3*f* + 1 and
a quorum of *n* − *f*: three of four. It is the rule the
[witnesses](transparency_log.md) follow.

The store here replicates with [HotStuff](https://arxiv.org/abs/1803.05069), in
its chained form:

| Piece | What it is |
|---|---|
| **view** | a numbered turn with one leader, who proposes one block |
| **vote** | a replica's signature on that block, sent to the next leader |
| **certificate** (QC) | a quorum of votes for one block |
| **chain** | each block names its parent by carrying the parent's certificate |

A replica votes once in a view, and keeps a **lock**:

```go
{{#include ../capstone/hotstuff/hotstuff.go:vote}}
```

A block commits when three certified blocks stand on it in consecutive views.
One certificate says a quorum saw the block. A second says a quorum saw the
first, and locked on it, so no conflicting block can gather a quorum. A third
says a quorum saw that lock, so the next leader is sure to learn of it.

```go
{{#include ../capstone/hotstuff/hotstuff.go:commit}}
```

## When the leader fails

A replica that waits too long says so to everyone, and a quorum of those
messages (a timeout certificate) moves them all on:

```go
{{#include ../capstone/hotstuff/hotstuff.go:timeout}}
```

Two choices here differ from the simplest version of HotStuff, and both are
about progress, not safety:

- **A leader keeps its post for four views.** Votes go to the next view's
  leader, and committing needs three views in a row. If the post passed on every
  view, then with one of four replicas silent, there would never be three in a
  row, and nothing would commit.
- **A timeout skips the rest of that leader's views.** Otherwise a dead leader
  would be waited for four times over, doubling the wait each time.

## Not trusting anyone

Agreeing on an order is half of it. A lying leader may propose a write nobody
asked for, and a lying replica may tell a client anything. So clients sign their
commands, and replicas skip those that are forged or already done:

```go
{{#include ../capstone/bftkv/server.go:execute}}
```

And a client asks every replica, and believes only what *f* + 1 of them say, so
that at least one honest replica stands behind it:

```go
{{#include ../capstone/bftkv/client.go:client}}
```

## The same attack

The liar in the lab is a real replica whose messages are tampered with. When it
leads, it slips a forged write and a replayed command into one block, and shows
one peer a different block in the next. It votes for every block it is shown. It
answers clients at once with an invention.

```go
{{#include ../capstone/lab/byzantine_test.go:liar}}
```

On top of that the lab splits the honest replicas, crashes them, and loses
messages.

```sh
go test ./lab -run TestHotStuff -v           # with and without a liar
go test ./lab -run TestTrustingOneReplica -v # a client that takes one reply
```

The histories stay linearizable. The second command shows the other half of the
bargain: a client that takes the first reply is lied to at once, whatever the
replicas agreed on.

## Checking the checks

Six bugs were planted, one at a time:

| Planted bug | Caught by the lab | Caught by a direct test |
|---|---|---|
| A quorum of two instead of three | yes: stops recovering | yes |
| A replica votes twice in a view | **no** | yes |
| The lock is ignored | yes: stops recovering | yes |
| Two certificates commit, not three | **no** | yes |
| Client signatures are not checked | yes | no |
| Repeated commands are run again | yes | no |

The lab misses two because they matter only when messages arrive in particular
orders that random faults, and this liar, do not arrange. Tests that build those
messages by hand cover them, in `capstone/hotstuff/rules_test.go`.

## Run it

From `capstone/`:

```sh
go run ./cmd/bftkv                  # four replicas, ports 8701 to 8704
go run ./cmd/bftkv put greeting hi  # in another terminal
go run ./cmd/bftkv get greeting
```

`-id b1` runs a single replica, so each can have its own terminal. Stop one and
try again: the store carries on. Stop two and it waits.

## What it costs

| | Raft store | HotStuff store |
|---|---|---|
| Nodes to survive one fault | 3 | 4 |
| Faults survived | a node that stops | a node that does anything |
| Rounds to commit | one | three, shared between blocks |
| A client trusts | the leader | two matching replies |
| Signatures | none | on every proposal, vote and command |

With four replicas, two being unreachable stops everything, whether or not
either of them lies.

## Limitations

- **Passing is not proof.** The lab tries the lies written into it. A cleverer
  liar might find something it does not.
- Blocks and data are kept in memory and the log on disk is never compacted. An
  idle cluster still appends empty blocks, a few a second.
- A restarted replica replays every block from the beginning.
- Replicas and clients are fixed, and keys are generated into one directory.
- No TLS, so anyone can read the traffic. Signatures stop forgery, not flooding.
- One command at a time from each client identity.

The source is in
[`capstone/hotstuff`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/hotstuff),
[`capstone/bftkv`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/bftkv)
and
[`capstone/lab`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lab).
