# Capstone: lock-free structures

> **Patterns:** none from [the list](patterns.md)

A lock makes a promise to the goroutines that wait for it: the one that holds
it will finish. A goroutine that is descheduled, or stopped by a bug, breaks the
promise for everyone. A **lock-free** structure makes a weaker one that cannot
be broken this way: whenever goroutines are running, at least one of them
finishes its operation. Each operation changes shared memory only with
compare-and-swap (CAS), which writes a new value only if the old one is still
there, and tries again if it lost.

`lockfree` has three structures: a [stack](#a-stack-and-the-aba-problem), a
[queue](#a-queue-that-helps) and a [sorted map](#a-sorted-map-with-deletion-marks).

## Run it

From `capstone/`:

```sh
go test -race ./lockfree
go test ./lockfree -run 'ABA' -v     # the stack with and without hazard pointers
```

## A stack and the ABA problem

Treiber's stack is a list and a pointer to its top. Push points a new node at
the top and swaps the top pointer; pop swaps it for the node's next. Both loop
until the swap wins.

Pop has a flaw, which a language with manual memory shows at once. A goroutine
B reads the top, node 1, and its next, node 2, and is descheduled. Meanwhile A
pops 1, pops 2, and pushes a new value in a node it **reuses**: the one that
was node 1. When B wakes, the top is node 1 again. B's swap compares addresses,
sees no change, and succeeds, putting the top on node 2, which is no longer in
the stack. Values A popped come out a second time.

Go's collector would make this impossible, because node 1 cannot be reused
while B holds it. The stack and the queue therefore recycle their own nodes, as
a C program must, and use **hazard pointers** (Michael, 2004) to be safe:

- A goroutine **announces** the node it is about to read, in a slot that others
  can see, and checks that the node is still linked. That check matters: the
  node might have been unlinked just before the announcement.
- A goroutine that unlinks a node **retires** it instead of reusing it. Once
  enough nodes have piled up, it **scans** every goroutine's slots, and only
  nodes that no slot names are reused.

```go
{{#include ../capstone/lockfree/hazard.go:scan}}
```

Pop announces the top before it reads the node's next, so B's node 1 could not
have been reused:

```go
{{#include ../capstone/lockfree/stack.go:pop}}
```

The ABA is played out in a test, in one goroutine with B's interruption as a
hook. With hazard pointers B's swap fails, B tries again and pops the new
value, and the stack is intact. With them turned off, B's swap succeeds, and
value 2, which A had popped, comes out of the stack again.

A goroutine joins a **domain** to get a handle, which holds its slots, the
nodes it has retired and the nodes it may reuse. When it leaves, what it could
not yet free goes to whoever scans next.

## A queue that helps

The queue of Michael and Scott keeps one node that has already been read, the
dummy at the head, so that enqueue and dequeue touch different nodes and
seldom meet. Adding takes two steps, which cannot be one CAS: link the new node
after the last, then move the tail pointer to it. A goroutine that stops
between them leaves the tail behind, and **everyone who notices finishes the
move for it**. That is what makes the queue lock-free and not only
deadlock-free:

```go
{{#include ../capstone/lockfree/queue.go:enqueue}}
```

Dequeue needs two announcements, the head and the node after it, and it reads
the value before the swap, since after the swap the next node is the new dummy
and may be retired by the next dequeue:

```go
{{#include ../capstone/lockfree/queue.go:dequeue}}
```

## A sorted map with deletion marks

A skip list is a sorted list with express lanes (see the [skip list](skip_list.md)).
Removing a node from a list with a CAS is wrong when the node's neighbour is
removed at the same time: the second CAS writes into a node that is already out
of the list, and its change is lost. The cure, from Harris (2001) and Fraser,
is to **mark a node as deleted before unlinking it**, so that nobody can link
anything after it. In Go a pointer has no spare bit for the mark, so the
pointer and the mark go together in an immutable `link`, and a CAS replaces the
link as a whole.

- **Delete** marks the node's links from the top level down. Whoever marks level
  0 has deleted the key; the others that tried report false. Then it calls
  `find`, which unlinks.
- **Find** removes every marked node it passes, and starts again if its
  neighbour changed. So even a Delete that stops before unlinking leaves nothing
  behind for long: the next operation clears it.
- **Insert** is done when the CAS at level 0 succeeds. The higher levels only
  speed up searches; if a Delete marks the node before they are linked, Insert
  stops building.
- **Get** changes nothing and never retries. It steps over marked nodes.

```go
{{#include ../capstone/lockfree/skiplist.go:find}}
```

Insert links the node at level 0 first, and Delete marks from the top down:

```go
{{#include ../capstone/lockfree/skiplist.go:insert}}
```

```go
{{#include ../capstone/lockfree/skiplist.go:delete}}
```

Nodes here are freed by Go's collector, so no hazard pointers are needed, and
no `link` pointer can be reused while anyone holds it: the ABA problem does not
come up.

## What the tests show

- Many goroutines push and pop, enqueue and dequeue, insert and delete, and
  every value is found exactly once. The domain is told to scan after every
  retirement, so that nodes are recycled as often as possible.
- Short random runs are recorded with real-time stamps and given to the
  [lab's](correctness_lab.md) linearizability checker, with a model of a
  stack, a queue and a set. The checker itself is shown to reject a stack that
  returns a value it never had, and to tell a queue from a stack.
- The skip list is compared to a Go map on 20,000 random operations, and under
  contention each key's successful inserts minus its successful deletes is
  zero or one, and says whether the key is there.
- Run with `-race`, which finds a missing announcement as a data race.

## Assumptions and choices

**What it assumes**

- A handle belongs to one goroutine at a time.
- Sequentially consistent atomics, which is all Go has. Weaker ones (as in C++)
  could be faster and would need much more care.

**Beyond the basic algorithm**

- Handles flush their metrics when they leave. Counting each retry in a shared
  counter would put a lock into the loop that must not have one.
- A node retired by a goroutine that leaves is adopted by the next scan.

**Choices made**

- **Hazard pointers, not epochs.** Epoch-based reclamation is faster, since it
  does not announce each node, but one stalled goroutine holds all memory back.
  A hazard pointer holds back only the node it names. Read-copy-update is not
  built.
- **An explicit handle**, as a thread registers in C, so that the slots need no
  lookup by goroutine, which Go does not allow.
- **Oldest first reuse**, which makes ABA likelier, for the tests' sake.

## Limitations

Lock-free is not wait-free: a goroutine can lose every CAS to the others and
retry for ever, though the system as a whole moves. The skip list allocates a
`link` for each change, which a language with tagged pointers would not. There
is no iterator that is a snapshot, no range delete, and no benchmark: on a
machine shared with other jobs the numbers would mean nothing.

The source is in
[`capstone/lockfree`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/lockfree).
