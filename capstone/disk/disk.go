// Package disk is the little of a filesystem that the durable parts of these
// systems use. OS is the real one. Mem is one in memory that knows what has
// been synced, so that a test can cut its power.
package disk

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// File is an open file. Writes go to its end.
type File interface {
	io.Writer
	io.ReaderAt
	io.Closer
	Name() string
	Sync() error
	Truncate(size int64) error
}

// FS holds files. A change to what a directory lists, by creating, renaming or
// removing, survives a power cut only once SyncDir has returned, and what is
// written to a file only once its Sync has.
type FS interface {
	ReadFile(path string) ([]byte, error)
	Open(path string) (File, error)       // for reading
	OpenAppend(path string) (File, error) // for writing, creating it if need be
	CreateTemp(dir, pattern string) (File, error)
	Rename(from, to string) error
	Remove(path string) error
	// MkdirAll creates path and the parents it lacks, and unlike the os
	// function returns only once they would survive a power cut.
	MkdirAll(path string) error
	SyncDir(dir string) error
}

// Or returns d, or OS if d is nil.
func Or(d FS) FS {
	if d == nil {
		return OS
	}
	return d
}

// OS is the operating system's filesystem.
var OS FS = system{}

type system struct{}

func (system) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }
func (system) Rename(from, to string) error         { return os.Rename(from, to) }
func (system) Remove(path string) error             { return os.Remove(path) }

func (system) Open(path string) (File, error) { return opened(os.Open(path)) }

func (system) OpenAppend(path string) (File, error) {
	return opened(os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600))
}

func (system) CreateTemp(dir, pattern string) (File, error) {
	return opened(os.CreateTemp(dir, pattern))
}

// opened keeps a nil *os.File from becoming a File that is not nil.
func opened(f *os.File, err error) (File, error) {
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (s system) MkdirAll(path string) error {
	path = filepath.Clean(path)
	parent := filepath.Dir(path)
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		// It may have been made just before a crash, and never synced.
		return s.SyncDir(parent)
	}
	if parent != path {
		if err := s.MkdirAll(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return s.SyncDir(parent)
}

func (system) SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
