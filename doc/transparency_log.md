# Capstone: transparency log

> **Patterns:** [history](patterns.md#catch-a-rewritten-history), [safe retry](patterns.md#a-retry-must-not-apply-twice), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [failure detection](patterns.md#notice-a-failed-node)

A log that anyone can check. Its operator may add entries, but cannot change or
remove one, or tell two people different things, without leaving evidence. This
is how Certificate Transparency watches the authorities that issue web
certificates.

It is the first capstone here that does not take a server at its word. The
others survive nodes that stop; this one expects a node that lies.

## Architecture

```text
            add, read                  submit head + proof
 clients ◄───────────► log ◄─────────────────────────────► witnesses w1..w4
    │                                  signature               ▲    │
    └── check: signatures, inclusion, consistency              └────┘
                                                          gossip their heads
```

| Piece | What it does here | Background |
|---|---|---|
| `mlog` | an append-only Merkle tree and its two proofs | [Merkle tree](merkle_tree.md) |
| `record` | the entries, checksummed and synced | [Write-ahead log](wal.md) |
| `gossip` | picks a witness to compare heads with | [Gossip](gossip.md) |
| `crypto/ed25519` | signatures, from Go's standard library | |

## Run it

From `capstone/`:

```sh
go run ./cmd/translog -demo   # a dishonest operator, and who notices
go run ./cmd/translog         # a log on port 8600, witnesses on 8601 to 8604
```

With the servers running:

```sh
curl -X POST --data-binary 'pay alice 5' http://127.0.0.1:8600/add
curl 'http://127.0.0.1:8600/entry?index=0'   # the entry, its proof and the head
curl http://127.0.0.1:8601/status            # what a witness holds
```

## The tree

The root of a log of *n* entries is one hash. It splits at the largest power of
two below *n*, so the left side is complete and never changes again.

```go
{{#include ../capstone/mlog/mlog.go:hashing}}
```

```go
{{#include ../capstone/mlog/mlog.go:root}}
```

This differs from the [Merkle tree](merkle_tree.md) page, which compares two
copies of fixed data. A log grows, and needs two proofs, each about log₂ *n*
hashes:

- **Inclusion:** this entry is number *i* under this root.
- **Consistency:** the log under this root begins with the log under that older
  one.

```go
{{#include ../capstone/mlog/mlog.go:prove}}
```

```go
{{#include ../capstone/mlog/mlog.go:verify}}
```

## Signed heads and witnesses

The log signs its size and root. That makes a promise it can be held to, but a
signature alone does not stop it signing two different promises and showing one
to each person: a *split view*.

Witnesses do. Each remembers the last head it signed, and signs a new one only
with proof that it extends that one.

```go
{{#include ../capstone/translog/witness.go:cosign}}
```

The log publishes a head once enough witnesses have signed it, and a client
accepts nothing less.

```go
{{#include ../capstone/translog/checkpoint.go:sign}}
```

How many is enough? With four witnesses and a quorum of three, any two quorums
share two witnesses. If one of the four lies, the other shared one is honest and
signs only one history, so a second can never reach three. With *n* witnesses of
which *f* may lie, the rule is 2 × quorum > *n* + *f*, and staying available
needs quorum ≤ *n* − *f*. Both fit when *n* ≥ 3*f* + 1, the same bound that
Byzantine consensus has.

## A retried append

A client that loses the reply to `POST /add` cannot tell whether its entry was
taken, so it sends it again. The log indexes entries by their leaf hash and
gives the retry the index of the first:

```go
{{#include ../capstone/translog/log.go:add}}
```

So the same bytes are one entry. To record the same event twice, put something
in the entry that tells the two apart, such as a time or a number.

## Catching a lie

With a quorum that is too small, or none, both histories are accepted. Witnesses
then find out by comparing heads. Only the log's signature is believed, so a
lying witness cannot accuse an honest log.

```go
{{#include ../capstone/translog/witness.go:compare}}
```

Two signed heads of one size with different roots convict the log to anyone who
has its public key. Heads of different sizes that cannot be linked are only an
alarm: the proof that failed was not signed, so a third party has to ask the log
again.

A client also keeps the last head it accepted, so a log cannot take back what it
has already shown that client.

```go
{{#include ../capstone/translog/client.go:accept}}
```

## Order of writes

Two things reach the disk before anything is signed:

- The log stores an entry before signing a head that covers it. Losing a signed
  entry in a crash would be indistinguishable from removing it.
- A witness stores a head before returning its signature. Otherwise a restart
  would let it sign a second history.

Byzantine consensus has the same rule for votes.

## Testing

The proofs are checked for every entry and every pair of sizes up to 40, along
with damaged copies of each, and against the Certificate Transparency reference
roots. The system tests play the operator: forking the log, rewriting it,
swapping an entry, and bribing a witness.

## Assumptions and choices

**What it assumes**

- At most *f* of 3*f* + 1 witnesses lie.
- Clients and witnesses have the right public keys.
- Ed25519 and SHA-256 hold.

**Beyond the basic algorithm**

- The [Merkle tree page](merkle_tree.md) proves what is in fixed data. This proves that a growing log only grew.
- The operator may lie, and two signed heads of one size convict it.

**Choices made**

- **Witnesses cosign before a head is published**, so a split view is prevented as long as the assumption holds, and gossip finds it when it does not.
- **Store first, sign second**, for entries and for heads.
- **Its own formats** rather than Certificate Transparency's, though the tree matches its reference roots.

## Limitations

- Transparency makes a lie detectable. It does not stop one, and nothing here
  says whether an honest entry is true.
- An alarm stays inside the witness, and `/status` shows it. Nobody is told.
- A client does not remember its head across restarts.
- No search by content: a reader must know an index.
- Anyone may append or gossip. There is no authentication or rate limit.
- Entries, the tree and the index of leaf hashes are kept in memory.
- Keys are generated into one directory and never rotated. Handing out public
  keys safely is assumed.
- The formats are this project's own, not those of Certificate Transparency.

The source is in
[`capstone/translog`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/translog)
and
[`capstone/mlog`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/mlog).
