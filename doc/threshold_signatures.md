# Capstone: threshold signatures

Five officers hold a company's key. Any three can sign; two cannot; and the key
is never in one place, not even when it is made. `bls` does this with the
signatures of Boneh, Lynn and Shacham (2001).

## Run it

From `capstone/`:

```sh
go test -race ./bls
go run ./cmd/bls
go run ./cmd/bls -t 3 -n 7
```

## A curve and a pairing

The points of an elliptic curve can be added, and `k·G` is quick to compute
while `k` is hard to find from it:

```go
{{#include ../capstone/bls/curve.go:add}}
```

A **pairing** takes two points to a number so that
`e(aP, bQ) = e(P, Q)^(ab)`. Few curves have one that can be computed. On
`y² = x³ + x` it is Tate's, by Miller's algorithm:

```go
{{#include ../capstone/bls/pairing.go:pairing}}
```

## Signing

A message is hashed to a point of the curve:

```go
{{#include ../capstone/bls/curve.go:hash}}
```

The signature is that point times the secret key, and the pairing checks it
against the public key:

```go
{{#include ../capstone/bls/sign.go:sign}}
```

## Adding up

Signatures are points, so they can be added. A thousand signatures become one:

```go
{{#include ../capstone/bls/sign.go:aggregate}}
```

This opens a door. Publish `xG − victim` as your key, and `x·H(m)` "shows" that
you and the victim both signed `m`, though the victim never saw it. That is the
**rogue key attack**, which a test here carries out. It fails if every key must
first sign itself, which needs its secret, and nobody knows that one's.

## A key nobody holds

[Shamir's sharing](secret_sharing.md) splits a secret. Here each holder deals a
random one, and shows commitments by which the others check what they got:

```go
{{#include ../capstone/bls/threshold.go:deal}}
```

The key is the sum of the deals that pass:

```go
{{#include ../capstone/bls/threshold.go:generate}}
```

To sign, holders sign with their shares, and the parts are combined with
Lagrange's weights. The secret is not rebuilt, and can be used again:

```go
{{#include ../capstone/bls/threshold.go:combine}}
```

The signature is the same whichever holders took part, and verifies like any
other. A verifier need not know there was a group. A
[consensus](byzantine.md) protocol can use this to shrink a certificate of
`2f+1` signatures to one.

## How it is checked

The pairing is tested for bilinearity on random multiples, and for not being 1.
Signatures with a wrong message, key or point are refused, including a point of
the curve outside the group. A dealer who cheats is thrown out; any three of
five make one and the same signature, and two make none that verifies.

## What is left out

* **Not secure to use.** The sizes (a 160-bit group, a 512-bit field) are below
  today's, and `math/big` takes time that depends on the secrets. Current
  systems use BLS12-381.
* `Generate` plays all the holders in one process, and throws a bad dealer out
  without a round of complaints and answers. A dealer who sees the others' deals
  first can also bias the key (Gennaro and others, 1999).
* No encoding of keys and signatures for sending them.
* Holders cannot be replaced, or shares refreshed.
