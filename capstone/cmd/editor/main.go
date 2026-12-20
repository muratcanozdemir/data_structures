// Command editor runs the collaborative editor's servers: all those in the
// config file, or with -id just one of them.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/editor"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	config := flag.String("config", "editor.json", "JSON file naming each server and its address")
	id := flag.String("id", "", "run only this server")
	data := flag.String("data", "data/editor", "directory for the documents")
	flag.Parse()
	if err := run(*config, *id, *data); err != nil {
		log.Fatal(err)
	}
}

func run(config, id, data string) error {
	var addresses map[string]string
	if err := serve.Config(config, &addresses); err != nil {
		return err
	}
	if _, ok := addresses[id]; id != "" && !ok {
		return fmt.Errorf("%s has no server %q", config, id)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handlers := map[string]http.Handler{}
	for name, address := range addresses {
		if id != "" && name != id {
			continue
		}
		store, err := editor.Open(filepath.Join(data, name))
		if err != nil {
			return err
		}
		defer store.Close()
		peers := map[string]string{}
		for peer, other := range addresses {
			if peer != name {
				peers[peer] = "http://" + other
			}
		}
		node := editor.NewNode(name, store, peers, editor.Options{})
		go node.Run(ctx, 300*time.Millisecond)
		handlers[address] = node.Handler()
	}
	return serve.Run(handlers)
}
