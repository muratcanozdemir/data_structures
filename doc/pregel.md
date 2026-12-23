# Capstone: graph processing in supersteps

A graph too big for one machine is hard to program against: following an edge
may mean asking another machine, and waiting. Pregel (Malewicz and others, 2010)
turns the program inside out. It is written for **one vertex**, which only reads
messages and sends them, and the system moves the messages in bulk. `pregel`
builds that, with goroutines as the workers.

## Run it

From `capstone/`:

```sh
go test -race ./pregel
go run ./cmd/pregel
```

```go
program, cfg := pregel.ShortestPaths(0)
cfg.Workers, cfg.CheckpointEvery = 8, 4
graph := []pregel.Vertex[float64]{
	{ID: 0, Edges: []pregel.Edge{{To: 1, Weight: 2}}},
	{ID: 1},
}
result, stats, err := pregel.Run(graph, program, cfg)
```

## Supersteps

The run is a series of **supersteps**. In each, every vertex that is awake reads
the messages sent to it in the step before, changes its value, and sends
messages that arrive in the next. No worker starts a step until all have
finished the last. So a program has no races and no order among vertices to
think about.

A vertex with nothing to do **votes to halt**, and a message wakes it. The run
ends when all sleep and nothing is on its way.

```go
{{#include ../capstone/pregel/pregel.go:run}}
```

Shortest paths is then a few lines. A vertex that hears of a shorter way to it
tells its neighbours:

```go
{{#include ../capstone/pregel/algorithms.go:shortest}}
```

PageRank is the same shape, with every vertex busy in every step. An
**aggregator** adds up a number from all vertices, which each can read in the
next step: here, the rank stranded on vertices with no edges out, and how much
the ranks still move.

```go
{{#include ../capstone/pregel/algorithms.go:pagerank}}
```

## Combiners

Vertex *v* belongs to worker *v* mod the number of workers. If two messages for
one vertex can be made into one, by adding them or keeping the smaller, a worker
can do that before sending, and fewer cross the network.

```go
{{#include ../capstone/pregel/pregel.go:send}}
```

## Losing a worker

Every few steps each worker writes a checkpoint: its vertices, which are asleep,
and the messages waiting for them. When one worker is lost, **all** go back to
the last checkpoint, because the others have moved past it. The run is
deterministic, so it arrives at the same answer, to the last bit. A crash of the
whole run can leave part of a checkpoint behind, which the next run removes.

```go
{{#include ../capstone/pregel/pregel.go:checkpoint}}
```

## What it costs

`go run ./cmd/pregel`, on 10,000 vertices with about 8 edges each:

| With 4 workers | Supersteps | Messages sent | Delivered |
|---|---|---|---|
| PageRank | 22 | 1680000 | 724332 |
| shortest paths | 21 | 283799 | 184837 |
| components | 9 | 391284 | 187714 |

PageRank's messages that cross between workers:

| Workers | Combined | Not combined |
|---|---|---|
| 2 | 206115 | 840672 |
| 8 | 929061 | 1469790 |
| 32 | 1438920 | 1625736 |

Combining is done by each sender, so the more workers there are, the fewer
messages for one vertex any one of them holds, and the less it saves.

A worker lost at superstep 9, on a run of 22:

| A checkpoint every | Supersteps run | Checkpoints written |
|---|---|---|
| 1 step | 22 | 22 |
| 4 steps | 23 | 6 |
| 16 steps | 31 | 2 |

## How it is checked

Shortest paths and components on random graphs must equal what slow, plain
algorithms give, with from 1 to 100 workers, with combining and without.
PageRank must agree with power iteration. Runs that lose workers must give
exactly the same values as a run that loses none.

## What is left out

* Workers are goroutines in one process; no messages cross a network, and the
  engine that drives them cannot fail.
* The graph is split by vertex number, not so as to keep neighbours together.
* The program cannot add or remove vertices or edges.
* A loss rolls every worker back. Pregel's paper also sketches recovering only
  the lost one, from logs of what was sent.
