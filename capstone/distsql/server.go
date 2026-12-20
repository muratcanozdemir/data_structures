// Package distsql is a SQL database spread over Raft groups. Each shard serves
// the keys whose hashes are in its ranges, and can hand some or all of them to
// another while the database is in use. A replicated oracle orders transactions
// and keeps the map of who serves what, and two-phase commit makes a
// transaction that touches several shards atomic.
//
// There is no authentication or TLS: run it only on a trusted network.
package distsql

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const (
	oracleGroup    = "oracle"
	maxMessage     = 64 << 20
	requestTimeout = 3 * time.Second
	hopTimeout     = time.Second // one attempt on another node
	attempts       = 3           // rounds of the members to find a leader
)

// errUnreached means a request was certainly not carried out.
var errUnreached = errors.New("could not reach the shard's leader")

// Config is the same for every node.
type Config struct {
	Nodes map[string]string `json:"nodes"` // node ID -> host:port
	// Shards says which nodes each shard starts on: shard name -> node IDs.
	// Later changes are recorded in the shard's log, not here.
	Shards map[string][]string `json:"shards"`
	// Spare names the shards that start with no keys, to be split or moved into.
	Spare []string `json:"spare"`
	// Trace, if set, records what happens, to be checked against spec/.
	Trace *Trace `json:"-"`
}

// Server is one node. It holds replicas of the shards that list it, and can
// coordinate a transaction over any of them.
type Server struct {
	id      string
	config  Config
	options group.Options
	host    *group.Host
	shards  []string // sorted
	client  *http.Client
	turn    atomic.Uint64 // which member to redirect to next

	stop  context.CancelFunc // ends the mover
	mover sync.WaitGroup

	mu       sync.Mutex
	sessions map[uint64]*session
	leaders  map[string]string // last known, by group
	placed   shardMap          // the newest this node has heard of
}

// Open recovers the node's replicas from dir and starts it.
func Open(id, dir string, config Config, options group.Options) (*Server, error) {
	if len(config.Shards) == 0 {
		return nil, errors.New("no shards configured")
	}
	if _, taken := config.Shards[oracleGroup]; taken {
		return nil, fmt.Errorf("%q cannot name a shard", oracleGroup)
	}
	initial, err := initialMap(config)
	if err != nil {
		return nil, err
	}
	host, err := group.New(id, config.Nodes, options)
	if err != nil {
		return nil, err
	}
	s := &Server{id: id, config: config, options: options, host: host,
		shards:   slices.Sorted(maps.Keys(config.Shards)),
		client:   &http.Client{Timeout: hopTimeout, Transport: telemetry.Transport(options.Transport)},
		sessions: map[uint64]*session{}, leaders: map[string]string{}, placed: initial}
	clock := options.Clock
	if clock == nil {
		start := time.Now()
		clock = func() time.Duration { return time.Since(start) } // monotonic
	}
	for _, name := range append([]string{oracleGroup}, s.shards...) {
		var machine group.Machine
		if name == oracleGroup {
			o := newOracle(initial)
			o.trace, machine = config.Trace, o
		} else {
			sh := newShard(clock, initial.Arcs[name])
			sh.name, sh.trace, machine = name, config.Trace, sh
			if config.Trace != nil {
				config.Trace.start(name, initial.Arcs[name])
			}
		}
		// A node has a replica of every group, which stays empty and silent
		// unless the node is, or becomes, a member.
		if err := host.Add(name, s.members(name), filepath.Join(dir, name), machine); err != nil {
			host.Close()
			return nil, err
		}
	}
	host.Start()
	ctx, stop := context.WithCancel(context.Background())
	s.stop = stop
	s.mover.Go(func() { s.run(ctx) })
	return s, nil
}

// Close stops the node.
func (s *Server) Close() error {
	s.stop()
	s.mover.Wait()
	return s.host.Close()
}

// members lists who a group started on. Every node takes part in the oracle.
func (s *Server) members(name string) []string {
	if name == oracleGroup {
		return slices.Sorted(maps.Keys(s.config.Nodes))
	}
	return s.config.Shards[name]
}

// request is one operation on a group, sent to its leader.
type request struct {
	Op      string // time, map, move, get, scan, export or write
	Epoch   uint64 // of the map the request goes by
	Move    move   // to propose, or to export
	Key     string
	Range   span
	At      uint64
	Command command
}

type response struct {
	NotLeader bool
	Leader    string // a hint
	Time      uint64
	Value     []byte
	Found     bool
	Pairs     []bptree.Pair
	Blocked   *lock
	TooOld    bool
	Outcome   outcome

	Moved    bool // the shard does not serve this, or not by so old a map
	Map      shardMap
	Moving   move // under way, or none
	Versions map[string][]version
	Newest   uint64
	Locks    []lock // that stand in the way of an export
	Next     string // where the next part of an export starts, if there is more
}

// local carries out a request on this node, if it leads the group.
func (s *Server) local(ctx context.Context, name string, in request) (response, error) {
	var out response
	if leader := s.host.Leader(name); leader != s.id {
		return response{NotLeader: true, Leader: leader}, nil
	}
	var data []byte // empty for reads: it proves this node still leads
	switch in.Op {
	case "time":
		data = []byte{1}
	case "move":
		var err error
		if data, err = gobs.Encode(in.Move); err != nil {
			return out, err
		}
	case "write":
		if in.Command.Op == "status" { // only the leader says what has expired
			s.host.Read(name, func(m group.Machine) { in.Command = m.(*shard).expired(in.Command) })
		}
		var err error
		if data, err = gobs.Encode(in.Command); err != nil {
			return out, err
		}
	}
	result, err := s.host.Execute(ctx, name, data)
	if errors.Is(err, group.ErrNotLeader) {
		return response{NotLeader: true}, nil
	}
	if err != nil {
		return out, err
	}
	switch in.Op {
	case "time":
		out.Time = result.(uint64)
	case "move":
		out.Outcome = result.(outcome)
	case "map":
		s.host.Read(name, func(m group.Machine) {
			state := &m.(*oracle).state
			out.Map, out.Moving = state.Map.clone(), state.Moving
		})
	case "export":
		s.host.Read(name, func(m group.Machine) { out = m.(*shard).export(in.Move, in.Key) })
	case "write":
		out.Outcome = result.(outcome)
	default:
		s.host.Read(name, func(m group.Machine) {
			shard := m.(*shard)
			wanted := in.Range
			if in.Op == "get" {
				wanted = span{in.Key, in.Key + "\x00"}
			}
			switch {
			case in.Op == "get" && !shard.owns(in.Key),
				in.Op == "scan" && in.Epoch < shard.state.Epoch:
				out.Moved = true
			case in.At < shard.horizon():
				out.TooOld = true
			case shard.blocking(wanted, in.At) != nil:
				out.Blocked = shard.blocking(wanted, in.At)
			case in.Op == "get":
				out.Value, out.Found = shard.at(in.Key, in.At)
			default:
				out.Pairs = shard.scan(wanted, in.At)
			}
			if shard.trace != nil && !out.Moved && !out.TooOld && out.Blocked == nil {
				shard.trace.read(event{Kind: in.Op, Group: name, Index: shard.applied, Request: in, Reply: out})
			}
		})
	}
	return out, nil
}

// call finds the group's leader, here or elsewhere, and has it do the request.
// Every operation is safe to repeat (a spare timestamp is harmless), so a lost
// reply just means trying the next member. It returns errUnreached only if the
// request was certainly never carried out.
func (s *Server) call(ctx context.Context, name string, in request) (response, error) {
	members := s.candidates(name)
	s.mu.Lock()
	target := s.leaders[name]
	s.mu.Unlock()
	var lost error // the last failure that may have hidden a success
	next := 0
	for range attempts * len(members) {
		if target == "" {
			target, next = members[next%len(members)], next+1
		}
		// Even to ourselves, so that there is one path to get right.
		out, err := s.send(ctx, target, name, in)
		if err == nil && !out.NotLeader {
			s.mu.Lock()
			s.leaders[name] = target
			s.mu.Unlock()
			return out, nil
		}
		hint := out.Leader
		if err != nil {
			lost, hint = err, ""
		}
		// Following a hint back to where we have just been helps nobody.
		if hint == target {
			hint = ""
		}
		target = hint
		if target == "" {
			select { // an election may be under way
			case <-time.After(50 * time.Millisecond):
			case <-ctx.Done():
				return response{}, cmp.Or(lost, errUnreached)
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return response{}, cmp.Or(lost, errUnreached)
}

func (s *Server) send(ctx context.Context, node, name string, in request) (response, error) {
	var out response
	body, err := gobs.Encode(in)
	if err != nil {
		return out, err
	}
	url := "http://" + s.config.Nodes[node] + "/shard/" + name
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	reply, err := s.client.Do(r)
	if err != nil {
		if refused(err) { // nothing was delivered
			return response{NotLeader: true}, nil
		}
		return out, err
	}
	defer reply.Body.Close()
	data, err := io.ReadAll(io.LimitReader(reply.Body, maxMessage))
	if err == nil && reply.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s: %s", node, reply.Status)
	}
	if err != nil {
		return out, err
	}
	return out, gobs.Decode(data, &out)
}

func (s *Server) serveShard(w http.ResponseWriter, r *http.Request) {
	var in request
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMessage))
	if err == nil {
		err = gobs.Decode(data, &in)
	}
	name := r.PathValue("group")
	if err != nil || !s.isGroup(name) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	out := response{NotLeader: true}
	if s.host.Member(name) {
		out, err = s.local(ctx, name, in)
	}
	if err != nil {
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
		return
	}
	if data, err = gobs.Encode(out); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Write(data)
}

// timestamp asks the oracle for the next time.
func (s *Server) timestamp(ctx context.Context) (uint64, error) {
	out, err := s.call(ctx, oracleGroup, request{Op: "time"})
	return out.Time, err
}

func (s *Server) write(ctx context.Context, name string, c command) (outcome, error) {
	out, err := s.call(ctx, name, request{Op: "write", Command: c})
	return out.Outcome, err
}

// settle finds out what became of a transaction that is in the way, aborting it
// if it has been undecided too long, and applies that to the shard it blocks.
// It reports whether the way is clear.
func (s *Server) settle(ctx context.Context, blocked string, l lock) (done bool) {
	defer func() {
		if done {
			settled.Inc()
		}
	}()
	txn := prepared{Start: l.Txn}
	status, err := s.write(ctx, l.Primary, command{Op: "status", Txn: txn})
	if err != nil || status.Pending {
		return false
	}
	_, err = s.write(ctx, blocked, command{Op: "resolve", Txn: txn, Commit: status.Commit})
	return err == nil
}

func txnID(r *http.Request) uint64 {
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	return id
}
