# Capstone: a build and workflow engine

> **Patterns:** [dependent steps](patterns.md#run-dependent-steps), [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), [caching](patterns.md#avoid-doing-the-same-work-twice), [backoff](patterns.md#retry-without-piling-on), [saga](patterns.md#undo-what-a-failure-leaves-behind)

Runs a graph of tasks, in parallel where it can, and does not repeat work whose
inputs have not changed. When a pipeline fails, it undoes the steps that say how.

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

## Undoing a failed pipeline

Skipping what depends on a failure is enough while tasks only write files here.
A task that changes something outside, such as a deployment, can leave it half
changed. Such a task can say how to take its work back, with `"undo"`. This is
a saga: a series of steps, each with a compensating one.

`capstone/deploy/workflow.json` pretends to deploy `version.txt` with local
files:

```json
{{#include ../capstone/deploy/workflow.json}}
```

```sh
go run ./cmd/workflow -f deploy/workflow.json    # v1 goes live
echo 'v2 broken' > deploy/version.txt
go run ./cmd/workflow -f deploy/workflow.json    # verify fails, v1 is live again
```

- **What a saga is:** the tasks connected to each other. It lasts until all of
  them have succeeded, however many runs that takes.
- **What is undone:** every step with an `undo` that started in that saga,
  including the one that failed, last first. A pipeline that succeeded before is
  finished and left alone, and so are unrelated ones.
- **A stopped or killed run has not failed.** The next run carries on, and if a
  task then fails, the steps of the earlier run are undone too.
- **A crash while undoing** is finished by the next run before anything else.
- **A failing `undo`** is retried like the task. After that it stays for the
  next run, and so does everything it depends on, since undoing that would leave
  it standing on nothing. The pipeline does not run until it is undone.
- **Caching:** only the last result of such a task counts, because a later run
  replaced what an earlier one did outside. Going back from `v2` to `v1` deploys
  again. An undone task runs again.

Before a task with an `undo` starts, its command is written to a journal in
`.workflow/`, so it can still be undone after a crash, or after the task has
been edited out of the file.

An `undo` must therefore be safe when its task did nothing or only part of its
work, and safe to run twice. Unlike [two-phase
commit](distributed_sql.md), nothing is locked: others can see a step before it
is undone.

## Assumptions and choices

**What it assumes**

- A task reads only what it declares, and the same inputs give an equivalent result.
- Whoever wrote the workflow file is trusted to run commands.
- One run at a time uses a directory.
- An `undo` command takes back its task, even a half-done one, and can be repeated.

**Beyond the basic algorithm**

- Outputs are restored from the cache, so going back to an earlier version runs nothing.
- A run can be killed at any moment and resumed, with no half-written result taken as done.

**Choices made**

- **Content hashes, not timestamps**, decide what is up to date.
- **Longest remaining chain first**, using the durations of the last run.
- **Undo commands, not locks**, for effects outside: nothing waits, and others may see a step that is later undone.
- **Declared dependencies, not a sandbox** that would discover them: far simpler, and a forgotten input goes unnoticed.

## Limitations

- **A workflow file is a program.** Its commands run with your permissions, with
  no sandbox.
- A file a task reads without declaring it is invisible to the cache, and so are
  environment variables and tool versions.
- Outputs must be files. The cache is never cleaned up of old results, only of
  files a crash left half written, and deleting it forgets what was still to be
  undone.
- Asking for only some targets finishes the saga for those, if they succeed.
- One run at a time per directory, on Unix-like systems.

The source is in
[`capstone/workflow`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/workflow).
