package lab

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
)

// labChange names the set made of some servers and one more, unsigned.
func labChange(s *sim, epoch uint64, ids []string, more ...string) hotstuff.Change {
	members := map[string]hotstuff.Member{}
	for _, id := range slices.Concat(ids, more) {
		members[id] = hotstuff.Member{Key: labKey(id).Public().(ed25519.PublicKey), Address: s.address(id)}
	}
	return hotstuff.Change{Epoch: epoch, Members: members}
}

// changes is what a server says about how its set has changed.
func (s *sim) changes(id string) (out []hotstuff.Change) {
	w := httptest.NewRecorder()
	s.nodes[id].handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/changes", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		s.t.Error(err)
	}
	return out
}

// reconfigure is the administrator at work. It asks every server for the change
// it signed last until that is in force, and then signs the next: the spare
// takes someone's place or joins, or one of five leaves.
func (s *sim) reconfigure() {
	s.replicaSet(0) // there is one before the first change
	inForce := 0
	var up []string
	for _, id := range s.ids {
		if s.nodes[id] != nil && !s.paused[id] {
			up = append(up, id)
			if id != s.liar() {
				inForce = max(inForce, len(s.changes(id)))
			}
		}
	}
	if inForce == len(s.sets)-1 {
		set := slices.Clone(s.sets[inForce])
		var spare []string
		for _, id := range s.ids {
			if !slices.Contains(set, id) {
				spare = append(spare, id)
			}
		}
		leaver := s.rng.IntN(len(set))
		switch {
		case len(spare) == 0:
			set = slices.Delete(set, leaver, leaver+1)
		case s.rng.IntN(2) == 0:
			set = append(set, spare[0])
		default:
			set[leaver] = spare[0]
		}
		slices.Sort(set)
		change := labChange(s, uint64(inForce), set).Sign(labKey("admin"))
		body, err := json.Marshal(change)
		if err != nil {
			s.t.Fatal(err)
		}
		s.mu.Lock()
		s.sets, s.change = append(s.sets, set), body
		s.mu.Unlock()
		s.note("sign a change to %v", set)
	}
	for _, id := range up {
		r := httptest.NewRequest(http.MethodPost, "/reconfigure", bytes.NewReader(s.change))
		s.nodes[id].handler.ServeHTTP(httptest.NewRecorder(), r)
		s.nudge()
	}
}

// reconfiguring is a HotStuff store whose set keeps changing, on top of
// whatever else goes wrong.
func reconfiguring(sys system) system {
	sys.name += ", changing replicas"
	sys.nodes = 5
	sys.ticks, sys.least = 2000, 10
	faults := sys.fault
	sys.fault = func(s *sim) {
		// Changes come as well as the usual faults, not in place of them:
		// otherwise whatever is broken would stay broken twice as long.
		if s.rng.IntN(2) == 0 {
			s.reconfigure()
		}
		if faults != nil {
			faults(s)
		} else {
			s.fault()
		}
	}
	// Once all is mended, the honest members agree on how the set has changed.
	sys.settled = func(s *sim) string {
		var want []hotstuff.Change
		for _, id := range s.ids {
			if id != s.liar() && len(s.changes(id)) > len(want) {
				want = s.changes(id)
			}
		}
		set := s.replicaSet(uint64(len(want)))
		for _, id := range set {
			got := s.changes(id)
			if id != s.liar() && !slices.EqualFunc(got, want, func(a, b hotstuff.Change) bool {
				return bytes.Equal(a.Signature, b.Signature)
			}) {
				return fmt.Sprintf("%s is in the set of epoch %d but has seen %d changes", id, len(want), len(got))
			}
		}
		s.note("ended in epoch %d with %v", len(want), set)
		return ""
	}
	return sys
}

// epochs runs one seed again and says how many changes took effect.
func epochs(t *testing.T, sys system) {
	s := simulate(t, sys, 1)
	for _, line := range s.trace {
		var epoch int
		if _, rest, ok := bytes.Cut([]byte(line), []byte("ended in epoch ")); ok {
			fmt.Sscan(string(rest), &epoch)
			t.Logf("%d changes of the set", epoch)
			if epoch < 3 {
				t.Errorf("only %d changes took effect", epoch)
			}
			return
		}
	}
	t.Error("the run never settled")
}

func TestHotStuffChangingReplicas(t *testing.T) {
	t.Parallel()
	sys := reconfiguring(bftSystem)
	run(t, sys)
	epochs(t, sys)
}

func TestHotStuffChangingReplicasWithALiar(t *testing.T) {
	t.Parallel()
	sys := reconfiguring(withLiar(bftSystem))
	run(t, sys)
	epochs(t, sys)
}
