// Command distsql runs one node of the distributed SQL database.
package main

import (
	"flag"
	"log"
	"net/http"
	"path/filepath"

	"github.com/muratcanozdemir/data_structures/capstone/distsql"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	id := flag.String("id", "n1", "node ID from the config")
	path := flag.String("config", "distsql.json", "cluster configuration")
	data := flag.String("data", "data/distsql", "data directory")
	flag.Parse()

	var config distsql.Config
	if err := serve.Config(*path, &config); err != nil {
		log.Fatal(err)
	}
	s, err := distsql.Open(*id, filepath.Join(*data, *id), config, group.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	if err := serve.Run(map[string]http.Handler{config.Nodes[*id]: s.Handler()}); err != nil {
		log.Print(err)
	}
}
