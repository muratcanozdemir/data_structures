// Command kvnode runs one node of the key-value store.
package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/muratcanozdemir/data_structures/capstone/kv"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	id := flag.String("id", "", "this node's ID in the config")
	configPath := flag.String("config", "cluster.json", "cluster configuration")
	data := flag.String("data", "", "data directory (default data/<id>)")
	flag.Parse()
	if *data == "" {
		*data = "data/" + *id
	}
	if err := run(*id, *configPath, *data); err != nil {
		log.Fatal(err)
	}
}

func run(id, configPath, data string) error {
	var config kv.Config
	if err := serve.Config(configPath, &config); err != nil {
		return err
	}
	node, err := kv.Open(id, data, config, kv.Options{})
	if err != nil {
		return err
	}
	defer node.Close()

	log.Printf("node %s", id)
	return serve.Run(map[string]http.Handler{config.Nodes[id]: node.Handler()})
}
