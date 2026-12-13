package pagedb

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
)

var (
	replaySeed  = flag.Uint64("seed", 0, "replay the crashes of one workload")
	replayCrash = flag.Int("crash", 0, "replay the crash during this disk operation")
)

// Small nodes and a small pool, so that the tree changes shape often and pages
// are written out while their transactions run.
var small = Options{Frames: minFrames, Order: 4}

// contents reads the whole store.
func contents(t *testing.T, db *DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	tx := db.Begin()
	last := ""
	err := tx.Scan("", "\xff", func(key string, value []byte) {
		if len(out) > 0 && key <= last {
			t.Fatalf("scan gave %q after %q", key, last)
		}
		out[key], last = string(value), key
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return out
}

// check verifies the shape of the tree, and that every page is in it or free.
func check(t *testing.T, db *DB) {
	t.Helper()
	db.mu.Lock()
	defer db.mu.Unlock()
	load := func(id uint32) page {
		f, err := db.pool.get(id)
		if err != nil {
			t.Fatal(err)
		}
		defer f.release()
		p := *f.page
		p.Keys, p.Children = slices.Clone(p.Keys), slices.Clone(p.Children)
		return p
	}
	meta := load(0)
	seen := map[uint32]bool{0: true}
	depths := map[int]bool{}
	var visit func(id uint32, low, high string, depth int)
	visit = func(id uint32, low, high string, depth int) {
		if seen[id] {
			t.Fatalf("page %d is used twice", id)
		}
		seen[id] = true
		p := load(id)
		if len(p.Keys) > meta.Order || (id != meta.Root && len(p.Keys) < (meta.Order-1)/2) {
			t.Fatalf("page %d holds %d keys", id, len(p.Keys))
		}
		for i, key := range p.Keys {
			if key < low || key >= high || (i > 0 && key <= p.Keys[i-1]) {
				t.Fatalf("page %d: key %q is out of order in [%q, %q)", id, key, low, high)
			}
		}
		if p.Kind == pageLeaf {
			depths[depth] = true
			return
		}
		if p.Kind != pageInternal || len(p.Children) != len(p.Keys)+1 {
			t.Fatalf("page %d: kind %d with %d keys and %d children", id, p.Kind, len(p.Keys), len(p.Children))
		}
		bounds := append(append([]string{low}, p.Keys...), high)
		for i, c := range p.Children {
			visit(c, bounds[i], bounds[i+1], depth+1)
		}
	}
	visit(meta.Root, "", "\xff", 0)
	if len(depths) != 1 {
		t.Fatalf("leaves at depths %v", depths)
	}
	for id := meta.Free; id != 0; id = load(id).Next {
		if seen[id] || load(id).Kind != pageFree {
			t.Fatalf("page %d is on the free list", id)
		}
		seen[id] = true
	}
	if len(seen) != int(meta.Count) {
		t.Fatalf("%d pages of %d are accounted for", len(seen), meta.Count)
	}
}

func open(t *testing.T, disk Disk, options Options) *DB {
	t.Helper()
	db, err := Open(disk, options)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func name(i int) string { return fmt.Sprintf("k%03d", i) }

// The tree must stay well formed and agree with a map as it grows to several
// levels and shrinks to nothing, in every order of insertion.
func TestTreeGrowsAndShrinks(t *testing.T) {
	for _, order := range []int{3, 4, 5, maxOrder} {
		rng := rand.New(rand.NewPCG(uint64(order), 1))
		disk := NewSimDisk()
		options := Options{Frames: minFrames, Order: order}
		db := open(t, disk, options)
		model := map[string]string{}
		for round, deletes := range []float64{0.2, 0.8, 0.5, 1} {
			tx := db.Begin()
			for step := range 600 {
				key := name(rng.IntN(300))
				if rng.Float64() < deletes {
					must(t, tx.Delete(key))
					delete(model, key)
				} else {
					value := fmt.Sprint(round, step)
					must(t, tx.Put(key, []byte(value)))
					model[key] = value
				}
			}
			if round == 3 {
				for key := range maps.Clone(model) {
					must(t, tx.Delete(key))
					delete(model, key)
				}
			}
			must(t, tx.Commit())
			check(t, db)
			if got := contents(t, db); !maps.Equal(got, model) {
				t.Fatalf("order %d, round %d: %d keys, want %d", order, round, len(got), len(model))
			}
		}
		must(t, db.Close())
		check(t, open(t, disk, options))
	}
}

func TestAbortAndConflicts(t *testing.T) {
	db := open(t, NewSimDisk(), small)
	setup := db.Begin()
	for i := range 40 {
		must(t, setup.Put(name(i), []byte("old")))
	}
	must(t, setup.Commit())
	want := contents(t, db)

	a, b := db.Begin(), db.Begin()
	for i := range 40 {
		must(t, a.Delete(name(i)))
	}
	for i := 40; i < 80; i++ {
		must(t, a.Put(name(i), []byte("new")))
	}
	for _, err := range []error{
		b.Put(name(1), nil),
		b.Delete(name(50)),
		b.Scan(name(0), name(1), func(string, []byte) {}),
	} {
		if !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if _, _, err := b.Get(name(2)); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	must(t, b.Put("other", []byte{})) // an empty value is not an absent one
	must(t, b.Commit())
	must(t, a.Abort())
	if err := a.Commit(); !errors.Is(err, ErrDone) {
		t.Fatal(err)
	}
	want["other"] = ""
	if got := contents(t, db); !maps.Equal(got, want) {
		t.Fatal(got)
	}
	check(t, db)
}

func TestLimits(t *testing.T) {
	db := open(t, NewSimDisk(), Options{Frames: minFrames})
	tx := db.Begin()
	// The largest keys and values must fit in a full node.
	for i := range 200 {
		key := bytes.Repeat([]byte{'k'}, MaxKey)
		copy(key, name(i))
		must(t, tx.Put(string(key), bytes.Repeat([]byte{0xff}, MaxValue)))
	}
	must(t, tx.Commit())
	check(t, db)
	tx = db.Begin()
	if tx.Put(string(make([]byte, MaxKey+1)), nil) == nil || tx.Put("k", make([]byte, MaxValue+1)) == nil {
		t.Error("stored more than a page can hold")
	}
	for _, options := range []Options{{Frames: minFrames - 1}, {Order: 2}, {Order: maxOrder + 1}} {
		if _, err := Open(NewSimDisk(), options); err == nil {
			t.Errorf("opened with %+v", options)
		}
	}
}

// outcome is what a store may hold after a crash.
type outcome struct {
	committed map[string]string
	// unsure is what it holds instead if a commit that was interrupted took
	// effect.
	unsure map[string]string
}

// workload runs a few transactions at once until it is done or the disk
// crashes, and reports what recovery must find.
func workload(t *testing.T, disk Disk, seed uint64) outcome {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 7))
	result := outcome{committed: map[string]string{}}
	crashed := func(err error) bool {
		if errors.Is(err, ErrCrashed) {
			return true
		}
		if err != nil && !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		return false
	}
	db, err := Open(disk, small)
	if crashed(err) {
		return result
	}
	type running struct {
		tx     *Txn
		writes map[string]*string
	}
	var active []*running
	for step := range 250 {
		if len(active) == 0 || (len(active) < 3 && rng.IntN(8) == 0) {
			active = append(active, &running{db.Begin(), map[string]*string{}})
		}
		i := rng.IntN(len(active))
		r := active[i]
		switch n := rng.IntN(100); {
		case n < 45:
			key, value := name(rng.IntN(60)), fmt.Sprint(step)
			err := r.tx.Put(key, []byte(value))
			if crashed(err) {
				return result
			}
			if err == nil {
				r.writes[key] = &value
			}
		case n < 80:
			key := name(rng.IntN(60))
			err := r.tx.Delete(key)
			if crashed(err) {
				return result
			}
			if err == nil {
				r.writes[key] = nil
			}
		case n < 90:
			after := maps.Clone(result.committed)
			for key, value := range r.writes {
				if value == nil {
					delete(after, key)
				} else {
					after[key] = *value
				}
			}
			if crashed(r.tx.Commit()) {
				result.unsure = after
				return result
			}
			result.committed, active = after, slices.Delete(active, i, i+1)
		case n < 96:
			if crashed(r.tx.Abort()) {
				return result
			}
			active = slices.Delete(active, i, i+1)
		default:
			if crashed(db.Checkpoint()) {
				return result
			}
		}
	}
	return result
}

// crashAndRecover crashes a workload during one disk operation, crashes some of
// the recoveries too, and checks what is left.
func crashAndRecover(t *testing.T, seed uint64, at int, total *Stats) *SimDisk {
	t.Helper()
	disk := NewSimDisk()
	disk.CrashAfter(at)
	want := workload(t, disk, seed)
	rng := rand.New(rand.NewPCG(seed, uint64(at)))
	disk.Crash(rng.Uint64())
	for range rng.IntN(4) {
		disk.CrashAfter(1 + rng.IntN(40))
		if _, err := Open(disk, small); err != nil && !errors.Is(err, ErrCrashed) {
			t.Fatal(err)
		}
		disk.Crash(rng.Uint64())
	}
	db := open(t, disk, small)
	stats := db.Recovery()
	total.Redone += stats.Redone
	total.Undone += stats.Undone
	total.Losers += stats.Losers
	total.Repaired += stats.Repaired
	check(t, db)
	got := contents(t, db)
	if !maps.Equal(got, want.committed) && (want.unsure == nil || !maps.Equal(got, want.unsure)) {
		t.Fatalf("recovered %v\nwant %v\nor %v", got, want.committed, want.unsure)
	}
	// The store goes on working, and needs no more recovery after a close.
	tx := db.Begin()
	must(t, tx.Put("after", []byte("crash")))
	must(t, tx.Commit())
	must(t, db.Close())
	db = open(t, disk, small)
	if stats := db.Recovery(); stats != (Stats{}) {
		t.Fatalf("recovery after a clean close: %+v", stats)
	}
	got["after"] = "crash"
	if !maps.Equal(contents(t, db), got) {
		t.Fatal("a later commit was lost")
	}
	return disk
}

// A crash at any moment must leave exactly the committed transactions. To
// replay a failure: go test ./pagedb -run Crashes -seed S -crash N
func TestCrashes(t *testing.T) {
	var total Stats
	if *replayCrash > 0 {
		crashAndRecover(t, *replaySeed, *replayCrash, &total)
		t.Logf("%+v", total)
		return
	}
	for seed := range uint64(4) {
		disk := NewSimDisk()
		workload(t, disk, seed)
		// Spread the crashes over the run, with every early one.
		for at := 1; at <= disk.Ops; at += 1 + at/40 {
			t.Run(fmt.Sprintf("seed=%d/crash=%d", seed, at), func(t *testing.T) {
				crashAndRecover(t, seed, at, &total)
			})
		}
	}
	// The crashes must have given every part of recovery something to do.
	if total.Redone == 0 || total.Undone == 0 || total.Losers == 0 || total.Repaired == 0 {
		t.Errorf("recovery was not exercised: %+v", total)
	}
}

func TestSameSeedSameDisk(t *testing.T) {
	var total Stats
	a, b := crashAndRecover(t, 1, 200, &total), crashAndRecover(t, 1, 200, &total)
	if a.Ops != b.Ops {
		t.Fatalf("%d and %d disk operations", a.Ops, b.Ops)
	}
	for name, f := range a.files {
		if !bytes.Equal(f.durable, b.files[name].durable) {
			t.Errorf("%s differs", name)
		}
	}
}

// The same store on real files.
func TestDirectory(t *testing.T) {
	disk := Dir(t.TempDir())
	db := open(t, disk, small)
	tx := db.Begin()
	for i := range 100 {
		must(t, tx.Put(name(i), []byte("kept")))
	}
	must(t, tx.Commit())
	unfinished := db.Begin()
	for i := range 100 {
		must(t, unfinished.Delete(name(i)))
	}
	// Left without a close, as if the process had died.
	db = open(t, disk, small)
	if got := contents(t, db); len(got) != 100 {
		t.Fatalf("%d keys", len(got))
	}
	check(t, db)
	must(t, db.Close())
}
