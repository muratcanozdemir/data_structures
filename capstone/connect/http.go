package connect

import (
	"context"
	"fmt"
	"net/http"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// IdempotencyHeader names the HTTP header by which a caller of a Webhook says
// that a request is the same as one before.
const IdempotencyHeader = "Idempotency-Key"

// ANCHOR: webhook

// Webhook is a channel adapter for an application that can only make HTTP
// requests: a POST of {"key", "value", "headers"} becomes a message on the
// topic. A request repeated under the same Idempotency-Key is stored once.
func Webhook(client *mq.Client, topic string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST a message", http.StatusMethodNotAllowed)
			return
		}
		var in line
		if !jsonhttp.Read(w, r, &in, maxLine) {
			return
		}
		p := mq.Publication{Key: in.Key, Value: in.Value, Headers: in.Headers}
		if id := r.Header.Get(IdempotencyHeader); id != "" {
			p.Producer, p.Seq = "web/"+topic+"/"+id, 1
		}
		receipt, err := client.Produce(r.Context(), topic, p)
		switch {
		case mq.Conflict(err):
			http.Error(w, "this key was used for another message", http.StatusConflict)
		case mq.Refused(err):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case err != nil:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "the broker did not answer", http.StatusServiceUnavailable)
		default:
			moved.Inc("from_http")
			jsonhttp.Reply(w, receipt)
		}
	})
}

// ANCHOR_END: webhook

// ANCHOR: call

// Call is a channel adapter the other way: a handler that gives each message of
// a topic to an application by an HTTP POST. The application may be given a
// message more than once, and can tell by its key and value or by a number of
// its own in them. A refusal marks the message invalid; anything else is tried
// again.
func Call(client *http.Client, url string) mq.Handler {
	return func(ctx context.Context, m broker.Message) ([]broker.Outgoing, error) {
		err := jsonhttp.Call(ctx, client, http.MethodPost, url, line{m.Key, m.Value, m.Headers}, nil, 0)
		if mq.Refused(err) {
			return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
		}
		if err == nil {
			moved.Inc("to_http")
		}
		return nil, err
	}
}

// ANCHOR_END: call
