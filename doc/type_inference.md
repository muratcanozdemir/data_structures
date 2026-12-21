# Capstone: types without annotations

In ML, Haskell and their descendants a program need declare no types, and is
checked all the same. `infer` does that for a small functional language, with
the method of Hindley (1969) and Milner (1978), and runs what passes.

## Run it

From `capstone/`:

```sh
go test -race ./infer
go run ./cmd/infer            # a demonstration
go run ./cmd/infer prog.ml    # your own program
```

```text
let rec map f xs = match xs with [] -> [] | h :: t -> f h :: map f t
let twice f x = f (f x)
;;
map (twice (fun n -> n * n)) [2, 3]
```

```text
map : ('a -> 'b) -> 'a list -> 'b list
twice : ('a -> 'a) -> 'a -> 'a
[16, 81] : int list
```

The language has integers, booleans, pairs, lists, functions, `if`, `match` on
a list, `let` and `let rec`.

## Unknowns and unification

The checker walks the program and gives everything it does not know a **type
variable**. Each construct then says which types must be equal: what is applied
must be a function from the argument's type, the branches of an `if` must agree.
**Unification** makes two types equal by giving variables values, and changes no
more than it must, so what comes out is the most general type there is.

```go
{{#include ../capstone/infer/types.go:unify}}
```

A variable may not be made equal to a type that contains it. `fun x -> x x`
would need one, and is refused.

## Let and generality

`let id x = x` can be used on an integer and, a line later, on a boolean. When a
`let` closes, variables that belong to nothing outside it are made **generic**,
and each use of the name gets fresh copies.

```go
{{#include ../capstone/infer/types.go:generalize}}
```

Which variables belong outside is found with **levels** (Rémy's method): each
variable records how many lets were open when it was made, and unifying it with
an older one makes it older.

```go
{{#include ../capstone/infer/check.go:infer}}
```

A function's argument is not generalized: in
`(fun id -> (id 1, id true)) (fun x -> x)` there is one `id`, with one type, and
the program is refused though it would run. That is the price of finding types
without being told them.

## The worst case

Checking is almost always fast, and can take time exponential in the program:

```text
let x0 = fun a -> a in let x1 = (x0, x0) in let x2 = (x1, x1) in ...
```

Each use of a generic name copies its variables, so `x60` has 2^60 of them.
`infer` counts what it copies and refuses a program past a limit. When the
parts are shared, as when `x0` is a function's argument, sixty such lets are
cheap, because types are kept as graphs and compared and copied as graphs.

## What the types promise

A program that passes never applies a number, adds a list or takes apart a
boolean when it runs: "well-typed programs cannot go wrong", in Milner's words.
It can still divide by zero or loop. The evaluator checks every value it uses,
so the promise can be tested: of 100,000 programs written at random, those that
pass are run, none may meet a value of the wrong kind, and each result must fit
the type that was found. The test also requires that some refused programs do go
wrong, so that the check is known to be able to fail. A fuzz test does the same
on arbitrary text.

## What is left out

* No types of your own (records, variants), so `match` is only for lists.
* No references or other effects. With them, generalization must be restricted.
* No type annotations, type classes or modules.
* `==` and `<` compare integers only.
* The evaluator walks the tree; it is there to show the types' promise, not to
  be fast.
