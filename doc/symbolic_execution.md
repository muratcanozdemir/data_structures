# Capstone: symbolic execution

A test runs a program on one input. **Symbolic execution** runs it on an unknown
one, and so on all of them at once. `symex` does this for the programs of the
[zkvm](zkvm.md), with the [SAT solver](sat_solver.md) to decide what can happen.

It suits them well. A proof shows that a program ran and said yes. It does not
show that the program **asks the right question**: a check left out lets anyone
prove something false, with a perfectly valid proof.

## Run it

From `capstone/`:

```sh
go test -race ./symex
go run ./cmd/symex
go run ./cmd/symex zkvm/programs/sort.asm 3             # list the paths
go run ./cmd/symex -want 1 zkvm/programs/factor.asm 3127
go run ./cmd/symex -same other.asm program.asm '?' '?'
```

## Unknown words

A register holds 32 bits, and each is a formula: a constant, an unknown, or a
gate over other bits. A gate is a new variable with clauses that tie it to its
inputs (Tseitin, 1968). Where the answer is plain, none is made:

```go
{{#include ../capstone/symex/bits.go:gates}}
```

Arithmetic is the circuits of a processor. An adder is a chain of full adders,
`a < b` is the borrow of `a - b`, and a multiplication is 32 additions:

```go
{{#include ../capstone/symex/bits.go:words}}
```

On constants every gate folds away, so a program with known inputs runs with no
work for the solver.

## Paths

Each path carries the **condition** that leads along it: a list of bits that
must all be true. The solver is asked about them as assumptions, so one solver
serves every path and keeps what it learns.

```go
{{#include ../capstone/symex/explore.go:explore}}
```

At a branch on an unknown, the solver is asked whether each way can be taken,
and only those that can are followed:

```go
{{#include ../capstone/symex/explore.go:fork}}
```

A load from an unknown address may see any earlier write, so it is a choice
among them all. An address outside the memory ends the path: no proof could be
made of such a run.

```go
{{#include ../capstone/symex/explore.go:memory}}
```

Sorting three secret numbers gives six paths, one for each order they can come
in.

## Questions

**Which secrets make it say yes?** For `factor.asm` and 3127, the solver returns
59 and 53. It has factored the number by running the multiplication backwards.
For 251 it shows that there are none.

```go
{{#include ../capstone/symex/query.go:find}}
```

Take out the check that neither factor is 1, and it answers at once: 251 and 1.
That program would have let anyone prove that they know factors of a prime.

**Do two programs agree?** The second is run under each path condition of the
first:

```go
{{#include ../capstone/symex/query.go:compare}}
```

This checks the [optimizing back end](optimizing_compiler.md) against the direct
compiler, for every value of the secrets and not only for those a test happens
to try.

## How it is checked

The circuits are compared with the processor's own arithmetic. For random
programs and random concrete inputs, exactly one path's condition must hold, and
that path must say what running the program says, output or failure. Every
example a path gives is run too.

## What is left out

* A loop whose count is unknown has no end of paths. It is cut off, and the
  answer then says that not everything was seen. There are no loop invariants.
* Multiplication of unknowns is hard for a SAT solver. Showing that
  `a*(b+c)` is `a*b + a*c` is beyond it at 32 bits, and it gives up.
* No simplification of whole formulas, as SMT solvers do before solving.
* Paths are not merged, so their number can double at every branch.
