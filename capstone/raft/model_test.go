package raft

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/modelcheck"
)

// The tests here run the real Node through every order in which a few ticks,
// proposals, crashes and message deliveries could happen, and check the safety
// properties of the Raft paper's figure 3 after each action.

// limits bounds how much happens in a run.
type limits struct {
	nodes     int
	ticks     int      // ticks: a follower that is ticked campaigns, a leader replicates
	tickers   []string // only these are ever ticked; the rest only answer
	proposals int
	crashes   int            // a node comes back with what it saved
	forgets   int            // a node comes back with nothing, which Raft does not allow
	receives  int            // messages each node is given, repeats included
	quota     map[string]int // receives for particular nodes, instead
}

type modelWorld struct {
	limits
	ids     []string
	storage map[string]*MemoryStorage
	nodes   map[string]*Node
	// net is every message ever sent, by label and sorted. None is removed once
	// delivered, so each may arrive late, again, or never, in any order.
	net  []string
	msgs map[string]Message
	// What has been seen so far.
	leaders   map[uint64]string // who led in each term
	committed map[uint64]Entry  // what each node was told to apply at each index
	proposed  []string
	problem   string
	used      limits
	received  map[string]int
}

func newModelWorld(l limits) *modelWorld {
	w := &modelWorld{limits: l, storage: map[string]*MemoryStorage{}, nodes: map[string]*Node{}, msgs: map[string]Message{},
		leaders: map[uint64]string{}, committed: map[uint64]Entry{}, received: map[string]int{}}
	for i := range l.nodes {
		w.ids = append(w.ids, fmt.Sprintf("n%d", i))
	}
	for _, id := range w.ids {
		w.storage[id] = &MemoryStorage{}
		w.start(id)
	}
	return w
}

// start recovers a node from its storage. A timeout takes one tick, and a
// heartbeat is sent at every tick, so that each tick is a distinct event.
func (w *modelWorld) start(id string) {
	peers := slices.DeleteFunc(slices.Clone(w.ids), func(o string) bool { return o == id })
	n, err := New(Config{ID: id, Peers: peers, ElectionTicks: 1, HeartbeatTicks: 1,
		Rand: rand.New(rand.NewPCG(1, 2)), Storage: w.storage[id]})
	if err != nil {
		panic(err)
	}
	w.nodes[id] = n
	w.collect(id)
}

func (w *modelWorld) fail(format string, args ...any) {
	if w.problem == "" {
		w.problem = fmt.Sprintf(format, args...)
	}
}

// entryAt is the node's entry at an index, if it has one.
func (n *Node) entryAt(index uint64) (Entry, bool) {
	if index <= n.snapshot.Index || index > n.LastIndex() {
		return Entry{}, false
	}
	return n.entries[index-n.snapshot.Index-1], true
}

// collect takes what a node wants to send and has committed, and looks for
// what must never happen.
func (w *modelWorld) collect(id string) {
	n := w.nodes[id]
	for _, m := range n.Messages() {
		label := describe(m)
		w.msgs[label] = m
		if !slices.Contains(w.net, label) {
			w.net = append(w.net, label)
		}
	}
	slices.Sort(w.net)

	if n.Role() == Leader {
		term := n.Term()
		if other, ok := w.leaders[term]; ok && other != id {
			w.fail("election safety: %s and %s both lead term %d", other, id, term)
		} else if !ok {
			w.leaders[term] = id
			// A new leader must hold everything committed before its term.
			for index, e := range w.committed {
				if got, ok := n.entryAt(index); e.Term < term && (!ok || got.Term != e.Term || string(got.Command) != string(e.Command)) {
					w.fail("leader completeness: %s leads term %d without index %d, committed in term %d", id, term, index, e.Term)
				}
			}
		}
	}
	_, entries := n.Committed()
	for _, e := range entries {
		old, ok := w.committed[e.Index]
		switch {
		case ok && (old.Term != e.Term || string(old.Command) != string(e.Command)):
			w.fail("state machine safety: index %d is %q from term %d at %s, and %q from term %d at another node",
				e.Index, e.Command, e.Term, id, old.Command, old.Term)
		case !ok:
			w.committed[e.Index] = e
		}
		if c := string(e.Command); c != "" && !slices.Contains(w.proposed, c) {
			w.fail("validity: %s applied %q, which nobody proposed", id, c)
		}
	}
	w.checkLogMatching()
}

// checkLogMatching: if two logs hold an entry with the same index and term,
// they hold the same command, and the same entries before it.
func (w *modelWorld) checkLogMatching() {
	for i, a := range w.ids {
		for _, b := range w.ids[i+1:] {
			na, nb := w.nodes[a], w.nodes[b]
			if na == nil || nb == nil {
				continue
			}
			agreed := uint64(0) // the last index at which both hold the same term
			for index := min(na.LastIndex(), nb.LastIndex()); index > 0 && agreed == 0; index-- {
				x, _ := na.entryAt(index)
				y, _ := nb.entryAt(index)
				if x.Term == y.Term {
					agreed = index
				}
			}
			for index := agreed; index > 0; index-- {
				x, _ := na.entryAt(index)
				y, _ := nb.entryAt(index)
				if x.Term != y.Term || string(x.Command) != string(y.Command) {
					w.fail("log matching: %s and %s agree at index %d but differ at %d", a, b, agreed, index)
					return
				}
			}
		}
	}
}

var names = map[MessageType]string{VoteRequest: "Vote", VoteResponse: "VoteReply", AppendRequest: "Append",
	AppendResponse: "AppendReply", SnapshotRequest: "Snapshot", PreVoteRequest: "PreVote", PreVoteResponse: "PreVoteReply"}

// describe names a message so that equal messages have equal names.
func describe(m Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s>%s t%d", names[m.Type], m.From, m.To, m.Term)
	switch m.Type {
	case VoteRequest, PreVoteRequest:
		fmt.Fprintf(&b, " last=%d@%d", m.Index, m.LogTerm)
	case AppendRequest:
		fmt.Fprintf(&b, " prev=%d@%d commit=%d", m.Index, m.LogTerm, m.Commit)
	case AppendResponse:
		fmt.Fprintf(&b, " match=%d hint=%d", m.Index, m.Hint)
	}
	if m.Reject {
		b.WriteString(" rejected")
	}
	for _, e := range m.Entries {
		fmt.Fprintf(&b, " [%d@%d %q]", e.Index, e.Term, e.Command)
	}
	return b.String()
}

func (w *modelWorld) actions() []string {
	var out []string
	for _, id := range w.ids {
		if w.used.ticks < w.ticks && slices.Contains(w.tickers, id) {
			out = append(out, "tick "+id)
		}
		if w.used.proposals < w.proposals && w.nodes[id].Role() == Leader {
			out = append(out, fmt.Sprintf("propose %s c%d", id, w.used.proposals+1))
		}
		if w.used.crashes < w.crashes {
			out = append(out, "crash "+id)
		}
		if w.used.forgets < w.forgets {
			out = append(out, "forget "+id)
		}
	}
	for _, label := range w.net {
		if to := w.msgs[label].To; w.received[to] < w.allowance(to) {
			out = append(out, "deliver "+label)
		}
	}
	return out
}

func (w *modelWorld) allowance(id string) int {
	if n, ok := w.quota[id]; ok {
		return n
	}
	return w.receives
}

func (w *modelWorld) do(action string) {
	verb, rest, _ := strings.Cut(action, " ")
	switch verb {
	case "tick":
		w.used.ticks++
		w.nodes[rest].Tick()
		w.collect(rest)
	case "propose":
		id, command, _ := strings.Cut(rest, " ")
		w.used.proposals++
		w.proposed = append(w.proposed, command)
		w.nodes[id].Propose([]byte(command))
		w.collect(id)
	case "crash":
		w.used.crashes++
		w.start(rest)
	case "forget":
		w.used.forgets++
		w.storage[rest] = &MemoryStorage{}
		w.start(rest)
	case "keep": // the network loses all but these
		w.net = slices.DeleteFunc(w.net, func(label string) bool {
			return !slices.ContainsFunc(strings.Split(rest, ", "), func(p string) bool { return strings.HasPrefix(label, p) })
		})
	case "deliver":
		m := w.msgs[rest]
		w.received[m.To]++
		w.nodes[m.To].Step(m)
		w.collect(m.To)
	default:
		panic("unknown action " + action)
	}
}

// key is everything that decides what the world can do next. What a node
// keeps for a part it no longer plays is left out: it is reset before it is used.
func (w *modelWorld) key() string {
	var b strings.Builder
	for _, id := range w.ids {
		n := w.nodes[id]
		fmt.Fprintf(&b, "%s role%d t%d v%q ldr%q ci%d ap%d el%d rx%d", id, n.role, n.state.Term, n.state.Vote, n.leader, n.commit, n.applied, n.elapsed, w.received[id])
		if n.role == Candidate || n.role == PreCandidate {
			fmt.Fprintf(&b, " votes%v", sortedKeys(n.votes))
		}
		if n.role == Leader {
			fmt.Fprintf(&b, " un%d act%v next%v match%v", n.unchecked, sortedKeys(n.active), sortedPairs(n.next), sortedPairs(n.match))
		}
		b.WriteString(" log")
		for _, e := range n.entries {
			fmt.Fprintf(&b, " %d@%d:%q", e.Index, e.Term, e.Command)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "net %q used %v committed %v proposed %v problem %q", w.net, w.used, w.committed, w.proposed, w.problem)
	return b.String()
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func sortedPairs(m map[string]uint64) []string {
	var out []string
	for k, v := range m {
		out = append(out, fmt.Sprintf("%s=%d", k, v))
	}
	slices.Sort(out)
	return out
}

// lifted is the limits with none in the way, for setting up a scenario.
func (w *modelWorld) lifted() limits {
	return limits{nodes: w.limits.nodes, tickers: w.ids, ticks: 99, proposals: 99, forgets: 99, receives: 99}
}

// system searches every order of what limits allows, after the steps.
func (l limits) system(steps ...string) *modelcheck.System[*modelWorld] {
	return &modelcheck.System[*modelWorld]{
		New:     func() *modelWorld { return newModelWorld(l) },
		Setup:   steps,
		Begin:   func(w *modelWorld) { w.limits = w.lifted() },
		End:     func(w *modelWorld) { w.limits, w.used, w.received = l, limits{}, map[string]int{} },
		Actions: (*modelWorld).actions,
		Do:      (*modelWorld).do,
		Key:     (*modelWorld).key,
		Workers: 4,
		Invariants: []modelcheck.Invariant[*modelWorld]{{Name: "figure 3", Check: func(w *modelWorld) error {
			if w.problem != "" {
				return errors.New(w.problem)
			}
			return nil
		}}},
	}
}

func committedWhere(f func(Entry) bool) modelcheck.Goal[*modelWorld] {
	return modelcheck.Goal[*modelWorld]{Reached: func(w *modelWorld) bool {
		for _, e := range w.committed {
			if f(e) {
				return true
			}
		}
		return false
	}}
}

var (
	leaderElected = modelcheck.Goal[*modelWorld]{Name: "a leader is elected", Reached: func(w *modelWorld) bool { return len(w.leaders) > 0 }}
	secondLeader  = modelcheck.Goal[*modelWorld]{Name: "a second node leads", Reached: func(w *modelWorld) bool {
		seen := map[string]bool{}
		for _, id := range w.leaders {
			seen[id] = true
		}
		return len(seen) >= 2
	}}
)

// check searches and fails the test unless the search finished, found nothing
// wrong, and reached every goal.
func check(t *testing.T, sys *modelcheck.System[*modelWorld], goals ...modelcheck.Goal[*modelWorld]) {
	t.Helper()
	sys.Goals = goals
	res := sys.Check()
	t.Log(res)
	if res.Violation != nil {
		t.Fatal(res.Violation)
	}
	if !res.Complete {
		t.Fatalf("the search was cut short: %v", res)
	}
	if len(res.Unreached) > 0 {
		t.Fatalf("a model that never gets there proves nothing: %v", res.Unreached)
	}
}

// elected is the setup in which n0 has won term 1 with n2's vote and n1 has
// heard nothing, and has put c1 in its log and in n2's. n2 has told n0, which
// has committed it. The other messages have been lost.
var elected = []string{"tick n0", "deliver PreVote n0>n2", "deliver PreVoteReply n2>n0", "deliver Vote n0>n2",
	"deliver VoteReply n2>n0", "propose n0 c1", "deliver Append n0>n2 t1 prev=0@0 commit=0 [1@1 \"\"] [2@1", "deliver AppendReply n2>n0 t1 match=2", "keep none"}

// Two nodes may each time out, with a third to vote for either, and messages
// arrive in any order, late, or again: each of the two is given three, and the
// third two.
func TestModelFromTheStart(t *testing.T) {
	l := limits{nodes: 3, tickers: []string{"n0", "n1"}, ticks: 2, receives: 3, quota: map[string]int{"n2": 2}}
	check(t, l.system(), leaderElected, secondLeader)
}

// n0 has committed c1 with n2. Now n1 and n2 may time out, and any messages
// arrive in any order. Whoever wins next, it must hold c1, and the logs of the
// three must never contradict one another.
func TestModelNextLeaderHasWhatWasCommitted(t *testing.T) {
	l := limits{nodes: 3, tickers: []string{"n1", "n2"}, ticks: 2, receives: 3, quota: map[string]int{"n0": 2}}
	check(t, l.system(elected...), secondLeader, committedWhere(func(e Entry) bool { return e.Term >= 2 }))
}

// Raft assumes that a vote outlives the node that gave it, and a log entry the
// node that stored it. If n2 comes back with an empty disk after voting for n0,
// n1 can win term 1 as well, with n2's vote. The checker must find how.
func TestForgettingAVoteBreaksElectionSafety(t *testing.T) {
	l := limits{nodes: 3, tickers: []string{"n1"}, ticks: 1, receives: 2}
	res := l.system(append(slices.Clone(elected), "forget n2")...).Check()
	if res.Violation == nil {
		t.Fatalf("a node that forgot its vote did no harm in %d states", res.States)
	}
	t.Log("\n" + res.Violation.String())
}

// Random schedules past what can be searched through: five nodes, ticks that
// bring several elections, proposals and crashes. A walk can only find a
// violation, never show there is none, so this adds to the searches above.
func TestModelRandomSchedulesKeepFigure3(t *testing.T) {
	l := limits{nodes: 5, tickers: []string{"n0", "n1", "n2", "n3", "n4"}, ticks: 30, proposals: 3, crashes: 3, receives: 1000}
	res := l.system().Walk(1, 400, 150)
	t.Log(res)
	if res.Violation != nil {
		t.Fatal(res.Violation)
	}
	if res.States < 10_000 {
		t.Fatalf("only %d states seen: the walks are not going anywhere", res.States)
	}
}
