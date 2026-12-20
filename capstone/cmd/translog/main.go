// Command translog runs a transparency log and its witnesses: all those in the
// config file, or with -id just one. With -demo it instead plays a log that
// shows two histories, and prints who notices.
package main

import (
	"context"
	"crypto/ed25519"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
	"github.com/muratcanozdemir/data_structures/capstone/translog"
)

type config struct {
	Log       string            `json:"log"`
	Quorum    int               `json:"quorum"`
	Witnesses map[string]string `json:"witnesses"`
}

func main() {
	defer telemetry.Report()
	path := flag.String("config", "translog.json", "JSON file with the addresses and the quorum")
	id := flag.String("id", "", `run only "log" or this witness`)
	data := flag.String("data", "data/translog", "directory for entries, keys and heads")
	play := flag.Bool("demo", false, "show a split view being caught, then exit")
	flag.Parse()
	var err error
	if *play {
		err = demo(os.Stdout)
	} else {
		err = run(*path, *id, *data)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func run(path, id, data string) error {
	var c config
	if err := serve.Config(path, &c); err != nil {
		return err
	}
	if _, ok := c.Witnesses[id]; id != "" && id != "log" && !ok {
		return fmt.Errorf("%s has no witness %q", path, id)
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	logKey, err := serve.Key(data, "log")
	if err != nil {
		return err
	}
	trust := translog.Trust{Origin: "demo", Log: logKey.Public().(ed25519.PublicKey),
		Witnesses: map[string]ed25519.PublicKey{}, Quorum: c.Quorum}
	keys, urls := map[string]ed25519.PrivateKey{}, map[string]string{}
	for name, address := range c.Witnesses {
		if keys[name], err = serve.Key(data, name); err != nil {
			return err
		}
		trust.Witnesses[name] = keys[name].Public().(ed25519.PublicKey)
		urls[name] = "http://" + address
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handlers := map[string]http.Handler{}
	if id == "" || id == "log" {
		l, err := translog.OpenLog(data, trust, logKey, urls)
		if err != nil {
			return err
		}
		defer l.Close()
		// Publishing again picks up witnesses that were away.
		go func() {
			for ; ctx.Err() == nil; time.Sleep(time.Second) {
				l.Publish(ctx)
			}
		}()
		handlers[c.Log] = l.Handler()
	}
	for name, address := range c.Witnesses {
		if id != "" && id != name {
			continue
		}
		peers := map[string]string{}
		for peer, url := range urls {
			if peer != name {
				peers[peer] = url
			}
		}
		w, err := translog.OpenWitness(data, name, trust, keys[name], "http://"+c.Log, peers)
		if err != nil {
			return err
		}
		go w.Run(ctx, 500*time.Millisecond)
		handlers[address] = w.Handler()
	}
	return serve.Run(handlers)
}
