// Package bptree is a read-only B+ tree in a file, built in one pass from sorted
// data. Pages are read on demand and kept in an LRU cache, and a Bloom filter
// answers most lookups of missing keys without reading any.
package bptree

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/crc32"
	"hash/fnv"
	"sort"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/lru"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

const (
	fanout      = 64 // entries per page
	cachedPages = 256
	bloomHashes = 7
)

// Pair is a key and its value.
type Pair struct {
	Key   string
	Value []byte
}

type span struct{ Offset, Length int }

// page is a leaf (Values set) or an internal node (Children set). Keys of an
// internal node are the first key under each child.
type page struct {
	Keys     []string
	Values   [][]byte
	Children []span
}

type footer struct {
	Root   span
	Leaves []span // in key order, for scans
	Bloom  []byte
	Meta   uint64
}

// Tree is safe for use by one goroutine at a time.
type Tree struct {
	file   disk.File
	size   int // of the pages, which the file ends after
	footer footer
	cache  *lru.Cache[int, *page]
	// PagesRead counts pages fetched from disk.
	PagesRead int
}

// Write builds a tree from pairs, which must be sorted by key and distinct, and
// atomically replaces path. meta is returned by Meta.
func Write(path string, pairs []Pair, meta uint64) error {
	return WriteOn(disk.OS, path, pairs, meta)
}

// WriteOn is Write on a given disk.
func WriteOn(d disk.FS, path string, pairs []Pair, meta uint64) error {
	var data bytes.Buffer
	var failed error
	emit := func(value any) span {
		var encoded bytes.Buffer
		failed = errors.Join(failed, gob.NewEncoder(&encoded).Encode(value))
		framed := binary.BigEndian.AppendUint32(nil, uint32(encoded.Len()))
		framed = binary.BigEndian.AppendUint32(framed, crc32.ChecksumIEEE(encoded.Bytes()))
		framed = append(framed, encoded.Bytes()...)
		at := span{data.Len(), len(framed)}
		data.Write(framed)
		return at
	}
	f := footer{Bloom: make([]byte, max(8, len(pairs)*10/8)), Meta: meta}
	var level []span
	var firsts []string
	for start := 0; start == 0 || start < len(pairs); start += fanout {
		var leaf page
		for _, p := range pairs[start:min(start+fanout, len(pairs))] {
			leaf.Keys, leaf.Values = append(leaf.Keys, p.Key), append(leaf.Values, p.Value)
			bloom(p.Key, len(f.Bloom)*8, func(bit int) bool { f.Bloom[bit/8] |= 1 << (bit % 8); return true })
		}
		level = append(level, emit(leaf))
		if len(leaf.Keys) > 0 {
			firsts = append(firsts, leaf.Keys[0])
		} else {
			firsts = append(firsts, "")
		}
	}
	f.Leaves = level
	for len(level) > 1 {
		var up []span
		var upFirsts []string
		for start := 0; start < len(level); start += fanout {
			end := min(start+fanout, len(level))
			up = append(up, emit(page{Keys: firsts[start:end], Children: level[start:end]}))
			upFirsts = append(upFirsts, firsts[start])
		}
		level, firsts = up, upFirsts
	}
	f.Root = level[0]
	at := emit(f)
	if failed != nil {
		return failed
	}
	out := binary.BigEndian.AppendUint64(data.Bytes(), uint64(at.Offset))
	return record.WriteFileOn(d, path, out)
}

// Open reads the footer of a tree written by Write.
func Open(path string) (*Tree, error) { return OpenOn(disk.OS, path) }

// OpenOn is Open on a given disk.
func OpenOn(d disk.FS, path string) (*Tree, error) {
	file, err := d.Open(path)
	if err != nil {
		return nil, err
	}
	t := &Tree{file: file, cache: lru.New[int, *page](cachedPages)}
	var tail [8]byte
	size, err := file.Size()
	if err == nil && size >= 8 {
		_, err = file.ReadAt(tail[:], size-8)
	}
	if err == nil {
		t.size = max(0, int(size)-8)
		offset := binary.BigEndian.Uint64(tail[:])
		if offset > uint64(t.size) {
			err = corrupt("footer at %d", offset)
		} else {
			err = t.read(span{int(offset), t.size - int(offset)}, &t.footer)
		}
	}
	if err == nil && len(t.footer.Bloom) == 0 {
		err = corrupt("no filter")
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return t, nil
}

// Meta returns the number given to Write.
func (t *Tree) Meta() uint64 { return t.footer.Meta }

// Close closes the file.
func (t *Tree) Close() error { return t.file.Close() }

// corrupt says what is wrong with a file. A page's checksum shows it is as it
// was written, not that the writer wrote something a reader can follow.
func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: bptree: "+format, append([]any{record.ErrCorrupt}, args...)...)
}

func (t *Tree) read(at span, into any) error {
	if at.Length < 8 || at.Offset < 0 || at.Length > t.size || at.Offset > t.size-at.Length {
		return corrupt("page of %d bytes at %d", at.Length, at.Offset)
	}
	framed := make([]byte, at.Length)
	if _, err := t.file.ReadAt(framed, int64(at.Offset)); err != nil {
		return err
	}
	if crc32.ChecksumIEEE(framed[8:]) != binary.BigEndian.Uint32(framed[4:]) {
		return corrupt("checksum mismatch at %d", at.Offset)
	}
	if err := gob.NewDecoder(bytes.NewReader(framed[8:])).Decode(into); err != nil {
		return corrupt("page at %d: %w", at.Offset, err)
	}
	return nil
}

func (t *Tree) page(at span) (*page, error) {
	if p, ok := t.cache.Get(at.Offset); ok {
		return p, nil
	}
	p := &page{}
	if err := t.read(at, p); err != nil {
		return nil, err
	}
	if !p.valid(at.Offset) {
		return nil, corrupt("malformed page at %d", at.Offset)
	}
	for i, v := range p.Values {
		if v == nil { // gob reads an empty value back as nil, which means absent
			p.Values[i] = []byte{}
		}
	}
	t.PagesRead++
	t.cache.Put(at.Offset, p)
	return p, nil
}

// valid reports whether p, found at offset, is a leaf or a node. Write puts
// children before their parent, so requiring it rules out cycles.
func (p *page) valid(offset int) bool {
	if p.Children == nil {
		return len(p.Values) == len(p.Keys)
	}
	for _, child := range p.Children {
		if child.Offset >= offset {
			return false
		}
	}
	return p.Values == nil && len(p.Keys) > 0 && len(p.Children) == len(p.Keys)
}

// leaf returns a page that the footer lists as a leaf.
func (t *Tree) leaf(at span) (*page, error) {
	p, err := t.page(at)
	if err == nil && p.Children != nil {
		err = corrupt("node listed as a leaf at %d", at.Offset)
	}
	return p, err
}

// child returns the index of the entry whose range holds key.
func child(keys []string, key string) int {
	return max(0, sort.Search(len(keys), func(i int) bool { return keys[i] > key })-1)
}

// Get returns the value of key.
func (t *Tree) Get(key string) ([]byte, bool, error) {
	if !bloom(key, len(t.footer.Bloom)*8, func(bit int) bool { return t.footer.Bloom[bit/8]&(1<<(bit%8)) != 0 }) {
		return nil, false, nil
	}
	p, err := t.page(t.footer.Root)
	for err == nil && p.Children != nil {
		p, err = t.page(p.Children[child(p.Keys, key)])
	}
	if err != nil {
		return nil, false, err
	}
	i := sort.SearchStrings(p.Keys, key)
	if i < len(p.Keys) && p.Keys[i] == key {
		return p.Values[i], true, nil
	}
	return nil, false, nil
}

// Scan calls visit for each pair with from <= key < to, in order.
func (t *Tree) Scan(from, to string, visit func(Pair)) error {
	// Find the leaf that could hold from, then walk the leaves to the right.
	var failed error
	start := max(0, sort.Search(len(t.footer.Leaves), func(i int) bool {
		p, err := t.leaf(t.footer.Leaves[i])
		if err != nil {
			failed = err
			return true
		}
		return len(p.Keys) > 0 && p.Keys[0] > from
	})-1)
	if failed != nil {
		return failed
	}
	for _, at := range t.footer.Leaves[start:] {
		p, err := t.leaf(at)
		if err != nil {
			return err
		}
		for i, key := range p.Keys {
			if key >= to {
				return nil
			}
			if key >= from {
				visit(Pair{key, p.Values[i]})
			}
		}
	}
	return nil
}

// All calls visit for every pair, in order.
func (t *Tree) All(visit func(Pair)) error {
	for _, at := range t.footer.Leaves {
		p, err := t.leaf(at)
		if err != nil {
			return err
		}
		for i, key := range p.Keys {
			visit(Pair{key, p.Values[i]})
		}
	}
	return nil
}

func bloom(key string, bits int, visit func(int) bool) bool {
	hash := fnv.New64a()
	hash.Write([]byte(key))
	sum := hash.Sum64()
	first, step := sum&0xffffffff, sum>>32|1
	for i := range uint64(bloomHashes) {
		if !visit(int((first + i*step) % uint64(bits))) {
			return false
		}
	}
	return true
}
