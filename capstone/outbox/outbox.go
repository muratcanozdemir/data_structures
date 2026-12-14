// Package outbox sends the messages queued for one peer, one at a time and in
// order, as gob over HTTP. It is for protocols that repeat what matters: a
// message that cannot be sent is dropped, and no reply is read.
package outbox

import (
	"bytes"
	"context"
	"encoding/gob"
	"io"
	"net/http"
)

// Deliver sends what arrives on queue until ctx is done. address gives the URL
// to post a message to and the value to send there; an empty URL drops it.
func Deliver[M any](ctx context.Context, client *http.Client, queue <-chan M, address func(M) (url string, body any)) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-queue:
			url, value := address(m)
			if url == "" {
				continue
			}
			var body bytes.Buffer
			if err := gob.NewEncoder(&body).Encode(value); err != nil {
				continue
			}
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
			if err != nil {
				continue
			}
			if response, err := client.Do(request); err == nil {
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
			}
		}
	}
}
