// Command bftkv runs the HotStuff key-value store: every replica in the config
// file, or with -id just one. It is also its client:
//
//	bftkv put KEY VALUE
//	bftkv get KEY
//	bftkv delete KEY
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bftkv"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
)

type file struct {
	Nodes   map[string]string `json:"nodes"`
	Clients []string          `json:"clients"`
}

func main() {
	path := flag.String("config", "bftkv.json", "JSON file with the addresses and the clients' names")
	id := flag.String("id", "", "run only this replica")
	data := flag.String("data", "data/bftkv", "directory for blocks and keys")
	name := flag.String("client", "cli", "client identity to issue commands as")
	flag.Parse()
	if err := run(*path, *id, *data, *name, flag.Args()); err != nil {
		log.Fatal(err)
	}
}

func run(path, id, data, name string, args []string) error {
	var f file
	if err := serve.Config(path, &f); err != nil {
		return err
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	config := bftkv.Config{Nodes: f.Nodes,
		Replicas: map[string]ed25519.PublicKey{}, Clients: map[string]ed25519.PublicKey{}}
	keys := map[string]ed25519.PrivateKey{}
	load := func(file string, into map[string]ed25519.PublicKey, name string) (err error) {
		if keys[file], err = serve.Key(data, file); err == nil {
			into[name] = keys[file].Public().(ed25519.PublicKey)
		}
		return err
	}
	for node := range f.Nodes {
		if err := load(node, config.Replicas, node); err != nil {
			return err
		}
	}
	for _, client := range f.Clients {
		if err := load("client-"+client, config.Clients, client); err != nil {
			return err
		}
	}
	if len(args) > 0 {
		key, ok := keys["client-"+name]
		if !ok {
			return fmt.Errorf("%s has no client %q", path, name)
		}
		return command(&bftkv.Client{Name: name, Key: key, Config: config}, args)
	}
	if _, ok := f.Nodes[id]; id != "" && !ok {
		return fmt.Errorf("%s has no replica %q", path, id)
	}
	handlers := map[string]http.Handler{}
	for node, address := range f.Nodes {
		if id != "" && id != node {
			continue
		}
		server, err := bftkv.Open(node, filepath.Join(data, node), config, keys[node], bftkv.Options{})
		if err != nil {
			return err
		}
		defer server.Close()
		handlers[address] = server.Handler()
	}
	return serve.Run(handlers)
}

func command(client *bftkv.Client, args []string) error {
	ops := map[string]int{"get": bftkv.OpGet, "put": bftkv.OpPut, "delete": bftkv.OpDelete}
	op, ok := ops[args[0]]
	var value []byte
	switch {
	case ok && op == bftkv.OpPut && len(args) == 3:
		value = []byte(args[2])
	case !ok || op == bftkv.OpPut || len(args) != 2:
		return errors.New("usage: bftkv put KEY VALUE | get KEY | delete KEY")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := client.Do(ctx, op, args[1], value)
	if err != nil || op != bftkv.OpGet {
		return err
	}
	if !reply.Found {
		return errors.New("not found")
	}
	_, err = fmt.Printf("%s\n", reply.Value)
	return err
}
