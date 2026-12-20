// Command stream runs one windowed aggregation over a broker topic. It needs a
// broker and an object store:
//
//	go run ./cmd/broker -id b1    # and b2, b3
//	go run ./cmd/objstore
//	go run ./cmd/stream
//
// Running a second copy does no harm: they arrive at the same results, and each
// is written once.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/stream"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	path := flag.String("config", "stream.json", "JSON file describing the job")
	flag.Parse()

	var config stream.Config
	if err := serve.Config(*path, &config); err != nil {
		log.Fatal(err)
	}
	job, err := stream.New(config, stream.Options{})
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("%s: %s -> %s", config.Name, config.Input, config.Output)
	if err := job.Run(ctx); err != nil {
		log.Fatal(err)
	}
}
