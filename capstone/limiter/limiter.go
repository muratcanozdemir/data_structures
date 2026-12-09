// Package limiter implements token bucket and leaky bucket rate limiting. The
// current time is passed in, and neither type is safe for concurrent use.
package limiter

import (
	"math"
	"time"
)

// Limiter decides whether one request may pass now, and if not, how long until
// one could.
type Limiter interface {
	Allow(now time.Time) (ok bool, retry time.Duration)
}

// TokenBucket starts full and refills at Rate tokens a second.
type TokenBucket struct {
	Rate, Burst float64
	tokens      float64
	last        time.Time
}

// NewTokenBucket returns a full bucket.
func NewTokenBucket(rate, burst float64, now time.Time) *TokenBucket {
	return &TokenBucket{Rate: rate, Burst: burst, tokens: burst, last: now}
}

// Allow takes one token if there is one.
func (b *TokenBucket) Allow(now time.Time) (bool, time.Duration) {
	if now.After(b.last) {
		b.tokens = math.Min(b.Burst, b.tokens+now.Sub(b.last).Seconds()*b.Rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / b.Rate * float64(time.Second))
}

// LeakyBucket starts empty, gains one unit per request and drains at Rate a
// second. It accepts the same requests as a TokenBucket with equal settings.
type LeakyBucket struct {
	Rate, Capacity float64
	water          float64
	last           time.Time
}

// NewLeakyBucket returns an empty bucket.
func NewLeakyBucket(rate, capacity float64, now time.Time) *LeakyBucket {
	return &LeakyBucket{Rate: rate, Capacity: capacity, last: now}
}

// Allow pours one unit in if it fits.
func (b *LeakyBucket) Allow(now time.Time) (bool, time.Duration) {
	if now.After(b.last) {
		b.water = math.Max(0, b.water-now.Sub(b.last).Seconds()*b.Rate)
		b.last = now
	}
	if b.water+1 <= b.Capacity {
		b.water++
		return true, 0
	}
	return false, time.Duration((b.water + 1 - b.Capacity) / b.Rate * float64(time.Second))
}
