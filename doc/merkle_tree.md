# Merkle tree

A tree of hashes: each parent hashes its children, so the root fingerprints the
whole dataset. Git, certificate transparency and anti-entropy repair in
Cassandra rely on the idea.

## How it works

- **Compare:** equal roots mean equal data. If they differ, descend only into
  subtrees whose hashes differ.
- **Prove:** to show a block belongs under a known root, supply the sibling
  hashes along its path.

Leaves and inner nodes are hashed with different prefixes, so one cannot be
passed off as the other.

## Example

```python
from merkle_tree import MerkleTree

blocks = [b"a", b"b", b"c", b"d", b"e"]
tree = MerkleTree(blocks)
assert MerkleTree.verify(b"c", tree.proof(2), tree.root)

replica = MerkleTree([b"a", b"b", b"X", b"d", b"e"])
assert tree.diff(replica) == [2]
```

## Cost

Building is O(*n*), a proof has O(log *n*) hashes, and finding *k* differences
visits O(*k* log *n*) nodes.

## Limitations

`diff` needs both trees to cover the same number of blocks.

## Source

```python
{{#include ../src/merkle_tree.py}}
```
