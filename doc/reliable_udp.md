# Capstone: reliable transport over UDP

> **Patterns:** [lost packet](patterns.md#recover-from-a-lost-packet), [flow control](patterns.md#do-not-overrun-a-slow-receiver)

UDP delivers a datagram or does not, in any order, and says nothing either way.
This builds on it what TCP offers: a stream of bytes that arrives whole and in
order, from a sender that neither swamps the receiver nor the network. Its
connections are Go's `net.Conn`, so an HTTP server runs over it unchanged.

## Architecture

```text
 net.Conn, net.Listener      goroutines, one UDP socket, deadlines
        │
    the protocol             a pure state machine: packets and time in, packets out
        │
   congestion control        Reno or BBR
```

The protocol has no goroutine, clock or socket, like [`raft`](raft.md) here. So
the tests run it over a simulated link in simulated time, where a transfer under
any amount of loss takes milliseconds and repeats exactly.

## Run it

From `capstone/`:

```sh
go run ./cmd/netcompare          # TCP, Reno and BBR over loopback
go run ./cmd/netcompare -sim     # Reno and BBR on a simulated link
```

## Noticing loss

Every segment of the stream has a number, and every *sending* of one has another.
An acknowledgement gives the first segment still missing, the ranges held beyond
it, and which sending it answers. So a retransmission is never mistaken for the
original when timing a round trip, and a segment is lost once something sent
three sendings after it has arrived, however often it has been resent:

```go
{{#include ../capstone/rudp/machine.go:ack}}
```

If nothing at all comes back, a timer runs out. It is set from the measured
round trip and its variation, as RFC 6298 describes, and doubles each time.

## A peer that says nothing

A connection with nothing to send has no timer running, so its peer could
vanish and it would wait for ever. After 15 seconds of silence it pings: a packet
that does nothing but ask for an answer.

```go
{{#include ../capstone/rudp/machine.go:ping}}
```

The pings back off as retransmissions do, so on a short path a peer is given up about 50 seconds
after the first goes unanswered, and a short outage is forgiven. A peer that has
restarted answers with a reset at once. `Options.KeepAlive` changes the interval
or turns it off.

## Three limits on sending

```go
{{#include ../capstone/rudp/machine.go:send}}
```

- **Flow control** is the receiver's limit: it says how much it has room for. A
  full receiver is asked again now and then, since the news that it has room
  may be lost.
- **The congestion window** is how much may be unacknowledged in the network.
- **Pacing** spaces segments out, so that a window does not leave in one burst.

## Reno and BBR

Reno takes a lost packet to mean a full queue, and halves its window:

```go
{{#include ../capstone/rudp/control.go:reno}}
```

On a link that loses packets for other reasons, it keeps halving for nothing.
BBR ignores loss. It measures the fastest rate at which data has been delivered
and the shortest round trip seen, and sends at that rate with about that much in
flight:

```go
{{#include ../capstone/rudp/control.go:bbr}}
```

On a simulated link of 10 Mbit/s with a 40 ms round trip, sending 8 MiB:

| Loss | Reno | BBR |
|---|---|---|
| none | 9.50 Mbit/s, queue 64 ms | 9.48 Mbit/s, queue 7 ms |
| 0.1% | 8.70 | 9.46 |
| 1% | 3.34 | 9.38 |
| 2% | 2.08 | 9.27 |
| 5% | 1.22 | 8.82 |

With no loss both fill the link, but Reno only finds its limit by filling the
queue until it overflows, and everything behind that queue waits.

## Compared with TCP

The simulator says nothing about whether this holds up next to the real thing.
`rudp/netem.sh` joins two network namespaces by a link that Linux's `netem`
slows and damages, and sends 4 MiB across it with the kernel's TCP and with this.
One run of the CI job, at 10 Mbit/s with a 40 ms round trip, in Mbit/s:

| Loss | TCP Reno | TCP CUBIC | TCP BBR | rudp Reno | rudp BBR |
|---|---|---|---|---|---|
| none | 9.12 | 9.22 | 9.22 | 9.00 | 8.97 |
| 0.1% | 9.22 | 9.22 | 9.22 | 9.00 | 8.97 |
| 1% | 4.48 | 5.76 | 9.10 | 4.32 | 8.91 |
| 2% | 2.63 | 3.58 | 9.14 | 2.67 | 8.81 |
| 5% | 2.05 | 1.25 | 8.75 | 1.26 | 8.54 |

The choice of congestion control matters far more than whose code carries it
out. The one wide gap is Reno at 5% loss, where the kernel does much better, for
reasons not yet tracked down. With a single run of each, and losses
falling differently every time, small differences mean nothing. This also says
nothing about processor cost: at 10 Mbit/s neither is working hard.

## Testing

- Transfers in the simulator under random loss, reordering, duplication and
  short queues, with both controllers, must arrive byte for byte.
- A receiver that stops reading must stop the sender, and be resumed even if the
  update saying so is lost.
- An idle connection must survive an hour of a lossy path, and notice a peer
  that stops answering.
- The packet decoder is fuzzed, and whatever it accepts is fed to a connection.
- Over real sockets that drop and delay packets: streams both ways, deadlines,
  closing, resets and HTTP.

## Assumptions and choices

**What it assumes**

- Nobody on the path is hostile. A packet is believed if its connection number and address match.
- A damaged datagram is caught by UDP's checksum.

**Beyond the basic algorithm**

- Selective acknowledgement, loss detection that also catches lost retransmissions, pacing, and two kinds of congestion control.

**Choices made**

- **Segments are numbered, not bytes.** A segment is sent again as it was, which is simpler than splitting the stream anew.
- **Every data packet is acknowledged**, without the delay TCP uses to save packets.
- **A simplified BBR, version 1**, with no response to loss or to explicit congestion marks. It can crowd out a Reno flow sharing a queue.

## Limitations

- No encryption or authentication, and no protection against floods of openings.
- A segment holds 1200 bytes; larger paths are not discovered.
- The windows are fixed at 1024 segments, which caps a long, fast path.
- Every packet costs a system call, and the sender's queue is scanned for each
  acknowledgement. The kernel's TCP is far cheaper on a fast network.

The source is in
[`capstone/rudp`](https://github.com/muratcanozdemir/data_structures/tree/main/capstone/rudp).
