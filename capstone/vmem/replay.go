package vmem

import "fmt"

// bits is the reference bits of a replay, as hardware would keep them.
type bits struct {
	ref    []bool
	pinned int
}

func (b *bits) Referenced(f int) bool { return b.ref[f] }
func (b *bits) Clear(f int)           { b.ref[f] = false }
func (b *bits) Pinned(f int) bool     { return f == b.pinned }

// Replay runs a string of page numbers through frames of memory under the
// named policy and returns how many references faulted. It is the policy and
// nothing else: no page table, no cache of translations.
func Replay(policy string, frames int, refs []int) (faults int, err error) {
	if frames < 1 {
		return 0, fmt.Errorf("vmem: need at least one frame, got %d", frames)
	}
	p, err := NewPolicy(policy, frames)
	if err != nil {
		return 0, err
	}
	where := map[int]int{} // page -> frame
	held := make([]int, frames)
	b := &bits{ref: make([]bool, frames), pinned: -1}
	used := 0
	for _, page := range refs {
		if f, ok := where[page]; ok {
			b.ref[f] = true
			p.Touch(f)
			continue
		}
		faults++
		var f int
		if used < frames {
			f = used
			used++
		} else {
			f = p.Victim(b)
			delete(where, held[f])
			p.Drop(f)
		}
		where[page], held[f] = f, page
		b.ref[f] = true
		p.Load(f)
	}
	return faults, nil
}

// ANCHOR: optimal

// Optimal is the fewest faults any policy could have on this string with
// this many frames: Belady's rule, to empty the frame whose page is next
// wanted furthest ahead, or never. It needs the future, so no system can run
// it; it is the line the others are measured against.
func Optimal(frames int, refs []int) (faults int, err error) {
	if frames < 1 {
		return 0, fmt.Errorf("vmem: need at least one frame, got %d", frames)
	}
	next := make([]int, len(refs)) // next[i]: when refs[i] is wanted again
	last := map[int]int{}
	for i := len(refs) - 1; i >= 0; i-- {
		if j, ok := last[refs[i]]; ok {
			next[i] = j
		} else {
			next[i] = len(refs)
		}
		last[refs[i]] = i
	}
	wanted := map[int]int{} // page in memory -> when it is wanted next
	for i, page := range refs {
		if _, ok := wanted[page]; !ok {
			faults++
			if len(wanted) == frames {
				far, victim := -1, 0
				for q, at := range wanted {
					if at > far || at == far && q < victim {
						far, victim = at, q
					}
				}
				delete(wanted, victim)
			}
		}
		wanted[page] = next[i]
	}
	return faults, nil
}

// ANCHOR_END: optimal
