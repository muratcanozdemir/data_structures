package oram

import "fmt"

// ANCHOR: store

// Store is what is not trusted: numbered buckets of bytes.
type Store interface {
	Read(bucket int) ([]byte, error)
	Write(bucket int, data []byte) error
}

// Seen is one thing a store saw.
type Seen struct {
	Write  bool
	Bucket int
}

// Memory is a store in memory that notes what is asked of it, as a curious
// server would.
type Memory struct {
	Buckets [][]byte
	Trace   []Seen
}

// ANCHOR_END: store

// NewMemory makes a store of n empty buckets.
func NewMemory(n int) *Memory { return &Memory{Buckets: make([][]byte, n)} }

// Read returns a bucket, nil if it was never written.
func (m *Memory) Read(bucket int) ([]byte, error) {
	if bucket < 0 || bucket >= len(m.Buckets) {
		return nil, fmt.Errorf("oram: no bucket %d", bucket)
	}
	m.Trace = append(m.Trace, Seen{false, bucket})
	return m.Buckets[bucket], nil
}

// Write replaces a bucket.
func (m *Memory) Write(bucket int, data []byte) error {
	if bucket < 0 || bucket >= len(m.Buckets) {
		return fmt.Errorf("oram: no bucket %d", bucket)
	}
	m.Trace = append(m.Trace, Seen{true, bucket})
	m.Buckets[bucket] = data
	return nil
}
