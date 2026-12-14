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
| the larger field the challenges come from | `field.go` |
| the rules, combined into one polynomial | `composition.go` |
| showing its degree is low (**FRI**) | `fri.go`, `prove.go` |
| checking | `verify.go` |
| how hard forging is | `soundness.go` |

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

A cheat survives if a random challenge happens to land on one of a few bad
values, and 2⁶⁴ is not enough to make that rare. The trace stays in this field,
but challenges come from one twice as wide:

```go
{{#include ../capstone/stark/field.go:extension}}
```

## Rules

```go
{{#include ../capstone/stark/air.go:air}}
```

```go
{{#include ../capstone/stark/composition.go:composition}}
```

Rules may also read **public columns**: numbers for each row that the verifier
knows too, such as which rule applies there. The verifier works them out itself,
in time that grows with the length of the trace. The [ledger](ledger.md) uses
them; the chain above needs none.

## A second round

Some claims cannot be written as rules between neighbouring rows alone. "These
two columns hold the same values in another order" needs a random number, chosen
after the columns are fixed. So an AIR may ask for more columns: the prover
commits to the trace, draws the numbers from the transcript, fills the extra
columns, and commits to those:

```go
{{#include ../capstone/stark/air.go:extra}}
```

The extra columns are then blinded, combined and tested like the others. There
is one more lucky event to count: the numbers drawn making two unequal lists
look equal, with a chance of about *length*/*F*. The
[virtual machine](zkvm.md) uses a second round for its memory.

## Hiding the trace

Checking means opening some values, which must not give the run away. The trace
is therefore blinded, and evaluated on points away from its own rows. A random
polynomial, the mask, is added to the combination so that what FRI reveals of it
is noise. It has its own commitment, and is opened only at the two points where
the combination is.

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

The verifier replays the hashes to get the same challenges, then follows 73
points from the committed trace, through every round, to the constant. Before
the points are drawn, the prover has to do some work:

```go
{{#include ../capstone/stark/proof.go:grinding}}
```

```go
{{#include ../capstone/stark/verify.go:verify}}
```

## Why a false claim fails

Suppose no trace satisfies the rules. Write *M* for the number of points
committed to, *F* ≈ 2¹²⁸ for the size of the large field, and δ = 7/16, which is
(1 − rate)/2 at the rate 1/8 used here. A word within δ of a low-degree polynomial is
within δ of only one. For a forger to pass, one of these has to happen:

| Lucky event | Chance, at most | From |
|---|---|---|
| the random weights give a combination within δ of low degree | *M*/*F* ≤ 2⁻¹⁰⁴ | Theorem 1.7, Remark 1.5 |
| a folding challenge brings a far word close | *M*/*F* ≤ 2⁻¹⁰⁴ over all rounds | Theorem 1.4 |
| all 73 queries miss, after 20 bits of work | (9/16)⁷³ · 2⁻²⁰ ≈ 2⁻⁸⁰·⁶ | FRI's query phase |
| two openings of one commitment | 2⁻¹²⁸ | SHA-256 |

The theorems are from Ben-Sasson, Carmon, Ishai, Kopparty and Saraf,
[Proximity Gaps for Reed-Solomon Codes](https://eccc.weizmann.ac.il/report/2020/083).
Together that is **80 bits**, and the code computes it:

```go
{{#include ../capstone/stark/soundness.go:soundness}}
```

One step is left, from the first row of the table to the trace. Suppose the
combination *is* within δ of low degree, other than by luck. Theorem 1.7 then
gives more than closeness of the sum: there is one set *S* of at least 9/16 of
the points, on which **every** word in the combination agrees with a low-degree
polynomial. So on *S*:

- each column *t* agrees with a polynomial, and so does
  x^(composition−trace) · *t*. The two must match, so *t* is below the trace
  bound.
- each column's next row, *t*(*gx*), agrees with a polynomial too. It equals the
  column's own polynomial moved one step, because they share at least *M*/8
  points, as many as their degree bound. This is why the next values are in the
  combination.
- each quotient *Q* agrees with a polynomial, so *Q* · divisor equals the
  constraint, on more points than either side's degree. They are therefore the
  same polynomial, and the constraint really is zero where the divisor is.

So those polynomials *are* a satisfying trace, which we supposed did not exist.

Fiat-Shamir lets a forger try again and again, so these are chances per attempt:
80 bits means about 2⁸⁰ hashes, treating SHA-256 as a random function.

## Why a true proof tells nothing

Zero knowledge means that someone who has **no trace** could have produced
proofs that look exactly the same. Then the proof cannot be where any knowledge
of the trace came from. Such a forger is called a simulator. It is allowed one
power a real forger lacks: to choose what the hash function answers, which is
the usual random oracle model. It goes like this:

1. Choose the weights, folding challenges and query points first, at random.
2. Choose the combination *H* as any random polynomial below the composition
   bound. In a real proof, *H* is the constraints plus a random mask, which is
   exactly as random.
3. At each opened point, fill the trace with random values. A real column shows
   the same: it is opened at no more than 4 × 73 points, none of them a row, and
   has 4 × 73 random coefficients, so those values are uniform.
4. At *x* and −*x*, set the mask to *H* minus the weighted constraints computed
   from the values of step 3. This is the verifier's own formula, solved for the
   mask. The mask is opened nowhere else.
5. Commit to these, with random salted leaves where nothing will be opened, run
   FRI honestly on *H*, do the work, and program the hash to give the challenges
   of step 1.

Every number the verifier sees has the same distribution as in a real proof,
and the unopened leaves cannot be told from random ones. The only way to notice
is to have asked the hash for one of the programmed inputs beforehand, which
means guessing a salted root.

### Against the literature

Haböck and Al Kindi,
[A note on adding zero-knowledge to STARKs](https://eprint.iacr.org/2024/1037)
(version of February 2025), show where such designs go wrong. Compared with it:

| In the note | Here |
|---|---|
| blind each column with a random multiple of the vanishing polynomial, from the small field, and keep the domain off the trace | the same |
| as many random coefficients as the points of a column that get opened | 4 × 73 for 4 × 73 points, since nothing is sampled out of domain |
| commit a mask from the large field before the weights, or folding wears the blinding away | the same |
| a simulator that picks the query points first | the same, except that it picks the combination and solves for the mask |
| splitting the quotient into committed pieces is where mistakes happen | no quotient is committed: the verifier computes it |

The note's protocols allow at most as many random coefficients as the trace has
rows. Short traces here use more. That step of the argument only needs at least
as many coefficients as opened points, with none of those points a row.

The note proves its own protocols zero-knowledge, as conversations with an
honest verifier. It says nothing about Merkle commitments, so salting the leaves
and programming the hash rest on the reasoning above alone. Nobody else has
reviewed it.

## How the cost grows

```sh
go run ./cmd/zk    # from capstone/
```

On one laptop:

| Steps | Prove | Verify | Proof |
|---:|---:|---:|---:|
| 64 | 70 ms | 3.6 ms | 985 KiB |
| 1,024 | 0.5 s | 3.9 ms | 1.2 MiB |
| 16,384 | 3.2 s | 5.1 ms | 1.7 MiB |

The computation grew 256 times, and the work of checking it by less than half. For a
chain this cheap, running it again is still quicker than verifying; the gain
comes when each step is expensive, or when the verifier cannot have the input.

## Testing

The tests prove two computations at several lengths, then try to cheat: one
wrong step among 63, a wrong result, noise for a trace, a column of too high a
degree, valid FRI layers unrelated to the trace, no proof of work, and a change
to each part of a proof. Both fields' arithmetic is compared with `math/big`,
and a test fails if the parameters fall below 80 bits. Two fuzzers run longer
searches:

```sh
go test ./stark -run '^$' -fuzz FuzzDamagedProof   # any one number changed
go test ./stark -run '^$' -fuzz FuzzVerifyBytes    # anything at all
```

None of this tests the arguments above. A test can show that a cheat fails, not
that every cheat does.

## Assumptions and choices

**What it assumes**

- SHA-256 behaves like a random function. There is no secret setup.
- The verifier has the same constraints as the prover.

**Beyond the basic algorithm**

- The proof hides the trace, and the soundness level is computed and tested.

**Choices made**

- **Only what has been proved about FRI**, not what is conjectured, at the price of many more queries and larger proofs.
- **The transparency log's Merkle tree** for commitments, and nothing shared between paths.

## Limitations

- **A study implementation.** The two arguments are written here and have not
  been reviewed.
- 80 bits is below the 100 to 128 that systems holding value aim for. More
  queries would buy it, with larger proofs.
- Proofs are large: nothing is shared between Merkle paths, and they are sent as
  JSON. Real systems rely on FRI's conjectured soundness, and need far fewer
  queries.
- The verifier must have the same constraint code as the prover; the AIR's name
  is all the proof records of it.
- Constraints see two neighbouring rows. Lookups must be built from the second
  round. Public columns are
  interpolated in full, even where they repeat.
  Traces stop at 65,536 rows, which take 14 s and 4 GB to prove.
- `x⁷ + 42` is not a secure hash.

The source is in
[`capstone/stark`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/stark).
