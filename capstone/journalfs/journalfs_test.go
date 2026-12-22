package journalfs

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"
	"testing"
)

func newFS(t *testing.T, opts Options) (*FS, *Device) {
	t.Helper()
	dev := NewDevice(1024)
	if err := Mkfs(dev, 128, 64); err != nil {
		t.Fatal(err)
	}
	fs, err := Mount(dev, opts)
	if err != nil {
		t.Fatal(err)
	}
	return fs, dev
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func clean(t *testing.T, dev *Device) {
	t.Helper()
	problems, err := Fsck(dev)
	if err != nil || len(problems) > 0 {
		t.Fatalf("fsck: %v, %v", problems, err)
	}
}

var modes = []Options{{Mode: None}, {Mode: Writeback}, {Mode: Ordered}, {Mode: Data}, {Mode: Data, Async: true}}

func name(o Options) string {
	if o.Async {
		return o.Mode.String() + "+async"
	}
	return o.Mode.String()
}

func TestBasics(t *testing.T) {
	for _, o := range modes {
		t.Run(name(o), func(t *testing.T) {
			fs, dev := newFS(t, o)
			must(t, fs.Mkdir("docs"))
			must(t, fs.Mkdir("docs/old"))
			must(t, fs.WriteFile("docs/a", []byte("alpha")))
			must(t, fs.Create("docs/b"))
			must(t, fs.Append("docs/b", []byte("be")))
			must(t, fs.Append("docs/b", []byte("ta")))
			if b, _ := fs.ReadFile("docs/b"); string(b) != "beta" {
				t.Fatalf("b = %q", b)
			}
			must(t, fs.Link("docs/a", "docs/old/a2"))
			if info, _ := fs.Stat("docs/a"); info.Links != 2 || info.Size != 5 || info.Dir {
				t.Fatalf("a: %+v", info)
			}
			must(t, fs.Rename("docs/b", "docs/old/b"))
			must(t, fs.WriteFile("docs/a", []byte("ALPHA!")))
			if b, _ := fs.ReadFile("docs/old/a2"); string(b) != "ALPHA!" {
				t.Fatalf("a link shows %q", b)
			}
			if names, _ := fs.List("docs"); fmt.Sprint(names) != "[a old]" {
				t.Fatalf("docs = %v", names)
			}
			must(t, fs.Remove("docs/a"))
			if info, _ := fs.Stat("docs/old/a2"); info.Links != 1 {
				t.Fatalf("after remove: %+v", info)
			}
			must(t, fs.Close())
			clean(t, dev)

			again, err := Mount(dev, o)
			must(t, err)
			want := map[string]string{"docs/": "", "docs/old/": "", "docs/old/a2": "ALPHA!", "docs/old/b": "beta"}
			if got := again.Tree(); !maps.Equal(got, want) {
				t.Fatalf("after remount: %v", got)
			}
		})
	}
}

func TestErrors(t *testing.T) {
	fs, _ := newFS(t, Options{Mode: Ordered})
	must(t, fs.Mkdir("d"))
	must(t, fs.WriteFile("d/f", []byte("x")))
	long := strings.Repeat("n", 29)
	for _, c := range []struct {
		name string
		err  error
		want error
	}{
		{"mkdir twice", fs.Mkdir("d"), ErrExists},
		{"no parent", fs.Create("nope/x"), ErrNotFound},
		{"parent is a file", fs.Create("d/f/x"), ErrNotDir},
		{"remove missing", fs.Remove("d/g"), ErrNotFound},
		{"remove full dir", fs.Remove("d"), ErrNotEmpty},
		{"write a dir", fs.WriteFile("d", nil), ErrIsDir},
		{"append a dir", fs.Append("d", []byte("x")), ErrIsDir},
		{"link a dir", fs.Link("d", "e"), ErrIsDir},
		{"link onto a name", fs.Link("d/f", "d/f"), ErrExists},
		{"rename into itself", fs.Rename("d", "d/e"), ErrInvalid},
		{"rename onto a dir", fs.Rename("d/f", "d"), ErrExists},
		{"empty path", fs.Create(""), ErrInvalid},
		{"dots", fs.Create("d/.."), ErrInvalid},
		{"long name", fs.Create(long), ErrInvalid},
		{"empty part", fs.Create("d//x"), ErrInvalid},
	} {
		if c.want == nil {
			if c.err != nil {
				t.Errorf("%s: %v", c.name, c.err)
			}
		} else if !errors.Is(c.err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, c.err, c.want)
		}
	}
	if _, err := fs.ReadFile("d"); !errors.Is(err, ErrIsDir) {
		t.Error(err)
	}
	if _, err := fs.List("d/f"); !errors.Is(err, ErrNotDir) {
		t.Error(err)
	}
	if _, err := fs.Stat("zz"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if fs.Do(Op{Kind: "bogus"}) == nil {
		t.Error("bogus op accepted")
	}
}

func TestBigFiles(t *testing.T) {
	for _, o := range modes {
		t.Run(name(o), func(t *testing.T) {
			fs, dev := newFS(t, o)
			big := bytes.Repeat([]byte("0123456789abcdef"), 4000) // 64000 bytes, past the direct blocks
			must(t, fs.Create("big"))
			for i := 0; i < len(big); i += 4000 { // in Data mode a transaction holds a few blocks of it
				must(t, fs.Append("big", big[i:i+4000]))
			}
			must(t, fs.Sync())
			got, err := fs.ReadFile("big")
			if err != nil || !bytes.Equal(got, big) {
				t.Fatalf("read back %d bytes, %v", len(got), err)
			}
			must(t, fs.Append("big", []byte("tail")))
			must(t, fs.WriteFile("big", []byte("small"))) // gives the blocks back
			must(t, fs.Close())
			clean(t, dev)
			if err := fs.WriteFile("huge", make([]byte, maxFile+1)); !errors.Is(err, ErrTooBig) {
				t.Fatalf("a file past the limit: %v", err)
			}
			if _, err := fs.Stat("huge"); !errors.Is(err, ErrNotFound) {
				t.Fatal("a file that failed to be written is there")
			}
		})
	}
}

// Whatever fails leaves the filesystem as it was.
func TestFailedOperationLeavesNoTrace(t *testing.T) {
	fs, dev := newFS(t, Options{Mode: Ordered})
	must(t, fs.WriteFile("keep", []byte("me")))
	must(t, fs.Sync())
	before := fs.Tree()
	free := func() int {
		bm := fs.get(fs.sb.blockMap)
		n := 0
		for i := fs.sb.dataStart; i < fs.sb.blocks; i++ {
			if !bit(bm, i) {
				n++
			}
		}
		return n
	}
	was := free()
	// Larger than the disk: it runs out of blocks part way.
	err := fs.WriteFile("fill", make([]byte, maxFile))
	for i := 0; err == nil; i++ {
		err = fs.WriteFile(fmt.Sprint("fill", i), make([]byte, maxFile))
	}
	if !errors.Is(err, ErrNoSpace) {
		t.Fatalf("the disk filled with %v", err)
	}
	must(t, fs.Sync())
	last := fs.Tree()
	for k := range before {
		if last[k] != before[k] {
			t.Fatalf("%q changed", k)
		}
	}
	for k := range last {
		if _, ok := before[k]; ok {
			continue
		}
		must(t, fs.Remove(k))
	}
	must(t, fs.Sync())
	if free() != was {
		t.Fatalf("blocks free: %d, were %d", free(), was)
	}
	if !maps.Equal(fs.Tree(), before) {
		t.Fatal("not as it was")
	}
	clean(t, dev)
}

func TestSmallJournalCommitsEarly(t *testing.T) {
	dev := NewDevice(1024)
	must(t, Mkfs(dev, 128, 8)) // room for 6 blocks in a transaction
	fs, err := Mount(dev, Options{Mode: Data})
	must(t, err)
	for i := range 30 {
		must(t, fs.WriteFile(fmt.Sprintf("f%d", i%5), bytes.Repeat([]byte{byte('a' + i)}, 700)))
	}
	if fs.Stats.Commits < 5 || fs.Stats.Checkpoints == 0 {
		t.Fatalf("with no sync, %d commits and %d checkpoints", fs.Stats.Commits, fs.Stats.Checkpoints)
	}
	// An operation of 12 blocks in Data mode cannot fit.
	if err := fs.WriteFile("big", make([]byte, 6000)); !errors.Is(err, ErrTooBig) {
		t.Fatalf("too big for the journal: %v", err)
	}
	must(t, fs.Close())
	clean(t, dev)
	again, err := Mount(dev, Options{Mode: Data})
	must(t, err)
	for i := 25; i < 30; i++ {
		got, _ := again.ReadFile(fmt.Sprintf("f%d", i%5))
		if !bytes.Equal(got, bytes.Repeat([]byte{byte('a' + i)}, 700)) {
			t.Fatalf("f%d lost", i%5)
		}
	}
}

// With no crash, the filesystem and the model agree after every operation, and a
// sync leaves a disk that checks clean.
func TestAgainstModel(t *testing.T) {
	for _, o := range modes {
		t.Run(name(o), func(t *testing.T) {
			for seed := uint64(1); seed <= 4; seed++ {
				fs, dev := newFS(t, o)
				model := NewModel()
				for i, op := range RandomOps(rand.New(rand.NewPCG(seed, 3)), 300) {
					merr, ferr := model.Do(op), fs.Do(op)
					if (merr == nil) != (ferr == nil) {
						t.Fatalf("seed %d, op %d, %s: model %v, fs %v", seed, i, op, merr, ferr)
					}
					if !maps.Equal(fs.Tree(), model.Tree()) {
						t.Fatalf("seed %d, op %d, %s: trees differ", seed, i, op)
					}
					if op.Kind == "sync" && o.Mode != None {
						clean(t, dev) // the journal may hold the last of it, and the disk is still whole
					}
				}
				must(t, fs.Close())
				clean(t, dev)
				again, err := Mount(dev, o)
				must(t, err)
				if !maps.Equal(again.Tree(), model.Tree()) {
					t.Fatalf("seed %d: not the same after a remount", seed)
				}
			}
		})
	}
}

func explore(t *testing.T, o Options, ops, samples int, seeds ...uint64) (total Report) {
	t.Helper()
	for _, seed := range seeds {
		r, err := Explore(o, RandomOps(rand.New(rand.NewPCG(seed, 1)), ops), samples, seed)
		if err != nil {
			t.Fatal(err)
		}
		total.Crashes += r.Crashes
		total.Corrupt += r.Corrupt
		total.Stale += r.Stale
		total.Unrepaired += r.Unrepaired
		if total.First == "" {
			total.First = r.First
		}
	}
	return total
}

// The claim of a journal: whatever the power does, a mount finds the disk in a
// state after some whole number of operations, none lost that a sync returned
// for.
func TestJournaledModesSurviveEveryCut(t *testing.T) {
	for _, o := range []Options{{Mode: Ordered}, {Mode: Data}, {Mode: Ordered, Async: true}, {Mode: Data, Async: true}} {
		t.Run(name(o), func(t *testing.T) {
			r := explore(t, o, 120, 3, 1, 2)
			if r.Crashes < 1000 {
				t.Fatalf("only %d cuts", r.Crashes)
			}
			if r.Corrupt+r.Stale > 0 {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// Writeback keeps the disk whole and does not keep the files right: a change is
// official before the data it describes has landed.
func TestWritebackIsWholeAndWrong(t *testing.T) {
	r := explore(t, Options{Mode: Writeback}, 120, 3, 1, 2)
	if r.Corrupt != 0 || r.Stale == 0 {
		t.Fatalf("%+v", r)
	}
}

// With no journal the disk is often broken, a check mends it every time, and it
// promises nothing about what is in the files.
func TestNoJournalNeedsCheck(t *testing.T) {
	r := explore(t, Options{Mode: None}, 120, 3, 1, 2)
	if r.Corrupt < r.Crashes/10 || r.Unrepaired != 0 {
		t.Fatalf("%+v", r)
	}
}

// Each rule of the journal is there for a failure that the explorer finds when
// the rule is broken.
func TestExplorerFindsBrokenRules(t *testing.T) {
	for _, c := range []struct {
		name string
		opts Options
	}{
		{"a commit without its sum checked, sent with no barrier", Options{Mode: Data, Async: true, careless: true}},
		{"a freed block used again before the change commits", Options{Mode: Ordered, reuseFreed: true}},
		{"ordered mode that does not wait for the data", Options{Mode: Ordered, Async: true, skipDataBarrier: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := explore(t, c.opts, 120, 4, 1, 2, 3)
			if r.Corrupt+r.Stale == 0 {
				t.Fatalf("no fault found in %d cuts", r.Crashes)
			}
			t.Log(r.First)
		})
	}
}

// A crash during the mount that recovers from a crash does no harm: replaying
// the journal twice is replaying it once.
func TestCrashDuringRecovery(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 5))
	for _, o := range []Options{{Mode: Ordered}, {Mode: Data}} {
		for seed := uint64(1); seed <= 2; seed++ {
			fs, dev := newFS(t, o)
			var cuts []*Device
			dev.Observe(func(d *Device) {
				if rng.IntN(3) == 0 {
					cuts = append(cuts, d.Crash(rng))
				}
			})
			for _, op := range RandomOps(rand.New(rand.NewPCG(seed, 2)), 120) {
				fs.Do(op)
			}
			dev.Observe(nil)
			if len(cuts) < 20 {
				t.Fatalf("%d cuts", len(cuts))
			}
			for _, cut := range cuts {
				once := cut.Crash(rng) // the device the mount runs on
				// Cut the power in the middle of the recovery of `once`.
				var second []*Device
				once.Observe(func(d *Device) { second = append(second, d.Crash(rng)) })
				m1, err := Mount(once, o)
				must(t, err)
				for _, s := range second {
					m2, err := Mount(s, o)
					must(t, err)
					clean(t, s)
					if !maps.Equal(m2.Tree(), m1.Tree()) {
						t.Fatalf("%v: recovering after a cut in recovery gave another state", o.Mode)
					}
				}
			}
		}
	}
}

func TestDevice(t *testing.T) {
	d := NewDevice(8)
	block := func(b byte) []byte { return bytes.Repeat([]byte{b}, BlockSize) }
	d.Write(1, block('a'))
	d.Write(1, block('b'))
	d.Write(2, block('c'))
	if got := d.Read(1); got[0] != 'b' {
		t.Fatal("a read does not see the last write")
	}
	if d.Pending() != 3 {
		t.Fatal(d.Pending())
	}
	rng := rand.New(rand.NewPCG(1, 1))
	seen := map[byte]bool{}
	for range 200 {
		c := d.Crash(rng)
		seen[c.Read(1)[0]] = true
		if got := c.Read(2)[0]; got != 'c' && got != 0 {
			t.Fatalf("block 2 holds %q", got)
		}
		if c.Read(3)[0] != 0 {
			t.Fatal("a block nobody wrote")
		}
	}
	if !seen[0] || !seen['a'] || !seen['b'] {
		t.Fatalf("a block that was written twice came out as %v: the cut should show nothing, the first or the second", seen)
	}
	d.Flush()
	for range 20 {
		if c := d.Crash(rng); c.Read(1)[0] != 'b' || c.Read(2)[0] != 'c' {
			t.Fatal("a flushed write was lost")
		}
	}
	var calls int
	d.Observe(func(*Device) { calls++ })
	d.Write(0, block('x'))
	d.Flush()
	if calls != 2 {
		t.Fatalf("%d calls", calls)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a short write was taken")
		}
	}()
	d.Write(0, []byte("short"))
}

// Damage that a crash might do, made by hand, to see that the check names it
// and the repair mends it.
func TestFsckFindsAndMendsDamage(t *testing.T) {
	build := func() (*Device, super) {
		fs, dev := newFS(t, Options{Mode: None})
		must(t, fs.Mkdir("d"))
		must(t, fs.WriteFile("d/one", bytes.Repeat([]byte("1"), 900)))
		must(t, fs.WriteFile("two", bytes.Repeat([]byte("2"), 900)))
		must(t, fs.Link("two", "d/two2"))
		must(t, fs.Close())
		clean(t, dev)
		sb, err := decodeSuper(dev.Read(0))
		must(t, err)
		return dev, sb
	}
	inodeOf := func(dev *Device, sb super, n int) inode {
		return decodeInode(dev.Read(sb.inodeTable + n/perBlock)[(n%perBlock)*inodeSize:])
	}
	setInode := func(dev *Device, sb super, n int, in inode) {
		b := dev.Read(sb.inodeTable + n/perBlock)
		in.encode(b[(n%perBlock)*inodeSize:])
		dev.Write(sb.inodeTable+n/perBlock, b)
	}
	// d is inode 2, one is 3, two is 4.
	for _, c := range []struct {
		name, want string
		damage     func(dev *Device, sb super)
	}{
		{"block freed in the bitmap", "free in the bitmap", func(dev *Device, sb super) {
			b := dev.Read(sb.blockMap)
			setBit(b, int(inodeOf(dev, sb, 3).block[0]), false)
			dev.Write(sb.blockMap, b)
		}},
		{"inode leaked in the bitmap", "in the bitmap", func(dev *Device, sb super) {
			b := dev.Read(sb.inodeMap)
			setBit(b, 50, true)
			dev.Write(sb.inodeMap, b)
		}},
		{"wrong link count", "says", func(dev *Device, sb super) {
			in := inodeOf(dev, sb, 4)
			in.nlink = 5
			setInode(dev, sb, 4, in)
		}},
		{"name of a free inode", "not in use", func(dev *Device, sb super) { setInode(dev, sb, 3, inode{}) }},
		{"inode with no name", "no name", func(dev *Device, sb super) {
			in := inodeOf(dev, sb, 2) // d: drop its entry for "one" by zeroing the slot
			b := dev.Read(int(in.block[0]))
			clear(b[:4])
			dev.Write(int(in.block[0]), b)
		}},
		{"two files in one block", "belongs to", func(dev *Device, sb super) {
			in := inodeOf(dev, sb, 3)
			in.block[0] = inodeOf(dev, sb, 4).block[0]
			setInode(dev, sb, 3, in)
		}},
		{"pointer off the disk", "not a data block", func(dev *Device, sb super) {
			in := inodeOf(dev, sb, 3)
			in.block[1] = 99999
			in.indirect = 88888
			setInode(dev, sb, 3, in)
		}},
		{"size from nowhere", "more than a file can be", func(dev *Device, sb super) {
			in := inodeOf(dev, sb, 2)
			in.size = 1 << 62
			setInode(dev, sb, 2, in)
		}},
		{"entry past the inodes", "out of range", func(dev *Device, sb super) {
			in := inodeOf(dev, sb, 2)
			b := dev.Read(int(in.block[0]))
			put32(b[entrySize:], 5000)
			copy(b[entrySize+4:], "ghost")
			dev.Write(int(in.block[0]), b)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dev, sb := build()
			c.damage(dev, sb)
			problems, err := Fsck(dev)
			must(t, err)
			if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), c.want) {
				t.Fatalf("looking for %q in %q", c.want, problems)
			}
			fixed, err := Repair(dev)
			must(t, err)
			if len(fixed) < len(problems) { // more, when what it drops hides what was below
				t.Fatalf("repair found %d, the check %d", len(fixed), len(problems))
			}
			clean(t, dev)
			fs, err := Mount(dev, Options{Mode: Ordered})
			must(t, err)
			fs.Tree() // a mended disk can be walked
			must(t, fs.WriteFile("after", []byte("repair")))
			must(t, fs.Close())
			clean(t, dev)
		})
	}
	if _, err := Fsck(NewDevice(64)); !errors.Is(err, ErrCorrupt) {
		t.Fatal("a blank disk was taken for a filesystem")
	}
	if _, err := Mount(NewDevice(64), Options{}); !errors.Is(err, ErrCorrupt) {
		t.Fatal("a blank disk was mounted")
	}
	if Mkfs(NewDevice(10), 128, 64) == nil || Mkfs(NewDevice(1024), 100, 64) == nil {
		t.Fatal("a bad geometry was accepted")
	}
}

// A transaction that did not finish is ignored whole, however far it got.
func TestTornTransactionIsIgnored(t *testing.T) {
	fs, dev := newFS(t, Options{Mode: Data})
	must(t, fs.WriteFile("a", []byte("first")))
	must(t, fs.Sync())
	must(t, fs.WriteFile("a", []byte("second")))
	must(t, fs.Sync())

	// Destroy the second commit record, as if it never got to the disk.
	torn := dev.Crash(rand.New(rand.NewPCG(2, 2))) // home writes may be lost, the journal is not
	for i := 2; i < 2+64; i++ {
		if b := torn.Read(i); le32(b) == commitMagic && b[4] == 2 { // transaction 2
			torn.Write(i, make([]byte, BlockSize))
		}
	}
	torn.Flush()
	m, err := Mount(torn, Options{Mode: Data})
	must(t, err)
	if m.Stats.Replayed != 1 {
		t.Fatalf("replayed %d transactions, want the first only", m.Stats.Replayed)
	}
	if got, _ := m.ReadFile("a"); string(got) != "first" {
		t.Fatalf("a = %q", got)
	}
	clean(t, torn)
}

// A directory's block is journaled. Freed and given to a file, whose bytes are
// not, it must not be written over by a replay of the old journal.
func TestReplayLeavesReusedBlocksAlone(t *testing.T) {
	want := bytes.Repeat([]byte{'x'}, 2*BlockSize)
	for _, mode := range []Mode{Writeback, Ordered, Data} {
		dev := NewDevice(256)
		if err := Mkfs(dev, 32, 64); err != nil {
			t.Fatal(err)
		}
		f, err := Mount(dev, Options{Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		for _, step := range []func() error{
			func() error { return f.Mkdir("d") }, func() error { return f.Create("d/f") }, f.Sync,
			func() error { return f.Remove("d/f") }, func() error { return f.Remove("d") }, f.Sync,
			func() error { return f.WriteFile("x", want) }, f.Sync,
		} {
			if err := step(); err != nil {
				t.Fatal(mode, err)
			}
		}
		// Mounted again without having been closed: the journal is replayed.
		again, err := Mount(dev, Options{Mode: mode})
		if err != nil {
			t.Fatal(mode, err)
		}
		if got, err := again.ReadFile("x"); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%v: the file is not what was written: %.20q %v", mode, got, err)
		}
	}
}

// Room that a removal made can be had at once.
func TestRemovedRoomIsUsedAgain(t *testing.T) {
	dev := NewDevice(128)
	must(t, Mkfs(dev, 32, 48))
	f, err := Mount(dev, Options{Mode: Ordered})
	must(t, err)
	big := make([]byte, 40*BlockSize)
	if err := f.WriteFile("a", big); err != nil {
		t.Fatal(err)
	}
	if err := f.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if err := f.WriteFile("b", big); err != nil {
		t.Fatal(err)
	}
}
