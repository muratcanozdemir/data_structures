# Capstone: Adaptive radix tree

> **Patterns:** none from [the list](patterns.md)

A [trie](trie.md) finds a key by spelling it out, one step for each character,
so a lookup costs the length of the key and not the logarithm of how many keys
there are. It keeps the order of the keys too, so a scan or a prefix query is a
walk. Its trouble is room. If a node has a table with a slot for each of the 256
values of a byte, a node that has two children wastes 254 slots, and most nodes
are like that. Narrower tries (4 bits at a time) waste less room and make the
tree twice as deep.

The **adaptive radix tree** (Leis, Kemper and Neumann, 2013; the index of
HyPer and DuckDB) keeps 256 ways and fixes the waste in three steps:

- **Nodes of four sizes.** A node has room for 4, 16, 48 or 256 children,
  and becomes the next size when it fills, and the one below when it empties.
- **Path compression.** A run of bytes that every key below a node shares is
  kept in the node, not spent on a chain of nodes with one child each.
- **Lazy expansion.** A key alone in its subtree is stored whole in a leaf,
  without the nodes that would spell out its tail.

## Run it

From `capstone/`:

```sh
go test -race ./art
go run ./cmd/art -n 100000
```

```go
tree := art.New[int]()
tree.Put("apple", 1)
v, ok := tree.Get("apple")
tree.Scan("a", "b", func(k string, v int) bool { return true }) // from a up to, not including, b
tree.Prefix("app", func(k string, v int) bool { return true })  // only the part of the tree under "app"
tree.Delete("apple")
```

The command builds a tree from 100,000 keys of each of four kinds, and counts
what it needed. The last two columns are bytes for each key: the nodes in the
paper's layout, and a trie with a table of 256 pointers in a node for each
distinct prefix and nothing else.

```text
keys          n4     n16     n48    n256  depth    mean  art B/key trie B/key
counter        1       0       0     393      3    3.00       20.1     2056.1
random     28444    1260       0     257      4    2.79       38.1    13336.5
words      13353    3245     601       0      8    4.32       42.9     5704.9
urls       28429   10804       0       0      8    6.43       81.8     5583.6
```

*Counter* is the numbers 0 to 99,999 in four bytes, in order: dense, so that
the last two levels are full tables of 256, which is what a full table is for.
*Random* is 64-bit numbers: the first levels are full and the rest are keys
that are alone in their subtrees, so that the tree has 100,000 leaves and only
about 30,000 nodes above them. *Words* are made of two to five syllables, and
*urls* share a long head. Depth is the most inner nodes on the way to a key, and
mean is the average. The sizes are counts of what the layout would take, not
Go's memory, and they do not depend on the machine.

## Nodes

All five kinds of node are one Go type, with a `kind`:

| Kind | Children | How it finds the child for a byte |
|---|---|---|
| leaf | none | holds a whole key and its value |
| 4 | 1 to 4 | the bytes, sorted, searched in order |
| 16 | 4 to 16 | the bytes, sorted, binary search |
| 48 | 13 to 48 | a table of 256 one-byte slot numbers, and 48 slots |
| 256 | 38 to 256 | a pointer for each byte |

An inner node also has its **path**, the bytes it keeps, and an **end**: the
leaf for the key that stops at this node, if there is one. A tree needs this
when a key is a prefix of another, as `ab` is of `abc`. The paper avoids it by
making keys that none is a prefix of, with a terminator byte. A string key that
may hold any byte cannot reserve one, so the node holds the leaf.

The size limits have a gap. A node of 16 grew from 4 when the fifth child came,
but goes back to 4 only when it has 3. A node of 48 goes back to 16 at 12, and one
of 256 goes back to 48 at 37. A key put and deleted again at the edge of a size
therefore does not make a node change size each time.

## Looking up

```text
node, depth := root, 0
loop:
    leaf          -> the key is there if it is the whole key
    path of node must be the next bytes of the key, or the key is not there
    depth += len(path)
    depth == len(key) -> the key is the node's end, if it has one
    node = child for key[depth]; depth++
```

A path is compared with the key as a whole, and a leaf is compared with the
key in full, since lazy expansion means that the bytes on the way down did not
spell it all.

## Putting in

The new key comes down the tree the same way and meets one of four things.

1. **Nothing**, where a child should be: add a leaf. If the node is full, it is
   replaced by one of the next size first.
2. **A leaf for another key.** The two keys share some bytes after this point.
   A new node of four takes those bytes as its path, and the old leaf and the new
   one hang from it by the bytes after.
3. **The middle of a path**, since the key leaves it. The node is cut: a new
   node takes the part of the path before the cut, the old one keeps what comes
   after the byte at which they differ, and the new key's leaf hangs beside it.
4. **The end of the key**, at a node: it becomes the node's end.

## Taking out

The leaf goes, and then the node that held it is tidied, on the way back up. A
node with nothing but its own end becomes that leaf. A node with one child and no
end is no use: it is replaced by the child, with its path and the child's byte
put in front of the child's path, which undoes the cut of the third case above.
Otherwise a node that has fallen to the limit of its size takes the next one down.

## Scanning

`Scan(from, to)` walks the children in the order of their bytes, the end first,
so that keys come out sorted. It skips a subtree when all the keys in it must
start with a path that is below `from` and is not the beginning of `from`, and
stops when a path is not below `to`, since everything after it is bigger.
`Prefix(p)` is a scan from `p` to the smallest string above every key that starts
with it, so it visits one path and what is under it, and not the rest of the tree.

## How it is tested

- **A model**, a map and its sorted keys, in five key spaces that each stress
  something else: dense counters (full tables), two letters in strings of any
  length (keys that are prefixes of one another), bytes of 0, 0x7f, 0x80 and
  0xff (the edges of the order, and a rune where a byte was meant), long shared
  paths, and random bytes. Twenty thousand operations in each, in alternating
  stretches of adding and removing so that nodes both grow and shrink. Every
  answer is compared, and every few dozen operations `check` verifies the
  structure: bytes in order, counts that match, a node never of a kind that
  its count would not have reached by growing and shrinking, and no node that
  has one child and no end. Scans, prefixes, minimum and maximum are compared
  every few hundred.
- **Growth and shrinking**: single-byte keys put in until the root has 256
  children, and taken out again, with the kind checked at every count. One key
  is left as a leaf, none as no root.
- **No flapping**: putting and deleting one key at the edge of a size 50 times
  makes no resize.
- **Paths**: a shared path, a key that cuts it, and its removal that joins it.
- **A checker that bites**: `check` is run on trees spoiled in five ways, and
  must find each.
- **A fuzz target** runs operations spelled in bytes against the model, on keys
  of up to three bytes from an alphabet of four, with `check` after every one.

## Assumptions and choices

**What it assumes**

- One goroutine at a time, as for the [skip list](skip_list.md).

**Choices made**

- **The path is kept whole.** The paper, to keep a node a fixed size, stores up
  to eight bytes of path and goes to a leaf for the rest. Here a path is a
  string of any length, which makes `check` and the cuts simpler, and the lookups
  need no fall-back.
- **A node of 16 is searched by binary search**, where the paper compares all
  sixteen bytes at once with a vector instruction. Go has none to use.
- **The end is a leaf in the node**, not a terminator byte, so that any string,
  including the empty one, is a key.
- **The size numbers are the paper's layout**, with a 16-byte header, counted
  from the nodes rather than measured. Go's slices and pointers take more.
  What they are for is comparing shapes: how many nodes of each size a key space
  needed.

## Limitations

There is no locking. A concurrent version needs optimistic locks on each node,
which a reader checks have not changed (Leis and others, 2016), and a way to
free a node that a reader may still hold, such as the [hazard pointers](lock_free.md)
of the lock-free chapter. Keys are strings, in the order of their bytes, so
numbers must be written big-endian, and signed ones with the sign flipped, to
sort. There is no backward scan, and no seek to the key below one. Values of
many keys that share a long tail still cost the tail once for each leaf, since a
leaf holds its whole key, which a tree that keeps keys elsewhere does not pay.
