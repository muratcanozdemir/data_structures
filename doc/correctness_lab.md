# Capstone: a correctness lab

Runs the [Raft store](capstone.md), the [lock service](lock_service.md), the
[message broker](broker.md) and [distributed SQL](distributed_sql.md) on a network that loses and delays messages, cuts
nodes off and crashes them, then checks whether what the clients saw could have
come from a single correct server.

## Run it

From `capstone/`:

```sh
go test ./lab                                      # a few seeds of each system
go test ./lab -run TestBroker -args -seeds=200     # search harder
go test ./lab -run TestBroker -args -seed=4 -trace # replay one, step by step
```

## What is being checked

A history is **linearizable** if each operation can be given one instant,
between the moment its client sent it and the moment the reply arrived, such that
doing them one at a time in that order produces every reply seen. A reply that
never came leaves two possibilities, that it happened later or not at all, and
the checker allows either.

Finding such an order is a search. It tries every operation that could come next,
and remembers the dead ends so that it does not explore them twice:

```go
{{#include ../capstone/lab/check.go:search}}
```

Each system needs only a *model*, a few lines describing one correct copy: a
register for a key, an append-only list for a partition, and for a lock, a
holder and a fencing token that must keep growing.

Transactions need a model that spans keys. Distributed SQL is given a bank:
clients move money between accounts on different shards, while others read every
balance. All of it is one object, so each transfer and each audit must take
effect at a single instant.

```go
{{#include ../capstone/lab/models.go:bank}}
```

To check the checker, three bugs were planted in the commit protocol: dropping
the first-committer rule, letting readers pass locks, and taking the commit
timestamp before the locks are in place. Each was caught within the first three
seeds.

## Making failures repeatable

A distributed bug that appears once in a thousand runs is not much use. Three
things here remove the chance:

- **Time is fake.** The servers run unchanged inside Go's `testing/synctest`,
  where the clock advances only when every goroutine is waiting.
- **The network is a list.** Servers take their transport as a parameter. The
  simulator holds every message and decides when, or whether, to deliver it,
  waiting after each until the servers go quiet. Calls between shards, and
  their replies, cross it too, so only one transaction moves at a time.
- **Randomness is seeded:** the faults, the clients and the election timeouts.

So one seed is one run, and a test checks that two runs of a seed take the same
steps. These are the real HTTP handlers, the real Raft and Paxos code and real
files on disk.

## What it found

The first run found a stale read in the broker. A partition leader cut off from
the others still believed it led, and answered a fetch from its own copy:

```text
client 2    45..46  4  <- Append{v6}
client 2    47..49  5  <- Append{v7}
client 3    48..50  v1,v2,v3,v4  <- ReadLog{}      (v6 is already acknowledged)
```

A read now commits an empty log entry first, which a cut-off leader cannot do:

```go
{{#include ../capstone/broker/server.go:confirm}}
```

That costs a log write for each fetch. Real brokers avoid it with a round of
heartbeats or a lease.

It also found that the [lock service](lock_service.md#when-to-try) could be left
without a leader forever after a partition healed. No history was wrong, so this
was not the checker's doing: each run ends by mending everything and requiring
that every object can still be read.

## Changing members

The store is also run on five nodes while its shard moves between them. Servers
are added as learners, promoted and removed, leaders included, on top of the
usual faults, and each client's view must still be linearizable.

To see what this is worth, nine bugs were planted in the Raft code, one at a
time. The lab, at 20 seeds, caught three:

| Planted bug | Lab | [Raft tests](capstone.md#testing) |
|---|---|---|
| two changes at once | missed | caught |
| changing before committing in the new term | missed | caught |
| learners counted in the quorum | missed | caught |
| membership adopted only on restart | missed | caught |
| snapshot forgets the members | caught | caught |
| removed leader goes on leading | caught | caught |
| removed server stops campaigning too soon | missed | caught |
| pre-votes granted despite a leader | caught | caught |
| no quorum check | missed | caught |

The misses need a particular partition at a particular moment, which a few
dozen faults on real servers seldom produce. The Raft tests have no servers,
disks or clock, so they can run thousands of schedules and check agreement
after every message. Even they do not stumble on the second bug: 20,000 random
schedules missed it, and only a test written for it fails. A passing lab says
little about rules like these.

## Nodes that lie

Everything above assumes servers that may stop but never lie. The lab also runs
systems with a lying member, which is enough to [break Raft](byzantine.md), and
checks that [HotStuff](byzantine.md#the-same-attack) withstands one.

## Disks that fail

The [object store](object_store.md#testing) is tested with one more kind of
fault: its disks are emptied, their files damaged, and nodes die for good.

## Limitations

- **Passing is not proof.** It means these runs, with these faults, showed no
  violation.
- A crash closes the server cleanly. Writes that were never synced are not lost.
  Disks fail and corrupt only for the object store, and only its shards.
- No clock skew, and no cuts between a client and a server.
- Leases never expire during a run, producers never retry, and consumer groups
  have one member, so those paths are tested only by the unit tests.
- The [leaderless store](dynamo.md) is left out: it does not claim to be
  linearizable.

The source is in
[`capstone/lab`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lab).
