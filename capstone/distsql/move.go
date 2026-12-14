package distsql

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

// partSize is about how much of a shard is copied in one log entry.
const partSize = 1 << 20

// move takes hashes, and the keys that have them, from one shard to another.
type move struct {
	Epoch    uint64 // of the map once it is done
	From, To string
	Half     bool // a split: half of what From serves, not all of it
	Arcs     []arc
	Done     bool // to the oracle: both shards have carried it out
}

func (s *shard) owns(key string) bool { return covers(s.state.Owned, ring.Hash(key)) }

func (s *shard) leaving(key string) bool {
	return s.state.Frozen != nil && covers(s.state.Frozen.Arcs, ring.Hash(key))
}

// single reports whether the span can hold only one key.
func (s span) single() bool { return s.To == s.From+"\x00" }

// ANCHOR: takes

// takes reports whether this shard can hold what a transaction asks it to. A
// range of keys may be spread anywhere, so for one the coordinator's map must
// be no older than this shard's last move: otherwise there may be a shard that
// it does not know to lock.
func (s *shard) takes(p prepared) bool {
	mine := func(key string) bool { return s.owns(key) && !s.leaving(key) }
	for _, w := range p.Writes {
		if !mine(w.Key) {
			return false
		}
	}
	for _, r := range p.Reads {
		if r.single() {
			if !mine(r.From) {
				return false
			}
		} else if p.Epoch < s.state.Epoch || s.state.Frozen != nil {
			return false
		}
	}
	return true
}

// ANCHOR_END: takes

// locks returns the transactions that must finish before arcs can leave.
func (s *shard) locks(arcs []arc) []lock {
	moving := func(key string) bool { return covers(arcs, ring.Hash(key)) }
	var out []lock
	for _, txn := range slices.Sorted(maps.Keys(s.state.Prepared)) {
		p := s.state.Prepared[txn]
		if slices.ContainsFunc(p.Writes, func(w write) bool { return moving(w.Key) }) ||
			slices.ContainsFunc(p.Reads, func(r span) bool { return !r.single() || moving(r.From) }) {
			out = append(out, lock{txn, p.Primary})
		}
	}
	return out
}

// ANCHOR: reshape

// reshape carries out one step of a move. A step may arrive again, long after
// the move is over, so each does nothing once this shard's epoch has reached
// the move's. That is what stops an old copy of the data from overwriting what
// has been written since.
func (s *shard) reshape(c command) outcome {
	m := c.Move
	if s.state.Epoch >= m.Epoch {
		return outcome{OK: true}
	}
	switch c.Op {
	case "freeze": // at the source: take on nothing more that touches m.Arcs
		s.state.Frozen = &m
	case "install": // at the destination, which does not serve it yet
		maps.Copy(s.state.Versions, c.Versions)
		s.state.Newest = max(s.state.Newest, c.Newest)
	case "release": // at the source, after the destination has it all
		if s.state.Frozen == nil || len(s.locks(m.Arcs)) > 0 {
			return outcome{}
		}
		maps.DeleteFunc(s.state.Versions, func(key string, _ []version) bool { return s.leaving(key) })
		s.state.Owned, s.state.Epoch, s.state.Frozen = without(s.state.Owned, m.Arcs), m.Epoch, nil
	case "accept": // at the destination, after the source has let go
		s.state.Owned, s.state.Epoch = join(s.state.Owned, m.Arcs), m.Epoch
	}
	return outcome{OK: true}
}

// ANCHOR_END: reshape

// export returns a part of what is leaving, from the key after. Once frozen and
// free of locks it cannot change. Outcome.OK says that it has already gone.
func (s *shard) export(m move, after string) response {
	var out response
	switch {
	case s.state.Epoch >= m.Epoch:
		out.Outcome.OK = true
		return out
	case s.state.Frozen == nil || s.state.Frozen.Epoch != m.Epoch:
		out.Moved = true // not frozen: ask again
		return out
	}
	if out.Locks = s.locks(m.Arcs); len(out.Locks) > 0 {
		return out
	}
	out.Versions, out.Newest = map[string][]version{}, s.state.Newest
	size := 0
	for _, key := range slices.Sorted(maps.Keys(s.state.Versions)) {
		if key < after || !s.leaving(key) {
			continue
		}
		if size >= partSize {
			out.Next = key
			break
		}
		out.Versions[key] = s.state.Versions[key]
		for _, v := range s.state.Versions[key] {
			size += len(key) + len(v.Value) + 16
		}
	}
	return out
}

// run carries out whatever move is under way, whenever this node leads the
// oracle. A new leader takes up where the last one stopped.
func (s *Server) run(ctx context.Context) {
	tick := s.options.Tick
	if tick == 0 {
		tick = 100 * time.Millisecond
	}
	select { // keep off the beat of Raft's own timers
	case <-time.After(tick * 3 / 5):
	case <-ctx.Done():
		return
	}
	ticker := time.NewTicker(5 * tick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
		if s.options.Stalled != nil && s.options.Stalled() || s.host.Leader(oracleGroup) != s.id {
			continue
		}
		var moving move
		s.host.Read(oracleGroup, func(m group.Machine) { moving = m.(*oracle).state.Moving })
		if moving.Epoch != 0 {
			bounded, cancel := context.WithTimeout(ctx, requestTimeout)
			s.carryOut(bounded, moving) // if it fails, at a later tick
			cancel()
		}
	}
}

var errLater = errors.New("the move cannot go on yet")

// ANCHOR: carry

// carryOut takes a move as far as it can. It starts from the beginning each
// time, which is safe because every step is.
func (s *Server) carryOut(ctx context.Context, m move) error {
	step := func(name, op string, c command) error {
		c.Op, c.Move = op, m
		result, err := s.write(ctx, name, c)
		if err == nil && !result.OK {
			err = errLater
		}
		return err
	}
	if err := step(m.From, "freeze", command{}); err != nil {
		return err
	}
	for after := ""; ; {
		part, err := s.call(ctx, m.From, request{Op: "export", Move: m, Key: after})
		switch {
		case err != nil:
			return err
		case part.Moved:
			return errLater
		case part.Locks != nil: // transactions from before the freeze
			for _, l := range part.Locks {
				s.settle(ctx, m.From, l)
			}
			return errLater
		}
		if part.Outcome.OK {
			break // released already, so the destination has it all
		}
		if len(part.Versions) > 0 {
			if err := step(m.To, "install", command{Versions: part.Versions, Newest: part.Newest}); err != nil {
				return err
			}
		}
		if after = part.Next; after == "" {
			break
		}
	}
	if err := step(m.From, "release", command{}); err != nil {
		return err
	}
	if err := step(m.To, "accept", command{}); err != nil {
		return err
	}
	done := m
	done.Done = true
	_, err := s.call(ctx, oracleGroup, request{Op: "move", Move: done})
	return err
}

// ANCHOR_END: carry

// showShards reports the map, the move under way, and each group as this node
// knows it.
func (s *Server) showShards(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := deadline(r)
	defer cancel()
	placed, moving, err := s.refresh(ctx)
	if err != nil {
		fail(w, errUnreached)
		return
	}
	type view struct {
		Share    float64  `json:"share"` // of the hash space
		Voters   []string `json:"voters"`
		Learners []string `json:"learners"`
		Leader   string   `json:"leader"`
	}
	out := struct {
		Epoch  uint64          `json:"epoch"`
		Shards map[string]view `json:"shards"`
		Moving *struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"moving,omitempty"`
	}{Epoch: placed.Epoch, Shards: map[string]view{}}
	for _, name := range s.shards {
		m := s.host.Members(name)
		out.Shards[name] = view{share(placed.Arcs[name]), m.Voters, m.Learners, s.host.Leader(name)}
	}
	if moving.Epoch != 0 {
		out.Moving = &struct {
			From string `json:"from"`
			To   string `json:"to"`
		}{moving.From, moving.To}
	}
	json.NewEncoder(w).Encode(out)
}

// showShard reports one group as this node knows it, without asking others.
// The epoch and whether a move is under way come from its oracle replica.
func (s *Server) showShard(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("shard")
	if s.config.Shards[name] == nil {
		http.NotFound(w, r)
		return
	}
	var state metadata
	s.host.Read(oracleGroup, func(m group.Machine) { state = m.(*oracle).state })
	m := s.host.Members(name)
	json.NewEncoder(w).Encode(map[string]any{"voters": m.Voters, "learners": m.Learners,
		"leader": s.host.Leader(name), "epoch": state.Map.Epoch, "moving": state.Moving.Epoch != 0})
}

// startMove records a split (half) or a move (all) of the keys of one shard to
// another. It answers 202: the move itself goes on in the background.
func (s *Server) startMove(half bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		from, to := r.PathValue("shard"), r.PathValue("to")
		if s.config.Shards[from] == nil || s.config.Shards[to] == nil || from == to {
			http.Error(w, "need two different shards", http.StatusBadRequest)
			return
		}
		ctx, cancel := deadline(r)
		defer cancel()
		placed, _, err := s.refresh(ctx)
		if err != nil {
			fail(w, errUnreached)
			return
		}
		out, err := s.call(ctx, oracleGroup, request{Op: "move",
			Move: move{Epoch: placed.Epoch + 1, From: from, To: to, Half: half}})
		switch {
		case errors.Is(err, errUnreached):
			fail(w, err)
		case err != nil:
			fail(w, ErrUnknown)
		case !out.Outcome.OK:
			http.Error(w, "a move is under way, or there is nothing to move", http.StatusConflict)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}
}

var changes = map[string]raft.ChangeType{"add": raft.AddLearner, "promote": raft.Promote, "remove": raft.Remove}

// changeReplicas adds a learner to a shard, promotes it, or removes a member,
// which is how a shard moves to other nodes.
func (s *Server) changeReplicas(w http.ResponseWriter, r *http.Request) {
	name, kind := r.PathValue("shard"), changes[r.PathValue("change")]
	if s.config.Shards[name] == nil || kind == 0 {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := deadline(r)
	defer cancel()
	err := group.ErrNotLeader
	if s.host.Member(name) {
		err = s.host.Change(ctx, name, raft.Change{Type: kind, ID: r.PathValue("node")})
	}
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, group.ErrNotLeader):
		s.toLeader(w, r, name)
	case errors.Is(err, raft.ErrBadChange):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, raft.ErrChangePending), errors.Is(err, raft.ErrNotReady), errors.Is(err, raft.ErrCatchingUp):
		http.Error(w, err.Error(), http.StatusConflict) // try again
	default:
		fail(w, ErrUnknown)
	}
}

// toLeader redirects with 307, which keeps the method. A node that is not in
// the group may not know the leader, so it tries the members in turn.
func (s *Server) toLeader(w http.ResponseWriter, r *http.Request, name string) {
	node := s.host.Leader(name)
	if !s.host.Member(name) {
		voters := s.host.Members(name).Voters
		if len(voters) == 0 {
			voters = s.config.Shards[name]
		}
		// Taking turns, not chance, so that the correctness lab can replay a run.
		node = voters[s.turn.Add(1)%uint64(len(voters))]
	}
	if node == "" || node == s.id {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "no leader yet", http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, "http://"+s.config.Nodes[node]+r.URL.RequestURI(), http.StatusTemporaryRedirect)
}

// isGroup reports whether name is the oracle or a configured shard.
func (s *Server) isGroup(name string) bool {
	return name == oracleGroup || s.config.Shards[name] != nil
}

// candidates lists the nodes that may lead a group: those it started on first,
// then any it may have moved to.
func (s *Server) candidates(name string) []string {
	out := slices.Clone(s.members(name))
	for _, id := range slices.Sorted(maps.Keys(s.config.Nodes)) {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
