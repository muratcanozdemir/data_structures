package connect

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

// start runs a broker of one node with these topics of one partition each.
func start(t *testing.T, topics ...string) (*mq.Client, context.Context) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	config := broker.Config{Nodes: map[string]string{"b1": l.Addr().String()}, Topics: map[string]int{}}
	for _, topic := range topics {
		config.Topics[topic] = 1
	}
	s, err := broker.Open("b1", t.TempDir(), config, broker.Options{Raft: group.Options{Tick: 20 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go server.Serve(l)
	t.Cleanup(func() { server.Close(); s.Close() })
	client, err := mq.New([]string{config.Nodes["b1"]}, mq.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	// Wait for every group to have a leader.
	for _, topic := range topics {
		for _, err := client.Fetch(ctx, topic, 0, 0, 1, false); err != nil; _, err = client.Fetch(ctx, topic, 0, 0, 1, false) {
			wait(t, ctx)
		}
	}
	for _, err := client.Offsets(ctx, "none", "none"); err != nil; _, err = client.Offsets(ctx, "none", "none") {
		wait(t, ctx)
	}
	return client, ctx
}

func wait(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
		t.Fatal("timed out")
	case <-time.After(10 * time.Millisecond):
	}
}

func send(t *testing.T, ctx context.Context, c *mq.Client, topic, value string) {
	t.Helper()
	if _, err := c.Produce(ctx, topic, mq.Publication{Key: "k", Value: value}); err != nil {
		t.Fatal(err)
	}
}

// values returns what is in a topic, once there are at least n messages.
func values(t *testing.T, ctx context.Context, c *mq.Client, topic string, n int) string {
	t.Helper()
	for {
		messages, err := c.Fetch(ctx, topic, 0, 0, 500, false)
		if err == nil && len(messages) >= n {
			var out []string
			for _, m := range messages {
				out = append(out, m.Value)
			}
			return strings.Join(out, " ")
		}
		wait(t, ctx)
	}
}

func TestMessagesGoOutToFilesAndBack(t *testing.T) {
	c, ctx := start(t, "out", "in")
	dir := t.TempDir()
	send(t, ctx, c, "out", "a")
	send(t, ctx, c, "out", "b")
	values(t, ctx, c, "out", 2)
	half := filepath.Join(dir, "0-00000000000000000000-00000000000000000002.jsonl.tmp-1")
	if err := os.WriteFile(half, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := Export(ctx, c, "out", 1, dir); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	send(t, ctx, c, "out", "c")
	values(t, ctx, c, "out", 3)
	if _, err := os.Stat(half); err == nil {
		t.Error("the export left a half written file")
	}
	if n, err := Export(ctx, c, "out", 1, dir); n != 1 || err != nil {
		t.Fatal("did not go on where it stopped:", n, err)
	}
	// A file half sent before a stop is sent again and stored once.
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	first := filepath.Join(dir, entries[0].Name())
	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importFile(ctx, c, first, "in"); err != nil {
		t.Fatal(err)
	}
	if n, err := Import(ctx, c, dir, "in"); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if got := values(t, ctx, c, "in", 3); got != "a b c" {
		t.Fatal(got)
	}
	if n, err := Import(ctx, c, dir, "in"); n != 0 || err != nil {
		t.Fatal("imported again:", n, err)
	}
	// The names still say how far the export got.
	if n, err := Export(ctx, c, "out", 1, dir); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	// Another file under an old name is another file.
	if err := os.WriteFile(first, append(data, "\n{\"value\":\"d\"}\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := Import(ctx, c, dir, "in"); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if got := values(t, ctx, c, "in", 6); got != "a b c a b d" {
		t.Fatal(got)
	}
	// A bad file sends nothing.
	bad := filepath.Join(dir, "bad.jsonl")
	if err := os.WriteFile(bad, []byte("{\"value\":\"x\"}\nnonsense\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := Import(ctx, c, dir, "in"); n != 0 || err == nil {
		t.Fatal(n, err)
	}
	if _, err := Export(ctx, c, "nowhere", 1, dir); err == nil {
		t.Error("exported a topic that is not there")
	}
	if _, err := Export(ctx, c, "out", 1, filepath.Join(dir, "none")); err == nil {
		t.Error("exported into no directory")
	}
	if _, err := Import(ctx, c, filepath.Join(dir, "none"), "in"); err == nil {
		t.Error("imported from no directory")
	}
}

func database(t *testing.T) Shared {
	t.Helper()
	db, err := sqldb.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return Share(db)
}

func exec(t *testing.T, s Shared, statement string) (result sqldb.Result) {
	t.Helper()
	if err := s.Do(func(tx *sqldb.Txn) (err error) {
		result, err = tx.Exec(statement)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return result
}

// Two applications work in one database at once, and neither loses the other's
// changes.
func TestApplicationsShareADatabase(t *testing.T) {
	s := database(t)
	exec(t, s, "CREATE TABLE stock (id INT PRIMARY KEY, n INT)")
	exec(t, s, "INSERT INTO stock VALUES (1, 0)")
	change := func(by int64) error {
		return s.Do(func(tx *sqldb.Txn) error {
			result, err := tx.Exec("SELECT n FROM stock WHERE id = 1")
			if err != nil {
				return err
			}
			_, err = tx.Exec(fmt.Sprintf("UPDATE stock SET n = %d WHERE id = 1", result.Rows[0][0].(int64)+by))
			return err
		})
	}
	var apps sync.WaitGroup
	for _, by := range []int64{3, -1} {
		apps.Add(1)
		go func() {
			defer apps.Done()
			for range 20 {
				if err := change(by); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	apps.Wait()
	if got := exec(t, s, "SELECT n FROM stock WHERE id = 1").Rows[0][0]; got != int64(40) {
		t.Fatal(got)
	}
}

func TestOutboxSendsWhatWasCommitted(t *testing.T) {
	c, ctx := start(t, "events")
	s := database(t)
	outbox, err := NewOutbox(s)
	if err != nil {
		t.Fatal(err)
	}
	add := func(value string, fail error) {
		t.Helper()
		err := s.Do(func(tx *sqldb.Txn) error {
			if err := outbox.Add(tx, "events", "k", value); err != nil {
				return err
			}
			return fail
		})
		if err != fail {
			t.Fatal(err)
		}
	}
	add("it's one", nil)
	add("never", io.ErrUnexpectedEOF) // the application changed its mind
	add("two", nil)
	if n, err := outbox.Drain(ctx, c); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	// Opening it again keeps its numbers, so what follows is not taken for old.
	if outbox, err = NewOutbox(s); err != nil {
		t.Fatal(err)
	}
	add("three", nil)
	if n, err := outbox.Drain(ctx, c); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if got := values(t, ctx, c, "events", 3); got != "it's one two three" {
		t.Fatal(got)
	}
	if err := s.Do(func(tx *sqldb.Txn) error { return outbox.Add(tx, "nowhere", "", "x") }); err != nil {
		t.Fatal(err)
	}
	if n, err := outbox.Drain(ctx, c); n != 0 || err == nil {
		t.Fatal("sent to a topic that is not there:", n, err)
	}
}

func TestHTTPApplicationsAreAdapted(t *testing.T) {
	c, ctx := start(t, "events", "dead")
	in := httptest.NewServer(Webhook(c, "events"))
	defer in.Close()
	post := func(body, key, kind string) int {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, in.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", kind)
		request.Header.Set(IdempotencyHeader, key)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	for _, test := range []struct {
		body, key, kind string
		want            int
	}{
		{`{"value":"good"}`, "1", "application/json", 200},
		{`{"value":"good"}`, "1", "application/json", 200},
		{`{"value":"other"}`, "1", "application/json", 409},
		{`{"value":"refused"}`, "", "application/json", 200},
		{`{"value":"x","headers":{"":"x"}}`, "", "application/json", 400},
		{`{"value":"x"}`, "", "text/plain", 415},
	} {
		if got := post(test.body, test.key, test.kind); got != test.want {
			t.Error(test.body, test.key, got, test.want)
		}
	}
	if response, err := http.Get(in.URL); err != nil || response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatal(response, err)
	}
	if got := values(t, ctx, c, "events", 2); got != "good refused" {
		t.Fatal(got)
	}
	gone, err := mq.New([]string{"127.0.0.1:1"}, mq.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"value":"x"}`))
	request.Header.Set("Content-Type", "application/json")
	Webhook(gone, "events").ServeHTTP(w, request)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code)
	}

	var got []string
	application := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var l line
		json.NewDecoder(r.Body).Decode(&l)
		if l.Value == "refused" {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		got = append(got, l.Value)
	}))
	defer application.Close()
	consumer, err := c.Consumer(mq.ConsumerConfig{Group: "g", Topic: "events", Member: "m", DeadLetter: "dead"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := consumer.Poll(ctx, Call(nil, application.URL)); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if fmt.Sprint(got) != "[good]" || values(t, ctx, c, "dead", 1) != "refused" {
		t.Fatal(got)
	}
}

func TestBridgesBothWaysDoNotEcho(t *testing.T) {
	east, ctx := start(t, "news")
	west, _ := start(t, "news")
	over := Bridge{From: east, To: west, FromName: "east", ToName: "west", Topic: "news", Into: "news", Member: "m"}
	back := Bridge{From: west, To: east, FromName: "west", ToName: "east", Topic: "news", Into: "news", Member: "m"}
	send(t, ctx, east, "news", "from-east")
	if _, err := west.Produce(ctx, "news", mq.Publication{Value: "from-west", TTL: 3_600_000}); err != nil {
		t.Fatal(err)
	}
	values(t, ctx, east, "news", 1)
	values(t, ctx, west, "news", 1)
	for range 3 {
		for _, b := range []Bridge{over, back} {
			if _, err := b.Step(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	for c, want := range map[*mq.Client]string{east: "from-east from-west", west: "from-west from-east"} {
		if got := values(t, ctx, c, "news", 2); got != want {
			t.Fatal(got, "want", want)
		}
	}
	copied, err := east.Fetch(ctx, "news", 0, 1, 1, false)
	if err != nil || copied[0].Headers[BridgedHeader] != "west" || copied[0].Expires == 0 {
		t.Fatal(copied, err)
	}
	// Copying a message again, as after a stop before the commit, stores it once.
	first, err := east.Fetch(ctx, "news", 0, 0, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := over.copy(ctx, 0, first[0]); err != nil {
		t.Fatal(err)
	}
	if got := values(t, ctx, west, "news", 2); got != "from-west from-east" {
		t.Fatal(got)
	}
	if _, err := (Bridge{}).Step(ctx); err == nil {
		t.Error("a bridge to nowhere")
	}
}

type contact struct {
	Name  string
	Phone string
}

// lines is how one application writes a contact.
type lines struct{}

func (lines) Encode(c contact) (mq.Publication, error) {
	return mq.Publication{Value: c.Name + "|" + c.Phone, Headers: map[string]string{broker.FormatHeader: "lines/1"}}, nil
}

func (lines) Decode(m broker.Message) (contact, error) {
	name, phone, ok := strings.Cut(m.Value, "|")
	if !ok {
		return contact{}, strconv.ErrSyntax
	}
	return contact{name, phone}, nil
}

func TestBusJoinsApplicationsThatSpeakDifferently(t *testing.T) {
	c, ctx := start(t, "bus", "a-out", "a-in", "b-out", "b-in", "c-out", "c-in", "dead")
	bus := NewBus(c, "bus", "contact/1", func(c contact) string { return c.Name })
	if _, err := bus.Attach(Application[contact]{}, ""); err == nil {
		t.Fatal("attached nothing")
	}
	var adapters []*Adapter
	for _, app := range []Application[contact]{
		{Name: "a", Format: "lines/1", Mapper: lines{}, Out: "a-out", In: "a-in"},
		{Name: "b", Format: "json/1", Mapper: mq.JSON[contact]("json/1", nil), Out: "b-out", In: "b-in"},
		{Name: "c", Format: "lines/2", Mapper: lines{}, Out: "c-out", In: "c-in"},
	} {
		adapter, err := bus.Attach(app, "dead")
		if err != nil {
			t.Fatal(err)
		}
		adapters = append(adapters, adapter)
	}
	carry := func() {
		t.Helper()
		for range 2 {
			for _, a := range adapters {
				if _, err := a.Step(ctx); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(50 * time.Millisecond) // for what was sent to arrive
		}
	}
	send(t, ctx, c, "a-out", "Ann|1")
	send(t, ctx, c, "a-out", "nonsense")
	values(t, ctx, c, "a-out", 2)
	carry()
	if got := values(t, ctx, c, "b-in", 1); got != `{"Name":"Ann","Phone":"1"}` {
		t.Fatal(got)
	}
	if got := values(t, ctx, c, "c-in", 1); got != "Ann|1" {
		t.Fatal(got)
	}
	if got, err := c.Fetch(ctx, "a-in", 0, 0, 10, false); err != nil || len(got) != 0 {
		t.Fatal("told what it said itself:", got, err)
	}
	if got := values(t, ctx, c, "dead", 1); got != "nonsense" {
		t.Fatal(got)
	}

	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); adapters[1].Run(run) }()
	defer func() { stop(); <-done }()
	send(t, ctx, c, "b-out", `{"Name":"Bo","Phone":"2"}`)
	values(t, ctx, c, "bus", 2)
	for _, i := range []int{0, 2} {
		if _, err := adapters[i].Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := values(t, ctx, c, "a-in", 1); got != "Bo|2" {
		t.Fatal(got)
	}
}
