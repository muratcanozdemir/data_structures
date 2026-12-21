package epaxos

import (
	"math/rand/v2"
	"slices"
)

// record is what a replica keeps of an instance. It survives a crash.
type record struct {
	status   Status
	attrs    Attrs
	promised Ballot // no lower ballot is answered
	accepted Ballot // under which attrs were taken
	asSent   bool   // attrs are what the instance's own replica proposed
}

type phase uint8

const (
	preAccepting phase = iota + 1
	preparing
	trying
	accepting
)

// drive is what a replica keeps of an instance while it is trying to get it
// committed. A crash loses it.
type drive struct {
	phase  phase
	ballot Ballot
	attrs  Attrs
	age    int
	heard  map[int]Message // replies in this phase, by sender

	recovery  bool   // the ballot is not the instance's own first one
	committed []bool // preAccepting: rows whose dependency someone knows is committed
	outside   map[int]bool
}

// replica runs the protocol. It is driven by step and tick, and leaves what it
// wants sent in out.
type replica struct {
	id, n int
	cfg   *Config
	stats *Stats

	// Kept through a crash.
	rows  []map[int]*record
	byKey []map[string][]int // the slots of each row that hold a command on a key, in order
	seqs  map[string]int     // the highest sequence number seen on a key
	top   []int              // the highest slot seen in each row, or -1

	// Lost in a crash.
	drives map[Instance]*drive
	waited map[Instance]int // how long an unfinished instance has been left alone
	tries  map[Instance]int
	out    []Message
	exec   executor
}

func newReplica(id int, cfg *Config, stats *Stats) *replica {
	r := &replica{id: id, n: cfg.Replicas, cfg: cfg, stats: stats, seqs: map[string]int{}}
	for range r.n {
		r.rows = append(r.rows, map[int]*record{})
		r.byKey = append(r.byKey, map[string][]int{})
		r.top = append(r.top, -1)
	}
	r.restart()
	return r
}

// restart forgets everything that is not in the log.
func (r *replica) restart() {
	r.drives = map[Instance]*drive{}
	r.waited = map[Instance]int{}
	r.tries = map[Instance]int{}
	r.out = nil
	r.exec = newExecutor(r.n)
}

// f is how many replicas may stop.
func (r *replica) f() int { return (r.n - 1) / 2 }

// fastOthers is how many replicas besides the leader must agree with it for a
// command to be committed in one round trip.
func (r *replica) fastOthers() int { return r.f() + (r.f()+1)/2 - 1 }

func (r *replica) rec(i Instance) *record {
	c := r.rows[i.Replica][i.Slot]
	if c == nil {
		c = &record{promised: Ballot{Replica: i.Replica}}
		r.rows[i.Replica][i.Slot] = c
	}
	r.top[i.Replica] = max(r.top[i.Replica], i.Slot)
	return c
}

// hold writes attributes into the log and keeps the indexes up to date.
func (r *replica) hold(i Instance, st Status, a Attrs, b Ballot, asSent bool) {
	c := r.rec(i)
	if c.status != None && c.attrs.Cmd.Op != Noop && c.attrs.Cmd.Key != a.Cmd.Key {
		row := r.byKey[i.Replica]
		row[c.attrs.Cmd.Key] = slices.DeleteFunc(row[c.attrs.Cmd.Key], func(s int) bool { return s == i.Slot })
	}
	c.status, c.attrs, c.accepted, c.asSent = st, a.clone(), b, asSent
	if a.Cmd.Op != Noop {
		slots := r.byKey[i.Replica][a.Cmd.Key]
		if at, found := slices.BinarySearch(slots, i.Slot); !found {
			r.byKey[i.Replica][a.Cmd.Key] = slices.Insert(slots, at, i.Slot)
		}
		r.seqs[a.Cmd.Key] = max(r.seqs[a.Cmd.Key], a.Seq)
	}
}

// attributes adds to a what this replica knows of the commands that interfere
// with the one in instance i.
func (r *replica) attributes(i Instance, a Attrs) Attrs {
	a = a.clone()
	if a.Cmd.Op == Noop {
		return a
	}
	for row := range r.n {
		slots := r.byKey[row][a.Cmd.Key]
		end := len(slots)
		if row == i.Replica { // later commands of the same row come after this one
			end, _ = slices.BinarySearch(slots, i.Slot)
		}
		if end > 0 {
			a.Deps[row] = max(a.Deps[row], slots[end-1])
		}
	}
	// Higher than every command on the key that this replica holds, and not
	// only those named: in a cycle of dependencies the number alone keeps a
	// command after one that finished before it was sent.
	a.Seq = max(a.Seq, r.seqs[a.Cmd.Key]+1)
	return a
}

func (r *replica) noDeps() []int { return slices.Repeat([]int{-1}, r.n) }

func (r *replica) send(to int, m Message) {
	m.From, m.To = r.id, to
	m.Attrs = m.Attrs.clone()
	r.out = append(r.out, m)
}

func (r *replica) broadcast(m Message) {
	for to := range r.n {
		if to != r.id {
			r.send(to, m)
		}
	}
}

// propose takes a new command into the next slot of this replica's row.
func (r *replica) propose(cmd Command) Instance {
	i := Instance{r.id, r.top[r.id] + 1}
	a := r.attributes(i, Attrs{Cmd: cmd, Deps: r.noDeps()})
	b := Ballot{Replica: r.id}
	r.hold(i, PreAccepted, a, b, true)
	r.preAccept(i, a, b, false)
	return i
}

func (r *replica) preAccept(i Instance, a Attrs, b Ballot, recovery bool) {
	d := &drive{phase: preAccepting, ballot: b, attrs: a, recovery: recovery,
		heard: map[int]Message{}, committed: make([]bool, r.n)}
	r.drives[i] = d
	for row, s := range a.Deps {
		d.committed[row] = s < 0 || r.isCommitted(Instance{row, s})
	}
	r.broadcast(Message{Kind: PreAccept, Inst: i, Ballot: b, Attrs: a})
	r.afterPreAccept(i, d, false)
}

func (r *replica) isCommitted(i Instance) bool {
	c := r.rows[i.Replica][i.Slot]
	return c != nil && c.status == Committed
}

// ANCHOR: fast
// afterPreAccept decides whether the replies are enough: for the fast path,
// for the Paxos round, or not yet for either.
func (r *replica) afterPreAccept(i Instance, d *drive, late bool) {
	same, merged := 0, d.attrs.clone()
	for _, m := range d.heard {
		if m.AsSent {
			same++
		}
		merged.Seq = max(merged.Seq, m.Attrs.Seq)
		for row, s := range m.Attrs.Deps {
			merged.Deps[row] = max(merged.Deps[row], s)
		}
	}
	// The fast path: enough replicas hold exactly what was proposed, and every
	// command depended on is known to be committed.
	if !d.recovery && !r.cfg.noFastPath && same >= r.fastOthers() && !slices.Contains(d.committed, false) {
		commits.Inc("fast")
		r.stats.Fast++
		r.commit(i, d.attrs)
		return
	}
	if len(d.heard) < r.f() {
		return
	}
	// Give the fast path up once it cannot happen, or has had its time.
	changed := len(d.heard) - same
	hopeless := changed > r.n-1-r.fastOthers() || len(d.heard) == r.n-1
	if d.recovery || r.cfg.noFastPath || hopeless || late {
		r.accept(i, merged, d.ballot, d.recovery)
	}
}

// ANCHOR_END: fast

func (r *replica) accept(i Instance, a Attrs, b Ballot, recovery bool) {
	r.drives[i] = &drive{phase: accepting, ballot: b, attrs: a.clone(), recovery: recovery, heard: map[int]Message{}}
	r.hold(i, Accepted, a, b, false)
	r.broadcast(Message{Kind: Accept, Inst: i, Ballot: b, Attrs: a})
}

func (r *replica) commit(i Instance, a Attrs) {
	r.learn(i, a)
	delete(r.drives, i)
	r.broadcast(Message{Kind: Commit, Inst: i, Attrs: a})
}

func (r *replica) learn(i Instance, a Attrs) {
	c := r.rec(i)
	if c.status == Committed {
		return
	}
	r.hold(i, Committed, a, c.promised, false)
	delete(r.waited, i)
	delete(r.tries, i)
}

// recover takes an unfinished instance over, under a ballot of its own.
func (r *replica) recover(i Instance) {
	recoveries.Inc()
	r.stats.Recoveries++
	c := r.rec(i)
	b := Ballot{Round: c.promised.Round + 1, Replica: r.id}
	c.promised = b
	d := &drive{phase: preparing, ballot: b, recovery: true, heard: map[int]Message{}}
	d.heard[r.id] = r.report(i)
	r.drives[i] = d
	r.broadcast(Message{Kind: Prepare, Inst: i, Ballot: b})
}

// report is this replica's answer to a Prepare.
func (r *replica) report(i Instance) Message {
	c := r.rec(i)
	return Message{Kind: PrepareReply, From: r.id, Inst: i, Ballot: c.promised,
		Status: c.status, Attrs: c.attrs.clone(), Accepted: c.accepted, AsSent: c.asSent}
}

// decide is the heart of recovery: with the answers of a majority, find what
// the instance may already have been committed with, and finish that.
func (r *replica) decide(i Instance, d *drive) {
	var accepted, known *Message
	holders := []int{}
	_, leaderHeard := d.heard[i.Replica]
	for from := range r.n { // in order, so that a run can be repeated
		m, ok := d.heard[from]
		if !ok {
			continue
		}
		switch {
		case m.Status == Committed:
			outcomes.Inc("committed")
			r.commit(i, m.Attrs)
			return
		case m.Status == Accepted:
			if accepted == nil || accepted.Accepted.Less(m.Accepted) {
				accepted = &m
			}
		case m.Status == PreAccepted:
			if known == nil || m.AsSent {
				known = &m
			}
			if m.AsSent && from != i.Replica {
				holders = append(holders, from)
			}
		}
	}
	if accepted != nil {
		outcomes.Inc("accepted")
		r.accept(i, accepted.Attrs, d.ballot, true)
		return
	}
	// A fast commit needed fastOthers copies of the proposal. If the leader
	// answered, it has not committed and now cannot; otherwise count who could
	// have held a copy.
	d.outside = map[int]bool{}
	for from := range d.heard {
		if from != i.Replica && !slices.Contains(holders, from) {
			d.outside[from] = true
		}
	}
	if known == nil {
		outcomes.Inc("noop")
		r.accept(i, Attrs{Deps: r.noDeps()}, d.ballot, true)
		return
	}
	if leaderHeard || !r.mayBeFast(d) {
		r.again(i, d, known.Attrs.Cmd)
		return
	}
	d.phase, d.attrs, d.age = trying, known.Attrs, 0
	d.heard = map[int]Message{}
	for _, h := range holders {
		d.heard[h] = Message{OK: true}
	}
	if !slices.Contains(holders, r.id) {
		d.heard[r.id] = r.try(i, d.attrs, d.ballot)
	}
	for to := range r.n {
		if _, heard := d.heard[to]; !heard && to != r.id {
			r.send(to, Message{Kind: TryPreAccept, Inst: i, Ballot: d.ballot, Attrs: d.attrs})
		}
	}
	r.afterTry(i, d)
}

// ANCHOR: fastq
// mayBeFast reports whether, leaving out the replicas known not to have held
// the proposal, enough remain to have made a fast quorum.
func (r *replica) mayBeFast(d *drive) bool { return r.n-1-len(d.outside) >= r.fastOthers() }

// ANCHOR_END: fastq

// again starts the instance over: nothing was committed, so any attributes
// that a majority has added to will do.
func (r *replica) again(i Instance, d *drive, cmd Command) {
	outcomes.Inc("again")
	a := r.attributes(i, Attrs{Cmd: cmd, Deps: r.noDeps()})
	r.hold(i, PreAccepted, a, d.ballot, false)
	r.preAccept(i, a, d.ballot, true)
}

// try takes proposed attributes if no command that this replica holds is left
// unordered with them.
func (r *replica) try(i Instance, a Attrs, b Ballot) Message {
	reply := Message{Kind: TryPreAcceptReply, From: r.id, Inst: i, Ballot: b}
	c := r.rec(i)
	if c.status == PreAccepted && c.asSent && c.attrs.equal(a) {
		reply.OK = true
		return reply
	}
	if c.status >= Accepted { // being decided another way: a later recovery will see it
		return reply
	}
	if !r.cfg.blindRecovery {
		for row := range r.n {
			slots := r.byKey[row][a.Cmd.Key]
			from, _ := slices.BinarySearch(slots, a.Deps[row]+1)
			for _, s := range slots[from:] {
				other := Instance{row, s}
				o := r.rows[row][s]
				if other == i || o.attrs.covers(i) {
					continue
				}
				reply.Blocked, reply.Conflict, reply.Decided = true, other, o.status == Committed
				if reply.Decided {
					return reply
				}
			}
		}
		if reply.Blocked {
			return reply
		}
	}
	r.hold(i, PreAccepted, a, b, true)
	reply.OK = true
	return reply
}

func (r *replica) afterTry(i Instance, d *drive) {
	ok := 0
	for _, m := range d.heard {
		if m.OK {
			ok++
		}
	}
	if ok >= r.f()+1 {
		outcomes.Inc("tried")
		r.accept(i, d.attrs, d.ballot, true)
		return
	}
	for from := range r.n {
		m := d.heard[from] // the zero Message of a silent replica blocks nothing
		if !m.Blocked {
			continue
		}
		if m.Decided {
			r.again(i, d, d.attrs.Cmd) // a fast commit would have been ordered with it
			return
		}
		// Neither the replica with the conflict nor the one that proposed that
		// command can have taken this proposal unchanged.
		d.outside[from] = true
		if m.Conflict.Replica != i.Replica {
			d.outside[m.Conflict.Replica] = true
		}
	}
	if !r.mayBeFast(d) {
		r.again(i, d, d.attrs.Cmd)
	}
	// Otherwise the command in the way must be decided first. It has a timeout
	// of its own, and this recovery will be run again after it.
}

// step takes one message.
func (r *replica) step(m Message) {
	if m.Kind == Sync {
		for row, s := range m.Top {
			r.top[row] = max(r.top[row], s)
		}
		return
	}
	i := m.Inst
	c := r.rec(i)
	d := r.drives[i]
	switch m.Kind {
	case Commit:
		r.learn(i, m.Attrs)
		delete(r.drives, i)
		return
	case PreAccept, Accept, Prepare, TryPreAccept:
		if c.status == Committed {
			r.send(m.From, Message{Kind: Commit, Inst: i, Attrs: c.attrs})
			return
		}
		if m.Ballot.Less(c.promised) {
			r.send(m.From, Message{Kind: Reject, Inst: i, Ballot: c.promised})
			return
		}
		c.promised = m.Ballot
		if d != nil && d.ballot.Less(m.Ballot) {
			delete(r.drives, i)
		}
		delete(r.waited, i) // someone is working on it
	default: // a reply
		if d == nil || m.Kind != Reject && m.Ballot != d.ballot {
			return
		}
	}
	switch m.Kind {
	case PreAccept:
		r.onPreAccept(m, c)
	case PreAcceptReply:
		if d.phase != preAccepting {
			return
		}
		d.heard[m.From] = m
		for row, ok := range m.Committed {
			d.committed[row] = d.committed[row] || ok
		}
		r.afterPreAccept(i, d, d.age >= r.cfg.FastWait)
	case Accept:
		r.hold(i, Accepted, m.Attrs, m.Ballot, false)
		r.send(m.From, Message{Kind: AcceptReply, Inst: i, Ballot: m.Ballot})
	case AcceptReply:
		if d.phase != accepting {
			return
		}
		d.heard[m.From] = m
		if len(d.heard) >= r.f() {
			if !d.recovery {
				commits.Inc("slow")
				r.stats.Slow++
			}
			r.commit(i, d.attrs)
		}
	case Prepare:
		r.send(m.From, r.report(i))
	case PrepareReply:
		if d.phase != preparing {
			return
		}
		d.heard[m.From] = m
		if len(d.heard) == r.f()+1 {
			r.decide(i, d)
		}
	case TryPreAccept:
		r.send(m.From, r.try(i, m.Attrs, m.Ballot))
	case TryPreAcceptReply:
		if d.phase != trying {
			return
		}
		d.heard[m.From] = m
		r.afterTry(i, d)
	case Reject:
		if d.ballot.Less(m.Ballot) {
			c.promised = m.Ballot
			delete(r.drives, i)
		}
	}
}

func (r *replica) onPreAccept(m Message, c *record) {
	i := m.Inst
	switch {
	case c.status == Accepted:
		return // past this stage
	case c.status == PreAccepted && c.accepted == m.Ballot:
		// A copy of a message already answered: answer the same again.
	default:
		a := r.attributes(i, m.Attrs)
		asSent := a.equal(m.Attrs) && m.Ballot.Round == 0
		r.hold(i, PreAccepted, a, m.Ballot, asSent)
	}
	committed := make([]bool, r.n)
	for row, s := range m.Attrs.Deps {
		committed[row] = s < 0 || r.isCommitted(Instance{row, s})
	}
	r.send(m.From, Message{Kind: PreAcceptReply, Inst: i, Ballot: m.Ballot,
		Attrs: c.attrs, AsSent: c.asSent, Committed: committed})
}

// tick lets time pass: it gives up on a fast path that is slow to come, and
// takes over instances that have been left unfinished.
func (r *replica) tick() {
	for row := range r.n {
		for s := r.exec.done[row]; s <= r.top[row]; s++ {
			i := Instance{row, s}
			if r.isCommitted(i) {
				continue
			}
			if d := r.drives[i]; d != nil {
				d.age++
				if d.phase == preAccepting && d.age >= r.cfg.FastWait {
					r.afterPreAccept(i, d, true)
					if r.drives[i] != d {
						continue
					}
				}
				if d.age < r.patience(i) {
					continue
				}
				delete(r.drives, i)
				r.tries[i]++
				r.recover(i)
				continue
			}
			r.waited[i]++
			if r.waited[i] >= r.patience(i) {
				r.waited[i] = 0
				r.tries[i]++
				r.recover(i)
			}
		}
	}
}

// patience is how long to leave an instance before taking it over. It grows
// with each attempt, and is random, so that two replicas do not keep taking it
// from each other.
func (r *replica) patience(i Instance) int {
	p := r.cfg.Timeout << min(r.tries[i], 4)
	if i.Replica != r.id {
		p += r.cfg.Timeout
	}
	// The same for one instance and attempt, however often it is asked.
	h := rand.NewPCG(uint64(i.Replica*r.n+r.id)<<32|uint64(i.Slot), uint64(r.tries[i]))
	return p + int(h.Uint64()%uint64(p))
}
