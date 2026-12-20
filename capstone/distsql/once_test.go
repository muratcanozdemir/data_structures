package distsql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

// send posts a body as it is, again while the cluster says to.
func (c *cluster) send(node, path, body string) (int, string) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		response, err := http.Post("http://"+c.config.Nodes[node]+path, "application/json", bytes.NewBufferString(body))
		if err != nil {
			c.t.Fatal(err)
		}
		reply, _ := io.ReadAll(response.Body)
		response.Body.Close()
		switch response.StatusCode {
		case http.StatusConflict, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			if time.Now().Before(deadline) {
				continue
			}
		}
		return response.StatusCode, string(bytes.TrimSpace(reply))
	}
}

func numbered(sql, client string, seq int) string {
	body, _ := json.Marshal(body{SQL: sql, Client: client, Seq: uint64(seq)})
	return string(body)
}

func TestNumberedRequestsApplyOnce(t *testing.T) {
	c := newCluster(t)
	c.sql("n1", "CREATE TABLE t (id INT PRIMARY KEY, v INT)")
	expect := func(node, path, body string, status int, reply string) {
		t.Helper()
		got, text := c.send(node, path, body)
		if got != status || (reply != "" && text != reply) {
			t.Fatalf("%s %s: %d %s, want %d %s", path, body, got, text, status, reply)
		}
	}
	rows := func(want string) {
		t.Helper()
		if got := c.sql("n3", "SELECT * FROM t"); got != want {
			t.Fatalf("rows %s, want %s", got, want)
		}
	}

	// Sent again, on another node, an INSERT is answered as before.
	insert := numbered("INSERT INTO t VALUES (1, 10)", "ann", 1)
	expect("n1", "/sql", insert, 200, `{"affected":1}`)
	expect("n2", "/sql", insert, 200, `{"affected":1}`)

	// A late copy does not undo what came after.
	set := numbered("UPDATE t SET v = 20 WHERE id = 1", "ann", 2)
	expect("n1", "/sql", set, 200, "")
	c.sql("n2", "UPDATE t SET v = 30 WHERE id = 1")
	expect("n3", "/sql", set, 200, `{"affected":1,"plan":["primary key lookup on t"]}`)
	rows("[[1 30]]")

	expect("n1", "/sql", insert, http.StatusGone, "")
	expect("n1", "/sql", numbered("DELETE FROM t", "ann", 2), http.StatusUnprocessableEntity, "")
	expect("n1", "/sql", `{"sql":"SELECT * FROM t","client":"ann"}`, http.StatusBadRequest, "")
	expect("n1", "/sql", `{"sql":"SELECT * FROM t","seq":1}`, http.StatusBadRequest, "")
	expect("n1", "/sql", `{"sql":`, http.StatusBadRequest, "")
	// Another client's numbers are its own.
	expect("n1", "/sql", numbered("INSERT INTO t VALUES (2, 0)", "bob", 1), 200, "")
	rows("[[1 30] [2 0]]")

	// A numbered commit, sent again after the transaction is over.
	commit := numbered("", "ann", 3)
	tx := c.begin("n1", false)
	expect("n1", tx, `{"sql":"UPDATE t SET v = 40 WHERE id = 1"}`, 200, "")
	expect("n1", tx+"/commit", commit, 200, "")
	c.sql("n2", "UPDATE t SET v = 50 WHERE id = 1")
	expect("n1", tx+"/commit", commit, 200, "")
	expect("n2", tx+"/commit", commit, 200, "") // a node that never held it

	// The whole transaction run again changes nothing either.
	again := c.begin("n2", false)
	expect("n2", again, `{"sql":"UPDATE t SET v = 40 WHERE id = 1"}`, 200, "")
	expect("n2", again+"/commit", commit, 200, "")
	rows("[[1 50] [2 0]]")

	// A number that never committed is not reported as done.
	expect("n1", tx+"/commit", numbered("", "ann", 4), http.StatusNotFound, "")
	expect("n1", tx+"/commit", "", http.StatusNotFound, "")
	// A commit with no body is as before.
	plain := c.begin("n1", true)
	expect("n1", plain, `{"sql":"DELETE FROM t WHERE id = 2"}`, 200, "")
	expect("n1", plain+"/commit", "", 200, "")
	rows("[[1 50]]")
}

// Copies of one request in flight at once, on every node: one applies.
func TestConcurrentCopiesApplyOnce(t *testing.T) {
	c := newCluster(t)
	c.sql("n1", "CREATE TABLE t (id INT PRIMARY KEY, v INT)")
	for seq := 1; seq <= 3; seq++ {
		insert := numbered(fmt.Sprintf("INSERT INTO t VALUES (%d, 0)", seq), "ann", seq)
		var group sync.WaitGroup
		for _, node := range []string{"n1", "n2", "n3", "n1", "n2", "n3"} {
			group.Go(func() {
				// A second application would fail on the duplicate key.
				if status, reply := c.send(node, "/sql", insert); status != 200 || reply != `{"affected":1}` {
					t.Errorf("%d %s", status, reply)
				}
			})
		}
		group.Wait()
	}
	if got := c.sql("n2", "SELECT * FROM t"); got != "[[1 0] [2 0] [3 0]]" {
		t.Fatal(got)
	}
}
