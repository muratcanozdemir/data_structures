# Capstone: Persistent structures

> **Patterns:** none from [the list](patterns.md)

Most structures are **ephemeral**: an update changes them, and the old contents
are gone. A **persistent** structure is never changed. An update returns a new
version, and the old one is still there and still correct, so that a reader
holding it is not disturbed by a writer, a program can keep every version (for
undo, for a snapshot, for a transaction that may roll back), and nothing needs
a lock to be read. The price would be a copy of everything at each update, if
it were not for **structural sharing**: both versions are built from the same
nodes, except along the one path that the update changed, and that path is
short when the structure is a tree.

`persist` has two structures in this style:

- `Map`, a hash trie (a CHAMP, the compressed form of the hash array mapped
  trie of Bagwell, 2001, which is the map of Clojure, Scala and Haskell's
  `unordered-containers`),
- `Seq`, a 2-3 finger tree (Hinze and Paterson, 2006), a sequence that is
  cheap at both ends, and can be cut and joined.

## Run it

From `capstone/`:

```sh
go test -race ./persist
go run ./cmd/persist -n 100000
```

```go
m := persist.NewMap[string, int](persist.HashString)
m1 := m.Set("a", 1)
m2 := m1.Set("a", 2)  // m1 still has 1
v, ok := m2.Get("a")
m3 := m2.Delete("a")

b := m.Builder()     // many updates that nobody sees between
b.Set("x", 1)
big := b.Map()       // ends the builder

s := persist.SeqOf(1, 2, 3)
s = s.PushFront(0).PushBack(4)
l, r := s.Split(2)   // [0 1] and [2 3 4]
s = r.Concat(l)      // [2 3 4 0 1]
v, ok = s.At(3)
```

The command counts the nodes that an update makes. A program without sharing
would copy the whole structure, whose size is the last column.

```text
        n  depth    nodes    new/set   new/insert   new/delete  copy would be
      100      3       30       2.02         2.05         2.02            100
     1000      4      318       2.67         2.63         2.67           1000
    10000      5     2306       3.27         3.27         3.27          10000
   100000      7    32064       4.04         4.07         4.04         100000

building 100000 entries: 372392 nodes made by Set, 32064 by a Builder

        n levels    nodes       push        pop  split mid       join
      100      4       47       1.00       4.00          9         10
     1000      6      494       1.00       6.00         15         16
    10000      8     4992       1.00       8.00         22         22
   100000     10    49991       1.00      10.00         28         28
```

An update of a map of 100,000 entries makes four nodes and shares the other
32,060. The nodes are of 32 ways, so the depth grows with the logarithm to base
32: seven levels at a hundred thousand, nine at a million. Building by `Set`
makes 372,392 nodes to end with 32,064 (each insertion leaves the nodes of the
earlier versions to the collector), and a builder makes just those.

## The map

A node of the trie takes five bits of the key's hash, so it has 32 ways. A
node that stored a table of 32 pointers would mostly hold empty slots, so each
node has instead a **bitmap** of the slots that are used, and a packed array of
what is in them: the slot's place in the array is the number of bits set below
it (`bits.OnesCount32(bitmap & (bit-1))`). The CHAMP layout has two bitmaps and
two arrays, one for slots that hold an entry and one for slots that hold a child
node. Looking at a key is a few shifts, a mask and a count of bits for each
level, and an array index; it does not compare keys until it is at the entry.

**Set** copies the nodes on the path from the root to the entry, and each copy
is the node's two arrays with one slot different. Four nodes of up to 32 slots
each is the cost in the table. A set of the value that is already there
returns the very same map, with no copying at all, when the values can be
compared.

**Delete** does the same, and has one more job. When a child is left with a
single entry, the entry is moved up into its parent, and the child is dropped.
This is what makes the shape **canonical**: an entry sits as high as the other
keys allow, so that the shape depends on which keys are in the map and not on
the order in which they were put in or taken out. Two maps with the same keys
have the same bitmaps in the same nodes, and `Equal` uses that: it compares
nodes by their bitmaps and entries, and skips whole subtrees that are the
same node in both. Two versions that differ by a few updates are compared in
time that depends on the few, as is `Diff`, which says which keys changed.

**Collisions.** The hash has 64 bits, which are used up after twelve levels of
five and one of four. Keys whose hashes are equal in all of them end in a
node that holds a short list, compared by key. A test uses a hash that gives
every key the same value, so that every map in it is one such list.

**The builder.** Making a large map by `Set` copies a path for every key, only
to throw it away when the next `Set` copies it again. A `Builder` stamps the
nodes that it makes with a token of its own, and changes a node in place when it
carries the token, copying only the nodes that it did not make (those of the
map it started from). `Map()` ends the builder; since the nodes carry the stamp
of a builder that no longer exists, nothing changes them again, and the map is
persistent once more. Using the builder after that panics, since it would
change the nodes of the map it gave away. Clojure calls these transients.

## The sequence

An array gives a sequence in constant time at both ends, but an update copies
it. A balanced tree of the elements gives a logarithm for everything. A
**finger tree** is a tree that is shallow at the ends, where the work is, and
deep in the middle:

```text
level 0   [a b]      ·      [y z]        digits of 1 to 4 elements at each end
level 1   [(c d) (e f g)] · [(p q) (r s)]   digits of 2- and 3-nodes, below
level 2     ...
```

Each level has a digit (one to four items) at both ends, and a tree for the
middle, whose items are nodes of two or three items of this level. Level *k*
holds items that are 2^k to 3^k elements each. A push onto the front puts the
item in the front digit; if the digit has four, three of them go down the spine
as a node, so that a push now and then goes one level, and rarely two. A pop is
the reverse: if the front digit empties, a node is taken from the middle and
becomes the digit. Every node knows how many elements lie below it, and this
one number does the rest:

- **`At(i)`** goes down by the sizes: skip the items whose sizes are less than
  *i*, take the one that holds it.
- **`Split(i)`** is the same walk, but keeps what it skips: the digits and the
  middle on each side are made into two finger trees, by the cases of the
  push and the pop. It makes about 3 nodes at each level, 28 at a hundred
  thousand.
- **`Concat`** joins the digits where the two spines meet (at most 4 + 4 items
  and up to 4 from the level above) into nodes of two or three, and pushes them
  into the middle, which are joined in turn, level by level.
- **`Insert`, `Delete` and `Set`** are a split and a join.

The same code has to handle items that are elements at level 0 and nodes at the
levels below: Haskell's types make the tree nest, a tree of `Node a` inside a tree
of `a`. Go has no such type, so the items are `any`, and a node is told from an
element by its type, which is not exported, so that no element can be one. The
tests check each level.

## How it is tested

- **Maps against a Go map**, with five hash functions: a good one, one of ten
  bits, one of 40 values, one with every hash equal, and one whose keys differ
  only in the top bits (so that nodes go to the last level and collisions begin).
  For 6,000 random sets and deletions each, the map has to agree, and the shape
  is checked every 100: bitmaps agree with arrays, an entry is in the slot its
  hash leads to, no child has a single entry, a list of collisions is only where
  the hash is used up, and the count is right.
- **Old versions are as they were:** every 100 operations a version is kept,
  and at the end all are checked again against the model as it was then.
- **Canonical shape:** the same keys put in two orders (one after putting
  in and deleting others) give maps that `Equal` accepts, with the same stats;
  a changed value, a missing key and another key are rejected.
- **Diff** against the difference of two models, with every hash.
- **Sharing:** one `Set` in a map of 50,000 entries makes at most as many
  nodes as the map is deep.
- **The builder** against a model, for every hash: the map it started from is
  unchanged; the map it ends with is persistent again (a later `Set` does not
  disturb it); a second builder from that map does not either; a finished
  builder panics; and it changed nodes in place.
- **Sequences against a slice**, with 3,000 random pushes, pops, joins, cuts,
  insertions, deletions and replacements, the shape checked after each (sizes are
  sums, digits have one to four items, nodes two or three, and the items of a
  level are nodes of the right depth), and old versions checked at the end.
  Also every cut of every sequence of up to 70, joined again, and every join
  of those with sequences of up to 30; `At` on sequences built from the front,
  from the back and by joins.
- **Cost:** a push makes a handful of nodes and shares the rest; a split's left
  part shares nearly everything with the sequence; the spine of a sequence of
  100,000 is at most 18 levels deep.
- **Two fuzz targets**, one for each structure, with the same checks, run on
  their seed inputs in CI.
- **Mutants**, tried by hand: a node grouping that left a node of one item, and
  a delete that did not pull a child's entry up, are both caught.

## Assumptions and choices

**What it assumes**

- A map's hash function is given by the caller, since Go has no hash for every
  comparable type that is the same from run to run (`maphash` is seeded at
  random, and the counts above would change). `HashUint64` and `HashString`
  are provided; the low bits are read first, so the hash has to be mixed.
- A `Map` or `Seq` is a value, and is safe for any number of goroutines to read
  and to derive new versions from. A `Builder` is not safe for concurrent use.

**Choices made**

- **CHAMP, not the first HAMT.** Bagwell's layout has one array for both entries
  and children and does not keep the shape canonical, so it needs
  more checks to look something up and cannot compare quickly.
- **Updates in a node copy the arrays whole.** For 32 ways that is cheap, and
  the nodes stay simple.
- **`Set` of an equal value is a no-op,** where `==` on the values works. For a
  value that cannot be compared (a slice) the comparison panics inside the
  library, which recovers, and treats the values as different.
- **Nodes counted are nodes, not bytes:** a digit's slice is not counted for
  the finger tree, so the sequence's numbers are lower in bytes than they look.

## Limitations

- **The finger tree is strict.** The paper makes the middle of each level lazy,
  which gives constant amortised time at the ends *even when old versions
  are reused*. Here the bounds hold when versions are used once, as in a queue.
  The `pop` column shows what it costs otherwise: a sequence built by pushes
  has one item in the front digit of every level, and popping it from the same
  version again and again goes down all the levels each time, a logarithm
  and not a constant.
- **No ordered map.** A `Map` iterates in an order that depends on the hashes.
  An ordered persistent map would be a persistent balanced tree, or a
  finger tree with a measure of keys, which is what `Seq`'s sizes could be
  generalised to.
- **No transients for sequences.** Only maps have a builder.
- **Memory is the collector's.** Old versions are freed when nothing refers to
  them, which is the point of sharing, and the reason the structure suits a language
  with a collector; in one without, the nodes would need counts of references.
