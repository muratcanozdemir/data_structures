package betree

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// small makes nodes so small that a few hundred keys give a tree of four levels.
func small(d disk.FS) Options {
	return Options{FS: d, Fanout: 4, Buffer: 4, Leaf: 4, Memory: 6, Cache: 8, Merge: Counter}
}

func open(t testing.TB, opts Options) *Tree {
	t.Helper()
	tree, err := Open("/db", opts)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// check walks the tree and reports what is not as it should be: leaves all at
// one depth, keys and messages inside the range of the node that holds them,
// sizes within limits, and above all that a message is newer than every
// message for its key further down, which is what lets a lookup stop at the
// first put or delete it meets.
func check(t *Tree) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	leafDepth := -1
	var walk func(n *node, depth int, lo, hi string, hiEnd bool, newer map[string]uint64) error
	walk = func(n *node, depth int, lo, hi string, hiEnd bool, newer map[string]uint64) error {
		inside := func(key string) bool { return key >= lo && (hiEnd || key < hi) }
		if err := n.valid(); err != nil {
			return err
		}
		for _, k := range n.keys {
			if !inside(k) {
				return fmt.Errorf("key %q outside [%q, %q)", k, lo, hi)
			}
		}
		own := map[string]uint64{}
		for _, m := range n.buffer {
			if !inside(m.Key) {
				return fmt.Errorf("message for %q outside [%q, %q)", m.Key, lo, hi)
			}
			if bound, ok := newer[m.Key]; ok && m.Seq >= bound {
				return fmt.Errorf("message %d for %q is not older than %d above it", m.Seq, m.Key, bound)
			}
			if m.Seq > t.seq {
				return fmt.Errorf("message %d is newer than the tree's %d", m.Seq, t.seq)
			}
			if _, ok := own[m.Key]; !ok {
				own[m.Key] = m.Seq
			}
		}
		if len(n.buffer) > t.bufferSize {
			return fmt.Errorf("buffer of %d, limit %d", len(n.buffer), t.bufferSize)
		}
		if len(n.kids) == 0 {
			if len(n.keys) > t.leafSize {
				return fmt.Errorf("leaf of %d, limit %d", len(n.keys), t.leafSize)
			}
			if leafDepth >= 0 && leafDepth != depth {
				return fmt.Errorf("leaves at depths %d and %d", leafDepth, depth)
			}
			leafDepth = depth
			return nil
		}
		if len(n.kids) > t.fanout {
			return fmt.Errorf("%d children, limit %d", len(n.kids), t.fanout)
		}
		for i := range n.kids {
			r := &n.kids[i]
			if r.n != nil && !r.n.dirty {
				return errors.New("a child held in memory that is not marked changed")
			}
			child, err := t.load(r)
			if err != nil {
				return err
			}
			clo, chi, chiEnd := lo, hi, hiEnd
			if i > 0 {
				clo = n.pivots[i-1]
			}
			if i < len(n.pivots) {
				chi, chiEnd = n.pivots[i], false
			}
			above := maps.Clone(newer)
			maps.Copy(above, own)
			if err := walk(child, depth+1, clo, chi, chiEnd, above); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(t.root, 0, "", "", true, map[string]uint64{})
}

func contents(t testing.TB, tree *Tree) map[string]string {
	t.Helper()
	out := map[string]string{}
	var last string
	err := tree.Scan("", "", func(k string, v []byte) bool {
		if _, dup := out[k]; dup || (len(out) > 0 && k <= last) {
			t.Fatalf("scan gave %q after %q", k, last)
		}
		out[k], last = string(v), k
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func model(m map[string]string) map[string]string { return maps.Clone(m) }

func TestModel(t *testing.T) {
	for name, opts := range map[string]Options{
		"tiny":     small(disk.NewMem()),
		"buffer 1": {FS: disk.NewMem(), Fanout: 4, Buffer: 1, Leaf: 4, Memory: 6, Cache: 8, Merge: Counter},
		"wide":     {FS: disk.NewMem(), Fanout: 8, Buffer: 64, Leaf: 16, Memory: 20, Cache: 32, Merge: Counter},
	} {
		t.Run(name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(7, uint64(len(name))))
			tree := open(t, opts)
			want := map[string]string{}
			key := func() string { return fmt.Sprintf("k%03d", rng.IntN(400)) }
			for step := 0; step < 1500; step++ {
				b := new(Batch)
				for range 1 + rng.IntN(3) {
					k := key()
					switch r := rng.IntN(10); {
					case r < 5:
						v := fmt.Sprintf("v%d", rng.IntN(1000))
						b.Put(k, []byte(v))
						want[k] = v
					case r < 7:
						b.Delete(k)
						delete(want, k)
					default:
						arg := Int(int64(rng.IntN(9) - 3))
						old, ok := want[k]
						b.Upsert(k, arg)
						want[k] = string(Counter([]byte(old), ok, arg))
					}
				}
				if err := tree.Write(b); err != nil {
					t.Fatal(err)
				}
				for range 3 {
					k := key()
					got, ok, err := tree.Get(k)
					if err != nil {
						t.Fatal(err)
					}
					if w, wok := want[k]; ok != wok || string(got) != w {
						t.Fatalf("step %d: Get(%q) = %q, %v; want %q, %v", step, k, got, ok, w, wok)
					}
				}
				switch {
				case step%300 == 299:
					if err := check(tree); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
					if got := contents(t, tree); !maps.Equal(got, want) {
						t.Fatalf("step %d: the tree holds %d keys, the model %d", step, len(got), len(want))
					}
				case step%500 == 150:
					if err := tree.Close(); err != nil {
						t.Fatal(err)
					}
					tree = open(t, opts)
				case step%500 == 400:
					if err := tree.Compact(); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := tree.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestScanRanges(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	tree := open(t, small(disk.NewMem()))
	want := map[string]string{}
	for range 1500 {
		k := fmt.Sprintf("k%03d", rng.IntN(300))
		if rng.IntN(4) == 0 {
			tree.Delete(k)
			delete(want, k)
		} else {
			v := fmt.Sprint(rng.IntN(100))
			tree.Put(k, []byte(v))
			want[k] = v
		}
	}
	keys := slices.Sorted(maps.Keys(want))
	for range 300 {
		from, to := fmt.Sprintf("k%03d", rng.IntN(320)), fmt.Sprintf("k%03d", rng.IntN(320))
		var expect []string
		for _, k := range keys {
			if k >= from && (k < to || to == "") {
				expect = append(expect, k)
			}
		}
		var got []string
		if err := tree.Scan(from, to, func(k string, v []byte) bool {
			if string(v) != want[k] {
				t.Fatalf("%q is %q, want %q", k, v, want[k])
			}
			got = append(got, k)
			return true
		}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, expect) {
			t.Fatalf("[%s, %s): got %v, want %v", from, to, got, expect)
		}
	}
	var seen int
	tree.Scan("", "", func(string, []byte) bool { seen++; return seen < 5 })
	if seen != 5 {
		t.Fatalf("a scan told to stop went on to %d", seen)
	}
}

func TestUpsertOrder(t *testing.T) {
	// The same five changes with filler between them, so that they sit at every
	// depth when a lookup meets them.
	for gap := 0; gap < 40; gap += 3 {
		tree := open(t, small(disk.NewMem()))
		filler := 0
		push := func() {
			for range gap {
				tree.Put(fmt.Sprintf("f%04d", filler*7919%10000), []byte("x"))
				filler++
			}
		}
		check := func(want int64, exists bool) {
			t.Helper()
			got, ok, err := tree.Get("k")
			if err != nil || ok != exists || (ok && ToInt(got) != want) {
				t.Fatalf("gap %d: Get = %d, %v, %v; want %d, %v", gap, ToInt(got), ok, err, want, exists)
			}
		}
		tree.Upsert("k", Int(3))
		push()
		check(3, true)
		tree.Put("k", Int(10))
		push()
		tree.Upsert("k", Int(5))
		push()
		check(15, true)
		tree.Delete("k")
		push()
		check(0, false)
		tree.Upsert("k", Int(7))
		push()
		tree.Upsert("k", Int(1))
		push()
		check(8, true)
		tree.Checkpoint()
		check(8, true)
	}
}

func TestUpsertNeedsMerge(t *testing.T) {
	tree := open(t, Options{FS: disk.NewMem()})
	if err := tree.Upsert("k", Int(1)); !errors.Is(err, errNoMerge) {
		t.Fatalf("got %v", err)
	}
	if _, err := Open("/x", Options{FS: disk.NewMem(), Fanout: 3}); err == nil {
		t.Fatal("a fanout of 3 was accepted")
	}
}

func TestEmptyKeysAndValues(t *testing.T) {
	tree := open(t, small(disk.NewMem()))
	tree.Put("", []byte{})
	tree.Put("a", nil)
	for i := range 50 {
		tree.Put(fmt.Sprintf("z%02d", i), []byte("v"))
	}
	for _, k := range []string{"", "a"} {
		v, ok, err := tree.Get(k)
		if err != nil || !ok || len(v) != 0 {
			t.Fatalf("Get(%q) = %q, %v, %v", k, v, ok, err)
		}
	}
	if v, ok, _ := tree.Get("missing"); ok || v != nil {
		t.Fatalf("a missing key gave %q, %v", v, ok)
	}
	if got := contents(t, tree); len(got) != 52 {
		t.Fatalf("%d keys", len(got))
	}
}

func TestValuesAreCopied(t *testing.T) {
	tree := open(t, small(disk.NewMem()))
	v := []byte("abc")
	tree.Put("k", v)
	v[0] = 'X'
	got, _, _ := tree.Get("k")
	got[1] = 'Y'
	again, _, _ := tree.Get("k")
	if string(again) != "abc" {
		t.Fatalf("the tree's value changed to %q", again)
	}
}

func TestLookupStopsAtTheNewestMessage(t *testing.T) {
	d := disk.NewMem()
	opts := Options{FS: d, Fanout: 4, Buffer: 8, Leaf: 4, Memory: 1 << 20, Cache: 1}
	tree := open(t, opts)
	for i := range 300 {
		tree.Put(fmt.Sprintf("k%03d", i), []byte("v"))
	}
	tree.Close()
	tree = open(t, opts)
	// A key put just now is in the root's buffer: nothing is read.
	before := tree.Stats().NodesRead
	tree.Put("k150", []byte("new"))
	if v, _, _ := tree.Get("k150"); string(v) != "new" {
		t.Fatal("lost the write")
	}
	if got := tree.Stats().NodesRead - before; got != 0 {
		t.Fatalf("a key in the root's buffer cost %d reads", got)
	}
	// A key that is no longer buffered costs a node for each level below the root.
	depth, n := 0, tree.root
	for len(n.kids) > 0 {
		depth++
		n, _ = tree.load(&n.kids[0])
	}
	tree.Close()
	tree = open(t, opts)
	before = tree.Stats().NodesRead
	if v, ok, err := tree.Get("k001"); err != nil || !ok || string(v) != "v" {
		t.Fatalf("Get = %q, %v, %v", v, ok, err)
	}
	if got := tree.Stats().NodesRead - before; got > depth || got == 0 {
		t.Fatalf("a lookup read %d nodes in a tree %d levels below the root", got, depth)
	}
}

func TestGrows(t *testing.T) {
	tree := open(t, small(disk.NewMem()))
	for i := range 2000 {
		if err := tree.Put(fmt.Sprintf("%06d", i*7919%100003), []byte("v")); err != nil {
			t.Fatal(err)
		}
		if i%100 == 0 {
			if err := check(tree); err != nil {
				t.Fatalf("after %d: %v", i, err)
			}
		}
	}
	depth := 0
	for n := tree.root; len(n.kids) > 0; depth++ {
		n, _ = tree.load(&n.kids[0])
	}
	if depth < 4 {
		t.Fatalf("2000 keys in nodes of 4 made a tree %d levels below the root", depth)
	}
}

func TestRecoversTheLog(t *testing.T) {
	d := disk.NewMem()
	opts := small(d)
	opts.Memory = 1 << 20 // nothing is written but the log
	tree := open(t, opts)
	want := map[string]string{}
	for i := range 200 {
		k := fmt.Sprintf("k%03d", i%70)
		tree.Put(k, []byte(fmt.Sprint(i)))
		want[k] = fmt.Sprint(i)
	}
	tree.Delete("k003")
	delete(want, "k003")
	if tree.Stats().Checkpoints != 0 {
		t.Fatal("a checkpoint was made")
	}
	for seed := range uint64(5) {
		after := d.Cut(rand.New(rand.NewPCG(seed, 1)))
		opts.FS = after
		again := open(t, opts)
		if got := contents(t, again); !maps.Equal(got, want) {
			t.Fatalf("seed %d: recovered %d keys, want %d", seed, len(got), len(want))
		}
		if err := check(again); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCrashAnywhere cuts the power after each change to the disk that a run of
// writes, checkpoints, a compaction and a close makes, and opens what is left.
// A write that returned is there. One that had not may be, whole or not at all.
func TestCrashAnywhere(t *testing.T) {
	type state = map[string]string
	run := func(cutAt int, seed uint64) (acked, inflight state, cut *disk.Mem) {
		d := disk.NewMem()
		opts := small(d)
		rng := rand.New(rand.NewPCG(3, 4))
		current, pending := state{}, state{}
		d.After(cutAt, func() {
			cut = d.Cut(rand.New(rand.NewPCG(seed, uint64(cutAt))))
			acked, inflight = model(current), model(pending)
		})
		tree, err := Open("/db", opts)
		if err != nil {
			t.Fatal(err)
		}
		for step := 0; step < 60 && cut == nil; step++ {
			b := new(Batch)
			next := model(current)
			for range 1 + rng.IntN(3) {
				k := fmt.Sprintf("k%02d", rng.IntN(40))
				switch r := rng.IntN(5); {
				case r == 0:
					b.Delete(k)
					delete(next, k)
				case r == 1: // not safe to do twice, as a put is
					old, ok := next[k]
					b.Upsert(k, Int(1))
					next[k] = string(Counter([]byte(old), ok, Int(1)))
				default:
					v := fmt.Sprint(step)
					b.Put(k, []byte(v))
					next[k] = v
				}
			}
			pending = next
			if err := tree.Write(b); err != nil {
				t.Fatal(err)
			}
			current = next
			switch step {
			case 25:
				if err := tree.Compact(); err != nil {
					t.Fatal(err)
				}
			case 45:
				if err := tree.Checkpoint(); err != nil {
					t.Fatal(err)
				}
			}
		}
		if cut == nil {
			if err := tree.Close(); err != nil {
				t.Fatal(err)
			}
		}
		return acked, inflight, cut
	}
	cuts := 0
	for at := 1; ; at++ {
		var any bool
		for seed := range uint64(2) {
			acked, inflight, cut := run(at, seed)
			if cut == nil {
				continue
			}
			any = true
			cuts++
			opts := small(cut)
			tree, err := Open("/db", opts)
			if err != nil {
				t.Fatalf("cut after change %d: %v", at, err)
			}
			got := contents(t, tree)
			if !maps.Equal(got, acked) && !maps.Equal(got, inflight) {
				t.Fatalf("cut after change %d, seed %d: found %d keys; %d were acknowledged and %d in flight", at, seed, len(got), len(acked), len(inflight))
			}
			if err := check(tree); err != nil {
				t.Fatalf("cut after change %d: %v", at, err)
			}
			if err := tree.Put("after", []byte("crash")); err != nil {
				t.Fatalf("cut after change %d: %v", at, err)
			}
			if err := tree.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if !any {
			break
		}
	}
	if cuts < 60 {
		t.Fatalf("only %d cuts: the run is too short to mean anything", cuts)
	}
	t.Logf("%d cuts", cuts)
}

func TestFailedCheckpoint(t *testing.T) {
	d := disk.NewMem()
	opts := small(d)
	tree := open(t, opts)
	want := map[string]string{}
	for i := range 20 {
		k := fmt.Sprintf("k%02d", i)
		tree.Put(k, []byte("v"))
		want[k] = "v"
	}
	d.Fail(2, errors.New("disk full"), nil)
	err := tree.Checkpoint()
	if err == nil {
		t.Fatal("the checkpoint did not fail")
	}
	if err := tree.Put("more", []byte("x")); err == nil {
		t.Fatal("a tree whose checkpoint failed took a write")
	}
	if got := contents(t, tree); !maps.Equal(got, want) {
		t.Fatal("what was written can no longer be read")
	}
	opts.FS = d.Cut(rand.New(rand.NewPCG(1, 1)))
	again := open(t, opts)
	if got := contents(t, again); !maps.Equal(got, want) {
		t.Fatalf("recovered %d keys, want %d", len(got), len(want))
	}
}

func TestCompact(t *testing.T) {
	d := disk.NewMem()
	opts := small(d)
	tree := open(t, opts)
	rng := rand.New(rand.NewPCG(5, 5))
	want := map[string]string{}
	for range 3000 {
		k := fmt.Sprintf("k%03d", rng.IntN(200))
		v := fmt.Sprint(rng.IntN(1e6))
		tree.Put(k, []byte(v))
		want[k] = v
	}
	tree.Checkpoint()
	before := tree.Size()
	if err := tree.Compact(); err != nil {
		t.Fatal(err)
	}
	if after := tree.Size(); after*2 > before {
		t.Fatalf("compaction took the file from %d to %d bytes", before, after)
	}
	names, _ := d.ReadDir("/db")
	if !slices.Equal(names, []string{"head", "nodes-1", "wal"}) {
		t.Fatalf("files: %v", names)
	}
	if got := contents(t, tree); !maps.Equal(got, want) {
		t.Fatal("compaction changed the contents")
	}
	tree.Put("k000", []byte("after"))
	tree.Close()
	again := open(t, opts)
	want["k000"] = "after"
	if got := contents(t, again); !maps.Equal(got, want) {
		t.Fatal("reopening after compaction changed the contents")
	}
}

func TestDamage(t *testing.T) {
	d := disk.NewMem()
	opts := small(d)
	tree := open(t, opts)
	for i := range 300 {
		tree.Put(fmt.Sprintf("k%03d", i), []byte("value"))
	}
	if err := tree.Compact(); err != nil { // after this, every byte of the file is a live node
		t.Fatal(err)
	}
	tree.Close()
	data, _ := d.ReadFile("/db/nodes-1")
	rng := rand.New(rand.NewPCG(9, 9))
	for range 80 {
		bad := d.Cut(rand.New(rand.NewPCG(1, 1)))
		if err := bad.Flip("/db/nodes-1", rng.IntN(len(data)*8)); err != nil {
			t.Fatal(err)
		}
		opts.FS = bad
		tree, err := Open("/db", opts)
		if err == nil {
			err = tree.Scan("", "", func(string, []byte) bool { return true })
		}
		if !errors.Is(err, record.ErrCorrupt) {
			t.Fatalf("a flipped bit gave %v", err)
		}
	}
	// A file that lost its end is not a tree the head describes.
	short := d.Cut(rand.New(rand.NewPCG(1, 1)))
	f, _ := short.OpenAppend("/db/nodes-1")
	f.Truncate(int64(len(data) / 2))
	f.Sync()
	opts.FS = short
	if _, err := Open("/db", opts); !errors.Is(err, record.ErrCorrupt) {
		t.Fatalf("a short file gave %v", err)
	}
}

func TestConcurrent(t *testing.T) {
	tree := open(t, small(disk.NewMem()))
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 300 {
				k := fmt.Sprintf("w%d-%03d", w, i)
				if err := tree.Put(k, []byte(k)); err != nil {
					t.Error(err)
					return
				}
				if v, ok, err := tree.Get(k); err != nil || !ok || string(v) != k {
					t.Errorf("Get(%q) = %q, %v, %v", k, v, ok, err)
					return
				}
				tree.Upsert("count", Int(1))
			}
		}()
	}
	wg.Wait()
	if v, _, _ := tree.Get("count"); ToInt(v) != 1200 {
		t.Fatalf("the count is %d", ToInt(v))
	}
	if got := contents(t, tree); len(got) != 1201 {
		t.Fatalf("%d keys", len(got))
	}
}

// TestBuffersSaveWrites is the point of the structure: the same keys, the same
// memory for changed nodes, and far fewer bytes written when messages wait in
// buffers and move down together than when each goes to its leaf at once.
func TestBuffersSaveWrites(t *testing.T) {
	written := func(buffer int) (perInsert float64) {
		rng := rand.New(rand.NewPCG(11, 11))
		tree := open(t, Options{FS: disk.NewMem(), Fanout: 8, Buffer: buffer, Leaf: 16, Memory: 40, Cache: 64})
		const n = 3000
		for range n {
			tree.Put(fmt.Sprintf("%012d", rng.Uint64()%1e12), make([]byte, 24))
		}
		tree.Checkpoint()
		return float64(tree.Stats().BytesWritten) / n
	}
	b1, b64 := written(1), written(64)
	t.Logf("bytes written per insert: %.0f with a buffer of 1, %.0f with 64", b1, b64)
	if b64*2 > b1 {
		t.Fatalf("buffers of 64 wrote %.0f bytes an insert, against %.0f without", b64, b1)
	}
}

func TestSplit(t *testing.T) {
	for max := 4; max < 40; max++ {
		for count := max + 1; count < max*9; count++ {
			sizes := split(count, max)
			sum := 0
			for _, s := range sizes {
				sum += s
				if s > max || s < 2 {
					t.Fatalf("split(%d, %d) = %v", count, max, sizes)
				}
			}
			if sum != count || !sort.SliceIsSorted(sizes, func(i, j int) bool { return sizes[i] > sizes[j] }) {
				t.Fatalf("split(%d, %d) = %v", count, max, sizes)
			}
		}
	}
}

func TestCounter(t *testing.T) {
	if got := ToInt(Counter(nil, false, Int(-4))); got != -4 {
		t.Fatal(got)
	}
	if got := ToInt(Counter(Int(10), true, Int(-4))); got != 6 {
		t.Fatal(got)
	}
	if got := ToInt(Counter([]byte("odd"), true, Int(2))); got != 2 {
		t.Fatal(got)
	}
	if !bytes.Equal(Int(1), []byte{0, 0, 0, 0, 0, 0, 0, 1}) {
		t.Fatal("not big-endian")
	}
}
