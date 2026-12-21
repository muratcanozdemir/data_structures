# Capstone: virtual memory

> **Patterns:** none from [the list](patterns.md)

A program is written as if it had all of memory to itself, from address zero
upward, and as if there were more of it than the machine has. Neither is true,
and the program must not be able to tell. The machine keeps the promise with
three parts that this page builds: a **page table** that says where each piece of
the program's memory really is, a **TLB** that remembers the answers so that the
table is not read each time, and a **policy** for what to throw out when
physical memory is full.

`vmem` is a simulator of all three. It moves real bytes, so that a test can
write to an address, push the page out, bring it back and read what it wrote.
What it reports is counts: what a hit, a walk, a fault and a swap cost is a
matter of the hardware, and the counts do not change from run to run.

## Run it

From `capstone/`:

```sh
go test -race ./vmem
go run ./cmd/vmem
```

```go
m, _ := vmem.New(vmem.Config{Frames: 4, Policy: "clock"})
s := m.NewSpace()
s.Map(0x10000, 16*vmem.PageSize, true) // sixteen pages, and memory has four frames

s.Write(0x10000, []byte("hello"))
child, _ := s.Fork()                   // no page is copied
child.Write(0x10000, []byte("HELLO"))  // this one is: the parent still reads "hello"
```

## Pages and frames

An address is 39 bits, as in RISC-V's Sv39: the low 12 bits say where in a
4 KiB **page**, and the rest say which page. Physical memory is cut into
**frames** of the same size. A page lives in a frame, or in **swap**, or has
never been touched.

The page number is 27 bits, in three groups of 9. The table is a tree three
levels deep, each node with 512 slots, and a node is built only when something
under it is used. A program that uses a few pages at the bottom of its space and
a few at the top builds two short paths and nothing between:

```go
{{#include ../capstone/vmem/vmem.go:walk}}
```

A `walk` reads three entries, and the simulator counts them (`WalkReads`): that
is the price of a translation that the TLB exists to avoid. The leaf entry says
whether the page is present, and in which frame, or swapped, and in which slot;
whether the hardware may write through it; and two bits that the hardware sets
by itself, **accessed** and **dirty**.

`Map` does not give memory. It says that a range may be used, and whether it may
be written. The first touch of a page finds nothing in the table and is a
**fault**; the handler gives it a frame of zeros. This is *demand paging*: a
program may map a gigabyte and pay for the pages it uses.

## The TLB

Three reads for each load and store would make memory four times as slow. The
**translation lookaside buffer** is a small cache from page to frame, set
associative: a page can sit only in the set its number selects, in any of the
ways of that set.

```go
{{#include ../capstone/vmem/tlb.go:tlb}}
```

Each entry carries the number of the address space it belongs to. Two processes
use the same addresses, and without the number a switch from one to the other
must empty the whole TLB, so that the second begins with every access a miss.
`Config.FlushOnSwitch` does that, and the test `TestAddressSpaceNumbers` runs
the same two processes both ways.

The **reach** of a TLB is its entries times the page size, and a program whose
working set is larger sees the cache stop helping. `go run ./cmd/vmem` prints it:
with 64 entries, a program on 64 pages catches 99.7% of its accesses, and one on
128 pages, twice as many, catches half.

Two things must be kept true, and a TLB that gets either wrong is a bug that
shows only as a wrong byte in a rarely used page. First, **it must never hold
what the table no longer says**. Whenever the simulator changes an entry that may
be cached, whether to evict the page, to share it at a fork or to unmap it, it
drops the TLB's copy too. The checker in the tests compares every valid TLB
entry with the table after each few steps. Second, **dirty**. A page read once
is in the TLB with its dirty bit off; the first write through it must go to the
table to turn the bit on, since the bit is how the system learns that the page
differs from its copy in swap. `DirtyUpdates` counts those.

## Faults

The path of an access is in `translate`:

```go
{{#include ../capstone/vmem/vmem.go:translate}}
```

A hit is returned at once (unless it is a write through an entry that is not yet
dirty, or not writable). A miss walks the table. If the entry is not present, or
a write meets a read-only entry, the handler is called and the walk begins
again. The access then goes through whatever the handler arranged, so the same
code serves a first touch, a swap-in and a copy.

```go
{{#include ../capstone/vmem/vmem.go:fault}}
```

The handler first asks whether the address is mapped at all (`ErrSegv` if not)
and whether a write is allowed (`ErrProt`). Then the page is in one of two
states. Not present: `bringIn` takes a frame, and fills it from swap or with
zeros. Present, and a write: it is a page shared at a fork, which the next
section covers.

## Fork without copying

`Fork` makes a second address space with the same contents. Copying every page
would make a fork cost as much as the program's memory, and most children then
run another program at once and never read the copy. So `Fork` copies the
**table** and none of the pages. Each writable page is now in two spaces, marked
read-only in both, with a `cow` flag that says why. A read goes on as before. The
first write by either takes the fault above, and `breakShare` gives the writer a
frame of its own, copies the page, and makes the new entry writable. The other
still has the old frame, still marked read-only; if the writer was the other's
last companion, its next write finds nobody else on the frame and simply turns
write back on, without a copy (`CowReuses`).

The frame being copied from must not be the one pushed out to make room for the
copy. The machine **pins** it for the moment it takes to get a frame, and the
policies skip a pinned frame.

`go run ./cmd/vmem` shows what it saves: a parent of 32 pages forks, and uses
the same 32 frames; the child writes to 8 pages, and uses 40.

## Running out of memory

Frames are fewer than pages, so when none is free, one page must go. The page
goes to swap, its entry says `swapped` with the slot's number, and the TLB's copy
is dropped.

```go
{{#include ../capstone/vmem/vmem.go:evict}}
```

Two details save work and cost care. A page that came **from** swap and has not
been written since is the same as the copy there, so it is not written again:
it is dropped (`CleanDrops`). And a frame shared after a fork is pushed out for
all of its pages at once, into one slot that all their entries name, with a count
of how many do. Swapped back in, each gets a frame of its own, so that sharing
does not survive a trip to disk; but the slot is freed only when the last of them
has left it, and the tests check the count against the entries on every few
steps.

### Which page?

The choice is the **policy**'s. All three here are given the same events (a
frame was loaded, a frame was used, a frame was emptied) and asked for a victim.

- **FIFO** pushes out the page that has been in memory the longest. It is cheap
  and does not look at use, so a page that is used all the time goes out when its
  turn comes.
- **LRU** pushes out the page that has been unused for longest. It is a good
  guess, since a page that was used recently is likely to be used soon. But it
  needs to know the time of every use, and a real machine does not: the hardware
  does no work on a TLB hit. This one is given an exact view, to show what
  exactness would give.
- **Clock**, or *second chance*, uses only what the hardware does keep, the
  accessed bit. A hand goes round the frames. A frame whose bit is on gets it
  turned off and a second chance; the first frame found with the bit off is the
  victim.

```go
{{#include ../capstone/vmem/policy.go:clock}}
```

Clearing a bit has a catch, which the simulator reproduces. A page in the TLB
does not go to the table when it is used, so clearing the table's bit would
never be noticed. The machine therefore drops the TLB entry as well, and the next
use walks the table and turns the bit on. Without that, clock would see no use
at all, and become FIFO. `TestClockSeesHotPages` runs a page used all the time
among a stream of one-time pages: clock reads it back from swap once or twice,
and FIFO a dozen times.

### Replay, and the best that can be done

The policies are also given a plain string of page numbers by `Replay`, without
tables or TLB, which is how they are usually compared. `Optimal` is **Belady's**
rule, to push out the page whose next use is furthest away, and it needs the
future. No system can run it, but it is the line that shows how much is left to
gain.

```go
{{#include ../capstone/vmem/replay.go:optimal}}
```
 The tests check it against a search of every possible choice on 200 short
strings, and check that no policy beats it on longer ones.

`go run ./cmd/vmem` prints three workloads against four columns:

```text
                 fifo      lru    clock  optimal
  loop          20000    20000    20000     2507
  hot/cold       2573     1529     1776     1106
  uniform       14986    15032    14981     9185
```

The loop is one page more than fits, run over and over. LRU, FIFO and clock all
push out the page that is wanted next, and fault on every reference; Optimal
pushes out the one just used and faults once in eight. A program that loops over
slightly more than memory is the worst case for every policy that looks at the
past. On a program with a hot part, LRU and clock keep it and FIFO does not.

### Belady's anomaly

The top of the output is the classic string, 1 2 3 4 1 2 5 1 2 3 4 5:

```text
  fifo      9 10  <- more memory, more faults
  lru      10  8
  clock     9 10  <- more memory, more faults
  optimal   7  6
```

With FIFO, going from three frames to four **raises** the faults, from 9 to 10.
LRU cannot do it, and the tests show why: LRU is a **stack algorithm**, in which
the pages held with *k* frames are always among those held with *k*+1, so more
memory can only help. `TestLRUHasNoAnomalyAndNothingBeatsOptimal` checks that
property on sixty random strings with every size from one frame to eight. Clock,
which is FIFO with a reprieve, has no such property and has the anomaly on this
string.

## Checking it

- **A model**, in `TestAgainstModel`: three policies, three seeds, 1500 random
  operations each on up to five address spaces with three to six frames and a
  TLB of four entries. The operations are writes that may cross a page
  boundary, reads, forks, closes, and unmapping a page and mapping it again
  as writable or read-only. The model is nothing but a map from page to bytes,
  copied at a fork, and it also says which operation should fail and with what.
  Every read must give what the model says.
- **Invariants**, after every ten operations, in `check`: each present entry is
  listed by its frame and each frame lists only entries that name it; every frame is
  free or mapped, and never both; each swap slot's count is the number of
  entries that name it, plus one if a resident frame holds it; no TLB entry
  differs from the table. A test that ends all its spaces must find every frame
  free and swap empty.
- **Specific cases:** the clean drop, a fork over swapped pages, unmapping the
  middle of a range, the first write setting the dirty bit, the TLB's reach, and
  the numbers on address spaces.

The process-wide counts (`vmem_translations_total`, `vmem_faults_total`,
`vmem_swap_total`) are in [the telemetry](telemetry.md) too.

## What it leaves out

- **The page table is not in memory.** Its nodes are Go values and take no
  frames, so a program with a sparse space costs nothing here that it would cost
  there. A walk is counted as three reads but takes no time.
- **One TLB, for every address space.** There is no second level, no huge
  pages, no separate TLB for instructions. And no shootdown: a real machine with
  several processors must tell the others when it changes an entry, which is
  among the dearest things it does.
- **Swap has no limit and no cost.** A real system must say no when swap is full,
  and kill something. Here a slot is a map entry, and a swap-in is as fast as a
  hit.
- **No page cache, no files.** Nothing is mapped from a file, so a clean page
  that is dropped is always one that swap holds. A real system drops clean file
  pages for nothing, and keeps writes in memory for a while before sending them.
- **No read-ahead, no working set, no thrashing control.** The machine does not
  notice that its processes together need more than it has, and the faults rise
  until nothing else is done. Systems keep each process's working set, or throttle
  one that faults too often.
- **LRU is exact and has a scan.** A real LRU would be a list, updated on every
  use; this is a stamp for each frame and a scan of all of them when a victim is
  needed. The cost is not what is being shown.
- **One lock.** All spaces and all calls go through the machine's one mutex, so
  the simulator is safe to use from many goroutines and does not model them
  running together.
- **No permissions beyond read and write,** no execute bit, no guard pages, no
  `mprotect`, no growing of a mapping.
