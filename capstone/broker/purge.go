package broker

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// purge removes the messages of a partition before an offset, or all of them.
type purge struct {
	Before *uint64
}

// Purged says what a purge removed, and the offset the partition now begins at.
type Purged struct {
	Messages int    `json:"messages"`
	Start    uint64 `json:"start"`
}

// ANCHOR: purge

// purge drops old messages. Offsets are not used again, so a consumer that had
// not got so far goes on from the first message left.
func (p *partition) purge(c purge) Purged {
	end := p.state.Base + uint64(len(p.state.Messages))
	if c.Before != nil {
		end = min(*c.Before, end)
	}
	n := 0
	if end > p.state.Base {
		n = int(end - p.state.Base)
		p.drop(n)
		p.state.Messages = append([]Message(nil), p.state.Messages...) // free them now
	}
	return Purged{n, p.state.Base}
}

// ANCHOR_END: purge

func (s *Server) purge(w http.ResponseWriter, r *http.Request) {
	topic := r.PathValue("topic")
	p, err := strconv.Atoi(r.PathValue("partition"))
	if err != nil || p < 0 || p >= s.config.Topics[topic] {
		http.Error(w, "no such partition", http.StatusNotFound)
		return
	}
	name := partitionName(topic, p)
	if !s.leads(w, r, name) {
		return
	}
	var in struct {
		Before *uint64 `json:"before"`
	}
	if !readBody(w, r, &in) {
		return
	}
	result, ok := s.execute(w, r, name, produce{Purge: &purge{in.Before}})
	if !ok {
		return
	}
	json.NewEncoder(w).Encode(result.(Purged))
}
