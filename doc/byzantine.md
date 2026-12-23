# Capstone: a store that survives a liar

> **Patterns:** [lying server](patterns.md#agree-although-one-server-lies), [safe retry](patterns.md#a-retry-must-not-apply-twice), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [membership change](patterns.md#change-members-while-serving), [backoff](patterns.md#retry-without-piling-on)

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

## Changing the replicas

A liar, once found, has to be replaced. So does a dead machine. The store can
change its replicas while it serves, and a liar in the set must not be able to
use that.

**Who may ask.** A leader chooses what goes into a block, so a change cannot
rest on a leader's word, or the liar would vote the honest replicas out. A
change names the whole new set and is signed by an administrator. It must name
at least four replicas, each with its own key: one liar under two names would
have two votes.

**When it takes effect.** Time is divided into *epochs*, one replica set each.
The set orders blocks as usual until a block carrying a change commits. That
block is the last of its epoch. The blocks built on it, which were needed to
commit it, are dropped, and their commands are proposed again. Every honest
replica therefore ends the epoch at the same block, however late it learns of
the commit, and the next set starts from there.

**Old signatures.** Every block, vote and timeout names its epoch. A vote cast
by the old set cannot count in the new one, even from a replica that is in both.

**Who was not looking.** A replica in an earlier epoch is sent the certificate
that committed the change. It checks it with the keys it already has, commits
the block as it would any other, fetching what it lacks, and moves on. One
change at a time, it can cross any number of them.

```go
{{#include ../capstone/hotstuff/reconfig.go:handover}}
```

Because the old set finishes before the new one starts, the two need not share a
single member.

Clients must follow too: a client that still counts replies from retired
replicas is trusting machines nobody is looking after. A client asks the
replicas for the changes, and believes one that *f* + 1 of the set it replaces
report and the administrator signed.

## Throwing away the past

Blocks arrive for as long as the store runs, idle or not. So every so many views,
each replica signs the state it has after a certain block: the first committed
block past each multiple of that number, which all of them pick alike. When a
quorum has signed the same state after the same block, that is a *checkpoint*,
and everything before the block is discarded. A restarted replica takes up the
state and replays only what came after.

A replica that asks for discarded blocks is given the checkpoint instead. It
must not take the sender's word, so the checkpoint has to prove itself:

```go
{{#include ../capstone/hotstuff/checkpoint.go:install}}
```

The replica may have been away for changes of the set, or be new to it, and the
blocks that carried them may be gone. Each change is therefore kept with the
three certified blocks that committed it, which anyone holding the old set's keys
can check. That grows with the number of changes, and with nothing else.

`bftkv` takes a checkpoint every 128 views by default. The
[ledger](ledger.md) takes none: its history is the thing being proved, so it
keeps every block.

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

In a second run, five servers take turns: the set is changed again and again,
with a replica replaced, added or removed each time, while all of the above goes
on. The liar is often in the set, and proposes changes it signed itself.

```sh
go test ./lab -run TestHotStuff -v           # with and without a liar, fixed and changing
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

The same was done for changing replicas, with seven bugs:

| Planted bug | Caught by the lab | Caught by a direct test |
|---|---|---|
| Blocks built on the change count too | yes: stops recovering | yes |
| The administrator's signature is not checked | yes | yes |
| A replica behind is told nothing | yes: stops recovering | yes |
| Signatures do not name the epoch | **no** | yes |
| A set may list one key twice | **no** | yes |
| A newcomer never asks what it missed | **no** | yes |
| The new set starts at a view that depends on who committed | **no** | yes |

The lab's administrator only signs sensible sets, and its liar does not collect
old signatures to use again, so those need the direct tests in
`capstone/hotstuff/reconfig_test.go`.

## Run it

From `capstone/`:

```sh
go run ./cmd/bftkv                  # four replicas, ports 8701 to 8704
go run ./cmd/bftkv put greeting hi  # in another terminal
go run ./cmd/bftkv get greeting
```

`-id b1` runs a single replica, so each can have its own terminal. Stop one and
try again: the store carries on. Stop two and it waits.

The config also lists a standby, `b5`. To give it `b4`'s place:

```sh
go run ./cmd/bftkv members
go run ./cmd/bftkv replace b4 b5    # also: add ID, remove ID
```

The administrator's key is generated next to the others.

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

## Assumptions and choices

**What it assumes**

- At most *f* of 3*f* + 1 replicas lie, in every replica set that is still relied on.
- The administrator who changes the set is honest.
- Messages arrive eventually. Safety does not depend on when; progress does.

**Beyond the basic algorithm**

- One replica may say anything, not merely stop.
- The set can be replaced while serving, without a liar being able to use that.
- Clients take nothing from fewer than *f* + 1 replicas.

**Choices made**

- **HotStuff** rather than PBFT: a new leader needs less traffic, for one more round.
- **A change ends an epoch**, so the old and new sets never have to agree with each other.
- **An administrator's signature** decides membership, instead of the replicas voting on one another.
- **Data in memory**, rebuilt after a restart from the last checkpoint and the blocks since, which keeps storage simple and limits how much the store can hold.

## Limitations

- **Passing is not proof.** The lab tries the lies written into it. A cleverer
  liar might find something it does not.
- All data is kept in memory, and each checkpoint writes all of it, and sends
  all of it to a replica that is behind: in parts, but from the start again if
  one is lost.
- An idle cluster still appends empty blocks, a few a second, until the next
  checkpoint discards them.
- The ledger keeps every block, and a restarted replica of it replays them all.
- Clients are fixed, and keys are generated into one directory.
- The administrator is trusted completely. One key decides who the replicas are.
- A retired set must stay honest until everyone has moved on. If three of its
  four keys are later stolen, a replica or client that never saw the change can
  be shown a different history.
- Retire old replicas only after the new ones have caught up: it is from them
  that a newcomer learns what happened.
- The ledger built on this consensus still has a fixed set.
- No TLS, so anyone can read the traffic. Signatures stop forgery, not flooding.
- One command at a time from each client identity.

The source is in
[`capstone/hotstuff`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/hotstuff),
[`capstone/bftkv`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/bftkv)
and
[`capstone/lab`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lab).
