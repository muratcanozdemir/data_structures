package vmem

import (
	"math/rand/v2"
	"testing"
)

// Belady's string: with FIFO, more memory means more faults.
var belady = []int{1, 2, 3, 4, 1, 2, 5, 1, 2, 3, 4, 5}

func replay(t *testing.T, policy string, frames int, refs []int) int {
	t.Helper()
	n, err := Replay(policy, frames, refs)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func optimal(t *testing.T, frames int, refs []int) int {
	t.Helper()
	n, err := Optimal(frames, refs)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBeladysAnomaly(t *testing.T) {
	if a, b := replay(t, "fifo", 3, belady), replay(t, "fifo", 4, belady); a != 9 || b != 10 {
		t.Errorf("FIFO faulted %d times on 3 frames and %d on 4, want 9 and 10", a, b)
	}
	if a, b := replay(t, "lru", 3, belady), replay(t, "lru", 4, belady); a != 10 || b != 8 {
		t.Errorf("LRU faulted %d times on 3 frames and %d on 4, want 10 and 8", a, b)
	}
	if a, b := optimal(t, 3, belady), optimal(t, 4, belady); a != 7 || b != 6 {
		t.Errorf("Optimal faulted %d times on 3 frames and %d on 4, want 7 and 6", a, b)
	}
}

func randomRefs(rng *rand.Rand, n, pages int) []int {
	refs := make([]int, n)
	for i := range refs {
		if rng.IntN(10) < 7 {
			refs[i] = rng.IntN(max(pages/4, 1)) // a few pages used much
		} else {
			refs[i] = rng.IntN(pages)
		}
	}
	return refs
}

// LRU is a stack algorithm: the pages in k frames are always among those in
// k+1, so more memory cannot cost more faults. And nothing beats Optimal.
func TestLRUHasNoAnomalyAndNothingBeatsOptimal(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 60 {
		refs := randomRefs(rng, 200, 12)
		prev := len(refs) + 1
		for frames := 1; frames <= 8; frames++ {
			lru := replay(t, "lru", frames, refs)
			if lru > prev {
				t.Fatalf("LRU faulted %d times on %d frames and %d on one fewer", lru, frames, prev)
			}
			prev = lru
			best := optimal(t, frames, refs)
			for _, p := range []string{"fifo", "lru", "clock"} {
				if n := replay(t, p, frames, refs); n < best {
					t.Fatalf("%s faulted %d times on %d frames, fewer than Optimal's %d", p, n, frames, best)
				}
			}
		}
	}
}

// bruteForce tries every choice of victim.
func bruteForce(refs []int, frames int, in map[int]bool) int {
	if len(refs) == 0 {
		return 0
	}
	page, rest := refs[0], refs[1:]
	if in[page] {
		return bruteForce(rest, frames, in)
	}
	if len(in) < frames {
		in[page] = true
		n := 1 + bruteForce(rest, frames, in)
		delete(in, page)
		return n
	}
	best := len(refs) + 1
	for v := range in {
		delete(in, v)
		in[page] = true
		best = min(best, 1+bruteForce(rest, frames, in))
		delete(in, page)
		in[v] = true
	}
	return best
}

func TestOptimalIsOptimal(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for range 200 {
		refs := make([]int, 4+rng.IntN(8))
		for i := range refs {
			refs[i] = rng.IntN(5)
		}
		frames := 1 + rng.IntN(3)
		if got, want := optimal(t, frames, refs), bruteForce(refs, frames, map[int]bool{}); got != want {
			t.Fatalf("Optimal faulted %d times on %v with %d frames, the best is %d", got, refs, frames, want)
		}
	}
}

func TestCyclingJustPastMemory(t *testing.T) {
	var refs []int
	for range 20 {
		for p := 0; p < 5; p++ {
			refs = append(refs, p)
		}
	}
	for _, p := range []string{"fifo", "lru", "clock"} {
		if n := replay(t, p, 4, refs); n != len(refs) {
			t.Errorf("%s faulted %d times of %d on a loop one page longer than memory", p, n, len(refs))
		}
	}
	if n := optimal(t, 4, refs); n > len(refs)/3 {
		t.Errorf("Optimal faulted %d times of %d", n, len(refs))
	}
}

// A page used between every other reference is the one to keep, unless the
// policy looks only at when a page came.
func TestHotPageSurvives(t *testing.T) {
	var refs []int
	for cold := 1; cold <= 40; cold++ {
		refs = append(refs, 0, cold)
	}
	// 40 cold pages fault in any case, and the hot one once.
	lru, clock, fifo := replay(t, "lru", 3, refs), replay(t, "clock", 3, refs), replay(t, "fifo", 3, refs)
	if lru != 41 {
		t.Errorf("LRU faulted %d times, want 41", lru)
	}
	// Clock clears every bit when it comes round, and so may lose the hot
	// page once in a while; but less often than FIFO, which does so on
	// every turn of the queue.
	if clock > 45 || fifo < clock+8 {
		t.Errorf("faults: %d for Clock and %d for FIFO, of 80 references", clock, fifo)
	}
}

func TestReplayErrors(t *testing.T) {
	if _, err := Replay("fifo", 0, nil); err == nil {
		t.Error("no frames was accepted")
	}
	if _, err := Replay("random", 2, nil); err == nil {
		t.Error("an unknown policy was accepted")
	}
	if _, err := Optimal(0, nil); err == nil {
		t.Error("no frames was accepted")
	}
	if _, err := New(Config{Frames: 1}); err == nil {
		t.Error("one frame was accepted")
	}
	if _, err := New(Config{Frames: 4, Policy: "mru"}); err == nil {
		t.Error("an unknown policy was accepted")
	}
	if _, err := New(Config{Frames: 4, TLBSets: -1}); err == nil {
		t.Error("a TLB of no sets was accepted")
	}
}
