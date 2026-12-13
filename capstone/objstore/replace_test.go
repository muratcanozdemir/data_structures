package objstore

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/raft"
)

func TestNextChange(t *testing.T) {
	change := func(kind raft.ChangeType, id string) raft.Change { return raft.Change{Type: kind, ID: id} }
	list := func(ids ...string) []string { return ids }
	for name, c := range map[string]struct {
		voters, learners []string
		gone             string
		spare            string
		want             raft.Change
	}{
		"all well":                  {voters: list("a", "b", "c"), spare: "s"},
		"an operator's learner":     {voters: list("a", "b", "c"), learners: list("l"), spare: "s"},
		"a voter gone":              {list("a", "b", "c"), nil, "b", "s", change(raft.AddLearner, "s")},
		"no spare":                  {voters: list("a", "b", "c"), gone: "b"},
		"the spare is ready":        {list("a", "b", "c"), list("s"), "b", "", change(raft.Promote, "s")},
		"the spare is in":           {list("a", "b", "c", "s"), nil, "b", "t", change(raft.Remove, "b")},
		"the learner has gone":      {list("a", "b", "c"), list("l"), "l", "s", change(raft.Remove, "l")},
		"fewer voters than listed":  {list("a", "b"), nil, "b", "s", change(raft.AddLearner, "s")},
		"back before being removed": {voters: list("a", "b", "c", "s"), spare: "t"},
	} {
		got, ok := nextChange(raft.Membership{Voters: c.voters, Learners: c.learners}, 3,
			func(id string) bool { return id == c.gone }, c.spare)
		if got != c.want || ok != (c.want != raft.Change{}) {
			t.Errorf("%s: %+v, %t", name, got, ok)
		}
	}
}

// replaceAfter changes how long a silence the running nodes take before they
// replace a voter.
func (c *cluster) replaceAfter(silence time.Duration) {
	for _, s := range c.nodes {
		s.options.ReplaceAfter = silence
	}
}

// scrubLeader has the leader take whatever step is next.
func (c *cluster) scrubLeader() Scrubbed {
	c.t.Helper()
	leader, _ := c.leaderAndFollower()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, _ := c.nodes[leader].Scrub(ctx) // a step that fails is taken again
	return got
}

// The leader replaces a voter that stays silent, with a node not named in the
// config, and then as many more can be lost as before.
func TestSilentVoterIsReplaced(t *testing.T) {
	c := newCluster(t)
	c.join("g1", "g2", "g3")
	c.stop("o1")
	c.replaceAfter(2 * time.Second)
	c.waitFor("o1 to be replaced", func() bool {
		c.scrubLeader()
		voters := c.voters()
		return len(voters) == 6 && !slices.Contains(voters, "o1")
	})
	c.replaceAfter(time.Hour)
	c.stop("o2")
	c.stop("o3")
	c.put("x", []byte("still writable"))
	c.wantObject("x", []byte("still writable"))
}

// With no node to take its place, a silent voter keeps its vote; and one is not
// replaced at all if that is turned off.
func TestSilentVoterIsKept(t *testing.T) {
	c := newCluster(t)
	c.stop("o1")
	c.replaceAfter(time.Nanosecond)
	for range 3 {
		if got := c.scrubLeader(); got.Changed != 0 {
			t.Fatalf("with no spare: %+v", got)
		}
	}
	c.join("g1")
	c.replaceAfter(-1)
	time.Sleep(time.Second)
	for range 3 {
		if got := c.scrubLeader(); got.Changed != 0 {
			t.Fatalf("turned off: %+v", got)
		}
	}
	if got := c.voters(); !slices.Equal(got, ids) {
		t.Errorf("voters %v", got)
	}
}

// Three spares that will not do: one the config names, one that is down when it
// would be added, and one that goes down before it would get a vote.
func TestNoUnfitSpare(t *testing.T) {
	c := newCluster(t)
	c.join("g1")
	c.stop("g1")
	c.change("remove", "o6") // running, not a voter, and named in the config
	c.stop("o1")
	time.Sleep(time.Second) // past SuspectAfter
	c.replaceAfter(500 * time.Millisecond)
	// g1 is also silent for long enough to be taken out, were it a learner.
	if got := c.scrubLeader(); got.Changed != 0 {
		t.Errorf("added a spare: %+v, voters %v", got, c.voters())
	}

	c.replaceAfter(time.Hour)
	c.start("g1")
	c.acquaint()
	c.change("add", "g1")
	time.Sleep(5 * time.Second)
	c.stop("g1")
	time.Sleep(time.Second)
	// o1 has been silent for over five seconds, and g1 for only one.
	c.replaceAfter(4 * time.Second)
	if got := c.scrubLeader(); got.Changed != 0 {
		t.Errorf("gave a vote to a node that is down: %+v, voters %v", got, c.voters())
	}
}
