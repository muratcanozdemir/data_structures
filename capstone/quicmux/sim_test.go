package quicmux

import (
	"slices"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/rudp"
)

func mean(d []time.Duration) time.Duration {
	var sum time.Duration
	for _, v := range d {
		sum += v
	}
	return sum / time.Duration(len(d))
}

// Every message arrives whole, whatever the link does to the packets.
func TestSimulate(t *testing.T) {
	links := map[string]rudp.Link{
		"clean":      {Delay: 10 * time.Millisecond},
		"lossy":      {Rate: 1e6, Delay: 20 * time.Millisecond, Queue: 30, Loss: 0.05},
		"disorder":   {Delay: 20 * time.Millisecond, Reorder: 0.3, Duplicate: 0.2},
		"very bad":   {Rate: 2e5, Delay: 50 * time.Millisecond, Queue: 10, Loss: 0.3, Reorder: 0.2, Duplicate: 0.1},
		"no delay":   {Loss: 0.1},
		"tiny queue": {Rate: 1e6, Delay: 5 * time.Millisecond, Queue: 2},
	}
	for name, link := range links {
		for seed := range uint64(2) {
			for _, control := range []func() rudp.Controller{rudp.Reno, rudp.BBR} {
				for _, w := range []Workload{
					{Messages: 30, Size: 5000, Every: 5 * time.Millisecond},
					{Messages: 30, Size: 5000, OneStream: true},
					// More than the windows of a stream and of the connection.
					{Messages: 6, Size: sendBuffer},
					{Messages: 6, Size: sendBuffer, OneStream: true},
				} {
					if (name == "very bad" || name == "no delay" || seed > 0) && w.Size > 5000 {
						continue // slow to simulate, and shows nothing more
					}
					r, err := Simulate(link, control, w, seed)
					if err != nil {
						t.Fatalf("%s, seed %d, %+v: %v", name, seed, w, err)
					}
					if slices.Min(r.Waits) < link.Delay {
						t.Fatalf("%s: a message took %v", name, slices.Min(r.Waits))
					}
					if link.Loss == 0 && link.Queue == 0 && link.Reorder == 0 && r.Resent != 0 {
						t.Fatalf("%s: %d resent with nothing lost", name, r.Resent)
					}
				}
			}
		}
	}
}

// The point of it all: with streams, a lost packet delays its own message, and
// down one stream it delays every message behind it.
func TestHeadOfLine(t *testing.T) {
	link := rudp.Link{Rate: 2e6, Delay: 40 * time.Millisecond, Queue: 200, Loss: 0.02}
	var streams, one time.Duration
	for seed := range uint64(5) {
		for _, oneStream := range []bool{false, true} {
			r, err := Simulate(link, rudp.BBR, Workload{Messages: 200, Size: 2000, Every: 5 * time.Millisecond, OneStream: oneStream}, seed)
			if err != nil {
				t.Fatal(err)
			}
			if oneStream {
				one += mean(r.Waits) / 5
			} else {
				streams += mean(r.Waits) / 5
			}
		}
	}
	t.Logf("mean wait: %v with streams, %v down one", streams, one)
	if streams*5 > one*4 {
		t.Errorf("streams wait %v, one stream %v", streams, one)
	}
}

func TestSameSeed(t *testing.T) {
	link := rudp.Link{Rate: 1e6, Delay: 20 * time.Millisecond, Loss: 0.05, Reorder: 0.1}
	w := Workload{Messages: 50, Size: 3000, Every: time.Millisecond}
	a, err1 := Simulate(link, rudp.BBR, w, 7)
	b, err2 := Simulate(link, rudp.BBR, w, 7)
	if err1 != nil || err2 != nil || !slices.Equal(a.Waits, b.Waits) || a.Resent != b.Resent {
		t.Fatal("two runs of one seed differ", err1, err2)
	}
}

func TestBadWorkload(t *testing.T) {
	for _, w := range []Workload{{}, {Messages: 1}, {Messages: maxStreams + 1, Size: 1}, {Messages: 1, Size: 1, Every: -1}} {
		if _, err := Simulate(rudp.Link{}, rudp.Reno, w, 1); err == nil {
			t.Error(w)
		}
	}
	// A link that loses everything.
	if _, err := Simulate(rudp.Link{Loss: 1}, rudp.Reno, Workload{Messages: 1, Size: 1}, 1); err != errGone {
		t.Error(err)
	}
}
