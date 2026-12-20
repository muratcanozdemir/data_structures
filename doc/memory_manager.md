# Capstone: a memory allocator and garbage collector

> **Patterns:** none from [the list](patterns.md)

Every language that hands out memory has to answer two questions: where does a
new object go, and when is an old one dead? `gcheap` answers both over a flat
array of words, small enough to read and to check exhaustively.

## Layout

```text
 page 0   reserved, so that address 0 can mean nil
 page 1   slab of 4-word slots     [hdr a b c][hdr a b c]...
 page 2   slab of 16-word slots
 page 3 ─ page 5   one large object (a run of pages)
 page 6   free
```

The arena is cut into pages of 512 words. A page is free, a **slab** of equal
slots, or part of a run holding one **large object**. An object is a header
word and then its slots. The header holds the length, an allocated bit and a
mark bit.

- **Small objects** (up to 256 words with the header) go in a slab of the
  smallest class that fits: 2, 4, 8, 16, 32, 64, 128 or 256 words. A slab keeps
  its free slots on a list threaded through the slots themselves, so
  allocating and freeing a slot are a pop and a push. Slabs with room are
  kept for each class. A slab whose slots are all free gives its page back.
- **Large objects** take the first run of free pages that is long enough,
  found by scanning the page table. That is linear, which is fine for a toy
  and would be a tree of free runs in a real one.
- **Freed words are poisoned** (`0xDEADBEEF…`) and free pages are zero, so a
  stray write to freed memory can be seen later.

A slot holds an integer (low bit 1, 63 bits of value) or a pointer (low bit 0,
the address shifted left once). Because the two cannot be confused, the
collector is *precise*: it follows exactly the words that are pointers, and a
pointer to something that is not a live object is a bug it can report, where a
conservative collector would shrug.

## Collection

`Collect` is mark and sweep.

1. **Mark.** Start from the registered roots. Mark each object reached, push
   it on an explicit stack, and scan its slots. A mark bit stops cycles from
   looping, and the stack (rather than recursion) means a list of a million
   nodes cannot overflow the Go stack.
2. **Sweep.** Walk every page. Unmarked objects are freed, marks are cleared,
   slabs that emptied return their pages, and the per-class lists are rebuilt.

When an allocation cannot be met, `Alloc` collects once and tries again
(`AutoCollect`, on by default). The cost of that is the usual one: anything not
reachable from a root can disappear during any allocation, so a caller must
root what it holds.

The collector does not move objects, so addresses stay valid and fragmentation
is not repaired by compaction. It heals only because slabs and runs go back to
the page pool whole, which `TestFragmentationHealsAfterCollection` shows: a
heap full of small objects, all but one in eight dropped, and after a
collection a single object the size of the entire heap fits again.

## Checking it

Three layers, each catching what the one before cannot.

- **`Check`** reads the arena directly and trusts nothing kept in Go memory. It
  walks every free list (length, loops, headers, poison intact), recounts each
  slab, confirms large runs are whole, that no mark is left over, and that
  every pointer in every live object names a live object. `TestCheckFindsDamage`
  injects seven kinds of damage with raw writes (a write after free, a
  dangling pointer, a pointer into the middle of an object, a cycle in a free
  list, a stale mark, a miscounted slab, a scribble on a free page) and fails if
  any goes unnoticed.
- **A model.** `TestAgainstModel` runs random programs (allocate, store a
  pointer, store an integer, drop or move a root, collect) against the heap and
  a second copy of the object graph in plain Go. After every collection the set
  of live objects must be exactly the set reachable in the model: an extra
  object is a leak, a missing one is a premature free. Every slot of every
  survivor must still hold what the model says, and `Check` must pass.
- **A fuzz target**, `FuzzHeap`, runs the same programs from seeds the fuzzer
  picks.

To see that this has teeth, break the marker so it skips the first slot of each
object: six tests fail at once.

## Assumptions and choices

**What it assumes**

- One thread uses the heap.
- Callers register as a root whatever they still hold.

**Beyond the basic algorithm**

- Precise collection, with a checker that trusts nothing kept outside the arena.
- It is tested against a model of the reachable objects, and by fuzzing.

**Choices made**

- **Slabs for small objects, runs of pages for large ones.**
- **Mark and sweep without moving**, so that addresses stay valid.
- **Tagged slots**, so that the collector never guesses what is a pointer.

## Limitations

The heap is one array and one thread. Objects never move. There is no
generational scheme, no write barrier and no finalizers, and the collector
stops the world for its whole run. Integers have 63 bits.

The source is in
[`capstone/gcheap`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/gcheap).
