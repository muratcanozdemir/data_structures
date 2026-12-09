package dynamo

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/merkle"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

const (
	maxValue   = 1 << 20
	maxMessage = 64 << 20
	// contextHeader carries a reader's vector clock back on its next write.
	contextHeader = "X-Context"
)

type recordMessage struct {
	From, Key, HintFor string
	Record             Record
}

type treeRequest struct {
	From  string
	Nodes []int
}

type syncRequest struct {
	From    string
	Buckets []int
	Records map[string]Record
}

type gossipMessage struct {
	From  string
	Beats gossip.Heartbeats
}

// Handler serves clients under /kv/ and /counter/, and peers under /internal/.
func (n *Node) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kv/{key...}", n.get)
	mux.HandleFunc("PUT /kv/{key...}", n.put)
	mux.HandleFunc("DELETE /kv/{key...}", n.put)
	mux.HandleFunc("GET /counter/{key...}", n.get)
	mux.HandleFunc("POST /counter/{key...}", n.add)

	mux.HandleFunc("POST /internal/store", peer(n, func(m recordMessage) (bool, error) {
		return true, n.store(m.Key, m.Record, m.HintFor)
	}, func(m recordMessage) string { return m.From }))
	mux.HandleFunc("POST /internal/fetch", peer(n, func(m recordMessage) (Record, error) {
		return n.held(m.Key)
	}, func(m recordMessage) string { return m.From }))
	mux.HandleFunc("POST /internal/gossip", peer(n, func(m gossipMessage) (gossip.Heartbeats, error) {
		return n.detector.Merge(m.Beats), nil
	}, func(m gossipMessage) string { return m.From }))
	mux.HandleFunc("POST /internal/tree", peer(n, n.treeHashes,
		func(m treeRequest) string { return m.From }))
	mux.HandleFunc("POST /internal/sync", peer(n, n.exchange,
		func(m syncRequest) string { return m.From }))
	return mux
}

func (n *Node) treeHashes(m treeRequest) ([]merkle.Hash, error) {
	records, err := n.shared(m.From)
	if err != nil {
		return nil, err
	}
	t := tree(records)
	hashes := make([]merkle.Hash, len(m.Nodes))
	for i, node := range m.Nodes {
		if node < 1 || node >= len(t) {
			return nil, errors.New("no such tree node")
		}
		hashes[i] = t[node]
	}
	return hashes, nil
}

// exchange merges the caller's records and returns this node's, for the same
// buckets.
func (n *Node) exchange(m syncRequest) (map[string]Record, error) {
	for key, r := range m.Records {
		if err := n.store(key, r, ""); err != nil {
			return nil, err
		}
	}
	mine, err := n.shared(m.From)
	for key := range mine {
		if !slices.Contains(m.Buckets, merkle.Bucket(key)) {
			delete(mine, key)
		}
	}
	return mine, err
}

// peer decodes a message from another member, refusing it if the link is cut.
func peer[In, Out any](n *Node, handle func(In) (Out, error), from func(In) string) http.HandlerFunc {
	return func(w http.ResponseWriter, request *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxMessage))
		var in In
		if err == nil {
			err = decode(data, &in)
		}
		if err != nil {
			http.Error(w, "bad message", http.StatusBadRequest)
			return
		}
		sender := from(in)
		if _, member := n.config.Nodes[sender]; !member || n.blocked(sender) {
			http.Error(w, "unreachable", http.StatusServiceUnavailable)
			return
		}
		out, err := handle(in)
		if err == nil {
			data, err = encode(out)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Write(data)
	}
}

func (n *Node) blocked(other string) bool {
	return n.options.Blocked != nil && (n.options.Blocked(n.id, other) || n.options.Blocked(other, n.id))
}

func (n *Node) call(to, path string, in, out any) error {
	if n.blocked(to) {
		return errors.New("partitioned")
	}
	body, err := encode(in)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(n.done, http.MethodPost,
		"http://"+n.config.Nodes[to]+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	response, err := n.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxMessage))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", to, response.Status)
	}
	return decode(data, out)
}

func (n *Node) sendRecord(to, key string, record Record, hintFor string) error {
	var ok bool
	return n.call(to, "/internal/store", recordMessage{n.id, key, hintFor, record}, &ok)
}

func (n *Node) fetchRecord(from, key string) (Record, error) {
	var r Record
	return r, n.call(from, "/internal/fetch", recordMessage{From: n.id, Key: key}, &r)
}

func (n *Node) gossipOnce() {
	to, beats := n.detector.Beat()
	if to == "" {
		return
	}
	var theirs gossip.Heartbeats
	if n.call(to, "/internal/gossip", gossipMessage{n.id, beats}, &theirs) == nil {
		n.detector.Merge(theirs)
	}
}

func encodeContext(c vclock.Clock) string {
	data, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeContext(text string) (vclock.Clock, error) {
	clock := vclock.Clock{}
	if text == "" {
		return clock, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, err
	}
	return clock, json.Unmarshal(data, &clock)
}

// get answers with every live value, as JSON. Byte values appear in base64.
func (n *Node) get(w http.ResponseWriter, request *http.Request) {
	record, err := n.Get(request.PathValue("key"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set(contextHeader, encodeContext(record.Context()))
	if record.Counter != nil {
		json.NewEncoder(w).Encode(map[string]int64{"counter": record.Counter.Value()})
		return
	}
	values := record.Values()
	if len(values) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(map[string][][]byte{"values": values})
}

func (n *Node) put(w http.ResponseWriter, request *http.Request) {
	past, err := decodeContext(request.Header.Get(contextHeader))
	if err != nil {
		http.Error(w, "bad "+contextHeader, http.StatusBadRequest)
		return
	}
	value, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxValue))
	if err != nil {
		http.Error(w, "value too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	next, err := n.Put(request.PathValue("key"), value, request.Method == http.MethodDelete, past)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set(contextHeader, encodeContext(next))
	w.WriteHeader(http.StatusNoContent)
}

func (n *Node) add(w http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, request.Body, 32))
	delta, parseErr := strconv.ParseInt(string(body), 10, 64)
	if err != nil || parseErr != nil {
		http.Error(w, "body must be an integer", http.StatusBadRequest)
		return
	}
	total, err := n.Add(request.PathValue("key"), delta)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	json.NewEncoder(w).Encode(map[string]int64{"counter": total})
}
