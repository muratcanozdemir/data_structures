package raft

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// peer is a node plus a trivial state machine: the list of commands applied.
type peer struct {
	node    *Node
	storage Storage
	applied []string
	down    bool
}

type cluster struct {
	t     *testing.T
	rng   *rand.Rand
	ids   []string
	first int // how many of them formed the group
	peers map[string]*peer
	side  map[string]int     // nodes talk only within a side
	cut   map[[2]string]bool // single links, in one direction
	loss  float64
	queue []Message
	// committed records every command seen at each position, by anyone.
	committed []string
	leaders   map[uint64]string // term -> who led it
}

func newCluster(t *testing.T, size int, seed uint64) *cluster {
	return newClusterWithSpares(t, size, 0, seed)
}

// newClusterWithSpares also runs servers that are not yet members.
func newClusterWithSpares(t *testing.T, size, spares int, seed uint64) *cluster {
	c := &cluster{t: t, first: size, rng: rand.New(rand.NewPCG(seed, 7)), peers: map[string]*peer{},
		side: map[string]int{}, cut: map[[2]string]bool{}, leaders: map[uint64]string{}}
	for i := range size + spares {
		id := fmt.Sprintf("n%d", i)
		c.ids = append(c.ids, id)
		c.peers[id] = &peer{storage: &MemoryStorage{}}
	}
	for _, id := range c.ids {
		c.start(id)
	}
	return c
}

// start (re)creates a node from its storage, losing all volatile state.
func (c *cluster) start(id string) {
	p := c.peers[id]
	others := slices.DeleteFunc(slices.Clone(c.ids), func(o string) bool { return o == id })
	join := !slices.Contains(c.ids[:c.first], id)
	if !join {
		others = slices.DeleteFunc(slices.Clone(c.ids[:c.first]), func(o string) bool { return o == id })
	}
	node, err := New(Config{ID: id, Peers: others, Join: join, Rand: c.rng, Storage: p.storage})
	if err != nil {
		c.t.Fatal(err)
	}
	p.node, p.applied, p.down = node, nil, false
}

func (c *cluster) collect(id string) {
	p := c.peers[id]
	c.queue = append(c.queue, p.node.Messages()...)
	snapshot, entries := p.node.Committed()
	if snapshot != nil {
		p.applied = strings.Fields(string(snapshot.Data))
	}
	for _, e := range entries {
		if e.Command != nil {
			p.applied = append(p.applied, string(e.Command))
		}
	}
	for i, command := range p.applied {
		if i == len(c.committed) {
			c.committed = append(c.committed, command)
		} else if c.committed[i] != command {
			c.t.Fatalf("%s applied %q at %d, another applied %q", id, command, i, c.committed[i])
		}
	}
	if p.node.Role() == Leader {
		if other, ok := c.leaders[p.node.Term()]; ok && other != id {
			c.t.Fatalf("two leaders in term %d: %s and %s", p.node.Term(), other, id)
		}
		c.leaders[p.node.Term()] = id
	}
}

func (c *cluster) step() {
	for _, id := range c.ids {
		if !c.peers[id].down {
			c.peers[id].node.Tick()
			c.collect(id)
		}
	}
	for delivered := 0; len(c.queue) > 0; delivered++ {
		if delivered > 100_000 {
			c.t.Fatal("messages never stop")
		}
		m := c.queue[0]
		c.queue = c.queue[1:]
		if c.peers[m.To].down || c.side[m.From] != c.side[m.To] || c.cut[[2]string{m.From, m.To}] || c.rng.Float64() < c.loss {
			continue
		}
		c.peers[m.To].node.Step(m)
		c.collect(m.To)
	}
}

func (c *cluster) run(ticks int) {
	for range ticks {
		c.step()
	}
}

func (c *cluster) leader(side int) *peer {
	var best *peer
	for _, id := range c.ids {
		p := c.peers[id]
		if !p.down && c.side[id] == side && p.node.Role() == Leader &&
			(best == nil || p.node.Term() > best.node.Term()) {
			best = p
		}
	}
	return best
}

func (c *cluster) elect(side int) *peer {
	for range 1000 {
		if p := c.leader(side); p != nil {
			return p
		}
		c.step()
	}
	c.t.Fatal("no leader")
	return nil
}

func (c *cluster) propose(p *peer, command string) {
	p.node.Propose([]byte(command))
	c.collect(p.node.config.ID)
}

func (c *cluster) compact(id string) {
	p := c.peers[id]
	if err := p.node.Compact(p.node.applied, []byte(strings.Join(p.applied, " "))); err != nil {
		c.t.Fatal(err)
	}
}

func (c *cluster) wantAll(want ...string) {
	c.t.Helper()
	for _, id := range c.ids {
		if !slices.Equal(c.peers[id].applied, want) {
			c.t.Fatalf("%s applied %v, want %v", id, c.peers[id].applied, want)
		}
	}
}

func TestReplication(t *testing.T) {
	c := newCluster(t, 3, 1)
	leader := c.elect(0)
	c.propose(leader, "a")
	c.propose(leader, "b")
	c.run(10)
	c.wantAll("a", "b")
}

func TestPartitionedLeaderIsOverruled(t *testing.T) {
	c := newCluster(t, 5, 2)
	old := c.elect(0)
	oldID := old.node.config.ID
	c.side[oldID] = 1
	c.propose(old, "lost")
	var leader *peer
	for range 200 {
		c.step()
		if leader = c.leader(0); leader != nil {
			break
		}
	}
	c.propose(leader, "kept")
	c.run(10)
	c.side[oldID] = 0
	c.run(100)
	c.wantAll("kept")
}

func TestLaggingFollowerGetsSnapshot(t *testing.T) {
	c := newCluster(t, 3, 3)
	leader := c.elect(0)
	var behind string
	for _, id := range c.ids {
		if id != leader.node.config.ID {
			behind = id
		}
	}
	c.peers[behind].down = true
	for _, command := range []string{"a", "b", "c"} {
		c.propose(leader, command)
	}
	c.run(10)
	c.compact(leader.node.config.ID)
	c.start(behind)
	c.run(100)
	c.wantAll("a", "b", "c")
	if c.peers[behind].node.SnapshotIndex() == 0 {
		t.Fatal("caught up without a snapshot")
	}
}

func TestRestartKeepsCommittedEntries(t *testing.T) {
	c := newCluster(t, 3, 4)
	c.propose(c.elect(0), "a")
	c.run(10)
	for _, id := range c.ids {
		c.start(id)
	}
	c.propose(c.elect(0), "b")
	c.run(10)
	c.wantAll("a", "b")
}

// TestChaos mixes partitions, crashes, lost messages and compaction. The
// cluster checks agreement and one-leader-per-term after every message.
func TestChaos(t *testing.T) {
	for seed := range uint64(150) {
		c := newCluster(t, 5, seed)
		for step := range 80 {
			id := c.ids[c.rng.IntN(len(c.ids))]
			switch c.rng.IntN(6) {
			case 0:
				for _, id := range c.ids {
					c.side[id] = c.rng.IntN(2)
				}
			case 1:
				clear(c.side)
			case 2:
				c.peers[id].down = true
			case 3:
				if c.peers[id].down {
					c.start(id)
				}
			case 4:
				if !c.peers[id].down {
					c.compact(id)
				}
			case 5:
				c.loss = c.rng.Float64() * 0.3
			}
			c.run(c.rng.IntN(25))
			for side := range 2 {
				if leader := c.leader(side); leader != nil {
					c.propose(leader, fmt.Sprintf("c%d-%d", step, side))
				}
			}
		}
		clear(c.side)
		c.loss = 0
		for _, id := range c.ids {
			if c.peers[id].down {
				c.start(id)
			}
		}
		c.run(100)
		c.propose(c.elect(0), "last")
		c.run(100)
		c.wantAll(c.committed...)
		if c.committed[len(c.committed)-1] != "last" {
			t.Fatalf("seed %d: cluster stopped making progress", seed)
		}
	}
}

func TestFileStorageRecovers(t *testing.T) {
	dir := t.TempDir()
	open := func() *FileStorage {
		f, err := OpenFileStorage(dir)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	f := open()
	entries := []Entry{{Index: 1, Term: 1, Command: []byte("a")}, {Index: 2, Term: 1, Command: []byte("b")}, {Index: 3, Term: 1, Command: []byte("c")}}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.SetHardState(HardState{Term: 2, Vote: "n1"}))
	must(f.Append(entries))
	must(f.Append([]Entry{{Index: 3, Term: 2, Command: []byte("C")}}))
	must(f.SaveSnapshot(Snapshot{Index: 2, Term: 1, Data: []byte("ab")}, HardState{Term: 2, Vote: "n1"},
		[]Entry{{Index: 3, Term: 2, Command: []byte("C")}}))
	must(f.Append([]Entry{{Index: 4, Term: 2, Command: []byte("d")}}))
	f.Close()

	f = open()
	defer f.Close()
	state, snapshot, got, err := f.Load()
	must(err)
	if state.Term != 2 || state.Vote != "n1" || snapshot.Index != 2 || string(snapshot.Data) != "ab" {
		t.Fatalf("state %+v, snapshot %+v", state, snapshot)
	}
	if len(got) != 2 || string(got[0].Command) != "C" || got[1].Index != 4 {
		t.Fatalf("entries %+v", got)
	}
}

// A crash in SaveSnapshot can leave the new snapshot beside the old log, whose
// entries must then be gone for good, not only ignored.
func TestCrashBetweenSnapshotAndLog(t *testing.T) {
	for name, snapshot := range map[string]Snapshot{
		"log ends before the snapshot": {Index: 100, Term: 2},
		"log disagrees with it":        {Index: 2, Term: 2},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			var f *FileStorage
			restart := func() []Entry {
				t.Helper()
				if f != nil {
					must(f.Close())
				}
				var err error
				f, err = OpenFileStorage(dir)
				must(err)
				_, _, entries, err := f.Load()
				must(err)
				return entries
			}
			restart()
			must(f.Append([]Entry{{Index: 1, Term: 1}, {Index: 2, Term: 1}, {Index: 3, Term: 1}}))
			data, err := gobs.Encode(snapshot)
			must(err)
			must(record.WriteFile(filepath.Join(dir, "snapshot"), data))

			if got := restart(); len(got) != 0 {
				t.Fatalf("kept %+v", got)
			}
			next := snapshot.Index + 1
			must(f.Append([]Entry{{Index: next, Term: 2}}))
			if got := restart(); len(got) != 1 || got[0].Index != next {
				t.Fatalf("entries %+v", got)
			}
			must(f.Close())
		})
	}
}

// A heartbeat says nothing about entries past the one it names, even if the
// leader's commit index is higher. Random schedules rarely hit this.
func TestUnverifiedEntriesAreNotCommitted(t *testing.T) {
	storage := &MemoryStorage{}
	storage.Append([]Entry{{Index: 1, Term: 1, Command: []byte("a")}, {Index: 2, Term: 1, Command: []byte("stale")}})
	node, err := New(Config{ID: "f", Peers: []string{"l", "x"}, Storage: storage})
	if err != nil {
		t.Fatal(err)
	}
	node.Step(Message{Type: AppendRequest, From: "l", Term: 2, Index: 1, LogTerm: 1, Commit: 2})
	if _, entries := node.Committed(); len(entries) != 1 || string(entries[0].Command) != "a" {
		t.Fatalf("committed %+v", entries)
	}
}
