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
	"path/filepath"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// A record is stored as a header (the payload's length, a CRC32 of those four
// bytes and a CRC32 of the payload), the payload, and an end marker.
const (
	headerSize = 12
	marker     = 0xA5 // not zero, so that a write cut short cannot look finished
	overhead   = headerSize + 1
)

// ErrCorrupt means a file is damaged in a way that a write cut short by a crash
// cannot explain. Nothing is thrown away or guessed at: the caller must not go
// on as if it had read what was written.
var ErrCorrupt = errors.New("corrupt file")

// Log is an append-only file of records. After a failed write it refuses
// further writes, because the state of the file is no longer known.
type Log struct {
	file   disk.File
	broken error
}

// Open reads the records in path, leaving out an unfinished last record, and
// returns the log ready for appending. What it returns is on disk: it writes the
// records out afresh, replacing the file, so a log opened a second time must not
// still be in use from the first.
func Open(path string) (*Log, [][]byte, error) { return OpenOn(disk.OS, path) }

// OpenOn is Open on a given disk.
func OpenOn(d disk.FS, path string) (*Log, [][]byte, error) {
	if err := RemoveTemporaries(d, path); err != nil {
		return nil, nil, err
	}
	data, err := d.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	records, offset, err := parse(data)
	// A log with nothing readable at its start may be in the old format.
	if len(records) == 0 && len(data) > 0 {
		if old := parseOld(data); len(old) > 0 {
			var converted []byte
			for _, payload := range old {
				converted = append(converted, Encode(payload)...)
			}
			records, offset, data, err = old, len(converted), converted, nil
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w at byte %d of %s", err, offset, path)
	}
	// After a sync has failed, what it was writing can still be read, and
	// syncing again reports success without writing it. Only writing it anew
	// makes sure of it.
	if len(data) > 0 {
		if err := WriteFileOn(d, path, data[:offset]); err != nil {
			return nil, nil, err
		}
	}
	file, err := d.OpenAppend(path)
	if err != nil {
		return nil, nil, err
	}
	if err := d.SyncDir(filepath.Dir(path)); err != nil {
		file.Close()
		return nil, nil, err
	}
	return &Log{file: file}, records, nil
}

// parse returns the records at the start of data and where they end. What
// follows is either a write that never finished, to be cut off, or damage.
func parse(data []byte) (records [][]byte, offset int, err error) {
	for offset < len(data) {
		rest := data[offset:]
		if len(rest) < headerSize {
			break
		}
		if crc32.ChecksumIEEE(rest[:4]) != binary.BigEndian.Uint32(rest[4:]) {
			// A power cut can leave zeros where a write was going.
			if zeros(rest[headerSize:]) {
				break
			}
			return records, offset, ErrCorrupt
		}
		// The length is now known to be what was written.
		length := int(binary.BigEndian.Uint32(rest))
		if length > len(rest)-overhead {
			break
		}
		payload, end := rest[headerSize:headerSize+length], rest[headerSize+length]
		if end == marker && crc32.ChecksumIEEE(payload) == binary.BigEndian.Uint32(rest[8:]) {
			records = append(records, payload)
			offset += overhead + length
			continue
		}
		if end == 0 && zeros(rest[overhead+length:]) {
			break
		}
		return records, offset, ErrCorrupt
	}
	return records, offset, nil
}

func zeros(data []byte) bool { return len(bytes.TrimLeft(data, "\x00")) == 0 }

// parseOld reads the format used before headers had their own checksum: the
// length, a CRC32 of the payload, and the payload. It returns nothing if a
// record that others follow is damaged.
func parseOld(data []byte) (records [][]byte) {
	for offset := 0; offset+8 <= len(data); {
		length := int(binary.BigEndian.Uint32(data[offset:]))
		if length == 0 || length > len(data)-offset-8 {
			break
		}
		end := offset + 8 + length
		payload := data[offset+8 : end]
		if crc32.ChecksumIEEE(payload) != binary.BigEndian.Uint32(data[offset+4:]) {
			if end < len(data) {
				return nil
			}
			break
		}
		records = append(records, payload)
		offset = end
	}
	return records
}

// Encode frames a payload as it is stored in a log.
func Encode(payload []byte) []byte {
	out := make([]byte, headerSize, overhead+len(payload))
	binary.BigEndian.PutUint32(out, uint32(len(payload)))
	binary.BigEndian.PutUint32(out[4:], crc32.ChecksumIEEE(out[:4]))
	binary.BigEndian.PutUint32(out[8:], crc32.ChecksumIEEE(payload))
	return append(append(out, payload...), marker)
}

// Append returns once the record is on disk. The payload must not be empty.
func (l *Log) Append(payload []byte) (err error) {
	defer appends.Time()(&err)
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
func WriteFile(path string, data []byte) error { return WriteFileOn(disk.OS, path, data) }

// RemoveTemporaries removes what calls of WriteFile for path left behind when a
// crash cut them short. None may be running.
func RemoveTemporaries(d disk.FS, path string) error {
	base := filepath.Base(path)
	return RemoveTemporariesIn(d, filepath.Dir(path), func(name string) bool { return name == base })
}

// RemoveTemporariesIn is RemoveTemporaries for every file of dir, there or not,
// whose name wanted accepts.
func RemoveTemporariesIn(d disk.FS, dir string, wanted func(name string) bool) error {
	names, err := d.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, name := range names {
		// Only what CreateTemp can have made: a number after the mark.
		i := strings.LastIndex(name, temporary)
		if i < 0 || !number(name[i+len(temporary):]) || !wanted(name[:i]) {
			continue
		}
		// Gone already is as good: another may be doing the same.
		if err := d.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func number(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

// temporary follows a file's name in the names of those it is written under.
const temporary = ".tmp-"

// WriteFileOn is WriteFile on a given disk.
func WriteFileOn(d disk.FS, path string, data []byte) error {
	file, err := d.CreateTemp(filepath.Dir(path), filepath.Base(path)+temporary+"*")
	if err != nil {
		return err
	}
	written := file.Name()
	defer d.Remove(written) // finds nothing once the rename has happened
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := d.Rename(written, path); err != nil {
		return err
	}
	return d.SyncDir(filepath.Dir(path))
}
