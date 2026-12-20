# Capstone: a verified ledger

> **Patterns:** [lying server](patterns.md#agree-although-one-server-lies), [history](patterns.md#catch-a-rewritten-history), [safe retry](patterns.md#a-retry-must-not-apply-twice), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [verifiable computation](patterns.md#check-a-result-without-redoing-the-work)

A ledger whose reader takes nobody's word. It joins three earlier capstones:

- [HotStuff](byzantine.md) replicas agree on the order of transfers while one of
  them lies.
- A [transparency log](transparency_log.md) records each batch, so that history
  cannot be rewritten or shown differently to different people.
- A [STARK](stark.md) proves that each batch was applied by the rules.

The last is the new part. Consensus is safe only while fewer than a third of the
replicas lie. The proof holds when **all of them** do: they can stop the ledger,
or leave transfers out, but they cannot make money.

## Architecture

```text
 owner ──signed transfer──▶ 4 replicas ──HotStuff──▶ batches, each signed
                                                         │ 2 matching
                                                         ▼
                              proof  ◀──────────────  prover
                                │                        │ header + signatures
                                ▼                        ▼
                              reader  ◀──────────  transparency log, witnessed
```

| Piece | What it does |
|---|---|
| `ledger.Replica` | orders transfers, keeps the accounts, signs batch headers |
| `ledger.Prover` | replays each batch, proves it, logs it, serves the proof |
| `ledger.Reader` | holds one root hash, and checks everything else |
| `ledger` circuit | the rules of a transfer, as constraints for the STARK |
| `poseidon` | a hash that is cheap to prove |
| `bftnode` | HotStuff over HTTP, shared with the [Byzantine store](byzantine.md) |

## Run it

From `capstone/`:

```sh
go run ./cmd/ledger
```

It starts everything in one process, makes some transfers, and checks them as a
reader. Then all four replicas sign a batch that creates money, and the reader
refuses it.

## What a reader checks

A batch header names the root of the accounts before and after, and the
transfers in between:

```go
{{#include ../capstone/ledger/wire.go:header}}
```

```go
{{#include ../capstone/ledger/reader.go:sync}}
```

| Question | Answered by |
|---|---|
| Is this the history everyone else sees? | the log's witnesses |
| Did consensus produce it, in this order? | two replicas' signatures, and each batch starting where the last ended |
| Did the owner ask for it? | the transfer's signature |
| Are balances, nonces and the new root right? | the proof |

The prover is trusted for none of this. A lying one can only stall.

## A hash made of arithmetic

The accounts are leaves of a [Merkle tree](merkle_tree.md), and the proof must
show each hash was computed. SHA-256 works on bits, which is painfully slow to
express as arithmetic. This hash is nothing but additions, seventh powers and a
matrix, in the STARK's own field:

```go
{{#include ../capstone/poseidon/poseidon.go:parameters}}
```

```go
{{#include ../capstone/poseidon/poseidon.go:round}}
```

## The rules as a table

One transfer is 512 rows: a block of 256 for the sender, then one for the
receiver. A block climbs the tree from the account to the root, hashing the
account **as it was** and **as it becomes** side by side, with the same
siblings. So the old climb shows the account really was in the tree, and the new
one gives the root with that account changed and no other.

| Rows of a block | What happens |
|---|---|
| first | the two leaves: balance, nonce, zeros |
| first 32 | the new balance is taken apart, bit by bit |
| 32 per level, 8 levels | 30 rounds of the hash, a rest, a step up |
| last | the old climb must equal the root carried so far |

Which rule applies to which row is written in public columns that the verifier
builds from the header, so a prover cannot choose the rules:

```go
{{#include ../capstone/ledger/circuit.go:constraints}}
```

The range check matters most. Arithmetic here wraps around, so a sender with 10
who pays 30 is left with a number just below 2⁶⁴, and every other rule is
satisfied. Requiring the new balance to fit in 32 bits is what forbids it.

## Testing a circuit

A missing rule does not make anything fail. Honest proofs still verify, and
only someone who goes looking finds that they may also steal. So the tests
forge:

- **Changes that are not allowed**, written down faithfully: an overdraft, a
  receiver given extra, a transfer run twice.
- **Hashes of the wrong thing**, with every round right: climbing from an
  account that was never checked, slipping a richer neighbour into the new tree.
- **Every cell perturbed**, one at a time, to find numbers no rule touches.

Then each of the 20 rules was deleted in turn. The first round of tests noticed
13. Perturbing cells cannot find the rest, since a forger recomputes whole
hashes to match. With a forgery written for each, all 20 are noticed. That shows
these rules are each needed, not that there are enough of them.

Writing the replicas also turned up a bug in the HotStuff package: a timeout
message waiting to be sent shared the replica's newest certificate, which could
change under it. The race detector found it, and
`TestQueuedTimeoutIsNotRewritten` holds it down.

## What it costs

On one 18-core machine, the prover using one core:

| Transfers in a batch | Prove | Verify | Proof | Replaying instead |
|---:|---:|---:|---:|---:|
| 1 | 4.8 s | 0.09 s | 1.3 MiB | 2 ms |
| 3 | 10 s | 0.18 s | 1.4 MiB | 4 ms |
| 7 | 20 s | 0.37 s | 1.6 MiB | 11 ms |

All at 80 bits of soundness. Read the last column honestly: **at this size,
running the transfers again is far quicker than checking the proof.** What the
reader gains is that it need not have the accounts at all, only a 32-byte root.
Checking would beat replaying only with batches thousands of times larger.

## Assumptions and choices

**What it assumes**

- For agreement and availability, at most one of four replicas lies. For correct balances, nothing is assumed of the replicas at all.
- The reader knows the replicas', witnesses' and log's keys, and the opening root.
- The [STARK](stark.md) and its hash are sound, which nobody outside has reviewed.

**Beyond the basic algorithm**

- A reader without the accounts can still refuse a batch that creates money, even one every replica signed.

**Choices made**

- **Joined from earlier capstones** (consensus, transparency log, STARK) instead of a new protocol.
- **Proving beside consensus, not inside it**, so ordering does not wait for proofs, and readers lag under load.
- **A hash made of arithmetic** inside the proof, where SHA-256 would cost far more.

## Limitations

- **A study implementation**, with the [STARK's](stark.md#limitations) own
  limits. The hash has constants of its own and has not been analysed by anyone,
  and neither has the circuit.
- **Nothing is hidden.** The log shows every sender, receiver and amount, so
  balances follow from the opening ones. The proof is there for correctness.
- The replicas can still **censor**: a proof says what was done, not what was
  left out.
- Consensus orders far faster than the prover proves, about one transfer every
  three seconds, so under load readers fall behind.
- 128 accounts, fixed owners and replicas, balances below 2³².
- A transfer's signature does not name the ledger, so the same keys must not be
  used on two.
- A reader that meets a bad batch or proof stops there. It does not try another
  source for the proof.
- No TLS. Replicas keep blocks and headers in memory, and rebuild from the log
  on disk.

The source is in
[`capstone/ledger`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/ledger),
[`capstone/poseidon`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/poseidon)
and
[`capstone/bftnode`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/bftnode).
