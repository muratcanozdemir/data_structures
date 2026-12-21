package spanner

import (
	"context"
	"time"
)

// TrueTime is a clock that admits it is not exact. Now does not return a time
// but an interval, and promises that the real time is somewhere inside it. Its
// two ends are what a transaction needs: a timestamp no earlier than Latest has
// certainly not happened yet, and one no later than Earliest has certainly
// passed.
//
// The promise holds only while the clock is within Epsilon of the real time.
// Google keeps it with GPS receivers and atomic clocks in each data center,
// and so keeps Epsilon to a few milliseconds. Here the clock is whatever Clock
// reads, and the promise is the caller's.
type TrueTime struct {
	// Clock reads this machine's clock. Nil means time.Now.
	Clock func() time.Time
	// Epsilon is the most that Clock may be wrong by, in either direction.
	Epsilon time.Duration
}

// Interval is when it could be now, in nanoseconds since the epoch.
type Interval struct{ Earliest, Latest int64 }

func (tt TrueTime) read() int64 {
	if tt.Clock == nil {
		return time.Now().UnixNano()
	}
	return tt.Clock().UnixNano()
}

// Now returns the interval that holds the real time.
func (tt TrueTime) Now() Interval {
	t, e := tt.read(), int64(tt.Epsilon)
	return Interval{t - e, t + e}
}

// After reports whether t has certainly passed.
func (tt TrueTime) After(t int64) bool { return tt.Now().Earliest > t }

// ANCHOR: wait
// WaitAfter returns when t has certainly passed. This is commit wait: a
// transaction is given timestamp s, and is not reported as committed until
// every clock in the system says s is in the past, so that anything that starts
// afterwards is given a later timestamp.
func (tt TrueTime) WaitAfter(ctx context.Context, t int64) error {
	for !tt.After(t) {
		wait := min(time.Duration(t-tt.Now().Earliest)+time.Microsecond, 5*time.Millisecond)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// ANCHOR_END: wait
