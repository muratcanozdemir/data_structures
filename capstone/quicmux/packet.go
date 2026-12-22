package quicmux

import (
	"encoding/binary"
	"errors"
)

const (
	version = 1
	header  = 1 + 4 + 8 // version, connection, packet number
	// maxData is the most stream data in one frame, so that any frame fits in
	// any packet again.
	maxData    = 1150
	maxPacket  = 1232 // small enough to cross the internet unfragmented
	streamHead = 1 + 4 + 8 + 2
	maxRanges  = 16
)

const (
	frameHello = iota + 1 // from the one who opens, until answered
	framePing             // asks to be acknowledged
	frameAck
	frameStream
	frameFin // a stream frame that ends its stream
	frameMaxData
	frameMaxStreamData
	frameClose
)

// chunk is a piece of a stream. It is what is sent again when lost.
type chunk struct {
	stream uint32
	offset uint64
	data   []byte
	fin    bool
}

// span is a run of packet numbers, from first up to but not including end.
type span struct{ first, end uint64 }

type streamLimit struct {
	stream uint32
	limit  uint64
}

type packet struct {
	id        uint32 // of the connection
	number    uint64
	hello     bool
	ping      bool
	close     bool
	acked     []span // newest first
	chunks    []chunk
	maxData   uint64 // 0: not said
	maxStream []streamLimit
}

// eliciting reports whether the packet must be acknowledged: all but those that
// only acknowledge.
func (p *packet) eliciting() bool {
	return p.hello || p.ping || len(p.chunks) > 0 || p.maxData > 0 || len(p.maxStream) > 0
}

// size is the length of the encoded packet.
func (p *packet) size() int {
	n := header
	if p.hello {
		n++
	}
	if p.ping {
		n++
	}
	if p.close {
		n++
	}
	if len(p.acked) > 0 {
		n += 2 + 16*len(p.acked)
	}
	for _, c := range p.chunks {
		n += streamHead + len(c.data)
	}
	if p.maxData > 0 {
		n += 9
	}
	return n + 13*len(p.maxStream)
}

// ANCHOR: frames

// encode writes a packet: a header, then frames one after another.
func (p *packet) encode() []byte {
	be := binary.BigEndian
	b := make([]byte, 0, p.size())
	b = be.AppendUint64(be.AppendUint32(append(b, version), p.id), p.number)
	if p.hello {
		b = append(b, frameHello)
	}
	if p.ping {
		b = append(b, framePing)
	}
	if p.close {
		b = append(b, frameClose)
	}
	if len(p.acked) > 0 {
		b = append(b, frameAck, byte(len(p.acked)))
		for _, s := range p.acked {
			b = be.AppendUint64(be.AppendUint64(b, s.first), s.end)
		}
	}
	if p.maxData > 0 {
		b = be.AppendUint64(append(b, frameMaxData), p.maxData)
	}
	for _, m := range p.maxStream {
		b = be.AppendUint64(be.AppendUint32(append(b, frameMaxStreamData), m.stream), m.limit)
	}
	for _, c := range p.chunks {
		kind := byte(frameStream)
		if c.fin {
			kind = frameFin
		}
		b = be.AppendUint64(be.AppendUint32(append(b, kind), c.stream), c.offset)
		b = append(be.AppendUint16(b, uint16(len(c.data))), c.data...)
	}
	return b
}

// ANCHOR_END: frames

var errMalformed = errors.New("quicmux: malformed packet")

// decode reads a packet from the network, where anything can arrive. The result
// shares no memory with b.
func decode(b []byte) (packet, error) {
	be := binary.BigEndian
	if len(b) < header || len(b) > maxPacket || b[0] != version {
		return packet{}, errMalformed
	}
	p := packet{id: be.Uint32(b[1:]), number: be.Uint64(b[5:])}
	b = b[header:]
	// take returns the next n bytes, or nil if there are not so many.
	take := func(n int) []byte {
		if len(b) < n {
			return nil
		}
		out := b[:n]
		b = b[n:]
		return out
	}
	for len(b) > 0 {
		kind := take(1)[0]
		switch kind {
		case frameHello:
			p.hello = true
		case framePing:
			p.ping = true
		case frameClose:
			p.close = true
		case frameAck:
			count := take(1)
			if count == nil || count[0] > maxRanges {
				return packet{}, errMalformed
			}
			for range count[0] {
				r := take(16)
				if r == nil || be.Uint64(r) >= be.Uint64(r[8:]) {
					return packet{}, errMalformed
				}
				p.acked = append(p.acked, span{be.Uint64(r), be.Uint64(r[8:])})
			}
		case frameMaxData:
			v := take(8)
			if v == nil {
				return packet{}, errMalformed
			}
			p.maxData = be.Uint64(v)
		case frameMaxStreamData:
			v := take(12)
			if v == nil {
				return packet{}, errMalformed
			}
			p.maxStream = append(p.maxStream, streamLimit{be.Uint32(v), be.Uint64(v[4:])})
		case frameStream, frameFin:
			h := take(streamHead - 1)
			if h == nil {
				return packet{}, errMalformed
			}
			c := chunk{stream: be.Uint32(h), offset: be.Uint64(h[4:]), fin: kind == frameFin}
			n := int(be.Uint16(h[12:]))
			data := take(n)
			// An offset near the top of its range would wrap round.
			if n > maxData || data == nil || c.offset > 1<<62 {
				return packet{}, errMalformed
			}
			c.data = append([]byte(nil), data...)
			p.chunks = append(p.chunks, c)
		default:
			return packet{}, errMalformed
		}
	}
	return p, nil
}
