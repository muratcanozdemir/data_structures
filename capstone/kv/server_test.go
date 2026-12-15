package kv

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/serve"
)

type testCluster struct {
	t       *testing.T
	config  Config
	dirs    map[string]string
	servers map[string]*Server
	https   map[string]*http.Server
}

// newTestCluster runs five real nodes on localhost with three shards, each
// replicated three times.
func newTestCluster(t *testing.T) *testCluster {
	c := &testCluster{t: t, dirs: map[string]string{}, servers: map[string]*Server{},
		https: map[string]*http.Server{},
		config: Config{Nodes: map[string]string{}, Shards: map[string][]string{
			"s1": {"n1", "n2", "n3"}, "s2": {"n3", "n4", "n5"}, "s3": {"n5", "n1", "n2"},
		}}}
	listeners := map[string]net.Listener{}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("n%d", i)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], c.config.Nodes[id], c.dirs[id] = l, l.Addr().String(), t.TempDir()
	}
	for id, l := range listeners {
		c.start(id, l)
	}
	t.Cleanup(func() {
		for id := range c.servers {
			c.kill(id)
		}
	})
	return c
}

func (c *testCluster) start(id string, listener net.Listener) {
	if listener == nil {
		var err error
		if listener, err = serve.Relisten(c.config.Nodes[id], 10*time.Second); err != nil {
			c.t.Fatal(err)
		}
	}
	s, err := Open(id, c.dirs[id], c.config, Options{Tick: 20 * time.Millisecond, SnapshotEvery: 20})
	if err != nil {
		c.t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go server.Serve(listener)
	c.servers[id], c.https[id] = s, server
}

func (c *testCluster) kill(id string) {
	c.https[id].Close()
	if err := c.servers[id].Close(); err != nil {
		c.t.Error(err)
	}
	delete(c.servers, id)
}

// do sends a request to any live node, retrying while the cluster elects.
func (c *testCluster) do(method, key, body string, headers ...string) (int, string) {
	c.t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(20 * time.Second)
	for {
		for id := range c.servers {
			request, err := http.NewRequest(method, "http://"+c.config.Nodes[id]+"/kv/"+key,
				strings.NewReader(body))
			if err != nil {
				c.t.Fatal(err)
			}
			for i := 0; i < len(headers); i += 2 {
				request.Header.Set(headers[i], headers[i+1])
			}
			response, err := client.Do(request)
			if err != nil {
				continue // redirected to a dead node
			}
			data, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode < 500 {
				return response.StatusCode, string(data)
			}
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("%s %s never succeeded", method, key)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (c *testCluster) want(key, value string) {
	c.t.Helper()
	if status, got := c.do("GET", key, ""); status != 200 || got != value {
		c.t.Fatalf("GET %s = %d %q, want %q", key, status, got, value)
	}
}

func (c *testCluster) put(key, value string) {
	c.t.Helper()
	if status, body := c.do("PUT", key, value); status != 204 {
		c.t.Fatalf("PUT %s = %d %s", key, status, body)
	}
}

func TestStoreSurvivesFailures(t *testing.T) {
	c := newTestCluster(t)
	for i := range 40 {
		c.put(fmt.Sprintf("user/%d", i), fmt.Sprint(i))
	}
	c.want("user/7", "7")
	if status, _ := c.do("DELETE", "user/8", ""); status != 204 {
		t.Fatal("delete failed")
	}
	if status, _ := c.do("GET", "user/8", ""); status != 404 {
		t.Fatalf("deleted key: %d", status)
	}

	// One node down: every shard still has a majority. Write enough for the
	// others to compact, so the node needs a snapshot when it returns.
	c.kill("n3")
	for i := range 150 {
		c.put(fmt.Sprintf("more/%d", i), "x")
	}
	c.start("n3", nil)
	// Now take other members away, so that n3 is needed for a majority.
	c.kill("n1")
	c.kill("n4")
	c.want("user/7", "7")
	c.want("more/149", "x")
	c.put("after", "snapshot")
	c.start("n1", nil)
	c.start("n4", nil)

	// Everything restarts and nothing is lost.
	for _, id := range []string{"n1", "n2", "n3", "n4", "n5"} {
		c.kill(id)
	}
	for _, id := range []string{"n1", "n2", "n3", "n4", "n5"} {
		c.start(id, nil)
	}
	c.want("user/7", "7")
	c.want("more/0", "x")
	c.want("after", "snapshot")
}

func TestRetriedWriteAppliesOnce(t *testing.T) {
	c := newTestCluster(t)
	headers := []string{"X-Client-Id", "alice", "X-Seq", "1"}
	c.do("PUT", "k", "first", headers...)
	c.put("k", "second")
	c.do("PUT", "k", "first", headers...) // a late retry of the first write
	c.want("k", "second")
}
