package broker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"strconv"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
)

// The headers a message gets when it is moved to a channel for messages that
// failed. They do not count against a message's limit on headers, so that one
// that is full can still be moved.
const (
	ReasonHeader = "x-reason" // why it was moved
	OriginHeader = "x-origin" // where it was: topic/partition/offset

	maxMoveHeader = 256
	sweepBatch    = 100 // messages moved from a partition at a time
)

// Expired is the reason given for a message whose time to live ran out.
const Expired = "expired"

// ANCHOR: sweep

// sweep is the command by which a partition's leader moves expired messages to
// the dead letter topic. It takes two steps, so that a leader lost between them
// leaves the next one knowing what remains: Bury puts copies aside, numbered,
// and Buried says they have arrived.
type sweep struct {
	Bury   []uint64 // offsets of messages that have expired
	Buried uint64   // the dead letters up to this number are stored
}

// deadLetter is a copy of an expired message on its way to the dead letter
// topic. The copy outlives the original, which retention may trim.
type deadLetter struct {
	Number  uint64
	Message Message
}

// ANCHOR_END: sweep

func (p *partition) sweep(c sweep, now int64) {
	for _, offset := range c.Bury {
		if offset < p.state.Base || offset-p.state.Base >= uint64(len(p.state.Messages)) || p.state.Buried[offset] {
			continue
		}
		m := p.state.Messages[offset-p.state.Base]
		if !m.Expired(time.UnixMilli(now)) {
			continue
		}
		if p.state.Buried == nil {
			p.state.Buried = map[uint64]bool{}
		}
		p.state.Buried[offset] = true
		p.state.Dead++
		p.state.Dying = append(p.state.Dying, deadLetter{p.state.Dead, m})
	}
	for len(p.state.Dying) > 0 && p.state.Dying[0].Number <= c.Buried {
		p.state.Dying = p.state.Dying[1:]
	}
}

// unburied returns the dead letters still to be stored, and if there are none,
// the offsets of expired messages to bury next.
func (p *partition) unburied(now time.Time) (dying []deadLetter, expired []uint64) {
	if len(p.state.Dying) > 0 {
		return append(dying, p.state.Dying...), nil
	}
	for _, m := range p.state.Messages {
		if len(expired) == sweepBatch {
			break
		}
		if m.Expired(now) && !p.state.Buried[m.Offset] {
			expired = append(expired, m.Offset)
		}
	}
	return nil, expired
}

// sweeper moves expired messages from the partitions this node leads, until the
// server closes.
func (s *Server) sweeper(ctx context.Context, every time.Duration) {
	defer s.workers.Done()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	said := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		err := s.sweep(ctx)
		switch {
		case err == nil:
			said = ""
		case ctx.Err() == nil && err.Error() != said:
			said = err.Error()
			log.Print(err)
		}
	}
}

func (s *Server) sweep(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var failed []error
	for _, topic := range s.topics {
		// The dead letters of the dead letter topic would have nowhere to go.
		if topic == s.config.DeadLetter {
			continue
		}
		for p := range s.config.Topics[topic] {
			name := partitionName(topic, p)
			if s.host.Leader(name) != s.id {
				continue
			}
			if err := s.sweepPartition(ctx, topic, p); err != nil && !errors.Is(err, group.ErrNotLeader) {
				failed = append(failed, fmt.Errorf("broker: sweeping %s: %w", name, err))
			}
		}
	}
	return errors.Join(failed...)
}

func (s *Server) sweepPartition(ctx context.Context, topic string, p int) error {
	name := partitionName(topic, p)
	look := func() (dying []deadLetter, expired []uint64) {
		s.host.Read(name, func(m group.Machine) { dying, expired = m.(*partition).unburied(s.now()) })
		return dying, expired
	}
	dying, expired := look()
	if len(expired) > 0 {
		if err := s.command(ctx, name, produce{Sweep: &sweep{Bury: expired}, At: s.now().UnixMilli()}); err != nil {
			return err
		}
		dying, _ = look()
	}
	if len(dying) == 0 {
		return nil
	}
	source := reserved + "dead/" + topic + "/" + strconv.Itoa(p)
	stored := uint64(0)
	var failure error
	for _, d := range dying {
		headers := maps.Clone(d.Message.Headers)
		if headers == nil {
			headers = map[string]string{}
		}
		headers[ReasonHeader] = Expired
		headers[OriginHeader] = fmt.Sprintf("%s/%d/%d", topic, p, d.Message.Offset)
		err := Forward(ctx, s.client, s.config.Nodes[s.id], s.config.DeadLetter,
			Forwarded{source, d.Number, d.Message.Key, d.Message.Value, headers})
		if errors.Is(err, errRefused) {
			// Sending it again would be refused again, and hold up the rest.
			log.Printf("broker: dropping dead letter %s: %v", headers[OriginHeader], err)
		} else if err != nil {
			failure = err
			break
		}
		stored = d.Number
		moved.Inc(Expired)
	}
	if stored > 0 {
		if err := s.command(ctx, name, produce{Sweep: &sweep{Buried: stored}}); err != nil {
			return err
		}
	}
	return failure
}
