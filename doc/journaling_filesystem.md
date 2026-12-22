# Capstone: a journaling filesystem

> **Patterns:** [crash safety](patterns.md#survive-a-crash-or-a-damaged-file), on a disk that rewrites blocks in place

A [write-ahead log](wal.md) makes one file safe, because a file that is only
appended to cannot be half-changed. A filesystem is the opposite case: one
`rename` changes two directories, one `write` changes a bitmap, an inode and
a block of data, and they are in three places on the disk. If the power fails
after the first and before the third, the disk disagrees with itself: a block
is marked free that a file owns, or a name leads to an inode that is not there.

Old filesystems repaired this after the fact. After a crash they read the whole
disk, found what disagreed and fixed it, which took time in proportion to the
disk. A **journal** does what the log does: write down what you are about to
change, make sure that is on the disk, and only then change it. After a crash
read the journal, which has a fixed size, and finish what it says.

`journalfs` is a small filesystem with a journal, on a simulated disk that
loses power the way a real one does. It has four ways of journaling, a checker
for a disk, and a test that cuts the power at every write and flush of a
workload.

## Run it

From `capstone/`:

```sh
go test -race ./journalfs
go run ./cmd/journalfs
```

```go
dev := journalfs.NewDevice(1024)
journalfs.Mkfs(dev, 128, 64)                   // 128 inodes, a journal of 64 blocks
fs, _ := journalfs.Mount(dev, journalfs.Options{Mode: journalfs.Ordered})

fs.Mkdir("docs")
fs.WriteFile("docs/a", []byte("alpha"))
fs.Rename("docs/a", "docs/b")                   // both names change, or neither
fs.Sync()                                       // now it survives a power cut

cut := dev.Crash(rng)                           // what the disk may look like if the power fails now
fs, _ = journalfs.Mount(cut, opts)              // replays the journal
```

## The disk

A disk here is blocks of 512 bytes, and it is written the way a real one is.
`Write` goes into the disk's cache. `Flush` is a **barrier**: when it returns,
everything written before it is on the platter. Between two flushes the disk
may write what it holds in any order, and if the power fails, any part of it
may have been written and the rest not. A block is whole or absent; the disk
does not write half of one.

```go
{{#include ../capstone/journalfs/device.go:crash}}
```

This is the idea of `disk.Mem`, one level down. `Mem` holds files that only grow
at the end, so it can cut a file but cannot hold a block that is rewritten in
place, and a filesystem cannot be built on it. `Device` can, and `Observe` calls
a function after every write and flush, so that a test can cut the power at each
of them.

The layout is the plainest one that has every part:

| Blocks | Holds |
|---|---|
| 0 | the superblock: size, inodes, journal length |
| 1 | the journal's own superblock: the number of the first transaction in the log |
| 2 … | the journal |
| next two | the inode bitmap and the block bitmap, one block each |
| then | the inode table, eight 64-byte inodes to a block |
| rest | data |

An inode has a kind, a count of the names that lead to it, a size, eight direct
block pointers and one indirect block of 128 more: a file is at most 68 KiB. A
directory is a file of 32-byte entries, a number and a name of up to 28 bytes.
`Link` gives a file a second name, and so the count matters.

## A transaction

Each call (`Mkdir`, `WriteFile`, `Rename`, …) changes blocks in memory only. It
runs against a copy of the running transaction's state, so one that fails, or
does not fit in the journal, leaves no trace: if it does not fit, what came
before is committed and it is tried again alone. Calls take effect whole in any
case, and a transaction is a run of whole calls, so a crash can never show half
of a `rename`.

`Sync` commits the transaction:

```go
{{#include ../capstone/journalfs/fs.go:commit}}
```

The journal holds a **descriptor** (the transaction's number, and the block each
of the following blocks is for), the blocks themselves, and a **commit record**
with the same number and a checksum of all that went before. The order is the
whole of it:

1. The descriptor and the blocks go to the journal, and a barrier follows. If
   the power fails here, the record is missing, and the transaction never
   happened.
2. The commit record goes, and a barrier follows. Once it is on the disk the
   transaction has happened, whatever else is lost: everything in it is in the
   journal.
3. Only now do the blocks go to the places they belong. Nothing waits for
   these. Until the journal is next emptied, a mount can do them again.

The first barrier is why a commit record can be believed. Without it the disk may
write the record and not the blocks, and recovery would apply a transaction with
holes in it. `Options.Async` leaves the barrier out and lets the **checksum** do
its work instead: recovery computes the sum of what it finds and takes a
transaction whose sum does not match for one that never finished. That is one
flush fewer for each commit, and the test below shows it is as safe, and that it is
safe only because of the sum.

The journal is used from its start and not as a ring. When the next
transaction does not fit, `checkpoint` waits for the home writes (a barrier),
writes the journal superblock with the next number, and begins again at the
start. A stale transaction left further on has an older number, and recovery
stops at the first it does not expect.

## Recovery

```go
{{#include ../capstone/journalfs/journal.go:recover}}
```

A mount reads the log from its start for as long as it finds a descriptor with
the number it expects, all its blocks, and a record with the right number and a
matching sum. Those it applies; the first that is not whole is where the power
went, and it and everything after are ignored. Applying is writing the blocks to
their places, a barrier, and only then moving the journal's start past them. A crash in
the middle of recovery does no harm, since applying the same blocks twice is
applying them once: `TestCrashDuringRecovery` cuts the power at every write of a
recovery and mounts again.

The cost of this is the length of the journal, and not the size of the disk.
`go run ./cmd/journalfs` prints it next to the cost of a check:

```text
recovery: blocks read to be sure of the disk after a cut
   files    mount    check
      20       19      538
     100       28      623
     400       66      959
```

The mount never reads more than the journal's 64 blocks and a few more. The check
reads every inode and every directory, and grows with what is on the disk.

## Four modes

What goes through the journal is a choice, and each answer gives something up.

| Mode | In the journal | After a power cut |
|---|---|---|
| `None` | nothing | the disk may disagree with itself; check and repair it |
| `Writeback` | inodes, bitmaps, directories | the disk is whole, and a file may hold the wrong bytes |
| `Ordered` | the same | whole, and every file holds what was written to it, or less |
| `Data` | everything, file data too | the same, and each data block is written twice |

**Writeback** makes a change official, then writes the data. Between the two, the
inode says the file is longer and the new block holds whatever was there before:
zeros, or another file's bytes. The disk is consistent and the file is wrong.

**Ordered** writes the data to its place before the commit record, and waits. The
data is not in the journal, so it has no second copy to be redone from, and it
must be on the disk first. A crash before the record leaves data in blocks that
nothing refers to yet. This is the mode that most Linux filesystems run in.

One rule goes with it, and it is easy to miss: **a block freed by a change is not
given out again until that change commits**. `WriteFile` frees a file's old blocks
and writes the new bytes, and if the first free block were one just freed, ordered
mode would write the new bytes over the old file before the record that says the
old file is gone. A crash would find the old name with the new bytes in it.
`freeBlock` puts the block in `held`, and `allocBlock` skips what is held.

A second rule is subtler. The journal may still hold an old copy of a block that
has since been freed, say of a directory, and is now a file's. File data is not
journaled in `writeback` or `ordered` mode, so a replay would write the old
directory over the file, with nothing to put the file right afterwards. So before
file data goes to a block that the journal holds, the journal is emptied. ext3
keeps the journal and records that the block is revoked.

**Data** is slower by one write of each data block, and it makes an overwrite in place
atomic as well as the change around it.

## Checking a disk

`Fsck` reads a disk from the root and asks whether it agrees with itself:

- each name leads to an inode that is in use, and no directory has two names;
- each inode is named as many times as it says;
- each block belongs to one file, and is a data block;
- the bitmaps say exactly which inodes and blocks are in use.

`Repair` makes it so: it drops names that lead nowhere, leaves a block that two
files claim to the first, counts the links again, frees inodes that no name
reaches, and sets the bitmaps. What it removes is gone, and it says nothing of what is in the
files. That is the check a disk without a journal needs after every crash, and the
tests use the same code to ask whether a journaled disk needs it, which it should
not.

## Cutting the power

```go
{{#include ../capstone/journalfs/explore.go:explore}}
```

`Explore` runs a workload of random operations on a new filesystem, and a model
of what it should be, a tree of Go values. At each write and each flush the disk
is given, it makes a few `Crash`es of the device, and mounts each. Three things
must hold of what it finds:

1. `Fsck` finds nothing wrong.
2. The tree equals the model's after some whole number of operations. The one
   under way may or may not be there, and nothing is torn.
3. It is not an earlier state than the last `Sync` that returned.

Here is what `go run ./cmd/journalfs` prints for 120 operations, three cuts at
each step:

```text
                  writes flushes    cuts   broken    wrong unmended
none                 114      11     357      279      174        0
writeback            191      32     651        0      351        0
ordered              191      23     624        0        0        0
data                 245      25     792        0        0        0
data, async          245      15     762        0        0        0
```

- **None** is broken in most of the cuts, and every one is mended by `Repair`
  (`unmended` is zero), but what comes back is often not any state the files were
  in.
- **Writeback** is never broken, and is wrong in more than half the cuts: most
  of the steps of a commit are the ones after the record, when the data is not
  yet where it should be.
- **Ordered** and **Data** are never broken and never wrong, over all the cuts.
- **Async** saves ten flushes of twenty-five and is as safe.

That the checker finds nothing is evidence only if it would find something, so
`TestExplorerFindsBrokenRules` breaks each rule on purpose and runs it:

- a mount that does not check the sum, with no barrier before the record;
- a block freed by a change and given out before it commits;
- ordered mode that does not wait for the data before the record.

Each is found, and each is a rule that one of the sections above said was easy
to leave out.

## Checking it

- **A model**, in `TestAgainstModel`: four workloads of 300 random operations on
  each mode, and after each the filesystem's tree must equal the model's, and the model
  says which operations should fail. After each sync the disk must check clean,
  and after closing and mounting again it must hold the same tree.
- **Cuts**, in `TestJournaledModesSurviveEveryCut`: the explorer, with and
  without `Async`, on two workloads. `TestWritebackIsWholeAndWrong` and
  `TestNoJournalNeedsCheck` say what the other two modes do.
- **Recovery cut short**, in `TestCrashDuringRecovery`.
- **Damage by hand**, in `TestFsckFindsAndMendsDamage`: a bit cleared in a bitmap,
  a wrong link count, a name of a free inode, an inode with no name, two files
  in a block, pointers off the disk, a size from nowhere. Each must be named by the
  check and mended by the repair, and the mended disk must mount and take a write.
- **A block used again**, in `TestReplayLeavesReusedBlocksAlone`: a directory's
  block given to a file and the disk mounted again. The random workloads had not
  found that a replay wrote the directory over the file.
- **A torn transaction**, in `TestTornTransactionIsIgnored`: the second of two is
  missing its record and the first alone is applied.
- **Small things:** a journal so small that transactions fill and commit by
  themselves, a disk that runs out of blocks part way through an operation, a
  file larger than the limit.

The process-wide counts (`journalfs_commits_total`, `journalfs_replayed_total`,
`journalfs_fsck_problems_total`) are in [the telemetry](telemetry.md) too.

## What it leaves out

- **A log-structured filesystem** is the other answer, and is not here. It never
  writes a block in place, and the log is the filesystem; a checkpoint and a
  cleaner replace the journal and the check.
- **Blocks are whole.** The disk never writes half of one. Real disks write
  sectors, and a filesystem with larger blocks needs the sums on its metadata to
  notice a half.
- **No lying disks.** A flush here always flushes. A disk whose cache ignores
  barriers loses every promise above, and filesystems have mount options for
  those, not defences.
- **The journal is not a ring,** and a transaction must fit in it, so an
  operation that changes more blocks than that fails with `ErrTooBig`. In `Data`
  mode that is about sixty blocks of a file.
- **No open files, no permissions, no times,** no `.` and `..`, no symbolic links,
  and a file of at most 68 KiB. A file that is removed is freed, so a file that is
  open when its last name goes cannot be kept alive.
- **No extents, no delayed allocation, no directory index.** Blocks are given out
  first-fit, a directory is searched from its start, and a write allocates when it
  is made.
- **One transaction at a time, one caller.** Real journals commit one transaction
  while the next collects changes, and many threads add to the same one.
- **The check is not run at mount.** A real filesystem notes whether it was
  unmounted cleanly, and checks on its own when it was not and has no journal.
