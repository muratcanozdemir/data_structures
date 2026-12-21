package spanner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
)

var testGroups = []string{"g1", "g2", "g3"}

// cluster is three nodes, each holding a replica of each of three groups, which
// talk over real HTTP on this machine.
type cluster struct {
	t        *testing.T
	nodes    map[string]string
	ids      []string
	handlers map[string]*atomic.Pointer[http.ServeMux]
	dirs     map[string]string
	hosts    map[string]*group.Host
	machines map[string]map[string]*Machine
	mu       sync.Mutex
}

func newCluster(t *testing.T) *cluster {
	c := &cluster{t: t, nodes: map[string]string{}, ids: []string{"n1", "n2", "n3"},
		handlers: map[string]*atomic.Pointer[http.ServeMux]{}, dirs: map[string]string{},
		hosts: map[string]*group.Host{}, machines: map[string]map[string]*Machine{}}
	for _, id := range c.ids {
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
	for _, id := range c.ids {
		c.start(id)
	}
	t.Cleanup(func() {
		for _, id := range c.ids {
			c.stop(id)
		}
	})
	return c
}

func (c *cluster) start(id string) {
	c.t.Helper()
	host, err := group.New(id, c.nodes, group.Options{Tick: 10 * time.Millisecond, SnapshotEvery: 40})
	if err != nil {
		c.t.Fatal(err)
	}
	ms := map[string]*Machine{}
	for _, g := range testGroups {
		ms[g] = NewMachine()
		if err := host.Add(g, c.ids, c.dirs[id]+"/"+g, ms[g]); err != nil {
			c.t.Fatal(err)
		}
	}
	host.Start()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /raft/{group}", host.ServeRaft)
	c.mu.Lock()
	c.hosts[id], c.machines[id] = host, ms
	c.mu.Unlock()
	c.handlers[id].Store(mux)
}

func (c *cluster) stop(id string) {
	c.mu.Lock()
	host := c.hosts[id]
	delete(c.hosts, id)
	c.mu.Unlock()
	if host != nil {
		c.handlers[id].Store(nil)
		if err := host.Close(); err != nil {
			c.t.Error(err)
		}
	}
}

// db returns a client whose clock is off by skew from the real time, and which
// is certain of it to within eps.
func (c *cluster) db(eps, skew time.Duration, opts Options) *DB {
	c.mu.Lock()
	defer c.mu.Unlock()
	var hosts []*group.Host
	for _, id := range c.ids {
		if h := c.hosts[id]; h != nil {
			hosts = append(hosts, h)
		}
	}
	tt := TrueTime{Clock: func() time.Time { return time.Now().Add(skew) }, Epsilon: eps}
	return Open(hosts, testGroups, tt, opts)
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}
