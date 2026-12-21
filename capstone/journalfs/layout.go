package journalfs

import (
	"encoding/binary"
	"errors"
)

// The disk, in blocks:
//
//	0              superblock
//	1              journal superblock
//	2 .. 2+J-1     the journal
//	then           inode bitmap, block bitmap (one block each), inode table
//	then           data
const (
	magic       = 0x6a667331 // "jfs1"
	inodeSize   = 64
	perBlock    = BlockSize / inodeSize
	direct      = 8
	pointers    = BlockSize / 4
	maxFile     = (direct + pointers) * BlockSize
	entrySize   = 32
	nameLen     = entrySize - 4
	maxBlocks   = BlockSize * 8 // what one bitmap block can say
	rootInode   = 1
	kindFree    = 0
	kindFile    = 1
	kindDir     = 2
	maxTargets  = (BlockSize - 20) / 4 // blocks that one descriptor can name
	journalHead = 1
)

var (
	ErrNotFound = errors.New("journalfs: no such file or directory")
	ErrExists   = errors.New("journalfs: file exists")
	ErrNotDir   = errors.New("journalfs: not a directory")
	ErrIsDir    = errors.New("journalfs: is a directory")
	ErrNotEmpty = errors.New("journalfs: directory not empty")
	ErrNoSpace  = errors.New("journalfs: no space left")
	ErrTooBig   = errors.New("journalfs: file or operation too big")
	ErrInvalid  = errors.New("journalfs: invalid argument")
	ErrCorrupt  = errors.New("journalfs: not a filesystem, or damaged")
)

// super is block 0.
type super struct {
	blocks, inodes, journal                   int
	inodeMap, blockMap, inodeTable, dataStart int
}

func geometry(blocks, inodes, journal int) (super, error) {
	if inodes < perBlock || inodes%perBlock != 0 || inodes > maxBlocks || journal < 4 || blocks > maxBlocks {
		return super{}, ErrInvalid
	}
	s := super{blocks: blocks, inodes: inodes, journal: journal}
	s.inodeMap = 2 + journal
	s.blockMap = s.inodeMap + 1
	s.inodeTable = s.blockMap + 1
	s.dataStart = s.inodeTable + inodes/perBlock
	if s.dataStart+8 > blocks {
		return super{}, ErrInvalid
	}
	return s, nil
}

func (s super) encode() []byte {
	b := make([]byte, BlockSize)
	binary.LittleEndian.PutUint32(b[0:], magic)
	binary.LittleEndian.PutUint32(b[4:], uint32(s.blocks))
	binary.LittleEndian.PutUint32(b[8:], uint32(s.inodes))
	binary.LittleEndian.PutUint32(b[12:], uint32(s.journal))
	return b
}

func decodeSuper(b []byte) (super, error) {
	if binary.LittleEndian.Uint32(b) != magic {
		return super{}, ErrCorrupt
	}
	s, err := geometry(int(binary.LittleEndian.Uint32(b[4:])), int(binary.LittleEndian.Uint32(b[8:])), int(binary.LittleEndian.Uint32(b[12:])))
	if err != nil {
		return super{}, ErrCorrupt
	}
	return s, nil
}

// inode is 64 bytes: what a file is, apart from its name.
type inode struct {
	kind     uint32
	nlink    uint32 // how many directory entries name it
	size     uint64
	block    [direct]uint32
	indirect uint32
}

func (in *inode) encode(b []byte) {
	binary.LittleEndian.PutUint32(b[0:], in.kind)
	binary.LittleEndian.PutUint32(b[4:], in.nlink)
	binary.LittleEndian.PutUint64(b[8:], in.size)
	for i, p := range in.block {
		binary.LittleEndian.PutUint32(b[16+4*i:], p)
	}
	binary.LittleEndian.PutUint32(b[16+4*direct:], in.indirect)
}

func decodeInode(b []byte) (in inode) {
	in.kind = binary.LittleEndian.Uint32(b[0:])
	in.nlink = binary.LittleEndian.Uint32(b[4:])
	in.size = binary.LittleEndian.Uint64(b[8:])
	for i := range in.block {
		in.block[i] = binary.LittleEndian.Uint32(b[16+4*i:])
	}
	in.indirect = binary.LittleEndian.Uint32(b[16+4*direct:])
	return in
}

func bit(b []byte, i int) bool { return b[i/8]&(1<<(i%8)) != 0 }

func setBit(b []byte, i int, on bool) {
	if on {
		b[i/8] |= 1 << (i % 8)
	} else {
		b[i/8] &^= 1 << (i % 8)
	}
}

func blocksFor(size uint64) int { return int((size + BlockSize - 1) / BlockSize) }
