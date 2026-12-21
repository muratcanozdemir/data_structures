package vmem

import "fmt"

// A Policy chooses which frame to empty when a page must come in and no frame
// is free. The machine tells it what happens to frames, and asks it for a
// victim.
type Policy interface {
	Load(f int)         // frame f now holds a page
	Touch(f int)        // the page in f was used
	Drop(f int)         // frame f was emptied, not by the policy's choice
	Victim(s State) int // a loaded frame to empty, not a pinned one
	Name() string
}

// State is what a policy may ask about frames: the reference bit that
// hardware sets on use, and which frames cannot be chosen right now.
type State interface {
	Referenced(f int) bool
	Clear(f int) // turn the reference bit off, so the next use turns it on
	Pinned(f int) bool
}

// NewPolicy makes the policy called name for a machine of that many frames:
// "fifo", "lru" or "clock".
func NewPolicy(name string, frames int) (Policy, error) {
	switch name {
	case "fifo":
		return &stamps{name: name, stamp: make([]uint64, frames)}, nil
	case "lru":
		return &stamps{name: name, stamp: make([]uint64, frames), onTouch: true}, nil
	case "clock":
		return &clock{loaded: make([]bool, frames)}, nil
	}
	return nil, fmt.Errorf("vmem: no policy %q (fifo, lru, clock)", name)
}

// stamps keeps for each frame the time of its loading (FIFO) or of its last
// use (LRU), and chooses the least. A scan, not a list: the simulator's cost
// is in what it counts, and this is the shortest thing that is right.
type stamps struct {
	name    string
	stamp   []uint64 // 0 for a frame with no page
	now     uint64
	onTouch bool
}

func (p *stamps) Name() string { return p.name }
func (p *stamps) Load(f int)   { p.now++; p.stamp[f] = p.now }
func (p *stamps) Drop(f int)   { p.stamp[f] = 0 }
func (p *stamps) Touch(f int) {
	if p.onTouch {
		p.now++
		p.stamp[f] = p.now
	}
}

func (p *stamps) Victim(s State) int {
	best := -1
	for f, t := range p.stamp {
		if t != 0 && !s.Pinned(f) && (best < 0 || t < p.stamp[best]) {
			best = f
		}
	}
	return best
}

// ANCHOR: clock

// clock is the second-chance policy: a hand goes round the frames, and a
// frame whose reference bit is on gets it turned off and is passed over. The
// victim is the first frame found with the bit already off, one not used
// since the hand last passed. It reads only what hardware keeps, so it is
// the policy a real system can afford.
type clock struct {
	loaded []bool
	hand   int
}

func (p *clock) Name() string { return "clock" }
func (p *clock) Load(f int)   { p.loaded[f] = true }
func (p *clock) Touch(int)    {}
func (p *clock) Drop(f int)   { p.loaded[f] = false }

func (p *clock) Victim(s State) int {
	n := len(p.loaded)
	for range 2*n + 1 { // one turn to clear every bit, one to find a clear one
		f := p.hand
		p.hand = (p.hand + 1) % n
		if !p.loaded[f] || s.Pinned(f) {
			continue
		}
		if s.Referenced(f) {
			s.Clear(f)
			continue
		}
		return f
	}
	return -1
}

// ANCHOR_END: clock
