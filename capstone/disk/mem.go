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
	"syscall"
)

// Mem is a filesystem in memory. It remembers what has been synced, apart from
// what has only been written, and Cut shows what a power cut could leave. Its
// operations can be made to fail. It is safe for concurrent use.
type Mem struct {
	mu sync.Mutex
	// The names as they are now, and as they were when their directory was
	// last synced.
	now, durable map[string]*inode
	temporaries  int
	left         int // changes to go before then is called
	then         func()

	changes, reads fault
	full           bool
}

// fault is an error that one operation to come will meet.
type fault struct {
	left int // operations to go, this one included
	err  error
	then func()
}

// due counts an operation, and returns the fault if this is the one it is for.
func (f *fault) due() (then func(), err error) {
	if f.left == 0 {
		return nil, nil
	}
	if f.left--; f.left > 0 {
		return nil, nil
	}
	return f.then, f.err
}

type inode struct {
	dir          bool
	data, synced []byte
	// What a sync failed to write. It can still be read, but no later sync
	// will put it on disk: the system believes it has nothing left to do.
	lost []span
}

type span struct{ from, to int }

// onDisk is data as a sync would leave it: with zeros for what was lost.
func (file *inode) onDisk() []byte {
	out := bytes.Clone(file.data)
	for _, s := range file.lost {
		clear(out[min(s.from, len(out)):min(s.to, len(out))])
	}
	return out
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

// Fail makes the nth change from now fail with err, and then calls then, if it
// is not nil. A write that fails leaves some of its bytes; a sync that fails
// loses what it was to write, though that can still be read; anything else that
// fails is not done. n of zero withdraws a failure still to come.
func (m *Mem) Fail(n int, err error, then func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changes = fault{n, err, then}
}

// FailRead makes the nth read from now fail with err, as Fail does a change.
func (m *Mem) FailRead(n int, err error, then func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads = fault{n, err, then}
}

// SetFull says whether the disk has no space left, so that nothing can be
// written or created on it.
func (m *Mem) SetFull(full bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.full = full
}

// change does one thing that alters the disk. act is given the error that the
// change is to fail with, if it is to fail.
func (m *Mem) change(act func(fail error) error) error {
	m.mu.Lock()
	failed, fail := m.changes.due()
	err := act(fail)
	var then func()
	if m.left > 0 {
		if m.left--; m.left == 0 {
			then = m.then
		}
	}
	m.mu.Unlock()
	if failed != nil {
		failed()
	}
	if then != nil {
		then()
	}
	return err
}

// read counts a read, and returns the error it is to fail with.
func (m *Mem) read() error {
	m.mu.Lock()
	then, err := m.reads.due()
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
	data := file.onDisk()
	tail, appended := bytes.CutPrefix(data, file.synced)
	switch {
	case !appended: // truncated: either length may be the one that was kept
		if rng.IntN(2) == 0 {
			return bytes.Clone(file.synced)
		}
		return data
	case len(tail) == 0:
		return data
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
	if err := m.read(); err != nil {
		return nil, &fs.PathError{Op: "read", Path: path, Err: err}
	}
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

// ReadDir implements FS.
func (m *Mem) ReadDir(dir string) ([]string, error) {
	dir = filepath.Clean(dir)
	if err := m.read(); err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: dir, Err: err}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.lookup("readdir", dir); err != nil {
		return nil, err
	}
	names := []string{}
	for name := range m.now {
		if name != dir && filepath.Dir(name) == dir {
			names = append(names, filepath.Base(name))
		}
	}
	slices.Sort(names)
	return names, nil
}

// create adds a file or directory, whose parent must exist.
func (m *Mem) create(path string, dir bool) (*inode, error) {
	if m.full {
		return nil, &fs.PathError{Op: "create", Path: path, Err: syscall.ENOSPC}
	}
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
	err := m.change(func(fail error) (err error) {
		if fail != nil {
			return &fs.PathError{Op: "create", Path: path, Err: fail}
		}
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
	err := m.change(func(fail error) (err error) {
		if fail != nil {
			return &fs.PathError{Op: "create", Path: dir, Err: fail}
		}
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
	return m.change(func(fail error) error {
		if fail != nil {
			return &fs.PathError{Op: "rename", Path: from, Err: fail}
		}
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
	return m.change(func(fail error) error {
		if fail != nil {
			return &fs.PathError{Op: "remove", Path: path, Err: fail}
		}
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
	if !filepath.IsAbs(path) { // it would never reach the root
		return &fs.PathError{Op: "mkdir", Path: path, Err: fs.ErrInvalid}
	}
	parent := filepath.Dir(path)
	if err := m.MkdirAll(parent); err != nil {
		return err
	}
	m.mu.Lock()
	exists := m.now[path] != nil
	m.mu.Unlock()
	if !exists {
		if err := m.change(func(fail error) error {
			if fail != nil {
				return &fs.PathError{Op: "mkdir", Path: path, Err: fail}
			}
			_, err := m.create(path, true)
			return err
		}); err != nil {
			return err
		}
	}
	return m.SyncDir(parent)
}

// SyncDir implements FS.
func (m *Mem) SyncDir(dir string) error {
	dir = filepath.Clean(dir)
	return m.change(func(fail error) error {
		if fail != nil {
			return &fs.PathError{Op: "sync", Path: dir, Err: fail}
		}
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

func (h *handle) Size() (int64, error) {
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	return int64(len(h.file.data)), nil
}

func (h *handle) Write(p []byte) (n int, err error) {
	err = h.m.change(func(fail error) error {
		n = len(p)
		if h.m.full {
			fail = syscall.ENOSPC
		}
		if fail != nil {
			n /= 2
		}
		h.file.data = append(h.file.data, p[:n]...)
		if fail != nil {
			return &fs.PathError{Op: "write", Path: h.name, Err: fail}
		}
		return nil
	})
	return n, err
}

func (h *handle) ReadAt(p []byte, off int64) (int, error) {
	if err := h.m.read(); err != nil {
		return 0, &fs.PathError{Op: "read", Path: h.name, Err: err}
	}
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	n := copy(p, h.file.data[min(off, int64(len(h.file.data))):])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (h *handle) Sync() error {
	return h.m.change(func(fail error) error {
		if fail != nil {
			// Only what was appended since the last sync is waiting.
			if bytes.HasPrefix(h.file.data, h.file.synced) && len(h.file.data) > len(h.file.synced) {
				h.file.lost = append(h.file.lost, span{len(h.file.synced), len(h.file.data)})
				h.file.synced = h.file.onDisk()
			}
			return &fs.PathError{Op: "sync", Path: h.name, Err: fail}
		}
		h.file.synced = h.file.onDisk()
		return nil
	})
}

func (h *handle) Truncate(size int64) error {
	return h.m.change(func(fail error) error {
		if fail != nil {
			return &fs.PathError{Op: "truncate", Path: h.name, Err: fail}
		}
		h.file.data = h.file.data[:size:size]
		// What is written from here on is new, and owes nothing to what was lost.
		kept := h.file.lost[:0]
		for _, s := range h.file.lost {
			if s.from < int(size) {
				kept = append(kept, span{s.from, min(s.to, int(size))})
			}
		}
		h.file.lost = kept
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
	m.flip(name, rng.IntN(len(m.now[name].data)*8))
	return name
}

// Flip flips one bit of a file, counted from its start.
func (m *Mem) Flip(path string, bit int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, err := m.lookup("flip", path)
	if err == nil && bit/8 < len(file.data) {
		m.flip(filepath.Clean(path), bit)
	}
	return err
}

func (m *Mem) flip(name string, bit int) {
	file := m.now[name]
	file.data = bytes.Clone(file.data)
	file.data[bit/8] ^= 1 << (bit % 8)
	if bit/8 < len(file.synced) {
		file.synced = bytes.Clone(file.synced)
		file.synced[bit/8] ^= 1 << (bit % 8)
	}
}

// Lose removes a directory and all that is in it, for good, as a replaced disk
// would.
func (m *Mem) Lose(dir string) {
	dir = filepath.Clean(dir)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, names := range []map[string]*inode{m.now, m.durable} {
		for name := range names {
			if name == dir || strings.HasPrefix(name, dir+"/") {
				delete(names, name)
			}
		}
	}
}
