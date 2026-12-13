package limiter

import (
	"math/rand/v2"
	"testing"
	"time"
)

var start = time.Unix(1_000_000, 0)

func kinds(rate, size float64) map[string]Limiter {
	return map[string]Limiter{
		"token": NewTokenBucket(rate, size, start),
		"leaky": NewLeakyBucket(rate, size, start),
	}
}

func TestBurstThenRate(t *testing.T) {
	for name, l := range kinds(2, 3) {
		t.Run(name, func(t *testing.T) {
			allow := func(at time.Duration, want bool, retry time.Duration) {
				t.Helper()
				ok, wait := l.Allow(start.Add(at))
				if ok != want || wait != retry {
					t.Errorf("at %v: %v, retry %v; want %v, %v", at, ok, wait, want, retry)
				}
			}
			for range 3 {
				allow(0, true, 0)
			}
			allow(0, false, 500*time.Millisecond)
			allow(250*time.Millisecond, false, 250*time.Millisecond)
			// The wait it gave is enough, and refusals cost nothing.
			allow(500*time.Millisecond, true, 0)
			allow(500*time.Millisecond, false, 500*time.Millisecond)
			// A clock that steps back earns nothing.
			allow(0, false, 500*time.Millisecond)
			// However long the pause, no more than the burst.
			for range 3 {
				allow(time.Hour, true, 0)
			}
			allow(time.Hour, false, 500*time.Millisecond)
		})
	}
}

func TestBothAcceptTheSameRequests(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	both := kinds(2, 5)
	at := start
	accepted := 0
	for i := range 2000 {
		// Eighths of a second keep the arithmetic exact.
		at = at.Add(time.Duration(rng.IntN(8)) * 125 * time.Millisecond)
		token, _ := both["token"].Allow(at)
		leaky, _ := both["leaky"].Allow(at)
		if token != leaky {
			t.Fatalf("request %d: token %v, leaky %v", i, token, leaky)
		}
		if token {
			accepted++
		}
	}
	if most := int(at.Sub(start).Seconds()*2) + 5; accepted > most || accepted == 0 {
		t.Errorf("accepted %d, at most %d allowed", accepted, most)
	}
}
