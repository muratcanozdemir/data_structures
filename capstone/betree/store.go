package betree

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"path/filepath"
	"sort"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/lru"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

const (
	maxDepth   = 64      // a tree this deep is a loop in a damaged file
	frameHead  = 8       // the length of a node and the checksum of it
	flushAfter = 1 << 20 // bytes a checkpoint holds before it writes them
)

// A span is where a node is in the nodes file, frame head included.
type span struct{ Offset, Length int64 }

// stored is a node as it is written. A child is where it is, not a pointer.
type stored struct {
	Keys   []string
	Values [][]byte
	Pivots []string
	Kids   []span
	Buffer []message
}

// head says which of the files holds the tree. It is replaced as a whole, and
// the tree is whatever the head names: the nodes file as far as Size, from
// the root. Nodes written after that are a checkpoint that did not finish.
type head struct {
	Gen  int    // which nodes file
	Size int64  // how much of it counts
	Root span   // the root, in it
	Seq  uint64 // the newest message that is in the tree, not only in the log
}

func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: betree: "+format, append([]any{record.ErrCorrupt}, args...)...)
}

// read fetches one node from the nodes file, and checks that it is a node that
// the tree can follow, as far as that can be told without reading the rest.
func (t *Tree) read(at span) (*node, error) {
	if at.Offset < 0 || at.Length < frameHead || at.Offset+at.Length > t.size {
		return nil, corrupt("a node at %d, %d bytes, in a file of %d", at.Offset, at.Length, t.size)
	}
	frame := make([]byte, at.Length)
	if n, err := t.nodes.ReadAt(frame, at.Offset); n < len(frame) {
		return nil, errors.Join(corrupt("short read at %d", at.Offset), err)
	}
	payload := frame[frameHead:]
	if int(binary.BigEndian.Uint32(frame)) != len(payload) || binary.BigEndian.Uint32(frame[4:]) != crc32.ChecksumIEEE(payload) {
		return nil, corrupt("a node at %d fails its checksum", at.Offset)
	}
	var s stored
	if err := gobs.Decode(payload, &s); err != nil {
		return nil, corrupt("a node at %d: %v", at.Offset, err)
	}
	n := &node{keys: s.Keys, values: s.Values, pivots: s.Pivots, buffer: s.Buffer}
	for _, k := range s.Kids {
		n.kids = append(n.kids, ref{at: k})
	}
	err := n.valid()
	for _, k := range n.kids {
		if k.at.Length < frameHead {
			err = errors.New("an internal node with a child nowhere")
		}
	}
	if err != nil {
		return nil, corrupt("a node at %d is %v", at.Offset, err)
	}
	t.stats.NodesRead++
	return n, nil
}

// valid is the shape a node must have: what keeps a search from running off
// the end of a slice.
func (n *node) valid() error {
	if len(n.kids) == 0 {
		if len(n.keys) != len(n.values) || len(n.pivots) > 0 || len(n.buffer) > 0 {
			return errors.New("a leaf with parts of an internal node")
		}
		if !sort.StringsAreSorted(n.keys) {
			return errors.New("a leaf with keys out of order")
		}
		return nil
	}
	if len(n.kids) < 2 || len(n.pivots) != len(n.kids)-1 || len(n.keys) > 0 || len(n.values) > 0 {
		return errors.New("an internal node with the wrong number of pivots")
	}
	if !sort.StringsAreSorted(n.pivots) {
		return errors.New("an internal node with pivots out of order")
	}
	for i, m := range n.buffer {
		if m.Kind > upsert || (i > 0 && compare(n.buffer[i-1], m) >= 0) {
			return errors.New("a buffer out of order")
		}
	}
	return nil
}

// load returns the node a ref leads to: the changed one if there is one, else a
// copy of what is in the file, kept in the cache.
func (t *Tree) load(r *ref) (*node, error) {
	if r.n != nil {
		return r.n, nil
	}
	if n, ok := t.cache.Get(r.at.Offset); ok {
		return n, nil
	}
	n, err := t.read(r.at)
	if err != nil {
		return nil, err
	}
	t.cache.Put(r.at.Offset, n)
	return n, nil
}

// edit returns a node that may be changed. One in the file or the cache is
// never changed, since the file does not change and others may be looking at
// it: it is copied, and the copy replaces it in its parent until the next
// checkpoint writes it out as a new node.
func (t *Tree) edit(r *ref) (*node, error) {
	n, err := t.load(r)
	if err != nil {
		return nil, err
	}
	if n.dirty {
		return n, nil
	}
	c := n.clone()
	r.at, r.n = span{}, t.fresh(c)
	return c, nil
}

// A writer collects frames and writes them to the end of a file in large
// pieces. off is where the next frame will be.
type writer struct {
	file disk.File
	off  int64
	buf  []byte
	t    *Tree
}

func (w *writer) frame(s stored) (span, error) {
	payload, err := gobs.Encode(s)
	if err != nil {
		return span{}, err
	}
	at := span{w.off, int64(frameHead + len(payload))}
	w.buf = binary.BigEndian.AppendUint32(w.buf, uint32(len(payload)))
	w.buf = binary.BigEndian.AppendUint32(w.buf, crc32.ChecksumIEEE(payload))
	w.buf = append(w.buf, payload...)
	w.off += at.Length
	w.t.stats.NodesWritten++
	w.t.stats.BytesWritten += at.Length
	if len(w.buf) >= flushAfter {
		return at, w.flush()
	}
	return at, nil
}

func (w *writer) flush() error {
	_, err := w.file.Write(w.buf)
	w.buf = w.buf[:0]
	return err
}

// finished is a node that a checkpoint has written, and the ref to it.
type finished struct {
	r  *ref
	at span
}

// ANCHOR: checkpoint

// save writes n and, before it, every changed node below it, since a parent
// holds the places of its children. A node that has not changed is not written
// again: its parent keeps pointing at the copy in the file. Nothing in memory
// changes until the checkpoint is safe, so that one that fails leaves the tree
// as it was.
func (t *Tree) save(w *writer, n *node, done *[]finished) (span, error) {
	s := stored{Keys: n.keys, Values: n.values, Pivots: n.pivots, Buffer: n.buffer}
	for i := range n.kids {
		r := &n.kids[i]
		if r.n == nil {
			s.Kids = append(s.Kids, r.at)
			continue
		}
		at, err := t.save(w, r.n, done)
		if err != nil {
			return span{}, err
		}
		*done = append(*done, finished{r, at})
		s.Kids = append(s.Kids, at)
	}
	return w.frame(s)
}

// checkpoint writes what changed since the last one, makes it the tree by
// replacing the head, and only then lets the log go: a crash before the head
// leaves the old tree and the whole log, and a crash after it leaves the new
// tree and a log whose messages are all in it, which recovery skips.
func (t *Tree) checkpoint() (err error) {
	if t.broken != nil {
		return t.broken
	}
	if !t.root.dirty {
		return nil
	}
	defer checkpoints.Time()(&err)
	defer func() {
		if err != nil {
			t.broken = err
		}
	}()
	w := &writer{file: t.nodes, off: t.size, t: t}
	var done []finished
	root, err := t.save(w, t.root, &done)
	if err == nil {
		err = w.flush()
	}
	if err == nil {
		err = t.nodes.Sync()
	}
	if err == nil {
		err = t.commit(head{t.gen, w.off, root, t.seq})
	}
	if err != nil {
		return err
	}
	for _, f := range done {
		f.r.n.dirty = false
		t.cache.Put(f.at.Offset, f.r.n)
		f.r.at, f.r.n = f.at, nil
	}
	t.root.dirty = false
	t.size, t.rootAt, t.changed = w.off, root, 0
	t.stats.Checkpoints++
	return t.wal.Reset()
}

// ANCHOR_END: checkpoint

func (t *Tree) commit(h head) error {
	data, err := gobs.Encode(h)
	if err != nil {
		return err
	}
	return record.WriteSealedOn(t.fs, t.path("head"), data)
}

func nodesName(gen int) string { return fmt.Sprintf("nodes-%d", gen) }

// Compact writes the live nodes to a new file and drops the old one, which
// holds every earlier version of every node that has changed. A crash on the
// way leaves the old file, or the new one, and Open removes the other.
func (t *Tree) Compact() (err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkpoint(); err != nil {
		return err
	}
	defer compactions.Time()(&err)
	gen := t.gen + 1
	newPath := t.path(nodesName(gen))
	file, err := t.fs.OpenAppend(newPath)
	if err == nil {
		err = t.fs.SyncDir(t.dir)
	}
	if err != nil {
		return err
	}
	w := &writer{file: file, t: t}
	root, err := t.copyNode(w, t.root, 0)
	if err == nil {
		err = w.flush()
	}
	if err == nil {
		err = file.Sync()
	}
	if err != nil {
		file.Close()
		return errors.Join(err, t.fs.Remove(newPath))
	}
	if err := t.commit(head{gen, w.off, root, t.seq}); err != nil {
		// Whether the head was replaced is not known, so neither file is safe to
		// remove, and the tree must be opened again to find out which it is.
		t.broken = err
		file.Close()
		return err
	}
	old, oldPath := t.nodes, t.path(nodesName(t.gen))
	t.nodes, t.gen, t.size, t.rootAt = file, gen, w.off, root
	t.cache = lru.New[int64, *node](t.cacheSize)
	t.root, err = t.read(root)
	if err != nil {
		t.broken = err
		return err
	}
	return errors.Join(old.Close(), t.fs.Remove(oldPath), t.fs.SyncDir(t.dir))
}

// copyNode writes n and what is below it, as they are in the file, to a new
// file. n has no changes: a checkpoint came first.
func (t *Tree) copyNode(w *writer, n *node, depth int) (span, error) {
	if depth > maxDepth {
		return span{}, corrupt("tree deeper than %d", maxDepth)
	}
	s := stored{Keys: n.keys, Values: n.values, Pivots: n.pivots, Buffer: n.buffer}
	for _, r := range n.kids {
		child, err := t.read(r.at)
		if err != nil {
			return span{}, err
		}
		at, err := t.copyNode(w, child, depth+1)
		if err != nil {
			return span{}, err
		}
		s.Kids = append(s.Kids, at)
	}
	return w.frame(s)
}

// sealedHead reads the head, and says whether there is one.
func sealedHead(d disk.FS, path string) (h head, found bool, err error) {
	data, err := record.ReadSealedOn(d, path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return h, false, nil
	case err != nil:
		return h, false, err
	}
	if err := gobs.Decode(data, &h); err != nil {
		return h, false, corrupt("head: %v", err)
	}
	if h.Gen < 0 || h.Size < 0 {
		return h, false, corrupt("head: generation %d, size %d", h.Gen, h.Size)
	}
	return h, true, nil
}

// withoutOthers removes the nodes files that the head does not name: what a
// compaction left when it was cut short, or what it left behind.
func withoutOthers(d disk.FS, dir string, keep string) error {
	names, err := d.ReadDir(dir)
	if err != nil {
		return err
	}
	var failed error
	for _, name := range names {
		if len(name) > 6 && name[:6] == "nodes-" && name != keep {
			failed = errors.Join(failed, d.Remove(filepath.Join(dir, name)))
		}
	}
	return failed
}
