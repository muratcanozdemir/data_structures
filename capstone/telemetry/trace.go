package telemetry

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"
)

// kept is how many finished spans are remembered.
const kept = 1024

// Span is one timed step of a trace. A nil span ignores everything, so code
// need not ask whether it is being traced.
type Span struct {
	mu   sync.Mutex
	data SpanData
	done bool
}

// SpanData is what is known of a span.
type SpanData struct {
	Trace    string            `json:"trace"`
	ID       string            `json:"span"`
	Parent   string            `json:"parent,omitempty"`
	Name     string            `json:"name"`
	Start    time.Time         `json:"start"`
	Duration time.Duration     `json:"duration_ns"`
	Error    string            `json:"error,omitempty"`
	Attrs    map[string]string `json:"attrs,omitempty"`
}

type spanKey struct{}

// remote is a parent in another process.
type remote struct{ trace, id string }

var finished struct {
	sync.Mutex
	spans []SpanData
	next  int // where the next one goes once the ring is full
}

func newID(words int) string {
	var b []byte
	for range words {
		// Or'ed with one: an ID of zeros means none.
		b = binary.BigEndian.AppendUint64(b, rand.Uint64()|1)
	}
	return hex.EncodeToString(b)
}

// Start begins a span under the one in ctx, or a new trace if there is none.
// End it when the step is over.
func Start(ctx context.Context, name string) (context.Context, *Span) {
	s := &Span{data: SpanData{ID: newID(1), Name: name, Start: time.Now()}}
	switch parent := ctx.Value(spanKey{}).(type) {
	case *Span:
		s.data.Trace, s.data.Parent = parent.data.Trace, parent.data.ID
	case remote:
		s.data.Trace, s.data.Parent = parent.trace, parent.id
	default:
		s.data.Trace = newID(2)
	}
	return context.WithValue(ctx, spanKey{}, s), s
}

// Child is Start if ctx is already being traced, and otherwise does nothing.
// It is for steps that are only worth seeing as part of a request.
func Child(ctx context.Context, name string) (context.Context, *Span) {
	if ctx.Value(spanKey{}) == nil {
		return ctx, nil
	}
	return Start(ctx, name)
}

// Set notes something about the step.
func (s *Span) Set(key, value string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	if s.data.Attrs == nil {
		s.data.Attrs = map[string]string{}
	}
	s.data.Attrs[key] = value
}

// End finishes the span, with the error the step met if any. Only the first
// call counts.
func (s *Span) End(err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	s.done = true
	s.data.Duration = time.Since(s.data.Start)
	if err != nil {
		s.data.Error = err.Error()
	}
	finished.Lock()
	defer finished.Unlock()
	if len(finished.spans) < kept {
		finished.spans = append(finished.spans, s.data)
		return
	}
	finished.spans[finished.next] = s.data
	finished.next = (finished.next + 1) % kept
}

// Spans returns the latest finished spans, oldest first.
func Spans() []SpanData {
	finished.Lock()
	defer finished.Unlock()
	return slices.Concat(finished.spans[finished.next:], finished.spans[:finished.next])
}

// header is the traceparent to send for the span in ctx, or "".
func header(ctx context.Context) string {
	s, ok := ctx.Value(spanKey{}).(*Span)
	if !ok {
		return ""
	}
	return "00-" + s.data.Trace + "-" + s.data.ID + "-01"
}

// extract puts the parent named by a traceparent header into ctx. A header
// that is not one is ignored.
func extract(ctx context.Context, value string) context.Context {
	parts := strings.Split(value, "-")
	if len(parts) != 4 || parts[0] != "00" || !isID(parts[1], 32) || !isID(parts[2], 16) {
		return ctx
	}
	return context.WithValue(ctx, spanKey{}, remote{parts[1], parts[2]})
}

func isID(s string, length int) bool {
	return len(s) == length && strings.Trim(s, "0123456789abcdef") == "" && strings.Trim(s, "0") != ""
}
