package disk

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Mem is a filesystem in memory. It remembers what has been synced, apart from
// what has only been written, and Cut shows what a power cut could leave. It is
// safe for concurrent use.
type Mem struct {
	mu sync.Mutex
	// The names as they are now, and as they were when their directory was
	// last synced.
	now, durable map[string]*inode
	temporaries  int
	left         int // changes to go before then is called
	then         func()
}

type inode struct {
	dir          bool
	data, synced []byte
}

// NewMem returns an empty filesystem holding only "/".
func NewMem() *Mem {
	root := &inode{dir: true}
	return &Mem{now: map[string]*inode{"/": root}, durable: map[string]*inode{"/": root}}
}

// After calls then once, just after the nth change from now: a write, a sync, a
// truncation, or a change to a directory. A test can Cut the power there.
func (m *Mem) After(n int, then func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.left, m.then = n, then
}

// change does one thing that alters the disk.
func (m *Mem) change(act func() error) error {
	m.mu.Lock()
	err := act()
	var then func()
	if m.left > 0 {
		if m.left--; m.left == 0 {
			then = m.then
		}
	}
	m.mu.Unlock()
	if then != nil {
		then()
	}
	return err
}

// ANCHOR: cut

// Cut returns the disk as it might be found if the power failed now. Anything
// synced is there. Each change to a directory since its last sync is there or
// not, and of what was appended to a file since its last sync any beginning may
// remain, its end possibly as zeros. m itself is left as it was.
func (m *Mem) Cut(rng *rand.Rand) *Mem {
	m.mu.Lock()
	defer m.mu.Unlock()
	after := NewMem()
	after.temporaries = m.temporaries
	names := slices.Sorted(maps.Keys(m.now))
	for name := range m.durable {
		if m.now[name] == nil {
			names = append(names, name)
		}
	}
	slices.Sort(names) // a directory comes before what is in it
	for _, name := range names {
		file := m.now[name]
		if old := m.durable[name]; old != file && rng.IntN(2) == 0 {
			file = old
		}
		if file == nil || name == "/" || after.now[filepath.Dir(name)] == nil {
			continue
		}
		survivor := &inode{dir: file.dir, data: survive(file, rng)}
		survivor.synced = bytes.Clone(survivor.data)
		after.now[name], after.durable[name] = survivor, survivor
	}
	return after
}

// ANCHOR_END: cut

// survive picks what a file holds after the power has gone.
func survive(file *inode, rng *rand.Rand) []byte {
	tail, appended := bytes.CutPrefix(file.data, file.synced)
	switch {
	case !appended: // truncated: either length may be the one that was kept
		if rng.IntN(2) == 0 {
			return bytes.Clone(file.synced)
		}
		return bytes.Clone(file.data)
	case len(tail) == 0:
		return bytes.Clone(file.data)
	}
	kept := bytes.Clone(tail[:rng.IntN(len(tail)+1)])
	if rng.IntN(4) == 0 { // the length reached the disk, but not all the bytes
		clear(kept[rng.IntN(len(kept)+1):])
	}
	return append(bytes.Clone(file.synced), kept...)
}

func (m *Mem) lookup(op, path string) (*inode, error) {
	if file := m.now[filepath.Clean(path)]; file != nil {
		return file, nil
	}
	return nil, &fs.PathError{Op: op, Path: path, Err: fs.ErrNotExist}
}

// ReadFile implements FS.
func (m *Mem) ReadFile(path string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, err := m.lookup("read", path)
	if err != nil {
		return nil, err
	}
	return bytes.Clone(file.data), nil
}

// Open implements FS.
func (m *Mem) Open(path string) (File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, err := m.lookup("open", path)
	if err != nil {
		return nil, err
	}
	return &handle{m, file, path}, nil
}

// create adds a file or directory, whose parent must exist.
func (m *Mem) create(path string, dir bool) (*inode, error) {
	if parent := m.now[filepath.Dir(path)]; parent == nil || !parent.dir {
		return nil, &fs.PathError{Op: "create", Path: path, Err: fs.ErrNotExist}
	}
	file := &inode{dir: dir}
	m.now[path] = file
	return file, nil
}

// OpenAppend implements FS.
func (m *Mem) OpenAppend(path string) (File, error) {
	path = filepath.Clean(path)
	m.mu.Lock()
	file := m.now[path]
	m.mu.Unlock()
	if file != nil {
		return &handle{m, file, path}, nil
	}
	err := m.change(func() (err error) {
		file, err = m.create(path, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &handle{m, file, path}, nil
}

// CreateTemp implements FS.
func (m *Mem) CreateTemp(dir, pattern string) (File, error) {
	var file *inode
	var path string
	err := m.change(func() (err error) {
		m.temporaries++
		path = filepath.Join(dir, strings.Replace(pattern, "*", fmt.Sprint(m.temporaries), 1))
		file, err = m.create(path, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &handle{m, file, path}, nil
}

// Rename implements FS, for files.
func (m *Mem) Rename(from, to string) error {
	from, to = filepath.Clean(from), filepath.Clean(to)
	return m.change(func() error {
		file, err := m.lookup("rename", from)
		if err == nil {
			m.now[to] = file
			delete(m.now, from)
		}
		return err
	})
}

// Remove implements FS, for files.
func (m *Mem) Remove(path string) error {
	path = filepath.Clean(path)
	return m.change(func() error {
		_, err := m.lookup("remove", path)
		if err == nil {
			delete(m.now, path)
		}
		return err
	})
}

// MkdirAll implements FS.
func (m *Mem) MkdirAll(path string) error {
	path = filepath.Clean(path)
	if path == "/" {
		return nil
	}
	parent := filepath.Dir(path)
	if err := m.MkdirAll(parent); err != nil {
		return err
	}
	m.mu.Lock()
	exists := m.now[path] != nil
	m.mu.Unlock()
	if !exists {
		if err := m.change(func() error { _, err := m.create(path, true); return err }); err != nil {
			return err
		}
	}
	return m.SyncDir(parent)
}

// SyncDir implements FS.
func (m *Mem) SyncDir(dir string) error {
	dir = filepath.Clean(dir)
	return m.change(func() error {
		for name := range m.durable {
			if filepath.Dir(name) == dir && m.now[name] == nil {
				delete(m.durable, name)
			}
		}
		for name, file := range m.now {
			if filepath.Dir(name) == dir && name != dir {
				m.durable[name] = file
			}
		}
		return nil
	})
}

type handle struct {
	m    *Mem
	file *inode
	name string
}

func (h *handle) Name() string { return h.name }
func (h *handle) Close() error { return nil }

func (h *handle) Write(p []byte) (int, error) {
	err := h.m.change(func() error {
		h.file.data = append(h.file.data, p...)
		return nil
	})
	return len(p), err
}

func (h *handle) ReadAt(p []byte, off int64) (int, error) {
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	n := copy(p, h.file.data[min(off, int64(len(h.file.data))):])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (h *handle) Sync() error {
	return h.m.change(func() error {
		h.file.synced = bytes.Clone(h.file.data)
		return nil
	})
}

func (h *handle) Truncate(size int64) error {
	return h.m.change(func() error {
		h.file.data = h.file.data[:size:size]
		return nil
	})
}

// Rot flips one bit of one file, as a failing disk might, and returns which.
// It returns "" if no file holds anything.
func (m *Mem) Rot(rng *rand.Rand) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for _, name := range slices.Sorted(maps.Keys(m.now)) {
		if len(m.now[name].data) > 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	name := names[rng.IntN(len(names))]
	file := m.now[name]
	bit := rng.IntN(len(file.data) * 8)
	file.data = bytes.Clone(file.data)
	file.data[bit/8] ^= 1 << (bit % 8)
	if bit/8 < len(file.synced) {
		file.synced = bytes.Clone(file.synced)
		file.synced[bit/8] ^= 1 << (bit % 8)
	}
	return name
}
