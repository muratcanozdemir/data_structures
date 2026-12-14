package rudp

import (
	"math"
	"time"
)

// Sample is what one acknowledgement tells a congestion controller.
type Sample struct {
	Now      time.Duration
	RTT      time.Duration // of the transmission echoed, or zero
	Acked    int           // segments newly acknowledged
	InFlight int           // segments still unacknowledged and not thought lost
	// Delivered counts every segment acknowledged so far, and Sent is what that
	// count was when the echoed transmission left. Rate is what was delivered
	// between the two, in segments a second.
	Delivered, Sent uint64
	Rate            float64
	// Idle says that the rate was limited by how much there was to send, so it
	// is no measure of the network.
	Idle bool
}

// Controller decides how fast to send.
type Controller interface {
	Ack(Sample)
	Loss(inFlight int) // once for each window in which something was lost
	Timeout()          // nothing has been heard for too long
	Window() int       // segments that may be in flight
	Pace() float64     // segments a second, or zero for no limit
}

const (
	initialWindow = 10
	minimumWindow = 2
)

// ANCHOR: reno

// reno grows the window by one segment for each acknowledged until it first
// loses something, then by one each round trip, and halves it on every loss.
type reno struct {
	window, threshold float64
}

// Reno is the classic congestion control, which takes loss to mean congestion.
func Reno() Controller { return &reno{window: initialWindow, threshold: math.Inf(1)} }

func (r *reno) Ack(s Sample) {
	if s.Idle {
		return // a window that is not filled has not been tried
	}
	for range s.Acked {
		if r.window < r.threshold {
			r.window++ // slow start
		} else {
			r.window += 1 / r.window // congestion avoidance
		}
	}
}

func (r *reno) Loss(int) {
	r.threshold = max(r.window/2, minimumWindow)
	r.window = r.threshold
}

func (r *reno) Timeout() {
	r.threshold = max(r.window/2, minimumWindow)
	r.window = 1
}

func (r *reno) Window() int   { return int(r.window) }
func (r *reno) Pace() float64 { return 0 }

// ANCHOR_END: reno

// BBR's gains: twice as fast each round trip at first, then around the rate
// measured, probing a little above it and draining what that queued.
var (
	startupGain = 2 / math.Ln2
	probeGains  = []float64{1.25, 0.75, 1, 1, 1, 1, 1, 1}
)

const (
	rateRounds   = 10               // round trips a rate measurement lasts
	delayMemory  = 10 * time.Second // and a delay measurement
	probeDelay   = 200 * time.Millisecond
	probeWindow  = 4
	startupGrown = 1.25 // less growth than this, three times, ends startup
)

const (
	startup = iota
	drain
	probeRate
	probeRTT
)

// bbr is a simplified BBR, version 1. It does not take loss to mean anything.
// It measures how fast segments are being delivered and how short a round trip
// can be, and sends at that rate with about that much in flight.
type bbr struct {
	state int
	// The fastest delivery seen in each of the last few rounds.
	rates [rateRounds]float64
	round int
	next  uint64 // Delivered at which the next round begins

	delay   time.Duration // shortest round trip lately
	delayAt time.Duration // when it was seen

	best    float64 // the rate that startup last grew from
	stalls  int
	cycle   int
	cycleAt time.Duration
	until   time.Duration // end of probing the delay
	timeout bool
}

// BBR is congestion control from measurements of rate and delay.
func BBR() Controller { return &bbr{} }

// ANCHOR: bbr

func (b *bbr) rate() float64 {
	best := 0.0
	for _, r := range b.rates {
		best = max(best, r)
	}
	return best
}

// product is the bandwidth-delay product: what the path holds, in segments.
func (b *bbr) product() float64 { return b.rate() * b.delay.Seconds() }

func (b *bbr) Ack(s Sample) {
	b.timeout = false
	newRound := s.Sent >= b.next
	if newRound {
		b.next = s.Delivered
		b.round++
		b.rates[b.round%rateRounds] = 0
	}
	if s.Rate > 0 && (!s.Idle || s.Rate > b.rate()) {
		at := b.round % rateRounds
		b.rates[at] = max(b.rates[at], s.Rate)
	}
	stale := b.delay > 0 && s.Now-b.delayAt > delayMemory
	if s.RTT > 0 && (b.delay == 0 || s.RTT <= b.delay || stale) {
		b.delay, b.delayAt = s.RTT, s.Now
	}

	switch b.state {
	case startup:
		if newRound && !s.Idle {
			if b.rate() >= b.best*startupGrown {
				b.best, b.stalls = b.rate(), 0
			} else if b.stalls++; b.stalls >= 3 {
				b.state = drain // the pipe is full
			}
		}
	case drain:
		if float64(s.InFlight) <= b.product() {
			b.state, b.cycle, b.cycleAt = probeRate, 2, s.Now
		}
	case probeRate:
		if s.Now-b.cycleAt >= b.delay {
			b.cycle, b.cycleAt = (b.cycle+1)%len(probeGains), s.Now
		}
	case probeRTT:
		if s.Now >= b.until {
			b.delayAt = s.Now
			b.state, b.cycle, b.cycleAt = probeRate, 2, s.Now
		}
	}
	// A queue hides the shortest round trip. Now and then, empty it.
	if stale && (b.state == probeRate || b.state == drain) {
		b.state, b.until = probeRTT, s.Now+max(probeDelay, b.delay)
	}
}

// ANCHOR_END: bbr

func (b *bbr) Loss(int) {}

// Timeout is the one sign of loss heeded: the measurements may be long out of
// date, so send little until something comes back.
func (b *bbr) Timeout() { b.timeout = true }

func (b *bbr) Window() int {
	switch {
	case b.timeout:
		return probeWindow
	case b.state == probeRTT:
		return probeWindow
	case b.product() == 0:
		return initialWindow
	}
	gain := 2.0
	if b.state == startup || b.state == drain {
		gain = startupGain
	}
	return max(probeWindow, int(math.Ceil(gain*b.product())))
}

func (b *bbr) Pace() float64 {
	gain := 1.0
	switch b.state {
	case startup:
		gain = startupGain
	case drain:
		gain = 1 / startupGain
	case probeRate:
		gain = probeGains[b.cycle]
	}
	if b.rate() == 0 {
		return 0 // nothing measured yet: the window alone limits
	}
	return gain * b.rate()
}
