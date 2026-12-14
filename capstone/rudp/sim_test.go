package rudp

import (
	"bytes"
	"math/rand/v2"
	"testing"
	"time"
)

func payload(size int) []byte {
	rng := rand.New(rand.NewPCG(3, 4))
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(rng.Uint32())
	}
	return data
}

var controllers = map[string]func() Controller{"reno": Reno, "bbr": BBR}

// Whatever the path loses, reorders or repeats, the stream arrives whole.
func TestDeliversThroughAnything(t *testing.T) {
	for name, control := range controllers {
		for seed := range uint64(40) {
			rng := rand.New(rand.NewPCG(seed, 9))
			link := Link{Rate: []float64{0, 1e5, 1e6}[rng.IntN(3)], Delay: time.Duration(1+rng.IntN(50)) * time.Millisecond,
				Queue: []int{0, 5, 50}[rng.IntN(3)], Loss: rng.Float64() * 0.2, Reorder: rng.Float64() * 0.3,
				Duplicate: rng.Float64() * 0.1}
			data := payload(rng.IntN(200_000))
			got, run, err := Simulate(link, control, data, seed)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%s, seed %d, %+v: %d of %d bytes, %v (%+v)", name, seed, link, len(got), len(data), err, run)
			}
		}
	}
}

func TestSameSeedSameRun(t *testing.T) {
	link := Link{Rate: 1e6, Delay: 10 * time.Millisecond, Queue: 20, Loss: 0.02, Reorder: 0.1}
	data := payload(300_000)
	for name, control := range controllers {
		_, a, errA := Simulate(link, control, data, 5)
		_, b, errB := Simulate(link, control, data, 5)
		if a != b || errA != nil || errB != nil {
			t.Error(name, a, b, errA, errB)
		}
	}
}

// goodput is the share of the link a transfer used.
func goodput(t *testing.T, link Link, control func() Controller) (float64, Run) {
	t.Helper()
	data := payload(4 << 20)
	got, run, err := Simulate(link, control, data, 1)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	return float64(len(data)) / run.Took.Seconds() / link.Rate, run
}

// The two controllers part ways where loss does not come from congestion.
func TestCongestionControl(t *testing.T) {
	// A megabyte a second, 40 ms round trip, so 33 packets fill the path.
	clean := Link{Rate: 1e6, Delay: 20 * time.Millisecond, Queue: 100}
	lossy := clean
	lossy.Loss = 0.02
	renoClean, renoQueue := goodput(t, clean, Reno)
	bbrClean, bbrQueue := goodput(t, clean, BBR)
	renoLossy, _ := goodput(t, lossy, Reno)
	bbrLossy, _ := goodput(t, lossy, BBR)
	t.Logf("clean: reno %.0f%% (queued %v), bbr %.0f%% (queued %v); 2%% loss: reno %.0f%%, bbr %.0f%%",
		100*renoClean, renoQueue.Queued, 100*bbrClean, bbrQueue.Queued, 100*renoLossy, 100*bbrLossy)
	if renoClean < 0.85 || bbrClean < 0.85 {
		t.Error("a clean link is not filled")
	}
	if bbrQueue.Queued > renoQueue.Queued/2 {
		t.Error("BBR keeps as long a queue as Reno")
	}
	if renoLossy > 0.6 || bbrLossy < 0.75 {
		t.Error("loss did not tell them apart")
	}
}

// A reader that stops makes the sender stop, and reading again restarts it,
// even if the news of the room is lost.
func TestFlowControl(t *testing.T) {
	a, b := newMachine(1, Reno(), true), newMachine(1, Reno(), false)
	var now time.Duration
	lose := false
	exchange := func(rounds int) {
		for range rounds {
			for _, p := range a.send(now) {
				b.receive(now, p)
			}
			for _, p := range b.send(now) {
				if !lose {
					a.receive(now, p)
				}
			}
			now += 10 * time.Millisecond
		}
	}
	data := payload(3 * bufferSegments * Payload)
	written := 0
	for range 2000 {
		written += a.write(data[written:])
		exchange(1)
	}
	if len(b.readable) != bufferSegments || written != 2*bufferSegments*Payload || a.err != nil {
		t.Fatalf("receiver holds %d segments, sender took %d bytes, %v", len(b.readable), written, a.err)
	}
	exchange(20_000) // a long silence is not a dead peer
	if a.err != nil {
		t.Fatal(a.err)
	}
	var got []byte
	buffer := make([]byte, 4096)
	drain := func() {
		for n, _ := b.read(buffer); n > 0; n, _ = b.read(buffer) {
			got = append(got, buffer[:n]...)
		}
	}
	lose = true // including the update that says there is room again
	drain()
	exchange(1)
	lose = false
	for range 5000 {
		written += a.write(data[written:])
		exchange(1)
		drain()
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("%d of %d bytes", len(got), len(data))
	}
}

func TestSilentPeerIsGivenUp(t *testing.T) {
	a := newMachine(1, Reno(), true)
	var now time.Duration
	sent := 0
	for a.err == nil {
		sent += len(a.send(now))
		if now = max(now+time.Millisecond, a.wake()); now > time.Hour && a.err == nil {
			t.Fatal("still trying")
		}
	}
	if a.err != errGone || sent != attempts+1 || now < 30*time.Second {
		t.Error(a.err, sent, now)
	}
}

// idlePair is two connected machines with nothing to say, over a path that
// loses the given share of packets. It returns a function that lets time pass.
func idlePair(a, b *machine, loss float64) (pass func(time.Duration), packets *int) {
	var now time.Duration
	rng := rand.New(rand.NewPCG(1, 2))
	packets = new(int)
	exchange := func() {
		ends := []*machine{a, b}
		for i := range ends {
			for _, p := range ends[i].send(now) {
				*packets++
				if rng.Float64() >= loss || !ends[1-i].established {
					ends[1-i].receive(now, p)
				}
			}
		}
	}
	return func(d time.Duration) {
		for end := now + d; now < end; now += 10 * time.Millisecond {
			exchange()
		}
	}, packets
}

func TestKeepAlive(t *testing.T) {
	// An idle connection stays up, however lossy the path, and costs little.
	for _, loss := range []float64{0, 0.3} {
		a, b := newMachine(1, Reno(), true), newMachine(1, Reno(), false)
		pass, packets := idlePair(a, b, loss)
		pass(time.Hour)
		if a.err != nil || b.err != nil || *packets > 4*int(time.Hour/keepAlive) {
			t.Fatalf("loss %v: %v, %v after %d packets", loss, a.err, b.err, *packets)
		}
		// A peer that vanishes is noticed.
		gone := newMachine(2, Reno(), false) // hears nothing that is meant for b
		passAlone, _ := idlePair(a, gone, 0)
		passAlone(30 * time.Second)
		if a.err != nil {
			t.Fatal("given up too soon:", a.err)
		}
		passAlone(2 * time.Hour)
		if a.err != errGone {
			t.Error("a vanished peer went unnoticed:", a.err)
		}
	}
	// Unless asking is turned off.
	a, b := newMachine(1, Reno(), true), newMachine(1, Reno(), false)
	a.keepAlive, b.keepAlive = -1, -1
	pass, packets := idlePair(a, b, 0)
	pass(time.Minute)
	sent := *packets
	pass(time.Hour)
	if *packets != sent || a.wake() != never {
		t.Error("sent", *packets-sent, "packets while idle")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(packet{flags: flagACK, id: 7, seq: 1, have: []span{{3, 5}}, data: []byte("x")}.encode())
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := decode(b)
		if err != nil {
			return
		}
		if again := p.encode(); !bytes.Equal(again, b) {
			t.Fatalf("%x became %x", b, again)
		}
		// And nothing it can say breaks either end.
		for _, m := range []*machine{newMachine(p.id, Reno(), true), newMachine(p.id, BBR(), false)} {
			m.receive(0, packet{flags: flagSYN, id: p.id, window: 10})
			m.receive(0, packet{flags: flagSYN | flagACK, id: p.id, window: 10})
			m.write(make([]byte, 5000))
			m.send(0)
			m.receive(time.Millisecond, p)
			m.send(2 * time.Millisecond)
			m.read(make([]byte, 100))
		}
	})
}
