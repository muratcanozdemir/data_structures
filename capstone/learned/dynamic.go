package learned

import "slices"

// Dynamic is a set of keys that takes insertions, which a PGM cannot: new keys
// wait in a small sorted buffer beside the index, and when the buffer has
// grown to an eighth of the index, both are merged and the lines are fitted
// again. This is how the PGM paper's own dynamic version works, in a simpler
// form (it keeps a logarithmic series of indexes, so that a merge never
// rebuilds all of them).
type Dynamic struct {
	eps  int
	base *PGM
	buf  []uint64
}

// NewDynamic returns an empty set whose lines may be off by eps positions.
func NewDynamic(eps int) (*Dynamic, error) {
	base, err := NewPGM(nil, eps)
	if err != nil {
		return nil, err
	}
	return &Dynamic{eps: eps, base: base}, nil
}

// Len is the number of keys.
func (d *Dynamic) Len() int { return d.base.Len() + len(d.buf) }

// Contains tells whether key is in the set.
func (d *Dynamic) Contains(key uint64) bool {
	if _, ok := d.base.Search(key); ok {
		return true
	}
	_, ok := slices.BinarySearch(d.buf, key)
	return ok
}

// Insert adds key, and tells whether it was new.
func (d *Dynamic) Insert(key uint64) bool {
	if d.Contains(key) {
		return false
	}
	i, _ := slices.BinarySearch(d.buf, key)
	d.buf = slices.Insert(d.buf, i, key)
	if len(d.buf) >= max(32, d.base.Len()/8) {
		d.merge()
	}
	return true
}

func (d *Dynamic) merge() {
	merges.Inc()
	old := d.base.keys
	all := make([]uint64, 0, len(old)+len(d.buf))
	i, j := 0, 0
	for i < len(old) || j < len(d.buf) {
		if j == len(d.buf) || i < len(old) && old[i] < d.buf[j] {
			all = append(all, old[i])
			i++
		} else {
			all = append(all, d.buf[j])
			j++
		}
	}
	base, err := NewPGM(all, d.eps)
	if err != nil { // the keys were checked as they came in
		panic(err)
	}
	d.base, d.buf = base, d.buf[:0]
}

// Ascend calls fn for each key from the first not below from, in order, until
// fn returns false.
func (d *Dynamic) Ascend(from uint64, fn func(key uint64) bool) {
	pos, _ := d.base.Search(from)
	keys := d.base.keys[pos:]
	buf := d.buf[func() int { i, _ := slices.BinarySearch(d.buf, from); return i }():]
	for len(keys) > 0 || len(buf) > 0 {
		var k uint64
		if len(buf) == 0 || len(keys) > 0 && keys[0] < buf[0] {
			k, keys = keys[0], keys[1:]
		} else {
			k, buf = buf[0], buf[1:]
		}
		if !fn(k) {
			return
		}
	}
}

// Buffered is the number of keys waiting to be merged.
func (d *Dynamic) Buffered() int { return len(d.buf) }

// Index is the index over the merged keys.
func (d *Dynamic) Index() *PGM { return d.base }
