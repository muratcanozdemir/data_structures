package journalfs

import (
	"fmt"
	"math/rand/v2"
	"sync"
)

// BlockSize is the size of a block, and of the unit the device writes whole or
// not at all.
const BlockSize = 512

// Device is a disk of blocks, as the filesystem sees one: it takes writes into a
// cache and says nothing about their order, until Flush returns, and then
// everything written before it is on the platter. Crash shows what a power cut
// could leave, which is every write before the last Flush and any of those
// after it, in no promised order.
//
// This is the same idea as disk.Mem, one level down. Mem holds files, which can
// only grow at the end, and a filesystem must rewrite blocks in place.
type Device struct {
	mu      sync.Mutex
	blocks  [][]byte // as the platter has them; a block's slice is never changed
	pending []write  // since the last Flush
	hook    func(*Device)

	// What the device was asked to do, for the cost of a design.
	Reads, Writes, Flushes int
}

type write struct {
	n    int
	data []byte
}

// NewDevice returns a disk of n blocks of zeros.
func NewDevice(n int) *Device {
	d := &Device{blocks: make([][]byte, n)}
	zero := make([]byte, BlockSize)
	for i := range d.blocks {
		d.blocks[i] = zero
	}
	return d
}

// Len is the number of blocks.
func (d *Device) Len() int { return len(d.blocks) }

// Read returns block n as the device would give it now: the last write to it,
// whether or not it has been flushed.
func (d *Device) Read(n int) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Reads++
	for i := len(d.pending) - 1; i >= 0; i-- {
		if d.pending[i].n == n {
			return append([]byte(nil), d.pending[i].data...)
		}
	}
	return append([]byte(nil), d.blocks[n]...)
}

// Write puts data, which must be one block, at block n. It is in the cache, and
// may reach the platter at any time before the next Flush returns, or not at
// all if the power fails first.
func (d *Device) Write(n int, data []byte) {
	if len(data) != BlockSize || n < 0 || n >= len(d.blocks) {
		panic(fmt.Sprintf("journalfs: write of %d bytes to block %d of %d", len(data), n, len(d.blocks)))
	}
	d.mu.Lock()
	d.Writes++
	d.pending = append(d.pending, write{n, append([]byte(nil), data...)})
	hook := d.hook
	d.mu.Unlock()
	if hook != nil {
		hook(d)
	}
}

// Flush is a barrier: it returns when every write before it is on the platter.
func (d *Device) Flush() {
	d.mu.Lock()
	d.Flushes++
	for _, w := range d.pending {
		d.blocks[w.n] = w.data
	}
	d.pending = nil
	hook := d.hook
	d.mu.Unlock()
	if hook != nil {
		hook(d)
	}
}

// Observe makes the device call f after each write and each flush, with the
// device as it is then, so that a test can cut the power at every point. f must
// not write to d.
func (d *Device) Observe(f func(*Device)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hook = f
}

// ANCHOR: crash

// Crash returns the disk as it might be found after the power failed now. What
// was flushed is there. Of each write since, the platter may have taken it or
// not, whatever the others did, and a block is whole either way: the device
// does not write half of one.
func (d *Device) Crash(rng *rand.Rand) *Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	after := &Device{blocks: append([][]byte(nil), d.blocks...)}
	for _, w := range d.pending {
		if rng.IntN(2) == 0 {
			after.blocks[w.n] = w.data
		}
	}
	return after
}

// ANCHOR_END: crash

// Pending is the number of writes that a Crash may drop.
func (d *Device) Pending() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.pending)
}
