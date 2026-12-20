# Capstone: a model checker

> **Patterns:** none from [the list](patterns.md)

The [correctness lab](correctness_lab.md) runs each system on a few hundred
random schedules and checks what the clients saw. That finds bugs that are
common, and cannot say that a rare one is absent. A model checker does the
opposite: it follows **every** order in which a few events could happen, and
when an invariant breaks it returns the shortest way there.

This one runs the real [Raft](raft.md) and [Paxos](paxos.md) nodes, not a model
of them written for the purpose. Both are state machines with no goroutines,
clocks or network, so the checker can be the network.

## Run it

From `capstone/`:

```sh
go test ./modelcheck                 # the checker, on a lock that is right and one that is wrong
go test ./paxos ./raft -run 'Model|Forgetting' -v   # prints each search: states, depth, complete or not
```

## The checker

A system is a set of states and the actions that lead from one to another. The
checker needs the start, a function from a state to its next steps, a `Key` that
is equal for states that behave the same, and the invariants. It searches
breadth first, so the first violation is also a shortest one:

```go
{{#include ../capstone/modelcheck/modelcheck.go:search}}
```

Three things in the result keep a pass from meaning less than it seems:

- **Complete** says whether the search ran out of states or was stopped by a
  limit. Only a complete search shows that the invariants hold within the bounds.
- **Goals** are states that must be reached, such as "a second node leads". A
  model that cannot do anything passes every invariant, so a goal never reached
  fails the test.
- **Terminal** counts states from which nothing can happen: a deadlock, in a
  system that is not meant to stop.

The package's own tests use Peterson's lock for two threads. With its turn
variable it keeps both out of the critical section in every state. Without it,
the checker returns a counterexample of six steps, the fewest there are.

## Checking the real code

A running Raft node cannot be copied, and the search must reach each state by
some route. So a state is the list of actions that led to it, and a new state is
made by building the nodes again and doing them all again. This costs time in
proportion to the length of the path, and it means that the code under test is
the code that ships:

```go
{{#include ../capstone/modelcheck/replay.go:system}}
```

The tests give it these actions:

- **tick** a node, which makes a follower campaign and a leader replicate;
- **campaign** or **propose**, in Paxos, where the caller decides;
- **deliver** a message;
- **crash** a node, which comes back with what it wrote to its disk, and
  nothing else.

The network is a *soup*: every message ever sent stays in it, and any can be
delivered at any time, so each may arrive late, twice, in any order, or never.
That covers loss, duplication and reordering with one rule.

What a state's key holds matters. The checker needs the key to be equal for
states that behave the same, and different for states that do not. Two nodes
with the same log but different votes have different keys. A follower's
leftover vote counts are left out, because becoming a candidate resets them.

### Bounds

The number of states grows with every node, tick and message. A search of
three nodes with each allowed a handful of messages is already tens of
thousands of states, and a larger one would not finish. So each test states its
bounds, in a `limits` value: how many campaigns, ticks, proposals and crashes,
who may campaign, and how many messages each node may be given. The searches
complete, and what they show holds within them.

A bound alone would waste most of the search on the start of a run, which looks
the same in every schedule. So a search can begin from a **scenario**: a list of
steps, each naming the one enabled action it means, and an instruction for the
network to lose every message but those listed. The limits apply only to what
comes after. This is the Paxos scenario in which a value may or may not have
been chosen:

```go
{{#include ../capstone/paxos/model_test.go:scenario}}
```

| Test | Starts | States | Shows |
|---|---|---|---|
| Paxos, from the start | nothing done | 3,476 | two nodes campaign against a third, two messages each |
| Paxos, new leader | `leads` | 5,503 | a second leader goes on with `v1`, so nobody is told another value |
| Raft, from the start | nothing done | 13,811 | election safety, log matching and leader completeness, with two nodes timing out |
| Raft, next leader | n0 leads term 1, and has committed `c1` with n2 | 4,068 | whoever wins term 2 holds `c1` |

For Paxos the invariant is that no slot is told two values and that every value
was proposed. For Raft they are those of the paper's figure 3: at most one
leader per term, the same entry at the same index everywhere it is committed,
matching logs, and a new leader that holds everything committed before.

### Beyond the bounds

A search that finishes is limited to what it can finish. For the rest there is a
random walk with a seed, over five nodes, several leaders, crashes and
heartbeats. It takes one schedule at a time out of those the same actions
allow, and the same invariants apply. It cannot show an absence, so its result says
`Complete: false`. When it does find a violation it **shrinks** it: it drops one
action at a time and keeps any shorter run that still breaks the invariant.

## What it finds

A checker that has never failed has not shown that it can. Both protocols assume
that what a node promised survives the node. The tests break that assumption on
purpose, by bringing a node back with an empty disk, and the checker must find
the harm.

In Paxos, n0 has been told that `v1` is chosen in slot 2. Then n2, one of the two
acceptors that took part, forgets. n1 wins the next ballot with n2's promise,
which says nothing about `v1`, and proposes `v2`:

```go
{{#include ../capstone/paxos/model_test.go:forget}}
```

```text
agreement and validity violated: slot 2: n1 was told "v2", but another node was told "v1"
  1. propose n1 v2
  2. deliver Accept n1>n0 b1.n1 s1
  3. deliver Accept n1>n0 b1.n1 s2 v"v2"
  4. deliver Accepted n0>n1 b1.n1 s1
  5. deliver Accepted n0>n1 b1.n1 s2
```

In Raft, n2 forgets that it voted for n0 in term 1. n1 times out and gets the
same vote:

```text
election safety: n0 and n1 both lead term 1
  1. tick n1
  2. deliver PreVote n1>n2 t1 last=0@0
  3. deliver PreVoteReply n2>n1 t1
  4. deliver Vote n1>n2 t1 last=0@0
  5. deliver VoteReply n2>n1 t1
```

Neither is a bug in the code. Both show why a node must write a promise down
before it replies, and both show that the checker finds the schedule without
being told it.

**What it assumes**

- The nodes run the real code, and the network is the soup above.
- Storage is the in-memory disk and storage of the tests. A crash loses what
  the node had not written, and nothing else.
- The invariants are written by hand, in the test.

**Choices made**

- **Breadth first**, for the shortest counterexample, at the price of memory in
  proportion to the number of states.
- **Replay instead of copying**, so that no node needs to be cloneable and the
  code under test is unchanged. It is slow, and the worlds of one state are
  built in parallel to make up for it.
- **A soup, not queues**, so that reordering and repetition need no extra rule,
  at the price of more states than a network with ordered channels.
- **Scenarios**, so that the interesting corner gets the search and the
  uninteresting start does not.

## Limitations

- **A pass holds within the bounds.** Three nodes, two campaigns and a few
  messages each. A bug that needs five nodes, or a third leader, is found only
  by chance by the random walks.
- **Safety only.** The goals show that progress is possible in some schedule,
  not that it is made in every fair one. Liveness needs a different search.
- **[HotStuff](byzantine.md) is not checked.** A replica that lies has no end of
  messages it could send, and the model of that has yet to be written.
- **Membership changes, snapshots and compaction are not exercised.**
- **Each invariant is only as good as its check.** A test that breaks Raft's log
  matching or Paxos's promise on purpose is the way to check a new one.

The source is in
[`capstone/modelcheck`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/modelcheck),
and the models are in `model_test.go` of
[`paxos`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/paxos)
and
[`raft`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/raft).
