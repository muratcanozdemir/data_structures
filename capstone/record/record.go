// Package record provides the two durable file operations the store needs:
// appending checksummed records, and replacing a file atomically.
package record

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
)

const headerSize = 8 // payload length, then CRC32 of the payload

// ErrCorrupt means a damaged record is followed by more data, so it cannot be
// explained by a write that was cut short.
var ErrCorrupt = errors.New("corrupt record")

// Log is an append-only file of records. After a failed write it refuses
// further writes, because the state of the file is no longer known.
type Log struct {
	file   *os.File
	broken error
}

// Open reads the records in path, cuts off a torn last record, and returns the
// log ready for appending.
func Open(path string) (*Log, [][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	var records [][]byte
	offset := 0
	for offset+headerSize <= len(data) {
		length := int(binary.BigEndian.Uint32(data[offset:]))
		end := offset + headerSize + length
		if end > len(data) {
			break
		}
		// A power cut can leave zeros where a write was going. They would read
		// as empty records with good checksums, which is why none are written.
		if length == 0 && len(bytes.TrimLeft(data[offset:], "\x00")) == 0 {
			break
		}
		payload := data[offset+headerSize : end]
		if crc32.ChecksumIEEE(payload) != binary.BigEndian.Uint32(data[offset+4:]) {
			if end < len(data) {
				return nil, nil, fmt.Errorf("%w at byte %d of %s", ErrCorrupt, offset, path)
			}
			break
		}
		records = append(records, payload)
		offset = end
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := errors.Join(file.Truncate(int64(offset)), file.Sync(), syncDir(path)); err != nil {
		file.Close()
		return nil, nil, err
	}
	return &Log{file: file}, records, nil
}

// Encode frames a payload as it is stored in a log.
func Encode(payload []byte) []byte {
	out := make([]byte, headerSize, headerSize+len(payload))
	binary.BigEndian.PutUint32(out, uint32(len(payload)))
	binary.BigEndian.PutUint32(out[4:], crc32.ChecksumIEEE(payload))
	return append(out, payload...)
}

// Append returns once the record is on disk. The payload must not be empty.
func (l *Log) Append(payload []byte) error {
	if l.broken != nil {
		return l.broken
	}
	if len(payload) == 0 {
		return errors.New("empty record")
	}
	if _, err := l.file.Write(Encode(payload)); err != nil {
		l.broken = err
	} else if err := l.file.Sync(); err != nil {
		l.broken = err
	}
	return l.broken
}

// Reset discards every record.
func (l *Log) Reset() error {
	if l.broken != nil {
		return l.broken
	}
	l.broken = errors.Join(l.file.Truncate(0), l.file.Sync())
	return l.broken
}

// Close closes the file.
func (l *Log) Close() error { return l.file.Close() }

// WriteFile replaces path so that after a crash it holds either the old content
// or all of the new. Concurrent calls for one path are safe.
func WriteFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary) // finds nothing once the rename has happened
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	return syncDir(path)
}

func syncDir(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
