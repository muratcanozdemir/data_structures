// Package outbox sends the messages queued for one peer, one at a time and in
// order, as gob over HTTP. It is for protocols that repeat what matters: a
// message that cannot be sent is not tried again, and no reply is read. It is
// counted, and handed back as a dead letter to a caller that wants it.
//
// A message larger than PartSize is sent in parts, which an Assembler puts
// together again, so that no size of message is too large to be received. It
// goes beside the others, which may overtake it: a heartbeat must not wait
// behind a snapshot. While one is on its way, the next large one is dropped.
package outbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/gob"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"sync"
)

// PartSize is the most that one request carries.
const PartSize = 8 << 20

// The headers of a part: which sender's message it belongs to, where in the
// message it goes and how long the whole is.
const (
	streamHeader = "X-Part-Stream"
	offsetHeader = "X-Part-Offset"
	totalHeader  = "X-Part-Total"
)

var errBusy = fmt.Errorf("outbox: another large message is still being sent")

// Deliver sends what arrives on queue until ctx is done. address gives the URL
// to post a message to and the value to send there; an empty URL says there is
// nowhere to send it. dead, if not nil, is given each message that could not be
// delivered, and why. It is called between sends, so it must not block.
func Deliver[M any](ctx context.Context, client *http.Client, queue <-chan M, address func(M) (url string, body any), dead func(M, error)) {
	var large sync.WaitGroup
	defer large.Wait()
	busy := make(chan struct{}, 1) // holds one while a large message is on its way
	stream := rand.Text()
	var mu sync.Mutex // one call of dead at a time
	finish := func(m M, reason string, err error) {
		// A send cut short because the sender is stopping is not a failure.
		if err == nil || ctx.Err() != nil {
			return
		}
		deadLetters.Inc(reason)
		if dead != nil {
			mu.Lock()
			defer mu.Unlock()
			dead(m, err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-queue:
			url, value := address(m)
			if url == "" {
				finish(m, "no_address", fmt.Errorf("outbox: nowhere to send it"))
				continue
			}
			var body bytes.Buffer
			if err := gob.NewEncoder(&body).Encode(value); err != nil {
				finish(m, "encoding", err)
				continue
			}
			if body.Len() <= PartSize {
				reason, err := post(ctx, client, url, body.Bytes(), nil)
				finish(m, reason, err)
				continue
			}
			select {
			case busy <- struct{}{}:
				large.Go(func() {
					defer func() { <-busy }()
					reason, err := postParts(ctx, client, url, stream, body.Bytes())
					finish(m, reason, err)
				})
			default:
				finish(m, "busy", errBusy)
			}
		}
	}
}

// postParts sends data in order, and gives up at the first part that fails.
func postParts(ctx context.Context, client *http.Client, url, stream string, data []byte) (reason string, err error) {
	for offset := 0; offset < len(data) && err == nil; offset += PartSize {
		header := http.Header{}
		header.Set(streamHeader, stream)
		header.Set(offsetHeader, strconv.Itoa(offset))
		header.Set(totalHeader, strconv.Itoa(len(data)))
		reason, err = post(ctx, client, url, data[offset:min(offset+PartSize, len(data))], header)
	}
	return reason, err
}

func post(ctx context.Context, client *http.Client, url string, body []byte, header http.Header) (reason string, _ error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "encoding", err
	}
	maps.Copy(request.Header, header)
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
