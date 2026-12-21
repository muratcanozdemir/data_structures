package calvin

import (
	"slices"
)

// A partition is one shard of one replica: its keys, its lock table, and the
// transactions it has taken from the log and not yet finished. Every replica
// has the same partitions, and a partition talks only to the other partitions
// of its own replica.
type partition struct {
	r     *replica
	id    int
	data  map[string][]byte
	locks *lockTable
	live  map[uint64]*activeTxn // by position in the log
}

// activeTxn is a transaction at a partition that has a key there.
type activeTxn struct {
	ord         uint64
	txn         Txn
	parts       []int // every partition with a key of the transaction
	writers     []int // those with a key it writes: they run it
	localReads  []string
	localWrites []string
	locked      bool
	got         map[int]map[string]*[]byte // what the other partitions read
}

func newPartition(r *replica, id int) *partition {
	return &partition{r: r, id: id, data: map[string][]byte{}, locks: newLockTable(), live: map[uint64]*activeTxn{}}
}

// admit takes the next transaction of the log. A partition that has no key of
// it takes no part, and needs to hear nothing about it.
func (p *partition) admit(ord uint64, t Txn) {
	n := len(p.r.parts)
	a := &activeTxn{ord: ord, txn: t, got: map[int]map[string]*[]byte{}}
	seen := map[int]bool{}
	for _, k := range t.Reads {
		o := p.r.c.place(k, n)
		seen[o] = true
		if o == p.id {
			a.localReads = append(a.localReads, k)
		}
	}
	wrote := map[int]bool{}
	for _, k := range t.Writes {
		o := p.r.c.place(k, n)
		seen[o], wrote[o] = true, true
		if o == p.id {
			a.localWrites = append(a.localWrites, k)
		}
	}
	if len(seen) == 0 {
		seen[0] = true // no keys: partition 0 runs it, so that it still has a place in the order
	}
	if !seen[p.id] {
		return
	}
	for o := range seen {
		a.parts = append(a.parts, o)
	}
	slices.Sort(a.parts)
	for o := range wrote {
		a.writers = append(a.writers, o)
	}
	slices.Sort(a.writers)
	if len(a.writers) == 0 {
		a.writers = a.parts[:1] // a transaction that only reads still needs one to answer
	}
	p.live[ord] = a
	if p.locks.acquire(ord, a.localReads, a.localWrites) > 0 {
		lockWait.Inc()
		p.r.c.stats.LockWaits++
		return
	}
	p.advance(ord)
}

// ANCHOR: advance
// advance moves a transaction on once it holds its locks: it reads what it has,
// sends that to the partitions that will run the transaction, and runs it
// when it has heard from all the others.
func (p *partition) advance(ord uint64) {
	queue := []uint64{ord}
	for len(queue) > 0 {
		ord := queue[0]
		queue = queue[1:]
		a := p.live[ord]
		if a == nil {
			continue
		}
		if !a.locked {
			a.locked = true
			mine := map[string]*[]byte{}
			for _, k := range append(slices.Clone(a.localReads), a.localWrites...) {
				mine[k] = p.read(k)
			}
			for _, w := range a.writers {
				if w != p.id {
					p.r.c.send(packet{to: p.r.id, inc: p.r.inc, read: &readMsg{Ord: ord, From: p.id, To: w, Values: mine}})
					remote.Inc()
					p.r.c.stats.RemoteReads++
				}
			}
			a.got[p.id] = mine
		}
		if !slices.Contains(a.writers, p.id) {
			// Nothing here to write, and nobody to answer: what this partition
			// had to give is sent, so it lets go.
			queue = append(queue, p.finish(a)...)
			continue
		}
		if len(a.got) < len(a.parts) {
			continue
		}
		queue = append(queue, p.execute(a)...)
	}
}

// ANCHOR_END: advance

// onRead takes the values another partition read for a transaction.
func (p *partition) onRead(m *readMsg) {
	a := p.live[m.Ord]
	if a == nil {
		return
	}
	a.got[m.From] = m.Values
	if a.locked {
		p.advance(m.Ord)
	}
}

// execute runs the procedure with everything it declared, keeps the writes
// that belong here, and lets go of the locks. It returns the transactions that
// the locks released.
func (p *partition) execute(a *activeTxn) []uint64 {
	values := map[string]*[]byte{}
	for _, vs := range a.got {
		for k, v := range vs {
			values[k] = v
		}
	}
	t := a.txn
	res, writes := run(p.r.c.cfg.Procs[t.Proc], &t, values)
	if res.Committed {
		for _, k := range a.localWrites {
			w, ok := writes[k]
			switch {
			case !ok:
			case w.del:
				delete(p.data, k)
			default:
				p.data[k] = w.val
			}
		}
	}
	if a.writers[0] == p.id {
		p.r.c.report(t.ID, res, p.r.id)
		switch {
		case res.Committed:
			txns.Inc("committed")
		case res.Restart:
			txns.Inc("restart")
		default:
			txns.Inc("aborted")
		}
	}
	return p.finish(a)
}

func (p *partition) finish(a *activeTxn) []uint64 {
	delete(p.live, a.ord)
	return p.locks.release(a.ord)
}

func (p *partition) read(k string) *[]byte {
	v, ok := p.data[k]
	if !ok {
		return nil
	}
	return &v
}
