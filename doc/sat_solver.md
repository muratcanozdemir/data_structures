# Capstone: SAT solver

> **Patterns:** none from [the list](patterns.md)

Given a formula of variables joined by *and*, *or* and *not*, is there a way to
set each variable true or false that makes it true? This is the satisfiability
problem (SAT), and no known algorithm solves every instance quickly. Yet
solvers settle formulas with millions of clauses, because the formulas that
people write have structure, and a modern solver finds it. Sudoku, scheduling,
hardware verification and the planning of software installs are all solved by
turning them into SAT.

`sat` is a **conflict-driven clause-learning** (CDCL) solver, built as
MiniSat is. Its two guarantees are both checkable. A model can be tried against
every clause. A claim that no model exists comes with a **proof**, which a
checker that shares no code with the solver replays.

## Run it

From `capstone/`:

```sh
go test -race ./sat
go run ./cmd/sat -check formula.cnf     # the answer, verified before it is printed
```

`cmd/sat` reads the DIMACS format that solver competitions use, and answers in
theirs: `s SATISFIABLE` and the model on `v` lines, or `s UNSATISFIABLE`.

```go
s := sat.New()
s.AddClause(1, 2)   // a or b
s.AddClause(-1, 3)  // not a, or c
s.Solve()           // Sat
s.Solve(-2, -3)     // Unsat: assuming neither b nor c
s.Core()            // the assumptions that failed together
```

A variable is a positive integer and its negation is the same integer made
negative. A clause lists literals, at least one of which must hold.

## Search, with a memory

A plain search, DPLL, guesses a variable, **propagates** what the guess forces,
and on a contradiction takes back the last guess and tries the other value. It
forgets why it failed, so it fails the same way in a hundred other branches.
CDCL keeps the reason.

1. **Decide.** Pick an unassigned variable and a value. Variables that took part
   in recent conflicts come first (VSIDS: each conflict raises the score of the
   variables involved, and all scores decay, so that old news fades). A variable
   is given the value it last had, since the part of the formula it belonged to
   was probably nearly solved.
2. **Propagate.** A clause with every literal but one false forces the last one.
   Repeat until nothing is forced or some clause is false.
3. **Analyze** a false clause: this is the learning.
4. **Backjump** to the level where the new clause forces something, which may be
   far below the last guess, and continue.

### Propagation with two watches

Propagation is where nearly all the time goes. Looking through every clause at
each assignment would be hopeless. But a clause cannot become unit or false
until all but one literal is false, so it is enough to **watch two literals
that are not false**. When one of them turns false, the clause looks for another
to watch; only if there is none is it unit or false. Assignments are undone by
truncating the trail, and the watches need no repair, since a watch on an
unassigned literal is always valid.

Each watch also holds a *blocker*, another literal of the clause. If it is true
the clause is satisfied and its memory need not even be touched.

```go
{{#include ../capstone/sat/sat.go:propagate}}
```

### Learning a clause

Suppose guesses led to a clause that is false. The literals of the current level
that were implied have reasons, themselves clauses. **Resolving** the false
clause with the reason for the latest implied literal replaces that literal with
what implied it. Repeat, latest first, until only one literal from the current
level remains: the **first unique implication point**, a single choice through
which everything at this level passed. What is left says, in terms of earlier
guesses and that one literal, "this cannot be", and it is implied by the
formula whatever the guesses were.

The clause is then **minimized**: a literal is dropped if the others already
imply it, found by following reasons until every path ends in the clause or at
level 0.

The solver jumps back to the second highest level in the clause. There the
clause has one false literal fewer than it needs, and so it forces the last
one, which was not forced before.

```go
{{#include ../capstone/sat/sat.go:analyze}}
```

### Restarts and forgetting

```go
{{#include ../capstone/sat/sat.go:search}}
```

- **Restarts** drop all guesses, keeping what was learned, following the Luby
  sequence (1 1 2 1 1 2 4 …) times 100 conflicts. A solver that is stuck in a
  bad region of the search gets out of it, and a run that was about to finish is
  seldom cut.
- **Reduction.** Every conflict adds a clause, and a thousand clauses slow
  propagation. When too many are kept, the half that has done least goes:
  those with a high **literal block distance** (the number of decision levels
  among its literals; a low number means the clause ties few independent
  choices together and is likely to be useful again), then those least often
  used in analysis. Clauses of two literals, of block distance two or less,
  and those that are now the reason for an assignment, stay.

## Assumptions

`Solve(assumptions...)` asks whether the formula holds *when these literals do*.
They are decided first, as the lowest levels, and drop away afterwards, so one
solver answers many questions and what it learned in one helps with the next.
If the answer is no, `Core` reports which assumptions are to blame: it follows
the reasons back from the failed assumption to the decisions behind it. This is
how a solver finds why a configuration is impossible, or counts solutions:
the queens test adds, after each model, a clause forbidding it, and asks again.

## Proofs

A model is easy to trust. "Unsatisfiable" is not: a solver that is wrong about
it says so with the same confidence. So `Proof` returns every clause the solver
learned, in order, ending with the empty clause, and `CheckProof` replays them.
A clause follows if assuming all its literals false makes **unit propagation
alone**, with no search at all, reach a contradiction (reverse unit propagation,
the basis of the DRUP and DRAT formats). Each learned clause satisfies this by
construction: it was found by resolving clauses that were already present.
The checker is about a hundred lines with no watches and no heuristics. It is the part to
read when asking whether to trust the solver.

## What the tests show

- 600 random formulas of four to twelve variables at the threshold of 4.3
  clauses per variable, where about half are satisfiable, are compared with
  trying every assignment. Every model is checked against every clause, and every
  refutation is replayed.
- Pigeonhole formulas, "n+1 pigeons in n holes", are hard for every resolution
  proof system, and are refuted with proofs that replay. Larger random formulas
  are run with the limit on kept clauses set low, so that reduction and
  restarts happen; the test fails if they do not.
- Sudoku has a unique answer. Six, five and four queens have 4, 10 and 2
  solutions as the counting loop shows, with the proof of the last, empty
  answer checked.
- A core is checked to be made of assumed literals, and to fail on a fresh
  solver by itself.
- The proof checker is given wrong proofs: a missing last step, a unit that does
  not follow, and each step in turn cut to one literal. A deliberate bug in the
  solver, dropping a literal from every learned clause, is caught by several of them.
- A fuzz target builds a formula from any bytes and compares with brute force.

## Assumptions and choices

**What it assumes**

- One goroutine at a time uses a solver.
- Formulas fit in memory. Literals are `int32`.

**Beyond the basic algorithm**

- The conflict limit and the `Unknown` result, for callers that cannot wait.
- Metrics: conflicts, decisions, restarts and each answer
  (see [telemetry](telemetry.md)).

**Choices made**

- **MiniSat's design, not a newer one.** No inprocessing, no variable
  elimination, no clause vivification, no bounded model checking tricks. It
  settles a 250-variable random formula in about a second, and 7 holes' worth
  of pigeons, with the proof replayed, in about three.
- **The shared heap, lazily.** It cannot raise a priority, so a variable is
  pushed again each time it is unassigned, and an entry whose score has since
  changed is skipped when popped. The heap is rebuilt when it fills with stale
  entries.
- **Proofs without deletion.** DRAT also lists the clauses that were forgotten,
  which makes checking faster. Here the checker keeps every clause, which is
  simpler and slower.
- **Proofs for plain unsatisfiability only.** With assumptions, the learned
  clauses are still implied by the formula, but there is no final step to
  replay. Use the core.

## Limitations

There is no satisfiability modulo theories layer: nothing here knows that
`x + 1 > x`, or arrays, or bit vectors, though that is what a SAT solver is most
often used to build. There is no preprocessing, no parallel portfolio and no
DRAT checker that is itself verified, so the proof checker is small but not
proved. A solver this size is slow on industrial instances of a million
clauses.

The source is in
[`capstone/sat`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/sat).
