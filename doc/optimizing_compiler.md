# Capstone: an optimizing back end

The [compiler](compiler.md) for `zkc` writes code as it reads the program: one
register for each variable, and whatever the source says, computed as it says
it. `ssa` puts a middle and a back end behind the same language, of the kind
real compilers have: an intermediate form, passes that improve it, and register
allocation.

## Run it

From `capstone/`:

```sh
go test -race ./ssa
go run ./cmd/ssa                        # compare the two compilers
go run ./cmd/ssa zkc/programs/fib.zk    # see every stage
```

```go
asm, stats, err := zkc.Optimized(source)
```

## Static single assignment

In SSA form every value is computed in one place and never changed. Where two
paths meet, a **phi** says which value arrives:

```text
while n != 0 {          b2: <b1 <b3
    n = n - 1             v4 = phi v1 v13       n: from before, or from the last turn
}                         branch v4 b3 b4
                        b3: <b2
                          v13 = sub v4 v12
                          jump b2
```

It can be built straight from the program (Braun and others, 2013). Reading a
variable looks for its definition in the block, then in those before it, and
makes a phi where several paths bring different ones. A loop's head is read
before the way back exists, so its phis are filled when the block is **sealed**.

```go
{{#include ../capstone/ssa/ir.go:braun}}
```

## Passes

Since a value never changes, a fact about it holds everywhere, and passes are
short. Constants are computed, and `x+0` is `x`:

```go
{{#include ../capstone/ssa/opt.go:simplify}}
```

A computation already made on **every** path to here need not be made again.
"Every path" is what the dominator tree records:

```go
{{#include ../capstone/ssa/opt.go:dominators}}
```

Other passes turn a branch whose way is known into a jump, join blocks, and drop
values nothing uses. A `store` is kept for its effect, and so is an unused
`secret`, or the next one taken would be the wrong one. An unused `load` is kept
too, unless its address is surely inside memory: outside it, the load stops the
run.

## Registers

The machine has 8 registers. First the program leaves SSA form: each value gets
a virtual register, and each phi becomes copies at the ends of the blocks before
it.

```go
{{#include ../capstone/ssa/code.go:lower}}
```

The copies of one edge happen at once, so they must be ordered with care, or
`a, b = b, a` would copy one value twice.

```go
{{#include ../capstone/ssa/code.go:sequence}}
```

Two values that are needed at the same time cannot share a register. That makes
a graph, and allocating registers is colouring it with 8 colours (Chaitin,
1982). A node with fewer than 8 neighbours can always be coloured, so it is set
aside and coloured last (Briggs, 1994):

```go
{{#include ../capstone/ssa/code.go:colour}}
```

Before that, the two sides of a copy are given one node where that cannot make
the colouring harder, and the copy disappears:

```go
{{#include ../capstone/ssa/code.go:coalesce}}
```

When 8 colours are not enough, a value is **spilled**: stored in memory after it
is computed and loaded before each use.

```go
{{#include ../capstone/ssa/code.go:spill}}
```

Last, the blocks are written one after another, leaving out copies from a
register to itself and jumps to what follows anyway:

```go
{{#include ../capstone/ssa/emit.go:assemble}}
```

## What it buys

`go run ./cmd/ssa`, in instructions, of which the machine takes 63:

| Program | Direct | By SSA | Values in memory |
|---|---|---|---|
| fibonacci | 11 | 10 | 0 |
| repeated work | out of registers | 5 | 0 |
| a test known to be false | 9 | 2 | 0 |
| ten variables | out of registers | 39 | 3 |

On a tight loop that was written well there is little to gain. The gains come
from programs that the direct compiler cannot fit at all.

## How it is checked

Random programs that are sure to stop are run four ways: the function in SSA
form is evaluated as built and after the passes, and the assembly is run on the
machine, as is the direct compiler's where it fits. All must agree. The test
requires that enough of the programs spill.

## What is left out

* Loops are not improved: nothing is moved out of them or unrolled.
* Loads are never shared, even with no store between.
* A spilled value is loaded before every use, without splitting its life.
* Spill slots are at the top of memory. A program that indexes an array far past
  its end could reach them, and behave unlike the direct compiler's code.
