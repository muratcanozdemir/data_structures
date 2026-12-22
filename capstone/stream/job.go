// Package stream is a small stream processor: it counts and sums the events on
// a broker topic in windows of event time, keeps a checkpoint in the object
// store, and writes each result to another topic exactly once.
//
// What makes it exact is that the results depend only on the input. After a
// crash the job reads again from its checkpoint, arrives at the same results
// with the same numbers, and the broker drops those it already has. For the
// same reason nothing goes wrong if two copies of a job run at once.
//
// There is no authentication or TLS: run it only on a trusted network.
package stream

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// Config describes one job and where to find what it uses.
type Config struct {
	Name       string   `json:"name"`
	Brokers    []string `json:"brokers"` // host:port of each broker node
	Stores     []string `json:"stores"`  // host:port of some object store nodes
	Input      string   `json:"input"`
	Partitions int      `json:"partitions"` // of the input topic
	// Output is a topic that nothing else may write to: the broker remembers
	// what a producer last wrote only while that message is retained.
	Output   string `json:"output"`
	Size     int64  `json:"size_ms"`     // length of a window
	Slide    int64  `json:"slide_ms"`    // between the starts of two; zero means Size
	Lateness int64  `json:"lateness_ms"` // how far out of order events may be
	// Idle is how long a partition may have nothing new before the job gives up
	// waiting for it, by writing a marker into it. Zero waits for ever.
	Idle int64 `json:"idle_ms"`
	// Invalid is the topic that messages which are not events are sent on to.
	// Empty means they are only counted.
	Invalid string `json:"invalid"`
}

// Options tune the job. Zero values select the defaults.
type Options struct {
	Batch   int           // messages to read from a partition at a time
	Every   int           // messages between checkpoints, when there is no pause
	Timeout time.Duration // for one request
	Poll    time.Duration // between rounds, in Run
	// MaxBackoff is the longest Run waits between rounds that keep failing.
	MaxBackoff time.Duration
	// Rand spreads those waits. A test that must repeat itself sets it; it is
	// used only by Run.
	Rand      *rand.Rand
	Transport http.RoundTripper
}

// Job processes one stream. It is not safe for concurrent use.
type Job struct {
	config  Config
	options Options
	client  *http.Client
	spec    string // identifies what is computed, from what

	windows        *windows    // nil until the checkpoint has been read
	pending        []send      // not yet known to be stored, in order
	unsaved        int         // messages read since the last checkpoint
	broker, object int         // which node to ask next
	heard          []time.Time // by partition: when it last had something new
}

// ErrLost means that input the job still needs is no longer retained, so it
// cannot continue without giving wrong results.
var ErrLost = errors.New("stream: input was trimmed before it was processed")

// New checks the configuration and returns a job.
func New(config Config, options Options) (*Job, error) {
	if config.Slide == 0 {
		config.Slide = config.Size
	}
	switch {
	case config.Name == "" || config.Input == "" || config.Output == "" || config.Input == config.Output:
		return nil, errors.New("stream: need a name, an input and a different output")
	case len(config.Brokers) == 0 || len(config.Stores) == 0 || config.Partitions < 1:
		return nil, errors.New("stream: need brokers, stores and the number of partitions")
	case config.Slide < 1 || config.Slide > config.Size || config.Size/config.Slide > 1000 || config.Size >= maxTime:
		return nil, errors.New("stream: need 0 < slide <= size <= 1000 slides")
	case config.Lateness < 0 || config.Lateness >= maxTime:
		return nil, errors.New("stream: lateness cannot be negative")
	case config.Invalid != "" && (config.Invalid == config.Input || config.Invalid == config.Output):
		return nil, errors.New("stream: the topic for invalid messages must be another")
	case config.Idle < 0:
		return nil, errors.New("stream: idle time cannot be negative")
	}
	if options.Batch <= 0 {
		options.Batch = 100
	}
	if options.Every <= 0 {
		options.Every = 1000
	}
	if options.Timeout <= 0 {
		options.Timeout = 5 * time.Second
	}
	if options.Poll <= 0 {
		options.Poll = 100 * time.Millisecond
	}
	if options.MaxBackoff <= 0 {
		options.MaxBackoff = 5 * time.Second
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %d %q %d %d %d", config.Input, config.Partitions,
		config.Output, config.Size, config.Slide, config.Lateness))
	return &Job{config: config, options: options, heard: make([]time.Time, config.Partitions), spec: fmt.Sprintf("%x", sum[:8]),
		client: &http.Client{Transport: telemetry.Transport(options.Transport), Timeout: options.Timeout}}, nil
}

// Run steps the job until the context ends, or input it needs is gone. Other
// failures are logged and tried again, waiting longer each time.
func (j *Job) Run(ctx context.Context) error {
	said := ""
	wait, failures := j.options.Poll, 0
	for {
		if backoff.Sleep(ctx, wait) != nil {
			return nil
		}
		read, err := j.Step(ctx)
		// A round that read something got somewhere, even if it then failed.
		if err == nil || read > 0 {
			failures, wait = 0, j.options.Poll
		} else {
			failures++
			wait = backoff.DelayFrom(j.options.Rand, failures, 2*j.options.Poll, max(j.options.MaxBackoff, j.options.Poll))
		}
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrLost):
			return err
		case err != nil && err.Error() != said:
			said = err.Error()
			log.Print(err)
		case err == nil:
			said = ""
		}
	}
}

// ANCHOR: step

// Step does one round: it restores the checkpoint if that is still to be done,
// reads each partition once, writes the results that are ready, and saves a
// checkpoint if it is time. It returns how many messages it read. After an
// error the next call carries on where this one stopped.
func (j *Job) Step(ctx context.Context) (read int, err error) {
	defer func() { readIn.Add(float64(read)) }()
	defer steps.Time()(&err)
	if j.windows == nil {
		if err := j.restore(ctx); err != nil {
			return 0, err
		}
	}
	for partition := range j.config.Partitions {
		if err := j.flush(ctx); err != nil {
			return read, err
		}
		messages, err := j.fetch(ctx, partition, j.windows.Offsets[partition])
		if err != nil {
			return read, err
		}
		if len(messages) > 0 && messages[0].Offset != j.windows.Offsets[partition] {
			return read, fmt.Errorf("%w: partition %d starts at %d, not %d",
				ErrLost, partition, messages[0].Offset, j.windows.Offsets[partition])
		}
		for _, m := range messages {
			if reason := j.windows.add(partition, m, j.config.Name); reason != "" && j.config.Invalid != "" {
				j.pending = append(j.pending, j.reject(partition, m, reason))
			}
			for _, o := range j.windows.ripe() {
				j.pending = append(j.pending, func(ctx context.Context) error { return j.produce(ctx, o) })
			}
		}
		if err := j.watch(ctx, partition, len(messages)); err != nil {
			return read, err
		}
		read += len(messages)
		j.unsaved += len(messages)
	}
	if err := j.flush(ctx); err != nil {
		return read, err
	}
	// A checkpoint counts results as written, so it waits until they are.
	if j.unsaved >= j.options.Every || (read == 0 && j.unsaved > 0) {
		if err := j.save(ctx); err != nil {
			return read, err
		}
		j.unsaved = 0
	}
	return read, nil
}

// ANCHOR: idle

// watch gives up on a partition that has had nothing new for too long, if it is
// holding others back. The decision goes into the partition itself, so that it
// is part of the input: a job that reads again, and another copy of this one,
// meet it in the same place and arrive at the same results.
func (j *Job) watch(ctx context.Context, partition, read int) error {
	now := time.Now()
	if read > 0 || j.heard[partition].IsZero() {
		j.heard[partition] = now
	}
	idle := time.Duration(j.config.Idle) * time.Millisecond
	ahead := slices.Max(j.windows.Latest)
	if idle == 0 || now.Sub(j.heard[partition]) < idle || j.windows.Latest[partition] >= ahead {
		return nil
	}
	value, err := json.Marshal(marker{Idle: j.config.Name, Time: ahead})
	if err != nil {
		return err
	}
	// No producer number: a marker written twice does what one does.
	in := struct {
		Partition int    `json:"partition"`
		Value     string `json:"value"`
	}{partition, string(value)}
	if err := j.ask(ctx, http.MethodPost, "/topics/"+url.PathEscape(j.config.Input)+"/messages", in, nil); err != nil {
		return err
	}
	j.heard[partition] = now
	return nil
}

// ANCHOR_END: idle

// flush writes the pending results in order, each stored before the next is
// sent, so that a number the broker has seen means all below it were stored.
func (j *Job) flush(ctx context.Context) (err error) {
	ctx, end := flushes.Within(ctx)
	defer end(&err)
	for len(j.pending) > 0 {
		if err := j.pending[0](ctx); err != nil {
			return err
		}
		j.pending = j.pending[1:]
	}
	return nil
}

func (j *Job) produce(ctx context.Context, o output) error {
	value, err := json.Marshal(o.Result)
	if err != nil {
		return err
	}
	in := struct {
		Producer string            `json:"producer"`
		Seq      uint64            `json:"seq"`
		Key      string            `json:"key"`
		Value    string            `json:"value"`
		Headers  map[string]string `json:"headers"`
	}{"stream/" + j.config.Name + "/" + j.spec, o.Number, o.Key, string(value),
		map[string]string{broker.FormatHeader: resultFormat}}
	err = j.ask(ctx, http.MethodPost, "/topics/"+url.PathEscape(j.config.Output)+"/messages", in, nil)
	// The broker refuses a number below the producer's last: this result was
	// written before, by this job or by another copy of it.
	var refused *jsonhttp.Error
	if errors.As(err, &refused) && refused.Code == http.StatusConflict {
		return nil
	}
	return err
}

// ANCHOR_END: step

// send stores one message the job has to write. It may be called again after an
// error.
type send func(context.Context) error

// reject passes a message that is not an event to the topic for those. It is
// numbered by its place in the input, so that reading it again stores nothing.
func (j *Job) reject(partition int, m broker.Message, reason string) send {
	headers := maps.Clone(m.Headers)
	if headers == nil {
		headers = map[string]string{}
	}
	headers[broker.ReasonHeader] = reason
	headers[broker.OriginHeader] = fmt.Sprintf("%s/%d/%d", j.config.Input, partition, m.Offset)
	forwarded := broker.Forwarded{
		Producer: fmt.Sprintf("invalid/%s/%s/%d", j.config.Name, j.spec, partition),
		Seq:      m.Offset + 1, Key: m.Key, Value: m.Value, Headers: headers}
	return func(ctx context.Context) error {
		err := broker.Forward(ctx, j.client, j.config.Brokers[j.broker%len(j.config.Brokers)], j.config.Invalid, forwarded)
		if err != nil {
			j.broker++
		}
		return err
	}
}

func (j *Job) fetch(ctx context.Context, partition int, offset uint64) ([]broker.Message, error) {
	var messages []broker.Message
	err := j.ask(ctx, http.MethodGet, fmt.Sprintf("/topics/%s/partitions/%d?offset=%d&max=%d&expired=include",
		url.PathEscape(j.config.Input), partition, offset, j.options.Batch), nil, &messages)
	return messages, err
}

// ask sends a request to a broker node, and moves on to the next if it fails.
func (j *Job) ask(ctx context.Context, method, path string, in, out any) error {
	err := jsonhttp.Call(ctx, j.client, method, "http://"+j.config.Brokers[j.broker%len(j.config.Brokers)]+path, in, out, 0)
	var refused *jsonhttp.Error
	if err != nil && !(errors.As(err, &refused) && refused.Code == http.StatusConflict) {
		j.broker++
	}
	return err
}
