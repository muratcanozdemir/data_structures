// Package quicmux carries many independent streams over one connection on UDP,
// by the transport ideas of QUIC (RFC 9000 and 9002). What is lost on one
// stream holds up only that stream, not the others, as it would if they shared
// one ordered byte stream. Packets are numbered afresh every time, what is sent
// again is the data and not the packet, and there is flow control for each
// stream and for the whole.
//
// It takes its congestion control from package rudp. It is not QUIC on the wire
// and, unlike QUIC, has no encryption or authentication: run it only on a
// trusted network.
package quicmux
