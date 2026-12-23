# Write-ahead log

Before changing anything, write down what you are about to change and make sure
it is on disk. After a crash, replay the log.

## How it works

The log only ever grows at the end. Each record is stored with its length, a
CRC32 of the length, a CRC32 of the payload and a final marker byte. `append`
returns after `fsync`, so an acknowledged record survives a power cut.

A crash can leave a half-written record at the end. It was never acknowledged,
so it is cut off on the next open. Damage is different: the record may have been
acknowledged, and dropping it would lose it silently. So the log has to tell the
two apart:

| What is found | Verdict |
|---|---|
| the file ends inside a record whose length checks out | unfinished write |
| zeros where the header or the marker should be, and only zeros after | unfinished write |
| anything else that does not match its checksum | damage: refuse to open |

The length needs its own checksum. Without one, a single bad bit in a length
makes a record seem to run past the end of the file, and everything after it
is thrown away as "unfinished".

A disk that writes the sectors of one record out of order could leave a shape
this calls damage after a mere power cut. The log then refuses to open, which is
the safe mistake. A file that has lost its tail altogether cannot be told from
one that was never that long.

If an `fsync` fails, what it was writing may stay readable and never reach the
disk: Linux takes the pages as written, so a second `fsync` succeeds and saves
nothing. A program that restarts, reads such a record and acts on it can lose it
at the next power cut. Opening a log therefore writes its records into a new
file, syncs that, and renames it over the old one.

Logs written before records had this shape are converted when first opened.

## Example

```python
import os, tempfile
from wal import WriteAheadLog

with tempfile.TemporaryDirectory() as directory:
    path = os.path.join(directory, "log")
    log = WriteAheadLog(path)
    log.append(b"set x=1")
    log.close()
    reopened = WriteAheadLog(path)
    assert reopened.replay() == [b"set x=1"]
    reopened.close()
```

## Limitations

One `fsync` per record is slow; real systems group many records into one. The
whole log is held in memory, and rewritten on every open, which takes room on
the disk for a second copy.

## Source

```python
{{#include ../src/wal.py}}
```

## In Go

[`capstone/record`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/record) stores records in the same shape. It also replaces
whole files atomically, refuses to append after a failed write, and takes the
disk as a parameter, so that the [correctness lab](correctness_lab.md#disks-that-fail)
can fail it. Every capstone that keeps data goes through it.
A crash while a file is being replaced leaves a temporary one beside it.
Opening a log, or a store's manifest, snapshot or head, clears those with
`RemoveTemporaries`.
