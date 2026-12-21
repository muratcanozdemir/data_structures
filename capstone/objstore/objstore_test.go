package objstore

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var ids = []string{"o1", "o2", "o3", "o4", "o5", "o6"}

type cluster struct {
	t         *testing.T
	config    Config
	nodes     map[string]*Server
	handlers  map[string]*atomic.Pointer[http.Handler]
	dirs      map[string]string
	addresses map[string]string
	all       []string // ids, and any that joined

	mu     sync.Mutex
	minted []string // every version a node has made up, in order
}

func (c *cluster) newVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, rand.Uint64()), rand.Uint64())
	c.minted = append(c.minted, hex.EncodeToString(b))
	return c.minted[len(c.minted)-1]
}

func (c *cluster) versions() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.minted)
}

// newCluster runs six nodes with a 4+2 code, five shards needed to write, that
// scrub only when told to.
func newCluster(t *testing.T) *cluster {
	c := &cluster{t: t, config: Config{Nodes: map[string]string{}, Data: 4, Parity: 2, Write: 5},
		nodes: map[string]*Server{}, handlers: map[string]*atomic.Pointer[http.Handler]{}, dirs: map[string]string{},
		addresses: map[string]string{}}
	for _, id := range ids {
		c.config.Nodes[id] = c.listen(id)
	}
	for _, id := range ids {
		c.start(id)
	}
	t.Cleanup(func() {
		for _, id := range c.all {
			c.stop(id)
		}
	})
	return c
}

// listen gives a node an address, which stays while the node comes and goes.
func (c *cluster) listen(id string) string {
	h := &atomic.Pointer[http.Handler]{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler := h.Load(); handler != nil {
			(*handler).ServeHTTP(w, r)
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	c.t.Cleanup(server.Close)
	c.all = append(c.all, id)
	c.handlers[id], c.dirs[id] = h, c.t.TempDir()
	c.addresses[id] = strings.TrimPrefix(server.URL, "http://")
	return c.addresses[id]
}

// join adds nodes that keep only shards, and waits until all have heard of all.
func (c *cluster) join(joiners ...string) {
	c.t.Helper()
	for _, id := range joiners {
		c.listen(id)
		c.start(id)
	}
	c.acquaint()
}

// acquaint waits until every running node has heard of all the others. Until
// then a node that has just started cannot reach those that joined.
func (c *cluster) acquaint() {
	c.t.Helper()
	c.waitFor("everyone to know everyone", func() bool {
		for _, s := range c.nodes {
			if len(s.preference("00")) != len(c.all) {
				return false
			}
		}
		return true
	})
}

func (c *cluster) waitFor(what string, done func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatal("still waiting for " + what)
		}
	}
}

// start runs a node that gives no other up: a test that wants one given up says
// so with giveUpAfter, so that slow steps before it move nothing. The tick is
// long enough that a busy machine seldom starts an election.
func (c *cluster) start(id string) {
	s, err := Open(id, c.dirs[id], c.config, Options{Tick: 30 * time.Millisecond,
		CallTimeout: 2 * time.Second, ScrubEvery: -1, Address: c.addresses[id],
		GossipEvery: 20 * time.Millisecond, SuspectAfter: 500 * time.Millisecond, DeadAfter: time.Hour,
		ReplaceAfter: time.Hour, NewVersion: c.newVersion})
	if err != nil {
		c.t.Fatal(err)
	}
	handler := s.Handler()
	c.nodes[id] = s
	c.handlers[id].Store(&handler)
}

// giveUpAfter changes how long a silence the running nodes take for death. Only
// scrubs read it, and here they run when the test calls them.
func (c *cluster) giveUpAfter(silence time.Duration) {
	for _, s := range c.nodes {
		s.options.DeadAfter = silence
	}
}

func (c *cluster) stop(id string) {
	if c.nodes[id] != nil {
		c.handlers[id].Store(nil)
		if err := c.nodes[id].Close(); err != nil {
			c.t.Error(err)
		}
		delete(c.nodes, id)
	}
}

// do sends a client's request, following redirects and retrying while there is
// no leader.
func (c *cluster) do(method, name string, body []byte) (int, []byte) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		for _, id := range c.all {
			if c.nodes[id] == nil {
				continue
			}
			request, err := http.NewRequest(method, "http://"+c.addresses[id]+"/objects/"+name, bytes.NewReader(body))
			if err != nil {
				c.t.Fatal(err)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				c.t.Fatal(err)
			}
			data, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				c.t.Fatal(err)
			}
			if response.StatusCode != http.StatusServiceUnavailable || time.Now().After(deadline) {
				return response.StatusCode, data
			}
		}
	}
}

func (c *cluster) put(name string, data []byte) {
	c.t.Helper()
	before := len(c.versions())
	if status, body := c.do(http.MethodPut, name, data); status != http.StatusCreated {
		c.t.Fatalf("put %s: %d %s", name, status, body)
	}
	// A put refused after its shards were stored, say by a change of leader,
	// leaves them behind for a scrub to clear. The tests count files, so clear
	// them here: every version tried but the last.
	if tried := c.versions()[before:]; len(tried) > 1 {
		for _, version := range tried[:len(tried)-1] {
			c.discard(version)
		}
	}
}

// discard removes the files of an abandoned version, waiting out any write of
// one that is still going.
func (c *cluster) discard(version string) {
	c.t.Helper()
	for quiet := 0; quiet < 10; time.Sleep(10 * time.Millisecond) {
		quiet++
		for _, id := range c.all {
			for _, file := range c.files(id) {
				if strings.HasPrefix(filepath.Base(file), version+".") {
					os.Remove(file)
					quiet = 0
				}
			}
		}
	}
}

func (c *cluster) wantObject(name string, data []byte) {
	c.t.Helper()
	status, got := c.do(http.MethodGet, name, nil)
	if status != http.StatusOK || !bytes.Equal(got, data) {
		c.t.Fatalf("get %s: %d, %d bytes", name, status, len(got))
	}
}

func (c *cluster) files(id string) []string {
	names, err := filepath.Glob(filepath.Join(c.dirs[id], "shards", "*"))
	if err != nil {
		c.t.Fatal(err)
	}
	return names
}

func (c *cluster) total() (n int) {
	for _, id := range c.all {
		n += len(c.files(id))
	}
	return n
}

// scrubAll scrubs every running node.
func (c *cluster) scrubAll() (sum Scrubbed) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, id := range c.all {
		if c.nodes[id] == nil {
			continue
		}
		got, err := c.nodes[id].Scrub(ctx)
		// A scrub that did nothing, for want of a leader, can be repeated.
		for err != nil && got == (Scrubbed{}) && ctx.Err() == nil {
			time.Sleep(20 * time.Millisecond)
			got, err = c.nodes[id].Scrub(ctx)
		}
		if err != nil {
			c.t.Fatalf("scrub %s: %v", id, err)
		}
		sum.Checked, sum.Repaired = sum.Checked+got.Checked, sum.Repaired+got.Repaired
		sum.Removed, sum.Moved = sum.Removed+got.Removed, sum.Moved+got.Moved
	}
	return sum
}

// settle waits for the writes still going after an acknowledgement.
func (c *cluster) settle(files int) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); c.total() != files; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("%d shard files, not %d", c.total(), files)
		}
	}
}

func object(seed uint64, size int) []byte {
	rng := rand.New(rand.NewPCG(seed, 1))
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(rng.IntN(256))
	}
	return data
}

func TestPutGetOverwriteDelete(t *testing.T) {
	c := newCluster(t)
	for i, size := range []int{0, 1, 5, 1 << 20} {
		name, data := "dir/o"+string(rune('a'+i)), object(uint64(i), size)
		c.put(name, data)
		c.wantObject(name, data)
	}
	c.settle(24)
	c.put("dir/oa", []byte("again"))
	c.wantObject("dir/oa", []byte("again"))
	if status, _ := c.do(http.MethodDelete, "dir/ob", nil); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if status, _ := c.do(http.MethodGet, "dir/ob", nil); status != http.StatusNotFound {
		t.Errorf("a deleted object: %d", status)
	}
	// The old version's shards and the deleted object's are cleared away.
	c.settle(30)
	if got := c.scrubAll(); got.Removed != 12 || got.Repaired != 0 || got.Checked != 18 {
		t.Errorf("scrub: %+v", got)
	}
	c.settle(18)
}

// Two disks can go, in any way, and a scrub puts everything back.
func TestLostAndDamagedShards(t *testing.T) {
	c := newCluster(t)
	data := object(7, 100_000)
	c.put("x", data)
	c.settle(6)

	if err := os.RemoveAll(filepath.Join(c.dirs["o1"], "shards")); err != nil {
		t.Fatal(err)
	}
	damaged := c.files("o2")[0]
	if err := os.WriteFile(damaged, []byte("bit rot"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.wantObject("x", data)
	if got := c.scrubAll(); got.Repaired != 2 {
		t.Errorf("repaired %d shards", got.Repaired)
	}
	c.settle(6)
	// Now two others can go, which shows the repair was real.
	for _, id := range []string{"o3", "o4"} {
		os.RemoveAll(filepath.Join(c.dirs[id], "shards"))
	}
	c.wantObject("x", data)

	// A third is one too many.
	os.RemoveAll(filepath.Join(c.dirs["o5"], "shards"))
	if status, _ := c.do(http.MethodGet, "x", nil); status == http.StatusOK {
		t.Error("read an object with three of six shards gone")
	}
	if _, err := c.nodes["o3"].Scrub(t.Context()); err == nil {
		t.Error("a scrub claims to have repaired it")
	}
}

func TestNodesDown(t *testing.T) {
	c := newCluster(t)
	data := object(3, 5000)
	c.put("before", data)
	c.stop("o1")
	// One node down: five can still take a shard.
	c.put("during", data)
	c.stop("o2")
	// Two down: everything written can be read, and nothing new is taken.
	c.wantObject("before", data)
	c.wantObject("during", data)
	if status, _ := c.do(http.MethodPut, "refused", data); status == http.StatusCreated {
		t.Error("acknowledged a write that only four nodes could take")
	}
	c.start("o1")
	c.start("o2")
	c.put("after", data)
	if status, _ := c.do(http.MethodGet, "refused", nil); status != http.StatusNotFound {
		t.Errorf("the refused write is there: %d", status)
	}
	// The node that was away gets the shards it missed. The refused write may
	// have left shards too: if an abort of one of its tries failed, or a shard
	// arrived late, it takes several scrubs to clear them.
	for deadline := time.Now().Add(20 * time.Second); c.total() != 18 && time.Now().Before(deadline); {
		c.scrubAll()
	}
	c.settle(18)
}

// A coordinator that dies between registering a version and committing it
// leaves a pending entry and perhaps some shards. Scrubs clear both, and the
// write can no longer be committed.
func TestAbandonedWrite(t *testing.T) {
	c := newCluster(t)
	c.put("x", []byte("kept"))
	c.settle(6)
	version := "abcd"
	c.execute(command{Op: opBegin, Name: "x", Version: version})
	leader, _ := c.leaderAndFollower()
	if err := c.nodes[leader].disk.write(shardID{version, 0}, []byte("half done")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c.scrubAll()
		c.settle(7)
	}
	// A new leader counts the scrubs afresh, so it may take more than two.
	c.waitFor("the write to be abandoned", func() bool {
		c.scrubAll()
		return c.total() == 6
	})
	if c.execute(command{Op: opCommit, Name: "x", Version: version, Manifest: Manifest{Name: "x"}}).OK {
		t.Error("an abandoned write was committed")
	}
	c.wantObject("x", []byte("kept"))
}

func TestShardNamesStayInTheDirectory(t *testing.T) {
	for _, id := range []shardID{{"../../etc", 0}, {"", 0}, {"zz", 0}, {"ab", -1}, {"ab", 256}} {
		if id.valid() {
			t.Errorf("%+v was accepted", id)
		}
	}
}

// leader returns the node that coordinates, and another.
func (c *cluster) leaderAndFollower() (leader, follower string) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); leader == ""; time.Sleep(10 * time.Millisecond) {
		for _, id := range c.all {
			if c.nodes[id] != nil && c.nodes[id].leader() == id {
				leader = id
			}
		}
		if time.Now().After(deadline) {
			c.t.Fatal("no leader")
		}
	}
	for _, id := range ids {
		if id != leader && c.nodes[id] != nil {
			follower = id
		}
	}
	return leader, follower
}

// execute runs a metadata command on whichever node leads, again if the
// leader changes first.
func (c *cluster) execute(cmd command) (out result) {
	c.t.Helper()
	c.waitFor("a leader to run a command", func() bool {
		leader, _ := c.leaderAndFollower()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var err error
		out, err = c.nodes[leader].execute(ctx, cmd)
		return err == nil
	})
	return out
}

// wrap puts something in front of a node's handler.
func (c *cluster) wrap(id string, around func(next http.Handler, w http.ResponseWriter, r *http.Request)) {
	next := c.nodes[id].Handler()
	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		around(next, w, r)
	})
	c.handlers[id].Store(&handler)
}

// Nodes that hang, rather than refuse, must not be counted as having stored
// anything.
func TestNoAcknowledgementWithoutEnoughShards(t *testing.T) {
	c := newCluster(t)
	leader, _ := c.leaderAndFollower()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hung := 0
	for _, id := range ids {
		if id != leader && hung < 2 {
			hung++
			c.wrap(id, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/shard/put" {
					<-release
					return
				}
				next.ServeHTTP(w, r)
			})
		}
	}
	if status, body := c.do(http.MethodGet, "x", nil); status != http.StatusNotFound {
		t.Fatalf("%d %s", status, body)
	}
	request, err := http.NewRequest(http.MethodPut, "http://"+c.config.Nodes[leader]+"/objects/x", strings.NewReader("data"))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("four of six stored it, and the answer was %d", response.StatusCode)
	}
}

// An object written while a scrub is waiting for the catalog is not in it. The
// scrub must leave its shards alone.
func TestWriteDuringScrub(t *testing.T) {
	c := newCluster(t)
	leader, follower := c.leaderAndFollower()
	c.wrap(leader, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/shard/catalog" {
			next.ServeHTTP(w, r)
			return
		}
		answer := httptest.NewRecorder()
		next.ServeHTTP(answer, r)
		if err := c.nodes[leader].put(r.Context(), "late", []byte("written meanwhile")); err != nil {
			t.Error(err)
		}
		c.settle(6)
		w.WriteHeader(answer.Code)
		w.Write(answer.Body.Bytes())
	})
	if _, err := c.nodes[follower].Scrub(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := c.total(); n != 6 {
		t.Errorf("%d shards of six are left", n)
	}
}

// Close cuts short a scrub that someone else began, and does not return while it
// is still at work on the disk.
func TestCloseStopsScrub(t *testing.T) {
	c := newCluster(t)
	leader, follower := c.leaderAndFollower()
	asked, release := make(chan struct{}, 1), make(chan struct{})
	t.Cleanup(func() { close(release) })
	c.wrap(leader, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shard/catalog" {
			asked <- struct{}{}
			<-release
			return
		}
		next.ServeHTTP(w, r)
	})
	server, done := c.nodes[follower], make(chan error, 1)
	go func() {
		_, err := server.Scrub(context.Background())
		done <- err
	}()
	<-asked
	c.stop(follower)
	select {
	case err := <-done:
		if err == nil {
			t.Error("a scrub cut short reported success")
		}
	case <-time.After(time.Second): // it has given up its place, so is all but done
		t.Error("the scrub went on after Close")
	}
}
