# Capstone: parsers from grammars

A grammar says what the sentences of a language look like. A **parser
generator** turns it into a program that takes a sentence apart. `parsegen` does
it in two ways: the table of yacc, which is fast and particular about grammars,
and Earley's algorithm, which takes any.

## Run it

From `capstone/`:

```sh
go test -race ./parsegen
go run ./cmd/parsegen
go run ./cmd/parsegen grammar.y num + num
```

```text
%left + -
%left * /
E -> E + E | E - E | E * E | E / E | ( E ) | num ;
```

## LALR(1) tables

A bottom-up parser keeps a stack. It **shifts** the next token onto it, or, when
the top of the stack is the right side of a rule, **reduces** that to the rule's
left side. The only difficulty is knowing which. The answer can be computed in
advance, as a table by state and next token:

```go
{{#include ../capstone/parsegen/lalr.go:parse}}
```

A state is the set of places the parser may be in the rules. The states are
found by following each token and nonterminal from the start. What remains is
to know when to reduce: only if the next token is one that can **follow** the
rule *in this state*. First, which symbols can be empty and what each can begin
with:

```go
{{#include ../capstone/parsegen/grammar.go:first}}
```

Adding to a state the rules that may start there carries lookaheads with them:

```go
{{#include ../capstone/parsegen/lalr.go:closure}}
```

and the lookaheads are passed from state to state until none grows:

```go
{{#include ../capstone/parsegen/lalr.go:lookaheads}}
```

## Conflicts

Where the table would need two entries, the grammar is not LALR(1). It may be
ambiguous, as `if a if b x else y` is, or merely need more than one token of
foresight. Precedence declarations settle the usual cases, of operators. As in
yacc, a rule has the precedence of its last terminal, or of the one `%prec`
names:

```go
{{#include ../capstone/parsegen/lalr.go:conflicts}}
```

## Earley

Earley's algorithm (1970) needs no table and no conflict-free grammar. For each
place in the input it keeps every rule that could be in progress there:

```go
{{#include ../capstone/parsegen/earley.go:earley}}
```

The result holds all the parses at once. Counting them shows ambiguity
directly: `num + num + num + num + num` has 14 parses under `E -> E + E | num`.
A grammar such as `A -> A | a` gives infinitely many, so the count stops at
1000.

```go
{{#include ../capstone/parsegen/earley.go:count}}
```

## How it is checked

For 3000 random grammars, every string of up to five tokens is put to both
parsers and compared with the language itself, found by applying the rules until
nothing new appears. Earley must agree for every grammar. The table must agree
for every grammar without conflicts, and such a grammar must give one parse for
each string. Textbook grammars check the line between SLR, LALR and LR(1).

## What is left out

* Tables are used in memory. No code is generated, and no lexer.
* No canonical LR(1) or GLR, and no error recovery: parsing stops at the first
  error.
* Lookaheads are found by repeated passes, not by DeRemer and Pennello's faster
  method.
* `%prec` and associativity settle shift/reduce conflicts only, as in yacc.
