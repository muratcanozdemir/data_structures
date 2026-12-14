package lsm

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// sealTable ends body with its checksum, so that what is wrong inside it is
// what a reader has to notice.
func sealTable(body []byte) []byte {
	return binary.BigEndian.AppendUint32(bytes.Clone(body), crc32.ChecksumIEEE(body))
}

// tableBody is a table file without its checksum: entries, metadata, offset.
func tableBody(t testing.TB, entries []byte, meta tableMeta) []byte {
	out := bytes.NewBuffer(bytes.Clone(entries))
	if err := gob.NewEncoder(out).Encode(meta); err != nil {
		t.Fatal(err)
	}
	return binary.BigEndian.AppendUint64(out.Bytes(), uint64(len(entries)))
}

// readTable opens a table holding file and reads all of it that it can.
func readTable(t testing.TB, file []byte) error {
	d := disk.NewMem()
	if err := errors.Join(d.MkdirAll("/db"), record.WriteFileOn(d, "/db/table", file)); err != nil {
		t.Fatal(err)
	}
	table, err := openTable(d, "/db/table", "table")
	if err != nil {
		return err
	}
	defer table.file.Close()
	keys := []string{"", "a", "k000", "k017", "zzz"}
	for _, block := range table.meta.Index {
		keys = append(keys, block.Key)
	}
	for _, key := range keys {
		if _, _, getErr := table.get(key); getErr != nil {
			err = getErr
		}
	}
	if _, readErr := table.read(0, table.dataEnd); readErr != nil {
		err = readErr
	}
	return err
}

// Each of these has a correct checksum, as a faulty writer's file would.
func TestMalformedTables(t *testing.T) {
	entry := append(appendBytes(nil, []byte("a")), 0, 1, 'x')
	one := []blockStart{{Key: "a"}}
	filter := bytes.Repeat([]byte{0xff}, 8)
	huge := binary.AppendUvarint(nil, 1<<62)
	footer := func(offset uint64) []byte {
		return binary.BigEndian.AppendUint64([]byte("metadata"), offset)
	}
	for name, body := range map[string][]byte{
		"no room for an offset":  make([]byte, 7),
		"metadata past the end":  footer(1 << 20),
		"negative offset":        footer(1 << 63),
		"no filter":              tableBody(t, entry, tableMeta{Index: one}),
		"block past the entries": tableBody(t, entry, tableMeta{Index: []blockStart{{Key: "a", Offset: 99}}, Bloom: filter}),
		"negative block":         tableBody(t, entry, tableMeta{Index: []blockStart{{Key: "a", Offset: -1}}, Bloom: filter}),
		"blocks out of order": tableBody(t, entry, tableMeta{Index: []blockStart{{Key: "a"}, {Key: "b", Offset: 3}, {Key: "c", Offset: 1}},
			Bloom: filter, Summed: true}),
		"entry longer than the file": tableBody(t, huge, tableMeta{Index: one, Bloom: filter}),
	} {
		t.Run(name, func(t *testing.T) {
			if err := readTable(t, sealTable(body)); !errors.Is(err, record.ErrCorrupt) {
				t.Errorf("got %v, want corrupt", err)
			}
		})
	}
}

// FuzzTable checks that no table with a correct checksum crashes its reader.
func FuzzTable(f *testing.F) {
	d := disk.NewMem()
	var entries []Op
	for i := range 40 {
		entries = append(entries, Op{Key: string([]byte{'k', '0', '0' + byte(i/10), '0' + byte(i%10)}), Value: []byte("v"), Delete: i%7 == 0})
	}
	if err := errors.Join(d.MkdirAll("/db"), writeTable(d, "/db/table", entries)); err != nil {
		f.Fatal(err)
	}
	file, err := d.ReadFile("/db/table")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(file[:len(file)-4])
	f.Fuzz(func(t *testing.T, body []byte) { readTable(t, sealTable(body)) })
}
