// Command lockd runs one node of the lock service.
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/muratcanozdemir/data_structures/capstone/lockd"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	id := flag.String("id", "l1", "node ID from the config")
	path := flag.String("config", "lockd.json", "cluster configuration")
	data := flag.String("data", "data/lockd", "data directory")
	flag.Parse()

	var config lockd.Config
	if err := serve.Config(*path, &config); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(*data, 0o700); err != nil {
		log.Fatal(err)
	}
	s, err := lockd.Open(*id, filepath.Join(*data, *id), config, lockd.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	if err := serve.Run(map[string]http.Handler{config.Nodes[*id]: s.Handler()}); err != nil {
		log.Print(err)
	}
}
