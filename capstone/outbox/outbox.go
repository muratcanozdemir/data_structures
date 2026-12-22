// Package outbox sends the messages queued for one peer, one at a time and in
// order, as gob over HTTP. It is for protocols that repeat what matters: a
// message that cannot be sent is not tried again, and no reply is read. It is
// counted, and handed back as a dead letter to a caller that wants it.
package outbox

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"io"
	"net/http"
)

// Deliver sends what arrives on queue until ctx is done. address gives the URL
// to post a message to and the value to send there; an empty URL says there is
// nowhere to send it. dead, if not nil, is given each message that could not be
// delivered, and why. It is called between sends, so it must not block.
func Deliver[M any](ctx context.Context, client *http.Client, queue <-chan M, address func(M) (url string, body any), dead func(M, error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-queue:
			reason, err := send(ctx, client, address, m)
			// A send cut short because the sender is stopping is not a failure.
			if err == nil || ctx.Err() != nil {
				continue
			}
			deadLetters.Inc(reason)
			if dead != nil {
				dead(m, err)
			}
		}
	}
}

func send[M any](ctx context.Context, client *http.Client, address func(M) (string, any), m M) (reason string, _ error) {
	url, value := address(m)
	if url == "" {
		return "no_address", fmt.Errorf("outbox: nowhere to send it")
	}
	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(value); err != nil {
		return "encoding", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return "encoding", err
	}
	response, err := client.Do(request)
	if err != nil {
		return "unreachable", err
	}
	defer response.Body.Close()
	io.Copy(io.Discard, response.Body)
	if response.StatusCode/100 != 2 {
		return "refused", fmt.Errorf("outbox: %s: %s", url, response.Status)
	}
	return "", nil
}
