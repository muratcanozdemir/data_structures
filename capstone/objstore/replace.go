package objstore

import (
	"context"
	"errors"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
)

// ANCHOR: next

// nextChange is the next step, if any, towards replacing a voter that is gone.
// It depends only on who is in the group and who is running, so that a new
// leader takes over where the last one stopped.
//
// The spare is added first, and the dead voter removed last: until a spare has
// shown that it can hold the log, nothing is given up. size is how many voters
// the config lists.
func nextChange(m raft.Membership, size int, gone func(string) bool, spare string) (raft.Change, bool) {
	lost := slices.IndexFunc(m.Voters, gone)
	switch {
	case len(m.Learners) > 0 && gone(m.Learners[0]):
		return raft.Change{Type: raft.Remove, ID: m.Learners[0]}, true
	case lost < 0: // all is well, and a learner is someone else's business
	case len(m.Voters) > size:
		return raft.Change{Type: raft.Remove, ID: m.Voters[lost]}, true
	case len(m.Learners) > 0:
		return raft.Change{Type: raft.Promote, ID: m.Learners[0]}, true
	case spare != "":
		return raft.Change{Type: raft.AddLearner, ID: spare}, true
	}
	return raft.Change{}, false
}

// ANCHOR_END: next

// ANCHOR: replace

// replaceVoters takes a step towards replacing a node that has been silent for
// too long to be waited for. Only the leader can, and it can commit only while
// a majority answers it, so a node cut off from the others changes nothing.
func (s *Server) replaceVoters(ctx context.Context) (changed int, err error) {
	if s.options.ReplaceAfter < 0 || s.closing() != nil {
		return 0, nil
	}
	m := s.host.Members(metadata)
	// A spare must be running now. One named in the config is never chosen: if
	// it lost its disk, it believes it still has its old vote.
	spare := ""
	for _, node := range s.preference("00") {
		if _, first := s.config.Nodes[node]; !first && s.alive(node) && !m.Contains(node) {
			spare = node
			break
		}
	}
	gone := func(node string) bool { return s.silentFor(node, s.options.ReplaceAfter) }
	change, ok := nextChange(m, len(s.config.Nodes), gone, spare)
	if !ok {
		return 0, nil
	}
	// A learner that is down is never promoted: the scrub has just committed an
	// entry, so Raft finds that it has not caught up.
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	switch err := s.host.Change(ctx, metadata, change); {
	case err == nil:
		return 1, nil
	case errors.Is(err, raft.ErrCatchingUp), errors.Is(err, raft.ErrChangePending),
		errors.Is(err, raft.ErrNotReady), errors.Is(err, raft.ErrBadChange), errors.Is(err, group.ErrNotLeader):
		return 0, nil // at a later scrub, by whoever leads then
	default:
		return 0, err
	}
}

// ANCHOR_END: replace
