"""Merkle tree: compare large datasets by exchanging a few hashes."""

import hashlib


def _hash(prefix, *parts):
    # Distinct prefixes stop an inner node being passed off as a leaf.
    return hashlib.sha256(prefix + b"".join(parts)).digest()


class MerkleTree:
    def __init__(self, blocks):
        blocks = list(blocks)
        if not blocks:
            raise ValueError("at least one block is required")
        self.size = len(blocks)
        self.levels = [[_hash(b"\x00", block) for block in blocks]]
        while len(self.levels[-1]) > 1:
            level = self.levels[-1]
            parents = [
                _hash(b"\x01", level[i], level[i + 1])
                for i in range(0, len(level) - 1, 2)
            ]
            if len(level) % 2:
                parents.append(level[-1])  # an odd node moves up unchanged
            self.levels.append(parents)

    @property
    def root(self):
        return self.levels[-1][0]

    def proof(self, index):
        """The sibling hashes linking block `index` to the root."""
        if not 0 <= index < self.size:
            raise IndexError("no such block")
        path = []
        for level in self.levels[:-1]:
            sibling = index ^ 1
            if sibling < len(level):
                path.append((sibling < index, level[sibling]))
            index //= 2
        return path

    @staticmethod
    def verify(block, proof, root):
        digest = _hash(b"\x00", block)
        for sibling_is_left, sibling in proof:
            pair = (sibling, digest) if sibling_is_left else (digest, sibling)
            digest = _hash(b"\x01", *pair)
        return digest == root

    def diff(self, other):
        """Indexes of differing blocks, descending only where hashes differ."""
        if self.size != other.size:
            raise ValueError("trees must cover the same number of blocks")
        suspects = [0]
        for depth in reversed(range(len(self.levels))):
            suspects = [i for i in suspects if self.levels[depth][i] != other.levels[depth][i]]
            if depth:
                below = len(self.levels[depth - 1])
                suspects = [c for i in suspects for c in (2 * i, 2 * i + 1) if c < below]
        return suspects
