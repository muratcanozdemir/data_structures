package calvin

import "slices"

// lockTable is the deterministic lock manager. Ordinary lock managers grant
// whoever asks first, so the order they pick depends on timing. This one is
// asked for a transaction's locks all at once, and in the order of the log,
// and it queues every request in the order it came. So a lock is granted to
// the transactions that want it in the order of the log, and whatever the
// timing, two transactions that conflict run in that order.
type lockTable struct {
	queues map[string][]*request
	held   map[uint64][]string // keys with a request from this transaction
	need   map[uint64]int      // requests of a transaction not yet granted
}

type request struct {
	ord       uint64
	exclusive bool
	granted   bool
}

func newLockTable() *lockTable {
	return &lockTable{queues: map[string][]*request{}, held: map[uint64][]string{}, need: map[uint64]int{}}
}

// ANCHOR: acquire
// acquire queues the transaction's requests: writes exclusive, reads shared.
// It returns how many are not yet granted, and so whether it must wait.
func (l *lockTable) acquire(ord uint64, reads, writes []string) int {
	mode := map[string]bool{}
	for _, k := range reads {
		if _, ok := mode[k]; !ok {
			mode[k] = false
		}
	}
	for _, k := range writes {
		mode[k] = true
	}
	keys := make([]string, 0, len(mode))
	for k := range mode {
		keys = append(keys, k)
	}
	slices.Sort(keys) // not needed for correctness, but a run can then be repeated
	for _, k := range keys {
		ex := mode[k]
		q := l.queues[k]
		r := &request{ord: ord, exclusive: ex}
		l.queues[k] = append(q, r)
		l.held[ord] = append(l.held[ord], k)
		if grantable(l.queues[k], len(q)) {
			r.granted = true
		} else {
			l.need[ord]++
		}
	}
	return l.need[ord]
}

// ANCHOR_END: acquire

// grantable says whether the request at position i can be granted: nothing is
// ahead of it, or it and everything ahead of it only read.
func grantable(q []*request, i int) bool {
	if q[i].exclusive {
		return i == 0
	}
	for _, r := range q[:i] {
		if r.exclusive {
			return false
		}
	}
	return true
}

// release gives up all of a transaction's locks. It returns the transactions
// that now hold everything they asked for.
func (l *lockTable) release(ord uint64) (ready []uint64) {
	keys := l.held[ord]
	delete(l.held, ord)
	delete(l.need, ord)
	for _, k := range keys {
		q := l.queues[k]
		for i, r := range q {
			if r.ord == ord {
				q = append(q[:i:i], q[i+1:]...)
				break
			}
		}
		if len(q) == 0 {
			delete(l.queues, k)
			continue
		}
		l.queues[k] = q
		for i, r := range q {
			if r.granted {
				continue
			}
			if !grantable(q, i) {
				break
			}
			r.granted = true
			if l.need[r.ord]--; l.need[r.ord] == 0 {
				ready = append(ready, r.ord)
			}
		}
	}
	return ready
}

// waiting returns how many transactions have locks they are still waiting for.
func (l *lockTable) waiting() int {
	n := 0
	for _, c := range l.need {
		if c > 0 {
			n++
		}
	}
	return n
}
