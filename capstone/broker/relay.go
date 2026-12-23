package broker

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// Forwarded is a message that a service passes on from one place to another,
// such as to a channel for dead or invalid messages. Producer and Seq number it
// as they do any message, so that passing it on twice stores it once.
type Forwarded struct {
	Producer   string
	Seq        uint64
	Key, Value string
	Headers    map[string]string
}

// maxForward is larger than what a producer may send, since a message passed on
// carries the headers that say where it came from, and its value may have grown
// in being read from JSON.
const maxForward = 8 * maxBody

// reserved begins the producer names that the broker numbers its own messages
// under. A client that used one could make the broker's next message look like
// an old one, and be lost.
const reserved = "broker/"

// errRefused means that the message will be refused however often it is sent.
var errRefused = errors.New("broker: refused")

// Forward appends a message to a topic through the broker node at address,
// which passes it to the leader. A sequence number already used counts as done:
// the message was stored before. It is not subject to the producers' rate limit.
func Forward(ctx context.Context, client *http.Client, address, topic string, m Forwarded) error {
	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(m); err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+address+"/forward/"+url.PathEscape(topic), bytes.NewReader(body.Bytes()))
	if err != nil {
		return err
	}
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(io.LimitReader(response.Body, 1<<10))
	switch response.StatusCode {
	case http.StatusOK, http.StatusConflict:
		return nil
	case http.StatusBadRequest, http.StatusNotFound:
		return fmt.Errorf("%w by %s: %s: %s", errRefused, address, response.Status, bytes.TrimSpace(text))
	}
	return fmt.Errorf("broker: forwarding to %s: %s", address, response.Status)
}

func (s *Server) forward(w http.ResponseWriter, r *http.Request) {
	topic := r.PathValue("topic")
	keys, known := s.rings[topic]
	if !known {
		http.Error(w, "no such topic", http.StatusNotFound)
		return
	}
	// The leader may be another node, and the body must then be sent again, so
	// it is read only here where it is used.
	var in Forwarded
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxForward))
	if err == nil {
		err = gob.NewDecoder(bytes.NewReader(data)).Decode(&in)
	}
	if err == nil {
		err = errors.Join(checkExtras(in.Headers, 0), s.checkFormat(topic, in.Headers))
	}
	if err != nil {
		http.Error(w, "bad message: "+err.Error(), http.StatusBadRequest)
		return
	}
	p, _ := strconv.Atoi(keys.Shard(in.Key))
	name := partitionName(topic, p)
	if !s.leads(w, r, name) {
		return
	}
	result, ok := s.execute(w, r, name, produce{Producer: in.Producer, Seq: in.Seq, Key: in.Key, Value: in.Value, Headers: in.Headers})
	if !ok {
		return
	}
	receipt := result.(Receipt)
	receipt.Partition = p
	if receipt.stale {
		http.Error(w, "sequence number already used", http.StatusConflict)
		return
	}
	json.NewEncoder(w).Encode(receipt)
}
