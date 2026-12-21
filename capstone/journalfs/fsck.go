package journalfs

import (
	"bytes"
	"fmt"
	"slices"
)

// A scan walks the whole filesystem from the root and checks that what it finds
// agrees with itself: every name leads to an inode in use, every inode is
// named as many times as it says, every block belongs to one file, and the
// bitmaps say exactly what is used. It reads the disk as it is, with no help
// from the journal, which is how a filesystem without one must be checked,
// and what a journaled one is checked with in the tests.
type scan struct {
	dev      *Device
	sb       super
	fix      bool
	overlay  map[int][]byte // changes, when fixing
	problems []string

	refs  map[int]int // inode -> names found for it
	owner map[int]int // block -> inode that holds it
}

func (s *scan) block(n int) []byte {
	if b, ok := s.overlay[n]; ok {
		return slices.Clone(b)
	}
	return s.dev.Read(n)
}

func (s *scan) put(n int, b []byte) { s.overlay[n] = b }

func (s *scan) problem(format string, args ...any) {
	s.problems = append(s.problems, fmt.Sprintf(format, args...))
	repairs.Inc(fmt.Sprint(s.fix))
}

func (s *scan) inode(n int) inode {
	return decodeInode(s.block(s.sb.inodeTable + n/perBlock)[(n%perBlock)*inodeSize:])
}

func (s *scan) putInode(n int, in inode) {
	at := s.sb.inodeTable + n/perBlock
	b := s.block(at)
	in.encode(b[(n%perBlock)*inodeSize:])
	s.put(at, b)
}

// Fsck checks a filesystem, and returns what it found wrong, in words. A disk
// that has been mounted, so that its journal has been replayed, should give
// none, whatever happened to it before.
func Fsck(dev *Device) ([]string, error) {
	s, err := newScan(dev, false)
	if err != nil {
		return nil, err
	}
	s.run()
	return s.problems, nil
}

// Repair checks a filesystem and makes it consistent: names that lead nowhere
// are dropped, a block that two files claim is left to the first, link counts
// are counted again, and the bitmaps are made to say what is used. What it
// removes is gone; this is what a check of a filesystem without a journal can
// do, and it makes no promise about what the files hold. It returns what it
// found.
func Repair(dev *Device) ([]string, error) {
	s, err := newScan(dev, true)
	if err != nil {
		return nil, err
	}
	s.run()
	for n, b := range s.overlay {
		dev.Write(n, b)
	}
	dev.Flush()
	return s.problems, nil
}

func newScan(dev *Device, fix bool) (*scan, error) {
	sb, err := decodeSuper(dev.Read(0))
	if err != nil {
		return nil, err
	}
	return &scan{dev: dev, sb: sb, fix: fix, overlay: map[int][]byte{}, refs: map[int]int{}, owner: map[int]int{}}, nil
}

func (s *scan) run() {
	if root := s.inode(rootInode); root.kind != kindDir {
		s.problem("the root is not a directory")
		if s.fix {
			s.putInode(rootInode, inode{kind: kindDir, nlink: 1})
		}
	}
	s.refs[rootInode] = 1
	s.visit(rootInode)
	s.counts()
	s.bitmaps()
}

// claim records the blocks of an inode, dropping a pointer that is out of the
// disk or already held by another.
func (s *scan) claim(ino int, in *inode) {
	ok := func(blk uint32) bool {
		n := int(blk)
		if n < s.sb.dataStart || n >= s.sb.blocks {
			s.problem("inode %d points at block %d, which is not a data block", ino, n)
			return false
		}
		if o, held := s.owner[n]; held {
			s.problem("block %d belongs to inodes %d and %d", n, o, ino)
			return false
		}
		s.owner[n] = ino
		return true
	}
	for i, blk := range in.block {
		if blk != 0 && !ok(blk) && s.fix {
			in.block[i] = 0
		}
	}
	if in.indirect == 0 {
		return
	}
	if !ok(in.indirect) {
		if s.fix {
			in.indirect = 0
		}
		return
	}
	ind := s.block(int(in.indirect))
	changed := false
	for i := range pointers {
		if blk := le32(ind[4*i:]); blk != 0 && !ok(blk) && s.fix {
			put32(ind[4*i:], 0)
			changed = true
		}
	}
	if changed {
		s.put(int(in.indirect), ind)
	}
}

// blockAt is the i-th block of a file, or zero if there is none, or the disk
// does not have it: the pointers may be anything.
func (s *scan) blockAt(in *inode, i int) int {
	ok := func(n int) bool { return n >= s.sb.dataStart && n < s.sb.blocks }
	blk := 0
	if i < direct {
		blk = int(in.block[i])
	} else if ok(int(in.indirect)) && i < direct+pointers {
		blk = int(le32(s.block(int(in.indirect))[4*(i-direct):]))
	}
	if !ok(blk) {
		return 0
	}
	return blk
}

// contents reads a directory's bytes, as far as its pointers go.
func (s *scan) contents(in inode) []byte {
	var out []byte
	size := min(in.size, maxFile)
	for i := 0; uint64(len(out)) < size && i < direct+pointers; i++ {
		blk := s.blockAt(&in, i)
		if blk == 0 {
			out = append(out, make([]byte, BlockSize)...)
			continue
		}
		out = append(out, s.block(blk)...)
	}
	return out[:min(len(out), int(size))]
}

func (s *scan) visit(dir int) {
	in := s.inode(dir)
	if in.size > maxFile {
		s.problem("directory %d is %d bytes, more than a file can be", dir, in.size)
		if s.fix {
			in.size = 0
		}
	}
	s.claim(dir, &in)
	if s.fix {
		s.putInode(dir, in)
	}
	raw := s.contents(in)
	for slot := 0; (slot+1)*entrySize <= len(raw); slot++ {
		e := raw[slot*entrySize : (slot+1)*entrySize]
		ino := int(le32(e))
		if ino == 0 {
			continue
		}
		name := string(bytes.TrimRight(e[4:], "\x00"))
		drop := func(why string) {
			s.problem("directory %d, entry %q: %s", dir, name, why)
			if s.fix {
				s.removeSlot(dir, slot)
			}
		}
		if ino >= s.sb.inodes {
			drop("inode out of range")
			continue
		}
		child := s.inode(ino)
		switch {
		case child.kind != kindFile && child.kind != kindDir:
			drop("inode is not in use")
		case child.kind == kindDir && s.refs[ino] > 0:
			drop("directory named twice")
		default:
			s.refs[ino]++
			if s.refs[ino] > 1 { // a file with another name: its blocks were seen
				continue
			}
			if child.kind == kindDir {
				s.visit(ino)
				continue
			}
			if child.size > maxFile {
				s.problem("file %d is %d bytes, more than a file can be", ino, child.size)
				if s.fix {
					child.size = 0
				}
			}
			s.claim(ino, &child)
			if s.fix {
				s.putInode(ino, child)
			}
		}
	}
}

// removeSlot clears a directory entry, in the overlay.
func (s *scan) removeSlot(dir, slot int) {
	in := s.inode(dir)
	i := slot * entrySize / BlockSize
	blk := s.blockAt(&in, i)
	if blk == 0 {
		return
	}
	b := s.block(blk)
	clear(b[slot*entrySize%BlockSize : slot*entrySize%BlockSize+4])
	s.put(blk, b)
}

// counts compares each inode's link count with the names that were found.
func (s *scan) counts() {
	for ino := 1; ino < s.sb.inodes; ino++ {
		in := s.inode(ino)
		switch {
		case s.refs[ino] == 0 && in.kind != kindFree:
			s.problem("inode %d is in use and has no name", ino)
			if s.fix {
				s.putInode(ino, inode{})
			}
		case s.refs[ino] > 0 && int(in.nlink) != s.refs[ino]:
			s.problem("inode %d says %d names and has %d", ino, in.nlink, s.refs[ino])
			if s.fix {
				in.nlink = uint32(s.refs[ino])
				s.putInode(ino, in)
			}
		}
	}
}

// bitmaps compares each with what was found to be used.
func (s *scan) bitmaps() {
	im, bm := s.block(s.sb.inodeMap), s.block(s.sb.blockMap)
	for ino := 0; ino < s.sb.inodes; ino++ {
		used := ino == 0 || s.refs[ino] > 0
		if bit(im, ino) != used {
			s.problem("inode %d is %s in the bitmap, and %s", ino, say(bit(im, ino)), say(used))
			setBit(im, ino, used)
		}
	}
	for n := 0; n < s.sb.blocks; n++ {
		_, owned := s.owner[n]
		used := n < s.sb.dataStart || owned
		if bit(bm, n) != used {
			s.problem("block %d is %s in the bitmap, and %s", n, say(bit(bm, n)), say(used))
			setBit(bm, n, used)
		}
	}
	if s.fix {
		s.put(s.sb.inodeMap, im)
		s.put(s.sb.blockMap, bm)
	}
}

func say(used bool) string {
	if used {
		return "in use"
	}
	return "free"
}
