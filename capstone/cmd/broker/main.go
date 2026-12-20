// Command broker runs one node of the message broker.
package main

import (
	"flag"
	"log"
	"net/http"
	"path/filepath"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	id := flag.String("id", "b1", "node ID from the config")
	path := flag.String("config", "broker.json", "cluster configuration")
	data := flag.String("data", "data/broker", "data directory")
	flag.Parse()

	var config broker.Config
	if err := serve.Config(*path, &config); err != nil {
		log.Fatal(err)
	}
	s, err := broker.Open(*id, filepath.Join(*data, *id), config, broker.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	if err := serve.Run(map[string]http.Handler{config.Nodes[*id]: s.Handler()}); err != nil {
		log.Print(err)
	}
}
