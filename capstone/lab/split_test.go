package lab

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/distsql"
)

// splitSystem is the bank while its keys are split and moved between four
// shards, one of them empty at first, and the replicas of another are moved
// between four nodes, all as the usual faults go on.
var splitSystem = func() system {
	sys := sqlSystem
	sys.name = "distributed SQL, moving shards"
	sys.nodes = 4
	// A bad disk among four nodes is the business of the other runs.
	sys.rots = false
	sys.start = func(s *sim, id string) node {
		three := s.ids[:3]
		config := distsql.Config{Nodes: s.addresses(), Spare: []string{"d"},
			Shards: map[string][]string{"a": three, "b": three, "c": three, "d": s.ids[1:]}}
		config.Trace = s.recording()
		server, err := distsql.Open(id, filepath.Join(s.dir, id), config, raftOptions(s, id))
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	}
	sys.fault = func(s *sim) {
		switch s.rng.IntN(5) {
		case 0, 1:
			s.moveKeys()
		case 2:
			s.changeMembers("a")
		default:
			s.fault()
		}
	}
	sys.settled = func(s *sim) string {
		view, ok := s.leaderView("a")
		switch {
		case !ok:
			return "shard a has no leader after mending"
		case view.Moving:
			return "a move is still under way after mending"
		case view.Epoch == 0:
			return "nothing was moved, so the run shows little"
		}
		s.t.Logf("seed %d: %d moves", s.seed, view.Epoch)
		return ""
	}
	return sys
}()

// moveKeys asks a node to split or move one shard into another.
func (s *sim) moveKeys() {
	shards := []string{"a", "b", "c", "d"}
	from := s.rng.IntN(len(shards))
	to := (from + 1 + s.rng.IntN(len(shards)-1)) % len(shards)
	how := []string{"split", "split", "move"}[s.rng.IntN(3)]
	path := fmt.Sprintf("/shards/%s/%s/%s", shards[from], how, shards[to])
	id := s.ids[s.rng.IntN(len(s.ids))]
	s.note("ask %s to %s", id, path)
	if s.nodes[id] == nil {
		return
	}
	handler := s.nodes[id].handler
	r := httptest.NewRequest(http.MethodPost, "http://"+s.address(id)+path, nil)
	go handler.ServeHTTP(httptest.NewRecorder(), r)
	s.nudge()
}

func TestSplittingShards(t *testing.T) {
	t.Parallel()
	run(t, splitSystem)
}
