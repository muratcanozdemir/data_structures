// Command kvnode runs one node of the key-value store.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/kv"
)

func main() {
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
	text, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	var config kv.Config
	if err := json.Unmarshal(text, &config); err != nil {
		return err
	}
	node, err := kv.Open(id, data, config, kv.Options{})
	if err != nil {
		return err
	}
	defer node.Close()

	server := &http.Server{Addr: config.Nodes[id], Handler: node.Handler(),
		ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(deadline)
	}()
	log.Printf("node %s listening on %s", id, server.Addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
