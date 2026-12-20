// Package backoff spaces out retries: each wait is about twice the last, up to
// a limit, and random within a factor of two, so that callers who failed
// together do not all come back together.
package backoff

import (
	"context"
	"math/rand/v2"
	"time"
)

// ANCHOR: delay

// Delay is how long to wait after the given number of failures in a row, which
// starts at 1. It is between half of and all of base doubled once for each
// failure after the first, and never more than limit.
func Delay(failures int, base, limit time.Duration) time.Duration {
	return DelayFrom(nil, failures, base, limit)
}

// DelayFrom is Delay with the chance taken from rng, so that a run with the
// same seed waits the same. A nil rng means the shared one.
func DelayFrom(rng *rand.Rand, failures int, base, limit time.Duration) time.Duration {
	waits.Inc()
	d := min(base, limit)
	for ; failures > 1 && d < limit; failures-- {
		if d > limit/2 { // doubling would pass it, or overflow
			d = limit
		} else {
			d *= 2
		}
	}
	if d <= 0 {
		return 0
	}
	span := int64(d - d/2 + 1)
	if rng != nil {
		return d/2 + time.Duration(rng.Int64N(span))
	}
	return d/2 + time.Duration(rand.Int64N(span))
}

// ANCHOR_END: delay

// Sleep waits for d, or until the context ends, and then returns its error.
func Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	return ctx.Err()
}
