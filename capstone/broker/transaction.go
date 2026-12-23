package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
)

// A transaction moves a consumer group past what it has read and sends what
// came of it, both or neither. The coordinator's group records them in one log
// entry, with the messages in an outbox, and its leader then passes them on to
// their partitions, numbered so that passing one on twice stores it once.

const (
	maxOutbox   = 10_000 // messages waiting to be passed on
	maxOutgoing = 500    // messages in one transaction
	relayBatch  = 100
	relayed     = reserved + "tx" // the producer the messages passed on come from
)

// Outgoing is a message sent as part of a transaction.
type Outgoing struct {
	Topic   string            `json:"topic"`
	Key     string            `json:"key"`
	Value   string            `json:"value"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Transaction is what a client sends to commit. Group, Topic, Member and
// Generation are those of a consumer, and Offsets how far it has got in the
// partitions it read. A transaction that reads nothing leaves them empty, and
// names a Producer and a Seq that rises, so that a retry is not done twice.
type Transaction struct {
	Group      string         `json:"group,omitempty"`
	Topic      string         `json:"topic,omitempty"`
	Member     string         `json:"member,omitempty"`
	Generation uint64         `json:"generation,omitempty"`
	Offsets    map[int]uint64 `json:"offsets,omitempty"`
	Producer   string         `json:"producer,omitempty"`
	Seq        uint64         `json:"seq,omitempty"`
	Messages   []Outgoing     `json:"messages,omitempty"`
}

// Committed is the answer to a transaction. Duplicate means that it had been
// committed before, and nothing was done now.
type Committed struct {
	Duplicate bool `json:"duplicate"`
}

type queued struct {
	Number  uint64
	Message Outgoing
}

type transactionResult struct {
	Committed
	refused string // why, if it was
	full    bool
}

// ANCHOR: transact

// transact applies a transaction in the coordinator.
func (m *coordinator) transact(t Transaction, g *consumerGroup, partitions int) transactionResult {
	if g != nil {
		if t.Generation != g.Generation {
			return transactionResult{refused: "the group has changed, join again"}
		}
		// Offsets that have all been reached are a commit sent again. The group
		// cannot have changed since, so it was this member that committed them.
		mine, done := assigned(g, t.Member, partitions), 0
		for partition, offset := range t.Offsets {
			if !slices.Contains(mine, partition) {
				return transactionResult{refused: "not this member's partition"}
			}
			if at, ok := g.Offsets[partition]; ok && offset <= at {
				done++
			}
		}
		switch {
		case done == len(t.Offsets):
			return transactionResult{Committed: Committed{Duplicate: true}}
		case done > 0:
			return transactionResult{refused: "part of this was committed before"}
		}
	} else if last, ok := m.state.Senders[t.Producer]; ok && t.Seq <= last {
		return transactionResult{Committed: Committed{Duplicate: true}}
	}
	if len(m.state.Outbox)+len(t.Messages) > maxOutbox {
		return transactionResult{full: true}
	}
	if g != nil {
		for partition, offset := range t.Offsets {
			g.Offsets[partition] = offset
		}
	} else {
		if m.state.Senders == nil {
			m.state.Senders = map[string]uint64{}
		}
		m.state.Senders[t.Producer] = t.Seq
	}
	for _, message := range t.Messages {
		m.state.Queued++
		m.state.Outbox = append(m.state.Outbox, queued{m.state.Queued, message})
	}
	return transactionResult{}
}

// ANCHOR_END: transact

func (s *Server) transaction(w http.ResponseWriter, r *http.Request) {
	if !s.leads(w, r, meta) {
		return
	}
	var t Transaction
	if !readBody(w, r, &t) {
		return
	}
	if err := s.checkTransaction(t); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	command := groupCommand{Op: "transact", Transaction: &t}
	if t.Group != "" {
		command.Group, command.Member = t.Group+"/"+t.Topic, t.Member
		command.Partitions = s.config.Topics[t.Topic]
		s.host.Read(meta, func(m group.Machine) { command.Lapsed = m.(*coordinator).lapsed(command.Group) })
	}
	result, ok := s.execute(w, r, meta, command)
	if !ok {
		return
	}
	done := result.(transactionResult)
	switch {
	case done.full:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many messages are waiting to be passed on", http.StatusServiceUnavailable)
	case done.refused != "":
		http.Error(w, done.refused, http.StatusConflict)
	default:
		json.NewEncoder(w).Encode(done.Committed)
		select {
		case s.kick <- struct{}{}:
		default:
		}
	}
}

func (s *Server) checkTransaction(t Transaction) error {
	switch {
	case t.Group != "" && (s.config.Topics[t.Topic] == 0 || t.Member == "" || len(t.Offsets) == 0):
		return errors.New("a consumer's transaction needs a topic, a member and offsets")
	case t.Group == "" && (t.Producer == "" || t.Seq == 0 || len(t.Offsets) > 0):
		return errors.New("a transaction that reads nothing needs a producer and a seq, and has no offsets")
	case len(t.Messages) > maxOutgoing:
		return fmt.Errorf("at most %d messages in a transaction", maxOutgoing)
	}
	for _, m := range t.Messages {
		if s.config.Topics[m.Topic] == 0 {
			return fmt.Errorf("no such topic %q", m.Topic)
		}
		if err := errors.Join(checkExtras(m.Headers, 0), s.checkFormat(m.Topic, m.Headers)); err != nil {
			return err
		}
	}
	return nil
}

// relay passes on what is in the outbox while this node leads the coordinator,
// until the server closes.
func (s *Server) relay(ctx context.Context, every time.Duration) {
	defer s.workers.Done()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	said := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.kick:
		}
		err := s.drain(ctx)
		switch {
		case err == nil || errors.Is(err, group.ErrNotLeader):
			said = ""
		case ctx.Err() == nil && err.Error() != said:
			said = err.Error()
			log.Print("broker: passing on: ", err)
		}
	}
}

// drain passes on the outbox, in order: the partitions count on the numbers
// rising.
func (s *Server) drain(ctx context.Context) error {
	for {
		if s.host.Leader(meta) != s.id {
			return nil
		}
		var waiting []queued
		s.host.Read(meta, func(m group.Machine) {
			all := m.(*coordinator).state.Outbox
			waiting = slices.Clone(all[:min(len(all), relayBatch)])
		})
		if len(waiting) == 0 {
			return nil
		}
		// What another leader passed on may not be marked off here yet, or the
		// next leader may not see this one's mark: the numbers settle both.
		stored := uint64(0)
		var failure error
		for _, q := range waiting {
			err := Forward(ctx, s.client, s.config.Nodes[s.id], q.Message.Topic,
				Forwarded{relayed, q.Number, q.Message.Key, q.Message.Value, q.Message.Headers})
			if errors.Is(err, errRefused) {
				log.Printf("broker: dropping message %s of a transaction: %v", strconv.FormatUint(q.Number, 10), err)
			} else if err != nil {
				failure = err
				break
			}
			stored = q.Number
		}
		if stored > 0 {
			ctx, cancel := context.WithTimeout(ctx, requestTimeout)
			err := s.command(ctx, meta, groupCommand{Op: "relayed", Relayed: stored})
			cancel()
			if err != nil {
				return errors.Join(failure, err)
			}
		}
		if failure != nil {
			return failure
		}
	}
}
