package gossip

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestMergeKeepsTheLatest(t *testing.T) {
	d := New("a", []string{"b"}, time.Hour)
	_, own := d.Beat()
	got := d.Merge(Heartbeats{"a": own["a"] + 100, "b": 5})
	if got["a"] != own["a"] || got["b"] != 5 {
		t.Errorf("%v: another node's word about this one must be ignored", got)
	}
	if got = d.Merge(Heartbeats{"b": 3}); got["b"] != 5 {
		t.Errorf("an old heartbeat won: %v", got)
	}
	got["b"] = 99
	if d.Merge(nil)["b"] != 5 {
		t.Error("the caller can change what the detector holds")
	}
	if _, next := d.Beat(); next["a"] != own["a"]+1 {
		t.Errorf("heartbeat went from %d to %d", own["a"], next["a"])
	}
}

func TestSilence(t *testing.T) {
	d := New("a", []string{"b"}, 50*time.Millisecond)
	if !d.Alive("b") || !d.Alive("a") || d.Alive("stranger") {
		t.Error("at the start, peers are alive and strangers are not")
	}
	if _, known := d.Silent("stranger"); known {
		t.Error("has news of a stranger")
	}
	time.Sleep(100 * time.Millisecond)
	if d.Alive("b") || !d.Alive("a") {
		t.Error("only the silent peer should be given up")
	}
	// Old news is not news.
	d.Merge(Heartbeats{"b": 0})
	if silent, _ := d.Silent("b"); silent < 100*time.Millisecond {
		t.Errorf("silent for %v", silent)
	}
	d.Merge(Heartbeats{"b": 1})
	if silent, known := d.Silent("b"); !known || silent >= 50*time.Millisecond || !d.Alive("b") {
		t.Errorf("after news, silent for %v", silent)
	}
}

func TestJoin(t *testing.T) {
	for _, join := range []bool{false, true} {
		d := New("a", nil, time.Hour)
		d.Join = join
		if peer, _ := d.Beat(); peer != "" {
			t.Errorf("a node alone picked %q", peer)
		}
		d.Merge(Heartbeats{"a": 1, "b": 1})
		d.Merge(Heartbeats{"b": 2})
		want := ""
		if join {
			want = "b"
		}
		if peer, _ := d.Beat(); peer != want || join && !slices.Equal(d.peers, []string{"b"}) {
			t.Errorf("join %v: peer %q of %v", join, peer, d.peers)
		}
	}
}

// News of one node's heartbeat reaches all the others through random pairs.
func TestSpreads(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	nodes := map[string]*Detector{}
	for i, id := range ids {
		peers := slices.DeleteFunc(slices.Clone(ids), func(p string) bool { return p == id })
		nodes[id] = New(id, peers, time.Hour)
		nodes[id].Rand = rand.New(rand.NewPCG(uint64(i), 1))
	}
	_, first := nodes["a"].Beat()
	for range 10 {
		for _, id := range ids {
			peer, view := nodes[id].Beat()
			nodes[id].Merge(nodes[peer].Merge(view))
		}
	}
	for _, id := range ids {
		if got := nodes[id].Merge(nil); len(got) != len(ids) || got["a"] < first["a"] {
			t.Errorf("%s has heard %v", id, got)
		}
	}
}
