"""Write-ahead log: an append-only file that survives crashes and notices damage.

Each record is a header (the payload's length, a CRC32 of those four bytes and a
CRC32 of the payload), the payload, and an end marker.
"""

import os
import struct
import zlib

_HEADER = struct.Struct(">III")  # length, CRC32 of the length, CRC32 of the payload
_MARKER = b"\xa5"  # not zero, so that a write cut short cannot look finished
_OLD_HEADER = struct.Struct(">II")  # as logs were: length, CRC32 of the payload
_SEAL = b"\0sm1"  # begins a sealed file; neither text nor JSON starts with a zero


class CorruptLogError(Exception):
    """A file is damaged in a way a write cut short by a crash cannot explain."""


def sync_directory(path):
    """Make the names in the directory `path` survive a power cut."""
    directory = os.open(path or ".", os.O_RDONLY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)


def write_atomically(path, data):
    """After a crash, `path` holds either the old content or all of the new."""
    temporary = path + ".tmp"
    with open(temporary, "wb") as file:
        file.write(data)
        file.flush()
        os.fsync(file.fileno())
    os.replace(temporary, path)
    sync_directory(os.path.dirname(path))


def seal(content):
    """Return `content` with a checksum in front of it."""
    return _SEAL + struct.pack(">I", zlib.crc32(content)) + content


def unseal(data):
    """Return the content of a sealed file, or an unsealed older file as it is."""
    differ = sum(a != b for a, b in zip(data, _SEAL))
    if len(data) < len(_SEAL) or differ > 1:
        return data
    content = data[len(_SEAL) + 4:]
    if differ or data[len(_SEAL):len(_SEAL) + 4] != struct.pack(">I", zlib.crc32(content)):
        raise CorruptLogError("a sealed file does not match its checksum")
    return content


def _frame(payload):
    length = struct.pack(">I", len(payload))
    checksums = struct.pack(">II", zlib.crc32(length), zlib.crc32(payload))
    return length + checksums + payload + _MARKER


def _parse(data):
    """Return the records at the start of `data`, where they end, and whether
    what follows is damage rather than a write that never finished."""
    records, offset = [], 0
    while len(data) - offset >= _HEADER.size:
        length, length_sum, payload_sum = _HEADER.unpack_from(data, offset)
        start = offset + _HEADER.size
        if zlib.crc32(data[offset:offset + 4]) != length_sum:
            # A power cut can leave zeros where a write was going.
            return records, offset, bool(data[start:].strip(b"\0"))
        end = start + length
        if end >= len(data):
            break  # torn: the record never fully arrived
        payload = data[start:end]
        if data[end:end + 1] == _MARKER and zlib.crc32(payload) == payload_sum:
            records.append(payload)
            offset = end + 1
            continue
        return records, offset, bool(data[end:].strip(b"\0"))
    return records, offset, False


def _parse_old(data):
    """Read a log in the old format. Damage that records follow yields nothing."""
    records, offset = [], 0
    while len(data) - offset >= _OLD_HEADER.size:
        length, checksum = _OLD_HEADER.unpack_from(data, offset)
        end = offset + _OLD_HEADER.size + length
        if not length or end > len(data):
            break
        payload = data[offset + _OLD_HEADER.size:end]
        if zlib.crc32(payload) != checksum:
            if end < len(data):
                return []
            break
        records.append(payload)
        offset = end
    return records


class WriteAheadLog:
    def __init__(self, path):
        self.path = path
        self._records = self._read(path)
        self._file = open(path, "ab")
        sync_directory(os.path.dirname(path))  # the file may be new

    def append(self, payload):
        """Add a record and return only once it is on disk."""
        if not payload:
            raise ValueError("a record must not be empty")
        self._file.write(_frame(payload))
        self._file.flush()
        os.fsync(self._file.fileno())
        self._records.append(bytes(payload))

    def replay(self):
        """Return every record, oldest first."""
        return list(self._records)

    def truncate(self):
        """Discard all records, once their effects are safely stored elsewhere."""
        self._file.truncate(0)
        os.fsync(self._file.fileno())
        self._records = []

    def close(self):
        self._file.close()

    @staticmethod
    def _read(path):
        try:
            with open(path, "rb") as file:
                data = file.read()
        except FileNotFoundError:
            return []
        records, offset, damaged = _parse(data)
        if not records and data:
            old = _parse_old(data)
            if old:  # convert it
                write_atomically(path, b"".join(map(_frame, old)))
                return old
        if damaged:
            raise CorruptLogError(f"damaged record at byte {offset} of {path}")
        # After an fsync has failed, what it was writing can still be read, and
        # a second fsync reports success without writing it. Only writing the
        # records anew, without any half-written last one, makes sure of them.
        if data:
            write_atomically(path, data[:offset])
        return records
