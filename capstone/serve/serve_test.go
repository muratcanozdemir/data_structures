package serve

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	var got struct{ Nodes []string }
	if err := Config(path, &got); err == nil {
		t.Error("read a file that is not there")
	}
	os.WriteFile(path, []byte(`{"nodes": ["a", "b"]}`), 0o600)
	if err := Config(path, &got); err != nil || len(got.Nodes) != 2 {
		t.Errorf("%+v %v", got, err)
	}
	os.WriteFile(path, []byte("{"), 0o600)
	if err := Config(path, &got); err == nil {
		t.Error("accepted half a file")
	}
}

// Processes starting together must all come away with the same key.
func TestKeyIsMadeOnce(t *testing.T) {
	dir := t.TempDir()
	got := make([]string, 16)
	var starting sync.WaitGroup
	for i := range got {
		starting.Go(func() {
			key, err := Key(dir, "node")
			if err != nil {
				t.Error(err)
			}
			got[i] = string(key)
		})
	}
	starting.Wait()
	for _, key := range got {
		if key != got[0] {
			t.Fatal("two keys for one name")
		}
	}
	other, err := Key(dir, "other")
	if err != nil || string(other) == got[0] {
		t.Errorf("another name, the same key: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Errorf("%d files for two keys", len(left))
	}
	// One left by a process that stopped while making a key is cleared away.
	left := filepath.Join(dir, "node.key.tmp-1")
	os.WriteFile(left, []byte("half"), 0o600)
	if _, err := Key(dir, "node"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("a half written key was left")
	}
	os.WriteFile(filepath.Join(dir, "bad.key"), []byte("short"), 0o600)
	if _, err := Key(dir, "bad"); err == nil {
		t.Error("accepted a short key")
	}
	if _, err := Key(filepath.Join(dir, "none"), "node"); err == nil {
		t.Error("made a key in a directory that is not there")
	}
}

func free(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestRunUntilInterrupted(t *testing.T) {
	address := free(t)
	done := make(chan error, 1)
	go func() {
		done <- Run(map[string]http.Handler{address: http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "here") })})
	}()
	// Run listens for the signal before it serves, so once it answers the
	// signal can be sent.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if response, err := http.Get("http://" + address); err == nil {
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if string(body) != "here" {
				t.Errorf("answered %q", body)
			}
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	syscall.Kill(os.Getpid(), syscall.SIGINT)
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still running")
	}
}

func TestRunReportsAFailedListener(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	err = Run(map[string]http.Handler{free(t): http.NotFoundHandler(), taken.Addr().String(): http.NotFoundHandler()})
	if err == nil {
		t.Error("served on an address in use")
	}
}

func TestRelistenWaitsForTheAddress(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := held.Addr().String()
	if l, err := Relisten(address, 100*time.Millisecond); err == nil {
		l.Close()
		t.Fatal("listened on an address that is held")
	}
	time.AfterFunc(200*time.Millisecond, func() { held.Close() })
	l, err := Relisten(address, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

func TestLocalServesAHandlerSetLater(t *testing.T) {
	var handler http.Handler
	url, stop, err := Local(&handler)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "hello") })
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if string(body) != "hello" {
		t.Fatalf("got %q", body)
	}
}
