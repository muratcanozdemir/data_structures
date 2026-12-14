package lsm

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"hash/crc32"
	"io"
	"sort"

	"github.com/muratcanozdemir/data_structures/capstone/bloom"
	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// An SSTable file is: sorted entries, then a gob-encoded tableMeta, then a
// footer holding the metadata offset and a checksum of everything before it.

const (
	indexInterval = 16 // keys per block of the sparse index
	footerSize    = 12
	bloomHashes   = 7
)

type blockStart struct {
	Key    string
	Offset int
	Sum    uint32 // CRC32 of the block
}

type tableMeta struct {
	Index  []blockStart
	Bloom  []byte
	Summed bool // tables written before blocks had checksums have none
}

type table struct {
	name    string
	file    disk.File
	meta    tableMeta
	dataEnd int
}

func writeTable(d disk.FS, path string, entries []Op) error {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Key < entries[j].Key })
	var data []byte
	filter := bloom.Load(make([]byte, max(8, len(entries)*10/8)), bloomHashes)
	meta := tableMeta{Bloom: filter.Bytes()}
	for i, entry := range entries {
		if i%indexInterval == 0 {
			meta.Index = append(meta.Index, blockStart{Key: entry.Key, Offset: len(data)})
		}
		filter.Add(entry.Key)
		data = appendBytes(data, []byte(entry.Key))
		if entry.Delete {
			data = append(data, 1)
		} else {
			data = append(data, 0)
		}
		data = appendBytes(data, entry.Value)
	}
	meta.Summed = true
	for i := range meta.Index {
		end := len(data)
		if i+1 < len(meta.Index) {
			end = meta.Index[i+1].Offset
		}
		meta.Index[i].Sum = crc32.ChecksumIEEE(data[meta.Index[i].Offset:end])
	}
	buffer := bytes.NewBuffer(data)
	metaOffset := buffer.Len()
	if err := gob.NewEncoder(buffer).Encode(meta); err != nil {
		return err
	}
	out := binary.BigEndian.AppendUint64(buffer.Bytes(), uint64(metaOffset))
	out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out))
	return record.WriteFileOn(d, path, out)
}

func openTable(d disk.FS, path, name string) (*table, error) {
	data, err := d.ReadFile(path)
	if err != nil {
		return nil, err
	}
	corrupt := fmt.Errorf("%w: table %s", record.ErrCorrupt, path)
	if len(data) < footerSize {
		return nil, corrupt
	}
	body, sum := data[:len(data)-4], binary.BigEndian.Uint32(data[len(data)-4:])
	if crc32.ChecksumIEEE(body) != sum {
		return nil, corrupt
	}
	// The checksum shows the file is as it was written, not that the writer
	// wrote something a reader can follow.
	body, footer := body[:len(body)-8], body[len(body)-8:]
	offset := binary.BigEndian.Uint64(footer)
	if offset > uint64(len(body)) {
		return nil, corrupt
	}
	t := &table{name: name, dataEnd: int(offset)}
	if err := gob.NewDecoder(bytes.NewReader(body[offset:])).Decode(&t.meta); err != nil {
		return nil, fmt.Errorf("%w: %w", corrupt, err)
	}
	if !t.meta.valid(t.dataEnd) {
		return nil, corrupt
	}
	t.file, err = d.Open(path)
	return t, err
}

// valid reports whether there is a filter, and the blocks are in order and
// within the dataEnd bytes of entries.
func (m tableMeta) valid(dataEnd int) bool {
	previous := -1
	for _, block := range m.Index {
		if block.Offset <= previous || block.Offset >= dataEnd {
			return false
		}
		previous = block.Offset
	}
	return len(m.Bloom) > 0
}

// get returns the entry for key, which may be a tombstone.
func (t *table) get(key string) (Op, bool, error) {
	if !bloom.Load(t.meta.Bloom, bloomHashes).Contains(key) {
		return Op{}, false, nil
	}
	// The block that could hold key is the last one starting at or before it.
	block := sort.Search(len(t.meta.Index), func(i int) bool { return t.meta.Index[i].Key > key }) - 1
	if block < 0 {
		return Op{}, false, nil
	}
	end := t.dataEnd
	if block+1 < len(t.meta.Index) {
		end = t.meta.Index[block+1].Offset
	}
	entries, err := t.read(t.meta.Index[block].Offset, end)
	if err != nil {
		return Op{}, false, err
	}
	for _, entry := range entries {
		if entry.Key == key {
			return entry, true, nil
		}
	}
	return Op{}, false, nil
}

func (t *table) read(from, to int) ([]Op, error) {
	data := make([]byte, to-from)
	if _, err := t.file.ReadAt(data, int64(from)); err != nil {
		return nil, err
	}
	if err := t.check(data, from); err != nil {
		return nil, err
	}
	entries, err := parseEntries(data)
	if err != nil {
		return nil, fmt.Errorf("%w: table %s, entries at %d: %w", record.ErrCorrupt, t.name, from, err)
	}
	return entries, nil
}

func parseEntries(data []byte) ([]Op, error) {
	reader := bytes.NewReader(data)
	var entries []Op
	for reader.Len() > 0 {
		key, err := readBytes(reader)
		if err != nil {
			return nil, err
		}
		flag, err := reader.ReadByte()
		if err != nil {
			return nil, err
		}
		value, err := readBytes(reader)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Op{Key: string(key), Value: value, Delete: flag == 1})
	}
	return entries, nil
}

// check compares the blocks in data, which starts at offset from, with their
// checksums: the disk may have changed under an open table.
func (t *table) check(data []byte, from int) error {
	if !t.meta.Summed {
		return nil
	}
	for i, block := range t.meta.Index {
		end := t.dataEnd
		if i+1 < len(t.meta.Index) {
			end = t.meta.Index[i+1].Offset
		}
		if block.Offset < from || end > from+len(data) {
			continue
		}
		if crc32.ChecksumIEEE(data[block.Offset-from:end-from]) != block.Sum {
			return fmt.Errorf("%w: table %s, block at %d", record.ErrCorrupt, t.name, block.Offset)
		}
	}
	return nil
}

func appendBytes(out, value []byte) []byte {
	return append(binary.AppendUvarint(out, uint64(len(value))), value...)
}

func readBytes(reader *bytes.Reader) ([]byte, error) {
	length, err := binary.ReadUvarint(reader)
	if err != nil {
		return nil, err
	}
	// Checked first, so that a wrong length cannot ask for any amount of memory.
	if length > uint64(reader.Len()) {
		return nil, io.ErrUnexpectedEOF
	}
	value := make([]byte, length)
	_, err = io.ReadFull(reader, value)
	return value, err
}
