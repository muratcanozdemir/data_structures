package lsm

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"hash/crc32"
	"hash/fnv"
	"io"
	"sort"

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
	meta := tableMeta{Bloom: make([]byte, max(8, len(entries)*10/8))}
	for i, entry := range entries {
		if i%indexInterval == 0 {
			meta.Index = append(meta.Index, blockStart{Key: entry.Key, Offset: len(data)})
		}
		bloomPositions(entry.Key, len(meta.Bloom)*8, func(bit int) bool {
			meta.Bloom[bit/8] |= 1 << (bit % 8)
			return true
		})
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
	metaOffset := int(binary.BigEndian.Uint64(body[len(body)-8:]))
	t := &table{name: name, dataEnd: metaOffset}
	if err := gob.NewDecoder(bytes.NewReader(body[metaOffset : len(body)-8])).Decode(&t.meta); err != nil {
		return nil, err
	}
	t.file, err = d.Open(path)
	return t, err
}

// get returns the entry for key, which may be a tombstone.
func (t *table) get(key string) (Op, bool, error) {
	present := bloomPositions(key, len(t.meta.Bloom)*8, func(bit int) bool {
		return t.meta.Bloom[bit/8]&(1<<(bit%8)) != 0
	})
	if !present {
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
	value := make([]byte, length)
	_, err = io.ReadFull(reader, value)
	return value, err
}

// bloomPositions calls visit for each bit of key, stopping if it returns false.
func bloomPositions(key string, bits int, visit func(int) bool) bool {
	hash := fnv.New64a()
	hash.Write([]byte(key))
	sum := hash.Sum64()
	first, step := sum&0xffffffff, sum>>32|1 // two hashes stand in for many
	for i := range uint64(bloomHashes) {
		if !visit(int((first + i*step) % uint64(bits))) {
			return false
		}
	}
	return true
}
