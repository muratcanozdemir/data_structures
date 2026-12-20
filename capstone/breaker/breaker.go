// Package breaker is a circuit breaker: it stops calls to something that keeps
// failing. After enough failures in a row it opens and refuses every call. Once
// a cooldown has passed it lets one call through as a probe: if that succeeds it
// closes again, and if it fails it stays open for another cooldown.
package breaker

import (
	"sync"
	"time"
)

// Breaker guards one thing that is called. It is safe for concurrent use.
type Breaker struct {
	threshold int
	cooldown  time.Duration

	mu       sync.Mutex
	failures int // in a row
	open     bool
	until    time.Time // when an open breaker may be probed
	probing  bool
	epoch    uint64 // counts openings, to tell what was let through before one
}

// New returns a closed breaker that opens after threshold failures in a row.
func New(threshold int, cooldown time.Duration) *Breaker {
	return &Breaker{threshold: max(threshold, 1), cooldown: cooldown}
}

// Call is one call that was let through. Say how it went with Success, Failure
// or Drop. Only the first of them counts.
type Call struct {
	breaker *Breaker
	epoch   uint64
	probe   bool
	done    bool
}

// ANCHOR: allow

// Allow reports whether a call may be made now. If not, retry is how long to
// wait before asking again, which is zero while a probe is out.
func (b *Breaker) Allow(now time.Time) (call *Call, retry time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open {
		if wait := b.until.Sub(now); wait > 0 {
			refusals.Inc()
			return nil, wait
		}
		if b.probing {
			refusals.Inc()
			return nil, 0
		}
		b.probing = true
	}
	return &Call{breaker: b, epoch: b.epoch, probe: b.open}, 0
}

// ANCHOR_END: allow

// finish runs f unless the call is over or the breaker has opened since the call
// was let through: what such a call met is no longer news.
func (c *Call) finish(f func(b *Breaker)) {
	b := c.breaker
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.done {
		return
	}
	c.done = true
	if c.epoch != b.epoch {
		return
	}
	if c.probe {
		b.probing = false
	}
	f(b)
}

// Success records that the call worked.
func (c *Call) Success() {
	c.finish(func(b *Breaker) { b.open, b.failures = false, 0 })
}

// Failure records that the call did not work.
func (c *Call) Failure(now time.Time) {
	c.finish(func(b *Breaker) {
		b.failures++
		if c.probe || b.failures >= b.threshold {
			b.open, b.until, b.probing = true, now.Add(b.cooldown), false
			b.failures = 0
			b.epoch++
			opened.Inc()
		}
	})
}

// Drop ends a call that says nothing either way, such as one the caller gave up.
func (c *Call) Drop() {
	c.finish(func(*Breaker) {})
}

// Answered is for a call whose answer has begun but may still fail. It changes
// nothing unless the call is the probe, which then closes the breaker so that a
// long answer does not hold up every other call. One more failure reopens it.
func (c *Call) Answered() {
	b := c.breaker
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.done || !c.probe || c.epoch != b.epoch {
		return
	}
	c.probe = false
	b.open, b.probing, b.failures = false, false, b.threshold-1
}
