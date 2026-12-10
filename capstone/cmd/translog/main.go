// Command translog runs a transparency log and its witnesses: all those in the
// config file, or with -id just one. With -demo it instead plays a log that
// shows two histories, and prints who notices.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/serve"
	"github.com/muratcanozdemir/data_structures/capstone/translog"
)

type config struct {
	Log       string            `json:"log"`
	Quorum    int               `json:"quorum"`
	Witnesses map[string]string `json:"witnesses"`
}

func main() {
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

// key loads the named private key, making it on first use. Everyone reading
// public keys from one directory stands in for handing them out in advance.
func key(dir, name string) (ed25519.PrivateKey, error) {
	path := filepath.Join(dir, name+".key")
	seed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		seed = make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		// Linking a finished file lets processes starting together agree on one.
		var temporary *os.File
		if temporary, err = os.CreateTemp(dir, "key-*"); err != nil {
			return nil, err
		}
		defer os.Remove(temporary.Name())
		_, writeErr := temporary.Write(seed)
		if err = errors.Join(writeErr, temporary.Sync(), temporary.Close()); err != nil {
			return nil, err
		}
		if err = os.Link(temporary.Name(), path); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		seed, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not a key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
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
	logKey, err := key(data, "log")
	if err != nil {
		return err
	}
	trust := translog.Trust{Origin: "demo", Log: logKey.Public().(ed25519.PublicKey),
		Witnesses: map[string]ed25519.PublicKey{}, Quorum: c.Quorum}
	keys, urls := map[string]ed25519.PrivateKey{}, map[string]string{}
	for name, address := range c.Witnesses {
		if keys[name], err = key(data, name); err != nil {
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
