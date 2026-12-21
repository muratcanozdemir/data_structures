# Trie

A trie, or prefix tree, stores strings one character per edge. Words with a
common prefix share the same path, so prefix questions cost only as much as the
prefix is long.

## How it works

Each node holds a dictionary from character to child node, plus a flag saying
whether a word ends there.

- `insert` follows the word from the root, creating missing nodes, and sets the
  flag on the last one.
- `search` follows the word and succeeds only if the final node is flagged.
- `starts_with` follows the prefix and succeeds if any word lies at or below it.

## Example

```python
from trie import Trie

trie = Trie()
trie.insert("hello")
assert trie.search("hello")
assert not trie.search("hell")
assert trie.starts_with("hell")
```

## Cost

For a word of length *L*, every operation is O(*L*), independent of how many
words are stored. Space is at most one node per character inserted.

## Limitations

There is no deletion and no way to list the words under a prefix. A dictionary
per node is simple but memory-hungry; compressed (radix) tries do better.

## Source

```python
{{#include ../src/trie.py}}
```

## In Go

[`capstone/trie`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/trie) maps names to IDs and returns the first few IDs under a
prefix, in name order, which is what autocomplete needs. It has no exact-word
lookup. The [proximity](proximity.md) and [search](search.md) capstones use
it.

The [adaptive radix tree](adaptive_radix_tree.md) capstone is a trie for any
keys, with nodes that are the size their children need.
