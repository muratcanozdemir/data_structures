// Command netcompare measures how fast data gets across a network with TCP and
// with rudp. On its own it runs both ends over the loopback interface; a fair
// comparison needs a worse network than that, which rudp/netem.sh makes.
//
//	go run ./cmd/netcompare                      # over loopback
//	go run ./cmd/netcompare -sim                 # Reno and BBR on a simulated link
//	netcompare -serve 10.0.0.2:9000              # one end here,
//	netcompare -to 10.0.0.2:9000                 # the other there
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/rudp"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

var controllers = map[string]func() rudp.Controller{"reno": rudp.Reno, "bbr": rudp.BBR}

func main() {
	defer telemetry.Report()
	size := flag.Int("size", 8, "MiB to send")
	serveAt := flag.String("serve", "", "only receive, at this address")
	to := flag.String("to", "", "only send, to a -serve at this address")
	protocols := flag.String("protocols", "tcp,reno,bbr", "what to send with")
	label := flag.String("label", "", "name printed for TCP")
	sim := flag.Bool("sim", false, "compare Reno and BBR on a simulated link instead")
	flag.Parse()
	var err error
	switch {
	case *sim:
		err = simulate(*size << 20)
	case *serveAt != "":
		if err = serve(*serveAt); err == nil {
			select {} // until killed
		}
	default:
		at := *to
		if at == "" {
			at = "127.0.0.1:9753"
			if err = serve(at); err != nil {
				break
			}
		}
		for protocol := range strings.SplitSeq(*protocols, ",") {
			if err = send(at, protocol, *label, *size<<20); err != nil {
				break
			}
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}

// serve receives at an address over both TCP and UDP.
func serve(at string) error {
	tcp, err := net.Listen("tcp", at)
	if err != nil {
		return err
	}
	udp, err := rudp.Listen(at, rudp.Options{})
	if err != nil {
		return err
	}
	for _, listener := range []net.Listener{tcp, udp} {
		go func() {
			for {
				c, err := listener.Accept()
				if err != nil {
					return
				}
				go receive(c)
			}
		}()
	}
	return nil
}

// receive takes a length and that many bytes, and answers when it has them.
func receive(c net.Conn) {
	defer c.Close()
	var length [8]byte
	if _, err := io.ReadFull(c, length[:]); err != nil {
		return
	}
	if _, err := io.CopyN(io.Discard, c, int64(binary.BigEndian.Uint64(length[:]))); err == nil {
		c.Write([]byte{1})
	}
}

func send(at, protocol, label string, size int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	began := time.Now()
	var c net.Conn
	var err error
	name := "rudp " + protocol
	switch control := controllers[protocol]; {
	case protocol == "tcp":
		if name = label; name == "" {
			name = "tcp"
		}
		c, err = (&net.Dialer{}).DialContext(ctx, "tcp", at)
	case control != nil:
		c, err = rudp.Dial(ctx, at, rudp.Options{Control: control})
	default:
		return fmt.Errorf("unknown protocol %q", protocol)
	}
	if err != nil {
		return err
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	data := binary.BigEndian.AppendUint64(nil, uint64(size))
	if _, err := c.Write(append(data, make([]byte, size)...)); err != nil {
		return err
	}
	var done [1]byte
	if _, err := io.ReadFull(c, done[:]); err != nil {
		return errors.Join(errors.New(name+": no word that it arrived"), err)
	}
	took := time.Since(began)
	again := ""
	if r, ok := c.(*rudp.Conn); ok {
		again = fmt.Sprintf("  %d segments sent again", r.Retransmitted())
	}
	fmt.Printf("%-12s %7.2f Mbit/s  %6.2fs%s\n", name, float64(size)*8/1e6/took.Seconds(), took.Seconds(), again)
	return nil
}

// simulate prints what each controller gets from links of different kinds. It
// takes no real time and gives the same numbers everywhere.
func simulate(size int) error {
	data := make([]byte, size)
	fmt.Println("10 Mbit/s, 40 ms round trip, a queue of 100 packets:")
	for _, loss := range []float64{0, 0.001, 0.01, 0.02, 0.05} {
		for _, name := range []string{"reno", "bbr"} {
			link := rudp.Link{Rate: 1.25e6, Delay: 20 * time.Millisecond, Queue: 100, Loss: loss}
			_, run, err := rudp.Simulate(link, controllers[name], data, 1)
			if err != nil {
				return err
			}
			fmt.Printf("  loss %4.1f%%  %-4s %6.2f Mbit/s  queued %6.1f ms  %d segments sent again\n", 100*loss, name,
				float64(size)*8/1e6/run.Took.Seconds(), float64(run.Queued)/float64(time.Millisecond), run.Retransmitted)
		}
	}
	return nil
}
