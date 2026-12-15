package distsql

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

func TestHalvingKeepsEveryHash(t *testing.T) {
	arcs := []arc{{Lo: 0, Hi: math.MaxUint64}}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 40 {
		keep, give := halve(arcs)
		if len(keep) == 0 || len(give) == 0 {
			t.Fatal("nothing on one side of", arcs)
		}
		if a, b := share(keep), share(give); math.Abs(a-b) > 1e-6*(a+b) {
			t.Fatal("uneven:", a, b)
		}
		if got := join(keep, give); !slices.Equal(got, arcs) {
			t.Fatal(got, "is not", arcs)
		}
		if got := without(arcs, give); !slices.Equal(got, keep) {
			t.Fatal(got, "is not", keep)
		}
		if rng.IntN(2) == 0 {
			arcs = keep
		} else {
			arcs = give
		}
	}
}

// The ring's arcs must place every key where the ring does, so that data from
// before shards could move is found where it was put.
func TestInitialMapIsTheRing(t *testing.T) {
	names := []string{"a", "b", "c"}
	m, err := initialMap(Config{Shards: map[string][]string{"a": nil, "b": nil, "c": nil}})
	if err != nil {
		t.Fatal(err)
	}
	r := ring.New(names, virtualNodes)
	for i := range 2000 {
		key := fmt.Sprint("key", i)
		if m.owner(key) != r.Shard(key) {
			t.Fatal(key, m.owner(key), r.Shard(key))
		}
	}
}

func whole() []arc { return []arc{{Lo: 0, Hi: math.MaxUint64}} }

// apply puts a command through the log, as a replica would see it.
func apply(t *testing.T, s *shard, c command) outcome {
	t.Helper()
	data, err := gobs.Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Apply(s.applied+1, data)
	if err != nil {
		t.Fatal(err)
	}
	return result.(outcome)
}

func TestStepsOfAMoveThatArriveLate(t *testing.T) {
	now := func() time.Duration { return 0 }
	from, to := newShard(now, whole()), newShard(now, nil)
	commit := func(s *shard, start uint64, value string) bool {
		p := prepared{Start: start, Primary: "a", Writes: []write{{Key: "k", Value: []byte(value)}}}
		if !s.prepare(p).OK {
			return false
		}
		return s.decide(command{Op: "commit", Txn: p, Commit: start + 1}).OK
	}
	if !commit(from, 1, "old") {
		t.Fatal("cannot write")
	}
	m := move{Epoch: 1, From: "a", To: "b", Arcs: whole()}
	apply(t, from, command{Op: "freeze", Move: m})
	if commit(from, 3, "during") {
		t.Fatal("wrote to what is leaving")
	}
	part := from.export(m, "")
	install := command{Op: "install", Move: m, Versions: part.Versions, Newest: part.Newest}
	apply(t, to, install)
	if commit(to, 5, "early") {
		t.Fatal("wrote before the destination had accepted")
	}
	apply(t, from, command{Op: "release", Move: m})
	apply(t, to, command{Op: "accept", Move: m})
	if len(from.state.Versions) != 0 || commit(from, 7, "late") {
		t.Fatal("the source still serves what it released")
	}
	if !commit(to, 9, "new") {
		t.Fatal("the destination does not serve what it accepted")
	}
	apply(t, to, install) // again, long after
	if value, _ := to.at("k", 100); string(value) != "new" {
		t.Fatalf("an old copy of the data replaced the new: %q", value)
	}
	apply(t, from, command{Op: "freeze", Move: m})
	if from.state.Frozen != nil {
		t.Fatal("an old freeze took hold")
	}
	if !from.export(m, "").Outcome.OK {
		t.Fatal("export did not say that it had all gone")
	}
}

// What a transaction has prepared stays until it is decided, and so do its
// keys: a commit applied after they had been copied would be lost.
func TestMoveWaitsForPreparedTransactions(t *testing.T) {
	s := newShard(func() time.Duration { return 0 }, whole())
	p := prepared{Start: 10, Primary: "a", Writes: []write{{Key: "k", Value: []byte("v")}}}
	if !s.prepare(p).OK {
		t.Fatal("prepare refused")
	}
	m := move{Epoch: 1, From: "a", To: "b", Arcs: whole()}
	apply(t, s, command{Op: "freeze", Move: m})
	if part := s.export(m, ""); len(part.Locks) != 1 || part.Versions != nil {
		t.Fatalf("exported past a lock: %+v", part)
	}
	if apply(t, s, command{Op: "release", Move: m}).OK {
		t.Fatal("released what a transaction still holds")
	}
	apply(t, s, command{Op: "commit", Txn: p, Commit: 11})
	if part := s.export(m, ""); part.Locks != nil || len(part.Versions["k"]) != 1 {
		t.Fatalf("after the commit: %+v", part)
	}
}

// A scan's lock must be on every shard that serves keys. One whose coordinator
// has an old map may not know them all, so it is turned away.
func TestOldMapCannotLockARange(t *testing.T) {
	s := newShard(func() time.Duration { return 0 }, whole())
	m := move{Epoch: 1, From: "a", To: "b", Arcs: []arc{{Lo: 0, Hi: 1 << 63}}}
	apply(t, s, command{Op: "freeze", Move: m})
	apply(t, s, command{Op: "release", Move: m})
	reads := []span{{"a", "z"}}
	if out := s.prepare(prepared{Start: 10, Primary: "a", Reads: reads}); out.OK || !out.Moved {
		t.Fatal("locked a range by an old map:", out)
	}
	if !s.prepare(prepared{Start: 12, Primary: "a", Reads: reads, Epoch: 1}).OK {
		t.Fatal("refused a range with a new map")
	}
}

// An open transaction holds a move back until it is done, and one begun before
// the move reads the same snapshot after it, from wherever the keys went.
func TestSplitAndMoveWhileInUse(t *testing.T) {
	c := newCluster(t)
	c.sql("n1", "CREATE TABLE t (id INT PRIMARY KEY, n INT)")
	for i := range 40 {
		c.sql("n1", fmt.Sprintf("INSERT INTO t VALUES (%d, %d)", i, i))
	}
	type shardsView struct {
		Epoch  uint64
		Shards map[string]struct{ Share float64 }
		Moving *struct{ From, To string }
	}
	shards := func() (out shardsView) {
		response, err := http.Get("http://" + c.config.Nodes["n2"] + "/shards")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	move := func(path string, epoch uint64) {
		t.Helper()
		if status, reply := c.post("n3", path, ""); status != http.StatusAccepted {
			t.Fatal(path, status, reply)
		}
		for deadline := time.Now().Add(20 * time.Second); shards().Epoch < epoch; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(path, "did not finish")
			}
		}
	}

	total := func(node string) int {
		t.Helper()
		status, reply := c.post(node, "/sql", "SELECT n FROM t")
		if status != http.StatusOK {
			t.Fatal(status, reply)
		}
		return sum(reply)
	}

	reader := c.begin("n1", false)
	if _, reply := c.post("n1", reader, "SELECT COUNT(*) FROM t"); !contains(reply, "[[40]]") {
		t.Fatal(reply)
	}
	c.sql("n1", "UPDATE t SET n = 100 WHERE id < 40")
	move("/shards/a/split/d", 1)
	move("/shards/b/move/d", 2)
	now := shards()
	if now.Shards["b"].Share != 0 || now.Shards["d"].Share == 0 || now.Moving != nil {
		t.Fatalf("%+v", now)
	}
	// The sum of 0 to 39, before the update.
	if _, reply := c.post("n1", reader, "SELECT n FROM t"); sum(reply) != 780 {
		t.Fatal("snapshot moved:", reply)
	}
	for i, node := range []string{"n1", "n2", "n3"} {
		if got := total(node); got != 4000+i {
			t.Fatal(node, got)
		}
		c.sql(node, fmt.Sprintf("UPDATE t SET n = %d WHERE id = 7", 101+i))
	}
	move("/shards/d/move/b", 3) // and back into the shard that was emptied
	if got := total("n1"); got != 4003 {
		t.Fatal(got)
	}
	if status, _ := c.post("n1", "/shards/c/split/c", ""); status != http.StatusBadRequest {
		t.Fatal("split into itself:", status)
	}
}

func contains(reply, want string) bool { return strings.Contains(reply, want) }

// sum adds up the first column of the rows in a reply.
func sum(reply string) (total int) {
	var result struct{ Rows [][]int }
	json.Unmarshal([]byte(reply), &result)
	for _, row := range result.Rows {
		total += row[0]
	}
	return total
}

// Snapshots taken before shards could move hold a bare time in the oracle and
// no ranges in a shard.
func TestSnapshotsFromBeforeMoves(t *testing.T) {
	old, err := gobs.Encode(uint64(41))
	if err != nil {
		t.Fatal(err)
	}
	o := newOracle(shardMap{Arcs: map[string][]arc{"a": whole()}})
	if err := o.Restore(5, old); err != nil {
		t.Fatal(err)
	}
	if o.state.Time != 41 || o.state.Map.owner("k") != "a" {
		t.Fatalf("%+v", o.state)
	}

	before := emptyState()
	before.Versions["k"] = []version{{Commit: 1, Value: []byte("v")}}
	if old, err = gobs.Encode(before); err != nil {
		t.Fatal(err)
	}
	s := newShard(func() time.Duration { return 0 }, whole())
	if err := s.Restore(5, old); err != nil {
		t.Fatal(err)
	}
	if value, ok := s.at("k", 2); !ok || string(value) != "v" {
		t.Fatal("lost", value, ok)
	}

	// A shard that has given everything away must not get it back.
	apply(t, s, command{Op: "freeze", Move: move{Epoch: 1, Arcs: whole()}})
	apply(t, s, command{Op: "release", Move: move{Epoch: 1, Arcs: whole()}})
	now, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	again := newShard(s.now, whole())
	if err := again.Restore(s.applied, now); err != nil {
		t.Fatal(err)
	}
	if again.owns("k") {
		t.Fatal("serves what it released")
	}
}
