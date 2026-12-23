// Package betree is a sorted key-value tree in files that batches its writes:
// every internal node has a buffer of messages (put, delete, upsert) that have
// not reached the leaves, and they move down together, a node's worth at a time,
// toward the child they are mostly for (Brodal and Fagerberg, 2003; Bender and
// others, 2015). A B-tree pays a page write for each insert, and a Bε-tree pays
// a fraction of one, at the price of a lookup that may find its answer in a
// buffer above the leaf.
//
// Nodes are written once and never changed, so a checkpoint writes the nodes that
// changed since the last one, each parent after its children, and then replaces
// a small head file that names the new root. Until the next checkpoint a write
// is in the log and in the buffers in memory. An upsert is a change that is
// not read first: the merge function runs when the message meets the value.
package betree

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/lru"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// Options are what a tree is opened with. A zero field takes the default.
type Options struct {
	FS disk.FS // the filesystem; the operating system's if nil

	// Fanout is the most children of a node (default 16), Buffer the most
	// messages that wait in one (default 128), and Leaf the most pairs in a
	// leaf (default 128). They are counts, not bytes. The tree that has Buffer
	// of one is a B-tree in all but name, and each message that enters moves
	// down at once.
	Fanout, Buffer, Leaf int

	// Memory is how many changed nodes are kept before a checkpoint writes
	// them (default 256), and Cache how many nodes that have not changed are
	// kept (default 1024).
	Memory, Cache int

	// Merge makes the value that an upsert leaves: from the value that is there
	// (exists is false if none is), and the argument of the upsert. It must give
	// the same result every time it is run on the same input, since it is run
	// again when the log is replayed, and it must not keep or change its inputs.
	// A tree that is opened without it refuses upserts.
	Merge func(old []byte, exists bool, arg []byte) []byte
}

// Stats are counts of the work a tree has done since it was opened.
type Stats struct {
	NodesRead    int   // nodes fetched from the file
	NodesWritten int   // nodes written by checkpoints and compactions
	BytesWritten int64 // what they came to, in the nodes file
	Checkpoints  int
}

// A Tree is safe for use by many goroutines, one at a time.
type Tree struct {
	mu                           sync.Mutex
	fs                           disk.FS
	dir                          string
	fanout, bufferSize, leafSize int
	memory, cacheSize            int
	merge                        func([]byte, bool, []byte) []byte
	nodes                        disk.File
	wal                          *record.Log
	gen                          int
	size                         int64 // of the nodes file, as far as the head says
	rootAt                       span
	root                         *node
	cache                        *lru.Cache[int64, *node]
	seq                          uint64 // of the newest message
	changed                      int    // nodes changed since the checkpoint
	broken                       error
	stats                        Stats
}

func (t *Tree) path(name string) string { return filepath.Join(t.dir, name) }

// ANCHOR: open

// Open opens the tree in dir, or makes one. The head says what the tree was at
// its last checkpoint, and the log has what was written after: messages that
// the checkpoint already holds are skipped, and the others are put back where
// they were, into the root's buffer.
func Open(dir string, opts Options) (*Tree, error) {
	t := &Tree{fs: disk.Or(opts.FS), dir: dir, merge: opts.Merge,
		fanout: orDefault(opts.Fanout, 16), bufferSize: orDefault(opts.Buffer, 128), leafSize: orDefault(opts.Leaf, 128),
		memory: orDefault(opts.Memory, 256), cacheSize: orDefault(opts.Cache, 1024)}
	if t.fanout < 4 || t.leafSize < 4 {
		return nil, errors.New("betree: Fanout and Leaf must be at least 4")
	}
	t.cache = lru.New[int64, *node](t.cacheSize)
	if err := t.fs.MkdirAll(dir); err != nil {
		return nil, err
	}
	if err := record.RemoveTemporaries(t.fs, t.path("head")); err != nil {
		return nil, err
	}
	h, found, err := sealedHead(t.fs, t.path("head"))
	if err != nil {
		return nil, err
	}
	t.gen, t.seq = h.Gen, h.Seq
	if err := withoutOthers(t.fs, dir, nodesName(h.Gen)); err != nil {
		return nil, err
	}
	if t.nodes, err = t.fs.OpenAppend(t.path(nodesName(h.Gen))); err != nil {
		return nil, err
	}
	fail := func(err error) (*Tree, error) {
		t.nodes.Close()
		if t.wal != nil {
			t.wal.Close()
		}
		return nil, err
	}
	// What lies after the size in the head is a checkpoint that was cut short.
	size, err := t.nodes.Size()
	switch {
	case err != nil:
		return fail(err)
	case size < h.Size:
		return fail(corrupt("the nodes file is %d bytes, and the head counts %d", size, h.Size))
	case size > h.Size:
		if err := errors.Join(t.nodes.Truncate(h.Size), t.nodes.Sync()); err != nil {
			return fail(err)
		}
	}
	if err := t.fs.SyncDir(dir); err != nil {
		return fail(err)
	}
	t.size, t.rootAt = h.Size, h.Root
	if found {
		if t.root, err = t.read(h.Root); err != nil {
			return fail(err)
		}
	} else {
		t.root = &node{}
	}
	var logged [][]byte
	if t.wal, logged, err = record.OpenOn(t.fs, t.path("wal")); err != nil {
		return fail(err)
	}
	for _, payload := range logged {
		var msgs []message
		if err := gobs.Decode(payload, &msgs); err != nil {
			return fail(corrupt("log: %v", err))
		}
		for len(msgs) > 0 && msgs[0].Seq <= h.Seq {
			msgs = msgs[1:]
		}
		if len(msgs) == 0 {
			continue
		}
		if msgs[0].Seq <= t.seq {
			return fail(corrupt("log: message %d after %d", msgs[0].Seq, t.seq))
		}
		if err := t.insert(msgs); err != nil {
			return fail(err)
		}
		t.seq = msgs[len(msgs)-1].Seq
	}
	if t.changed > t.memory {
		if err := t.checkpoint(); err != nil {
			return fail(err)
		}
	}
	return t, nil
}

// ANCHOR_END: open

func orDefault(n, def int) int {
	if n <= 0 {
		return def
	}
	return n
}

// A Batch is changes that are made together: after a crash all of them are
// there or none. For one key, the later change wins.
type Batch struct{ msgs []message }

// Put sets key to value.
func (b *Batch) Put(key string, value []byte) *Batch {
	b.msgs = append(b.msgs, message{Key: key, Kind: put, Value: bytes.Clone(value)})
	return b
}

// Delete removes key.
func (b *Batch) Delete(key string) *Batch {
	b.msgs = append(b.msgs, message{Key: key, Kind: del})
	return b
}

// Upsert changes key by Options.Merge, without reading it first.
func (b *Batch) Upsert(key string, arg []byte) *Batch {
	b.msgs = append(b.msgs, message{Key: key, Kind: upsert, Value: bytes.Clone(arg)})
	return b
}

// Put sets key to value.
func (t *Tree) Put(key string, value []byte) error { return t.Write(new(Batch).Put(key, value)) }

// Delete removes key, which may not be there.
func (t *Tree) Delete(key string) error { return t.Write(new(Batch).Delete(key)) }

// Upsert changes key by the merge function and arg.
func (t *Tree) Upsert(key string, arg []byte) error { return t.Write(new(Batch).Upsert(key, arg)) }

// ANCHOR: write

// Write makes the changes of a batch. They are in the log, which is on disk,
// when it returns, and in the root's buffer; no node is written until the next
// checkpoint, which happens when enough of them have changed.
func (t *Tree) Write(b *Batch) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.broken != nil {
		return t.broken
	}
	if len(b.msgs) == 0 {
		return nil
	}
	msgs := make([]message, len(b.msgs))
	copy(msgs, b.msgs)
	for i := range msgs {
		if msgs[i].Kind == upsert && t.merge == nil {
			return errNoMerge
		}
		msgs[i].Seq = t.seq + uint64(i) + 1
	}
	payload, err := gobs.Encode(msgs)
	if err != nil {
		return err
	}
	if err := t.wal.Append(payload); err != nil {
		return err
	}
	t.seq += uint64(len(msgs))
	if err := t.insert(msgs); err != nil {
		t.broken = err
		return err
	}
	if t.changed > t.memory {
		if err := t.checkpoint(); err != nil {
			return fmt.Errorf("betree: the write is in the log, but the checkpoint failed: %w", err)
		}
	}
	return nil
}

// ANCHOR_END: write

// insert puts messages, oldest first, into the root, which grows a level if it
// splits.
func (t *Tree) insert(msgs []message) error {
	if !t.root.dirty {
		t.fresh(t.root)
	}
	sorted := make([]message, len(msgs))
	copy(sorted, msgs)
	sortMessages(sorted)
	siblings, err := t.add(t.root, sorted)
	if err != nil {
		return err
	}
	if len(siblings) > 0 {
		top := t.fresh(&node{kids: []ref{{n: t.root}}})
		for _, s := range siblings {
			top.pivots = append(top.pivots, s.pivot)
			top.kids = append(top.kids, ref{n: s.n})
		}
		t.root = top
	}
	return nil
}

// Get returns the value of key, and whether there is one. The value is the
// caller's to change.
func (t *Tree) Get(key string) ([]byte, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.get(key)
}

// Scan calls visit for each key from from up to, not including, to, in order,
// until visit returns false. A to of "" means no end. The value is the caller's
// to keep. visit must not call the tree.
func (t *Tree) Scan(from, to string, visit func(key string, value []byte) bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, err := t.scan(t.root, 0, from, to, to == "", func(key string, value []byte) bool {
		return visit(key, bytes.Clone(value))
	})
	return err
}

// Checkpoint writes every change to the nodes file, so that the log is empty.
func (t *Tree) Checkpoint() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.checkpoint()
}

// Stats returns the counts of work done.
func (t *Tree) Stats() Stats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stats
}

// Levels is how many nodes a lookup passes, the root and a leaf included. All
// leaves are at one depth.
func (t *Tree) Levels() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	levels, n := 1, t.root
	for len(n.kids) > 0 {
		var err error
		if n, err = t.load(&n.kids[0]); err != nil {
			return levels
		}
		levels++
	}
	return levels
}

// Size is the length of the nodes file in bytes: the live tree, and the older
// versions of nodes that Compact would drop.
func (t *Tree) Size() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.size
}

// Close makes a checkpoint and closes the files.
func (t *Tree) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	err := t.checkpoint()
	return errors.Join(err, t.nodes.Close(), t.wal.Close())
}

// Counter is a merge function for Options.Merge that adds: the value is a count
// of 8 bytes, and an upsert adds its argument, a count made by [Int], to it.
// A key that is not there counts as zero.
func Counter(old []byte, exists bool, arg []byte) []byte {
	var sum int64
	if exists {
		sum = ToInt(old)
	}
	return Int(sum + ToInt(arg))
}

// Int is n as the 8 bytes that [Counter] counts in.
func Int(n int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(n)) }

// ToInt reads a count, which is zero if it is not 8 bytes long.
func ToInt(b []byte) int64 {
	if len(b) != 8 {
		return 0
	}
	return int64(binary.BigEndian.Uint64(b))
}

// sortMessages puts messages in the order of a buffer.
func sortMessages(msgs []message) { slices.SortFunc(msgs, compare) }
