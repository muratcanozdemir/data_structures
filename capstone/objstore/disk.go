package objstore

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// shardID names one shard of one version.
type shardID struct {
	Version string `json:"version"`
	Index   int    `json:"index"`
}

// valid keeps a name from another node from reaching outside the directory.
func (id shardID) valid() bool {
	_, err := hex.DecodeString(id.Version)
	return err == nil && id.Version != "" && len(id.Version) <= 64 && id.Index >= 0 && id.Index < 256
}

// disk keeps a node's shards, one file each. It trusts nothing it reads back:
// callers check a shard against its manifest.
type disk struct{ dir string }

func (d disk) path(id shardID) string {
	return filepath.Join(d.dir, id.Version+"."+strconv.Itoa(id.Index))
}

// write returns once the shard is durable.
func (d disk) write(id shardID, data []byte) error {
	// The directory may have gone with a replaced disk.
	if err := os.MkdirAll(d.dir, 0o700); err != nil {
		return err
	}
	return record.WriteFile(d.path(id), data)
}

func (d disk) read(id shardID) ([]byte, error) { return os.ReadFile(d.path(id)) }

func (d disk) remove(id shardID) error {
	err := os.Remove(d.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (d disk) list() ([]shardID, error) {
	entries, err := os.ReadDir(d.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []shardID
	for _, e := range entries {
		version, index, _ := strings.Cut(e.Name(), ".")
		n, parseErr := strconv.Atoi(index)
		if id := (shardID{version, n}); parseErr == nil && id.valid() {
			out = append(out, id)
		}
	}
	return slices.Clip(out), err
}

// clearTemporaries removes what writes cut short by a crash left behind.
func (d disk) clearTemporaries() {
	names, _ := filepath.Glob(filepath.Join(d.dir, "*.tmp-*"))
	for _, name := range names {
		os.Remove(name)
	}
}
