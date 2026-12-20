# Capstone: zero-knowledge proofs

> **Patterns:** [verifiable computation](patterns.md#check-a-result-without-redoing-the-work)

A zero-knowledge proof convinces someone that a statement is true and tells them
nothing else: that you hold a key, without showing the key; that a payment
balances, without showing the amounts.

This page builds such proofs from one hard problem. The next builds a
[STARK](stark.md), which proves that a whole computation was run correctly.

## Architecture

| Piece | What it shows |
|---|---|
| `sigma` Schnorr | I know the secret exponent behind this public number |
| `sigma` Pedersen | a number is locked in, though nobody can see it |
| `sigma` range proof | that number is between 0 and 2^n |
| `sigma` transfer | hidden inputs equal hidden outputs plus a public fee |
| `transcript` | turns each of these from a conversation into a message |
| [`stark`](stark.md) | this table of numbers follows these rules |

The [verified ledger](ledger.md) puts the STARK to work.

## Run it

From `capstone/`:

```sh
go run ./cmd/zk
```

## A group with a hard problem

Raising a number to a power is quick; recovering the power is not. The proofs
here work in a group where nobody knows a fast way back.

```go
{{#include ../capstone/sigma/group.go:group}}
```

## Schnorr: proving you know a secret

The secret is *x*, and everyone knows *y* = *g*^*x*. The conversation is three
messages:

1. The prover picks a random *k* and sends *g*^*k*.
2. The verifier replies with a random challenge *c*.
3. The prover sends *s* = *k* + *cx*.

The verifier checks *g*^*s* = *g*^*k* · *y*^*c*. A prover who can answer two
different challenges for one *k* could compute *x* from the two answers, so one
who is likely to pass must know it. And the verifier learns nothing: anyone can
make up a convincing record of the conversation by picking *c* and *s* first.

## No conversation

The verifier's only job is to be unpredictable, and a hash is. This is the
**Fiat-Shamir transform**: the challenge is the hash of everything before it.

```go
{{#include ../capstone/transcript/transcript.go:transcript}}
```

```go
{{#include ../capstone/sigma/schnorr.go:schnorr}}
```

Two mistakes break it, and the tests stage both. Leave the statement out of the
hash, and a forger writes the proof first and solves for a public key that fits
it. Use one *k* twice, and the key can be computed from the two proofs.

## Pedersen commitments

```go
{{#include ../capstone/sigma/pedersen.go:commit}}
```

## Range proofs

Hidden amounts have a catch. Exponents wrap around at the group's order *q*, so
*q* − 990 behaves exactly like −990. A spender could turn 10 into 1000 and
*q* − 990: the sums balance, and 990 appears from nowhere. Each output therefore
has to be shown to be small, and no number can be shown.

The way here is to commit to it bit by bit. First, one bit:

```go
{{#include ../capstone/sigma/range.go:bit}}
```

Then the bits are tied to the number:

```go
{{#include ../capstone/sigma/range.go:range}}
```

## A confidential transfer

```go
{{#include ../capstone/sigma/transfer.go:transfer}}
```

`TestNegativeOutputIsRejected` builds the 10 into 1000 and −990 cheat by hand,
checks that its sums do balance, and that the transfer is still refused.

## Testing

Besides honest proofs, the tests act as the cheater: a replayed proof, a reused
nonce, a bit that is 2, bits that do not add up to the number, a forged public
key, and money from nothing. Each check in the verifiers was removed in turn to
see that some test then fails. Fuzzers (`go test ./sigma -run '^$' -fuzz
FuzzDamagedRange`, and `FuzzVerifyKey`) search for numbers that slip through.

## Assumptions and choices

**What it assumes**

- Discrete logarithms in the group are hard.
- The hash behaves like a random function, which is what removes the conversation.
- Nobody can time the prover.

**Beyond the basic algorithm**

- Range proofs and whole transfers, not only knowledge of one secret.
- Every check in the verifiers was removed in turn, to see that a test fails.

**Choices made**

- **A multiplicative group with `math/big`** rather than an elliptic curve: the arithmetic can be read, and it is large, slow and not constant-time.
- **One transcript package** for every proof, so that what a challenge depends on is decided in one place.

## Limitations

- **Not for real secrets.** `math/big` takes time that depends on the numbers,
  which an attacker can measure.
- The group is slow and its elements are 256 bytes. Real systems use elliptic
  curves, which are far smaller and faster at the same strength.
- A range proof grows with the number of bits, and a transfer with two outputs
  takes hundreds of kilobytes. Bulletproofs shrink this to under a kilobyte.
- The security rests on discrete logarithms being hard, which a large quantum
  computer would end. It would break Pedersen's binding, not its hiding.
- A transfer says nothing about who may spend an input, or whether it was
  already spent.

The source is in
[`capstone/sigma`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/sigma)
and
[`capstone/transcript`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/transcript).
