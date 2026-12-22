// Package broker is a small replicated message broker in the style of Kafka.
// Topics are split into partitions, each an ordered log replicated by its own
// Raft group. Producers can retry safely, consumers read by offset, and
// consumer groups share a topic's partitions among their members.
//
// There is no authentication or TLS: run it only on a trusted network.
package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/limiter"
	"github.com/muratcanozdemir/data_structures/capstone/lru"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const (
	meta           = "meta" // the group that coordinates consumers
	maxBody        = 1 << 20
	maxFetch       = 500
	requestTimeout = 5 * time.Second
)

// Config is the same for every node; every node replicates every partition.
type Config struct {
	Nodes     map[string]string `json:"nodes"`  // ID -> host:port
	Topics    map[string]int    `json:"topics"` // name -> partitions
	Retention int               `json:"retention"`
	// Rate and Burst limit each producer, in messages a second. Zero: no limit.
	Rate  float64 `json:"rate"`
	Burst float64 `json:"burst"`
	// DeadLetter is the topic that messages whose time to live has run out are
	// moved to. Empty leaves them where they are.
	DeadLetter string `json:"dead_letter"`
	// Formats makes a topic carry one type of data: it takes only messages whose
	// format header is the one given here.
	Formats map[string]string `json:"formats"`
}

// Options tune timing and testing. Zero values select the defaults.
type Options struct {
	Raft    group.Options
	Session time.Duration // silence after which a consumer is dropped
	// Now tells the time of day, by which messages expire.
	Now func() time.Time
	// Sweep is how often expired messages are looked for, a second by default.
	Sweep time.Duration
	// Relay is how often the coordinator's leader looks for messages of
	// transactions that it has still to pass on, besides when one commits.
	Relay time.Duration
}

// Server is one broker node.
type Server struct {
	id     string
	config Config
	host   *group.Host
	rings  map[string]ring.Ring // by topic: message key -> partition
	now    func() time.Time

	topics  []string // in order
	client  *http.Client
	stop    context.CancelFunc
	workers sync.WaitGroup
	kick    chan struct{} // there is something in the outbox

	mu      sync.Mutex
	buckets *lru.Cache[string, limiter.Limiter]
}

func partitionName(topic string, p int) string { return fmt.Sprintf("p-%s-%d", topic, p) }

// Open recovers the node's logs from dir and starts it.
func Open(id, dir string, config Config, options Options) (*Server, error) {
	if config.Retention <= 0 {
		config.Retention = 10_000
	}
	if options.Session == 0 {
		options.Session = 10 * time.Second
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Sweep <= 0 {
		options.Sweep = time.Second
	}
	if options.Relay <= 0 {
		options.Relay = 200 * time.Millisecond
	}
	if config.DeadLetter != "" && config.Topics[config.DeadLetter] == 0 {
		return nil, fmt.Errorf("dead letter topic %q is not among the topics", config.DeadLetter)
	}
	for topic, format := range config.Formats {
		// Dead letters are of every format, and would be refused.
		if config.Topics[topic] == 0 || topic == config.DeadLetter || format == "" {
			return nil, fmt.Errorf("topic %q cannot have the format %q", topic, format)
		}
	}
	host, err := group.New(id, config.Nodes, options.Raft)
	if err != nil {
		return nil, err
	}
	s := &Server{id: id, config: config, host: host, rings: map[string]ring.Ring{}, now: options.Now,
		buckets: lru.New[string, limiter.Limiter](10_000), kick: make(chan struct{}, 1)}
	members := slices.Sorted(maps.Keys(config.Nodes))
	add := func(name string, machine group.Machine) {
		if err == nil {
			err = host.Add(name, members, filepath.Join(dir, name), machine)
		}
	}
	clock := options.Raft.Clock
	if clock == nil {
		start := time.Now()
		clock = func() time.Duration { return time.Since(start) } // monotonic
	}
	add(meta, newCoordinator(options.Session, clock))
	s.topics = slices.Sorted(maps.Keys(config.Topics))
	for _, topic := range s.topics {
		partitions := config.Topics[topic]
		if partitions < 1 || strings.ContainsAny(topic, "/\\.") {
			return nil, fmt.Errorf("bad topic %q", topic)
		}
		var names []string
		for p := range partitions {
			names = append(names, strconv.Itoa(p))
			add(partitionName(topic, p), newPartition(config.Retention))
		}
		s.rings[topic] = ring.New(names, 100)
	}
	if err != nil {
		host.Close()
		return nil, err
	}
	host.Start()
	ctx, stop := context.WithCancel(context.Background())
	s.stop = stop
	s.client = &http.Client{Transport: telemetry.Transport(options.Raft.Transport), Timeout: requestTimeout}
	s.workers.Add(1)
	go s.relay(ctx, options.Relay)
	if config.DeadLetter != "" {
		s.workers.Add(1)
		go s.sweeper(ctx, options.Sweep)
	}
	return s, nil
}

// ANCHOR: format

// checkFormat says why a topic will not take a message with these headers.
func (s *Server) checkFormat(topic string, headers map[string]string) error {
	if want := s.config.Formats[topic]; want != "" && headers[FormatHeader] != want {
		return fmt.Errorf("topic %q takes %q, not %q", topic, want, headers[FormatHeader])
	}
	return nil
}

// ANCHOR_END: format

// Close stops the node.
func (s *Server) Close() error {
	s.stop()
	s.workers.Wait()
	return s.host.Close()
}

// command puts a command into a group this node leads.
func (s *Server) command(ctx context.Context, name string, c any) error {
	data, err := gobs.Encode(c)
	if err != nil {
		return err
	}
	_, err = s.host.Execute(ctx, name, data)
	return err
}

// Handler serves clients, and other nodes under /raft/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /raft/{group}", s.host.ServeRaft)
	mux.HandleFunc("POST /forward/{topic}", s.forward)
	mux.HandleFunc("POST /transactions", s.transaction)
	mux.HandleFunc("POST /topics/{topic}/messages", s.produce)
	mux.HandleFunc("GET /topics/{topic}/partitions/{partition}", s.fetch)
	mux.HandleFunc("DELETE /topics/{topic}/partitions/{partition}/messages", s.purge)
	mux.HandleFunc("POST /groups/{name}/topics/{topic}/{op}", s.consumer)
	mux.HandleFunc("GET /groups/{name}/topics/{topic}/offsets", s.offsets)
	return mux
}

// leads reports whether this node leads the group, redirecting if another does.
func (s *Server) leads(w http.ResponseWriter, r *http.Request, name string) bool {
	switch leader := s.host.Leader(name); leader {
	case s.id:
		return true
	case "":
		w.Header().Set("Retry-After", "1")
		http.Error(w, "no leader yet", http.StatusServiceUnavailable)
	default:
		http.Redirect(w, r, "http://"+s.config.Nodes[leader]+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}
	return false
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request, name string, command any) (_ any, ok bool) {
	defer func() {
		result := "ok"
		if !ok {
			result = "error"
		}
		commands.Inc(result)
	}()
	data, err := gobs.Encode(command)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		var result any
		if result, err = s.host.Execute(ctx, name, data); err == nil {
			return result, true
		}
	}
	if errors.Is(err, group.ErrNotLeader) {
		http.Error(w, "leadership changed, retry", http.StatusServiceUnavailable)
	} else {
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	}
	return nil, false
}

// ANCHOR: confirm

// confirm makes sure this node still leads the group and has applied everything
// acknowledged before now, by committing an empty entry. A leader that has been
// cut off cannot, so it can no longer answer a read with old data.
func (s *Server) confirm(w http.ResponseWriter, r *http.Request, name string) bool {
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	if _, err := s.host.Execute(ctx, name, nil); err != nil {
		http.Error(w, "cannot confirm leadership, retry", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// ANCHOR_END: confirm

// allow applies the producer's rate limit. Each partition leader keeps its own.
func (s *Server) allow(producer string) (bool, time.Duration) {
	if s.config.Rate <= 0 {
		return true, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	bucket, ok := s.buckets.Get(producer)
	if !ok {
		bucket = limiter.NewTokenBucket(s.config.Rate, max(1, s.config.Burst), now)
		s.buckets.Put(producer, bucket)
	}
	return bucket.Allow(now)
}

func (s *Server) produce(w http.ResponseWriter, r *http.Request) {
	topic := r.PathValue("topic")
	keys, known := s.rings[topic]
	if !known {
		http.Error(w, "no such topic", http.StatusNotFound)
		return
	}
	var in struct {
		Producer string `json:"producer"`
		Seq      uint64 `json:"seq"`
		Key      string `json:"key"`
		Value    string `json:"value"`
		// Headers and TTL, in milliseconds, are optional.
		Headers map[string]string `json:"headers"`
		TTL     int64             `json:"ttl_ms"`
		// Partition, if given, overrides the choice the key would make.
		Partition *int `json:"partition"`
	}
	if !readBody(w, r, &in) {
		return
	}
	if err := errors.Join(checkExtras(in.Headers, in.TTL), s.checkFormat(topic, in.Headers)); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(in.Producer, reserved) {
		http.Error(w, "producer names beginning "+reserved+" are the broker's own", http.StatusBadRequest)
		return
	}
	// The same key always lands in the same partition, so it stays in order.
	p, _ := strconv.Atoi(keys.Shard(in.Key))
	if in.Partition != nil {
		if p = *in.Partition; p < 0 || p >= s.config.Topics[topic] {
			http.Error(w, "no such partition", http.StatusNotFound)
			return
		}
	}
	name := partitionName(topic, p)
	if !s.leads(w, r, name) {
		return
	}
	who := in.Producer
	if who == "" {
		who, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	if ok, retry := s.allow(who); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}
	command := produce{Producer: in.Producer, Seq: in.Seq, Key: in.Key, Value: in.Value, Headers: in.Headers, TTL: in.TTL}
	if in.TTL > 0 {
		command.At = s.now().UnixMilli()
	}
	result, ok := s.execute(w, r, name, command)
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

func readBody(w http.ResponseWriter, r *http.Request, into any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(into)
	if err != nil {
		http.Error(w, "bad request body", http.StatusBadRequest)
	}
	return err == nil
}

func (s *Server) fetch(w http.ResponseWriter, r *http.Request) {
	topic := r.PathValue("topic")
	p, err := strconv.Atoi(r.PathValue("partition"))
	if err != nil || p < 0 || p >= s.config.Topics[topic] {
		http.Error(w, "no such partition", http.StatusNotFound)
		return
	}
	offset, _ := strconv.ParseUint(r.URL.Query().Get("offset"), 10, 64)
	limit, err := strconv.Atoi(r.URL.Query().Get("max"))
	if err != nil || limit < 1 || limit > maxFetch {
		limit = maxFetch
	}
	name := partitionName(topic, p)
	if !s.leads(w, r, name) || !s.confirm(w, r, name) {
		return
	}
	// Expired messages are left out, unless asked for: a reader that must get
	// the same answer whenever it reads, as the stream processor must, cannot
	// have them vanish under it.
	var keep func(Message) bool
	if r.URL.Query().Get("expired") != "include" {
		now := s.now()
		keep = func(m Message) bool { return !m.Expired(now) }
	}
	var messages []Message
	s.host.Read(name, func(m group.Machine) { messages = m.(*partition).read(offset, limit, keep) })
	json.NewEncoder(w).Encode(messages)
}

func (s *Server) consumer(w http.ResponseWriter, r *http.Request) {
	topic, op := r.PathValue("topic"), r.PathValue("op")
	if s.config.Topics[topic] == 0 || (op != "join" && op != "leave" && op != "commit") {
		http.NotFound(w, r)
		return
	}
	if !s.leads(w, r, meta) {
		return
	}
	var in struct {
		Member     string `json:"member"`
		Generation uint64 `json:"generation"`
		Partition  int    `json:"partition"`
		Offset     uint64 `json:"offset"`
	}
	if !readBody(w, r, &in) {
		return
	}
	if in.Member == "" {
		http.Error(w, "member is required", http.StatusBadRequest)
		return
	}
	key := r.PathValue("name") + "/" + topic
	var silent []lapse
	s.host.Read(meta, func(m group.Machine) { silent = m.(*coordinator).lapsed(key) })
	result, ok := s.execute(w, r, meta, groupCommand{Op: op, Group: key,
		Member: in.Member, Lapsed: silent, Generation: in.Generation, Partition: in.Partition,
		Partitions: s.config.Topics[topic], Offset: in.Offset})
	if !ok {
		return
	}
	assignment := result.(Assignment)
	if !assignment.ok {
		w.WriteHeader(http.StatusConflict) // rejoin to learn the new assignment
	}
	json.NewEncoder(w).Encode(assignment)
}

func (s *Server) offsets(w http.ResponseWriter, r *http.Request) {
	if !s.leads(w, r, meta) || !s.confirm(w, r, meta) {
		return
	}
	out := map[int]uint64{}
	key := r.PathValue("name") + "/" + r.PathValue("topic")
	s.host.Read(meta, func(m group.Machine) {
		if g := m.(*coordinator).state.Groups[key]; g != nil {
			maps.Copy(out, g.Offsets)
		}
	})
	json.NewEncoder(w).Encode(out)
}
