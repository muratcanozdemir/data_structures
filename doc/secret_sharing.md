# Capstone: computing on shared secrets

Five people want to know their average salary, and nobody wants to tell theirs.
With **multi-party computation** they can. Each splits their number into shares,
one for each person, and the sum is computed on the shares. `mpc` does this, and
multiplies too, which is enough to compute anything.

## Run it

From `capstone/`:

```sh
go test -race ./mpc
go run ./cmd/mpc
go run ./cmd/mpc -t 1 -values 10,20,30
```

## Sharing a secret

Two points fix a line, three a parabola, and `t+1` points a polynomial of degree
`t`. Make the secret the constant of a random one and give out its points
(Shamir, 1979):

```go
{{#include ../capstone/mpc/shamir.go:split}}
```

Any `t+1` shares give the polynomial, and its value at zero. `t` shares are
consistent with every possible secret, each by exactly one polynomial, so they
say nothing at all. This does not rest on any problem being hard.

```go
{{#include ../capstone/mpc/shamir.go:lagrange}}
```

## Adding and multiplying

The sum of two polynomials has the sum of their constants. So each party adds
its own two shares, and holds a share of the sum without a word to anyone. The
same goes for multiplying by a public number.

A product of shares is also a point of the product polynomial, but that has
degree `2t`. Left like that it would double again at the next multiplication.
One round of messages brings it back to `t`:

```go
{{#include ../capstone/mpc/protocol.go:multiply}}
```

That is why there must be at least `2t+1` parties: an **honest majority**.

```go
{{#include ../capstone/mpc/protocol.go:input}}
```

Every party runs the same program, here as a goroutine of its own, and they
speak only in rounds of messages:

```go
{{#include ../capstone/mpc/protocol.go:run}}
```

## Opening, and wrong shares

To reveal a result, everyone sends their share. A party could send a wrong one
and spoil it, but the shares of a polynomial are a Reed–Solomon code, as in the
[object store](object_store.md)'s erasure coding, and can be **corrected**:

```go
{{#include ../capstone/mpc/shamir.go:correct}}
```

```go
{{#include ../capstone/mpc/protocol.go:open}}
```

## Comparisons

Only sums and products are given, so everything else is made of them. Whether
two numbers are equal takes one multiplication. Which is larger takes the
numbers as shared bits, and two rounds for each:

```go
{{#include ../capstone/mpc/protocol.go:compare}}
```

## What it costs

Sums are free and products are not. What matters most on a real network is the
number of **rounds**, since each takes a trip there and back, and products that
do not depend on each other can share one.

| Computation | Parties | Rounds |
|---|---|---|
| total of five salaries | 5 | 6 |
| whether two numbers are equal | 3 | 5 |
| which of two 32-bit numbers is larger | 3 | 67 |

## How it is checked

Random programs of sums and products, on random inputs and numbers of parties,
open to what the same program gives on the numbers themselves. Comparison is
checked against Go's. Correction is tried with every number of wrong shares up
to the bound, and beyond it, where it must refuse or at least not claim more
than it can.

## What is left out

* The parties are assumed to follow the protocol, except at opening. A wrong
  share sent during a multiplication spoils the result undetected. Preventing
  that needs verifiable secret sharing and proofs.
* Parties talk over channels in one process. There is no network, and a party
  that stops makes the run fail rather than carry on without it.
* Inputs that should be bits are not checked to be.
* Nothing is prepared in advance. Real systems make random products (Beaver
  triples) beforehand, and then multiply faster.
