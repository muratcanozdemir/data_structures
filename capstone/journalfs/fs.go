// Package journalfs is a small filesystem with a journal, on a block device that
// can lose power: files and directories made of inodes, bitmaps and data
// blocks, and a log in which every change is written, and made safe, before it
// goes where it belongs. After a crash, a mount reads the log and finishes what
// had been promised, so the filesystem is whole without a check of the disk
// (Hagmann, 1987; the ordering rules are those of ext3 and ext4).
package journalfs

import (
	"maps"
	"slices"
	"strings"
)

// Mode says what goes through the journal.
type Mode int

const (
	// None has no journal: blocks are written to where they belong, and after a
	// crash the disk must be checked, and mended, as a whole.
	None Mode = iota
	// Writeback journals what describes the files, and not what is in them. The
	// file data is written when it suits, and a file can come back after a crash
	// as long as it was, with the wrong bytes.
	Writeback
	// Ordered journals the same, and writes file data to its place before it
	// writes the record that makes a change official. The data may be lost, but
	// the files never hold anything but what was written to them.
	Ordered
	// Data journals everything, which writes each data block twice.
	Data
)

func (m Mode) String() string {
	return [...]string{"none", "writeback", "ordered", "data"}[m]
}

// Options say how to mount.
type Options struct {
	Mode Mode
	// Async sends the blocks of a transaction and its commit record together,
	// without waiting between them, one flush fewer. The record carries a sum of
	// the blocks, and a mount that finds a sum that does not match takes the
	// transaction for one that never finished. Ordered mode must still send the
	// data before the record, and gains nothing.
	Async bool

	// Faults for the tests to put in, to see that they are found.
	careless        bool // a mount that does not check the sum
	reuseFreed      bool // a block freed by a change is given out before it commits
	skipDataBarrier bool // ordered mode that does not wait for the data
}

// Stats is what a mount has cost the device, apart from the device's own counts.
type Stats struct {
	Commits       int
	JournalWrites int // blocks written to the journal, descriptors and records too
	Checkpoints   int
	Replayed      int // transactions that the mount found whole and applied
	MountReads    int // reads of the device that the mount made
}

// FS is a mounted filesystem. It is not safe for use from more than one
// goroutine.
type FS struct {
	dev  *Device
	sb   super
	opts Options

	// The running transaction: what ops have changed since the last commit.
	meta map[int][]byte // blocks that go through the journal
	data map[int][]byte // file data, when it does not
	held map[int]bool   // blocks freed in it, not to be given out again until it commits

	// The blocks that the journal holds a copy of, since it was last emptied: a
	// replay would write them again.
	logged map[int]bool

	seq   uint64 // the number of the next transaction
	used  int    // blocks of the journal in use since it was last emptied
	Stats Stats
}

// Mkfs makes a filesystem on a blank device, with room for the given number of
// inodes and a journal of the given length in blocks.
func Mkfs(dev *Device, inodes, journal int) error {
	sb, err := geometry(dev.Len(), inodes, journal)
	if err != nil {
		return err
	}
	dev.Write(0, sb.encode())
	dev.Write(journalHead, journalSuper(1))
	im := make([]byte, BlockSize)
	setBit(im, 0, true)
	setBit(im, rootInode, true)
	dev.Write(sb.inodeMap, im)
	bm := make([]byte, BlockSize)
	for i := 0; i < sb.dataStart; i++ {
		setBit(bm, i, true)
	}
	dev.Write(sb.blockMap, bm)
	itab := make([]byte, BlockSize)
	root := inode{kind: kindDir, nlink: 1}
	root.encode(itab[rootInode*inodeSize:])
	dev.Write(sb.inodeTable, itab)
	dev.Flush()
	return nil
}

// Mount opens the filesystem, first applying whatever the journal holds.
func Mount(dev *Device, opts Options) (*FS, error) {
	before := dev.Reads
	sb, err := decodeSuper(dev.Read(0))
	if err != nil {
		return nil, err
	}
	f := &FS{dev: dev, sb: sb, opts: opts, logged: map[int]bool{}}
	f.clear()
	if err := f.recover(); err != nil {
		return nil, err
	}
	f.Stats.MountReads = dev.Reads - before
	return f, nil
}

func (f *FS) clear() {
	f.meta, f.data, f.held = map[int][]byte{}, map[int][]byte{}, map[int]bool{}
}

// limit is how many blocks one transaction may journal.
func (f *FS) limit() int {
	if f.opts.Mode == None {
		return 1 << 30
	}
	return min(maxTargets, f.sb.journal-2)
}

// get returns block n as the running transaction sees it.
func (f *FS) get(n int) []byte {
	if b, ok := f.meta[n]; ok {
		return slices.Clone(b)
	}
	if b, ok := f.data[n]; ok {
		return slices.Clone(b)
	}
	return f.dev.Read(n)
}

func (f *FS) putMeta(n int, b []byte) {
	delete(f.data, n)
	f.meta[n] = slices.Clone(b)
}

// putData is for the bytes of a file, which go through the journal only in Data
// mode.
func (f *FS) putData(n int, b []byte) {
	if f.opts.Mode == Data {
		f.putMeta(n, b)
		return
	}
	f.data[n] = slices.Clone(b)
}

type snapshot struct {
	meta, data map[int][]byte
	held       map[int]bool
}

// save and restore are what let an operation that fails, or does not fit in
// the transaction, leave no trace. A block's slice is replaced and never
// changed, so copying the maps is enough.
func (f *FS) save() snapshot {
	return snapshot{maps.Clone(f.meta), maps.Clone(f.data), maps.Clone(f.held)}
}

func (f *FS) restore(s snapshot) { f.meta, f.data, f.held = s.meta, s.data, s.held }

var errFull = ErrTooBig

// atomic runs op as a single step of a transaction: all of it takes effect, or
// none. If it would make the transaction too large, what came before is
// committed and op tried again in an empty one.
func (f *FS) atomic(op func() error) error {
	for retry := true; ; retry = false {
		s := f.save()
		err := op()
		if err == nil && len(f.meta) > f.limit() {
			err = errFull
		}
		if err == nil {
			return nil
		}
		f.restore(s)
		// A commit makes room in the transaction, and gives back the blocks
		// that it freed.
		helps := err == errFull || err == ErrNoSpace && len(f.held) > 0
		if !helps || !retry || len(f.meta)+len(f.data) == 0 {
			return err
		}
		if err := f.commit(); err != nil {
			return err
		}
	}
}

// allocBlock takes the first free data block that no uncommitted change has
// just let go of.
func (f *FS) allocBlock() (int, error) {
	bm := f.get(f.sb.blockMap)
	for n := f.sb.dataStart; n < f.sb.blocks; n++ {
		if !bit(bm, n) && (!f.held[n] || f.opts.reuseFreed) {
			setBit(bm, n, true)
			f.putMeta(f.sb.blockMap, bm)
			return n, nil
		}
	}
	return 0, ErrNoSpace
}

// freeBlock gives a block back. It cannot be given out again until the change
// commits: file data is written to its place before that, in Ordered mode, and
// a crash would then find the old file with another's bytes.
func (f *FS) freeBlock(n int) {
	bm := f.get(f.sb.blockMap)
	setBit(bm, n, false)
	f.putMeta(f.sb.blockMap, bm)
	delete(f.meta, n)
	delete(f.data, n)
	f.held[n] = true
}

func (f *FS) readInode(n int) inode {
	b := f.get(f.sb.inodeTable + n/perBlock)
	return decodeInode(b[(n%perBlock)*inodeSize:])
}

func (f *FS) writeInode(n int, in inode) {
	at := f.sb.inodeTable + n/perBlock
	b := f.get(at)
	in.encode(b[(n%perBlock)*inodeSize:])
	f.putMeta(at, b)
}

func (f *FS) allocInode(kind uint32) (int, error) {
	im := f.get(f.sb.inodeMap)
	for n := 1; n < f.sb.inodes; n++ {
		if !bit(im, n) {
			setBit(im, n, true)
			f.putMeta(f.sb.inodeMap, im)
			f.writeInode(n, inode{kind: kind, nlink: 1})
			return n, nil
		}
	}
	return 0, ErrNoSpace
}

func (f *FS) freeInode(n int) {
	im := f.get(f.sb.inodeMap)
	setBit(im, n, false)
	f.putMeta(f.sb.inodeMap, im)
	f.writeInode(n, inode{})
}

// blockAt is the i-th block of the file, or zero.
func (f *FS) blockAt(in *inode, i int) int {
	if i < direct {
		return int(in.block[i])
	}
	if in.indirect == 0 {
		return 0
	}
	b := f.get(int(in.indirect))
	return int(le32(b[4*(i-direct):]))
}

// setBlockAt records the i-th block, making the indirect block if need be.
func (f *FS) setBlockAt(in *inode, i, blk int) error {
	if i < direct {
		in.block[i] = uint32(blk)
		return nil
	}
	if in.indirect == 0 {
		n, err := f.allocBlock()
		if err != nil {
			return err
		}
		f.putMeta(n, make([]byte, BlockSize))
		in.indirect = uint32(n)
	}
	b := f.get(int(in.indirect))
	put32(b[4*(i-direct):], uint32(blk))
	f.putMeta(int(in.indirect), b)
	return nil
}

// writeAt writes p into the file at off, growing it. Blocks of a directory are
// meta data, and always go through the journal.
func (f *FS) writeAt(in *inode, off uint64, p []byte, isMeta bool) error {
	if off+uint64(len(p)) > maxFile {
		return ErrTooBig
	}
	put := f.putData
	if isMeta {
		put = f.putMeta
	}
	for len(p) > 0 {
		i, at := int(off/BlockSize), int(off%BlockSize)
		blk, fresh := f.blockAt(in, i), false
		if blk == 0 {
			n, err := f.allocBlock()
			if err != nil {
				return err
			}
			if err := f.setBlockAt(in, i, n); err != nil {
				return err
			}
			blk, fresh = n, true
		}
		var b []byte
		if fresh {
			b = make([]byte, BlockSize)
		} else {
			b = f.get(blk)
		}
		k := copy(b[at:], p)
		put(blk, b)
		p, off = p[k:], off+uint64(k)
		in.size = max(in.size, off)
	}
	return nil
}

func (f *FS) readAll(in *inode) []byte {
	out := make([]byte, 0, in.size)
	for i := 0; uint64(len(out)) < in.size; i++ {
		b := f.get(f.blockAt(in, i))
		out = append(out, b[:min(BlockSize, int(in.size)-len(out))]...)
	}
	return out
}

// freeAll empties a file.
func (f *FS) freeAll(in *inode) {
	for i := range blocksFor(in.size) {
		if blk := f.blockAt(in, i); blk != 0 {
			f.freeBlock(blk)
		}
	}
	if in.indirect != 0 {
		f.freeBlock(int(in.indirect))
	}
	*in = inode{kind: in.kind, nlink: in.nlink}
}

// ANCHOR: commit

// commit makes the running transaction permanent. In a journaled mode that is
// four steps in a fixed order: the blocks go to the journal, a barrier, a record
// that says the transaction is whole, a barrier. Only then do the blocks go
// where they belong, and if the power fails before they have all got there, a
// mount does it again from the journal.
func (f *FS) commit() error {
	if len(f.meta)+len(f.data) == 0 {
		return nil
	}
	defer f.clear()
	targets := slices.Sorted(maps.Keys(f.meta))
	dataBlocks := slices.Sorted(maps.Keys(f.data))
	if f.opts.Mode == None {
		for _, n := range slices.Sorted(maps.Keys(f.meta)) {
			f.dev.Write(n, f.meta[n])
		}
		for _, n := range dataBlocks {
			f.dev.Write(n, f.data[n])
		}
		f.dev.Flush()
		f.Stats.Commits++
		commits.Inc("none")
		return nil
	}
	// A block that was journaled, freed and given to a file is about to be
	// written without the journal, and a replay would put the old bytes back
	// over it. So the journal is emptied first. ext3 instead records that the
	// old copy is revoked.
	if f.used+len(targets)+2 > f.sb.journal || slices.ContainsFunc(dataBlocks, func(n int) bool { return f.logged[n] }) {
		f.checkpoint()
	}
	base := 2 + f.used
	ordered := f.opts.Mode == Ordered && len(dataBlocks) > 0
	if ordered { // the data first: it is not in the journal to be redone
		for _, n := range dataBlocks {
			f.dev.Write(n, f.data[n])
		}
	}
	desc := describe(f.seq, targets)
	f.dev.Write(base, desc)
	sum := newSum(desc)
	for i, n := range targets {
		f.dev.Write(base+1+i, f.meta[n])
		sum.add(f.meta[n])
	}
	if !f.opts.Async || ordered && !f.opts.skipDataBarrier {
		f.dev.Flush()
	}
	f.dev.Write(base+1+len(targets), commitRecord(f.seq, len(targets), sum.value()))
	f.dev.Flush()
	f.Stats.JournalWrites += len(targets) + 2
	f.used += len(targets) + 2
	f.seq++
	// Safe in the journal, now to the places they belong. Nothing waits for
	// these: until the journal is next emptied, a mount can do them again.
	for _, n := range targets {
		f.dev.Write(n, f.meta[n])
		f.logged[n] = true
	}
	if f.opts.Mode == Writeback {
		// The bytes of the files go last, and a sync does not return before they
		// are on the disk. Until then, the change is official and its data is not.
		for _, n := range dataBlocks {
			f.dev.Write(n, f.data[n])
		}
		if len(dataBlocks) > 0 {
			f.dev.Flush()
		}
	}
	f.Stats.Commits++
	commits.Inc(f.opts.Mode.String())
	return nil
}

// ANCHOR_END: commit

// checkpoint empties the journal, once all that is in it is where it belongs.
func (f *FS) checkpoint() {
	f.dev.Flush()
	f.dev.Write(journalHead, journalSuper(f.seq))
	f.dev.Flush()
	f.used = 0
	clear(f.logged)
	f.Stats.Checkpoints++
}

// Sync returns when every change made so far is on the disk, in the journal if
// not yet where it belongs.
func (f *FS) Sync() error { return f.commit() }

// Close syncs, and empties the journal, so that the next mount has nothing to
// replay.
func (f *FS) Close() error {
	if err := f.commit(); err != nil {
		return err
	}
	if f.opts.Mode != None && f.used > 0 {
		f.checkpoint()
	} else {
		f.dev.Flush()
	}
	return nil
}

// split cuts a path into its names.
func split(path string) ([]string, error) {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil, nil
	}
	names := strings.Split(path, "/")
	for _, n := range names {
		if err := checkName(n); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func checkName(n string) error {
	if n == "" || n == "." || n == ".." || len(n) > nameLen || strings.ContainsAny(n, "/\x00") {
		return ErrInvalid
	}
	return nil
}
