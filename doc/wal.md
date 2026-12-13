# Write-ahead log

Before changing anything, write down what you are about to change and make sure
it is on disk. After a crash, replay the log.

## How it works

The log only ever grows at the end. Each record carries its length and a CRC32
checksum. `append` returns after `fsync`, so an acknowledged record survives a
power cut.

A crash can leave a half-written record at the end. It was never acknowledged,
so it is cut off on the next open. A bad record with *more data after it* cannot
be a torn write, and raises an error instead of silently losing what follows.

A power cut can also leave zeros at the end of the file. Eight zero bytes read as
an empty record whose checksum is correct, so empty records are never written and
a tail of zeros is cut off like any other torn write.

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
whole log is held in memory.

## Source

```python
{{#include ../src/wal.py}}
```
