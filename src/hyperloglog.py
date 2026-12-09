"""HyperLogLog: count distinct items in a few kilobytes."""

import hashlib
import math


class HyperLogLog:
    def __init__(self, precision=12):
        """Uses 2**precision registers; the typical error is 1.04 / sqrt(registers)."""
        if not 7 <= precision <= 18:
            raise ValueError("precision must be between 7 and 18")
        self.precision = precision
        self.registers = bytearray(1 << precision)

    def add(self, item):
        digest = hashlib.blake2b(item.encode("utf-8"), digest_size=8).digest()
        value = int.from_bytes(digest, "big")
        rest_bits = 64 - self.precision
        index = value >> rest_bits  # the top bits choose a register
        rest = value & ((1 << rest_bits) - 1)
        rank = rest_bits - rest.bit_length() + 1  # position of the first 1 bit
        self.registers[index] = max(self.registers[index], rank)

    def count(self):
        m = len(self.registers)
        alpha = 0.7213 / (1 + 1.079 / m)  # bias correction, valid for m >= 128
        estimate = alpha * m * m / sum(2.0 ** -r for r in self.registers)
        zeros = self.registers.count(0)
        if estimate <= 2.5 * m and zeros:  # small counts: linear counting
            estimate = m * math.log(m / zeros)
        return round(estimate)

    def merge(self, other):
        """Become the sketch of the union of both streams."""
        if self.precision != other.precision:
            raise ValueError("precisions differ")
        self.registers = bytearray(map(max, self.registers, other.registers))
