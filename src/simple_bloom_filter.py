"""Bloom filter: a compact set with false positives but no false negatives."""

import hashlib


def md5(data):
    return int.from_bytes(hashlib.md5(data).digest(), "big")


def sha1(data):
    return int.from_bytes(hashlib.sha1(data).digest(), "big")


class BloomFilter:
    def __init__(self, size, hash_functions=(md5, sha1)):
        """`size` is the number of bits. Each hash function maps bytes to an int."""
        if size <= 0:
            raise ValueError("size must be positive")
        self.size = size
        self.hash_functions = tuple(hash_functions)
        if not self.hash_functions:
            raise ValueError("at least one hash function is required")
        self.bit_array = 0  # a Python int used as an arbitrarily long bit field

    def add(self, item):
        for index in self._indexes(item):
            self.bit_array |= 1 << index

    def __contains__(self, item):
        """False means definitely absent; True means probably present."""
        return all(self.bit_array >> index & 1 for index in self._indexes(item))

    def _indexes(self, item):
        if isinstance(item, str):
            data = item.encode("utf-8")
        elif isinstance(item, (bytes, bytearray)):
            data = bytes(item)
        else:
            raise TypeError("items must be str or bytes")
        return (hash_function(data) % self.size for hash_function in self.hash_functions)
