// Command quicmux shows why a transport carries many streams. It sends a
// message every few milliseconds across a simulated link that loses packets,
// each on a stream of its own and then all down one stream, and reports how long
// the messages waited.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/quicmux"
	"github.com/muratcanozdemir/data_structures/capstone/rudp"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	messages := flag.Int("messages", 500, "messages to send, up to 1000")
	delay := flag.Duration("delay", 40*time.Millisecond, "of the link, one way")
	flag.Parse()
	if err := command(*messages, *delay, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "quicmux:", err)
		os.Exit(1)
	}
}

const (
	size  = 2000
	every = 5 * time.Millisecond
)

func command(messages int, delay time.Duration, w io.Writer) error {
	if delay < 0 {
		return fmt.Errorf("a delay of %v", delay)
	}
	fmt.Fprintf(w, "%d messages of %d bytes, one every %v, %v each way, 2 MB/s\n\n", messages, size, every, delay)
	fmt.Fprintf(w, "  %-6s %-10s %9s %9s %9s\n", "loss", "carried", "mean", "half in", "99% in")
	for _, loss := range []float64{0, 0.01, 0.02, 0.05} {
		link := rudp.Link{Rate: 2e6, Delay: delay, Queue: 200, Loss: loss}
		for _, one := range []bool{false, true} {
			r, err := quicmux.Simulate(link, rudp.BBR, quicmux.Workload{Messages: messages, Size: size, Every: every, OneStream: one}, 1)
			if err != nil {
				return err
			}
			var sum time.Duration
			for _, d := range r.Waits {
				sum += d
			}
			slices.Sort(r.Waits)
			name := "streams"
			if one {
				name = "one stream"
			}
			at := func(p int) time.Duration { return r.Waits[(len(r.Waits)-1)*p/100].Round(time.Millisecond) }
			fmt.Fprintf(w, "  %-6s %-10s %9v %9v %9v\n", fmt.Sprintf("%.0f%%", 100*loss), name,
				(sum / time.Duration(len(r.Waits))).Round(time.Millisecond), at(50), at(99))
		}
	}
	return nil
}
