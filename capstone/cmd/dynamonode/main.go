// Command dynamonode runs one node of the leaderless store.
package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/muratcanozdemir/data_structures/capstone/dynamo"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	id := flag.String("id", "", "this node's ID in the config")
	path := flag.String("config", "dynamo.json", "cluster configuration")
	data := flag.String("data", "", "data directory (default data/dynamo-<id>)")
	flag.Parse()
	if *data == "" {
		*data = "data/dynamo-" + *id
	}
	var config dynamo.Config
	if err := serve.Config(*path, &config); err != nil {
		log.Fatal(err)
	}
	node, err := dynamo.Open(*id, *data, config, dynamo.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer node.Close()
	if err := serve.Run(map[string]http.Handler{config.Nodes[*id]: node.Handler()}); err != nil {
		log.Print(err)
	}
}
