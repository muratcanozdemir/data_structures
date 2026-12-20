// Command objstore runs the erasure-coded object store: every node in the
// config file, or with -id just one. Use it with curl:
//
//	curl -L -T photo.jpg localhost:8901/objects/photo.jpg
//	curl -L localhost:8902/objects/photo.jpg -o copy.jpg
//
// Another node can join a running store, and can then take the place of one of
// those that keep the metadata, as the leader does by itself for one that has
// stopped, or by hand:
//
//	objstore -id o9 -listen 127.0.0.1:8909
//	curl -L -X POST localhost:8901/metadata/add/o9
package main

import (
	"flag"
	"fmt"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/objstore"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

type file struct {
	objstore.Config
	Join map[string]string `json:"join"` // nodes that keep only shards
}

func main() {
	defer telemetry.Report()
	path := flag.String("config", "objstore.json", "JSON file with the nodes and the code")
	id := flag.String("id", "", "run only this node")
	listen := flag.String("listen", "", "address of a node that is not in the config")
	data := flag.String("data", "data/objstore", "directory for metadata and shards")
	deadAfter := flag.Duration("dead-after", 10*time.Minute, "silence before a node's shards are moved")
	replaceAfter := flag.Duration("replace-after", 30*time.Minute,
		"silence before a node that keeps the metadata is replaced; 0 for never")
	flag.Parse()
	if *replaceAfter <= 0 {
		*replaceAfter = -1
	}
	if err := run(*path, *id, *listen, *data, *deadAfter, *replaceAfter); err != nil {
		log.Fatal(err)
	}
}

func run(path, id, listen, data string, deadAfter, replaceAfter time.Duration) error {
	var config file
	if err := serve.Config(path, &config); err != nil {
		return err
	}
	all := maps.Clone(config.Nodes)
	maps.Copy(all, config.Join)
	if listen != "" {
		if id == "" {
			return fmt.Errorf("-listen needs -id")
		}
		all[id] = listen
	}
	if _, ok := all[id]; id != "" && !ok {
		return fmt.Errorf("%s has no node %q: give -listen to add it", path, id)
	}
	handlers := map[string]http.Handler{}
	for node, address := range all {
		if id != "" && id != node {
			continue
		}
		server, err := objstore.Open(node, filepath.Join(data, node), config.Config,
			objstore.Options{Address: address, DeadAfter: deadAfter, ReplaceAfter: replaceAfter})
		if err != nil {
			return err
		}
		defer server.Close()
		handlers[address] = server.Handler()
	}
	return serve.Run(handlers)
}
