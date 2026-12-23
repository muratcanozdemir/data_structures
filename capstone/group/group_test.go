package group

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/outbox"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
)

// list is a state machine that keeps the commands it was given, in memory.
type list struct {
	Commands []string
	Index    uint64
	restored bool
}

func (l *list) Apply(index uint64, command []byte) (any, error) {
	l.Index = index
	if len(command) > 0 {
		l.Commands = append(l.Commands, string(command))
	}
	return len(l.Commands), nil
}
func (l *list) Applied() uint64           { return l.Index }
func (l *list) Snapshot() ([]byte, error) { return json.Marshal(l) }
func (l *list) Close() error              { return nil }
func (l *list) Restore(index uint64, snapshot []byte) error {
	if index <= l.Index {
		return nil
	}
	l.restored = true
	return json.Unmarshal(snapshot, l)
}

type cluster struct {
	t        *testing.T
	nodes    map[string]string
	handlers map[string]*atomic.Pointer[http.ServeMux]
	dirs     map[string]string
	hosts    map[string]*Host
	machines map[string]*list
	members  []string // who the group was formed with

	mu   sync.Mutex
	cut  map[string]bool // nodes no message reaches
	snap uint64          // entries between snapshots
	tick time.Duration
}

func newCluster(t *testing.T, snapshotEvery uint64, members []string, others ...string) *cluster {
	return newClusterAt(t, 20*time.Millisecond, snapshotEvery, members, others...)
}

// newClusterAt is newCluster with time passing more slowly, for machines whose
// state takes a while to encode.
func newClusterAt(t *testing.T, tick time.Duration, snapshotEvery uint64, members []string, others ...string) *cluster {
	c := &cluster{t: t, nodes: map[string]string{}, handlers: map[string]*atomic.Pointer[http.ServeMux]{},
		dirs: map[string]string{}, hosts: map[string]*Host{}, machines: map[string]*list{},
		members: members, cut: map[string]bool{}, snap: snapshotEvery, tick: tick}
	all := append(slices.Clone(members), others...)
	for _, id := range all {
		handler := &atomic.Pointer[http.ServeMux]{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if mux := handler.Load(); mux != nil {
				mux.ServeHTTP(w, r)
				return
			}
			http.Error(w, "down", http.StatusServiceUnavailable)
		}))
		t.Cleanup(server.Close)
		c.nodes[id] = strings.TrimPrefix(server.URL, "http://")
		c.handlers[id], c.dirs[id] = handler, t.TempDir()
	}
	for _, id := range all {
		c.start(id)
	}
	t.Cleanup(func() {
		for _, id := range all {
			c.stop(id)
		}
	})
	return c
}

func (c *cluster) start(id string) {
	c.t.Helper()
	host, err := New(id, c.nodes, Options{Tick: c.tick, SnapshotEvery: c.snap,
		Blocked: func(from, to string) bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.cut[from]
		}})
	if err != nil {
		c.t.Fatal(err)
	}
	c.machines[id] = &list{}
	if err := host.Add("g", c.members, c.dirs[id], c.machines[id]); err != nil {
		c.t.Fatal(err)
	}
	host.Start()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /raft/{group}", host.ServeRaft)
	c.hosts[id] = host
	c.handlers[id].Store(mux)
}

func (c *cluster) stop(id string) {
	if c.hosts[id] != nil {
		c.handlers[id].Store(nil)
		if err := c.hosts[id].Close(); err != nil {
			c.t.Error(err)
		}
		delete(c.hosts, id)
	}
}

func (c *cluster) isolate(id string, cut bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cut[id] = cut
}

func (c *cluster) waitFor(what string, done func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatal("still waiting for " + what)
		}
	}
}

// onLeader tries act on whichever connected node leads until it succeeds.
func (c *cluster) onLeader(act func(context.Context, *Host) error) {
	c.t.Helper()
	c.waitFor("a leader to accept", func() bool {
		for id, h := range c.hosts {
			c.mu.Lock()
			cut := c.cut[id]
			c.mu.Unlock()
			if !cut && h.Leader("g") == id {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return act(ctx, h) == nil
			}
		}
		return false
	})
}

func (c *cluster) execute(command string) {
	c.t.Helper()
	c.onLeader(func(ctx context.Context, h *Host) error {
		_, err := h.Execute(ctx, "g", []byte(command))
		return err
	})
}

// commands reads a node's state machine. A command whose outcome was not known
// is sent again, so it may be there twice.
func (c *cluster) commands(id string) (out []string) {
	c.hosts[id].Read("g", func(m Machine) {
		for _, command := range m.(*list).Commands {
			if !slices.Contains(out, command) {
				out = append(out, command)
			}
		}
	})
	return out
}

func (c *cluster) wantEverywhere(want ...string) {
	c.t.Helper()
	for id := range c.hosts {
		c.waitFor(id+" to apply "+strings.Join(want, " "), func() bool { return slices.Equal(c.commands(id), want) })
	}
}

var three = []string{"a", "b", "c"}

func TestExecute(t *testing.T) {
	c := newCluster(t, 0, three)
	var result any
	c.onLeader(func(ctx context.Context, h *Host) (err error) {
		result, err = h.Execute(ctx, "g", []byte("one"))
		return err
	})
	if result != 1 {
		t.Errorf("the machine's answer: %v", result)
	}
	c.execute("two")
	c.wantEverywhere("one", "two")
	for id, h := range c.hosts {
		if h.Leader("g") != id {
			if _, err := h.Execute(t.Context(), "g", []byte("x")); !errors.Is(err, ErrNotLeader) {
				t.Errorf("a follower took a command: %v", err)
			}
		}
		if !h.Member("g") || !slices.Equal(h.Members("g").Voters, three) {
			t.Errorf("%s sees %+v", id, h.Members("g"))
		}
	}
}

func TestUnknownGroupsAndNodes(t *testing.T) {
	if _, err := New("z", map[string]string{"a": "x"}, Options{}); err == nil {
		t.Error("a host that is not in its own config")
	}
	c := newCluster(t, 0, three)
	h := c.hosts["a"]
	if err := h.Add("other", []string{"a", "z"}, t.TempDir(), &list{}); err == nil {
		t.Error("added a group with an unknown member")
	}
	_, err := h.Execute(t.Context(), "none", nil)
	if !errors.Is(err, ErrNotLeader) || h.Leader("none") != "" || h.Member("none") || h.Read("none", nil) {
		t.Errorf("a group it has no replica of: %v", err)
	}
	if err := h.Change(t.Context(), "g", raft.Change{Type: raft.AddLearner, ID: "z"}); !errors.Is(err, raft.ErrBadChange) {
		t.Errorf("added a node nobody can reach: %v", err)
	}
	for name, request := range map[string]*http.Request{
		"rubbish":       httptest.NewRequest(http.MethodPost, "/raft/g", strings.NewReader("junk")),
		"another group": httptest.NewRequest(http.MethodPost, "/raft/none", strings.NewReader("")),
	} {
		w := httptest.NewRecorder()
		c.handlers["a"].Load().ServeHTTP(w, request)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

// A leader that is cut off cannot commit, and the rest carry on without it.
func TestPartition(t *testing.T) {
	c := newCluster(t, 0, three)
	c.execute("before")
	var old string
	c.waitFor("a leader", func() bool {
		for id, h := range c.hosts {
			if h.Leader("g") == id {
				old = id
			}
		}
		return old != ""
	})
	c.isolate(old, true)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := c.hosts[old].Execute(ctx, "g", []byte("lost")); err == nil {
		t.Error("a node on its own committed a command")
	}
	c.execute("during")
	c.isolate(old, false)
	c.wantEverywhere("before", "during")
}

// Restarted nodes rebuild their machines from the snapshot and the log.
func TestRestartFromSnapshot(t *testing.T) {
	c := newCluster(t, 4, three)
	want := strings.Fields("1 2 3 4 5 6 7 8 9 10")
	for _, command := range want {
		c.execute(command)
	}
	c.wantEverywhere(want...)
	for _, id := range three {
		c.stop(id)
	}
	for _, id := range three {
		c.start(id)
	}
	c.wantEverywhere(want...)
	for _, id := range three {
		restored := false
		c.hosts[id].Read("g", func(Machine) { restored = c.machines[id].restored })
		if !restored {
			t.Errorf("%s replayed everything: it took no snapshot", id)
		}
	}
}

func TestChangeMembers(t *testing.T) {
	c := newCluster(t, 0, three, "d")
	c.execute("old")
	if c.hosts["d"].Member("g") {
		t.Fatal("d is a member before it was added")
	}
	change := func(kind raft.ChangeType, id string) {
		t.Helper()
		c.onLeader(func(ctx context.Context, h *Host) error {
			err := h.Change(ctx, "g", raft.Change{Type: kind, ID: id})
			if errors.Is(err, raft.ErrBadChange) {
				return nil // an earlier try did it
			}
			return err
		})
	}
	change(raft.AddLearner, "d")
	change(raft.Promote, "d")
	c.waitFor("d to have a vote", func() bool { return c.hosts["d"].Members("g").Voter("d") })
	c.wantEverywhere("old")
	change(raft.Remove, "a")
	c.stop("a")
	c.execute("new")
	c.wantEverywhere("old", "new")
}

// A snapshot larger than one request can carry still reaches a member that has
// been away, over several.
func TestLargeSnapshot(t *testing.T) {
	c := newClusterAt(t, 200*time.Millisecond, 5, three)
	c.isolate("c", true)
	filler := strings.Repeat("x", outbox.PartSize/8)
	var want []string
	for i := range 10 {
		want = append(want, strconv.Itoa(i)+filler)
		c.execute(want[i])
	}
	c.isolate("c", false)
	c.waitFor("c to catch up", func() bool {
		var restored bool
		c.hosts["c"].Read("g", func(m Machine) { restored = m.(*list).restored })
		return restored && slices.Equal(c.commands("c"), want)
	})
}
