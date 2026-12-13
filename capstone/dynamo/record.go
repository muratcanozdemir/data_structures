package dynamo

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"maps"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/crdt"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

// ANCHOR: version
// Version is one value of a key. Dot names the write that made it and Past is
// what its writer had seen: a version is obsolete once another's Past covers it.
// This "dotted version vector" tells apart concurrent writes that went through
// the same node, which plain vector clocks cannot.
type Version struct {
	Dot     vclock.Dot
	Past    vclock.Clock
	Value   []byte
	Deleted bool
}

// ANCHOR_END: version

// Record is everything a replica holds for one key: either versions of a value,
// or a counter.
type Record struct {
	Versions []Version
	Counter  *crdt.PNCounter
}

// Context is what a reader has seen, to be passed back with its next write.
func (r Record) Context() vclock.Clock {
	context := vclock.Clock{}
	for _, v := range r.Versions {
		context = context.Merge(v.Past).With(v.Dot)
	}
	return context
}

// Values returns the live values. More than one means concurrent writes that
// the application has to reconcile.
func (r Record) Values() [][]byte {
	var values [][]byte
	for _, v := range r.Versions {
		if !v.Deleted {
			values = append(values, v.Value)
		}
	}
	return values
}

// Merge combines two replicas' records. It is commutative, associative and
// idempotent, so replicas converge however messages arrive.
func Merge(a, b Record) Record {
	byDot := map[vclock.Dot]Version{}
	for _, v := range slices.Concat(a.Versions, b.Versions) {
		byDot[v.Dot] = v
	}
	var out Record
	for dot, v := range byDot {
		obsolete := false
		for other, w := range byDot {
			obsolete = obsolete || (other != dot && w.Past.Covers(dot))
		}
		if !obsolete {
			out.Versions = append(out.Versions, v)
		}
	}
	slices.SortFunc(out.Versions, func(x, y Version) int {
		return cmp.Or(cmp.Compare(x.Dot.Node, y.Dot.Node), cmp.Compare(x.Dot.Counter, y.Dot.Counter))
	})
	for _, r := range []Record{a, b} {
		if r.Counter != nil {
			if out.Counter == nil {
				c := crdt.NewPNCounter()
				out.Counter = &c
			}
			out.Counter.Merge(*r.Counter)
		}
	}
	return out
}

// size is roughly the number of bytes the record takes in a message.
func (r Record) size() int {
	size := 0
	for _, v := range r.Versions {
		size += len(v.Value) + 16*len(v.Past) + 32
	}
	if r.Counter != nil {
		size += 16 * (len(r.Counter.Up) + len(r.Counter.Down))
	}
	return size
}

// digest is the same for equal records. Gob orders maps randomly, so the fields
// are written out in a fixed order instead.
func (r Record) digest() [sha256.Size]byte {
	var b bytes.Buffer
	clock := func(c map[string]uint64) {
		for _, node := range slices.Sorted(maps.Keys(c)) {
			fmt.Fprintf(&b, "%q=%d,", node, c[node])
		}
		b.WriteByte(';')
	}
	for _, v := range r.Versions {
		// The length keeps the value, written as it is, from running into what follows.
		fmt.Fprintf(&b, "%q:%d:%t:%d:", v.Dot.Node, v.Dot.Counter, v.Deleted, len(v.Value))
		b.Write(v.Value)
		clock(v.Past)
	}
	if r.Counter != nil {
		clock(r.Counter.Up)
		clock(r.Counter.Down)
	}
	return sha256.Sum256(b.Bytes())
}

func encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(value)
	return buffer.Bytes(), err
}

func decode(data []byte, into any) error {
	return gob.NewDecoder(bytes.NewReader(data)).Decode(into)
}
