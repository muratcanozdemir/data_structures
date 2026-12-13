package pagedb

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/crc32"
	"maps"
	"slices"
)

// PageSize is the number of bytes a page takes on disk.
const PageSize = 4096

const (
	pageFree = iota
	pageMeta // page 0
	pageLeaf
	pageInternal
)

// page is one node of the tree, or the page that describes it.
type page struct {
	LSN  lsn // the last record applied to this page
	Kind uint8

	Keys     []string
	Values   [][]byte // leaf: one for each key
	Children []uint32 // internal: one more than keys

	// Meta page.
	Root, Free, Count uint32 // Free heads the list of free pages
	Order             int    // most keys in a node

	Next uint32 // free page: the next one
}

var errDamaged = errors.New("pagedb: damaged page")

// encodePage frames a page as CRC32, length and content, padded to PageSize.
func encodePage(p *page) ([]byte, error) {
	var content bytes.Buffer
	if err := gob.NewEncoder(&content).Encode(p); err != nil {
		return nil, err
	}
	if content.Len() > PageSize-8 {
		return nil, fmt.Errorf("pagedb: a page of %d bytes does not fit", content.Len())
	}
	out := make([]byte, PageSize)
	binary.BigEndian.PutUint32(out[4:], uint32(content.Len()))
	copy(out[8:], content.Bytes())
	binary.BigEndian.PutUint32(out, crc32.ChecksumIEEE(out[4:8+content.Len()]))
	return out, nil
}

// decodePage reads a page. One that was never written is all zeros.
func decodePage(data []byte) (*page, error) {
	p := &page{}
	length := binary.BigEndian.Uint32(data[4:])
	if length == 0 && binary.BigEndian.Uint32(data) == 0 {
		return p, nil
	}
	if length > PageSize-8 || crc32.ChecksumIEEE(data[4:8+length]) != binary.BigEndian.Uint32(data) {
		return nil, errDamaged
	}
	if err := gob.NewDecoder(bytes.NewReader(data[8 : 8+length])).Decode(p); err != nil {
		return nil, err
	}
	p.fix()
	return p, nil
}

// fix undoes gob reading an empty value back as nil.
func (p *page) fix() {
	for i, v := range p.Values {
		if v == nil {
			p.Values[i] = []byte{}
		}
	}
}

type frame struct {
	id    uint32
	page  *page
	dirty bool
	rec   lsn // of a dirty page: the first change not yet on disk
	pins  int
	used  uint64
}

// pool holds a fixed number of pages in memory. A page may be written out while
// the transaction that changed it is still running ("steal"), and need not be
// written when it commits ("no force"): the log covers both.
type pool struct {
	file, journal File
	log           *wal
	frames        map[uint32]*frame
	capacity      int
	clock         uint64
}

// get returns page id, pinned: it stays in memory until released.
func (p *pool) get(id uint32) (*frame, error) {
	f := p.frames[id]
	if f == nil {
		if len(p.frames) >= p.capacity {
			if err := p.evict(); err != nil {
				return nil, err
			}
		}
		data := make([]byte, PageSize)
		if _, err := p.file.ReadAt(data, int64(id)*PageSize); ignoreEOF(err) != nil {
			return nil, err
		}
		content, err := decodePage(data)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", id, err)
		}
		f = &frame{id: id, page: content}
		p.frames[id] = f
	}
	p.clock++
	f.pins, f.used = f.pins+1, p.clock
	return f, nil
}

func (f *frame) release() { f.pins-- }

// changed records that the change logged at position at has been made to f.
func (f *frame) changed(at lsn) {
	if !f.dirty {
		f.dirty, f.rec = true, at
	}
	f.page.LSN = at
}

// evict drops the unpinned page that was used longest ago.
func (p *pool) evict() error {
	var victim *frame
	for _, f := range p.frames {
		if f.pins == 0 && (victim == nil || f.used < victim.used) {
			victim = f
		}
	}
	if victim == nil {
		return errors.New("pagedb: every page in the pool is pinned")
	}
	if victim.dirty {
		if err := p.write(victim); err != nil {
			return err
		}
	}
	delete(p.frames, victim.id)
	return nil
}

// write puts a page on disk. The log goes first, so that the change can be
// undone or redone. The page goes to the journal before its place, so that a
// torn write of either leaves one good copy.
func (p *pool) write(f *frame) error {
	if err := p.log.flush(f.page.LSN); err != nil {
		return err
	}
	data, err := encodePage(f.page)
	if err != nil {
		return err
	}
	entry := append(binary.BigEndian.AppendUint32(nil, f.id), data...)
	if _, err := p.journal.WriteAt(entry, 0); err != nil {
		return err
	}
	if err := p.journal.Sync(); err != nil {
		return err
	}
	if _, err := p.file.WriteAt(data, int64(f.id)*PageSize); err != nil {
		return err
	}
	if err := p.file.Sync(); err != nil {
		return err
	}
	f.dirty = false
	return nil
}

// repair restores the journalled page if a crash tore it.
func (p *pool) repair() (bool, error) {
	entry := make([]byte, 4+PageSize)
	if _, err := p.journal.ReadAt(entry, 0); err != nil {
		return false, ignoreEOF(err)
	}
	if _, err := decodePage(entry[4:]); err != nil {
		return false, nil // the journal was torn, so the page was not touched
	}
	offset := int64(binary.BigEndian.Uint32(entry)) * PageSize
	data := make([]byte, PageSize)
	if _, err := p.file.ReadAt(data, offset); ignoreEOF(err) != nil {
		return false, err
	}
	if _, err := decodePage(data); err == nil {
		return false, nil
	}
	if _, err := p.file.WriteAt(entry[4:], offset); err != nil {
		return false, err
	}
	return true, p.file.Sync()
}

// dirty lists the pages that differ from the disk, in order.
func (p *pool) dirty() []dirtyEntry {
	var out []dirtyEntry
	for _, id := range slices.Sorted(maps.Keys(p.frames)) {
		if f := p.frames[id]; f.dirty {
			out = append(out, dirtyEntry{id, f.rec})
		}
	}
	return out
}
