package oram

import (
	"crypto/aes"
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"math/rand/v2"
)

// Config describes an ORAM.
type Config struct {
	Blocks    int
	BlockSize int // bytes
	Z         int // blocks to a bucket; 4 if zero
	// Keep is the most positions the client holds itself. Where there are more
	// blocks, their positions go into a smaller ORAM, and so on. Zero keeps
	// them all.
	Keep int
	// NewStore makes the store of each tree: Memory if nil.
	NewStore func(buckets int) Store
}

// packed is how many positions go in a block of a position map.
const packed = 16

// block is a block the client holds for now.
type block struct {
	leaf uint32
	data []byte
}

// ORAM is the client's side. It is not safe for concurrent use: two accesses at
// once would be two paths that could be told apart.
type ORAM struct {
	blocks, size, z int
	levels          int // of edges from root to leaf
	store           Store
	seal            cipher.AEAD
	random          *rand.Rand

	stash map[int]block
	most  int // the most the stash has held between accesses

	positions []uint32 // leaf+1 of each block, 0 if it has none; or
	inner     *ORAM    // the ORAM that holds them
	broken    error
}

// ErrTampered means a bucket is not as it was written.
var ErrTampered = errors.New("oram: a bucket has been changed")

// New makes an ORAM whose blocks are all zeros.
func New(c Config) (*ORAM, error) {
	if c.Z == 0 {
		c.Z = 4
	}
	if c.Blocks < 1 || c.Blocks > 1<<24 || c.BlockSize < 1 || c.BlockSize > 1<<16 || c.Z < 1 || c.Z > 16 || c.Keep < 0 {
		return nil, fmt.Errorf("oram: %d blocks of %d bytes, %d to a bucket, keeping %d", c.Blocks, c.BlockSize, c.Z, c.Keep)
	}
	if c.NewStore == nil {
		c.NewStore = func(n int) Store { return NewMemory(n) }
	}
	var secret [48]byte
	crand.Read(secret[:]) // never fails
	key, err := aes.NewCipher(secret[:16])
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(key)
	if err != nil {
		return nil, err
	}
	o := &ORAM{blocks: c.Blocks, size: c.BlockSize, z: c.Z, levels: bits.Len(uint(c.Blocks - 1)), seal: seal,
		random: rand.New(rand.NewChaCha8([32]byte(secret[16:]))), stash: map[int]block{}}
	o.store = c.NewStore(2<<o.levels - 1)
	switch {
	case c.Keep == 0 || c.Blocks <= c.Keep:
		o.positions = make([]uint32, c.Blocks)
	default:
		inner := c
		inner.Blocks, inner.BlockSize = (c.Blocks+packed-1)/packed, 4*packed
		if o.inner, err = New(inner); err != nil {
			return nil, err
		}
	}
	return o, nil
}

// node is the bucket at a level of the path to a leaf; the root is level 0.
func (o *ORAM) node(leaf uint32, level int) int {
	return 1<<level - 1 + int(leaf>>(o.levels-level))
}

// ANCHOR: position

// move gives a block a new random leaf and returns the one it had. A block
// never touched has none, and any path will do to look for it, so long as it is
// as random as the rest.
func (o *ORAM) move(id int, to uint32) (from uint32, err error) {
	var had uint32
	if o.inner == nil {
		had, o.positions[id] = o.positions[id], to+1
	} else {
		// Reading the old position and writing the new is one access of the
		// inner ORAM.
		err = o.inner.access(id/packed, func(data []byte) {
			entry := data[4*(id%packed):]
			had = binary.LittleEndian.Uint32(entry)
			binary.LittleEndian.PutUint32(entry, to+1)
		})
	}
	if had == 0 {
		return o.leaf(), err
	}
	return had - 1, err
}

func (o *ORAM) leaf() uint32 { return o.random.Uint32N(1 << o.levels) }

// ANCHOR_END: position

// ANCHOR: access

// access is every read and write: change is given the block's bytes to read or
// alter. From outside it is one path read and the same path written.
func (o *ORAM) access(id int, change func(data []byte)) error {
	if o.broken != nil {
		return o.broken
	}
	accesses.Inc()
	to := o.leaf()
	from, err := o.move(id, to)
	if err == nil {
		err = o.read(from)
	}
	if err == nil {
		b, ok := o.stash[id]
		if !ok {
			b.data = make([]byte, o.size)
		}
		b.leaf = to
		change(b.data)
		o.stash[id] = b
		err = o.write(from)
	}
	if err != nil {
		// Some of the path may be written and some not: nothing more can be
		// trusted to be where it should.
		o.broken = err
		return err
	}
	o.most = max(o.most, len(o.stash))
	return nil
}

// read takes every block on the path to a leaf into the stash.
func (o *ORAM) read(leaf uint32) error {
	for level := range o.levels + 1 {
		if err := o.open(o.node(leaf, level)); err != nil {
			return err
		}
	}
	return nil
}

// write fills the path again from the stash, deepest first, with any block
// whose own path passes through the bucket. What finds no room stays in the
// stash. That it stays small, with 4 blocks to a bucket, is the theorem that
// makes all this work.
func (o *ORAM) write(leaf uint32) error {
	for level := o.levels; level >= 0; level-- {
		here := o.node(leaf, level)
		var ids []int
		for id, b := range o.stash {
			if o.node(b.leaf, level) == here {
				ids = append(ids, id)
				if len(ids) == o.z {
					break
				}
			}
		}
		if err := o.close(here, ids); err != nil {
			return err
		}
	}
	return nil
}

// ANCHOR_END: access

// ANCHOR: bucket

// A slot is the block's number plus one, its leaf, and its bytes. An empty slot
// is zeros, and is encrypted like any other, so buckets cannot be told apart.
func (o *ORAM) slot() int { return 8 + o.size }

// close encrypts the blocks into a bucket. The bucket's number is bound to the
// ciphertext, so that the store cannot move one bucket to another's place.
func (o *ORAM) close(bucket int, ids []int) error {
	plain := make([]byte, o.z*o.slot())
	for i, id := range ids {
		s := plain[i*o.slot():]
		binary.LittleEndian.PutUint32(s, uint32(id+1))
		binary.LittleEndian.PutUint32(s[4:], o.stash[id].leaf)
		copy(s[8:], o.stash[id].data)
		delete(o.stash, id)
	}
	where := binary.LittleEndian.AppendUint64(nil, uint64(bucket))
	return o.store.Write(bucket, o.seal.Seal(nil, nil, plain, where))
}

func (o *ORAM) open(bucket int) error {
	sealed, err := o.store.Read(bucket)
	if err != nil || sealed == nil {
		return err // nil: never written, so empty
	}
	plain, err := o.seal.Open(nil, nil, sealed, binary.LittleEndian.AppendUint64(nil, uint64(bucket)))
	if err != nil || len(plain) != o.z*o.slot() {
		return fmt.Errorf("%w: number %d", ErrTampered, bucket)
	}
	for i := range o.z {
		s := plain[i*o.slot() : (i+1)*o.slot()]
		if id := binary.LittleEndian.Uint32(s); id != 0 {
			o.stash[int(id-1)] = block{binary.LittleEndian.Uint32(s[4:]), s[8:]}
		}
	}
	return nil
}

// ANCHOR_END: bucket

func (o *ORAM) check(id int) error {
	if id < 0 || id >= o.blocks {
		return fmt.Errorf("oram: no block %d of %d", id, o.blocks)
	}
	return nil
}

// Read returns a block.
func (o *ORAM) Read(id int) ([]byte, error) {
	if err := o.check(id); err != nil {
		return nil, err
	}
	out := make([]byte, o.size)
	if err := o.access(id, func(data []byte) { copy(out, data) }); err != nil {
		return nil, err
	}
	return out, nil
}

// Write replaces a block; a shorter value is filled up with zeros.
func (o *ORAM) Write(id int, value []byte) error {
	if err := o.check(id); err != nil {
		return err
	}
	if len(value) > o.size {
		return fmt.Errorf("oram: %d bytes into a block of %d", len(value), o.size)
	}
	return o.access(id, func(data []byte) {
		clear(data)
		copy(data, value)
	})
}

// Stats is what an ORAM and those under it hold and do.
type Stats struct {
	Trees     int // the data's, and one for each level of position map
	Buckets   int // in the path or paths of one access, read and written
	Bytes     int // sent and received by one access
	Stash     int // the most blocks left over after any access
	Positions int // held by the client itself
}

// Stats reports them.
func (o *ORAM) Stats() Stats {
	// A nonce and a tag go with each bucket.
	path := o.levels + 1
	s := Stats{Trees: 1, Buckets: path, Bytes: 2 * path * (o.z*o.slot() + o.seal.Overhead()), Stash: o.most, Positions: len(o.positions)}
	if o.inner != nil {
		in := o.inner.Stats()
		s.Trees += in.Trees
		s.Buckets += in.Buckets
		s.Bytes += in.Bytes
		s.Stash = max(s.Stash, in.Stash)
		s.Positions = in.Positions
	}
	return s
}
