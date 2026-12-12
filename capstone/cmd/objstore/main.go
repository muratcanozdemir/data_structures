// Command objstore runs the erasure-coded object store: every node in the
// config file, or with -id just one. Use it with curl:
//
//	curl -L -T photo.jpg localhost:8901/objects/photo.jpg
//	curl -L localhost:8902/objects/photo.jpg -o copy.jpg
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"github.com/muratcanozdemir/data_structures/capstone/objstore"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
)

func main() {
	path := flag.String("config", "objstore.json", "JSON file with the nodes and the code")
	id := flag.String("id", "", "run only this node")
	data := flag.String("data", "data/objstore", "directory for metadata and shards")
	flag.Parse()
	if err := run(*path, *id, *data); err != nil {
		log.Fatal(err)
	}
}

func run(path, id, data string) error {
	var config objstore.Config
	if err := serve.Config(path, &config); err != nil {
		return err
	}
	if _, ok := config.Nodes[id]; id != "" && !ok {
		return fmt.Errorf("%s has no node %q", path, id)
	}
	handlers := map[string]http.Handler{}
	for node, address := range config.Nodes {
		if id != "" && id != node {
			continue
		}
		server, err := objstore.Open(node, filepath.Join(data, node), config, objstore.Options{})
		if err != nil {
			return err
		}
		defer server.Close()
		handlers[address] = server.Handler()
	}
	return serve.Run(handlers)
}
