# Capstone: a bytecode virtual machine

The evaluator of [type inference](type_inference.md) walks the program's tree,
and looks each name up by comparing it with every name in reach. Most language
implementations first turn the program into **bytecode**: simple instructions in
a flat array, with every name already resolved to a place. `vm` is such a
machine, and `infer.Program.Compile` the compiler to it.

## Run it

From `capstone/`:

```sh
go test -race ./vm ./infer
go run ./cmd/vm             # compare with walking the tree
go run ./cmd/vm prog.ml     # list the bytecode and run it
```

## A stack machine

Each instruction takes its operands from a stack and leaves its result there.
`let f x = x * x + 1 ;; f 3` compiles `f` to:

```text
local 0      the argument
local 0
mul
const 1
add
return
```

```go
{{#include ../capstone/vm/machine.go:run}}
```

A **frame** records where a call's values begin and which instruction is next.
The frames are the machine's own, so recursion 100,000 deep is a longer slice
and not a crashed process.

## Where names are

At compile time the place of every name is known: a slot of the frame, a value
held by the closure, or the closure itself, for a recursive call.

```go
{{#include ../capstone/infer/compile.go:scope}}
```

## Closures

A function may use names from around it, and outlive the place where they were.
So making a function makes an object that holds the code and **the values it
uses**, and no others:

```go
{{#include ../capstone/infer/compile.go:function}}
```

## Tail calls

When a call is the last thing a function does, the caller's frame will never be
looked at again, and the callee can have it. A loop written as recursion then
runs in constant space. The compiler passes down whether an expression is in
that position:

```go
{{#include ../capstone/infer/compile.go:expression}}
```

## What it buys

`go run ./cmd/vm`, on one machine. Times vary; the ratios are what to read:

| Program | Walking the tree | Bytecode |
|---|---|---|
| fib 24 | 38 ms | 6.7 ms |
| lists: map and sum, 200 times | 138 ms | 45 ms |
| a loop of 9000 tail calls | gives up: too deep | 0.8 ms |
| recursion 100,000 deep | gives up: too deep | 25 ms |

The types are gone by the time the code runs. A number, `false` and the empty
list are the same to the machine, which is safe only because
[inference](type_inference.md) has already shown that the program never confuses
them.

## How it is checked

Thousands of random well-typed programs are run by the tree walker and as
bytecode, and must give the same value or the same failure. Separate tests
require that a million tail calls stay three frames deep, and that code no
compiler would write ends in an error, not a crash.

## What is left out

* No just-in-time compilation to machine code.
* No instructions that do the work of several, and no register machine.
* Memory is Go's: the machine has no collector of its own.
* A chain of calls such as `f a b` makes a closure for each argument but the
  last, where a real implementation would pass them together.
