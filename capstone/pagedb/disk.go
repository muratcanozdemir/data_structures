package pagedb

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
)

// File is what the engine needs of a file.
type File interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
	Truncate(size int64) error
	Close() error
}

// Disk opens files by name, creating those that do not exist.
type Disk interface {
	Open(name string) (File, error)
}

// Dir is a Disk that keeps its files in a directory.
type Dir string

// Open opens a file of the directory.
func (d Dir) Open(name string) (File, error) {
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(string(d), name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// The new file's name must be on disk too.
	dir, err := os.Open(string(d))
	if err == nil {
		err = errors.Join(dir.Sync(), dir.Close())
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// ErrCrashed is what a SimDisk returns once it has crashed.
var ErrCrashed = errors.New("the simulated machine has crashed")

const sector = 512

// SimDisk is a disk in memory that can lose power. A write is safe only once
// the file has been synced: at a crash, each one since then survives, is lost
// or is torn between sectors, as a seeded random generator decides. The same
// calls and the same seed give the same disk.
type SimDisk struct {
	// Ops counts the writes, syncs and truncations so far.
	Ops     int
	failAt  int // the value of Ops at which the machine stops; 0 for never
	crashed bool
	files   map[string]*simFile
}

type simWrite struct {
	offset   int64
	data     []byte
	truncate bool // cut the file to offset bytes
}

type simFile struct {
	disk            *SimDisk
	durable, latest []byte
	pending         []simWrite
}

// NewSimDisk returns an empty disk.
func NewSimDisk() *SimDisk { return &SimDisk{files: map[string]*simFile{}} }

// CrashAfter makes the machine stop during the n-th write, sync or truncation
// from now.
func (d *SimDisk) CrashAfter(n int) { d.failAt = d.Ops + n }

// Open returns a file of the disk.
func (d *SimDisk) Open(name string) (File, error) {
	if d.crashed {
		return nil, ErrCrashed
	}
	if d.files[name] == nil {
		d.files[name] = &simFile{disk: d}
	}
	return d.files[name], nil
}

// Crash settles what became of the unsynced writes and restarts the machine.
func (d *SimDisk) Crash(seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 0))
	for _, name := range slices.Sorted(maps.Keys(d.files)) {
		f := d.files[name]
		for _, w := range f.pending {
			switch fate := rng.IntN(3); {
			case fate == 0: // lost
			case fate == 1:
				f.durable = w.apply(f.durable)
			case !w.truncate: // torn
				for at := 0; at < len(w.data); at += sector {
					if rng.IntN(2) == 0 {
						part := simWrite{offset: w.offset + int64(at), data: w.data[at:min(at+sector, len(w.data))]}
						f.durable = part.apply(f.durable)
					}
				}
			}
		}
		f.latest, f.pending = bytes.Clone(f.durable), nil
	}
	d.crashed, d.failAt = false, 0
}

func (w simWrite) apply(data []byte) []byte {
	end := int(w.offset)
	if !w.truncate {
		end += len(w.data)
	}
	if end > len(data) {
		data = append(data, make([]byte, end-len(data))...)
	}
	if w.truncate {
		return data[:end]
	}
	copy(data[w.offset:], w.data)
	return data
}

// step counts an operation and reports whether the machine stops during it.
func (d *SimDisk) step() bool {
	d.Ops++
	d.crashed = d.crashed || d.Ops == d.failAt
	return d.crashed
}

func (f *simFile) change(w simWrite) error {
	if f.disk.crashed {
		return ErrCrashed
	}
	// The write that the crash interrupts may still reach the disk.
	f.pending = append(f.pending, w)
	f.latest = w.apply(f.latest)
	if f.disk.step() {
		return ErrCrashed
	}
	return nil
}

func (f *simFile) WriteAt(p []byte, offset int64) (int, error) {
	if err := f.change(simWrite{offset: offset, data: bytes.Clone(p)}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (f *simFile) Truncate(size int64) error {
	return f.change(simWrite{offset: size, truncate: true})
}

func (f *simFile) Sync() error {
	if f.disk.crashed || f.disk.step() {
		return ErrCrashed
	}
	for _, w := range f.pending {
		f.durable = w.apply(f.durable)
	}
	f.pending = nil
	return nil
}

func (f *simFile) ReadAt(p []byte, offset int64) (int, error) {
	if f.disk.crashed {
		return 0, ErrCrashed
	}
	if offset >= int64(len(f.latest)) {
		return 0, io.EOF
	}
	n := copy(p, f.latest[offset:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *simFile) Close() error { return nil }
