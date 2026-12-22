# Patterns

The rest of the book goes from a structure to the systems built from it. This
page goes the other way: from a problem to the mechanism that answers it here.
Each entry says what is guaranteed, what that rests on, where it stops and which
test shows it. A passing test shows the cases it tries, not a proof. The page of
each system has its full list of assumptions and limitations.

The entries are the problems of keeping a running system correct, available and
trustworthy that the capstones solve. They are not every pattern there is.
Algorithms for one domain, such as search ranking, spatial indexes, columnar
encoding and memory management, are described on their own pages.

## Coordination and consistency

### Keep copies that agree

- **Mechanism:** [Raft](raft.md): one replicated log, applied in order
- **In:** [the key-value store](capstone.md), and the broker, object store, distributed SQL and [the deterministic database](calvin.md). [Egalitarian Paxos](epaxos.md) agrees without a leader, and only on the order of commands that interfere. [The lock service](lock_service.md) does the same with [Multi-Paxos](paxos.md)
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
- **In:** [distributed SQL](distributed_sql.md) and [transactions without a central clock](spanner.md)
- **Guarantees:** a transaction commits on every shard or none, also if its coordinator is lost.
- **Assumes:** each Raft group is a reliable log, and clocks run at about the right rate.
- **Does not cover:** availability while keys move: writes to them abort.
- **Shown by:** `TestAbandonedTransactionsAreSettled` in [`distsql/distsql_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/distsql/distsql_test.go); `TestDistributedSQL` in [`lab/distsql_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/distsql_test.go)

### Stop a holder that stalled

- **Mechanism:** leases with fencing tokens
- **In:** [the lock service](lock_service.md); [the broker](broker.md) does the same with consumer group generations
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

## Data and storage

### Survive a crash or a damaged file

- **Mechanism:** a [write-ahead log](wal.md) of checksummed records, and files replaced atomically
- **In:** most systems that keep data, through the `record` and `disk` packages
- **Guarantees:** an acknowledged record survives a power cut, a half-written one is cut off, and damage is refused.
- **Assumes:** what was synced stays on disk.
- **Does not cover:** repairing the damage, or noticing a file that is missing or is an old but intact copy.
- **Shown by:** `TestTornAnywhere`, `TestEveryFlippedBit` in [`record/record_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/record/record_test.go); `TestPowerCuts` in [`sqldb/power_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/sqldb/power_test.go)

### Isolate concurrent transactions

- **Mechanism:** multi-version concurrency control, with conflicts found at commit
- **In:** [the SQL database](sql_database.md), [distributed SQL](distributed_sql.md) and [transactions without a central clock](spanner.md)
- **Guarantees:** a snapshot does not move and two writers of a row cannot both commit. The serializable level also refuses write skew.
- **Assumes:** the application retries a transaction that is refused.
- **Does not cover:** write skew under snapshot isolation, which is the weaker of the two levels.
- **Shown by:** `TestIsolation` in [`sqldb/sqldb_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/sqldb/sqldb_test.go); `TestSQLAcrossShardsAndNodeLoss` in [`distsql/distsql_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/distsql/distsql_test.go)

### Split data across nodes

- **Mechanism:** [consistent hashing](consistent_hashing.md) of keys onto shards or nodes
- **In:** the key-value, leaderless and object stores, the broker and distributed SQL. [Kademlia](kademlia.md) places keys by XOR distance instead, with no node knowing all the others
- **Guarantees:** adding a shard to the ring moves keys only to it. Distributed SQL also moves shards while serving.
- **Assumes:** the nodes are listed in the configuration, or, in the object store, known by gossip.
- **Does not cover:** deciding when to move, and cheap range scans: a hashed range is spread over every shard.
- **Shown by:** `TestAddingAShardMovesKeysOnlyToIt` in [`ring/ring_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/ring/ring_test.go); `TestSplitAndMoveWhileInUse` in [`distsql/move_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/distsql/move_test.go)

### Survive lost disks without full copies

- **Mechanism:** a Reed-Solomon code with four data and two parity shards, and scrubbing that repairs
- **In:** [the object store](object_store.md)
- **Guarantees:** an object can be read with any two of its six shards gone.
- **Assumes:** disks fail independently, and nodes do not lie.
- **Does not cover:** a third lost shard before repair.
- **Shown by:** `TestEveryLoss` in [`erasure/code_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/erasure/code_test.go); `TestLostAndDamagedShards` in [`objstore/objstore_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/objstore/objstore_test.go)

### Avoid doing the same work twice

- **Mechanism:** a cache: of responses, of task outputs by content hash, or of tree pages with [LRU](lru_cache.md) eviction
- **In:** [the API gateway](gateway.md), [the workflow engine](workflow.md) and [the SQL database](sql_database.md)
- **Guarantees:** the gateway does not answer a request with credentials from its shared cache, and a task runs again when a declared input changes.
- **Assumes:** a task reads only what it declares, and a route that is cached may be that stale.
- **Does not cover:** invalidating a cached response before it expires, or clearing out the workflow cache.
- **Shown by:** `TestCache` in [`gateway/gateway_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/gateway/gateway_test.go); `TestRunsOnlyWhatChanged` in [`workflow/workflow_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/workflow/workflow_test.go); `TestReadsFewPages` in [`bptree/bptree_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/bptree/bptree_test.go)

## Membership

### Notice a failed node

- **Mechanism:** [gossiped](gossip.md) heartbeats and a timeout
- **In:** the leaderless and object stores, the API gateway, the lock service, the editor and the transparency log
- **Guarantees:** a peer with no news for longer than the timeout is treated as down, until there is news.
- **Assumes:** peers report honestly.
- **Does not cover:** telling a dead node from a slow or unreachable one.
- **Shown by:** `TestSilence`, `TestSpreads` in [`gossip/gossip_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/gossip/gossip_test.go)

### Change members while serving

- **Mechanism:** one voter at a time in Raft, after catching up as a learner; in HotStuff, a signed change that ends an epoch
- **In:** [the key-value store](capstone.md), [the object store](object_store.md) and [the Byzantine-tolerant store](byzantine.md)
- **Guarantees:** every original server can be replaced and the committed history is kept.
- **Assumes:** enough members stay up to commit the change, and the HotStuff administrator is honest.
- **Does not cover:** changing the number of shards, or the ledger's fixed replicas.
- **Shown by:** `TestReplaceEveryServer` in [`raft/members_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/raft/members_test.go); `TestReplaceEveryReplica` in [`hotstuff/reconfig_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/hotstuff/reconfig_test.go); `TestChangingMembership` in [`lab/membership_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/lab/membership_test.go)

## Messages and processing

### A retry must not apply twice

- **Mechanism:** a sequence number from the client, remembered by the replicated state machine; or the content itself as the request's identity
- **In:** [the key-value store](capstone.md), [the broker](broker.md), [distributed SQL](distributed_sql.md), [the Byzantine-tolerant store](byzantine.md) and [the verified ledger](ledger.md) by number, [the deterministic database](calvin.md) by transaction ID, [the transparency log](transparency_log.md) by content
- **Guarantees:** a late retry of a numbered write, or of an entry the log holds, changes nothing.
- **Assumes:** the client numbers its writes. A producer also has one request in flight per partition. Two log entries with the same bytes are meant as one.
- **Does not cover:** in the broker, a very late retry after its message has been trimmed is appended again.
- **Shown by:** `TestRetriedWriteAppliesOnce` in [`kv/server_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/kv/server_test.go); `TestPartitionDeduplicatesRetriesAndTrims` in [`broker/broker_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/broker/broker_test.go); `TestRetriedAddIsLoggedOnce` in [`translog/translog_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/translog/translog_test.go); `TestNumberedRequestsApplyOnce`, `TestConcurrentCopiesApplyOnce` in [`distsql/once_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/distsql/once_test.go)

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
- **Does not cover:** what a task changes outside the workflow, which is for [a saga](#undo-what-a-failure-leaves-behind).
- **Shown by:** `TestRunsOnlyWhatChanged`, `TestFailuresRetriesAndResume` in [`workflow/workflow_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/workflow/workflow_test.go)

### Undo what a failure leaves behind

- **Mechanism:** a saga: each step has a command that compensates for it, journalled before the step runs
- **In:** [the workflow engine](workflow.md)
- **Guarantees:** when a task fails, the steps taken in its pipeline are undone, last first, also across stopped and killed runs.
- **Assumes:** each undo command takes back a whole or half-done step and can be repeated, and the journal survives.
- **Does not cover:** isolation: others can see a step before it is undone. Nor an undo that keeps failing, which waits for someone to fix it.
- **Shown by:** `TestFailureUndoesThePipeline`, `TestKilledRuns`, `TestStuckUndoHoldsWhatItStandsOn` in [`workflow/saga_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/workflow/saga_test.go)

## Failure and load

### Recover from a lost packet

- **Mechanism:** retransmission, with the timeout taken from measured round trips and doubled on each expiry
- **In:** [reliable UDP](reliable_udp.md)
- **Guarantees:** bytes arrive once and in order, or the connection is given up.
- **Assumes:** the network delivers some packets eventually.
- **Does not cover:** retries of application requests, which [back off](#retry-without-piling-on) on their own.
- **Shown by:** `TestDeliversThroughAnything`, `TestSilentPeerIsGivenUp` in [`rudp/sim_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/rudp/sim_test.go)

### Limit a client across several instances

- **Mechanism:** [consistent hashing](consistent_hashing.md) gives each client one owner, which holds its [token bucket](token_bucket.md)
- **In:** [the API gateway](gateway.md)
- **Guarantees:** one limit per client while its owner is up and keeps the bucket.
- **Assumes:** the gateways trust each other.
- **Does not cover:** an unreachable owner: requests are let through. API keys are not verified.
- **Shown by:** `TestLimitHoldsAcrossGateways`, `TestSurvivesOwnerFailure` in [`gateway/gateway_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/gateway/gateway_test.go)

### Stop calling what keeps failing

- **Mechanism:** a circuit breaker: after failures in a row, refuse calls for a while, then probe with one
- **In:** [the API gateway](gateway.md), one for each route, and [the search crawler](search.md), one for each host
- **Guarantees:** while it is open, no request is sent, and one probe at a time afterwards.
- **Assumes:** a timeout, a broken connection, `502`, `503` and `504` mean the upstream is in trouble.
- **Does not cover:** one that fails only now and then, or answers `500` to everything.
- **Shown by:** `TestBreakerOpensAndRecovers`, `TestClientsDoNotTripTheBreaker` in [`gateway/upstream_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/gateway/upstream_test.go); `TestOneProbeDecides` in [`breaker/breaker_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/breaker/breaker_test.go); `TestCrawlerLeavesADownHostAlone` in [`search/search_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/search/search_test.go)

### Retry without piling on

- **Mechanism:** exponential backoff with jitter: each wait about twice the last, up to a limit, and random within a factor of two
- **In:** [the stream processor](stream_processor.md), [the workflow engine](workflow.md) and [the Byzantine-tolerant store](byzantine.md)
- **Guarantees:** retries of something that keeps failing get rarer, down to one for each limit.
- **Assumes:** the failure passes without the caller's help.
- **Does not cover:** giving up, which the caller decides, or a budget for retries shared between callers.
- **Shown by:** `TestDelayDoublesUpToTheLimit` in [`backoff/backoff_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/backoff/backoff_test.go); `TestRunBacksOff` in [`stream/job_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/stream/job_test.go); `TestRetriesWaitLonger` in [`workflow/workflow_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/workflow/workflow_test.go)

### Keep one slow dependency from taking the rest

- **Mechanism:** a bulkhead and a timeout: each route may have only so many requests waiting, and none waits for ever
- **In:** [the API gateway](gateway.md)
- **Guarantees:** a route that is full refuses at once, and the other routes keep their places.
- **Assumes:** the limits of all routes together are within what the process can hold.
- **Does not cover:** slow clients, which hold places too, or a limit shared between gateways.
- **Shown by:** `TestInFlightLimit`, `TestSilentUpstream` in [`gateway/upstream_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/gateway/upstream_test.go)

### Do not overrun a slow receiver

- **Mechanism:** flow control: the receiver says how much it has room for
- **In:** [reliable UDP](reliable_udp.md)
- **Guarantees:** a sender stops when the receiver is full, and a long wait does not end the connection.
- **Assumes:** the peer follows the protocol.
- **Does not cover:** congestion in the network, which is the congestion window's job, or pushing back on application requests.
- **Shown by:** `TestFlowControl` in [`rudp/sim_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/rudp/sim_test.go)

### See what a running system does

- **Mechanism:** [metrics and tracing](telemetry.md): counts and timings in each process, and a trace carried between them in a header
- **In:** every server, through `serve` and its HTTP clients, and every command on request
- **Guarantees:** a request a server answered is counted by route and status.
- **Assumes:** whoever wants to keep the numbers collects them.
- **Does not cover:** storing or gathering them, alerting, and following a command through a replicated log.
- **Shown by:** `TestTraceCrossesServers`, `TestMetrics` in [`telemetry/telemetry_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/telemetry/telemetry_test.go)

## Trust

### Catch a rewritten history

- **Mechanism:** an append-only Merkle log, with heads cosigned by witnesses
- **In:** [the transparency log](transparency_log.md)
- **Guarantees:** a head with a quorum of cosignatures cannot have a forked twin.
- **Assumes:** at most *f* of 3*f* + 1 witnesses lie, and everyone has the right keys.
- **Does not cover:** whether an honest entry is true.
- **Shown by:** `TestForkCannotBothReachQuorum`, `TestGossipExposesSplitView` in [`translog/translog_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/translog/translog_test.go)

### Check a result without redoing the work

- **Mechanism:** a [STARK](stark.md): a proof that a computation was run correctly
- **In:** [zero-knowledge proofs](zero_knowledge.md), [the virtual machine](zkvm.md), [its compiler](compiler.md) and [the verified ledger](ledger.md)
- **Guarantees:** a false execution is rejected, up to the computed soundness level.
- **Assumes:** the STARK and its hash are sound, which nobody outside has reviewed.
- **Does not cover:** what was left out: a ledger proof does not show that no transfer was censored.
- **Shown by:** `TestFalseTracesAreRejected` in [`stark/stark_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/stark/stark_test.go); `TestForgeries` in [`zkvm/cheat_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/zkvm/cheat_test.go); `TestProofOfABatch` in [`ledger/circuit_test.go`](https://github.com/muratcanozdemir/data_structures/blob/main/capstone/ledger/circuit_test.go)

## By capstone

*Uses* links to the entries above.

| Capstone | Uses |
|---|---|
| [Raft key-value store](capstone.md) | [copies](#keep-copies-that-agree), [safe retry](#a-retry-must-not-apply-twice), [crash safety](#survive-a-crash-or-a-damaged-file), [partitioning](#split-data-across-nodes), [membership change](#change-members-while-serving) |
| [Leaderless store](dynamo.md) | [writable in partition](#stay-writable-during-a-partition), [crash safety](#survive-a-crash-or-a-damaged-file), [partitioning](#split-data-across-nodes), [failure detection](#notice-a-failed-node) |
| [API gateway](gateway.md) | [shared limit](#limit-a-client-across-several-instances), [caching](#avoid-doing-the-same-work-twice), [failure detection](#notice-a-failed-node), [circuit breaker](#stop-calling-what-keeps-failing), [bulkhead](#keep-one-slow-dependency-from-taking-the-rest) |
| [Proximity and routing](proximity.md) |  |
| [SQL database](sql_database.md) | [crash safety](#survive-a-crash-or-a-damaged-file), [isolation](#isolate-concurrent-transactions), [caching](#avoid-doing-the-same-work-twice) |
| [Columnar engine](columnar.md) |  |
| [Message broker](broker.md) | [copies](#keep-copies-that-agree), [safe retry](#a-retry-must-not-apply-twice), [consumers](#share-work-among-consumers), [fencing](#stop-a-holder-that-stalled), [crash safety](#survive-a-crash-or-a-damaged-file), [partitioning](#split-data-across-nodes) |
| [A client for the broker](messaging_client.md) | [exactly once](#write-each-result-exactly-once), [safe retry](#a-retry-must-not-apply-twice), [consumers](#share-work-among-consumers), [backoff](#retry-without-piling-on) |
| [Watching and steering a topic](channel_operations.md) | [exactly once](#write-each-result-exactly-once), [consumers](#share-work-among-consumers), [crash safety](#survive-a-crash-or-a-damaged-file) |
| [Transforming and routing messages](transforms.md) | [exactly once](#write-each-result-exactly-once), [consumers](#share-work-among-consumers) |
| [Connecting what is outside the broker](integration.md) | [exactly once](#write-each-result-exactly-once), [safe retry](#a-retry-must-not-apply-twice), [isolation](#isolate-concurrent-transactions), [crash safety](#survive-a-crash-or-a-damaged-file) |
| [Workflow engine](workflow.md) | [dependent steps](#run-dependent-steps), [crash safety](#survive-a-crash-or-a-damaged-file), [caching](#avoid-doing-the-same-work-twice), [backoff](#retry-without-piling-on), [saga](#undo-what-a-failure-leaves-behind) |
| [Lock service](lock_service.md) | [copies](#keep-copies-that-agree), [fencing](#stop-a-holder-that-stalled), [crash safety](#survive-a-crash-or-a-damaged-file), [failure detection](#notice-a-failed-node) |
| [Distributed SQL](distributed_sql.md) | [copies](#keep-copies-that-agree), [2PC](#commit-across-shards), [crash safety](#survive-a-crash-or-a-damaged-file), [isolation](#isolate-concurrent-transactions), [partitioning](#split-data-across-nodes), [safe retry](#a-retry-must-not-apply-twice) |
| [Search engine](search.md) | [crash safety](#survive-a-crash-or-a-damaged-file), [circuit breaker](#stop-calling-what-keeps-failing) |
| [Collaborative editor](editor.md) | [writable in partition](#stay-writable-during-a-partition), [crash safety](#survive-a-crash-or-a-damaged-file), [failure detection](#notice-a-failed-node) |
| [Correctness lab](correctness_lab.md) |  |
| [Model checker](model_checker.md) |  |
| [Transparency log](transparency_log.md) | [history](#catch-a-rewritten-history), [safe retry](#a-retry-must-not-apply-twice), [crash safety](#survive-a-crash-or-a-damaged-file), [failure detection](#notice-a-failed-node) |
| [Byzantine-tolerant store](byzantine.md) | [lying server](#agree-although-one-server-lies), [safe retry](#a-retry-must-not-apply-twice), [crash safety](#survive-a-crash-or-a-damaged-file), [membership change](#change-members-while-serving), [backoff](#retry-without-piling-on) |
| [Zero-knowledge proofs](zero_knowledge.md) | [verifiable computation](#check-a-result-without-redoing-the-work) |
| [Verified ledger](ledger.md) | [lying server](#agree-although-one-server-lies), [history](#catch-a-rewritten-history), [safe retry](#a-retry-must-not-apply-twice), [crash safety](#survive-a-crash-or-a-damaged-file), [verifiable computation](#check-a-result-without-redoing-the-work) |
| [Object store](object_store.md) | [copies](#keep-copies-that-agree), [crash safety](#survive-a-crash-or-a-damaged-file), [partitioning](#split-data-across-nodes), [erasure coding](#survive-lost-disks-without-full-copies), [failure detection](#notice-a-failed-node), [membership change](#change-members-while-serving) |
| [Provable VM](zkvm.md) | [verifiable computation](#check-a-result-without-redoing-the-work) |
| [Compiler](compiler.md) | [verifiable computation](#check-a-result-without-redoing-the-work) |
| [Stream processor](stream_processor.md) | [exactly once](#write-each-result-exactly-once), [safe retry](#a-retry-must-not-apply-twice), [backoff](#retry-without-piling-on) |
| [Reliable UDP](reliable_udp.md) | [lost packet](#recover-from-a-lost-packet), [flow control](#do-not-overrun-a-slow-receiver) |
| [Allocator and GC](memory_manager.md) |  |
| [Lock-free structures](lock_free.md) |  |
| [Work-stealing scheduler](work_stealing.md) |  |
| [Transactional memory](software_transactional_memory.md) |  |
| [Virtual memory](virtual_memory.md) |  |
| [Journaling filesystem](journaling_filesystem.md) | [crash safety](#survive-a-crash-or-a-damaged-file) |
| [SAT solver](sat_solver.md) |  |
| [FM-index](fm_index.md) |  |
| [Adaptive radix tree](adaptive_radix_tree.md) |  |
| [Learned index](learned_index.md) |  |
| [Cache-oblivious layouts](cache_oblivious.md) |  |
| [Persistent structures](persistent.md) |  |
| [Bε-tree](b_epsilon_tree.md) | [crash safety](#survive-a-crash-or-a-damaged-file) |
| [Transactions without a central clock](spanner.md) | [copies](#keep-copies-that-agree), [2PC](#commit-across-shards), [isolation](#isolate-concurrent-transactions), [partitioning](#split-data-across-nodes), [safe retry](#a-retry-must-not-apply-twice) |
| [Transactions agreed before they run](calvin.md) | [copies](#keep-copies-that-agree), [safe retry](#a-retry-must-not-apply-twice) |
| [Consensus with no leader](epaxos.md) | [copies](#keep-copies-that-agree) |
| [A distributed hash table](kademlia.md) | [partitioning](#split-data-across-nodes) |
| [Incremental dataflow](dataflow.md) |  |
| [Graph processing in supersteps](pregel.md) | [crash safety](#survive-a-crash-or-a-damaged-file) |
| [Parsers from grammars](parser_generator.md) |  |
| [Type inference](type_inference.md) |  |
| [Computing on shared secrets](secret_sharing.md) |  |
| [Many streams on one connection](multiplexed_transport.md) |  |
| [Training a transformer](training_a_transformer.md) |  |
| [Threshold signatures](threshold_signatures.md) |  |
| [Oblivious RAM](oblivious_ram.md) |  |
| [Private information retrieval](private_retrieval.md) |  |
| [Computing on encrypted numbers](homomorphic_encryption.md) |  |
| [Symbolic execution](symbolic_execution.md) |  |
| [A bytecode virtual machine](bytecode_vm.md) |  |
| [An optimizing back end](optimizing_compiler.md) |  |

Every server [shows what it does](#see-what-a-running-system-does), so the
table does not repeat it. One gap cuts across it: access control is out of
scope for every capstone.
Nothing here calls for event sourcing or CQRS.

## Not implemented

Nothing in the repository implements or demonstrates these:

| Pattern | Nearest thing here |
|---|---|
| Event sourcing | the Raft logs replay commands, but compact them into snapshots and keep no history of domain events |
| CQRS | the stream processor derives a result topic from an input topic, with no command or query model |
| Role or attribute based access control | none: authentication is out of scope |

Layered, hexagonal and microservice architectures are ways to arrange code and
deployments. No page here compares them.
