package outbox

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
)

// maxStreams bounds how many unfinished messages are kept. A sender that
// restarts leaves one behind, so there must be a way for them to go.
const maxStreams = 64

var errPart = errors.New("outbox: a part that does not follow on")

// Assembler puts the messages that Deliver sent in parts together again. The
// zero value is ready, and safe for concurrent use.
type Assembler struct {
	mu      sync.Mutex
	unready map[string][]byte // by the sender's stream
}

// Read returns the message that the request completes, of at most limit bytes.
// whole is false, with no error, for a part that others are to follow.
func (a *Assembler) Read(w http.ResponseWriter, r *http.Request, limit int64) (message []byte, whole bool, err error) {
	stream := r.Header.Get(streamHeader)
	if stream == "" {
		message, err = io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		return message, err == nil, err
	}
	offset, offsetErr := strconv.ParseInt(r.Header.Get(offsetHeader), 10, 64)
	total, totalErr := strconv.ParseInt(r.Header.Get(totalHeader), 10, 64)
	part, err := io.ReadAll(http.MaxBytesReader(w, r.Body, PartSize))
	if err := errors.Join(err, offsetErr, totalErr); err != nil {
		return nil, false, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	message = a.unready[stream]
	delete(a.unready, stream)
	if offset == 0 {
		message = nil // the sender gave the last one up
	}
	if offset != int64(len(message)) || total > limit || offset+int64(len(part)) > total {
		return nil, false, errPart
	}
	message = append(message, part...)
	if int64(len(message)) == total {
		return message, true, nil
	}
	if a.unready == nil {
		a.unready = map[string][]byte{}
	}
	for other := range a.unready {
		if len(a.unready) < maxStreams {
			break
		}
		delete(a.unready, other)
	}
	a.unready[stream] = message
	return nil, false, nil
}
