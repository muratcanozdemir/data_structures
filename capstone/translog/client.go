package translog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/mlog"
)

// Client reads a log without trusting its operator. It remembers the last head
// it accepted, and accepts only heads that extend it.
type Client struct {
	trust Trust
	url   string
	http  *http.Client

	mu   sync.Mutex
	head Head
}

// NewClient reads the log at url.
func NewClient(trust Trust, url string) *Client {
	return &Client{trust: trust, url: url, http: newClient(),
		head: Head{Origin: trust.Origin, Root: mlog.EmptyRoot()}}
}

// Head fetches the newest witnessed head, and checks that it extends the last
// one seen.
func (c *Client) Head(ctx context.Context) (Head, error) {
	var out Checkpoint
	if _, err := call(ctx, c.http, http.MethodGet, c.url+"/checkpoint", nil, &out); err != nil {
		return Head{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A log that has published nothing yet has no head to check.
	if out.Size == 0 && c.head.Size == 0 {
		return c.head, nil
	}
	if err := c.accept(ctx, out); err != nil {
		return Head{}, err
	}
	return c.head, nil
}

// ANCHOR: accept

// accept moves the client to a newer head, if the head is witnessed and the log
// can prove that it only appended.
func (c *Client) accept(ctx context.Context, next Checkpoint) error {
	if err := c.trust.Check(next); err != nil {
		return err
	}
	if next.Size < c.head.Size {
		return fmt.Errorf("the log went back from %d entries to %d", c.head.Size, next.Size)
	}
	var out proofReply
	if c.head.Size > 0 && next.Size > c.head.Size {
		url := fmt.Sprintf("%s/consistency?from=%d&to=%d", c.url, c.head.Size, next.Size)
		if _, err := call(ctx, c.http, http.MethodGet, url, nil, &out); err != nil {
			return err
		}
	}
	if !mlog.VerifyConsistency(c.head.Size, next.Size, out.Proof, c.head.Root, next.Root) {
		return errors.New("the new head does not extend the one seen before")
	}
	c.head = next.Head
	return nil
}

// Entry fetches an entry and checks that it is in the log.
func (c *Client) Entry(ctx context.Context, index uint64) ([]byte, error) {
	var out entryReply
	url := fmt.Sprintf("%s/entry?index=%d", c.url, index)
	if _, err := call(ctx, c.http, http.MethodGet, url, nil, &out); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.accept(ctx, out.Checkpoint); err != nil {
		return nil, err
	}
	if !mlog.VerifyInclusion(mlog.LeafHash(out.Entry), index, c.head.Size, out.Proof, c.head.Root) {
		return nil, errors.New("the entry is not in the log")
	}
	return out.Entry, nil
}

// ANCHOR_END: accept
