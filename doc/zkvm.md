# Capstone: a provable virtual machine

> **Patterns:** [verifiable computation](patterns.md#check-a-result-without-redoing-the-work)

A small computer that can show it ran a program correctly. The proof is a
[STARK](stark.md): checking it takes a fraction of a second, without running the
program, and tells nothing of what happened inside.

The [ledger](ledger.md) wrote its own rules as constraints, for one job. Here
the rules are those of a processor, once, and any program can be proved.

```text
 program.asm ──assemble──▶ program ──run, keeping every step──▶ trace
                              │                                   │
                              ▼                                   ▼
          verifier:  program + claim + proof  ◀──────────────  prover
```

A **claim** says: this program, started with these inputs, halted with these
outputs, after at most so many steps, *for some secrets*. The prover knows the
secrets. The verifier never learns them.

## Run it

From `capstone/`, to show that you know two factors of 2021027:

```sh
go run ./cmd/zkvm prove -program zkvm/programs/factor.asm -in 2021027 -secret 1009,2003
go run ./cmd/zkvm verify -program zkvm/programs/factor.asm
```

`sort.asm` sorts secret numbers in memory and outputs only the smallest, the
middle and the largest. `fib.asm` computes a Fibonacci number.

## The machine

Eight registers of 32 bits, 65,536 words of memory, and these instructions:

```go
{{#include ../capstone/zkvm/program.go:isa}}
```

A program outputs `r0`, or as many registers as it declares with `outputs n`.
Everything else it leaves behind stays with the prover.

## The trace

One row for each step. The program has at most 64 instructions, and each has its
own column, which is 1 on the rows where the machine is at it:

```go
{{#include ../capstone/zkvm/circuit.go:layout}}
```

A [constraint](stark.md) sees one row and the next. Exactly one instruction
column is set on each row, so a sum over the instructions of *column × rule*
applies the right rule, and picks the right operands. No rule multiplies more
than three values, which keeps the proof small:

```go
{{#include ../capstone/zkvm/circuit.go:constraints}}
```

Field arithmetic is modulo a 64-bit prime, and the machine's is modulo 2³².
The gap between them is where soundness is lost, if anywhere:

- every result is rebuilt from 32 bits, so no register can hold more;
- a sum is *result + carry × 2³²*, and only one pair satisfies that;
- a product is *low + high × 2³²*, but 2 × 2 is also, modulo the prime,
  *5 + (2³² − 1) × 2³²*. A further rule forbids a high half of all ones, which no
  true product has.

## Memory

A row cannot look back a thousand rows to see what was stored there. So the
trace holds every access twice: as it happened, and sorted by address and then
time. In the sorted list, what a read must return is on the row just before it.
That is easy to check, if the two lists really hold the same accesses.

Comparing them takes a random number that the prover did not know when it wrote
the trace, so the proof has a [second round](stark.md#a-second-round). Each
access becomes one number, and the running product of *(γ − made) / (γ −
sorted)* ends at 1 if the lists are the same, in any order, and otherwise almost
never:

```go
{{#include ../capstone/zkvm/circuit.go:permutation}}
```

## The statement

The boundary fixes the start and the outputs. The program is in the constraints,
so its hash is in the name that the proof is bound to:

```go
{{#include ../capstone/zkvm/circuit.go:air}}
```

## What it costs

Measured on one machine, at 81 bits of [soundness](stark.md):

| Run | Steps | Proving | Memory | Proof | Verifying |
|---|---|---|---|---|---|
| factors | 64 | 1.5 s | 50 MB | 1.9 MB | 20 ms |
| Fibonacci of 600 | 4,096 | 16 s | 730 MB | 2.4 MB | 50 ms |
| sorting 40 numbers | 8,192 | 41 s | 1.8 GB | 2.6 MB | 100 ms |

Running any of these takes microseconds. Proving costs about four milliseconds a
step here, and that ratio is why real systems are far more elaborate.

## How it is tested

Each program is run and checked against Go, random programs are checked against
the rules, and secrets are shown not to appear in the claim.

An honest run passing shows little: rules that allow anything also pass it. So
there is a **forgery** for every rule, a prover that gets one thing wrong and
everything else right, and the test is that it fails. Each of the 42 rules and
boundaries was then deleted in turn, to see that some forgery gets through
without it.

The first set of tests caught the deletion of only 13 rules out of 41. Most
forgeries broke two rules at once, so either could go. That exercise also found
a real hole: the first row fixed the first instruction's column and left the
others free, so a prover could run two instructions at once there. It also found
four rules that other rules already implied, and they are gone.

## Assumptions and choices

**What it assumes**

- The [STARK](stark.md) is sound.
- Prover and verifier assemble the same program with the same rules.
- Programs are tiny and runs are short.

**Beyond the basic algorithm**

- Any program for the machine can be proved, with memory, and not one fixed computation.
- Every rule has a forgery that gets through if the rule is deleted.

**Choices made**

- **Its own small instruction set** rather than RISC-V, so that the whole circuit can be read.
- **One column per instruction**, which is simple and limits a program to 64.
- **Memory checked by sorting the accesses**, using the STARK's second round.

## Limitations

- **A study implementation**, on a STARK that has not been reviewed.
- Programs of 64 instructions, runs of 8,192 steps. Each instruction costs a
  column, so large programs would need the program to be a table that rows look
  up, which needs another argument of the memory kind.
- No division, shifts or bit operations.
- The claim shows the number of steps, rounded up to a power of two. It can
  depend on the secrets.
- A run that faults, or does not halt in time, cannot be proved at all.
- The verifier assembles the program itself, and must use the same rules.

The source is in
[`capstone/zkvm`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/zkvm).
