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

## In Go, and where it led

[`capstone/merkle`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/merkle) hashes keys into 256 fixed buckets and builds the tree over
those, so two replicas need not hold the same number of items. The
[build engine](workflow.md) fingerprints a task's inputs with it and finds which
of them changed.

Two capstones took the idea further.

- **Comparing replicas.** The [leaderless store](dynamo.md#anti-entropy) first
  used this tree. It was built by reading the whole store, and with a fixed
  number of buckets each one grows with the data. [`reconcile`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/reconcile)
  keeps the descent into whatever differs, but splits ranges of keys as far as
  needed and updates its fingerprints on every write. The fingerprints are sums
  of hashes rather than hashes of hashes, which is cheap to update and unsafe
  against someone who chooses keys to collide.
- **Proving membership.** [`mlog`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/mlog) is an append-only tree that also
  proves a later tree extends an earlier one. The
  [transparency log](transparency_log.md) and the [STARK](stark.md) use it.
