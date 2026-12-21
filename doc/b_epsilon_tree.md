# Capstone: Bε-tree

> **Patterns:** [crash safety](patterns.md#survive-a-crash-or-a-damaged-file)

A B-tree pays for a write by reading a leaf, changing it and writing it back:
one page of I/O for a key and a value of a few dozen bytes. An [LSM tree](lsm_tree.md)
fixes that by never changing a file, and pays at read time, when a key may be in
any of many tables. The **Bε-tree** (Brodal and Fagerberg, 2003; the engine of
TokuDB and BetrFS) keeps the tree and makes a change cheap another way. Every
internal node holds, besides its pivots, a **buffer** of changes that have not
reached their leaves. A write goes into the root's buffer. When a buffer is
full, the changes for the child that has most of them move down together, a
node's worth at a time. One page write then carries many changes, and a change
pays a small share of each write on its way down.

The name is the trade. A node of size *B* spends *B*<sup>ε</sup> of it on
children and the rest on buffer. ε of 1 is a B-tree, with all the room for
pivots and nothing waiting. Smaller ε makes a deeper tree, but each flush moves
about *B*<sup>1-ε</sup> changes at once.

## Run it

From `capstone/`:

```sh
go test -race ./betree
go run ./cmd/betree -n 20000
```

```go
tree, _ := betree.Open("/var/lib/db", betree.Options{Merge: betree.Counter})
tree.Put("a", []byte("1"))
tree.Upsert("hits", betree.Int(1)) // adds one, without reading the count
v, ok, _ := tree.Get("hits")
tree.Scan("a", "b", func(k string, v []byte) bool { return true })
```

The command inserts the same keys into trees whose buffers hold from one to 256
changes, with the same fanout, leaf size and room for changed nodes in memory.
Its numbers, in bytes written to the nodes file for each insert, and nodes read
for each lookup from a cold cache:

```text
  buffer   bytes/insert   reads/lookup   levels
       1           1362           3.44        5
       4            889           3.58        6
      16            478           3.39        6
      64            280           2.62        5
     256            167           1.75        5
```

A buffer of one is a B-tree in this code, and each insert there costs the path
from a leaf to the root, rewritten. With a buffer of 256 it costs an eighth of
that. Lookups do not suffer: they are cheaper, since a key that was written
lately is found in a buffer near the top and the search stops there. The
numbers count bytes, not time, so they do not depend on the machine.

## Messages

A change is a **message**: a put, a delete, or an upsert, with the key and a
sequence number that says which is newer.

An **upsert** is the kind of change a B-tree cannot make cheaply. To add one to
a counter, a B-tree reads the leaf, changes the number and writes the leaf. An
upsert is a message that says "add one", and it is put in the buffer like the
rest. The merge function that the tree was opened with runs when the message
meets the value, which may be a flush later, or a lookup. Counting events and
appending to a value cost no read.

## Putting messages in

A write goes to the log first, and only then into the root's buffer.

```go
{{#include ../capstone/betree/betree.go:write}}
```

From there the tree does the rest:

```go
{{#include ../capstone/betree/node.go:add}}
```

A leaf applies the messages and splits if it is too full. An internal node
merges them into its buffer, and while the buffer is over its limit it flushes
the child that has most messages in it. Flushing the heaviest child is what
makes the saving: a flush never moves less than the buffer's size divided by the
number of children, so the cost of a page write is shared by that many changes.
A flush that fills the child's buffer flushes it in turn, down to a leaf. A child
that splits hands its new siblings and their pivots to the parent, which splits
too if it has too many children, and a root that splits makes the tree one level
deeper, so that all leaves stay at one depth.

The invariant that all of it keeps is that **a message is newer than every
message for its key below it**. Messages enter at the top and move only down, and
a flush moves all the messages for a child at once, so nothing newer is ever
passed by something older.

## Looking up

```go
{{#include ../capstone/betree/node.go:lookup}}
```

That invariant lets a lookup go from the root down and stop at the first put or
delete it meets, since nothing below can be newer. An upsert does not end the
search, because it needs the value under it, so the lookup keeps the upserts it
passes and applies them, oldest first, to what it finds. A key that was written
lately costs no node read at all, and one that was not costs the nodes between
the root and its leaf. The test `TestLookupStopsAtTheNewestMessage` counts them.

## Scanning

```go
{{#include ../capstone/betree/node.go:scan}}
```

A range cannot stop at the first message, as each key in it may have its own.
The scan walks the leaves in order, and each child's keys pass through the part
of the parent's buffer that covers the child's range on their way up: a message
changes a key, removes it, or brings a key that the leaf lacks. It is a merge of
sorted lists at each level, with nothing held in memory but the nodes on the
path.

## Nodes on disk

Nodes are never changed in the file. A change to a node makes a copy of it in
memory, marked as changed, and its parent points to the copy until the next
checkpoint, which writes every changed node, children before parents, since a
parent holds the places of its children.

```go
{{#include ../capstone/betree/store.go:checkpoint}}
```

The new tree exists once the small **head** file is replaced, atomically, with
the place of the new root. A crash before that leaves the old tree, whole, and
whatever the checkpoint had written after it, which `Open` cuts off. Until then,
a write is safe because it is in a [log](wal.md) of checksummed records, which is
on disk when `Write` returns. After the head is replaced the log is emptied. A
crash between the two leaves messages in the log that the tree already holds, and
recovery tells them by their sequence numbers and skips them. This matters most
for upserts: put twice, a put is the same, and an add is not.

```go
{{#include ../capstone/betree/betree.go:open}}
```

The file only grows, since each checkpoint writes new versions of the nodes
that changed and leaves the old ones. `Compact` copies the live nodes to a
new file, makes it the tree by replacing the head, and removes the old one.
A crash in the middle leaves the old file or the new, and `Open` removes
whichever the head does not name.

## How it is tested

- **A model.** Thousands of random batches of puts, deletes and upserts on
  trees whose nodes hold four things, so that a few hundred keys make five
  levels, against a map. After each batch random keys are looked up, and
  every few hundred batches the tree is walked, scanned and closed and opened
  again, and `check` verifies the structure: leaves at one depth, every key and
  message inside its node's range, sizes within limits, and the order of
  messages above.
- **A power cut after every change to the disk** in a run that writes,
  checkpoints, compacts and closes. Every acknowledged write must be there. One
  that had not been acknowledged may be, whole or not at all. Upserts are in the
  run because replaying one twice is an error that puts cannot show. Changing the
  recovery to replay what a checkpoint holds, or the checkpoint to replace the head
  before it has synced the nodes, fails this test.
- **Damage.** Eighty random flipped bits in a compacted file are each refused as corrupt, not
  read as another value, and a file shorter than its head says is refused. A
  fuzz target opens any bytes as a nodes file.
- **Savings.** `TestBuffersSaveWrites` fails if a buffer of 64 does not halve the
  bytes written against a buffer of one.

## Assumptions and choices

**What it assumes**

- What was synced stays on disk, and the head file is replaced atomically.
- A merge function gives the same result each time, since recovery runs it again.
- The tree is used in one process: one lock covers every call.

**Choices made**

- **Sizes are counts, not bytes.** A node has at most so many children, messages
  or pairs. A real engine fills a block of 4 MiB or so, which a tree of large
  values would need.
- **Copy-on-write nodes and a head file**, not a page table with a journal.
  Each checkpoint rewrites the path from every changed leaf to the root, which
  is what the saving is measured against, and the file needs compaction.
- **The log is a separate file** that holds messages, not pages. It is
  written once for each batch, with a sync, and so costs the same for every
  buffer size.
- **A failed checkpoint breaks the tree** for writes, as a failed sync breaks a
  [log](wal.md): the file's state is no longer known, and opening it again
  decides. Reads go on.

## Limitations

Nodes never merge. A tree that has had most of its keys deleted keeps its
shape, with nearly empty leaves, until it is rebuilt by writing it out again.
There is no range delete, which the real engines handle with a message that
covers a range. Scans and lookups read whole nodes, one at a time, with no
read-ahead. The file is compacted only when asked. Locks are one for the tree, so
a lookup waits for a flush. Keys are strings and values are byte slices, with no
way to compare in any other order.
