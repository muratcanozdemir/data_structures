// Command ledger runs the whole verified ledger in one process: four HotStuff
// replicas, a transparency log with three witnesses, a prover, and a reader who
// checks everything. Then all four replicas lie to the reader at once.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/ledger"
	"github.com/muratcanozdemir/data_structures/capstone/translog"
)

func main() {
	if err := demo(os.Stdout); err != nil {
		log.Fatal(err)
	}
}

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

func demo(out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "ledger-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	keys := map[string]ed25519.PrivateKey{}
	newKey := func(name string) ed25519.PublicKey {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			panic(err) // no randomness, no demo
		}
		keys[name] = private
		return public
	}
	handlers, urls := map[string]*http.Handler{}, map[string]string{}
	replicas := []string{"r1", "r2", "r3", "r4"}
	witnesses := []string{"w1", "w2", "w3"}
	for _, name := range append(append([]string{"log", "prover"}, replicas...), witnesses...) {
		handlers[name] = new(http.Handler)
		url, stop, err := listen(handlers[name])
		if err != nil {
			return err
		}
		defer stop()
		urls[name] = url
	}

	owners := []string{"alice", "bob", "carol"}
	config := ledger.Config{Nodes: map[string]string{}, Replicas: map[string]ed25519.PublicKey{},
		Balances: []uint64{100, 20, 0}}
	for _, name := range owners {
		config.Owners = append(config.Owners, newKey(name))
	}
	for _, id := range replicas {
		config.Nodes[id] = strings.TrimPrefix(urls[id], "http://")
		config.Replicas[id] = newKey(id)
	}
	for _, id := range replicas {
		r, err := ledger.OpenReplica(id, filepath.Join(dir, id), config, keys[id], ledger.Options{})
		if err != nil {
			return err
		}
		defer r.Close()
		*handlers[id] = r.Handler()
	}

	trust := translog.Trust{Origin: "ledger", Log: newKey("log"),
		Witnesses: map[string]ed25519.PublicKey{}, Quorum: 2}
	reach := map[string]string{}
	for _, name := range witnesses {
		trust.Witnesses[name], reach[name] = newKey(name), urls[name]
		w, err := translog.OpenWitness(dir, name, trust, keys[name], urls["log"], nil)
		if err != nil {
			return err
		}
		*handlers[name] = w.Handler()
	}
	entries := filepath.Join(dir, "log")
	if err := os.Mkdir(entries, 0o700); err != nil {
		return err
	}
	tlog, err := translog.OpenLog(entries, trust, keys["log"], reach)
	if err != nil {
		return err
	}
	defer tlog.Close()
	*handlers["log"] = tlog.Handler()

	prover, err := ledger.NewProver(filepath.Join(dir, "proofs"), config, urls["log"])
	if err != nil {
		return err
	}
	*handlers["prover"] = prover.Handler()
	reader, err := ledger.NewReader(config, translog.NewClient(trust, urls["log"]), urls["prover"])
	if err != nil {
		return err
	}

	fmt.Fprintln(out, "alice has 100, bob 20, carol nothing")
	for _, t := range []ledger.Transfer{
		{From: 0, To: 1, Amount: 30},
		{From: 1, To: 2, Amount: 45},
		{From: 2, To: 0, Amount: 500},
	} {
		height, err := ledger.Send(ctx, nil, config, t.Sign(keys[owners[t.From]]))
		what := fmt.Sprintf("%s pays %s %d", owners[t.From], owners[t.To], t.Amount)
		if err != nil {
			fmt.Fprintf(out, "  %s: refused\n", what)
			continue
		}
		fmt.Fprintf(out, "  %s: ordered, batch %d\n", what, height)
	}

	for {
		start := time.Now()
		more, err := prover.Step(ctx)
		if err != nil {
			return err
		}
		if !more {
			break
		}
		fmt.Fprintf(out, "the prover proved a batch and logged it (%v)\n", time.Since(start).Round(time.Millisecond))
	}
	start := time.Now()
	batches, err := reader.Sync(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "a reader with no balances checked %d batches (%v)\n",
		len(batches), time.Since(start).Round(time.Millisecond))

	// Every replica signs a batch that starts where the reader is and ends
	// with accounts of their own making.
	invented, err := ledger.NewState([]uint64{1_000_000, 20, 0})
	if err != nil {
		return err
	}
	lie := ledger.Header{Height: reader.Height() + 1, From: reader.Root(), To: invented.Root(),
		Transfers: []ledger.Transfer{ledger.Transfer{From: 0, To: 1, Amount: 1, Nonce: 1}.Sign(keys["alice"])}}
	entry := ledger.Entry{Header: lie, Signatures: map[string][]byte{}}
	for _, id := range replicas {
		entry.Signatures[id] = ed25519.Sign(keys[id], lie.Signed())
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := tlog.Add(data); err != nil {
		return err
	}
	if err := tlog.Publish(ctx); err != nil {
		return err
	}
	// The best they can offer as a proof is one of something else.
	honest := *handlers["prover"]
	*handlers["prover"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.RawQuery = "height=1"
		honest.ServeHTTP(w, r)
	})
	if _, err := reader.Sync(ctx); err != nil {
		fmt.Fprintf(out, "all four replicas sign money into being. The reader: %v\n", err)
		return nil
	}
	return errors.New("the reader believed the lie")
}
