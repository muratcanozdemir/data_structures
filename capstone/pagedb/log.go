package pagedb

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"io"
)

// lsn, a log sequence number, is a record's position in the log plus one, so
// that zero means none.
type lsn uint64

const (
	recUpdate     = iota + 1 // a transaction changed a key in a leaf
	recCompensate            // an update was undone
	recStructure             // pages were split, merged or created
	recCommit
	recEnd // a transaction has been rolled back completely
	recCheckpoint
)

type logRecord struct {
	Type uint8
	Txn  uint64
	Prev lsn // the transaction's previous record

	// Update and compensation: the leaf, and the key's value before and after.
	Page           uint32
	Key            string
	Old, New       []byte
	HadOld, HasNew bool // false means the key was, or is now, absent

	UndoNext lsn // compensation: what is left to undo

	Pages []pageImage // structure: the pages as they are afterwards

	// Checkpoint.
	Txns    []txnEntry
	Dirty   []dirtyEntry
	NextTxn uint64
}

type pageImage struct {
	ID   uint32
	Page page
}

type txnEntry struct {
	ID             uint64
	Last, UndoNext lsn
}

type dirtyEntry struct {
	Page uint32
	Rec  lsn // the first record that may be missing from the page on disk
}

const logHeader = 16 // length, CRC32, LSN

// wal is the write-ahead log. Records wait in memory until flush.
type wal struct {
	file    File
	written int64 // bytes in the file, all of them synced
	buffer  []byte
}

// openWAL reads the log, passing each record to visit, and cuts off whatever
// follows the last whole one. A crash can leave such a tail; so could damage
// further back, which this cannot tell apart.
func openWAL(file File, visit func(lsn, *logRecord)) (*wal, error) {
	w := &wal{file: file}
	for {
		r, size, err := readRecord(file, w.written)
		if err != nil {
			return nil, err
		}
		if r == nil {
			break
		}
		visit(lsn(w.written)+1, r)
		w.written += size
	}
	if err := file.Truncate(w.written); err != nil {
		return nil, err
	}
	// What was read may only have been cached: make it durable before acting.
	return w, file.Sync()
}

// readRecord returns the record at offset and its size, or nil if there is no
// whole record there.
func readRecord(file io.ReaderAt, offset int64) (*logRecord, int64, error) {
	var header [logHeader]byte
	if _, err := file.ReadAt(header[:], offset); err != nil {
		return nil, 0, ignoreEOF(err)
	}
	length := int64(binary.BigEndian.Uint32(header[:]))
	if length > 1<<24 || binary.BigEndian.Uint64(header[8:]) != uint64(offset)+1 {
		return nil, 0, nil
	}
	payload := make([]byte, length)
	if _, err := file.ReadAt(payload, offset+logHeader); err != nil {
		return nil, 0, ignoreEOF(err)
	}
	sum := crc32.Update(crc32.ChecksumIEEE(header[8:]), crc32.IEEETable, payload)
	if sum != binary.BigEndian.Uint32(header[4:]) {
		return nil, 0, nil
	}
	r := &logRecord{}
	return r, logHeader + length, gob.NewDecoder(bytes.NewReader(payload)).Decode(r)
}

func ignoreEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (w *wal) append(r *logRecord) (lsn, error) {
	var payload bytes.Buffer
	if err := gob.NewEncoder(&payload).Encode(r); err != nil {
		return 0, err
	}
	at := lsn(w.written+int64(len(w.buffer))) + 1
	var header [logHeader]byte
	binary.BigEndian.PutUint32(header[:], uint32(payload.Len()))
	binary.BigEndian.PutUint64(header[8:], uint64(at))
	sum := crc32.Update(crc32.ChecksumIEEE(header[8:]), crc32.IEEETable, payload.Bytes())
	binary.BigEndian.PutUint32(header[4:], sum)
	w.buffer = append(append(w.buffer, header[:]...), payload.Bytes()...)
	return at, nil
}

// flush makes the log durable at least as far as the record at upTo.
func (w *wal) flush(upTo lsn) error {
	if upTo == 0 || int64(upTo) <= w.written {
		return nil
	}
	if _, err := w.file.WriteAt(w.buffer, w.written); err != nil {
		return err
	}
	if err := w.file.Sync(); err != nil {
		return err
	}
	w.written, w.buffer = w.written+int64(len(w.buffer)), nil
	return nil
}

// read returns the record at position at.
func (w *wal) read(at lsn) (*logRecord, error) {
	offset := int64(at) - 1
	var source io.ReaderAt = w.file
	if offset >= w.written { // not yet flushed
		source = shifted{bytes.NewReader(w.buffer), w.written}
	}
	r, _, err := readRecord(source, offset)
	if err == nil && r == nil {
		err = errors.New("pagedb: a record is missing from the log")
	}
	return r, err
}

// shifted reads data that starts at position base.
type shifted struct {
	data io.ReaderAt
	base int64
}

func (s shifted) ReadAt(p []byte, offset int64) (int, error) {
	return s.data.ReadAt(p, offset-s.base)
}
