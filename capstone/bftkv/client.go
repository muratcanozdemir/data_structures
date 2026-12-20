package bftkv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// Client issues commands under one identity. It is not safe for concurrent use,
// and two clients must not share an identity.
type Client struct {
	Name   string
	Key    ed25519.PrivateKey
	Config Config
	HTTP   *http.Client
	seq    uint64
	// The changes to the replica set this client has learned of.
	changes []hotstuff.Change
}

// Members returns the replica set as far as this client knows.
func (c *Client) Members() map[string]hotstuff.Member {
	if n := len(c.changes); n > 0 {
		return maps.Clone(c.changes[n-1].Members)
	}
	members := map[string]hotstuff.Member{}
	for id, key := range c.Config.Replicas {
		members[id] = hotstuff.Member{Key: key, Address: c.Config.Nodes[id]}
	}
	return members
}

// matching is how many of a set must say the same: one more than could all be
// lying.
func matching(set map[string]hotstuff.Member) int { return (len(set)-1)/3 + 1 }

// ANCHOR: client

// Do sends a command to every replica and returns the reply that enough of them
// agree on. An error leaves it unknown whether the command ran. If too few
// agree, it looks for a change to the replica set and tries the new one.
func (c *Client) Do(ctx context.Context, op int, key string, value []byte) (_ Reply, err error) {
	ctx, end := requests.Within(ctx)
	defer end(&err)
	// The clock keeps the numbers rising from one run to the next.
	c.seq = max(c.seq+1, uint64(time.Now().UnixNano()))
	command := Command{Client: c.Name, Seq: c.seq, Op: op, Key: key, Value: value}.Sign(c.Key)
	body, err := json.Marshal(command)
	if err != nil {
		return Reply{}, err
	}
	for {
		set := c.Members()
		answer, ok := c.agreed(ctx, set, http.MethodPost, "/command", body, matching(set))
		if ok {
			var reply Reply
			return reply, json.Unmarshal([]byte(answer), &reply)
		}
		// The same command goes again, so it cannot run twice.
		if before := len(c.changes); ctx.Err() != nil || c.Refresh(ctx) == before {
			return Reply{}, errors.New("not enough replicas agree; the command may or may not have run")
		}
	}
}

// agreed asks every replica of a set and returns the first answer that enough
// of them give.
func (c *Client) agreed(ctx context.Context, set map[string]hotstuff.Member, method, path string,
	body []byte, enough int) (string, bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the stragglers are not needed
	answers := make(chan string, len(set))
	for _, m := range set {
		go func() {
			answer, err := c.ask(ctx, method, m.Address, path, body)
			if err != nil {
				answer = ""
			}
			answers <- answer
		}()
	}
	count := map[string]int{}
	for range set {
		if answer := <-answers; answer != "" {
			if count[answer]++; count[answer] == enough {
				return answer, true
			}
		}
	}
	return "", false
}

// ANCHOR_END: client

// Refresh follows the changes to the replica set, and returns how many there
// have been. It believes a change once more of the set it replaces report it
// than could all be lying, and only if the administrator signed it.
func (c *Client) Refresh(ctx context.Context) int {
	for c.next(ctx) {
	}
	return len(c.changes)
}

// next learns of the change after those known, if there is one.
func (c *Client) next(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second) // some may be gone
	defer cancel()
	set, epoch := c.Members(), len(c.changes)
	answers := make(chan []hotstuff.Change, len(set))
	for _, m := range set {
		go func() {
			var changes []hotstuff.Change
			if answer, err := c.ask(ctx, http.MethodGet, m.Address, "/changes", nil); err == nil {
				json.Unmarshal([]byte(answer), &changes)
			}
			answers <- changes
		}()
	}
	count := map[string]int{}
	for range set {
		changes := <-answers
		if len(changes) <= epoch {
			continue
		}
		change := changes[epoch]
		if change.Epoch != uint64(epoch) || change.Verify(c.Config.Admin) != nil {
			continue
		}
		if count[string(change.Signature)]++; count[string(change.Signature)] == matching(set) {
			c.changes = append(c.changes, change)
			return true
		}
	}
	return false
}

// Reconfigure replaces the replica set, and returns once the new one is in
// force. It takes the administrator's key.
func (c *Client) Reconfigure(ctx context.Context, admin ed25519.PrivateKey, members map[string]hotstuff.Member) error {
	change := hotstuff.Change{Epoch: uint64(c.Refresh(ctx)), Members: members}.Sign(admin)
	if err := change.Verify(c.Config.Admin); err != nil {
		return err
	}
	body, err := json.Marshal(change)
	if err != nil {
		return err
	}
	for round := 1; ; round++ {
		// A replica that restarts forgets what it was asked, so ask again,
		// less often the longer the change takes.
		for _, m := range c.Members() {
			attempt, cancel := context.WithTimeout(ctx, time.Second)
			c.ask(attempt, http.MethodPost, m.Address, "/reconfigure", body)
			cancel()
		}
		if err := backoff.Sleep(ctx, backoff.Delay(round, 200*time.Millisecond, 2*time.Second)); err != nil {
			return fmt.Errorf("the change may or may not take effect: %w", err)
		}
		if c.Refresh(ctx) > int(change.Epoch) {
			if !bytes.Equal(c.changes[change.Epoch].Signature, change.Signature) {
				return errors.New("another change took effect instead")
			}
			return nil
		}
	}
}

// plain is the default client, with its requests counted and traced.
var plain = &http.Client{Transport: telemetry.Transport(nil)}

func (c *Client) ask(ctx context.Context, method, address, path string, body []byte) (string, error) {
	request, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	client := c.HTTP
	if client == nil {
		client = plain
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 2*maxCommand))
	if err == nil && response.StatusCode/100 != 2 {
		err = fmt.Errorf("%s", response.Status)
	}
	return string(answer), err
}
