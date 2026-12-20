// Command proximity serves the map page and its API.
package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/muratcanozdemir/data_structures/capstone/proximity"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	listen := flag.String("listen", "127.0.0.1:8090", "address to serve on")
	size := flag.Int("size", 40, "streets in each direction")
	seed := flag.Uint64("seed", 1, "which city to generate")
	flag.Parse()
	if *size < 4 || *size > 300 {
		log.Fatal("size must be between 4 and 300")
	}
	index := proximity.NewIndex(proximity.Generate(*size, *size, *seed))
	if err := serve.Run(map[string]http.Handler{*listen: index.Handler()}); err != nil {
		log.Fatal(err)
	}
}
