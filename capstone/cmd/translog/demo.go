package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/translog"
)

// listen serves a handler, set later, on a free local port.
func listen(handler *http.Handler) (url string, stop func(), err error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	server := &http.Server{ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*handler).ServeHTTP(w, r) })}
	go server.Serve(listener)
	return "http://" + listener.Addr().String(), func() { server.Close() }, nil
}

// demo runs the same dishonest operator against a quorum too small to stop it
// and against a large enough one.
func demo(out io.Writer) error {
	for _, quorum := range []int{2, 3} {
		fmt.Fprintf(out, "4 witnesses, quorum %d\n", quorum)
		if err := splitView(out, quorum); err != nil {
			return err
		}
	}
	return nil
}

func splitView(out io.Writer, quorum int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "translog-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	logPublic, logKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	trust := translog.Trust{Origin: "demo", Log: logPublic,
		Witnesses: map[string]ed25519.PublicKey{}, Quorum: quorum}
	names := []string{"w1", "w2", "w3", "w4"}
	keys, urls := map[string]ed25519.PrivateKey{}, map[string]string{}
	handlers := map[string]*http.Handler{}
	for _, name := range append(slices.Clone(names), "alice's log", "mallory's log") {
		handlers[name] = new(http.Handler)
		url, stop, err := listen(handlers[name])
		if err != nil {
			return err
		}
		defer stop()
		urls[name] = url
	}
	for _, name := range names {
		var public ed25519.PublicKey
		if public, keys[name], err = ed25519.GenerateKey(rand.Reader); err != nil {
			return err
		}
		trust.Witnesses[name] = public
	}

	// The operator keeps two logs under one key: w1 and w2 hear from one, w3
	// and w4 from the other.
	witnesses := map[string]*translog.Witness{}
	for i, operator := range []string{"alice's log", "mallory's log"} {
		group, reach := names[2*i:2*i+2], map[string]string{}
		for _, name := range group {
			peers := map[string]string{}
			for _, peer := range names {
				if peer != name {
					peers[peer] = urls[peer]
				}
			}
			w, err := translog.OpenWitness(dir, name, trust, keys[name], urls[operator], peers)
			if err != nil {
				return err
			}
			witnesses[name], *handlers[name] = w, w.Handler()
		}
		for _, name := range group {
			reach[name] = urls[name]
		}
		entries := filepath.Join(dir, group[0])
		if err := os.Mkdir(entries, 0o700); err != nil {
			return err
		}
		l, err := translog.OpenLog(entries, trust, logKey, reach)
		if err != nil {
			return err
		}
		defer l.Close()
		*handlers[operator] = l.Handler()
		payee := []string{"pay alice", "pay mallory"}[i]
		if _, err := l.Add([]byte(payee)); err != nil {
			return err
		}
		err = l.Publish(ctx)
		client := translog.NewClient(trust, urls[operator])
		entry, readErr := client.Entry(ctx, 0)
		switch {
		case err == nil && readErr == nil:
			fmt.Fprintf(out, "  a client of %s accepts %q\n", operator, entry)
		default:
			fmt.Fprintf(out, "  a client of %s accepts nothing: %v\n", operator, err)
		}
	}

	for range 20 {
		for _, name := range names {
			witnesses[name].Gossip(ctx)
		}
	}
	for _, name := range names {
		if alarm := witnesses[name].Alarm(); alarm != nil {
			fmt.Fprintf(out, "  after gossip, %s raises the alarm: %s\n", name, alarm.Reason)
		}
	}
	return nil
}
