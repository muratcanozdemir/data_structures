// Package cmd_test builds every command and runs it as a reader would: the
// demonstrations to the end, and the servers with the sample configs until they
// answer and are interrupted.
package cmd_test

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var binaries string

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "cmd-test-")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		binaries = dir
		if out, err := exec.Command("go", "build", "-o", dir+string(filepath.Separator), "./...").CombinedOutput(); err != nil {
			os.Stderr.Write(out)
			return 1
		}
		return m.Run()
	}())
}

// run runs a command to the end in dir and returns what it printed.
func run(t *testing.T, dir, stdin, name string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, filepath.Join(binaries, name), args...)
	command.Dir, command.Stdin = dir, strings.NewReader(stdin)
	out, err := command.CombinedOutput()
	return string(out), err
}

func succeed(t *testing.T, dir, stdin, name string, args ...string) string {
	t.Helper()
	out, err := run(t, dir, stdin, name, args...)
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}

func wantIn(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

// output is what a running command has printed so far.
type output struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

// serve starts a server in dir. It is interrupted when the test ends, and must
// then stop by itself.
func serve(t *testing.T, dir, name string, args ...string) *output {
	t.Helper()
	printed := &output{}
	command := exec.Command(filepath.Join(binaries, name), args...)
	command.Dir, command.Stdout, command.Stderr = dir, printed, printed
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	t.Cleanup(func() {
		command.Process.Signal(os.Interrupt)
		select {
		case err := <-exited:
			if err != nil {
				t.Errorf("%s: %v\n%s", name, err, printed)
			}
		case <-time.After(30 * time.Second):
			command.Process.Kill()
			t.Errorf("%s did not stop\n%s", name, printed)
		}
		if t.Failed() {
			t.Logf("%s printed:\n%s", name, printed)
		}
	})
	return printed
}

// ask repeats a request until it is answered with the wanted status, and
// returns the body. A cluster needs a moment to choose its leaders.
func ask(t *testing.T, method, url, body string, status int) string {
	t.Helper()
	client := http.Client{Timeout: 10 * time.Second}
	last := ""
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		request, err := http.NewRequest(method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err != nil {
			last = err.Error()
			continue
		}
		data, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode == status {
			return string(data)
		}
		last = response.Status + " " + string(data)
	}
	t.Fatalf("%s %s: still %s", method, url, last)
	return ""
}

var port = regexp.MustCompile(`127\.0\.0\.1:\d+`)

// sample copies a config from the repository into dir, with free ports in place
// of the written ones, so that the test disturbs nothing that is running.
func sample(t *testing.T, dir, name string) (path string, addresses map[string]string) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	addresses = map[string]string{} // written -> used
	var held []net.Listener         // open until all are chosen, so that all differ
	text = port.ReplaceAllFunc(text, func(written []byte) []byte {
		if addresses[string(written)] == "" {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, l)
			addresses[string(written)] = l.Addr().String()
		}
		return []byte(addresses[string(written)])
	})
	for _, l := range held {
		l.Close()
	}
	path = filepath.Join(dir, name)
	if err := os.WriteFile(path, text, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, addresses
}

func free(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// threePorts returns the first of three free ports in a row.
func threePorts(t *testing.T) string {
	t.Helper()
	for range 100 {
		_, first, _ := net.SplitHostPort(free(t))
		n, _ := strconv.Atoi(first)
		var held []net.Listener
		for i := range 3 {
			l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(n+i)))
			if err != nil {
				break
			}
			held = append(held, l)
		}
		for _, l := range held {
			l.Close()
		}
		if len(held) == 3 {
			return first
		}
	}
	t.Fatal("no three free ports in a row")
	return ""
}

var commands = map[string]func(t *testing.T, dir string){
	"bftkv": func(t *testing.T, dir string) {
		config, _ := sample(t, dir, "bftkv.json")
		serve(t, dir, "bftkv", "-config", config)
		client := func(args ...string) (out string, err error) {
			// The servers make the keys, so a client can be too early.
			for range 100 {
				if out, err = run(t, dir, "", "bftkv", append([]string{"-config", config}, args...)...); err == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			return out, err
		}
		if out, err := client("put", "colour", "green"); err != nil {
			t.Fatalf("put: %v %s", err, out)
		}
		out, err := client("get", "colour")
		if err != nil || out != "green\n" {
			t.Errorf("get: %q %v", out, err)
		}
		for _, bad := range [][]string{{"put", "k"}, {"get"}, {"drop", "k"}} {
			out, err := run(t, dir, "", "bftkv", append([]string{"-config", config}, bad...)...)
			if err == nil || !strings.Contains(out, "usage") {
				t.Errorf("%v: %q %v", bad, out, err)
			}
		}
		if out, err := run(t, dir, "", "bftkv", "-config", config, "-id", "nobody"); err == nil {
			t.Errorf("ran a replica that is not in the config: %s", out)
		}
	},
	"broker": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "broker.json")
		for _, id := range []string{"b1", "b2", "b3"} {
			serve(t, dir, "broker", "-config", config, "-id", id)
		}
		url := "http://" + at["127.0.0.1:8201"] + "/topics/jobs/"
		ask(t, "POST", url+"messages", `{"key": "k", "value": "aGVsbG8="}`, http.StatusOK)
	},
	"hnsw": func(t *testing.T, dir string) {
		out := succeed(t, dir, "", "hnsw", "-n", "300", "-queries", "20", "-dim", "8")
		wantIn(t, out, "clustered: 300 vectors", "uniform: 300 vectors", "ef 640")
	},
	"stream": func(t *testing.T, dir string) {
		brokers, at := sample(t, dir, "broker.json")
		for _, id := range []string{"b1", "b2", "b3"} {
			serve(t, dir, "broker", "-config", brokers, "-id", id)
		}
		stores, store := sample(t, dir, "objstore.json")
		serve(t, dir, "objstore", "-config", stores, "-data", filepath.Join(dir, "objects"))
		// The job's config names the nodes by the written ports, so it is
		// rewritten with those the servers were given.
		text, err := os.ReadFile(filepath.Join("..", "stream.json"))
		if err != nil {
			t.Fatal(err)
		}
		text = port.ReplaceAllFunc(text, func(written []byte) []byte {
			return []byte(cmp.Or(at[string(written)], store[string(written)]))
		})
		config := filepath.Join(dir, "stream.json")
		if err := os.WriteFile(config, text, 0o600); err != nil {
			t.Fatal(err)
		}
		topics := "http://" + at["127.0.0.1:8201"] + "/topics/"
		// Events in every partition, then more an hour later to close the
		// first window.
		for _, when := range []int{1000, 3_600_000} {
			for i := range 40 {
				ask(t, "POST", topics+"events/messages",
					fmt.Sprintf(`{"key": "k%d", "value": "{\"time\": %d, \"value\": 2}"}`, i, when), http.StatusOK)
			}
		}
		serve(t, dir, "stream", "-config", config)
		deadline := time.Now().Add(30 * time.Second)
		for {
			written := 0
			for p := range 3 {
				body := ask(t, "GET", fmt.Sprintf("%swindows/partitions/%d", topics, p), "", http.StatusOK)
				written += strings.Count(body, `\"count\":1,\"sum\":2`)
			}
			if written == 40 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d results, not 40", written)
			}
			time.Sleep(100 * time.Millisecond)
		}
	},
	"netcompare": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "netcompare", "-sim", "-size", "1"), "reno", "bbr", "loss  5.0%")
		out := succeed(t, dir, "", "netcompare", "-size", "1")
		wantIn(t, out, "tcp ", "rudp reno", "rudp bbr")
		if out, err := run(t, dir, "", "netcompare", "-protocols", "carrier-pigeon"); err == nil {
			t.Errorf("sent by carrier pigeon: %s", out)
		}
	},
	"compare": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "compare", "-keys", "5"), "5 keys", "acknowledged writes lost")
	},
	"distsql": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "distsql.json")
		for _, id := range []string{"n1", "n2", "n3"} {
			serve(t, dir, "distsql", "-config", config, "-id", id)
		}
		url := "http://" + at["127.0.0.1:8401"] + "/sql"
		ask(t, "POST", url, `{"sql": "CREATE TABLE t (id INT PRIMARY KEY, name TEXT)"}`, http.StatusOK)
		ask(t, "POST", url, `{"sql": "INSERT INTO t VALUES (1, 'ada')"}`, http.StatusOK)
		wantIn(t, ask(t, "POST", url, `{"sql": "SELECT name FROM t"}`, http.StatusOK), "ada")
	},
	"dynamonode": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "dynamo.json")
		for _, id := range []string{"d1", "d2", "d3", "d4", "d5"} {
			serve(t, dir, "dynamonode", "-config", config, "-id", id)
		}
		// Every node must be up before the first write: one that misses its
		// quorum is still stored, so ask would add the number again.
		for written, address := range at {
			if strings.HasPrefix(written, "127.0.0.1:81") {
				ask(t, "GET", "http://"+address+"/kv/nothing", "", http.StatusNotFound)
			}
		}
		url := "http://" + at["127.0.0.1:8101"] + "/counter/visits"
		ask(t, "POST", url, "3", http.StatusOK)
		wantIn(t, ask(t, "GET", url, "", http.StatusOK), `"counter":3`)
	},
	"editor": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "editor.json")
		serve(t, dir, "editor", "-config", config)
		for _, address := range at {
			wantIn(t, ask(t, "GET", "http://"+address+"/status", "", http.StatusOK), "{")
		}
		if out, err := run(t, dir, "", "editor", "-config", config, "-id", "nobody"); err == nil {
			t.Errorf("ran a server that is not in the config: %s", out)
		}
	},
	"gateway": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "gateway.json")
		listen := free(t)
		serve(t, dir, "proximity", "-listen", at["127.0.0.1:8090"], "-size", "4")
		serve(t, dir, "gateway", "-config", config, "-id", "g1", "-listen", listen)
		wantIn(t, ask(t, "GET", "http://"+listen+"/api/map", "", http.StatusOK), "{")
		ask(t, "GET", "http://"+at["127.0.0.1:9101"]+"/stats", "", http.StatusOK)
	},
	"kvnode": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "cluster.json")
		for _, id := range []string{"n1", "n2", "n3", "n4", "n5"} {
			serve(t, dir, "kvnode", "-config", config, "-id", id)
		}
		url := "http://" + at["127.0.0.1:8001"] + "/kv/colour"
		ask(t, "PUT", url, "green", http.StatusNoContent)
		wantIn(t, ask(t, "GET", url, "", http.StatusOK), "green")
	},
	"ledger": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "ledger"), "alice pays bob 30: ordered",
			"carol pays alice 500: refused", "a reader with no balances checked",
			"all four replicas sign money into being. The reader:")
	},
	"lockd": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "lockd.json")
		for _, id := range []string{"l1", "l2", "l3"} {
			serve(t, dir, "lockd", "-config", config, "-id", id)
		}
		url := "http://" + at["127.0.0.1:8301"] + "/locks/report"
		wantIn(t, ask(t, "POST", url, `{"op": "acquire", "owner": "ada", "ttl_ms": 60000}`, http.StatusOK), "token")
	},
	"objstore": func(t *testing.T, dir string) {
		config, at := sample(t, dir, "objstore.json")
		serve(t, dir, "objstore", "-config", config)
		url := "http://" + at["127.0.0.1:8901"] + "/objects/note"
		ask(t, "PUT", url, "kept in shards", http.StatusCreated)
		if got := ask(t, "GET", url, "", http.StatusOK); got != "kept in shards" {
			t.Errorf("read back %q", got)
		}
		for _, bad := range [][]string{{"-listen", "127.0.0.1:0"}, {"-id", "nobody"}} {
			if out, err := run(t, dir, "", "objstore", append([]string{"-config", config}, bad...)...); err == nil {
				t.Errorf("%v was accepted: %s", bad, out)
			}
		}
	},
	"proximity": func(t *testing.T, dir string) {
		listen := free(t)
		serve(t, dir, "proximity", "-listen", listen, "-size", "4")
		wantIn(t, ask(t, "GET", "http://"+listen+"/", "", http.StatusOK), "<")
		if out, err := run(t, dir, "", "proximity", "-size", "3"); err == nil {
			t.Errorf("made a city of size 3: %s", out)
		}
	},
	"search": func(t *testing.T, dir string) {
		// The demonstration sites need three ports in a row.
		listen := free(t)
		first := threePorts(t)
		// The model is used if minilm/fetch.sh has fetched it.
		model, err := filepath.Abs("../data/minilm")
		if err != nil {
			t.Fatal(err)
		}
		_, missing := os.Stat(filepath.Join(model, "model.safetensors"))
		printed := serve(t, dir, "search", "-listen", listen, "-demo-port", first, "-max", "20", "-model", model)
		wantIn(t, ask(t, "GET", "http://"+listen+"/", "", http.StatusOK), "<")
		wantIn(t, printed.String(), "crawl:", "stored")
		if missing == nil {
			wantIn(t, ask(t, "GET", "http://"+listen+"/api/search?q=agreement&mode=meaning", "", http.StatusOK), "/")
		} else {
			wantIn(t, printed.String(), "keyword only")
		}
	},
	"sqldb": func(t *testing.T, dir string) {
		out := succeed(t, dir, strings.Join([]string{
			"CREATE TABLE t (id INT PRIMARY KEY, name TEXT)",
			"-- a comment",
			"",
			"INSERT INTO t VALUES (1, 'ada')",
			"BEGIN",
			"BEGIN",
			"INSERT INTO t VALUES (2, 'bob')",
			"ROLLBACK",
			"COMMIT",
			"BEGIN SERIALIZABLE;",
			"INSERT INTO t VALUES (3, 'cleo')",
			"COMMIT;",
			"BEGIN",
			"INSERT INTO t VALUES (1, 'again')",
			"CHECKPOINT",
			"SELECT id, name FROM t",
		}, "\n"), "sqldb")
		wantIn(t, out, "already in a transaction", "no transaction", "(transaction rolled back)", "1 | ada\n3 | cleo")
		if strings.Contains(out, "bob") {
			t.Errorf("a rolled back row is there:\n%s", out)
		}
		// What was committed is there for the next shell.
		wantIn(t, succeed(t, dir, "SELECT name FROM t", "sqldb"), "ada", "cleo")
	},
	"translog": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "translog", "-demo"), "quorum 2", "raises the alarm", "quorum 3", "accepts nothing")

		config, at := sample(t, dir, "translog.json")
		serve(t, dir, "translog", "-config", config)
		for _, address := range at {
			// Every server of the log and the witnesses is listening.
			ask(t, "GET", "http://"+address+"/nothing", "", http.StatusNotFound)
		}
		if out, err := run(t, dir, "", "translog", "-config", config, "-id", "nobody"); err == nil {
			t.Errorf("ran a witness that is not in the config: %s", out)
		}
	},
	"workflow": func(t *testing.T, dir string) {
		os.WriteFile(filepath.Join(dir, "in"), []byte("data"), 0o600)
		os.WriteFile(filepath.Join(dir, "workflow.json"), []byte(`{"tasks": [
			{"name": "copy", "run": "cp in out", "inputs": ["in"], "outputs": ["out"]},
			{"name": "break", "run": "echo went wrong; false", "deps": ["copy"]}
		]}`), 0o600)
		out := succeed(t, dir, "", "workflow", "copy")
		wantIn(t, out, "copy")
		if data, err := os.ReadFile(filepath.Join(dir, "out")); err != nil || string(data) != "data" {
			t.Errorf("out: %q %v", data, err)
		}
		again := succeed(t, dir, "", "workflow", "copy")
		if again == out {
			t.Errorf("an unchanged task ran again:\n%s", again)
		}
		out, err := run(t, dir, "", "workflow")
		if err == nil {
			t.Error("a failed task did not fail the command")
		}
		wantIn(t, out, "went wrong", "1 task(s) failed")
		if out, err := run(t, dir, "", "workflow", "-f", "none.json"); err == nil {
			t.Errorf("ran a file that is not there: %s", out)
		}
	},
	"zk": func(t *testing.T, dir string) {
		out := succeed(t, dir, "", "zk")
		wantIn(t, out, "accepted for session 1", "with the fee changed to 0:", "the same proof for another result:")
		if strings.Contains(out, "<nil>") {
			t.Errorf("something that should be refused was not:\n%s", out)
		}
	},
	"zkvm": func(t *testing.T, dir string) {
		program, err := filepath.Abs("../zkvm/programs/factor.asm")
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"-program", program, "-in", "2021027"}
		wantIn(t, succeed(t, dir, "", "zkvm", append([]string{"run", "-secret", "1009,2003"}, args...)...), "outputs [1]")
		wantIn(t, succeed(t, dir, "", "zkvm", append([]string{"prove", "-secret", "1009, 2003"}, args...)...), "outputs [1]")
		wantIn(t, succeed(t, dir, "", "zkvm", "verify", "-program", program), "verified", "outputs [1]")
		source, err := filepath.Abs("../zkc/programs/fib.zk")
		if err != nil {
			t.Fatal(err)
		}
		wantIn(t, succeed(t, dir, "", "zkvm", "run", "-program", source, "-in", "20"), "outputs [6765]")
		for _, bad := range [][]string{{}, {"run", "-program", "none"}, {"fly", "-program", program},
			{"run", "-program", "../zkc/compile.go"},
			{"run", "-program", program, "-in", "-1"}} {
			if out, err := run(t, dir, "", "zkvm", bad...); err == nil {
				t.Errorf("%v was accepted: %s", bad, out)
			}
		}
	},
	"sat": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "p cnf 2 2\n1 2 0\n-1 0\n", "sat", "-check"), "s SATISFIABLE", "v -1 2 0")
		wantIn(t, succeed(t, dir, "p cnf 1 2\n1 0\n-1 0\n", "sat", "-check"), "s UNSATISFIABLE")
		if _, err := run(t, dir, "nonsense", "sat"); err == nil {
			t.Error("input that is not DIMACS was accepted")
		}
	},
	"fmindex": func(t *testing.T, dir string) {
		text := filepath.Join(dir, "text.txt")
		if err := os.WriteFile(text, []byte("the cat sat on the mat"), 0o644); err != nil {
			t.Fatal(err)
		}
		wantIn(t, succeed(t, dir, "", "fmindex", "-save", "t.idx", text, "at"), `"at": 3`)
		wantIn(t, succeed(t, dir, "", "fmindex", "-load", "t.idx", "the"), `"the": 2`)
		if _, err := run(t, dir, "", "fmindex"); err == nil {
			t.Error("no arguments were accepted")
		}
	},
	"art": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "art", "-n", "500"), "art B/key")
		if _, err := run(t, dir, "", "art", "-n", "2"); err == nil {
			t.Error("too few keys were accepted")
		}
	},
	"persist": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "persist", "-n", "1000"), "nodes made by Set")
		if _, err := run(t, dir, "", "persist", "-n", "3"); err == nil {
			t.Error("too few entries were accepted")
		}
	},
	"oblivious": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "oblivious", "-n", "4096"), "packed-memory array")
		if _, err := run(t, dir, "", "oblivious", "-n", "3"); err == nil {
			t.Error("too few keys were accepted")
		}
	},
	"vmem": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "vmem", "-frames", "4", "-pages", "16", "-n", "500"), "more memory, more faults")
		if _, err := run(t, dir, "", "vmem", "-frames", "1"); err == nil {
			t.Error("one frame was accepted")
		}
	},
	"journalfs": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "journalfs", "-ops", "40", "-samples", "1"), "recovery: blocks read")
		if _, err := run(t, dir, "", "journalfs", "-ops", "3"); err == nil {
			t.Error("too few operations were accepted")
		}
	},
	"calvin": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "calvin", "-n", "60", "-partitions", "2"), "same data as the others")
		if _, err := run(t, dir, "", "calvin", "-n", "3"); err == nil {
			t.Error("too few transactions were accepted")
		}
	},
	"epaxos": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "epaxos", "-n", "60"), "replicas agree")
		if _, err := run(t, dir, "", "epaxos", "-n", "3"); err == nil {
			t.Error("too few commands were accepted")
		}
	},
	"kademlia": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "kademlia", "-n", "128", "-values", "5"), "values readable")
		if _, err := run(t, dir, "", "kademlia", "-n", "3"); err == nil {
			t.Error("too few nodes were accepted")
		}
	},
	"dataflow": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "dataflow", "-n", "200", "-nodes", "30"), "fixed point:")
		if _, err := run(t, dir, "", "dataflow", "-n", "3"); err == nil {
			t.Error("too few shops were accepted")
		}
	},
	"pregel": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "pregel", "-n", "200", "-degree", "4"), "checkpoints written")
		if _, err := run(t, dir, "", "pregel", "-n", "3"); err == nil {
			t.Error("too few vertices were accepted")
		}
	},
	"infer": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "infer"), "int * bool list")
		if _, err := run(t, dir, "", "infer", "nothing.ml"); err == nil {
			t.Error("a missing file was accepted")
		}
	},
	"ssa": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "ssa"), "ten variables")
		if _, err := run(t, dir, "", "ssa", "nothing.zk"); err == nil {
			t.Error("a missing file was accepted")
		}
	},
	"parsegen": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "parsegen"), "shift/reduce")
		if _, err := run(t, dir, "", "parsegen", "nothing.y"); err == nil {
			t.Error("a missing file was accepted")
		}
	},
	"vm": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "vm"), "bytecode")
		if _, err := run(t, dir, "", "vm", "nothing.ml"); err == nil {
			t.Error("a missing file was accepted")
		}
	},
	"symex": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "symex"), "no run gives 1")
		if _, err := run(t, dir, "", "symex", "nothing.asm"); err == nil {
			t.Error("a missing file was accepted")
		}
	},
	"mpc": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "mpc"), "average 87000")
		if _, err := run(t, dir, "", "mpc", "-values", "x"); err == nil {
			t.Error("a bad number was accepted")
		}
	},
	"bfv": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "bfv"), "noise budget")
		if _, err := run(t, dir, "", "bfv", "-x", "one"); err == nil {
			t.Error("a bad number was accepted")
		}
	},
	"pir": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "pir", "-records", "4", "-index", "2"), "record 2")
		if _, err := run(t, dir, "", "pir", "-records", "0"); err == nil {
			t.Error("no records were accepted")
		}
	},
	"oram": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "oram", "-blocks", "1024"), "paths to leaves")
		if _, err := run(t, dir, "", "oram", "-blocks", "0"); err == nil {
			t.Error("no blocks were accepted")
		}
	},
	"bls": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "bls", "-t", "1", "-n", "3"), "that verifies")
		if _, err := run(t, dir, "", "bls", "-t", "9"); err == nil {
			t.Error("more holders needed than there are")
		}
	},
	"autograd": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "autograd", "-steps", "2"), "without attention")
		if _, err := run(t, dir, "", "autograd", "-file", "nothing.txt"); err == nil {
			t.Error("a missing file was accepted")
		}
	},
	"quicmux": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "quicmux", "-messages", "20"), "one stream")
		if _, err := run(t, dir, "", "quicmux", "-messages", "0"); err == nil {
			t.Error("no messages were accepted")
		}
	},
	"stm": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "stm", "-n", "100", "-workers", "2"), "0 saw another total")
		if _, err := run(t, dir, "", "stm", "-accounts", "1"); err == nil {
			t.Error("one account was accepted")
		}
	},
	"sched": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "sched", "-n", "500", "-workers", "2"), "work stealing")
		if _, err := run(t, dir, "", "sched", "-n", "3"); err == nil {
			t.Error("too few items were accepted")
		}
	},
	"learned": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "learned", "-n", "500"), "pgm eps=32")
		if _, err := run(t, dir, "", "learned", "-n", "3"); err == nil {
			t.Error("too few keys were accepted")
		}
	},
	"betree": func(t *testing.T, dir string) {
		wantIn(t, succeed(t, dir, "", "betree", "-n", "300"), "bytes/insert")
		if _, err := run(t, dir, "", "betree", "-n", "3"); err == nil {
			t.Error("too few keys were accepted")
		}
	},
	"benchcmp": func(t *testing.T, dir string) {
		write := func(name, text string) string {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			return path
		}
		slow := write("slow.txt", "pkg: x\nBenchmarkA-2 1 200 ns/op\n")
		fast := write("fast.txt", "pkg: x\nBenchmarkA-2 1 100 ns/op\n")
		wantIn(t, succeed(t, dir, "", "benchcmp", fast, slow), "| x BenchmarkA | 100 | 200 | +100.0% |")
		if _, err := run(t, dir, "", "benchcmp", "-fail", "50", fast, slow); err == nil {
			t.Error("a slowdown beyond the limit passed")
		}
	},
	// It reads the module, so it runs there.
	"pkgmap": func(t *testing.T, _ string) {
		wantIn(t, succeed(t, "..", "", "pkgmap"), "# Package map", "| `gobs` |", "| `cmd/pkgmap` |")
	},
}

func TestCommands(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	// A new command must be given a test.
	for _, name := range names {
		if commands[name] == nil {
			t.Errorf("no test for cmd/%s", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(commands)) {
		if !slices.Contains(names, name) {
			t.Errorf("a test for cmd/%s, which is gone", name)
		}
		t.Run(name, func(t *testing.T) { commands[name](t, t.TempDir()) })
	}
}
