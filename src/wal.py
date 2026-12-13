"""Write-ahead log: an append-only file that survives crashes."""

import os
import struct
import zlib

_HEADER = struct.Struct(">II")  # payload length, CRC32 of the payload


class CorruptLogError(Exception):
    """A damaged record is followed by more data, so this is not a torn write."""


class WriteAheadLog:
    def __init__(self, path):
        self.path = path
        self._records, good_size = self._read(path)
        self._file = open(path, "ab")
        self._file.truncate(good_size)  # cut off a half-written last record

    def append(self, payload):
        """Add a record and return only once it is on disk."""
        if not payload:
            raise ValueError("a record must not be empty")
        self._file.write(_HEADER.pack(len(payload), zlib.crc32(payload)) + payload)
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
            return [], 0
        records, offset = [], 0
        while offset + _HEADER.size <= len(data):
            length, checksum = _HEADER.unpack_from(data, offset)
            end = offset + _HEADER.size + length
            if end > len(data):
                break  # torn: the payload never fully arrived
            # A power cut can leave zeros, which would read as empty records.
            if not length and not data[offset:].strip(b"\0"):
                break
            payload = data[offset + _HEADER.size:end]
            if zlib.crc32(payload) != checksum:
                if end < len(data):
                    raise CorruptLogError(f"bad record at byte {offset} of {path}")
                break
            records.append(payload)
            offset = end
        return records, offset
