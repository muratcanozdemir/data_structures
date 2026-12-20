# Patterns

The rest of the book goes from a structure to the systems built from it. This
page goes the other way: from a problem to the mechanism that answers it here.
Each entry says what is guaranteed, what that rests on, where it stops and which
test shows it. A passing test shows the cases it tries, not a proof. The page of
each system has its full list of assumptions and limitations.

## Coordination and consistency

### Keep copies that agree

- **Mechanism:** [Raft](raft.md): one replicated log, applied in order
- **In:** [the key-value store](capstone.md), and the broker, object store and distributed SQL. [The lock service](lock_service.md) does the same with [Multi-Paxos](paxos.md)
- **Guarantees:** a history of operations on the key-value store is linearizable.
- **Assumes:** servers stop and never lie, synced data survives, and a majority can talk for progress.
- **Does not cover:** a replica that lies, or damage repaired in place: the node refuses to start.
- **Shown by:** `TestKeyValueStore` in [`lab/systems_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/systems_test.go); `TestChaos` in [`raft/raft_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/raft/raft_test.go)

### Agree although one server lies

- **Mechanism:** HotStuff, with clients believing only what *f* + 1 replicas say
- **In:** [the Byzantine-tolerant store](byzantine.md)
- **Guarantees:** correct answers with at most *f* of 3*f* + 1 replicas lying.
- **Assumes:** that bound, an honest administrator, and messages that arrive eventually for progress.
- **Does not cover:** more than *f* liars, and lies the tests do not try.
- **Shown by:** `TestHotStuffWithALiar` in [`lab/byzantine_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/byzantine_test.go)

### Commit across shards

- **Mechanism:** two-phase commit, with the decision in one shard's Raft log
- **In:** [distributed SQL](distributed_sql.md)
- **Guarantees:** a transaction commits on every shard or none, also if its coordinator is lost.
- **Assumes:** each Raft group is a reliable log, and clocks run at about the right rate.
- **Does not cover:** availability while keys move: writes to them abort.
- **Shown by:** `TestAbandonedTransactionsAreSettled` in [`distsql/distsql_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/distsql/distsql_test.go); `TestDistributedSQL` in [`lab/distsql_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/distsql_test.go)

### Stop a holder that stalled

- **Mechanism:** leases with fencing tokens
- **In:** [the lock service](lock_service.md)
- **Guarantees:** the resource refuses a token older than one it has seen.
- **Assumes:** the resource checks the token, and clocks run at about the right rate.
- **Does not cover:** a resource that does not check is not protected.
- **Shown by:** `TestFenceStopsAHolderThatSlept` in [`lockd/lockd_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lockd/lockd_test.go); `TestLockLeases` in [`lab/clock_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/clock_test.go)

### Stay writable during a partition

- **Mechanism:** a leaderless quorum with stand-ins, [vector clocks](vector_clock.md) and anti-entropy
- **In:** [the leaderless store](dynamo.md)
- **Guarantees:** replicas converge, and concurrent values are all kept.
- **Assumes:** nodes never lie, and clients send back the context they read.
- **Does not cover:** reading your latest write: a read may ask nodes that missed it.
- **Shown by:** `TestStaysWritableWhilePartitioned`, `TestReplicasConverge` in [`dynamo/dynamo_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/dynamo/dynamo_test.go); `TestLeaderlessStore` in [`lab/dynamo_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/dynamo_test.go)

## Messages and processing

### A retry must not apply twice

- **Mechanism:** a sequence number from the client, remembered by the replicated state machine
- **In:** [the key-value store](capstone.md) and [the broker](broker.md)
- **Guarantees:** a late retry of a numbered write changes nothing.
- **Assumes:** the client numbers its writes. A producer also has one request in flight per partition.
- **Does not cover:** in the broker, a very late retry after its message has been trimmed is appended again.
- **Shown by:** `TestRetriedWriteAppliesOnce` in [`kv/server_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/kv/server_test.go); `TestPartitionDeduplicatesRetriesAndTrims` in [`broker/broker_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/broker/broker_test.go)

### Share work among consumers

- **Mechanism:** a partitioned log, consumer offsets and a generation number for the group
- **In:** [the broker](broker.md)
- **Guarantees:** a member with an old generation cannot commit an offset.
- **Assumes:** consumers can process a message twice without harm.
- **Does not cover:** exactly-once consumption: it is at least once.
- **Shown by:** `TestCoordinatorRebalancesAndFencesOldMembers` in [`broker/broker_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/broker/broker_test.go); `TestBroker` in [`lab/systems_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/systems_test.go)

### Write each result exactly once

- **Mechanism:** checkpoints, and results that depend only on the input, so a replay is refused as old
- **In:** [the stream processor](stream_processor.md)
- **Guarantees:** no result is missing or repeated in the output topic, even with two copies of the job.
- **Assumes:** only the job writes that topic, and the input is kept until it is processed.
- **Does not cover:** events later than the allowed lateness are dropped.
- **Shown by:** `TestJobResultsAndRestart` in [`stream/job_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/stream/job_test.go); `TestStreamProcessor` in [`lab/stream_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/stream_test.go)

### Run dependent steps

- **Mechanism:** a task graph in dependency order, content hashes and a cache of outputs
- **In:** [the workflow engine](workflow.md)
- **Guarantees:** unchanged work is skipped, and a killed run resumes without taking half-written output as done.
- **Assumes:** a task reads only what it declares.
- **Does not cover:** undoing completed steps: a failure skips what depends on it, and nothing is compensated.
- **Shown by:** `TestRunsOnlyWhatChanged`, `TestFailuresRetriesAndResume` in [`workflow/workflow_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/workflow/workflow_test.go)

## Failure and load

### Recover from a lost packet

- **Mechanism:** retransmission, with the timeout taken from measured round trips and doubled on each expiry
- **In:** [reliable UDP](reliable_udp.md)
- **Guarantees:** bytes arrive once and in order, or the connection is given up.
- **Assumes:** the network delivers some packets eventually.
- **Does not cover:** retries of application requests. The workflow engine retries a task without backing off.
- **Shown by:** `TestDeliversThroughAnything`, `TestSilentPeerIsGivenUp` in [`rudp/sim_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/rudp/sim_test.go)

### Limit a client across several instances

- **Mechanism:** [consistent hashing](consistent_hashing.md) gives each client one owner, which holds its [token bucket](token_bucket.md)
- **In:** [the API gateway](gateway.md)
- **Guarantees:** one limit per client while its owner is up and keeps the bucket.
- **Assumes:** the gateways trust each other.
- **Does not cover:** an unreachable owner: requests are let through. API keys are not verified.
- **Shown by:** `TestLimitHoldsAcrossGateways`, `TestSurvivesOwnerFailure` in [`gateway/gateway_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/gateway/gateway_test.go)

## Trust

### Catch a rewritten history

- **Mechanism:** an append-only Merkle log, with heads cosigned by witnesses
- **In:** [the transparency log](transparency_log.md)
- **Guarantees:** a head with a quorum of cosignatures cannot have a forked twin.
- **Assumes:** at most *f* of 3*f* + 1 witnesses lie, and everyone has the right keys.
- **Does not cover:** whether an honest entry is true.
- **Shown by:** `TestForkCannotBothReachQuorum`, `TestGossipExposesSplitView` in [`translog/translog_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/translog/translog_test.go)

## By capstone

*Uses* links to the entries above. *Missing* is where a pattern would fix
something the code does today; an empty cell means none was identified.

| Capstone | Uses | Missing |
|---|---|---|
| [Raft key-value store](capstone.md) | [copies](#keep-copies-that-agree), [safe retry](#a-retry-must-not-apply-twice) |  |
| [Leaderless store](dynamo.md) | [writable in partition](#stay-writable-during-a-partition) |  |
| [API gateway](gateway.md) | [shared limit](#limit-a-client-across-several-instances) | **Circuit breaker**, **bulkhead** |
| [Proximity and routing](proximity.md) |  |  |
| [SQL database](sql_database.md) |  |  |
| [Columnar engine](columnar.md) |  |  |
| [Message broker](broker.md) | [copies](#keep-copies-that-agree), [safe retry](#a-retry-must-not-apply-twice), [consumers](#share-work-among-consumers), [fencing](#stop-a-holder-that-stalled) |  |
| [Workflow engine](workflow.md) | [dependent steps](#run-dependent-steps) | **Backoff**; saga, optional |
| [Lock service](lock_service.md) | [copies](#keep-copies-that-agree), [fencing](#stop-a-holder-that-stalled) |  |
| [Distributed SQL](distributed_sql.md) | [copies](#keep-copies-that-agree), [2PC](#commit-across-shards) | **Safe retry** of client writes |
| [Search engine](search.md) |  | **Circuit breaker** |
| [Collaborative editor](editor.md) | [writable in partition](#stay-writable-during-a-partition) |  |
| [Correctness lab](correctness_lab.md) |  |  |
| [Transparency log](transparency_log.md) | [history](#catch-a-rewritten-history) | **Safe retry** of appends |
| [Byzantine-tolerant store](byzantine.md) | [lying server](#agree-although-one-server-lies), [safe retry](#a-retry-must-not-apply-twice) | **Backoff** |
| [Zero-knowledge proofs](zero_knowledge.md) |  |  |
| [Verified ledger](ledger.md) | [lying server](#agree-although-one-server-lies), [history](#catch-a-rewritten-history), [safe retry](#a-retry-must-not-apply-twice) |  |
| [Object store](object_store.md) | [copies](#keep-copies-that-agree) |  |
| [Provable VM](zkvm.md) |  |  |
| [Compiler](compiler.md) |  |  |
| [Stream processor](stream_processor.md) | [exactly once](#write-each-result-exactly-once), [safe retry](#a-retry-must-not-apply-twice) | **Backoff** |
| [Reliable UDP](reliable_udp.md) | [lost packet](#recover-from-a-lost-packet) |  |
| [Allocator and GC](memory_manager.md) |  |  |

The gaps, most consequential first:

1. **API gateway.** A route's upstream is proxied with no response timeout, no
   limit on requests in flight and no breaker, so one slow upstream can pile up
   connections and use what the other routes need. Give each route its own limit
   and timeout, and stop calling an upstream that keeps failing.
2. **Distributed SQL.** A client statement carries no request number. A client
   that loses the reply and sends an `INSERT` or `UPDATE` again cannot tell
   whether it was applied, and an update such as `n = n + 1` would apply twice.
3. **Transparency log.** `POST /add` appends whatever arrives, so a retried
   append is logged twice.
4. **Search engine.** A host that stops answering is still asked for each of its
   queued pages, each waiting out the timeout.
5. **Workflow engine.** A failed task is retried at once. Completed steps are
   never undone, which matters only if tasks change things outside the workflow:
   that is where a saga would fit.
6. **Byzantine store and stream processor.** Retries come at a fixed interval.
   This is minor with few clients.

Two gaps cut across the table. Most servers expose no metrics or traces to show
any of this happening. Access control is out of scope for every capstone.
Nothing here calls for event sourcing or CQRS.

## Not implemented

Nothing in the repository implements or demonstrates these:

| Pattern | Nearest thing here |
|---|---|
| Saga | two-phase commit, which holds locks and aborts instead of compensating |
| Circuit breaker | the gateway lets requests through when an owner fails, but keeps calling it |
| Bulkhead | none |
| Event sourcing | the Raft logs replay commands, but compact them into snapshots and keep no history of domain events |
| CQRS | the stream processor derives a result topic from an input topic, with no command or query model |
| Role or attribute based access control | none: authentication is out of scope |
| Distributed tracing | none: the gateway gossips request statistics |

Layered, hexagonal and microservice architectures are ways to arrange code and
deployments. No page here compares them.
