# Capstone: many streams on one connection

[Reliable UDP](reliable_udp.md) builds what TCP gives: one ordered stream of
bytes. Put many requests down one such stream and a single lost packet stalls
them all, though it belonged to only one. This is **head-of-line blocking**.
`quicmux` avoids it with the transport ideas of QUIC (RFC 9000 and 9002).

## Run it

From `capstone/`:

```sh
go test -race ./quicmux
go run ./cmd/quicmux
```

```go
l, _ := quicmux.Listen("127.0.0.1:7000", quicmux.Options{})
c, _ := quicmux.Dial(ctx, "127.0.0.1:7000", quicmux.Options{})
s, _ := c.OpenStream()                 // no round trip
s.Write([]byte("hello"))
theirs, _ := server.AcceptStream(ctx)  // server from l.Accept
```

## Packets and frames

A packet has a number and a list of **frames**: pieces of streams, the
acknowledgement, new flow-control limits.

```go
{{#include ../capstone/quicmux/packet.go:frames}}
```

A packet number is never used twice. When data is lost it goes into a new packet,
so an acknowledgement is never ambiguous about which sending it answers, and
every one measures a round trip.

## Order, stream by stream

A piece of a stream says where in the stream it goes. The receiver holds what
arrives beyond a gap, for that stream alone:

```go
{{#include ../capstone/quicmux/stream.go:reassemble}}
```

In packets, the streams take turns, lost pieces first:

```go
{{#include ../capstone/quicmux/conn.go:fill}}
```

## Loss

A packet is given up when three later ones have been acknowledged, or when it is
clearly older than a round trip. If nothing at all comes back, a probe is sent
after a timeout that doubles each time.

```go
{{#include ../capstone/quicmux/conn.go:loss}}
```

How fast to send is decided by [the same Reno or BBR](reliable_udp.md) that
`rudp` uses.

## Flow control

A receiver that does not read must be able to stop the sender, on one stream
without stopping the others, and on all together so that many streams cannot
fill its memory:

```go
{{#include ../capstone/quicmux/conn.go:flow}}
```

A peer that sends beyond what it was offered is cut off.

```go
{{#include ../capstone/quicmux/conn.go:receive}}
```

## What it buys

500 messages of 2000 bytes, one every 5 ms, over a simulated 2 MB/s link with
40 ms each way (`go run ./cmd/quicmux`):

| Loss | | Mean wait | Half arrived in | 99% arrived in |
|---|---|---|---|---|
| 1% | streams | 52 ms | 43 ms | 150 ms |
| | one stream | 61 ms | 43 ms | 132 ms |
| 2% | streams | 54 ms | 43 ms | 152 ms |
| | one stream | 73 ms | 45 ms | 212 ms |
| 5% | streams | 62 ms | 43 ms | 230 ms |
| | one stream | 121 ms | 116 ms | 257 ms |

The gain is in the typical message: with streams it arrives as if nothing had
been lost, unless the loss was its own. The slowest few are those that did lose
a packet, and streams do not help them; at 1% loss they came out slightly worse.

## How it is checked

The state machine has no clock or socket, so whole runs are simulated, with the
same result for the same seed. Every message must arrive intact over links that
lose, reorder, duplicate and queue. Over real UDP, eight streams larger than
their windows are echoed through sockets that drop packets. Overlapping and
repeated pieces reassemble to the right bytes, a peer that breaks a limit is
cut off, and the packet decoder is fuzzed.

## What is left out

* **It is not QUIC on the wire, and has no TLS.** Real QUIC cannot be spoken
  without it. There is also no defence against spoofed addresses: run it only on
  a trusted network.
* The first data goes with the first packet, but with no replay protection.
* No stream resets, stream priorities or deadlines, and no connection migration.
* Every packet is acknowledged at once, without delayed acknowledgements.
* Closing a connection abandons what has not yet arrived.
