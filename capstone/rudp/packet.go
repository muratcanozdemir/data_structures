package rudp

import (
	"encoding/binary"
	"errors"
)

const (
	flagSYN  = 1 << iota // opens a connection
	flagACK              // the acknowledgement fields mean something
	flagFIN              // the end of the sender's stream
	flagRST              // there is no such connection
	flagPING             // asks for an answer, to learn whether the peer is there
)

const (
	// Payload is the most data in one packet: small enough to cross the
	// internet unfragmented.
	Payload    = 1200
	header     = 1 + 1 + 4 + 8 + 8 + 8 + 8 + 4 + 1
	maxRanges  = 4
	maxPacket  = header + maxRanges*16 + Payload
	version    = 1
	noSequence = ^uint64(0)
)

// span is a run of segments received, from first up to but not including end.
type span struct{ first, end uint64 }

type packet struct {
	flags byte
	id    uint32 // of the connection, chosen by whoever opened it
	// seq numbers the segments of a stream. transmission numbers every
	// sending of one, so that an acknowledgement says which copy arrived.
	seq, transmission uint64
	ack               uint64 // the first segment not yet received
	echo              uint64 // the transmission that prompted this, or noSequence
	window            uint32 // segments the receiver can take, from ack on
	have              []span // received beyond ack
	data              []byte
}

func (p packet) encode() []byte {
	b := make([]byte, 0, header+len(p.have)*16+len(p.data))
	b = append(b, version, p.flags)
	b = binary.BigEndian.AppendUint32(b, p.id)
	for _, n := range []uint64{p.seq, p.transmission, p.ack, p.echo} {
		b = binary.BigEndian.AppendUint64(b, n)
	}
	b = binary.BigEndian.AppendUint32(b, p.window)
	b = append(b, byte(len(p.have)))
	for _, s := range p.have {
		b = binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(b, s.first), s.end)
	}
	return append(b, p.data...)
}

var errMalformed = errors.New("rudp: malformed packet")

// decode reads a packet from the network, where anything can arrive. The
// result shares no memory with b.
func decode(b []byte) (packet, error) {
	if len(b) < header || b[0] != version {
		return packet{}, errMalformed
	}
	p := packet{flags: b[1], id: binary.BigEndian.Uint32(b[2:]),
		seq: binary.BigEndian.Uint64(b[6:]), transmission: binary.BigEndian.Uint64(b[14:]),
		ack: binary.BigEndian.Uint64(b[22:]), echo: binary.BigEndian.Uint64(b[30:]),
		window: binary.BigEndian.Uint32(b[38:])}
	ranges := int(b[42])
	b = b[header:]
	if ranges > maxRanges || len(b) < ranges*16 || len(b)-ranges*16 > Payload {
		return packet{}, errMalformed
	}
	for range ranges {
		s := span{binary.BigEndian.Uint64(b), binary.BigEndian.Uint64(b[8:])}
		if s.first >= s.end {
			return packet{}, errMalformed
		}
		p.have, b = append(p.have, s), b[16:]
	}
	if len(b) > 0 {
		p.data = append([]byte(nil), b...)
	}
	return p, nil
}
