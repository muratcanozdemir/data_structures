package objstore

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"slices"

	fsys "github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// ANCHOR: change

// Members is who keeps the metadata.
type Members struct {
	Voters   []string `json:"voters"`
	Learners []string `json:"learners"` // being sent the log, with no vote yet
	Leader   string   `json:"leader"`
}

func (s *Server) serveMembers(w http.ResponseWriter, _ *http.Request) {
	m := s.host.Members(metadata)
	json.NewEncoder(w).Encode(Members{m.Voters, m.Learners, s.leader()})
}

var changes = map[string]raft.ChangeType{"add": raft.AddLearner, "promote": raft.Promote, "remove": raft.Remove}

// serveChange adds a node as a learner, gives a learner a vote, or removes a
// node. It moves no shards: a removed node goes on keeping those.
func (s *Server) serveChange(w http.ResponseWriter, r *http.Request) {
	kind := changes[r.PathValue("change")]
	if kind == 0 {
		http.NotFound(w, r)
		return
	}
	err := s.host.Change(r.Context(), metadata, raft.Change{Type: kind, ID: r.PathValue("node")})
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, raft.ErrBadChange):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, raft.ErrChangePending), errors.Is(err, raft.ErrNotReady), errors.Is(err, raft.ErrCatchingUp):
		http.Error(w, err.Error(), http.StatusConflict) // ask again
	case errors.Is(err, group.ErrNotLeader):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	}
}

// ANCHOR_END: change

// ANCHOR: book

// book is what a node remembers of the others between restarts. The config
// names only the first nodes, and any of them may since have been replaced.
type book struct {
	Addresses map[string]string `json:"addresses"` // of nodes not in the config
	Keepers   []string          `json:"keepers"`   // who kept the metadata
}

// openBook reads what was remembered, and adds the config's seeds. A damaged
// book is thrown away: it holds nothing that cannot be heard again.
func (s *Server) openBook() error {
	var b book
	if err := record.RemoveTemporaries(fsys.Or(s.options.Disk), s.bookPath); err != nil {
		return err
	}
	data, err := record.ReadSealedOn(fsys.Or(s.options.Disk), s.bookPath)
	switch {
	case err == nil:
		if json.Unmarshal(data, &b) != nil {
			b = book{}
		}
	case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, record.ErrCorrupt):
		return err
	}
	maps.Copy(s.addresses, s.config.Seeds)
	maps.Copy(s.addresses, b.Addresses)
	maps.DeleteFunc(s.addresses, func(id, _ string) bool {
		_, fixed := s.config.Nodes[id]
		return fixed || id == s.id
	})
	// Heartbeats of zero make them peers to gossip with, but not yet alive.
	peers := map[string]uint64{}
	for id := range s.addresses {
		peers[id] = 0
	}
	s.detector.Merge(peers)
	if len(b.Keepers) > 0 {
		s.heard = b.Keepers
	}
	return nil
}

// saveBook writes the book. Failing to costs only what is heard again later.
func (s *Server) saveBook() {
	s.saving.Lock()
	defer s.saving.Unlock()
	s.mu.Lock()
	b := book{maps.Clone(s.addresses), s.heard}
	closed := s.closed
	s.mu.Unlock()
	data, err := json.Marshal(b)
	if err != nil || closed {
		return
	}
	record.WriteSealedOn(fsys.Or(s.options.Disk), s.bookPath, data)
}

// ANCHOR_END: book

// forward picks a node to send a client on to, a different one each time: one of
// the keepers that seems to be up. If none does, this node's idea of them may be
// long out of date, and any node that is up may know better.
func (s *Server) forward(keepers []string) string {
	down := func(node string) bool { return node == s.id || !s.alive(node) }
	up := slices.DeleteFunc(slices.Clone(keepers), down)
	if len(up) == 0 {
		up = slices.DeleteFunc(s.known(), down)
	}
	if len(up) == 0 {
		up = keepers
	}
	return up[s.turn.Add(1)%uint64(len(up))]
}

// keepers are the nodes last heard to vote on the metadata.
func (s *Server) keepers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.heard)
}

func (s *Server) setKeepers(keepers []string) {
	s.mu.Lock()
	changed := len(keepers) > 0 && !slices.Equal(s.heard, keepers)
	if changed {
		s.heard = slices.Clone(keepers)
	}
	s.mu.Unlock()
	if changed {
		s.saveBook()
	}
}

// known is every node there is an address for.
func (s *Server) known() []string {
	s.mu.Lock()
	all := maps.Clone(s.addresses)
	s.mu.Unlock()
	maps.Copy(all, s.config.Nodes)
	return slices.Sorted(maps.Keys(all))
}
