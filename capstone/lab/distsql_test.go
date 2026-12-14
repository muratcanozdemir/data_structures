package lab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/distsql"
)

// sqlSystem: a bank on distributed SQL. Clients move money between accounts on
// different shards in interactive transactions, while others audit the lot.
var sqlSystem = system{
	name:  "distributed SQL",
	rots:  true,
	ticks: 8 * chaosTicks, // a transfer is many round trips
	// Once a bad disk has stopped one node, cutting off either of the others
	// stops everything until the network heals, so some runs do little.
	least: 10,
	start: func(s *sim, id string) node {
		config := distsql.Config{Nodes: s.addresses(), Shards: map[string][]string{"a": s.ids, "b": s.ids, "c": s.ids}}
		config.Trace = s.recording()
		server, err := distsql.Open(id, filepath.Join(s.dir, id), config, raftOptions(s, id))
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	},
	setup: func(s *sim) []request {
		out := []request{statement("CREATE TABLE accounts (id INT PRIMARY KEY, balance INT)")}
		for i := range Accounts {
			out = append(out, statement(fmt.Sprintf("INSERT INTO accounts VALUES (%d, %d)", i, Opening)))
		}
		return out
	},
	next: func(s *sim, c int) request {
		if s.rng.IntN(3) == 0 {
			return auditRequest()
		}
		from := s.rng.IntN(Accounts)
		return transferRequest(from, (from+1+s.rng.IntN(Accounts-1))%Accounts)
	},
	final: func(*sim) []request { return []request{auditRequest()} },
	check: checkRecording,
}

func (s *sim) recording() *distsql.Trace {
	if s.recorded == nil {
		s.recorded = &distsql.Trace{}
	}
	return s.recorded
}

// checkRecording looks for replicas that differ, and saves what the shards did
// if TLA_TRACES names a directory, for distsql/spec/check.sh to check.
func checkRecording(s *sim) string {
	if err := s.recorded.Err(); err != nil {
		return "replicas differ: " + err.Error()
	}
	root := os.Getenv("TLA_TRACES")
	if root == "" {
		return ""
	}
	name := strings.NewReplacer(" ", "-", ",", "").Replace(s.system.name)
	dir := filepath.Join(root, fmt.Sprintf("%s-%d", name, s.seed))
	err := os.MkdirAll(dir, 0o755)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "Run.tla"), []byte(s.recorded.TLA()), 0o644)
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func sqlRequest(path, sql string) request {
	body, _ := json.Marshal(map[string]string{"sql": sql})
	return request{key: "bank", model: Bank, method: http.MethodPost, path: path, body: string(body)}
}

// statement prepares the data; it is not part of the checked history.
func statement(sql string) request {
	r := sqlRequest("/sql", sql)
	r.input = Audit{}
	r.answer = func(status int, body string) (any, outcome) { return nil, didNotHappen }
	return r
}

// balances reads the rows of SELECT * as the model's state.
func balances(body string) (string, []int) {
	var result struct{ Rows [][]int }
	json.Unmarshal([]byte(body), &result)
	out := make([]int, Accounts) // a row that is missing reads as empty
	for _, row := range result.Rows {
		if row[0] >= 0 && row[0] < len(out) {
			out[row[0]] = row[1]
		}
	}
	return strings.Trim(fmt.Sprint(out), "[]"), out
}

func auditRequest() request {
	r := sqlRequest("/sql", "SELECT * FROM accounts")
	r.input = Audit{}
	r.answer = func(status int, body string) (any, outcome) {
		state, _ := balances(body)
		return state, judge(status, http.StatusOK)
	}
	return r
}

// transferRequest begins, reads both balances, writes both and commits.
func transferRequest(from, to int) request {
	// Until the commit is sent, nothing can have happened.
	before := func(int, string) (any, outcome) { return nil, didNotHappen }
	step := func(path, sql string, then func(body string) *request) request {
		r := sqlRequest(path, sql)
		r.input, r.answer = Transfer{From: from, To: to}, before
		r.then = func(status int, body string) *request {
			if status != http.StatusOK {
				return nil
			}
			return then(body)
		}
		return r
	}
	return step("/tx", "-", func(body string) *request {
		var tx struct{ ID uint64 }
		json.Unmarshal([]byte(body), &tx)
		path := fmt.Sprintf("/tx/%d", tx.ID)
		read := step(path, "SELECT * FROM accounts", func(body string) *request {
			_, saw := balances(body)
			input := Transfer{from, to, saw[from], saw[to]}
			first := step(path, fmt.Sprintf("UPDATE accounts SET balance = %d WHERE id = %d", saw[from]-1, from), func(string) *request {
				second := step(path, fmt.Sprintf("UPDATE accounts SET balance = %d WHERE id = %d", saw[to]+1, to), func(string) *request {
					commit := sqlRequest(path+"/commit", "-")
					commit.input = input
					commit.answer = func(status int, _ string) (any, outcome) {
						if status == http.StatusConflict || status == http.StatusNotFound {
							return nil, didNotHappen
						}
						return nil, judge(status, http.StatusOK)
					}
					return &commit
				})
				return &second
			})
			return &first
		})
		return &read
	})
}

func TestDistributedSQL(t *testing.T) {
	t.Parallel()
	run(t, sqlSystem)
}
