// Package telemetry counts what the programs do and traces requests through
// them. Metrics are counters, gauges and histograms, written in the Prometheus
// text format. A trace is a tree of timed spans, carried between processes in
// the W3C traceparent header. Both live in this process's memory: a server
// shows them under /debug/, and a command prints them with Report.
package telemetry

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxSeries bounds the label combinations of one metric, so that labels taken
// from requests cannot fill the memory. Past it, every label reads "other".
const maxSeries = 1000

// buckets are the upper bounds of a histogram, in seconds.
var buckets = [...]float64{.0001, .0005, .001, .005, .01, .05, .1, .5, 1, 5, 10, 60}

type series struct {
	value   float64 // of a counter or gauge; the sum of a histogram
	count   uint64
	buckets [len(buckets)]uint64
}

type metric struct {
	name, help, kind string
	labels           []string

	mu     sync.Mutex
	series map[string]*series // by the written form of the labels
}

var registry = struct {
	sync.Mutex
	metrics map[string]*metric
}{metrics: map[string]*metric{}}

func register(name, help, kind string, labels []string) *metric {
	registry.Lock()
	defer registry.Unlock()
	if registry.metrics[name] != nil {
		panic("telemetry: two metrics named " + name)
	}
	m := &metric{name: name, help: help, kind: kind, labels: labels, series: map[string]*series{}}
	registry.metrics[name] = m
	return m
}

var escape = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func (m *metric) key(values []string) string {
	if len(values) != len(m.labels) {
		panic(fmt.Sprintf("telemetry: %s takes %d labels, not %d", m.name, len(m.labels), len(values)))
	}
	var b strings.Builder
	for i, v := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(m.labels[i] + `="` + escape.Replace(v) + `"`)
	}
	return b.String()
}

// update runs f on the series with these label values, under the lock.
func (m *metric) update(values []string, f func(*series)) {
	key := m.key(values)
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.series[key]
	if s == nil {
		if len(m.series) >= maxSeries {
			other := make([]string, len(values))
			for i := range other {
				other[i] = "other"
			}
			key = m.key(other)
			s = m.series[key]
		}
		if s == nil {
			s = &series{}
			m.series[key] = s
		}
	}
	f(s)
}

func (m *metric) value(values []string) float64 {
	key := m.key(values)
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.series[key]; s != nil {
		return s.value
	}
	return 0
}

// Counter is a total that only grows. Label values are given in the order the
// labels were named.
type Counter struct{ m *metric }

// NewCounter registers a counter. Names must be unique in the process, so
// metrics are declared once, as package variables.
func NewCounter(name, help string, labels ...string) Counter {
	return Counter{register(name, help, "counter", labels)}
}

// Add adds n, which is ignored if it is negative.
func (c Counter) Add(n float64, values ...string) {
	if n >= 0 {
		c.m.update(values, func(s *series) { s.value += n })
	}
}

// Inc adds one.
func (c Counter) Inc(values ...string) { c.Add(1, values...) }

// Value is the total so far.
func (c Counter) Value(values ...string) float64 { return c.m.value(values) }

// Gauge is a number that goes up and down.
type Gauge struct{ m *metric }

// NewGauge registers a gauge.
func NewGauge(name, help string, labels ...string) Gauge {
	return Gauge{register(name, help, "gauge", labels)}
}

// Set replaces the number.
func (g Gauge) Set(n float64, values ...string) {
	g.m.update(values, func(s *series) { s.value = n })
}

// Add changes the number by n.
func (g Gauge) Add(n float64, values ...string) {
	g.m.update(values, func(s *series) { s.value += n })
}

// Value is the number now.
func (g Gauge) Value(values ...string) float64 { return g.m.value(values) }

// Histogram counts durations by how long they were.
type Histogram struct{ m *metric }

// NewHistogram registers a histogram of seconds.
func NewHistogram(name, help string, labels ...string) Histogram {
	return Histogram{register(name, help, "histogram", labels)}
}

// Observe records one duration.
func (h Histogram) Observe(d time.Duration, values ...string) {
	seconds := d.Seconds()
	h.m.update(values, func(s *series) {
		s.value += seconds
		s.count++
		if i, _ := slices.BinarySearch(buckets[:], seconds); i < len(buckets) {
			s.buckets[i]++
		}
	})
}

// Since records the time that has passed since start. With defer, the start is
// taken where the defer is written:
//
//	defer built.Since(time.Now())
func (h Histogram) Since(start time.Time, values ...string) { h.Observe(time.Since(start), values...) }

// Count is how many durations were recorded.
func (h Histogram) Count(values ...string) uint64 {
	key := h.m.key(values)
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	if s := h.m.series[key]; s != nil {
		return s.count
	}
	return 0
}

// WriteMetrics writes every metric that has a value, in the Prometheus text
// format, sorted.
func WriteMetrics(out io.Writer) error {
	registry.Lock()
	names := slices.Sorted(maps.Keys(registry.metrics))
	metrics := make([]*metric, len(names))
	for i, name := range names {
		metrics[i] = registry.metrics[name]
	}
	registry.Unlock()

	var text strings.Builder // a slow reader must not hold a metric's lock
	for _, m := range metrics {
		m.write(&text)
	}
	w := bufio.NewWriter(out)
	w.WriteString(text.String())
	return w.Flush()
}

func (m *metric) write(w *strings.Builder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.series) == 0 {
		return
	}
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", m.name, m.help, m.name, m.kind)
	line := func(name, labels string, value float64) {
		if labels != "" {
			labels = "{" + labels + "}"
		}
		fmt.Fprintf(w, "%s%s %s\n", name, labels, strconv.FormatFloat(value, 'g', -1, 64))
	}
	for _, key := range slices.Sorted(maps.Keys(m.series)) {
		s := m.series[key]
		if m.kind != "histogram" {
			line(m.name, key, s.value)
			continue
		}
		prefix := key
		if prefix != "" {
			prefix += ","
		}
		total := uint64(0)
		for i, bound := range buckets {
			total += s.buckets[i]
			line(m.name+"_bucket", prefix+`le="`+strconv.FormatFloat(bound, 'g', -1, 64)+`"`, float64(total))
		}
		line(m.name+"_bucket", prefix+`le="+Inf"`, float64(s.count))
		line(m.name+"_sum", key, s.value)
		line(m.name+"_count", key, float64(s.count))
	}
}
