package objstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
)

// Scrubbed says what a scrub did.
type Scrubbed struct {
	Checked  int // shards this node should hold
	Repaired int // of which were rebuilt
	Removed  int // files that belong to nothing
}

// catalog asks the leader what should exist. It goes through Raft, so the
// answer includes everything committed before the question.
func (s *Server) catalog(ctx context.Context) (Catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	switch leader := s.host.Leader(metadata); leader {
	case s.id:
		out, err := s.execute(ctx, command{Op: opList})
		return out.Catalog, err
	case "":
		return Catalog{}, errors.New("no leader yet")
	default:
		var out Catalog
		err := s.call(ctx, leader, "/shard/catalog", struct{}{}, &out)
		return out, err
	}
}

// ANCHOR: scrub

// Scrub checks this node's disk against the catalog: it removes what belongs to
// nothing, and rebuilds each shard that is missing or damaged. An error means
// that something could not be repaired this time.
func (s *Server) Scrub(ctx context.Context) (Scrubbed, error) {
	var out Scrubbed
	select {
	case s.scrubbing <- struct{}{}:
		defer func() { <-s.scrubbing }()
	case <-ctx.Done():
		return out, ctx.Err()
	}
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
	wanted := map[string]bool{}
	for version := range catalog.Pending {
		wanted[version] = true
	}
	for _, m := range catalog.Objects {
		wanted[m.Version] = true
	}
	var failed []error
	for _, id := range files {
		if !wanted[id.Version] {
			failed = append(failed, s.disk.remove(id))
			out.Removed++
		}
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
	return out, errors.Join(failed...)
}

// rebuild reads enough of the other shards to work one out again.
func (s *Server) rebuild(ctx context.Context, m Manifest, id shardID) error {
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
	if s.host.Leader(metadata) != s.id {
		clear(s.stale)
		return
	}
	seen := map[string]int{}
	for version := range pending {
		if seen[version] = s.stale[version] + 1; seen[version] > 2 {
			ctx, cancel := context.WithTimeout(ctx, requestTimeout)
			s.execute(ctx, command{Op: opAbort, Version: version})
			cancel()
		}
	}
	s.stale = seen
}

// ANCHOR_END: scrub
