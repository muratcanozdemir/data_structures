# Capstone: a correctness lab

> **Patterns:** none from [the list](patterns.md)

Runs the [Raft store](capstone.md), the [lock service](lock_service.md), the
[message broker](broker.md), [distributed SQL](distributed_sql.md) and the
[stream processor](stream_processor.md) on a network that loses and delays messages, cuts
nodes off, crashes them and cuts their power, then checks whether what the clients saw could have
come from a single correct server. The [object store](object_store.md#testing)
and the [HotStuff store](byzantine.md) are checked the same way, with faults of
their own. The [leaderless store](dynamo.md),
[gateway](gateway.md) and [editor](editor.md) do not claim to behave like one,
and are [checked for what they do claim](#systems-that-promise-less).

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

A distributed bug that appears once in a thousand runs is not much use. Four
things here remove the chance:

- **Time is fake.** The servers run unchanged inside Go's `testing/synctest`,
  where the clock advances only when every goroutine is waiting.
- **The network is a list.** Servers take their transport as a parameter. The
  simulator holds every message and decides when, or whether, to deliver it,
  waiting after each until the servers go quiet. Calls between shards, and
  their replies, cross it too, so only one transaction moves at a time.
- **Randomness is seeded:** the faults, the clients and the election timeouts.
- **Callers wake one at a time.** One commit can free several requests waiting on
  a Raft group, which would then run side by side and append to the log in
  whatever order the scheduler chose. The simulator takes over the waking.

The last came late: about one object store seed in seventeen did not replay.
Two more causes hid behind it, both in the store and not the lab. `Close` neither
stopped a scrub that was under way nor kept requests in progress from proposing
commands, so whether these reached the log depended on how far closing had got.

So one seed is one run, and a test checks that two runs of a seed take the same
steps. These are the real HTTP handlers and the real Raft, Paxos and storage
code, writing to a [disk in memory](#disks-that-fail).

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

## Clocks

Leases depend on time, so the lab gives each node its own monotonic clock. The
clocks start from different points, run at rates from 0.8 to 1.25, and change
rate during a run. A node can also be paused: it takes no steps, its timers stand
still, and what is sent to it waits until it runs again.

Under these faults a lock must not pass to another before the fastest clock could
have counted out its lease, fencing tokens must still only grow, and once the
faults are mended an abandoned lock must be free. The checker is told when each
request was sent and answered:

```go
{{#include ../capstone/lab/models.go:leases}}
```

A consumer group with two members is checked in the same way: no partition has
two owners in one generation, no member is dropped before its session could have
run out, and one that stops is dropped. The key-value store and distributed SQL
run under the same faults.

The first run found what was wrong with stamping
[times into the log](lock_service.md#expiry-in-a-replicated-machine):

| Before | What the lab saw |
|---|---|
| leader writes its own time into the command | a lock taken from a holder 17 ticks into a lease of at least 40 |
| the table keeps the latest time seen | a lock still held after every fault was mended |

The broker's sessions and distributed SQL's locks were timed the same way, and
all three now leave expiry to the leader. To check the check, bugs were planted
in the new code, at 20 seeds each:

| Planted bug | Lab |
|---|---|
| a lease or session ends at half its length | caught |
| leases, sessions or transaction locks never lapse | caught |
| leases restored from a snapshot are already lapsed | caught |
| a lapse drops a group member heard from since | caught |
| a lapse ends a lease renewed since | missed; a unit test catches it |

## Keys that move

Distributed SQL's bank is also run while its accounts are
[split and moved](distributed_sql.md#splitting-and-moving-shards) between four
shards, one empty at first, and while the replicas of one shard are moved between
four nodes, all under the same faults. A run makes a dozen moves or more. Once
the faults are mended, no move may be left unfinished.

What the shards did in these runs, and in the bank's, is also replayed through a
[TLA+ specification](distributed_sql.md#checked-against-a-specification), which
catches bugs that leave the clients' history intact.

## Systems that promise less

Three systems stay available while cut off from each other, so their histories
are not linearizable, and were never meant to be. Each is run under the same
faults and then checked against its own promises.

| System | Once the faults are mended |
|---|---|
| leaderless store | the replicas of a key agree; an acknowledged value is gone only if a later write had seen it, and one so seen stays gone; a counter holds every acknowledged increment |
| gateway | every gateway counts each new request once; no client was let through more often than one bucket per gateway and restart allows, and on a healthy network one bucket; no cached page was older than its route allows |
| editor | every edit a server said it held is on all of them; they hold the same edits, and always sent them in an order a browser could apply |

Two bugs came out of it:

| System | What the lab saw |
|---|---|
| leaderless store | an acknowledged value gone, though no write had seen it: a write [returned a context](dynamo.md#why-not-plain-vector-clocks) that covered others' values |
| gateway | 12 requests answered after a restart, 9 counted: a restarted gateway [counted under its old name](gateway.md#statistics-without-a-database) |

The second needs requests to arrive after a gateway restarts and before it hears
from another. Chance seldom did that, so the run now ends by restarting one while
it is cut off.

## Disks that fail

A crash stops a server but keeps everything it wrote, synced or not. A power cut
does not. To have one, the storage code writes through a small interface,
`disk.FS`, and the lab gives each node a filesystem in memory that remembers what
has been synced. After a cut, only that much is certain:

```go
{{#include ../capstone/disk/mem.go:cut}}
```

The power can go just after any write, so between writing a record and syncing
it, or between renaming a file and syncing its directory. It can also go on every
node at once, so that no other copy makes up for what one had not synced.
Nothing the node does after the cut is kept, and nothing it then says arrives.

The code as it was had one fault of this kind. It created data directories
without syncing their parents, so a power cut could take a whole directory, and
everything synced inside it. `MkdirAll` now syncs them.

To check the check, syncs were removed one at a time. The lab, at 20 seeds,
caught each:

| Removed | What showed it |
|---|---|
| syncing an appended record | histories no server could produce |
| syncing a new file before renaming it | a node cannot start: its snapshot is damaged |
| syncing the directory after a rename | an SSTable is missing |
| syncing the directory of a new log | histories no server could produce |
| syncing the parent of a new directory | the directory is missing |

The [SQL database](sql_database.md) and the [transparency
log](transparency_log.md) are not run in the lab. Their own tests use the same
filesystem, and cut the power after each change to it in turn: every commit,
entry and witness's memory that was reported saved must still be there, and no
transaction there in part.

## Disks that refuse

A disk can also say no. One in the lab may fail a write, a sync or a read a few
operations from now, or have no space left. A failed write leaves part of what
it was given. A failed sync is worse: what was waiting can still be read, and no
later sync will write it.

Raft, Paxos and the hosts built on them cannot go on after failing to save
something, and by default they panic. Here they are given a function to call
instead, after which they send nothing, and the lab stops them as the panic
would have. The disk keeps what was written but not synced, as a running machine
would, so the server that restarts reads it. The other systems refuse requests
until they are restarted.

Two faults in the code came of this. A [log](wal.md) read after a failed sync
returned records that the next power cut took away, so opening a log now writes
it anew. And a Raft node whose log could not be reopened crashed on closing it.

## Disks that lie

A disk can also hand back something other than what was written. The lab flips
one bit in one file of a server that is down, on one node in a run. That server
may refuse to start. What it may not do is start and answer wrongly, or quietly
forget what it had acknowledged.

Refusing takes a checksum on everything. Three things had none, or not enough:

| File | What a flipped bit did |
|---|---|
| Raft's snapshot, the LSM tree's manifest, a witness's memory | read as different data, without complaint |
| a record's length, in any [log](wal.md) | made the record seem cut short, so it and all after it were thrown away |
| the last record of a log | looked like an unfinished write, and was thrown away |
| an SSTable block, after the table was opened | read as different data |

Logs now check each record's length separately and end it with a marker, whole
files are sealed with a CRC32, and SSTables check each block as they read it.
Logs written in the old format are converted when first opened, and the other
old files are still read.

A lab run damages one file in one place, so it says little about the places it
missed. The stores are therefore also tested by flipping every bit of every file
in turn, after each of which they must refuse to open or read as before:

```go
{{#include ../capstone/record/damage/damage.go:everybit}}
```

A server that refuses stays down. The others carry on while they are a majority.
The key-value store can replace it by [changing
members](capstone.md#changing-members), and so can the [object
store](object_store.md#replacing-a-metadata-node), [distributed
SQL](distributed_sql.md#splitting-and-moving-shards) and the [HotStuff
store](byzantine.md#changing-the-replicas); the other systems have no way
to yet.

The [object store](object_store.md#testing) has faults of its own: its disks are
emptied, their files damaged, and nodes die for good.

## Assumptions and choices

**What it assumes**

- The faults it can make are the faults that matter: loss, delay, partitions, crashes, power cuts, failing and full disks, wrong clocks and damaged files.
- A short model of one correct copy describes each system truthfully.
- A run that shows no violation is evidence, not proof.

**Beyond the basic algorithm**

- A run repeats from its seed, so a failure can be studied.
- The checks themselves are checked, by planting bugs and removing syncs.

**Choices made**

- **Its own checker and simulator** rather than an existing tool, in keeping with the standard library only.
- **The real servers, unchanged**, with transport, clock and disk passed in, instead of a model of them.
- **Each system is held to its own promise**: linearizability only where it is claimed.

## Limitations

- **Passing is not proof.** It means these runs, with these faults, showed no
  violation.
- A failed sync of a directory is taken to lose nothing that a later one would
  not save.
- Checksums notice damage, not tampering. A file that is missing, has lost its
  tail, or is an old but intact copy is not noticed.
- The lab damages only the files of a server that is down.
- The [SQL database](sql_database.md) and the [transparency
  log](transparency_log.md) meet power cuts only, in their own tests.
- That the leaderless store waits for two copies before acknowledging is not
  checked: a synced copy survives everything but damage to that one disk.
- No cuts between a client and a server.
- The broker's own test clients never retry an append. Only the stream
  processor's job and the unit tests do.
- Clocks drift and nodes pause only in the runs described [above](#clocks).

The source is in
[`capstone/lab`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lab).
