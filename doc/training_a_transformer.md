# Capstone: training a transformer

The [search engine](search.md)'s search by meaning runs a model that others trained.
`autograd` is the other half: it starts from random numbers and trains a small
transformer of the GPT family, with no libraries.

## Run it

From `capstone/`:

```sh
go test -race ./autograd
go run ./cmd/autograd                          # learn to reverse strings
go run ./cmd/autograd -file ../README.md -steps 1500
```

## Gradients for free

Training needs to know, for every one of thousands of numbers, how the error
changes when that number does. **Reverse-mode automatic differentiation** gets
all of them for about the price of computing the error once. Each operation
records how to pass a gradient back to its operands, and the record is then
played backwards:

```go
{{#include ../capstone/autograd/tensor.go:tape}}
```

For a matrix product:

```go
{{#include ../capstone/autograd/tensor.go:matmul}}
```

A dozen operations are enough for a transformer.

## Attention

Each position makes a query, a key and a value. It takes in the values of
earlier positions, weighted by how well their keys match its query. Later ones
are shut out, or predicting the next token would be copying it:

```go
{{#include ../capstone/autograd/tensor.go:attention}}
```

```go
{{#include ../capstone/autograd/model.go:transformer}}
```

## Learning

The model gives a score to every token that might come next. The **loss** is the
negative logarithm of the probability it gave to the one that did:

```go
{{#include ../capstone/autograd/tensor.go:loss}}
```

Each step computes the loss of a few examples and its gradient, and moves every
parameter a little the other way:

```go
{{#include ../capstone/autograd/model.go:train}}
```

## What attention is for

Asked to reverse five letters, the model must write first the letter it read
last. With attention it has it within 100 steps:

```text
with attention:     200 of 200 new strings reversed
without attention:  0 of 200
```

Without, each position sees only its own token and place, and nothing it could
learn would help: the loss stays at about `ln 8`, a guess among eight letters.

## How it is checked

Every operation's gradient, and the whole model's, is compared with what moving
each number a little actually does. A position's output must not change when
later tokens do. The reversal above is a test, with and without attention.

## What is left out

* One sequence at a time, on one processor, in `float64`. No batches in the
  arithmetic, no GPU. This is thousands of times slower than it could be.
* The tape keeps every intermediate matrix until the step is over.
* No dropout, weight decay, gradient clipping or learning-rate schedule.
* Tokens are characters. Weights cannot be saved.
