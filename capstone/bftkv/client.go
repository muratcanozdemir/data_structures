package bftkv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Client issues commands under one identity. It is not safe for concurrent use,
// and two clients must not share an identity.
type Client struct {
	Name   string
	Key    ed25519.PrivateKey
	Config Config
	HTTP   *http.Client
	seq    uint64
}

// ANCHOR: client

// Do sends a command to every replica and returns the reply that enough of them
// agree on. An error leaves it unknown whether the command ran.
func (c *Client) Do(ctx context.Context, op int, key string, value []byte) (Reply, error) {
	// The clock keeps the numbers rising from one run to the next.
	c.seq = max(c.seq+1, uint64(time.Now().UnixNano()))
	command := Command{Client: c.Name, Seq: c.seq, Op: op, Key: key, Value: value}.Sign(c.Key)
	body, err := json.Marshal(command)
	if err != nil {
		return Reply{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the stragglers are not needed
	answers := make(chan string, len(c.Config.Nodes))
	for _, address := range c.Config.Nodes {
		go func() {
			answer, err := c.post(ctx, address, body)
			if err != nil {
				answer = ""
			}
			answers <- answer
		}()
	}
	count := map[string]int{}
	for range c.Config.Nodes {
		answer := <-answers
		if answer == "" {
			continue
		}
		if count[answer]++; count[answer] == c.Config.Matching() {
			var reply Reply
			return reply, json.Unmarshal([]byte(answer), &reply)
		}
	}
	return Reply{}, errors.New("not enough replicas agree; the command may or may not have run")
}

// ANCHOR_END: client

func (c *Client) post(ctx context.Context, address string, body []byte) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/command", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 2*maxCommand))
	if err == nil && response.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s", response.Status)
	}
	return string(answer), err
}
