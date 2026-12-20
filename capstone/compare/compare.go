// Package compare holds two experiments: the same network partition run against
// the Raft store (kv) and the leaderless store (dynamo), recording what clients
// experience, and the same queries timed on the row store (sqldb) and the column
// store (columnar).
package compare

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"context"
	"github.com/muratcanozdemir/data_structures/capstone/dynamo"
	"github.com/muratcanozdemir/data_structures/capstone/kv"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

var ids = []string{"n1", "n2", "n3", "n4", "n5"}

// Result is what one store did.
type Result struct {
	Store string
	Keys  int
	// Writes and reads that succeeded on each side of the partition.
	SmallWrites, LargeWrites int
	SmallReads, LargeReads   int
	StaleReads               int // reads that missed an acknowledged write
	Conflicts                int // keys left with two values to reconcile
	LostWrites               int // acknowledged writes gone after healing
	Healing                  time.Duration
}

type network struct {
	mu    sync.Mutex
	split bool
}

func smallSide(id string) bool { return id == "n1" || id == "n2" }

func (n *network) blocked(a, b string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.split && smallSide(a) != smallSide(b)
}

func (n *network) set(split bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.split = split
}

type store struct {
	net       *network
	addresses map[string]string
	closers   []func()
	// repaired reports whether background repair has nothing left to hand over.
	repaired func() bool
}

func (s *store) close() {
	for _, c := range slices.Backward(s.closers) {
		c()
	}
}

// serve starts five HTTP servers, one per handler returned by open.
func serve(open func(id string, addresses map[string]string, net *network) (http.Handler, func(), error)) (*store, error) {
	s := &store{net: &network{}, addresses: map[string]string{}}
	listeners := map[string]net.Listener{}
	for _, id := range ids {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		listeners[id], s.addresses[id] = l, l.Addr().String()
		s.closers = append(s.closers, func() { l.Close() })
	}
	for _, id := range ids {
		handler, closeNode, err := open(id, s.addresses, s.net)
		if err != nil {
			s.close()
			return nil, err
		}
		server := &http.Server{Handler: handler}
		go server.Serve(listeners[id])
		s.closers = append(s.closers, closeNode, func() { server.Close() })
	}
	return s, nil
}

// do sends a request as a client on one side of the network: it can only reach,
// and follow redirects to, nodes on that side.
func (s *store) do(node, method, key, body, contextHeader string) (status int, reply, context string) {
	client := &http.Client{Timeout: 1500 * time.Millisecond, Transport: telemetry.Transport(nil),
		CheckRedirect: func(r *http.Request, _ []*http.Request) error {
			for id, address := range s.addresses {
				if address == r.URL.Host && s.net.blocked(node, id) {
					return errors.New("unreachable")
				}
			}
			return nil
		}}
	request, err := http.NewRequest(method, "http://"+s.addresses[node]+"/kv/"+key, strings.NewReader(body))
	if err != nil {
		return 0, "", ""
	}
	if contextHeader != "" {
		request.Header.Set("X-Context", contextHeader)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, "", ""
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(data), response.Header.Get("X-Context")
}

// retry repeats a request until it succeeds or the time runs out.
func (s *store) retry(patience time.Duration, node, method, key, body, context string) (bool, string, string) {
	for deadline := time.Now().Add(patience); ; time.Sleep(50 * time.Millisecond) {
		status, reply, next := s.do(node, method, key, body, context)
		if status == 200 || status == 204 {
			return true, reply, next
		}
		if time.Now().After(deadline) {
			return false, reply, next
		}
	}
}

func openRaft(dir string) (*store, error) {
	shards := map[string][]string{"s1": {"n1", "n2", "n3"}, "s2": {"n3", "n4", "n5"}, "s3": {"n5", "n1", "n2"}}
	return serve(func(id string, addresses map[string]string, n *network) (http.Handler, func(), error) {
		node, err := kv.Open(id, dir+"/"+id, kv.Config{Nodes: addresses, Shards: shards},
			kv.Options{Tick: 20 * time.Millisecond, Blocked: n.blocked})
		if err != nil {
			return nil, nil, err
		}
		return node.Handler(), func() { node.Close() }, nil
	})
}

func openDynamo(dir string) (*store, error) {
	var nodes []*dynamo.Node
	s, err := serve(func(id string, addresses map[string]string, n *network) (http.Handler, func(), error) {
		node, err := dynamo.Open(id, dir+"/"+id, dynamo.Config{Nodes: addresses},
			dynamo.Options{GossipEvery: 25 * time.Millisecond, SyncEvery: 100 * time.Millisecond,
				Blocked: n.blocked})
		if err != nil {
			return nil, nil, err
		}
		nodes = append(nodes, node)
		return node.Handler(), func() { node.Close() }, nil
	})
	if err != nil {
		return nil, err
	}
	s.repaired = func() bool {
		for _, node := range nodes {
			if pending, err := node.PendingHints(); err != nil || pending > 0 {
				return false
			}
		}
		return true
	}
	return s, nil
}

// values reads a key and returns its values; the Raft store has at most one.
func values(name, reply string) []string {
	if name == "raft" {
		return []string{reply}
	}
	var parsed struct{ Values [][]byte }
	json.Unmarshal([]byte(reply), &parsed)
	var out []string
	for _, v := range parsed.Values {
		out = append(out, string(v))
	}
	return out
}

// The two sides are n1+n2 and n3+n4+n5. Note that in the Raft store a shard's
// own majority may well sit on the two-node side.
//
// experiment writes every key, splits n1 and n2 from the rest, writes every key
// from both sides, reads from both sides, then heals and checks what survived.
func experiment(name string, s *store, keys int) (Result, error) {
	result := Result{Store: name, Keys: keys}
	key := func(i int) string { return fmt.Sprintf("key-%d", i) }
	contexts := make([]string, keys)
	for i := range keys {
		if ok, reply, _ := s.retry(10*time.Second, "n3", "PUT", key(i), "before", ""); !ok {
			return result, fmt.Errorf("%s: setup write failed: %s", name, reply)
		}
		ok, _, context := s.retry(5*time.Second, "n3", "GET", key(i), "", "")
		if !ok {
			return result, fmt.Errorf("%s: setup read failed", name)
		}
		contexts[i] = context
	}

	s.net.set(true)
	time.Sleep(time.Second) // elections and failure detection

	acknowledged := make([][]string, keys)
	for i := range keys {
		for _, side := range []struct {
			node, value string
			count       *int
		}{{"n1", "small", &result.SmallWrites}, {"n4", "large", &result.LargeWrites}} {
			if ok, _, _ := s.retry(500*time.Millisecond, side.node, "PUT", key(i), side.value, contexts[i]); ok {
				*side.count++
				acknowledged[i] = append(acknowledged[i], side.value)
			}
		}
	}
	for i := range keys {
		for _, side := range []struct {
			node  string
			count *int
		}{{"n1", &result.SmallReads}, {"n4", &result.LargeReads}} {
			ok, reply, _ := s.retry(500*time.Millisecond, side.node, "GET", key(i), "", "")
			if !ok {
				continue
			}
			*side.count++
			got := values(name, reply)
			for _, v := range acknowledged[i] {
				if !slices.Contains(got, v) {
					result.StaleReads++
					break
				}
			}
		}
	}

	s.net.set(false)
	healed := time.Now()
	// Matching answers are not enough while a stand-in still holds a write.
	for s.repaired != nil && !s.repaired() {
		if time.Since(healed) > 30*time.Second {
			return result, fmt.Errorf("%s: hints were never delivered", name)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for i := range keys {
		// Wait until every node gives the same answer for this key.
		for {
			var answers []string
			for _, id := range ids {
				if ok, reply, _ := s.retry(5*time.Second, id, "GET", key(i), "", ""); ok {
					got := values(name, reply)
					slices.Sort(got)
					answers = append(answers, strings.Join(got, ","))
				}
			}
			if len(answers) == len(ids) && len(slices.Compact(slices.Clone(answers))) == 1 {
				final := strings.Split(answers[0], ",")
				if len(final) > 1 {
					result.Conflicts++
				}
				for _, v := range acknowledged[i] {
					if !slices.Contains(final, v) {
						result.LostWrites++
					}
				}
				break
			}
			if time.Since(healed) > 30*time.Second {
				return result, fmt.Errorf("%s: replicas never agreed on %s: %q", name, key(i), answers)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	result.Healing = time.Since(healed)
	return result, nil
}

// Run performs the experiment on both stores, using temporary directories.
func Run(keys int) (_ []Result, err error) {
	_, end := partitions.Trace(context.Background())
	defer end(&err)
	var results []Result
	for _, s := range []struct {
		name string
		open func(string) (*store, error)
	}{{"raft", openRaft}, {"dynamo", openDynamo}} {
		dir, err := os.MkdirTemp("", "compare-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		running, err := s.open(dir)
		if err != nil {
			return nil, err
		}
		result, err := experiment(s.name, running, keys)
		running.close()
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}
