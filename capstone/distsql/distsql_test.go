package distsql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
)

type cluster struct {
	ahead   atomic.Int64 // how far the nodes\' clocks have been put forward
	t       *testing.T
	config  Config
	dir     string
	servers map[string]*Server
	stop    map[string]func()
}

func (c *cluster) start(id string, l net.Listener) {
	s, err := Open(id, filepath.Join(c.dir, id), c.config, group.Options{Tick: 20 * time.Millisecond, SnapshotEvery: 30,
		Clock: func() time.Duration { return time.Duration(time.Now().UnixNano() + c.ahead.Load()) }})
	if err != nil {
		c.t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go server.Serve(l)
	c.servers[id], c.stop[id] = s, func() { server.Close(); s.Close() }
}

func newCluster(t *testing.T) *cluster {
	c := &cluster{t: t, dir: t.TempDir(), servers: map[string]*Server{}, stop: map[string]func(){},
		config: Config{Nodes: map[string]string{}, Shards: map[string][]string{}, Spare: []string{"d"}}}
	listeners := map[string]net.Listener{}
	for _, id := range []string{"n1", "n2", "n3"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], c.config.Nodes[id] = l, l.Addr().String()
	}
	for _, shard := range []string{"a", "b", "c", "d"} {
		c.config.Shards[shard] = []string{"n1", "n2", "n3"}
	}
	for id, l := range listeners {
		c.start(id, l)
	}
	t.Cleanup(func() {
		for _, stop := range c.stop {
			stop()
		}
	})
	return c
}

func (c *cluster) post(node, path, sql string) (int, string) {
	body, _ := json.Marshal(map[string]string{"sql": sql})
	response, err := http.Post("http://"+c.config.Nodes[node]+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, err.Error()
	}
	defer response.Body.Close()
	reply, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(bytes.TrimSpace(reply))
}

// sql runs one statement, retrying while the cluster settles.
func (c *cluster) sql(node, statement string) string {
	c.t.Helper()
	var status int
	var reply string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if status, reply = c.post(node, "/sql", statement); status == 200 {
			var result struct{ Rows [][]any }
			json.Unmarshal([]byte(reply), &result)
			return fmt.Sprint(result.Rows)
		}
		if status == 400 {
			break
		}
	}
	c.t.Fatalf("%s: %d %s", statement, status, reply)
	return ""
}

func (c *cluster) begin(node string, serializable bool) string {
	c.t.Helper()
	status, reply := c.post(node, fmt.Sprintf("/tx?serializable=%v", serializable), "-")
	var out struct{ ID uint64 }
	if err := json.Unmarshal([]byte(reply), &out); err != nil || status != 200 {
		c.t.Fatalf("begin: %d %s", status, reply)
	}
	return fmt.Sprintf("/tx/%d", out.ID)
}

func TestSQLAcrossShardsAndNodeLoss(t *testing.T) {
	c := newCluster(t)
	c.sql("n1", "CREATE TABLE accounts (id INT PRIMARY KEY, balance INT, owner TEXT)")
	for i := range 8 {
		c.sql("n2", fmt.Sprintf("INSERT INTO accounts VALUES (%d, 100, 'o%d')", i, i%3))
	}
	c.sql("n3", "CREATE INDEX ON accounts (owner)")
	used := map[string]bool{}
	for i := range 8 {
		used[c.servers["n1"].placement().owner("r/accounts/"+fmt.Sprint(i))] = true
	}
	if len(used) < 2 {
		t.Fatal("rows are not spread over shards")
	}
	if got := c.sql("n1", "SELECT COUNT(*) FROM accounts WHERE owner = 'o1'"); got != "[[3]]" {
		t.Fatal(got)
	}

	// A snapshot does not move, and two writers of a row cannot both commit.
	reader, a, b := c.begin("n1", false), c.begin("n2", false), c.begin("n3", false)
	c.post("n2", a, "UPDATE accounts SET balance = 1 WHERE id = 1")
	c.post("n3", b, "UPDATE accounts SET balance = 2 WHERE id = 1")
	if status, reply := c.post("n2", a+"/commit", ""); status != 200 {
		t.Fatal(status, reply)
	}
	if status, _ := c.post("n3", b+"/commit", ""); status != http.StatusConflict {
		t.Fatal("lost update:", status)
	}
	if _, reply := c.post("n1", reader, "SELECT balance FROM accounts WHERE id = 1"); !bytes.Contains([]byte(reply), []byte("[[100]]")) {
		t.Fatal("snapshot moved:", reply)
	}

	// Write skew on rows in different shards.
	for _, serializable := range []bool{false, true} {
		c.sql("n1", "UPDATE accounts SET balance = 1 WHERE id <= 1")
		first, second := c.begin("n1", serializable), c.begin("n2", serializable)
		for i, tx := range []struct{ node, path string }{{"n1", first}, {"n2", second}} {
			c.post(tx.node, tx.path, "SELECT COUNT(*) FROM accounts WHERE balance = 1")
			c.post(tx.node, tx.path, fmt.Sprintf("UPDATE accounts SET balance = 0 WHERE id = %d", i))
		}
		c.post("n1", first+"/commit", "")
		status, _ := c.post("n2", second+"/commit", "")
		if serializable != (status == http.StatusConflict) {
			t.Fatalf("serializable=%v: %d", serializable, status)
		}
	}

	c.stop["n1"]()
	delete(c.stop, "n1")
	c.sql("n2", "INSERT INTO accounts VALUES (100, 5, 'late')")
	if got := c.sql("n3", "SELECT COUNT(*) FROM accounts"); got != "[[9]]" {
		t.Fatal(got)
	}
}

// A coordinator that disappears between the phases must not leave rows locked,
// nor half a transaction applied.
func TestAbandonedTransactionsAreSettled(t *testing.T) {
	c := newCluster(t)
	c.sql("n1", "CREATE TABLE t (id INT PRIMARY KEY, n INT)")
	for i := range 6 {
		c.sql("n1", fmt.Sprintf("INSERT INTO t VALUES (%d, 0)", i))
	}
	s := c.servers["n1"]
	ctx := t.Context()
	for _, decided := range []bool{false, true} {
		txn, err := s.Begin(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 6 {
			txn.Set(fmt.Sprintf("k%d", i), []byte("v"))
		}
		// Run the protocol by hand and stop part way.
		parts := txn.participants()
		var names []string
		for name := range parts {
			names = append(names, name)
		}
		if len(names) < 2 {
			t.Fatal("one shard only")
		}
		for _, name := range names {
			p := *parts[name]
			p.Primary = names[0]
			if out, err := s.write(ctx, name, command{Op: "prepare", Txn: p}); err != nil || !out.OK {
				t.Fatal(out, err)
			}
		}
		if decided { // the primary commits, and the others never hear
			commit, _ := s.timestamp(ctx)
			if out, err := s.write(ctx, names[0], command{Op: "commit", Txn: prepared{Start: txn.start}, Commit: commit}); err != nil || !out.OK {
				t.Fatal(out, err)
			}
		}

		var wg sync.WaitGroup
		wg.Go(func() {
			reader, err := s.Begin(ctx, false)
			if err != nil {
				t.Error(err)
				return
			}
			if !decided { // undecided and not yet expired: the reader cannot pass
				if _, err := reader.Scan("k", "l"); err == nil {
					t.Error("read through an undecided transaction")
				}
				c.ahead.Add(int64(2 * lockTTL)) // the next to meet it aborts it
				reader, _ = s.Begin(ctx, false)
			}
			pairs, err := reader.Scan("k", "l")
			want := 0
			if decided {
				want = 6
			}
			if err != nil || len(pairs) != want {
				t.Errorf("decided=%v: %d keys, want %d: %v", decided, len(pairs), want, err)
			}
		})
		wg.Wait()
	}
}
