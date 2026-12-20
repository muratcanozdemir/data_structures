# Capstone: a build and workflow engine

> **Patterns:** [dependent steps](patterns.md#run-dependent-steps), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [caching](patterns.md#avoid-doing-the-same-work-twice), [backoff](patterns.md#retry-without-piling-on)<br>
> **Missing:** Saga, optional ([why](patterns.md#by-capstone))

Runs a graph of tasks, in parallel where it can, and does not repeat work whose
inputs have not changed.

## Architecture

| Piece | What it does here | Background |
|---|---|---|
| topological order | runs each task after what it needs, and rejects cycles | [Graph algorithms](graph.md) |
| `heap` | picks the ready task at the head of the longest chain | [Binary heap](heap.md) |
| `merkle` | fingerprints inputs, and finds which ones changed | [Merkle tree](merkle_tree.md) |
| `unionfind` | finds which tasks are connected, for fail-fast | [Union-find](union_find.md) |

## Run it

`capstone/workflow.json` checks the formatting of the Go module, vets it and
builds its commands. From `capstone/`:

```sh
go run ./cmd/workflow          # runs everything
go run ./cmd/workflow          # everything is now cached
go run ./cmd/workflow vet      # one target and what it needs
```

A task names its command, dependencies, inputs and outputs:

```json
{{#include ../capstone/workflow.json}}
```

## When can a task be skipped?

When the same task has already succeeded with the same command and the same
content in everything it reads. Timestamps play no part.

```go
{{#include ../capstone/workflow/cache.go:key}}
```

"Everything it reads" includes what its dependencies *produced*, not whether they
ran. Change only a comment and the compile step reruns, but if the binary comes
out identical, everything after it stays cached. Outputs are stored by content
hash, so a deleted file, or an earlier version of the inputs, is restored without
running anything.

## Scheduling

When there are more ready tasks than workers, the one with the most expected
time still ahead of it, itself plus the longest chain that depends on it, starts
first. Durations come from the last successful run.

## Failure and recovery

A result is recorded only after a task succeeds and its outputs are saved, each
file written atomically. Kill a run at any moment and the next one resumes with
what had not finished. A failed task can be retried (`"retries"`), after a
wait that [doubles each time](stream_processor.md#when-a-round-fails), from
about a tenth of a second to ten; it keeps its worker while it waits. What
depends on a task that fails for good is skipped. Other work continues, unless `-fail-fast` stops the rest of the
connected pipeline.

## Assumptions and choices

**What it assumes**

- A task reads only what it declares, and the same inputs give an equivalent result.
- Whoever wrote the workflow file is trusted to run commands.
- One run at a time uses a directory.

**Beyond the basic algorithm**

- Outputs are restored from the cache, so going back to an earlier version runs nothing.
- A run can be killed at any moment and resumed, with no half-written result taken as done.

**Choices made**

- **Content hashes, not timestamps**, decide what is up to date.
- **Longest remaining chain first**, using the durations of the last run.
- **Declared dependencies, not a sandbox** that would discover them: far simpler, and a forgotten input goes unnoticed.

## Limitations

- **A workflow file is a program.** Its commands run with your permissions, with
  no sandbox.
- A file a task reads without declaring it is invisible to the cache, and so are
  environment variables and tool versions.
- Outputs must be files. The cache is never cleaned up.
- One run at a time per directory, on Unix-like systems.

The source is in
[`capstone/workflow`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/workflow).
