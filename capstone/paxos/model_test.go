package paxos

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/modelcheck"
)

// The tests here run the real Node, not a model of it, through every order in
// which a few campaigns, proposals, ticks, crashes and message deliveries could
// happen, and check after each action that no two nodes were told different
// values for one slot.

// limits bounds how much happens in a run. The state space grows quickly with
// each, so they are small: the usual bugs in Paxos need two ballots, a crash
// and a few messages, not a large cluster.
type limits struct {
	nodes       int
	campaigns   int // calls to Campaign, by any node
	proposals   int // calls to Propose, by any leader
	ticks       int
	crashes     int            // a node forgets everything but what it wrote to disk
	campaigners []string       // those who may campaign: the rest only vote
	forgets     int            // a node loses its disk too, which Paxos does not allow
	receives    int            // messages each node is given, repeats included
	quota       map[string]int // receives for particular nodes, instead
}

type modelWorld struct {
	limits
	ids   []string
	disks map[string]*disk.Mem
	nodes map[string]*Node
	// net is every message ever sent, by label and sorted. None is removed once
	// delivered, so each may arrive late, again, or never, in any order.
	net  []string
	msgs map[string]Message
	// What the nodes have been told so far.
	decided  map[uint64]decision
	proposed []string
	led      map[Ballot]bool // the ballots that have been led
	problem  string          // the first thing seen to go wrong
	used     limits
	received map[string]int
}

type decision struct {
	value  string
	ballot Ballot
}

func newModelWorld(l limits) *modelWorld {
	w := &modelWorld{limits: l, disks: map[string]*disk.Mem{}, nodes: map[string]*Node{}, msgs: map[string]Message{}, decided: map[uint64]decision{}, received: map[string]int{}, led: map[Ballot]bool{}}
	for i := range l.nodes {
		w.ids = append(w.ids, fmt.Sprintf("n%d", i))
	}
	for _, id := range w.ids {
		w.disks[id] = newDisk()
		w.start(id)
	}
	return w
}

func newDisk() *disk.Mem {
	d := disk.NewMem()
	if err := d.MkdirAll("/node"); err != nil {
		panic(err)
	}
	return d
}

// start recovers a node from its disk.
func (w *modelWorld) start(id string) {
	peers := slices.DeleteFunc(slices.Clone(w.ids), func(o string) bool { return o == id })
	n, err := OpenOn(w.disks[id], id, peers, "/node/"+id+".log")
	if err != nil {
		panic(err)
	}
	w.nodes[id] = n
	w.collect(id)
}

// collect takes what a node wants to send and what it has decided.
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
	if n.IsLeader() {
		w.led[n.ballot] = true
	}
	_, entries := n.Chosen()
	for _, e := range entries {
		v := string(e.Value)
		if old, ok := w.decided[e.Slot]; ok && old.value != v && w.problem == "" {
			w.problem = fmt.Sprintf("slot %d: %s was told %q, but another node was told %q", e.Slot, id, v, old.value)
		} else if !ok {
			w.decided[e.Slot] = decision{v, n.slots[e.Slot].Ballot}
		}
		if v != "" && !slices.Contains(w.proposed, v) && w.problem == "" {
			w.problem = fmt.Sprintf("slot %d: %s was told %q, which nobody proposed", e.Slot, id, v)
		}
	}
}

var names = map[MessageType]string{Prepare: "Prepare", Promise: "Promise", Accept: "Accept", Accepted: "Accepted",
	Heartbeat: "Heartbeat", Fetch: "Fetch", Learn: "Learn"}

// describe names a message so that equal messages have equal names.
func describe(m Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s>%s b%d.%s", names[m.Type], m.From, m.To, m.Ballot.Round, m.Ballot.Node)
	if m.Slot != 0 {
		fmt.Fprintf(&b, " s%d", m.Slot)
	}
	if m.Value != nil {
		fmt.Fprintf(&b, " v%q", m.Value)
	}
	if m.Reject {
		b.WriteString(" rejected")
	}
	for _, e := range sortedEntries(m.Entries) {
		fmt.Fprintf(&b, " [s%d b%d.%s %q chosen=%t]", e.Slot, e.Ballot.Round, e.Ballot.Node, e.Value, e.Chosen)
	}
	return b.String()
}

func (w *modelWorld) actions() []string {
	var out []string
	for _, id := range w.ids {
		if w.used.campaigns < w.campaigns && slices.Contains(w.campaigners, id) {
			out = append(out, "campaign "+id)
		}
		if w.used.proposals < w.proposals && w.nodes[id].IsLeader() {
			out = append(out, fmt.Sprintf("propose %s v%d", id, len(w.proposed)+1))
		}
		if w.used.ticks < w.ticks {
			out = append(out, "tick "+id)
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
	case "campaign":
		w.used.campaigns++
		w.nodes[rest].Campaign()
		w.collect(rest)
	case "propose":
		id, value, _ := strings.Cut(rest, " ")
		w.used.proposals++
		w.proposed = append(w.proposed, value)
		w.nodes[id].Propose([]byte(value))
		w.collect(id)
	case "tick":
		w.used.ticks++
		w.nodes[rest].Tick()
		w.collect(rest)
	case "crash":
		w.used.crashes++
		w.nodes[rest].Close()
		w.start(rest)
	case "forget":
		w.used.forgets++
		w.nodes[rest].Close()
		w.disks[rest] = newDisk()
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
		fmt.Fprintf(&b, "%s role%d b%v pr%v ch%d ap%d rx%d;", id, n.role, n.ballot, n.promised, n.chosen, n.applied, w.received[id])
		for _, slot := range slices.Sorted(mapKeys(n.slots)) {
			fmt.Fprintf(&b, " s%d=%v", slot, n.slots[slot])
		}
		if n.role == candidate {
			for _, from := range slices.Sorted(mapKeys(n.promises)) {
				fmt.Fprintf(&b, " p%s=%v", from, sortedEntries(n.promises[from]))
			}
		}
		if n.role == leader {
			fmt.Fprintf(&b, " nx%d el%d", n.next, n.elapsed)
			for _, slot := range slices.Sorted(mapKeys(n.acks)) {
				fmt.Fprintf(&b, " a%d=%v", slot, slices.Sorted(mapKeys(n.acks[slot])))
			}
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "net %q used %v decided %v proposed %v led %v problem %q", w.net, w.used, w.decided, w.proposed, w.led, w.problem)
	return b.String()
}

func mapKeys[K ~string | ~uint64, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func sortedEntries(es []Entry) []Entry {
	return slices.SortedFunc(slices.Values(es), func(a, b Entry) int { return int(a.Slot) - int(b.Slot) })
}

// lifted is the limits with none in the way, for setting up a scenario.
func (w *modelWorld) lifted() limits {
	return limits{nodes: w.limits.nodes, campaigners: w.ids, campaigns: 99, proposals: 99, ticks: 99, forgets: 99, receives: 99}
}

// system searches every order of what limits allows, after the setup.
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
		Invariants: []modelcheck.Invariant[*modelWorld]{{Name: "agreement and validity", Check: func(w *modelWorld) error {
			if w.problem != "" {
				return errors.New(w.problem)
			}
			return nil
		}}},
	}
}

func chosen(f func(uint64, decision) bool) func(*modelWorld) bool {
	return func(w *modelWorld) bool {
		for slot, d := range w.decided {
			if f(slot, d) {
				return true
			}
		}
		return false
	}
}

var (
	twoLeaders = modelcheck.Goal[*modelWorld]{Name: "two ballots have led", Reached: func(w *modelWorld) bool { return len(w.led) >= 2 }}
	// The second leader, n1, has a ballot of its own, which is not n0's.
	recovered = modelcheck.Goal[*modelWorld]{Name: "n1 chooses the value n0 may have", Reached: chosen(func(_ uint64, d decision) bool {
		return d.value == "v1" && d.ballot.Node == "n1"
	})}
)

// ANCHOR: scenario

// leads is the setup in which n0 has been elected by itself and n2, has put v1
// in slot 2 and has had both slots accepted by n2, but nothing more has been
// heard from anyone. n2's replies are still on their way, and every other
// message has been lost, n1 having heard nothing. v1 may or may not have been
// chosen already.
var leads = []string{"campaign n0", "deliver Prepare n0>n2", "deliver Promise n2>n0", "propose n0 v1",
	"deliver Accept n0>n2 b1.n0 s1", "deliver Accept n0>n2 b1.n0 s2", "keep Accepted n2>n0"}

// ANCHOR_END: scenario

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

// Two nodes may each campaign, with a third to vote for either. Messages arrive in any order, late, or again; each node is given
// only two.
func TestModelFromTheStart(t *testing.T) {
	check(t, limits{nodes: 3, campaigners: []string{"n0", "n1"}, campaigns: 2, receives: 2}.system(), twoLeaders)
}

// A second node campaigns while the first may or may not have had its value
// chosen. Whatever the order in which the messages arrive, the second leader
// must go on with v1, or the first would have been told something else.
func TestModelNewLeaderKeepsWhatMayBeChosen(t *testing.T) {
	l := limits{nodes: 3, campaigners: []string{"n1"}, campaigns: 1, receives: 3, quota: map[string]int{"n0": 2}}
	check(t, l.system(leads...), recovered)
}

// ANCHOR: forget

// Paxos assumes that what a node promised outlives it. Once n0 has been told
// that v1 is chosen, n2 comes back with an empty disk, and n1 wins with n2's
// vote and no memory of v1. The checker must find how n1 can then choose
// another value for the slot.
func TestForgettingAPromiseBreaksAgreement(t *testing.T) {
	l := limits{nodes: 3, campaigners: []string{"n1"}, campaigns: 1, proposals: 1, receives: 2}
	steps := append(slices.Clone(leads), "deliver Accepted n2>n0 b1.n0 s1", "deliver Accepted n2>n0 b1.n0 s2",
		"forget n2", "campaign n1", "deliver Prepare n1>n2", "deliver Promise n2>n1")
	res := l.system(steps...).Check()
	if res.Violation == nil {
		t.Fatalf("a node that forgot its promise did no harm in %d states", res.States)
	}
	t.Log("\n" + res.Violation.String())
}

// ANCHOR_END: forget

// Random schedules past what can be searched through: five nodes, three
// leaders in turn, crashes, ticks and heartbeats. A walk can only find a
// violation, never show there is none, so this adds to the searches above.
func TestModelRandomSchedulesNeverDisagree(t *testing.T) {
	ids := []string{"n0", "n1", "n2", "n3", "n4"}
	l := limits{nodes: 5, campaigners: ids, campaigns: 4, proposals: 3, ticks: 8, crashes: 3, receives: 1000}
	res := l.system().Walk(1, 400, 120)
	t.Log(res)
	if res.Violation != nil {
		t.Fatal(res.Violation)
	}
	if res.States < 10_000 {
		t.Fatalf("only %d states seen: the walks are not going anywhere", res.States)
	}
}
