package raft

import (
	"errors"
	"slices"
)

// Membership says who is in a group. Voters elect leaders and make up the
// quorum that commits. Learners only receive the log, so that a new member can
// catch up before anything depends on it. Both lists are sorted.
type Membership struct {
	Voters, Learners []string
}

// Voter reports whether id has a vote.
func (m Membership) Voter(id string) bool { return slices.Contains(m.Voters, id) }

// Contains reports whether id is a voter or a learner.
func (m Membership) Contains(id string) bool { return m.Voter(id) || slices.Contains(m.Learners, id) }

// ChangeType says what a Change does.
type ChangeType uint8

const (
	AddLearner ChangeType = iota + 1
	Promote               // a learner becomes a voter
	Remove                // a voter or a learner
)

// Change alters the membership by one server.
type Change struct {
	Type ChangeType
	ID   string
}

// Why a change was refused.
var (
	ErrNotLeader     = errors.New("not the leader")
	ErrChangePending = errors.New("an earlier change is not committed yet")
	ErrNotReady      = errors.New("the new leader has not committed anything yet")
	ErrCatchingUp    = errors.New("the learner is still catching up")
	ErrBadChange     = errors.New("that change makes no sense")
)

// ANCHOR: change

// ProposeChange appends the membership that results from change. Like a
// command, it is only done once the entry at this index and term commits.
//
// Changing one voter at a time means that any majority of the old voters and
// any majority of the new ones share a server, so the two can never decide
// differently. That argument needs both conditions checked first.
func (n *Node) ProposeChange(change Change) (index, term uint64, err error) {
	switch {
	case n.role != Leader || n.failed:
		return 0, 0, ErrNotLeader
	case n.membersAt > n.commit:
		// Two uncommitted changes could differ by two voters.
		return 0, 0, ErrChangePending
	case !n.committedInTerm():
		// An earlier leader's change may still be in other logs. Committing
		// something of this term first rules out that it ever takes effect.
		return 0, 0, ErrNotReady
	}
	next, err := n.members.apply(change)
	if err != nil {
		return 0, 0, err
	}
	if change.Type == Promote && n.match[change.ID] < n.commit {
		return 0, 0, ErrCatchingUp
	}
	if change.Type == Remove && change.ID != n.config.ID {
		// Nothing more will be sent to it, so this once tell it that it is out.
		// If the message is lost, pre-vote stops it disturbing the others.
		defer n.farewell(change.ID, n.LastIndex()+1, n.next[change.ID])
	}
	n.appendEntry(Entry{Members: &next})
	return n.LastIndex(), n.state.Term, nil
}

// ANCHOR_END: change

func (m Membership) apply(change Change) (Membership, error) {
	without := func(list []string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(id string) bool { return id == change.ID })
	}
	with := func(list []string) []string {
		list = append(slices.Clone(list), change.ID)
		slices.Sort(list)
		return list
	}
	switch {
	case change.ID == "":
	case change.Type == AddLearner && !m.Contains(change.ID):
		return Membership{m.Voters, with(m.Learners)}, nil
	case change.Type == Promote && slices.Contains(m.Learners, change.ID):
		return Membership{with(m.Voters), without(m.Learners)}, nil
	case change.Type == Remove && m.Contains(change.ID):
		if next := (Membership{without(m.Voters), without(m.Learners)}); len(next.Voters) > 0 {
			return next, nil
		}
	}
	return m, ErrBadChange
}

// farewell sends a removed server the entry that removes it, and those before
// it that it may not have.
func (n *Node) farewell(id string, index, next uint64) {
	if next <= n.snapshot.Index || next > index || index > n.LastIndex() {
		return
	}
	prevTerm, _ := n.termAt(next - 1)
	entries := n.entries[next-1-n.snapshot.Index : index-n.snapshot.Index]
	if len(batch(entries)) == len(entries) {
		n.send(Message{Type: AppendRequest, To: id, Index: next - 1, LogTerm: prevTerm,
			Entries: slices.Clone(entries), Commit: n.commit})
	}
}

// Members returns the membership this node is acting on: the newest in its log,
// committed or not.
func (n *Node) Members() Membership {
	return Membership{slices.Clone(n.members.Voters), slices.Clone(n.members.Learners)}
}

// membersUpTo finds the membership in force at index, and where it was set.
func (n *Node) membersUpTo(index uint64) (Membership, uint64) {
	for i := int(index - n.snapshot.Index); i > 0; i-- {
		if m := n.entries[i-1].Members; m != nil {
			return *m, n.entries[i-1].Index
		}
	}
	// A snapshot from before membership could change records none.
	if len(n.snapshot.Members.Voters) > 0 {
		return n.snapshot.Members, n.snapshot.Index
	}
	return n.initial, 0
}

// reconfigure adopts whatever membership the log now ends with. It must run
// after every change to the log, including one that removes entries.
func (n *Node) reconfigure() {
	n.members, n.membersAt = n.membersUpTo(n.LastIndex())
	if n.role != Leader {
		return
	}
	for _, id := range n.peers() {
		if _, ok := n.next[id]; !ok {
			n.next[id], n.match[id] = n.LastIndex()+1, 0
		}
	}
	for id := range n.next {
		if !n.members.Contains(id) {
			delete(n.next, id)
			delete(n.match, id)
			delete(n.inFlight, id)
		}
	}
}

// mayCampaign reports whether this node should try to lead. That includes a
// voter whose removal is not committed: it may hold entries that the others
// lack, so that none of them can win without its vote, and it cannot vote for a
// shorter log. It leads without counting itself, commits, and steps down.
func (n *Node) mayCampaign() bool {
	if n.members.Voter(n.config.ID) {
		return true
	}
	if n.membersAt <= n.commit || n.membersAt <= n.snapshot.Index {
		return false
	}
	before, _ := n.membersUpTo(n.membersAt - 1)
	return before.Voter(n.config.ID)
}

// peers is everyone a leader sends the log to.
func (n *Node) peers() []string {
	all := slices.Concat(n.members.Voters, n.members.Learners)
	return slices.DeleteFunc(all, func(id string) bool { return id == n.config.ID })
}

// quorum reports whether a majority of voters satisfy has.
func (n *Node) quorum(has func(id string) bool) bool {
	count := 0
	for _, id := range n.members.Voters {
		if has(id) {
			count++
		}
	}
	return count > len(n.members.Voters)/2
}

func (n *Node) committedInTerm() bool {
	term, _ := n.termAt(n.commit)
	return term == n.state.Term
}
