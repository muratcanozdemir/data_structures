package objstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// Scrubbed says what a scrub did.
type Scrubbed struct {
	Checked  int // shards this node should hold
	Repaired int // of which were rebuilt
	Removed  int // files that belong to nothing, or to another node now
	Moved    int // shards taken from dead nodes, by the leader
	Changed  int // changes, by the leader, to who keeps the metadata
}

// catalog asks the leader what should exist. It goes through Raft, so the
// answer includes everything committed before the question.
func (s *Server) catalog(ctx context.Context) (Catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var ask []string
	if leader := s.leader(); leader == s.id {
		return s.list(ctx)
	} else if leader != "" {
		ask = []string{leader}
	} else {
		// Those last heard to keep the metadata, then everyone else: all of
		// them may have been replaced while this node was away.
		ask = s.keepers()
		rest := s.known()
		slices.SortStableFunc(rest, s.upFirst)
		for _, node := range rest {
			if !slices.Contains(ask, node) {
				ask = append(ask, node)
			}
		}
	}
	// A node that does not lead asks until it finds the one that does, giving
	// each a limited time: one may never answer.
	err := errors.New("no leader yet")
	for _, node := range ask {
		if node != s.id {
			var out Catalog
			one, cancel := context.WithTimeout(ctx, s.options.CallTimeout)
			err = s.call(one, node, "/shard/catalog", struct{}{}, &out)
			cancel()
			if err == nil {
				s.setKeepers(out.Keepers)
				return out, nil
			}
		}
	}
	return Catalog{}, err
}

// list is the catalog, as the leader gives it.
func (s *Server) list(ctx context.Context) (Catalog, error) {
	out, err := s.execute(ctx, command{Op: opList})
	if err != nil {
		return Catalog{}, err
	}
	out.Catalog.Keepers = s.host.Members(metadata).Voters
	s.setKeepers(out.Catalog.Keepers)
	return out.Catalog, nil
}

// ANCHOR: scrub

// Scrub checks this node's disk against the catalog: it removes what belongs to
// nothing, and rebuilds each shard that is missing or damaged. An error means
// that something could not be repaired this time. Close cuts a scrub short.
func (s *Server) Scrub(ctx context.Context) (_ Scrubbed, err error) {
	ctx, end := scrubs.Trace(ctx)
	defer end(&err)
	var out Scrubbed
	select {
	case s.scrubbing <- struct{}{}:
		defer func() { <-s.scrubbing }()
	case <-ctx.Done():
		return out, ctx.Err()
	case <-s.done.Done():
		return out, errClosing
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.done, cancel)()
	// The files are listed first. One written after the catalog was made
	// could belong to a version the catalog has not heard of.
	files, err := s.disk.list()
	if err != nil {
		return out, err
	}
	catalog, err := s.catalog(ctx)
	if err != nil {
		return out, err
	}
	live := map[string]Manifest{}
	for _, m := range catalog.Objects {
		live[m.Version] = m
	}
	var failed []error
	for _, id := range files {
		m, isLive := live[id.Version]
		if _, pending := catalog.Pending[id.Version]; pending {
			continue
		}
		// A shard that has been given to another node stays until that node
		// is seen to have it.
		if isLive && id.Index < len(m.Nodes) && (m.Nodes[id.Index] == s.id || !s.holds(ctx, m, id)) {
			continue
		}
		failed = append(failed, s.disk.remove(id))
		out.Removed++
	}
	for _, m := range catalog.Objects {
		for i, node := range m.Nodes {
			if node != s.id {
				continue
			}
			out.Checked++
			id := shardID{m.Version, i}
			if data, err := s.disk.read(id); err == nil && sha256.Sum256(data) == m.Shards[i] {
				continue
			}
			if err := s.rebuild(ctx, m, id); err != nil {
				failed = append(failed, fmt.Errorf("%q: %w", m.Name, err))
				continue
			}
			out.Repaired++
		}
	}
	s.abandon(ctx, catalog.Pending)
	if s.leader() == s.id {
		moved, err := s.relocate(ctx, catalog.Objects)
		out.Moved, failed = moved, append(failed, err)
		changed, err := s.replaceVoters(ctx)
		out.Changed, failed = changed, append(failed, err)
	}
	return out, errors.Join(failed...)
}

// holds reports whether the node a shard belongs to has a good copy of it.
func (s *Server) holds(ctx context.Context, m Manifest, id shardID) bool {
	data, err := s.fetch(ctx, m.Nodes[id.Index], id)
	return err == nil && sha256.Sum256(data) == m.Shards[id.Index]
}

// ANCHOR_END: scrub

// ANCHOR: relocate

// relocate gives each shard of a dead node to a live one, which rebuilds it at
// its next scrub. Only the list changes here.
//
// A shard is moved only after enough of the others have been read to rebuild
// it. That matters when many nodes look dead at once: moving their shards to
// nodes that could not rebuild them would forget where the only copies are.
func (s *Server) relocate(ctx context.Context, objects []Manifest) (moved int, err error) {
	var failed []error
	for _, m := range objects {
		i := slices.IndexFunc(m.Nodes, s.dead)
		if i < 0 {
			continue
		}
		order := s.preference(m.Version)
		to := slices.IndexFunc(order, func(node string) bool {
			return s.alive(node) && !slices.Contains(m.Nodes, node)
		})
		if to < 0 {
			continue // nowhere to put it
		}
		if _, err := s.gather(ctx, m, i); err != nil {
			failed = append(failed, fmt.Errorf("%q cannot be moved: %w", m.Name, err))
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		out, err := s.execute(ctx, command{Op: opMove, Name: m.Name, Version: m.Version,
			Index: i, From: m.Nodes[i], To: order[to]})
		cancel()
		if err != nil {
			return moved, errors.Join(append(failed, err)...)
		}
		if out.OK {
			moved++
		}
	}
	return moved, errors.Join(failed...)
}

// ANCHOR_END: relocate

// rebuild reads enough of the other shards to work one out again.
func (s *Server) rebuild(ctx context.Context, m Manifest, id shardID) (err error) {
	ctx, end := rebuilds.Within(ctx)
	defer end(&err)
	shards, err := s.gather(ctx, m, id.Index)
	if err != nil {
		return err
	}
	if err := s.code.Reconstruct(shards); err != nil {
		return err
	}
	if sha256.Sum256(shards[id.Index]) != m.Shards[id.Index] {
		return errors.New("the rebuilt shard does not match its hash")
	}
	return s.disk.write(id, shards[id.Index])
}

// abandon aborts writes that have been pending through two scrubs, whose
// coordinators are taken to have died. Only the leader does, and if it is wrong
// the write fails cleanly.
func (s *Server) abandon(ctx context.Context, pending map[string]string) {
	if s.leader() != s.id {
		clear(s.stale)
		return
	}
	seen := map[string]int{}
	// In order, so that the same scrub always writes the same log.
	for _, version := range slices.Sorted(maps.Keys(pending)) {
		if seen[version] = s.stale[version] + 1; seen[version] > 2 {
			ctx, cancel := context.WithTimeout(ctx, requestTimeout)
			s.execute(ctx, command{Op: opAbort, Version: version})
			cancel()
		}
	}
	s.stale = seen
}
