package backoff

import (
	"context"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func TestDelayDoublesUpToTheLimit(t *testing.T) {
	const base, limit = 10 * time.Millisecond, 75 * time.Millisecond
	for failures, most := range []time.Duration{10, 10, 20, 40, 75, 75} {
		most *= time.Millisecond
		seen := map[time.Duration]bool{}
		for range 200 {
			d := Delay(failures, base, limit)
			if d < most/2 || d > most {
				t.Fatalf("after %d failures: %v, want %v to %v", failures, d, most/2, most)
			}
			seen[d] = true
		}
		if len(seen) < 2 {
			t.Errorf("after %d failures: no jitter", failures)
		}
	}
}

func TestDelayAtTheExtremes(t *testing.T) {
	const most = time.Duration(math.MaxInt64 - 1)
	if d := Delay(1000, time.Second, most); d < most/2 || d > most {
		t.Errorf("a huge limit: %v", d)
	}
	if d := Delay(3, time.Second, time.Millisecond); d > time.Millisecond {
		t.Errorf("a base over the limit: %v", d)
	}
	if d := Delay(3, 0, time.Second); d != 0 {
		t.Errorf("no base: %v", d)
	}
}

func TestSleepEndsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	if err := Sleep(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := Sleep(ctx, time.Hour); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestDelayFromASeedRepeats(t *testing.T) {
	a, b := rand.New(rand.NewPCG(1, 2)), rand.New(rand.NewPCG(1, 2))
	for failures := 1; failures < 20; failures++ {
		if x, y := DelayFrom(a, failures, time.Second, time.Hour), DelayFrom(b, failures, time.Second, time.Hour); x != y {
			t.Fatalf("after %d failures: %v and %v", failures, x, y)
		}
	}
}
