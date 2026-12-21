# Capstone: incremental dataflow

A query over data that changes can be run again after each change. That costs as
much as the data is big, however small the change. `dataflow` keeps the answer
up to date instead, doing work for what changed. It is the idea behind
materialized views, and behind DBSP (Budiu and others, 2023) and differential
dataflow (McSherry and others, 2013).

## Run it

From `capstone/`:

```sh
go test -race ./dataflow
go run ./cmd/dataflow
```

```go
g := dataflow.New()
words := dataflow.Input[string](g)
long := dataflow.Output(dataflow.Filter(words.Stream, func(w string) bool { return len(w) > 3 }))

words.Insert("streams")
words.Insert("of")
g.Step()
words.Delete("streams")
g.Step()
fmt.Println(long.All(), long.Changed()) // map[] map[streams:-1]
```

## Changes

A collection is a set of records, each with a count. So is a change to it: +1
for a record added, -1 for one taken away, and a change added to a collection
gives the next collection. An operator takes the change of its inputs and gives
the change of its output.

For some operators nothing needs remembering. Mapping or filtering a change
gives the change of the mapping or filtering:

```go
{{#include ../capstone/dataflow/operators.go:linear}}
```

## Join

A join must remember both sides, since a new record on one matches old records
on the other. The change of A ⋈ B is (ΔA ⋈ B) + (A ⋈ ΔB) + (ΔA ⋈ ΔB), with A
and B as they were. Matching in two halves, and updating one side between them,
covers all three terms.

```go
{{#include ../capstone/dataflow/operators.go:join}}
```

## Aggregates

A sum can be updated by adding the change, but a maximum cannot when the
maximum is taken away. `Reduce` keeps the values of each key and computes again
only the keys that changed, retracting the old result.

```go
{{#include ../capstone/dataflow/operators.go:reduce}}
```

## Fixed points

Which nodes can be reached from a start? The answer is a loop: add the
neighbours of what is reached until nothing is new. Under additions that is easy
to keep up. Under removals it is not. A node on a cycle has an edge from another
node on the cycle even after the cycle is cut off from the start, so counting
the reasons for each record keeps it for ever.

`Iterate` unrolls the loop. It has one copy of the body for each round, the
first fed the empty set, each next one fed what the last gave. Every copy is
ordinary incremental operators, so each is correct under removals, and so is the
whole. When the last round gives out something other than what it took in,
another round is added.

```go
{{#include ../capstone/dataflow/iterate.go:iterate}}
```

## What it costs

`go run ./cmd/dataflow` counts the records that operators take in. For sales
counted by region, over a join:

| Shops | From nothing | One sale more | One shop moves |
|---|---|---|---|
| 100 | 1900 | 9 | 23 |
| 1000 | 13600 | 9 | 26 |
| 10000 | 130600 | 9 | 26 |

The work follows the change, not the data. For the nodes reached in a ring of
200 with 100 shortcuts:

| Change | Records |
|---|---|
| from nothing | 28353 |
| one shortcut more | 727 |
| ring cut after node 198 | 901 |
| ring cut after node 0 | 20135 |

A change that moves few distances is cheap. Cutting the ring at its start
changes how almost every node is reached, in almost every round, and costs
nearly as much as starting over.

## How it is checked

After every step of random histories of additions and removals, the reached set
must equal what a plain search finds, and the changes reported must add up to
it. A join with an aggregate is compared with working it out from scratch in the
same way. One test cuts a cycle off, one requires that a change costs the same
with 10 shops as with 1000.

## What is left out

* The state of a fixed point is one copy for each round: rounds times the size
  of the result. Differential dataflow stores only the differences between
  rounds, which is what makes long loops practical.
* One goroutine, in memory. Nothing is partitioned or saved.
* A loop inside a loop works but is not tuned.
* No query language: a query is Go code that builds the graph.
