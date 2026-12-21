package journalfs

import (
	"bytes"
	"slices"
	"strings"
)

// A directory is a file of 32-byte entries: an inode number, zero for a slot
// that is free, and a name.
type entry struct {
	slot int
	ino  int
	name string
}

func (f *FS) entries(dir int) []entry {
	in := f.readInode(dir)
	raw := f.readAll(&in)
	var out []entry
	for slot := 0; slot*entrySize < len(raw); slot++ {
		e := raw[slot*entrySize : (slot+1)*entrySize]
		if ino := int(le32(e)); ino != 0 {
			out = append(out, entry{slot, ino, string(bytes.TrimRight(e[4:], "\x00"))})
		}
	}
	return out
}

func (f *FS) lookup(dir int, name string) (entry, bool) {
	for _, e := range f.entries(dir) {
		if e.name == name {
			return e, true
		}
	}
	return entry{}, false
}

func (f *FS) addEntry(dir int, name string, ino int) error {
	in := f.readInode(dir)
	slot := int(in.size / entrySize)
	taken := map[int]bool{}
	for _, e := range f.entries(dir) {
		taken[e.slot] = true
	}
	for s := range slot {
		if !taken[s] {
			slot = s
			break
		}
	}
	e := make([]byte, entrySize)
	put32(e, uint32(ino))
	copy(e[4:], name)
	if err := f.writeAt(&in, uint64(slot)*entrySize, e, true); err != nil {
		return err
	}
	f.writeInode(dir, in)
	return nil
}

func (f *FS) dropEntry(dir int, e entry) {
	in := f.readInode(dir)
	if err := f.writeAt(&in, uint64(e.slot)*entrySize, make([]byte, entrySize), true); err != nil {
		panic(err) // the slot is inside the file
	}
	f.writeInode(dir, in)
}

// walk finds the directory a path ends in and the name last in it.
func (f *FS) walk(path string) (dir int, name string, err error) {
	names, err := split(path)
	if err != nil || len(names) == 0 {
		return 0, "", cmpErr(err)
	}
	dir = rootInode
	for _, n := range names[:len(names)-1] {
		e, ok := f.lookup(dir, n)
		if !ok {
			return 0, "", ErrNotFound
		}
		if f.readInode(e.ino).kind != kindDir {
			return 0, "", ErrNotDir
		}
		dir = e.ino
	}
	return dir, names[len(names)-1], nil
}

func cmpErr(err error) error {
	if err != nil {
		return err
	}
	return ErrInvalid
}

// resolve finds the inode a path names; the empty path is the root.
func (f *FS) resolve(path string) (int, error) {
	names, err := split(path)
	if err != nil {
		return 0, err
	}
	ino := rootInode
	for _, n := range names {
		if f.readInode(ino).kind != kindDir {
			return 0, ErrNotDir
		}
		e, ok := f.lookup(ino, n)
		if !ok {
			return 0, ErrNotFound
		}
		ino = e.ino
	}
	return ino, nil
}

func (f *FS) make(path string, kind uint32) error {
	return f.atomic(func() error {
		dir, name, err := f.walk(path)
		if err != nil {
			return err
		}
		if _, ok := f.lookup(dir, name); ok {
			return ErrExists
		}
		ino, err := f.allocInode(kind)
		if err != nil {
			return err
		}
		return f.addEntry(dir, name, ino)
	})
}

// Mkdir makes a directory; its parent must exist.
func (f *FS) Mkdir(path string) error { return f.make(path, kindDir) }

// Create makes an empty file.
func (f *FS) Create(path string) error { return f.make(path, kindFile) }

// WriteFile makes the file hold exactly data, making it if need be. The old
// blocks are let go and new ones written, so a crash finds the old contents or
// the new, not a mixture.
func (f *FS) WriteFile(path string, data []byte) error {
	return f.atomic(func() error {
		dir, name, err := f.walk(path)
		if err != nil {
			return err
		}
		e, ok := f.lookup(dir, name)
		if !ok {
			ino, err := f.allocInode(kindFile)
			if err != nil {
				return err
			}
			if err := f.addEntry(dir, name, ino); err != nil {
				return err
			}
			e.ino = ino
		}
		in := f.readInode(e.ino)
		if in.kind != kindFile {
			return ErrIsDir
		}
		f.freeAll(&in)
		if err := f.writeAt(&in, 0, data, false); err != nil {
			return err
		}
		f.writeInode(e.ino, in)
		return nil
	})
}

// Append adds data to the end of an existing file.
func (f *FS) Append(path string, data []byte) error {
	return f.atomic(func() error {
		ino, err := f.resolve(path)
		if err != nil {
			return err
		}
		in := f.readInode(ino)
		if in.kind != kindFile {
			return ErrIsDir
		}
		if err := f.writeAt(&in, in.size, data, false); err != nil {
			return err
		}
		f.writeInode(ino, in)
		return nil
	})
}

// ReadFile returns the contents of a file.
func (f *FS) ReadFile(path string) ([]byte, error) {
	ino, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	in := f.readInode(ino)
	if in.kind != kindFile {
		return nil, ErrIsDir
	}
	return f.readAll(&in), nil
}

// unlink drops one name of an inode, and the inode with the last.
func (f *FS) unlink(ino int) {
	in := f.readInode(ino)
	if in.nlink--; in.nlink > 0 {
		f.writeInode(ino, in)
		return
	}
	f.freeAll(&in)
	f.freeInode(ino)
}

// Remove deletes a file, or a directory that is empty.
func (f *FS) Remove(path string) error {
	return f.atomic(func() error {
		dir, name, err := f.walk(path)
		if err != nil {
			return err
		}
		e, ok := f.lookup(dir, name)
		if !ok {
			return ErrNotFound
		}
		if f.readInode(e.ino).kind == kindDir && len(f.entries(e.ino)) > 0 {
			return ErrNotEmpty
		}
		f.dropEntry(dir, e)
		f.unlink(e.ino)
		return nil
	})
}

// Rename moves a file or directory, replacing a file that is at the new name.
// Both names change in one transaction, so a crash leaves it at one name or the
// other and never at both or neither.
func (f *FS) Rename(from, to string) error {
	return f.atomic(func() error {
		sd, sn, err := f.walk(from)
		if err != nil {
			return err
		}
		td, tn, err := f.walk(to)
		if err != nil {
			return err
		}
		src, ok := f.lookup(sd, sn)
		if !ok {
			return ErrNotFound
		}
		if strings.HasPrefix(strings.Trim(to, "/")+"/", strings.Trim(from, "/")+"/") {
			return ErrInvalid // a directory into itself, or the same name
		}
		isDir := f.readInode(src.ino).kind == kindDir
		if old, ok := f.lookup(td, tn); ok {
			if isDir || f.readInode(old.ino).kind == kindDir {
				return ErrExists
			}
			f.dropEntry(td, old)
			f.unlink(old.ino)
		}
		if err := f.addEntry(td, tn, src.ino); err != nil {
			return err
		}
		src, _ = f.lookup(sd, sn) // the entry may have moved with the directory's blocks
		f.dropEntry(sd, src)
		return nil
	})
}

// Link gives a file a second name.
func (f *FS) Link(old, name string) error {
	return f.atomic(func() error {
		ino, err := f.resolve(old)
		if err != nil {
			return err
		}
		in := f.readInode(ino)
		if in.kind != kindFile {
			return ErrIsDir
		}
		dir, n, err := f.walk(name)
		if err != nil {
			return err
		}
		if _, ok := f.lookup(dir, n); ok {
			return ErrExists
		}
		if err := f.addEntry(dir, n, ino); err != nil {
			return err
		}
		in.nlink++
		f.writeInode(ino, in)
		return nil
	})
}

// Info is what Stat says of a file.
type Info struct {
	Dir   bool
	Size  int
	Links int
}

func (f *FS) Stat(path string) (Info, error) {
	ino, err := f.resolve(path)
	if err != nil {
		return Info{}, err
	}
	in := f.readInode(ino)
	return Info{in.kind == kindDir, int(in.size), int(in.nlink)}, nil
}

// List returns the names in a directory, in order.
func (f *FS) List(path string) ([]string, error) {
	ino, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	if f.readInode(ino).kind != kindDir {
		return nil, ErrNotDir
	}
	var names []string
	for _, e := range f.entries(ino) {
		names = append(names, e.name)
	}
	slices.Sort(names)
	return names, nil
}

// Tree is everything in the filesystem as a map: a file's path to its contents,
// and a directory's path, with a slash at the end, to the empty string.
func (f *FS) Tree() map[string]string {
	out := map[string]string{}
	var visit func(dir int, prefix string)
	visit = func(dir int, prefix string) {
		for _, e := range f.entries(dir) {
			in := f.readInode(e.ino)
			if in.kind == kindDir {
				out[prefix+e.name+"/"] = ""
				visit(e.ino, prefix+e.name+"/")
			} else {
				out[prefix+e.name] = string(f.readAll(&in))
			}
		}
	}
	visit(rootInode, "")
	return out
}
