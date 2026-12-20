package record

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

// A sealed file is magic, a CRC32 of the content, and the content. The magic
// starts with a zero, which neither gob nor JSON nor a file name does.
const magic = "\x00sm1"

// Seal returns content with a checksum in front of it.
func Seal(content []byte) []byte {
	out := binary.BigEndian.AppendUint32([]byte(magic), crc32.ChecksumIEEE(content))
	return append(out, content...)
}

// Unseal returns the content of a sealed file. A file from before files were
// sealed is returned as it is, for the caller to make sense of.
func Unseal(file []byte) (_ []byte, err error) {
	defer func() {
		if err != nil {
			damaged.Inc()
		}
	}()
	differ := 0
	for i := range min(len(file), len(magic)) {
		if file[i] != magic[i] {
			differ++
		}
	}
	switch {
	case len(file) < len(magic) || differ > 1:
		return file, nil
	case differ == 1 || len(file) < len(magic)+4:
		return nil, ErrCorrupt
	}
	content := file[len(magic)+4:]
	if crc32.ChecksumIEEE(content) != binary.BigEndian.Uint32(file[len(magic):]) {
		return nil, ErrCorrupt
	}
	return bytes.Clone(content), nil
}

// ReadSealedOn reads a file written by WriteSealedOn.
func ReadSealedOn(d disk.FS, path string) ([]byte, error) {
	file, err := d.ReadFile(path)
	if err != nil {
		return nil, err
	}
	content, err := Unseal(file)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, path)
	}
	return content, nil
}

// WriteSealedOn is WriteFileOn with a checksum, so that damage is noticed.
func WriteSealedOn(d disk.FS, path string, content []byte) error {
	return WriteFileOn(d, path, Seal(content))
}
