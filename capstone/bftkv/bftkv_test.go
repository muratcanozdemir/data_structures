package bftkv

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
)

// cluster is four replicas on real sockets, with n5 standing by.
type cluster struct {
	t      *testing.T
	config Config
	keys   map[string]ed25519.PrivateKey
	stops  map[string]func()
	start  func(id string)
}

func newCluster(t *testing.T) *cluster {
	config := Config{Nodes: map[string]string{},
		Replicas: map[string]ed25519.PublicKey{}, Clients: map[string]ed25519.PublicKey{}}
	keys := map[string]ed25519.PrivateKey{}
	generate := func(into map[string]ed25519.PublicKey, name string) {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		into[name], keys[name] = public, private
	}
	listeners := map[string]net.Listener{}
	for i := range 5 {
		id := fmt.Sprint("n", i+1)
		set := config.Replicas
		if i == 4 {
			set = map[string]ed25519.PublicKey{}
		}
		generate(set, id)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], config.Nodes[id] = listener, listener.Addr().String()
	}
	generate(config.Clients, "c")
	admin := map[string]ed25519.PublicKey{}
	generate(admin, "admin")
	config.Admin = admin["admin"]

	dir := t.TempDir()
	stops := map[string]func(){}
	start := func(id string) {
		listener := listeners[id]
		if listener == nil {
			var err error
			if listener, err = serve.Relisten(config.Nodes[id], 10*time.Second); err != nil {
				t.Fatal(err)
			}
		}
		delete(listeners, id)
		server, err := Open(id, filepath.Join(dir, id), config, keys[id], Options{Tick: 20 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		web := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: time.Second}
		go web.Serve(listener)
		stops[id] = func() {
			delete(stops, id)
			web.Close()
			if err := server.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(func() {
		for _, stop := range stops {
			stop()
		}
	})
	for id := range config.Nodes {
		start(id)
	}

	return &cluster{t, config, keys, stops, start}
}

// A real cluster on real sockets: commands survive the loss of one replica, its
// return, and the restart of them all.
func TestCluster(t *testing.T) {
	c := newCluster(t)
	config, keys, stops, start := c.config, c.keys, c.stops, c.start

	client := &Client{Name: "c", Key: keys["c"], Config: config}
	do := func(op int, key, value string) Reply {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		reply, err := client.Do(ctx, op, key, []byte(value))
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	want := func(key, value string) {
		t.Helper()
		if got := do(OpGet, key, ""); string(got.Value) != value || got.Found != (value != "") {
			t.Errorf("%s is %q (found %v), want %q", key, got.Value, got.Found, value)
		}
	}

	do(OpPut, "a", "1")
	want("a", "1")
	stops["n2"]()
	do(OpPut, "b", "2")
	do(OpDelete, "a", "")
	start("n2")
	want("a", "")
	want("b", "2")
	for _, stop := range stops {
		stop()
	}
	for id := range config.Nodes {
		start(id)
	}
	want("b", "2")

	// A name the config does not list gets nowhere.
	stranger := &Client{Name: "stranger", Key: keys["c"], Config: config}
	if _, err := stranger.Do(context.Background(), OpPut, "b", []byte("3")); err == nil {
		t.Error("an unknown client was obeyed")
	}
	want("b", "2")
}

// An administrator replaces a replica while clients go on. One that still has
// the old set follows the change when the old set stops answering it.
func TestReplaceAReplica(t *testing.T) {
	c := newCluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := &Client{Name: "c", Key: c.keys["c"], Config: c.config}
	do := func(client *Client, op int, key, value string) string {
		t.Helper()
		reply, err := client.Do(ctx, op, key, []byte(value))
		if err != nil {
			t.Fatal(err)
		}
		return string(reply.Value)
	}
	do(client, OpPut, "a", "1")

	admin := &Client{Config: c.config}
	members := admin.Members()
	delete(members, "n4")
	members["n5"] = hotstuff.Member{Key: c.keys["n5"].Public().(ed25519.PublicKey), Address: c.config.Nodes["n5"]}
	if err := admin.Reconfigure(ctx, c.keys["c"], members); err == nil {
		t.Fatal("a change not signed by the administrator was accepted")
	}
	if err := admin.Reconfigure(ctx, c.keys["admin"], members); err != nil {
		t.Fatal(err)
	}
	// With n1 gone, the three left include the newcomer.
	c.stops["n4"]()
	c.stops["n1"]()
	do(client, OpPut, "b", "2")
	if got := do(client, OpGet, "a", ""); got != "1" {
		t.Errorf("a is %q after the change", got)
	}
	if client.Refresh(ctx) != 1 {
		t.Error("the client did not learn of the change")
	}

	// The change survives a restart of all.
	c.start("n1")
	for _, stop := range c.stops {
		stop()
	}
	for _, id := range []string{"n1", "n2", "n3", "n5"} {
		c.start(id)
	}
	if got := do(client, OpGet, "b", ""); got != "2" {
		t.Errorf("b is %q after restarting", got)
	}

	// Taking out three of four leaves too few to outvote a liar.
	delete(members, "n5")
	if err := admin.Reconfigure(ctx, c.keys["admin"], members); err == nil {
		t.Error("accepted a set of three")
	}
}
