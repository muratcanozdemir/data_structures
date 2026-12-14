package lab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/kv"
)

// membershipSystem is the key-value store while its one shard moves around five
// nodes: it starts on three, and servers are added and removed, leaders
// included, as the usual faults go on.
var membershipSystem = func() system {
	sys := kvSystem
	sys.name = "key-value store, changing members"
	sys.nodes = 5
	sys.ticks = 2 * chaosTicks
	sys.start = func(s *sim, id string) node {
		config := kv.Config{Nodes: s.addresses(), Shards: map[string][]string{"s": s.ids[:3]}}
		server, err := kv.Open(id, filepath.Join(s.dir, id), config, raftOptions(s, id))
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	}
	sys.fault = func(s *sim) {
		if s.rng.IntN(2) == 0 {
			s.fault()
		} else {
			s.changeMembers("s")
		}
	}
	return sys
}()

type shardView struct {
	Voters, Learners []string
	Leader           string
	Epoch            uint64 // distributed SQL only
	Moving           bool   // likewise
}

// leaderView is the membership according to a node that believes it leads.
func (s *sim) leaderView(shard string) (view shardView, ok bool) {
	for _, id := range s.ids {
		if s.nodes[id] == nil {
			continue
		}
		w := httptest.NewRecorder()
		s.nodes[id].handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/shards/"+shard, nil))
		var v shardView
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			s.t.Fatal(err)
		}
		if v.Leader == id {
			return v, true
		}
	}
	return view, false
}

// changeMembers asks for the next step of swapping one server for another.
func (s *sim) changeMembers(shard string) {
	view, ok := s.leaderView(shard)
	if !ok {
		return
	}
	if last := fmt.Sprint("voters ", view.Voters); !slices.ContainsFunc(s.trace, func(line string) bool {
		return strings.HasSuffix(line, last)
	}) {
		s.note("%s", last)
	}
	var spares []string
	for _, id := range s.ids {
		if !slices.Contains(view.Voters, id) && !slices.Contains(view.Learners, id) {
			spares = append(spares, id)
		}
	}
	pick := func(from []string) string { return from[s.rng.IntN(len(from))] }
	var path string
	switch {
	case s.lost != "" && slices.Contains(view.Learners, s.lost):
		path = "remove/" + s.lost // it will never catch up
	case len(view.Learners) > 0:
		path = "promote/" + view.Learners[0]
	case len(view.Voters) > 3:
		path = "remove/" + pick(view.Voters)
	default:
		path = "add/" + pick(spares)
	}
	s.note("ask to %s", path)
	// Every node is asked. Only a leader will act, and there may be two.
	for _, id := range s.ids {
		if s.nodes[id] == nil {
			continue
		}
		handler := s.nodes[id].handler
		r := httptest.NewRequest(http.MethodPost, "http://"+s.address(id)+"/shards/"+shard+"/"+path, nil)
		r.Host = r.URL.Host
		go handler.ServeHTTP(httptest.NewRecorder(), r)
		s.nudge()
	}
}

func TestChangingMembership(t *testing.T) {
	t.Parallel()
	run(t, membershipSystem)
	// The faults must not have stopped the changes from happening.
	s := simulate(t, membershipSystem, 1)
	sets := 0
	for _, line := range s.trace {
		if strings.Contains(line, "  voters [") {
			sets++
		}
	}
	if sets < 4 {
		t.Errorf("only %d different sets of voters were seen", sets)
	}
	t.Logf("%d different sets of voters", sets)
}
