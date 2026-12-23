package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/merkle"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// file is the content and permissions of one output.
type file struct {
	Digest string      `json:"digest"`
	Mode   fs.FileMode `json:"mode"`
}

// action is the cached result of running a task with a particular key.
type action struct {
	Outputs map[string]file `json:"outputs"`
}

// effect is the one result of a task with an Undo command that still holds. An
// earlier one does not: what it did outside the workflow has been replaced.
type effect struct {
	Key    string `json:"key"`
	Action action `json:"action"`
}

// last remembers how a task was last run, to explain why it runs again.
type last struct {
	Run      string                 `json:"run"`
	Files    map[string]merkle.Hash `json:"files"` // inputs and dependency outputs
	Duration time.Duration          `json:"duration"`
}

// cache stores file contents by hash and results by key. Entries are written
// only after success and renamed into place, so an interrupted run leaves
// nothing half done behind.
type cache struct{ dir string }

var cacheDirs = []string{"objects", "actions", "effects", "last"}

func newCache(dir string) (cache, error) {
	for _, sub := range cacheDirs {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return cache{}, err
		}
	}
	return cache{dir}, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c cache) load(kind, name string, into any) bool {
	data, err := record.ReadSealedOn(disk.OS, filepath.Join(c.dir, kind, name))
	return err == nil && json.Unmarshal(data, into) == nil
}

func (c cache) store(kind, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return record.WriteSealedOn(disk.OS, filepath.Join(c.dir, kind, name), data)
}

// save copies a task's outputs into the cache.
func (c cache) save(root string, outputs []string) (action, error) {
	a := action{Outputs: map[string]file{}}
	for _, path := range outputs {
		full := filepath.Join(root, path)
		info, err := os.Stat(full)
		if err != nil {
			return a, fmt.Errorf("declared output %s was not produced", path)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return a, err
		}
		sum := digest(data)
		if err := record.WriteFile(filepath.Join(c.dir, "objects", sum), data); err != nil {
			return a, err
		}
		a.Outputs[path] = file{sum, info.Mode().Perm()}
	}
	return a, nil
}

// restore puts a cached result's files back. It reports false, so that the task
// runs again, if the cache no longer holds what it promised.
func (c cache) restore(root string, a action) bool {
	for path, want := range a.Outputs {
		full := filepath.Join(root, path)
		if data, err := os.ReadFile(full); err == nil && digest(data) == want.Digest {
			continue
		}
		data, err := os.ReadFile(filepath.Join(c.dir, "objects", filepath.Base(want.Digest)))
		if err != nil || digest(data) != want.Digest || !filepath.IsLocal(path) {
			return false
		}
		// Replacing the file, not writing into it, works on read-only outputs
		// and running programs.
		// A restore cut short by a crash is done again here.
		if os.MkdirAll(filepath.Dir(full), 0o755) != nil || record.RemoveTemporaries(disk.OS, full) != nil ||
			record.WriteFile(full, data) != nil ||
			os.Chmod(full, want.Mode) != nil {
			return false
		}
	}
	return true
}

// inputs hashes every file a task reads: its input patterns and what its
// dependencies produced.
func inputs(root string, t Task, deps []action, depNames []string) (map[string]merkle.Hash, error) {
	out := map[string]merkle.Hash{}
	for _, pattern := range t.Inputs {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("input %q matches nothing", pattern)
		}
		for _, match := range matches {
			data, err := os.ReadFile(match)
			if err != nil {
				return nil, err
			}
			name, err := filepath.Rel(root, match)
			if err != nil {
				return nil, err
			}
			out[name] = sha256.Sum256(data)
		}
	}
	// Only what a dependency produced matters, not whether it had to run: an
	// identical result lets everything after it stay cached.
	for i, a := range deps {
		for path, f := range a.Outputs {
			out[depNames[i]+":"+path] = sha256.Sum256([]byte(f.Digest + f.Mode.String()))
		}
	}
	return out, nil
}

// ANCHOR: key

// key identifies a run: the task, its command, its declared outputs and the
// Merkle root of everything read. The name keeps apart two tasks that run the
// same command for its side effects.
func key(t Task, files map[string]merkle.Hash) string {
	root := merkle.Build(files)[1]
	data, _ := json.Marshal([]any{t.Name, t.Run, t.Outputs, hex.EncodeToString(root[:])})
	return digest(data)
}

// ANCHOR_END: key

// changes lists what differs from the last run, looking only inside the Merkle
// buckets whose hashes differ.
func changes(old, new map[string]merkle.Hash) []string {
	before := merkle.Build(old)
	buckets, _ := merkle.Build(new).Diff(func(nodes []int) ([]merkle.Hash, error) {
		var out []merkle.Hash
		for _, n := range nodes {
			out = append(out, before[n])
		}
		return out, nil
	})
	names := maps.Clone(old)
	maps.Copy(names, new)
	var out []string
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if slices.Contains(buckets, merkle.Bucket(name)) && old[name] != new[name] {
			out = append(out, name)
		}
	}
	return out
}
