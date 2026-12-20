// Command bftkv runs the HotStuff key-value store: every replica in the config
// file, standbys included, or with -id just one. It is also its client and its
// administrator:
//
//	bftkv put KEY VALUE
//	bftkv get KEY
//	bftkv delete KEY
//	bftkv members
//	bftkv add ID
//	bftkv remove ID
//	bftkv replace OLD NEW
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bftkv"
	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

type file struct {
	Nodes   map[string]string `json:"nodes"`   // the first replica set
	Standby map[string]string `json:"standby"` // replicas that can be added
	Clients []string          `json:"clients"`
}

func main() {
	defer telemetry.Report()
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
	config := bftkv.Config{Nodes: maps.Clone(f.Nodes),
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
	standby := map[string]ed25519.PublicKey{}
	for node, address := range f.Standby {
		if err := load(node, standby, node); err != nil {
			return err
		}
		config.Nodes[node] = address
	}
	admin := map[string]ed25519.PublicKey{}
	if err := load("admin", admin, "admin"); err != nil {
		return err
	}
	config.Admin = admin["admin"]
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
		client := &bftkv.Client{Name: name, Key: key, Config: config}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		client.Refresh(ctx)
		switch args[0] {
		case "members", "add", "remove", "replace":
			available := map[string]hotstuff.Member{}
			for node, address := range config.Nodes {
				available[node] = hotstuff.Member{Key: keys[node].Public().(ed25519.PublicKey), Address: address}
			}
			return reconfigure(ctx, client, keys["admin"], available, args)
		}
		return command(ctx, client, args)
	}
	if _, ok := config.Nodes[id]; id != "" && !ok {
		return fmt.Errorf("%s has no replica %q", path, id)
	}
	handlers := map[string]http.Handler{}
	for node, address := range config.Nodes {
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

func reconfigure(ctx context.Context, client *bftkv.Client, admin ed25519.PrivateKey,
	available map[string]hotstuff.Member, args []string) error {
	members := client.Members()
	leave := func(id string) error {
		if _, ok := members[id]; !ok {
			return fmt.Errorf("%q is not a member", id)
		}
		delete(members, id)
		return nil
	}
	join := func(id string) error {
		m, ok := available[id]
		if _, already := members[id]; already || !ok {
			return fmt.Errorf("%q is already a member or not in the config", id)
		}
		members[id] = m
		return nil
	}
	var err error
	switch {
	case args[0] == "members" && len(args) == 1:
		for _, id := range slices.Sorted(maps.Keys(members)) {
			fmt.Println(id, members[id].Address)
		}
		return nil
	case args[0] == "add" && len(args) == 2:
		err = join(args[1])
	case args[0] == "remove" && len(args) == 2:
		err = leave(args[1])
	case args[0] == "replace" && len(args) == 3:
		err = errors.Join(leave(args[1]), join(args[2]))
	default:
		return errors.New("usage: bftkv members | add ID | remove ID | replace OLD NEW")
	}
	if err != nil {
		return err
	}
	return client.Reconfigure(ctx, admin, members)
}

func command(ctx context.Context, client *bftkv.Client, args []string) error {
	ops := map[string]int{"get": bftkv.OpGet, "put": bftkv.OpPut, "delete": bftkv.OpDelete}
	op, ok := ops[args[0]]
	var value []byte
	switch {
	case ok && op == bftkv.OpPut && len(args) == 3:
		value = []byte(args[2])
	case !ok || op == bftkv.OpPut || len(args) != 2:
		return errors.New("usage: bftkv put KEY VALUE | get KEY | delete KEY")
	}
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
