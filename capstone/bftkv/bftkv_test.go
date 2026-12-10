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
)

// A real cluster on real sockets: commands survive the loss of one replica, its
// return, and the restart of them all.
func TestCluster(t *testing.T) {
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
	for i := range 4 {
		id := fmt.Sprint("n", i+1)
		generate(config.Replicas, id)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], config.Nodes[id] = listener, listener.Addr().String()
	}
	generate(config.Clients, "c")

	dir := t.TempDir()
	stops := map[string]func(){}
	start := func(id string) {
		listener := listeners[id]
		if listener == nil {
			var err error
			if listener, err = net.Listen("tcp", config.Nodes[id]); err != nil {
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
