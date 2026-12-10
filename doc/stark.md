# Capstone: a small STARK

A proof that a computation was run correctly, checked without running it, which
does not show the values in between. The only thing it assumes is that SHA-256
behaves like a random function: no secret setup, and no number theory to break.

The claim proven here: *I know a number that, after thousands of steps of
x → x⁷ + 42, gives this result.*

```go
{{#include ../capstone/stark/preimage.go:preimage}}
```

## The idea

1. Write the run as a table, one row for each step: the **trace**.
2. Write the rules as polynomials that are zero on a correct table.
3. Read each column as a polynomial through its values. A rule holds on every
   row exactly when dividing it by a certain polynomial leaves a polynomial.
4. Show that the quotient really is a polynomial of low degree.

The step that makes it work: two different low-degree polynomials agree almost
nowhere. So a table with one wrong row gives a "quotient" that is wrong almost
everywhere, and looking at a few random places finds it.

| Step | Where |
|---|---|
| arithmetic modulo 2^64 − 2^32 + 1 | `field.go` |
| from values to polynomials and back | `poly.go` |
| the rules, combined into one polynomial | `composition.go` |
| showing its degree is low (**FRI**) | `fri.go`, `prove.go` |
| checking | `verify.go` |

Commitments are roots of the [transparency log](transparency_log.md)'s
[Merkle tree](merkle_tree.md), and Fiat-Shamir is the
[transcript](zero_knowledge.md#no-conversation) of the previous page.

## The field

```go
{{#include ../capstone/stark/field.go:field}}
```

```go
{{#include ../capstone/stark/poly.go:ntt}}
```

## Rules

```go
{{#include ../capstone/stark/air.go:air}}
```

```go
{{#include ../capstone/stark/composition.go:composition}}
```

## Hiding the trace

Checking means opening some values, which must not give the run away. The trace
is therefore blinded, and evaluated on points away from its own rows. A random
polynomial, the mask, is added to the combination so that what FRI reveals of it
is noise.

```go
{{#include ../capstone/stark/prove.go:extend}}
```

## FRI: showing the degree is low

Each round halves the degree with a random combination of the polynomial's even
and odd parts. After enough rounds a low-degree polynomial is a constant, and
anything else is not.

```go
{{#include ../capstone/stark/fri.go:fold}}
```

```go
{{#include ../capstone/stark/prove.go:commit}}
```

## Verifying

The verifier replays the hashes to get the same challenges, then follows 32
points from the committed trace, through every round, to the constant.

```go
{{#include ../capstone/stark/verify.go:verify}}
```

## How the cost grows

```sh
go run ./cmd/zk    # from capstone/
```

On one laptop:

| Steps | Prove | Verify | Proof |
|---:|---:|---:|---:|
| 64 | 19 ms | 1.1 ms | 307 KiB |
| 1,024 | 126 ms | 1.5 ms | 426 KiB |
| 16,384 | 2.0 s | 2.1 ms | 614 KiB |

The computation grew 256 times, and the work of checking it barely twice. For a
chain this cheap, running it again is still quicker than verifying; the gain
comes when each step is expensive, or when the verifier cannot have the input.

## Testing

The tests prove two computations at several lengths, then try to cheat: one
wrong step among 63, a wrong result, noise for a trace, a column of too high a
degree, valid FRI layers unrelated to the trace, and a change to each part of a
proof.

## Limitations

- **Soundness is modest, around 40 to 55 bits.** The challenges come from a
  64-bit field, and a determined forger can try many transcripts offline. Real
  systems draw them from an extension of the field.
- The query count rests on the usual conjecture about FRI, not on a proof.
- Blinding follows the usual recipe, but nothing here proves zero knowledge.
- The verifier must have the same constraint code as the prover; the AIR's name
  is all the proof records of it.
- Constraints see two neighbouring rows, with no lookups or repeating columns.
  Traces stop at 65,536 rows.
- Proofs are large: nothing is shared between Merkle paths, and they are sent as
  JSON.
- `x⁷ + 42` is not a secure hash.

The source is in
[`capstone/stark`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/stark).
