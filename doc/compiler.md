# Capstone: a compiler for the provable machine

> **Patterns:** [verifiable computation](patterns.md#check-a-result-without-redoing-the-work)

The [provable VM](zkvm.md) runs assembly: eight registers, `jz` and a label.
Nobody wants to write a proof statement that way. `zkc` is a small typed
language that compiles to that assembly, so a program written in it can be run,
proved, and verified.

```text
 fib.zk ──lex, parse──▶ tree ──check types──▶ registers, jumps ──▶ fib.asm ──▶ zkvm
```

## Run it

From `capstone/`:

```sh
go run ./cmd/zkvm run -program zkc/programs/fib.zk -in 20
go run ./cmd/zkvm prove -program zkc/programs/factor.zk -in 2021027 -secret 1009,2003
go run ./cmd/zkvm verify -program zkc/programs/factor.zk
```

A program ending in `.zk` is compiled first; anything else is assembly as before.

## The language

```text
input n
let a = 0
let b = 1
while n != 0 {
	let t = a + b
	a = b
	b = t
	n = n - 1
}
output a
```

- **Types:** `u32` and `bool`, checked before any code is made. `1 + true` and
  `if n { … }` are errors with a line number. Comparisons give `bool`; `&&`, `||`
  and `!` take it.
- **Arrays** of `u32`, with a size fixed at the declaration: `let v: [16]u32`.
  They live in the machine's memory, and start as zeros.
- **`input a, b`** names the registers the machine starts with. **`secret()`**
  reads the next number only the prover knows. **`output x, y`** must be the last
  statement, and says what the claim shows. A `bool` comes out as 0 or 1.
- `if` / `else if` / `else`, `while`, and blocks that give back their variables.
- Arithmetic wraps modulo 2³², as the machine's does. There is no division.

`&&` and `||` do not skip their right side: the machine has no cheap way to,
and a proof of a program that sometimes skips a load is a proof about a different
program. So guard a risky index with a nested `if`, as `median.zk` does with
its `moving` flag, not with `&&`.

## What the machine forces

There is no stack and no call, so there are no functions. Each choice below
follows from what the machine has.

**Registers.** Variables take registers in the order they are declared; inputs
first, because the machine puts them there. The rest of the eight are
temporaries for the expression being computed. A block that ends gives its
registers back. When a program needs a ninth, that is a compile error, not a
spill: a spill costs instructions, and the budget is tight.

**Instructions.** The machine takes 63 and a halt, because the trace has a column
for each. So the code generator spends where it can save:

- A condition does not become a 0 or 1 just to be tested. `cond` returns the
  register and whether it is *inverted*: `a <= b` is `lt` of `b` and `a`,
  tested with `jnz` instead of `jz`. `n != 0` is just `n`.
- The left side of an operation is computed straight into the result register
  when nothing else reads it, so a chain of `&&` does not need a
  register for each link.
- Arithmetic on two numbers is done by the compiler. Outputs that are already in
  the right register are not moved; the others are computed above every variable
  and moved down in order, so no move overwrites a value a later one needs.

The examples come out within a few instructions of what was written by
hand for `zkvm/programs`: `fib` takes 11 instructions to 10, `factor` 17 to 14.
`median` (insertion sort in memory, outputting the smallest, middle and largest
of up to 16 secret numbers) takes 52 of the 63.

## Checking it

- **Differential.** `TestRandomExpressions` makes 400 expressions of three inputs
  at random, with every operator and with constants at the edges of the range,
  puts each inside a loop and an `if`, and compares the machine's answer with
  Go's on five inputs. Expressions too deep for eight registers are skipped, and
  the test fails if fewer than half fit.
- **Programs.** `fib` against Go for 60 values, `factor` with the cases the
  assembly has, `median` against `slices.Sorted` for every count from 1 to 16,
  and gcd, Collatz, nested `else if`, scopes, two arrays, wrapping, and outputs
  in every order.
- **Errors.** Programs that must be refused, each for the stated
  reason.
- **Proofs.** The compiled `fib` and `factor` are proved and verified, and a
  changed output is refused.

## Assumptions and choices

**What it assumes**

- The [virtual machine](zkvm.md) and its assembler are right: the proof is about the compiled program, not the source.
- Programs are tiny.

**Beyond the basic algorithm**

- Types are checked before any code is made.
- What it compiles can be run, proved and verified, and random expressions are compared with Go.

**Choices made**

- **No spilling and no functions:** running out of registers is a compile error.
- **`&&` and `||` evaluate both sides**, so that every path through them is the same program.
- **Assembly as output**, so that the machine and its proof stay unchanged.

## Limitations

An index is checked at compile time when it is a number, and not at run time. A
store past the end of one array lands in the next. The machine refuses only an
address beyond its 65,536 words. Variables are `u32` and `bool`, never arrays
of `bool`; there are no functions, no strings, and no signed numbers.

The source is in
[`capstone/zkc`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/zkc).
