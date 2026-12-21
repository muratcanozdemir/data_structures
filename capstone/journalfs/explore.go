package journalfs

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"
)

// Op is one step of a workload.
type Op struct {
	Kind string // mkdir, create, write, append, remove, rename, link or sync
	Path string
	To   string // the new name, for rename and link
	Data []byte
}

func (o Op) String() string {
	switch o.Kind {
	case "sync":
		return "sync"
	case "rename", "link":
		return fmt.Sprintf("%s %s %s", o.Kind, o.Path, o.To)
	case "write", "append":
		return fmt.Sprintf("%s %s (%d bytes)", o.Kind, o.Path, len(o.Data))
	}
	return o.Kind + " " + o.Path
}

// Do applies an operation.
func (f *FS) Do(op Op) error {
	switch op.Kind {
	case "mkdir":
		return f.Mkdir(op.Path)
	case "create":
		return f.Create(op.Path)
	case "write":
		return f.WriteFile(op.Path, op.Data)
	case "append":
		return f.Append(op.Path, op.Data)
	case "remove":
		return f.Remove(op.Path)
	case "rename":
		return f.Rename(op.Path, op.To)
	case "link":
		return f.Link(op.Path, op.To)
	case "sync":
		return f.Sync()
	}
	return ErrInvalid
}

// Model is what a filesystem should be, written in the plainest way: a tree of
// Go values, with no blocks and no crashes. The tests apply each operation to it
// and to the real one, and compare.
type Model struct{ root *mnode }

type mnode struct {
	dir  bool
	data []byte
	kids map[string]*mnode
}

func NewModel() *Model { return &Model{&mnode{dir: true, kids: map[string]*mnode{}}} }

func (m *Model) parent(path string) (*mnode, string, error) {
	names, err := split(path)
	if err != nil || len(names) == 0 {
		return nil, "", cmpErr(err)
	}
	n := m.root
	for _, name := range names[:len(names)-1] {
		if n = n.kids[name]; n == nil || !n.dir {
			return nil, "", ErrNotFound
		}
	}
	return n, names[len(names)-1], nil
}

func (m *Model) find(path string) (*mnode, error) {
	names, err := split(path)
	if err != nil {
		return nil, err
	}
	n := m.root
	for _, name := range names {
		if !n.dir || n.kids[name] == nil {
			return nil, ErrNotFound
		}
		n = n.kids[name]
	}
	return n, nil
}

// Do applies an operation, and returns an error exactly when the real
// filesystem should, though not the same one.
func (m *Model) Do(op Op) error {
	switch op.Kind {
	case "sync":
		return nil
	case "mkdir", "create":
		p, name, err := m.parent(op.Path)
		if err != nil {
			return err
		}
		if p.kids[name] != nil {
			return ErrExists
		}
		p.kids[name] = &mnode{dir: op.Kind == "mkdir", kids: map[string]*mnode{}}
	case "write":
		p, name, err := m.parent(op.Path)
		if err != nil {
			return err
		}
		n := p.kids[name]
		if n == nil {
			n = &mnode{}
			p.kids[name] = n
		}
		if n.dir {
			return ErrIsDir
		}
		n.data = append([]byte(nil), op.Data...)
	case "append":
		n, err := m.find(op.Path)
		if err != nil {
			return err
		}
		if n.dir {
			return ErrIsDir
		}
		n.data = append(append([]byte(nil), n.data...), op.Data...)
	case "remove":
		p, name, err := m.parent(op.Path)
		if err != nil {
			return err
		}
		n := p.kids[name]
		if n == nil {
			return ErrNotFound
		}
		if n.dir && len(n.kids) > 0 {
			return ErrNotEmpty
		}
		delete(p.kids, name)
	case "rename":
		sp, sn, err := m.parent(op.Path)
		if err != nil {
			return err
		}
		tp, tn, err := m.parent(op.To)
		if err != nil {
			return err
		}
		src := sp.kids[sn]
		if src == nil {
			return ErrNotFound
		}
		if strings.HasPrefix(strings.Trim(op.To, "/")+"/", strings.Trim(op.Path, "/")+"/") {
			return ErrInvalid
		}
		if old := tp.kids[tn]; old != nil && (old.dir || src.dir) {
			return ErrExists
		}
		delete(sp.kids, sn)
		tp.kids[tn] = src
	case "link":
		n, err := m.find(op.Path)
		if err != nil {
			return err
		}
		if n.dir {
			return ErrIsDir
		}
		p, name, err := m.parent(op.To)
		if err != nil {
			return err
		}
		if p.kids[name] != nil {
			return ErrExists
		}
		p.kids[name] = n
	default:
		return ErrInvalid
	}
	return nil
}

// Tree is the model's state, in the form that FS.Tree gives.
func (m *Model) Tree() map[string]string {
	out := map[string]string{}
	var visit func(n *mnode, prefix string)
	visit = func(n *mnode, prefix string) {
		for name, k := range n.kids {
			if k.dir {
				out[prefix+name+"/"] = ""
				visit(k, prefix+name+"/")
			} else {
				out[prefix+name] = string(k.data)
			}
		}
	}
	visit(m.root, "")
	return out
}

// RandomOps makes a workload of n operations on a handful of names, so that
// names are made, replaced, moved and removed again, with a sync now and then.
// Each write holds its own number, so that bytes from one write cannot pass for
// those of another.
func RandomOps(rng *rand.Rand, n int) []Op {
	dirs := []string{"", "d0/", "d1/", "d0/e/"}
	files := []string{"a", "b", "c", "d"}
	pick := func(xs []string) string { return xs[rng.IntN(len(xs))] }
	file := func() string { return pick(dirs) + pick(files) }
	ops := make([]Op, 0, n)
	for i := range n {
		size := 1 + rng.IntN(700)
		if rng.IntN(8) == 0 {
			size = 3000 + rng.IntN(2500)
		}
		data := []byte(strings.Repeat(fmt.Sprintf("%d,", i), size/2+1))[:size]
		switch r := rng.IntN(100); {
		case r < 8:
			ops = append(ops, Op{Kind: "mkdir", Path: strings.TrimSuffix(pick(dirs[1:]), "/")})
		case r < 14:
			ops = append(ops, Op{Kind: "create", Path: file()})
		case r < 36:
			ops = append(ops, Op{Kind: "write", Path: file(), Data: data})
		case r < 62:
			ops = append(ops, Op{Kind: "append", Path: file(), Data: data})
		case r < 74:
			ops = append(ops, Op{Kind: "remove", Path: file()})
		case r < 83:
			ops = append(ops, Op{Kind: "rename", Path: file(), To: file()})
		case r < 86:
			ops = append(ops, Op{Kind: "link", Path: file(), To: file()})
		default:
			ops = append(ops, Op{Kind: "sync"})
		}
	}
	return ops
}

// Report is what a cut of the power at every step of a workload left behind.
type Report struct {
	Crashes int // power cuts tried: each step of the workload, a few times over
	Corrupt int // after the mount, a filesystem that disagrees with itself
	Stale   int // consistent, but in no state it had been in, or from before a sync that had returned
	// Unrepaired is the cuts after which Repair did not make a filesystem
	// without a journal consistent; it should be none.
	Unrepaired int
	First      string // the first thing found wrong

	// What the workload cost, and what the mounts and checks after the crashes cost
	// on average, in blocks read.
	Writes, Flushes int
	JournalWrites   int
	MountReads      float64
	CheckReads      float64
}

// ANCHOR: explore

// Explore runs a workload on a new filesystem, and at every write and flush
// that the device is given, cuts the power a few times: it takes a Crash of the
// device, which keeps a random part of what was not yet flushed, mounts it and
// asks whether what it finds is a state the user could have been told of. The
// state must be whole (Fsck finds nothing), and must be the state after some
// whole number of operations, no fewer than those before the last sync that
// returned.
func Explore(opts Options, ops []Op, samples int, seed uint64) (Report, error) {
	rng := rand.New(rand.NewPCG(seed, 7))
	dev := NewDevice(1024)
	if err := Mkfs(dev, 128, 64); err != nil {
		return Report{}, err
	}
	fs, err := Mount(dev, opts)
	if err != nil {
		return Report{}, err
	}
	model := NewModel()
	snaps := []map[string]string{model.Tree()} // the state after i operations
	synced := 0                                // operations that a sync has made safe

	var r Report
	var mountReads, checkReads int
	var judge func(crashed *Device)
	dev.Observe(func(d *Device) {
		for range samples {
			judge(d.Crash(rng))
		}
	})
	judge = func(crashed *Device) {
		r.Crashes++
		bad := func(kind *int, format string, args ...any) {
			*kind++
			if r.First == "" {
				r.First = fmt.Sprintf("after %d operations: ", len(snaps)-1) + fmt.Sprintf(format, args...)
			}
		}
		m, err := Mount(crashed, opts)
		if err != nil {
			bad(&r.Corrupt, "mount: %v", err)
			return
		}
		mountReads += m.Stats.MountReads
		before := crashed.Reads
		problems, _ := Fsck(crashed)
		checkReads += crashed.Reads - before
		if len(problems) > 0 {
			bad(&r.Corrupt, "%s", problems[0])
			if opts.Mode != None {
				return
			}
			if _, err := Repair(crashed); err != nil {
				bad(&r.Unrepaired, "repair: %v", err)
				return
			}
			if again, _ := Fsck(crashed); len(again) > 0 {
				bad(&r.Unrepaired, "after repair: %s", again[0])
				return
			}
			m, _ = Mount(crashed, opts)
		}
		hi := len(snaps) - 1 // the operation under way may or may not have made it
		got := m.Tree()
		for j := hi; j >= synced; j-- {
			if maps.Equal(got, snaps[j]) {
				return
			}
		}
		bad(&r.Stale, "the filesystem is in no state between the sync after %d operations and now", synced)
	}

	for _, op := range ops {
		merr := model.Do(op)
		snaps = append(snaps, model.Tree())
		ferr := fs.Do(op)
		if errors.Is(ferr, ErrNoSpace) || errors.Is(ferr, ErrTooBig) {
			return r, fmt.Errorf("journalfs: the workload does not fit the disk: %v", ferr)
		}
		if (merr == nil) != (ferr == nil) {
			return r, fmt.Errorf("journalfs: %s: the model says %v and the filesystem %v", op, merr, ferr)
		}
		if op.Kind == "sync" {
			synced = len(snaps) - 1
		}
	}
	dev.Observe(nil)
	r.Writes, r.Flushes, r.JournalWrites = dev.Writes, dev.Flushes, fs.Stats.JournalWrites
	if r.Crashes > 0 {
		r.MountReads = float64(mountReads) / float64(r.Crashes)
		r.CheckReads = float64(checkReads) / float64(r.Crashes)
	}
	return r, nil
}

// ANCHOR_END: explore
