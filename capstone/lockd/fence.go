package lockd

import "sync"

// ANCHOR: fence

// Fence guards a resource that a lock protects. The lock service cannot stop a
// holder that paused past its lease from writing; the resource can, by refusing
// any token older than one it has already seen.
type Fence struct {
	mu     sync.Mutex
	newest uint64
}

// Do runs write if token is current, and reports whether it did.
func (f *Fence) Do(token uint64, write func()) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if token < f.newest {
		return false
	}
	f.newest = token
	write()
	return true
}

// ANCHOR_END: fence
