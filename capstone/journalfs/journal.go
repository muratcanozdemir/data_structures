package journalfs

import (
	"encoding/binary"
	"hash/crc32"
)

const (
	descMagic   = 0x64657363 // "desc"
	commitMagic = 0x636f6d74 // "comt"
	jsbMagic    = 0x6a737570 // "jsup"
)

func le32(b []byte) uint32     { return binary.LittleEndian.Uint32(b) }
func put32(b []byte, v uint32) { binary.LittleEndian.PutUint32(b, v) }

// The journal superblock says which transaction the log begins with.
func journalSuper(seq uint64) []byte {
	b := make([]byte, BlockSize)
	put32(b, jsbMagic)
	binary.LittleEndian.PutUint64(b[4:], seq)
	return b
}

// describe is the first block of a transaction: its number, and the places the
// blocks that follow are to go.
func describe(seq uint64, targets []int) []byte {
	b := make([]byte, BlockSize)
	put32(b, descMagic)
	binary.LittleEndian.PutUint64(b[4:], seq)
	put32(b[12:], uint32(len(targets)))
	for i, t := range targets {
		put32(b[16+4*i:], uint32(t))
	}
	return b
}

// sum is a checksum of the blocks of a transaction, in order.
type sum struct{ crc uint32 }

func newSum(desc []byte) *sum { return &sum{crc32.ChecksumIEEE(desc)} }
func (s *sum) add(b []byte)   { s.crc = crc32.Update(s.crc, crc32.IEEETable, b) }
func (s *sum) value() uint32  { return s.crc }

// commitRecord is the last block of a transaction. Until it is on the disk the
// transaction has not happened, and when it is, all of it has.
func commitRecord(seq uint64, n int, crc uint32) []byte {
	b := make([]byte, BlockSize)
	put32(b, commitMagic)
	binary.LittleEndian.PutUint64(b[4:], seq)
	put32(b[12:], uint32(n))
	put32(b[16:], crc)
	return b
}

// ANCHOR: recover

// recover reads the journal from its start, and applies each transaction that is
// whole: described, followed by all its blocks, and ended by a record of the
// right number whose sum matches. The first that is not whole is where the power
// went, and it and all after it are ignored.
func (f *FS) recover() error {
	jsb := f.dev.Read(journalHead)
	if le32(jsb) != jsbMagic {
		return ErrCorrupt
	}
	expect := binary.LittleEndian.Uint64(jsb[4:])
	type redo struct {
		to   int
		data []byte
	}
	var writes []redo
	pos := 0
	for pos+3 <= f.sb.journal {
		desc := f.dev.Read(2 + pos)
		n := int(le32(desc[12:]))
		if le32(desc) != descMagic || binary.LittleEndian.Uint64(desc[4:]) != expect || n < 1 || n > maxTargets || pos+n+2 > f.sb.journal {
			break
		}
		s := newSum(desc)
		var batch []redo
		ok := true
		for i := range n {
			to := int(le32(desc[16+4*i:]))
			if to < f.sb.inodeMap || to >= f.sb.blocks {
				ok = false
				break
			}
			b := f.dev.Read(2 + pos + 1 + i)
			s.add(b)
			batch = append(batch, redo{to, b})
		}
		rec := f.dev.Read(2 + pos + 1 + n)
		ok = ok && le32(rec) == commitMagic && binary.LittleEndian.Uint64(rec[4:]) == expect && int(le32(rec[12:])) == n &&
			(f.opts.careless || le32(rec[16:]) == s.value())
		if !ok {
			break
		}
		writes = append(writes, batch...)
		pos += n + 2
		expect++
		f.Stats.Replayed++
		replayed.Inc()
	}
	if len(writes) > 0 {
		for _, w := range writes {
			f.dev.Write(w.to, w.data)
		}
		f.dev.Flush() // the journal may not be emptied before this is on the disk
		f.dev.Write(journalHead, journalSuper(expect))
		f.dev.Flush()
	}
	f.seq, f.used = expect, 0
	return nil
}

// ANCHOR_END: recover
