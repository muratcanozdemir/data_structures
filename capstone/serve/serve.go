// Package serve has what the commands share: reading a JSON config, keeping
// signing keys, and running HTTP servers until the process is interrupted, or
// for a demo, until its function returns.
package serve

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// Config reads a JSON file into value.
func Config(path string, value any) error {
	text, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(text, value)
}

// Key loads the named private key, making it on first use. Everyone reading
// public keys from one directory stands in for handing them out in advance.
func Key(dir, name string) (ed25519.PrivateKey, error) {
	path := filepath.Join(dir, name+".key")
	seed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		seed = make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		// Linking a finished file lets processes starting together agree on one.
		var temporary *os.File
		if temporary, err = os.CreateTemp(dir, name+".key.tmp-*"); err != nil {
			return nil, err
		}
		defer os.Remove(temporary.Name())
		_, writeErr := temporary.Write(record.Seal(seed))
		if err = errors.Join(writeErr, temporary.Sync(), temporary.Close()); err != nil {
			return nil, err
		}
		// Another process may have made the key, and cleared this one away.
		if err = os.Link(temporary.Name(), path); err != nil && !errors.Is(err, fs.ErrExist) && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		seed, err = os.ReadFile(path)
	}
	if err == nil {
		// With the key in place, no unfinished one is wanted any more.
		err = record.RemoveTemporaries(disk.OS, path)
	}
	if err == nil {
		seed, err = record.Unseal(seed)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not a key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// Relisten listens on an address that was in use a moment ago, as a server's
// is when it comes back after a stop. Something else may take the address in
// between, such as another program's outgoing connection, so it tries again
// until wait is over.
func Relisten(address string, wait time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(wait)
	for {
		listener, err := net.Listen("tcp", address)
		if err == nil || time.Now().After(deadline) {
			return listener, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Local serves a handler, which may be set later through the pointer, on a free
// local port. It returns the server's URL and a function that stops it.
func Local(handler *http.Handler) (url string, stop func(), err error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	server := &http.Server{ReadHeaderTimeout: time.Second,
		Handler: telemetry.Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*handler).ServeHTTP(w, r) }))}
	go server.Serve(listener)
	return "http://" + listener.Addr().String(), func() { server.Close() }, nil
}

// Run serves each address until interrupted or until one of them fails.
func Run(handlers map[string]http.Handler) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, len(handlers))
	var servers []*http.Server
	for address, handler := range handlers {
		server := &http.Server{Addr: address, Handler: telemetry.Server(handler), ReadHeaderTimeout: 5 * time.Second}
		servers = append(servers, server)
		log.Printf("listening on %s", address)
		go func() {
			if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, server := range servers {
		server.Shutdown(deadline)
	}
	return err
}
