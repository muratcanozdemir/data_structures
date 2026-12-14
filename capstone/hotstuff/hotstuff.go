// Package hotstuff implements chained HotStuff, a consensus algorithm that
// stays correct while fewer than a third of the replicas lie. Like package
// raft it is a state machine with no goroutines, clocks or network of its own:
// the caller feeds it ticks, messages and commands, sends what Messages returns
// and applies what Committed returns. It is not safe for concurrent use.
// The replica set can be changed by an administrator; see Change.
//
// Commands are opaque, and a lying leader can make them up. The state machine
// must check that each really came from a client, and skip repeats.
package hotstuff

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"slices"
)

const (
	// tenure is how many views in a row one replica leads. Votes go to the next
	// view's leader, and a commit needs three certified views in a row, so with
	// one view each and one replica of four silent nothing would ever commit.
	tenure   = 4
	maxBatch = 64     // commands per block
	maxPool  = 10_000 // commands waiting to be proposed
	maxChain = 128    // blocks per Chain message
)

// Config describes one replica. Zero tick counts select the defaults.
type Config struct {
	ID             string
	Replicas       map[string]ed25519.PublicKey // the first epoch's members
	Admin          ed25519.PublicKey            // who may change them; nil means no one
	Key            ed25519.PrivateKey
	TimeoutTicks   int // how long a view may take, before doubling
	HeartbeatTicks int // how long an idle leader waits to propose
	Storage        Storage
	// CheckpointEvery is how many views pass between checkpoints; zero means
	// none are taken, and every block is kept. See Due.
	CheckpointEvery uint64
	// Fatal, if set, is called once if storage fails, in place of a panic. The
	// node sends nothing and hands out nothing from then on.
	Fatal func(error)
}

// Node is one replica.
type Node struct {
	failed bool // storage failed, so nothing more may leave this node
	config Config

	// The current epoch's.
	epoch    uint64
	replicas map[string]ed25519.PublicKey
	ids      []string        // sorted
	faults   int             // how many liars are tolerated
	base     Hash            // the block it builds on
	change   *Change         // to be proposed
	known    map[string]bool // members of this epoch or an earlier one

	state    State
	blocks   map[Hash]*Block // each one's parent is here too
	tc       *TC             // set if view was entered because the one before timed out
	proposed uint64
	timedOut uint64 // newest view this replica gave up on
	failures int    // views in a row that timed out
	elapsed  int

	votes    map[uint64]map[string]vote
	timeouts map[uint64]map[string][]byte
	waiting  *Message // to be retried once its block has been fetched

	pool    []string // commands to propose, oldest first
	pooled  map[string]bool
	decided []Block // committed but not yet taken by the caller
	outbox  []Message
	unsaved []Block
	dirty   bool

	stable  *Checkpoint                   // the newest a quorum has signed
	pending []*Checkpoint                 // this replica's, waiting for a quorum
	attests map[string]map[uint64]Message // the others' newest, by view
	restore *Checkpoint                   // whose state the caller has yet to take
	changes []Change                      // committed, oldest first
	ticks   int
}

type vote struct {
	block     Hash
	signature []byte
}

// New creates a replica, resuming from whatever its storage holds. Committed
// then returns everything committed before, from the beginning. A replica that
// is not among Replicas waits to be added.
func New(config Config) (*Node, error) {
	if config.TimeoutTicks == 0 {
		config.TimeoutTicks = 10
	}
	if config.HeartbeatTicks == 0 {
		config.HeartbeatTicks = 3
	}
	if key, ok := config.Replicas[config.ID]; ok && !config.Key.Public().(ed25519.PublicKey).Equal(key) {
		return nil, fmt.Errorf("the key given is not %q's", config.ID)
	}
	n := &Node{config: config, replicas: config.Replicas, known: map[string]bool{config.ID: true},
		ids:    slices.Sorted(maps.Keys(config.Replicas)),
		blocks: map[Hash]*Block{}, votes: map[uint64]map[string]vote{},
		timeouts: map[uint64]map[string][]byte{}, pooled: map[string]bool{},
		attests: map[string]map[uint64]Message{}}
	n.faults = (len(n.ids) - 1) / 3
	for _, id := range n.ids {
		n.known[id] = true
	}
	first := &Block{}
	n.base = first.Hash()
	n.blocks[n.base] = first

	state, checkpoint, blocks, err := config.Storage.Load()
	if err != nil {
		return nil, err
	}
	for _, b := range blocks {
		n.blocks[b.Hash()] = &b
	}
	if state.View == 0 { // never run before
		first := QC{Block: n.base}
		state = State{View: 1, Locked: first, High: first, Committed: n.base}
	}
	n.state = state
	// The changes that have their proof, which may be older than any block.
	for _, path := range state.Paths {
		change := path.Blocks[0]
		n.blocks[change.Hash()] = &change
		n.adopt(&change)
	}
	floor := (&Block{}).Hash()
	if checkpoint != nil {
		n.stable, n.restore = checkpoint, checkpoint
		floor = checkpoint.Block.Hash()
		n.blocks[floor] = &checkpoint.Block
	}
	for hash := state.Committed; hash != floor; {
		b := n.blocks[hash]
		if b == nil {
			return nil, errors.New("storage lacks a committed block")
		}
		n.decided = append(n.decided, *b)
		hash = b.Justify.Block
	}
	slices.Reverse(n.decided)
	for _, b := range n.decided {
		if b.Change != nil && b.Change.Epoch == n.epoch {
			n.adopt(&b)
		}
	}
	return n, nil
}

// View returns the view the replica is in.
func (n *Node) View() uint64 { return n.state.View }

// Leader returns who leads the given view.
func (n *Node) Leader(view uint64) string { return n.ids[view/tenure%uint64(len(n.ids))] }

// afterTimeout is the view that follows when this one is given up on: the next
// leader's first. A leader that is down would only time out again.
func afterTimeout(view uint64) uint64 { return (view/tenure + 1) * tenure }

// Quorum is how many replicas must agree. Any two quorums share an honest one.
func (n *Node) Quorum() int { return len(n.ids) - n.faults }

// Messages saves what must survive a crash, then returns and clears the
// messages waiting to be sent. Losing, repeating or reordering them is safe.
func (n *Node) Messages() []Message {
	if n.failed {
		return nil
	}
	if n.dirty {
		// Carrying on could break promises that were never written down.
		if err := n.config.Storage.Save(n.state, n.unsaved); err != nil {
			if n.config.Fatal == nil {
				panic(fmt.Sprintf("hotstuff %s: storage failed: %v", n.config.ID, err))
			}
			n.failed = true
			n.config.Fatal(err)
			return nil
		}
		n.unsaved, n.dirty = nil, false
	}
	out := n.outbox
	n.outbox = nil
	return out
}

// Committed returns the blocks committed since the last call, in order. Every
// honest replica gets the same ones.
func (n *Node) Committed() []Block {
	if n.failed {
		return nil
	}
	out := n.decided
	n.decided = nil
	return out
}

// Submit queues a command for this replica to propose when it leads. A client
// must give its command to every replica, since any one of them may drop it.
func (n *Node) Submit(command []byte) {
	if c := string(command); !n.pooled[c] && len(n.pool) < maxPool {
		n.pool = append(n.pool, c)
		n.pooled[c] = true
		n.propose()
	}
}

// Tick advances the replica's clock by one step.
func (n *Node) Tick() {
	n.elapsed++
	// Signatures of a checkpoint can be lost like anything else.
	if n.ticks++; n.ticks%n.config.TimeoutTicks == 0 && len(n.pending) > 0 {
		if c := n.pending[len(n.pending)-1]; c.Block.Epoch == n.epoch {
			n.attest(c)
		}
	}
	// Doubling lets the timeout outgrow any delay in the network.
	late := n.elapsed - n.config.TimeoutTicks<<min(n.failures, 4)
	if n.Member() && late >= 0 && late%n.config.TimeoutTicks == 0 {
		n.giveUp(n.state.View)
	}
	// Outside the set nothing comes unasked, and a set made only of newcomers
	// would never hear that it exists. So ask, now and then, what is new.
	if !n.Member() && n.elapsed%n.config.TimeoutTicks == 0 {
		n.broadcast(Message{Type: Behind, Epoch: n.epoch})
	}
	n.propose()
}

// Step processes a message from another replica.
func (n *Node) Step(m Message) {
	// Blocks are served to anyone, and a checkpoint proves itself.
	if m.Epoch != n.epoch && m.Type != Fetch && m.Type != Snapshot {
		n.otherEpoch(m)
		return
	}
	switch m.Type {
	case Proposal:
		n.onProposal(m)
	case Vote:
		n.onVote(m)
	case Timeout:
		n.onTimeout(m)
	case Fetch:
		n.onFetch(m)
	case Chain:
		n.onChain(m)
	case Handover:
		if qc := m.HighQC; qc != nil && n.validQC(*qc) {
			n.learn(m, *qc)
		}
	case Attest:
		n.onAttest(m)
	case Snapshot:
		if c := m.Checkpoint; c != nil {
			before := n.committedView()
			n.install(c, m.Paths)
			if waiting := n.waiting; waiting != nil && n.committedView() != before {
				n.waiting = nil
				n.Step(*waiting)
			}
		}
	}
	n.propose()
}

// propose sends a block, if this replica leads the view and has reason to.
func (n *Node) propose() {
	view := n.state.View
	if n.Leader(view) != n.config.ID || n.proposed >= view || n.state.Voted >= view {
		return
	}
	// The block must show why this view began: the last one produced a
	// certificate, or a quorum gave up on it.
	if n.state.High.View+1 != view && (n.tc == nil || afterTimeout(n.tc.View) != view) {
		return
	}
	// Commands already in blocks that are still undecided are left out. Those
	// blocks also need successors before they can commit.
	inFlight, changing := map[string]bool{}, false
	for b := n.blocks[n.state.High.Block]; b != nil && b.View > n.committedView(); b = n.blocks[b.Justify.Block] {
		changing = changing || b.Change != nil
		for _, c := range b.Commands {
			inFlight[string(c)] = true
		}
	}
	var commands [][]byte
	for _, c := range n.pool {
		if !inFlight[c] && len(commands) < maxBatch {
			commands = append(commands, []byte(c))
		}
	}
	var change *Change
	if !changing {
		change = n.change
	}
	if len(commands) == 0 && len(inFlight) == 0 && change == nil && !changing &&
		n.elapsed < n.config.HeartbeatTicks {
		return // nothing to hurry for
	}
	block := &Block{Epoch: n.epoch, View: view, Justify: n.state.High, Commands: commands, Change: change}
	hash := block.Hash()
	m := Message{Type: Proposal, Epoch: n.epoch, Block: block, Signature: n.sign("propose", view, hash)}
	if n.state.High.View+1 != view {
		m.TC = n.tc
	}
	n.proposed = view
	n.broadcast(m)
	m.From = n.config.ID
	n.onProposal(m) // and vote for it like anyone else
}

// ANCHOR: vote

func (n *Node) onProposal(m Message) {
	block := m.Block
	if block == nil || block.Epoch != n.epoch || m.From != n.Leader(block.View) ||
		block.Change != nil && (block.Change.Epoch != n.epoch || block.Change.Verify(n.config.Admin) != nil) {
		return
	}
	hash := block.Hash()
	if !n.signedBy(m.From, "propose", block.View, hash, m.Signature) ||
		!n.validQC(block.Justify) || block.Justify.View >= block.View {
		return
	}
	skipped := block.Justify.View+1 != block.View
	if skipped && (m.TC == nil || afterTimeout(m.TC.View) != block.View || !n.validTC(m.TC)) {
		return
	}
	parent := n.blocks[block.Justify.Block]
	if parent == nil {
		n.fetch(m, block.Justify.Block)
		return
	}
	if parent.View != block.Justify.View {
		return
	}
	n.add(hash, block)
	n.certified(block.Justify)
	if block.Epoch != n.epoch {
		return // that certificate ended the epoch
	}
	if skipped {
		n.enter(block.View, m.TC)
	}
	// One vote per view, and never against the lock, unless a newer certificate
	// shows that a quorum has moved on from it.
	if !n.Member() || block.View != n.state.View || block.View <= n.state.Voted ||
		!(n.extends(hash, n.state.Locked.Block) || block.Justify.View > n.state.Locked.View) {
		return
	}
	n.state.Voted, n.dirty = block.View, true
	reply := Message{Type: Vote, Epoch: n.epoch, From: n.config.ID, To: n.Leader(block.View + 1),
		View: block.View, Hash: hash, Signature: n.sign("vote", block.View, hash)}
	if reply.To == n.config.ID {
		n.onVote(reply)
	} else {
		n.outbox = append(n.outbox, reply)
	}
}

// ANCHOR_END: vote

func (n *Node) onVote(m Message) {
	if n.Leader(m.View+1) != n.config.ID || m.View+1 < n.state.View ||
		!n.signedBy(m.From, "vote", m.View, m.Hash, m.Signature) {
		return
	}
	if n.votes[m.View] == nil {
		n.votes[m.View] = map[string]vote{}
	}
	if old, ok := n.votes[m.View][m.From]; ok && old.block != m.Hash {
		return // a second vote in one view counts for nothing
	}
	n.votes[m.View][m.From] = vote{m.Hash, m.Signature}
	signatures := map[string][]byte{}
	for from, v := range n.votes[m.View] {
		if v.block == m.Hash {
			signatures[from] = v.signature
		}
	}
	if len(signatures) < n.Quorum() {
		return
	}
	if n.blocks[m.Hash] == nil {
		n.fetch(m, m.Hash)
		return
	}
	n.certified(QC{View: m.View, Block: m.Hash, Signatures: signatures})
}

// ANCHOR: commit

// certified acts on a certificate for a block already held.
func (n *Node) certified(qc QC) {
	if qc.View > n.state.High.View {
		n.state.High, n.dirty = qc, true
	}
	block := n.blocks[qc.Block]
	if qc.Block != n.base {
		// A quorum has seen the parent's certificate: lock on the parent.
		if block.Justify.View > n.state.Locked.View {
			n.state.Locked, n.dirty = block.Justify, true
		}
		// Three certified blocks in consecutive views commit the first.
		// Either of the two before it may have been discarded, if committed.
		parent := n.blocks[block.Justify.Block]
		if block.Justify.Block != n.base && parent != nil && parent.Justify.Block != n.base {
			grandparent := n.blocks[parent.Justify.Block]
			if grandparent != nil && block.View == parent.View+1 && parent.View == grandparent.View+1 {
				epoch := n.epoch
				n.commit(parent.Justify.Block, qc)
				if n.epoch != epoch {
					return // qc's view belongs to the epoch that just ended
				}
			}
		}
	}
	n.enter(qc.View+1, nil)
}

// ANCHOR_END: commit

// commit commits a block and those before it, on the strength of proof.
func (n *Node) commit(hash Hash, proof QC) {
	last := n.committedView()
	var chain []Block
	h := hash
	for b := n.blocks[h]; b != nil && b.View > last; b = n.blocks[h] {
		chain = append(chain, *b)
		h = b.Justify.Block
	}
	// A chain that does not pass through the last commit would take it back.
	// That takes more liars than are tolerated; refuse rather than follow.
	if len(chain) == 0 || h != n.state.Committed {
		return
	}
	slices.Reverse(chain)
	// The first change ends the epoch: nothing after it counts.
	end := slices.IndexFunc(chain, func(b Block) bool { return b.Change != nil })
	if end >= 0 {
		chain = chain[:end+1]
		hash = chain[end].Hash()
	}
	n.decided = append(n.decided, chain...)
	n.state.Committed, n.dirty = hash, true
	for _, b := range chain {
		for _, c := range b.Commands {
			delete(n.pooled, string(c))
		}
	}
	n.pool = slices.DeleteFunc(n.pool, func(c string) bool { return !n.pooled[c] })
	if end >= 0 {
		n.handover(&chain[end], proof)
	}
}

// ANCHOR: timeout

// giveUp tells everyone that a view has gone on too long. The message carries
// what a replica that is behind needs in order to catch up.
func (n *Node) giveUp(view uint64) {
	n.timedOut = view
	high := n.state.High // a copy: the message may outlive this certificate
	m := Message{Type: Timeout, Epoch: n.epoch, View: view, HighQC: &high, TC: n.tc,
		Signature: n.sign("timeout", view, Hash{})}
	n.broadcast(m)
	n.count(view, n.config.ID, m.Signature)
}

// count records that a replica gave up on a view. Once more have than could all
// be lying, join them; once a quorum has, move on.
func (n *Node) count(view uint64, from string, signature []byte) {
	if view < n.state.View {
		return
	}
	if n.timeouts[view] == nil {
		n.timeouts[view] = map[string][]byte{}
	}
	n.timeouts[view][from] = signature
	if n.Member() && len(n.timeouts[view]) > n.faults && n.timedOut < view {
		n.giveUp(view)
	}
	if view >= n.state.View && len(n.timeouts[view]) >= n.Quorum() {
		n.enter(afterTimeout(view), &TC{View: view, Signatures: maps.Clone(n.timeouts[view])})
	}
}

// ANCHOR_END: timeout

func (n *Node) onTimeout(m Message) {
	if !n.signedBy(m.From, "timeout", m.View, Hash{}, m.Signature) {
		return
	}
	if m.TC != nil && afterTimeout(m.TC.View) > n.state.View && n.validTC(m.TC) {
		n.enter(afterTimeout(m.TC.View), m.TC)
	}
	if qc := m.HighQC; qc != nil && qc.View > n.state.High.View && n.validQC(*qc) {
		n.learn(m, *qc)
	}
	if m.Epoch != n.epoch {
		return
	}
	n.count(m.View, m.From, m.Signature)
}

// learn acts on a certificate that came in m, fetching its block if need be.
func (n *Node) learn(m Message, qc QC) {
	if n.blocks[qc.Block] == nil {
		n.fetch(m, qc.Block)
	} else {
		n.certified(qc)
	}
}

// enter moves to a later view, on the strength of a certificate: a QC for the
// view before it, or if tc is not nil, a quorum having given up on an earlier
// one.
func (n *Node) enter(view uint64, tc *TC) {
	if view <= n.state.View {
		return
	}
	n.state.View, n.dirty = view, true
	n.tc, n.elapsed = tc, 0
	if tc == nil {
		n.failures = 0
	} else {
		n.failures++
	}
	maps.DeleteFunc(n.votes, func(v uint64, _ map[string]vote) bool { return v+1 < view })
	maps.DeleteFunc(n.timeouts, func(v uint64, _ map[string][]byte) bool { return v < view })
}

func (n *Node) fetch(m Message, hash Hash) {
	n.waiting = &m
	n.ask(m.From, hash, n.committedView())
}

// ask requests a block and those before it that are newer than view.
func (n *Node) ask(from string, hash Hash, view uint64) {
	n.outbox = append(n.outbox, Message{Type: Fetch, Epoch: n.epoch, From: n.config.ID, To: from,
		View: view, Hash: hash})
}

func (n *Node) onFetch(m Message) {
	if !n.known[m.From] {
		return
	}
	// One who has not come as far as the checkpoint may need blocks that are
	// gone, and is given the state in their place.
	if c := n.stable; c != nil && m.View < c.Block.View {
		n.outbox = append(n.outbox, Message{Type: Snapshot, Epoch: m.Epoch, From: n.config.ID, To: m.From,
			Checkpoint: c, Paths: n.state.Paths[:c.Block.Epoch]})
		return
	}
	var chain []Block
	for b := n.blocks[m.Hash]; b != nil && b.View > m.View; b = n.blocks[b.Justify.Block] {
		chain = append(chain, *b)
	}
	if len(chain) == 0 {
		return
	}
	slices.Reverse(chain)
	// The oldest first, so that they connect. The asker can come back for more.
	n.outbox = append(n.outbox, Message{Type: Chain, Epoch: m.Epoch, From: n.config.ID, To: m.From, Hash: m.Hash,
		Blocks: chain[:min(len(chain), maxChain)]})
}

// onChain needs no signature from the sender: each block is checked against its
// certificate, and was asked for by its hash. Only a reply that brings
// something new leads to anything more, so that asking cannot go on for ever.
func (n *Node) onChain(m Message) {
	added, last, epoch := false, uint64(0), n.epoch
	for _, b := range m.Blocks {
		hash := b.Hash()
		if n.blocks[hash] != nil {
			continue
		}
		parent := n.blocks[b.Justify.Block]
		if b.Epoch != n.epoch || parent == nil || parent.View != b.Justify.View ||
			b.View <= parent.View || !n.validQC(b.Justify) {
			continue
		}
		n.add(hash, &b)
		n.certified(b.Justify)
		added, last = true, b.View
	}
	switch {
	case !added || n.epoch != epoch:
	case n.blocks[m.Hash] == nil: // there was too much for one reply
		n.ask(m.From, m.Hash, last)
	case n.waiting != nil:
		waiting := *n.waiting
		n.waiting = nil
		n.Step(waiting)
	}
}

func (n *Node) add(hash Hash, block *Block) {
	if n.blocks[hash] == nil {
		n.blocks[hash] = block
		n.unsaved, n.dirty = append(n.unsaved, *block), true
	}
}

// extends reports whether ancestor is the block or one of those before it.
func (n *Node) extends(block, ancestor Hash) bool {
	floor := n.blocks[ancestor].View
	for b := n.blocks[block]; b != nil && b.View >= floor; b = n.blocks[block] {
		if block == ancestor {
			return true
		}
		block = b.Justify.Block
	}
	return false
}

func (n *Node) committedView() uint64 { return n.blocks[n.state.Committed].View }

func (n *Node) broadcast(m Message) {
	m.From = n.config.ID
	for _, id := range n.ids {
		if id != n.config.ID {
			m.To = id
			n.outbox = append(n.outbox, m)
		}
	}
}

func (n *Node) sign(kind string, view uint64, block Hash) []byte {
	return ed25519.Sign(n.config.Key, Statement(kind, n.epoch, view, block))
}

func (n *Node) signedBy(id, kind string, view uint64, block Hash, signature []byte) bool {
	key, ok := n.replicas[id]
	return ok && ed25519.Verify(key, Statement(kind, n.epoch, view, block), signature)
}

func (n *Node) quorumSigned(signatures map[string][]byte, kind string, view uint64, block Hash) bool {
	return signed(n.replicas, signatures, kind, n.epoch, view, block)
}

// signed reports whether a quorum of the replicas holding keys signed.
func signed(keys map[string]ed25519.PublicKey, signatures map[string][]byte, kind string, epoch, view uint64, block Hash) bool {
	valid := 0
	for id, signature := range signatures {
		if key, ok := keys[id]; ok && ed25519.Verify(key, Statement(kind, epoch, view, block), signature) {
			valid++
		}
	}
	return valid >= len(keys)-(len(keys)-1)/3
}

func (n *Node) validQC(qc QC) bool {
	// The block an epoch builds on was committed by the set before, and needs
	// no certificate from this one.
	if qc.Block == n.base {
		return qc.View == n.blocks[n.base].View
	}
	return n.quorumSigned(qc.Signatures, "vote", qc.View, qc.Block)
}

func (n *Node) validTC(tc *TC) bool {
	return n.quorumSigned(tc.Signatures, "timeout", tc.View, Hash{})
}
