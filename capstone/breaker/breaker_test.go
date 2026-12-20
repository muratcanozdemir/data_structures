package breaker

import (
	"testing"
	"time"
)

var start = time.Unix(0, 0)

func allow(t *testing.T, b *Breaker, at time.Time) *Call {
	t.Helper()
	call, retry := b.Allow(at)
	if call == nil {
		t.Fatalf("at %v: refused, retry in %v", at.Sub(start), retry)
	}
	return call
}

func refused(t *testing.T, b *Breaker, at time.Time, want time.Duration) {
	t.Helper()
	if call, retry := b.Allow(at); call != nil || retry != want {
		t.Fatalf("at %v: let through %v, retry %v; want refusal for %v", at.Sub(start), call != nil, retry, want)
	}
}

func TestOpensOnlyOnFailuresInARow(t *testing.T) {
	b := New(3, time.Second)
	for range 2 {
		allow(t, b, start).Failure(start)
	}
	allow(t, b, start).Success()
	for range 2 {
		allow(t, b, start).Failure(start)
	}
	allow(t, b, start).Drop() // neither breaks the run nor adds to it
	allow(t, b, start).Failure(start)
	refused(t, b, start, time.Second)
	refused(t, b, start.Add(400*time.Millisecond), 600*time.Millisecond)
}

func TestOneProbeDecides(t *testing.T) {
	b := New(1, time.Second)
	allow(t, b, start).Failure(start)

	later := start.Add(time.Second)
	probe := allow(t, b, later)
	refused(t, b, later, 0)
	probe.Failure(later)
	refused(t, b, later, time.Second)

	later = later.Add(time.Second)
	probe = allow(t, b, later)
	probe.Drop() // the next call probes instead
	probe = allow(t, b, later)
	refused(t, b, later, 0)
	probe.Success()
	probe.Failure(later) // the call is over
	allow(t, b, later)
	allow(t, b, later)
}

func TestOldCallsDoNotCount(t *testing.T) {
	b := New(1, time.Second)
	slow, failing := allow(t, b, start), allow(t, b, start)
	failing.Failure(start)
	slow.Success()
	refused(t, b, start, time.Second)
}

func TestAnAnsweredProbeClosesButStaysSuspect(t *testing.T) {
	b := New(3, time.Second)
	ordinary := allow(t, b, start)
	ordinary.Answered() // not a probe: nothing changes
	ordinary.Drop()
	for range 3 {
		allow(t, b, start).Failure(start)
	}
	later := start.Add(time.Second)
	probe := allow(t, b, later)
	probe.Answered()
	allow(t, b, later).Drop()
	probe.Failure(later) // its answer broke off
	refused(t, b, later, time.Second)
}
