"""Log-structured merge tree: a persistent key-value store.

Writes go to a write-ahead log and an in-memory table. A full table is written
out as an immutable sorted file (an SSTable), and SSTables are merged from time
to time. Each SSTable carries a Bloom filter so most misses skip it.
"""

import bisect
import json
import os

from simple_bloom_filter import BloomFilter
from wal import (
    WriteAheadLog,
    seal,
    sync_directory,
    unseal,
    write_atomically,
)


class SSTable:
    """A sorted run of (key, value) pairs; a None value marks a deletion."""

    def __init__(self, path):
        self.path = path
        with open(path, "rb") as file:
            pairs = json.loads(unseal(file.read()))
        # Real engines keep a sparse index and read blocks on demand.
        self.keys = [key for key, _ in pairs]
        self.values = [value for _, value in pairs]
        self.filter = BloomFilter(size=max(64, 10 * len(pairs)))
        for key in self.keys:
            self.filter.add(key)

    @classmethod
    def write(cls, path, pairs):
        write_atomically(path, seal(json.dumps(sorted(pairs.items())).encode()))
        return cls(path)

    def get(self, key):
        """Return (found, value)."""
        if key in self.filter:
            index = bisect.bisect_left(self.keys, key)
            if index < len(self.keys) and self.keys[index] == key:
                return True, self.values[index]
        return False, None


class LSMTree:
    """String keys and values, stored in `directory`."""

    def __init__(self, directory, memtable_limit=1000, max_tables=4):
        self.directory = directory
        self.memtable_limit = memtable_limit
        self.max_tables = max_tables
        os.makedirs(directory, exist_ok=True)
        sync_directory(os.path.dirname(os.path.abspath(directory)))
        self._manifest = os.path.join(directory, "MANIFEST")
        try:
            with open(self._manifest, "rb") as file:
                names = json.loads(unseal(file.read()))
        except FileNotFoundError:
            names = []
        else:
            # What a flush or compaction cut short by a crash left behind.
            # Without a manifest nothing says which tables are not wanted.
            for name in os.listdir(directory):
                if name.endswith((".sst", ".sst.tmp")) and name not in names:
                    os.remove(os.path.join(directory, name))
        self.tables = [SSTable(os.path.join(directory, n)) for n in names]  # oldest first
        self._next_id = 1 + max((int(n.split(".")[0]) for n in names), default=0)
        self.memtable = {}
        self.wal = WriteAheadLog(os.path.join(directory, "wal.log"))
        for record in self.wal.replay():
            key, value = json.loads(record)
            self.memtable[key] = value

    def put(self, key, value):
        if not isinstance(key, str) or not isinstance(value, str):
            raise TypeError("keys and values must be str")
        self._write(key, value)

    def delete(self, key):
        self._write(key, None)  # a tombstone hides older values

    def get(self, key, default=None):
        if key in self.memtable:
            value = self.memtable[key]
            return default if value is None else value
        for table in reversed(self.tables):  # newest first
            found, value = table.get(key)
            if found:
                return default if value is None else value
        return default

    def flush(self):
        """Turn the in-memory table into an SSTable."""
        if not self.memtable:
            return
        self.tables.append(self._new_table(self.memtable))
        self._save_manifest()
        # A crash before this line only replays writes the table already has.
        self.wal.truncate()
        self.memtable = {}
        if len(self.tables) > self.max_tables:
            self.compact()

    def compact(self):
        """Merge all SSTables, dropping overwritten values and tombstones."""
        if not self.tables:
            return
        merged = {}
        for table in self.tables:  # later tables win
            merged.update(zip(table.keys, table.values))
        live = {k: v for k, v in merged.items() if v is not None}
        old, self.tables = self.tables, [self._new_table(live)]
        self._save_manifest()
        for table in old:
            os.remove(table.path)

    def close(self):
        self.wal.close()

    def _write(self, key, value):
        self.wal.append(json.dumps([key, value]).encode())
        self.memtable[key] = value
        if len(self.memtable) >= self.memtable_limit:
            self.flush()

    def _new_table(self, pairs):
        path = os.path.join(self.directory, f"{self._next_id}.sst")
        self._next_id += 1
        return SSTable.write(path, pairs)

    def _save_manifest(self):
        names = [os.path.basename(t.path) for t in self.tables]
        write_atomically(self._manifest, seal(json.dumps(names).encode()))
