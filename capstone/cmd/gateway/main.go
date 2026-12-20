// Command gateway runs one instance of the API gateway. Clients connect to
// -listen; the other gateways use this instance's address in the config.
package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/muratcanozdemir/data_structures/capstone/gateway"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	id := flag.String("id", "", "this gateway's ID in the config")
	path := flag.String("config", "gateway.json", "gateway configuration")
	listen := flag.String("listen", "127.0.0.1:8080", "address for client traffic")
	flag.Parse()
	var config gateway.Config
	if err := serve.Config(*path, &config); err != nil {
		log.Fatal(err)
	}
	g, err := gateway.New(*id, config, gateway.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer g.Close()
	err = serve.Run(map[string]http.Handler{*listen: telemetry.Proxy(g), config.Gateways[*id]: g.AdminHandler()})
	if err != nil {
		log.Print(err)
	}
}
