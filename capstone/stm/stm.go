// Package stm is software transactional memory, in the style of TL2 (Dice,
// Shalev and Shavit, 2006): code reads and writes shared variables inside a
// transaction, and the transaction either takes effect all at once or not at
// all. There are no locks for the caller to order and none to forget.
//
// A transaction runs against a snapshot taken from a global version clock.
// Every variable carries the version of the commit that last wrote it, so a
// read can tell at once whether the variable changed after the snapshot, and
// give up before the transaction acts on a state that never existed. That
// property is opacity: even a transaction that is bound to abort never sees
// the variables disagree.
//
// Retry and OrElse (Harris, Marlow, Peyton Jones and Herlihy, 2005) make
// transactions compose: a transaction can wait for a condition, and two
// transactions that wait can be tried in turn.
package stm

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// clock is the global version clock. A commit that writes takes the next
// number, and stamps what it wrote with it.
var clock atomic.Uint64

var nextID atomic.Uint64

// unsafe switches off a check, for the tests that show the check is needed.
// Nothing else sets it, and it is set before any transaction runs.
var unsafe struct{ reads, commit bool }

// A version word is the commit's number shifted left by one, with the low bit
// set while a committing transaction holds the variable.
const locked = 1

// base is what the commit needs of a variable of any type.
type base interface {
	word() *atomic.Uint64
	number() uint64
	install(value any)
	listen(w *waiter)
	forget(w *waiter)
	wake()
}

// Var is a shared variable. Make one with NewVar, and read and write it inside
// Atomically.
type Var[T any] struct {
	lock  atomic.Uint64
	val   atomic.Pointer[T]
	id    uint64
	nwait atomic.Int32 // how many transactions sleep on this variable
	mu    sync.Mutex
	subs  []*waiter
}

// NewVar makes a variable holding x.
func NewVar[T any](x T) *Var[T] {
	v := &Var[T]{id: nextID.Add(1)}
	v.val.Store(&x)
	return v
}

func (v *Var[T]) word() *atomic.Uint64 { return &v.lock }
func (v *Var[T]) number() uint64       { return v.id }
func (v *Var[T]) install(value any)    { v.val.Store(value.(*T)) }

// Peek reads the latest committed value, outside any transaction. It is one
// variable's value and nothing more: two Peeks may see the two sides of a
// commit.
func (v *Var[T]) Peek() T { return *v.val.Load() }

// Tx is one attempt at a transaction. It belongs to the goroutine that was
// handed it, for as long as the function it was handed to runs.
type Tx struct {
	rv     uint64 // the snapshot: the clock when the attempt began
	reads  map[base]struct{}
	writes map[base]any // *T for a Var[T]; what the commit will install
}

// signals that unwind a transaction. They are panics so that a transaction can
// be a plain function, and are always caught by Atomically or OrElse.
type (
	abortSignal struct{}
	retrySignal struct{}
)

// ANCHOR: read

// Load reads the variable as the transaction sees it: what it wrote itself, or
// the value as of its snapshot. If the variable was written after the snapshot,
// or is being written now, the attempt cannot go on and is abandoned.
func (v *Var[T]) Load(tx *Tx) T {
	if p, ok := tx.writes[v]; ok {
		return *p.(*T)
	}
	for spins := 0; ; spins++ {
		before := v.lock.Load()
		p := v.val.Load()
		after := v.lock.Load()
		if unsafe.reads {
			tx.reads[v] = struct{}{}
			return *p
		}
		if before == after && before&locked == 0 {
			if before>>1 > tx.rv {
				aborts.Inc("read")
				panic(abortSignal{})
			}
			tx.reads[v] = struct{}{}
			return *p
		}
		if spins == 8 { // a commit is writing it, and is taking a while
			aborts.Inc("read")
			panic(abortSignal{})
		}
		runtime.Gosched()
	}
}

// ANCHOR_END: read

// Store writes the variable in the transaction's own copy. Nobody else sees it
// until the commit.
func (v *Var[T]) Store(tx *Tx, x T) { tx.writes[v] = &x }

// Atomically runs f as a transaction and returns what it returned. f may run
// more than once, so it must have no effect outside the variables: no printing,
// no sending, no changing of anything but them. If f panics, nothing it wrote
// takes effect and the panic goes on up.
func Atomically[T any](f func(tx *Tx) T) T {
	failures := 0
	for {
		tx := &Tx{rv: clock.Load(), reads: map[base]struct{}{}, writes: map[base]any{}}
		res, outcome := attempt(tx, f)
		switch outcome {
		case done:
			return res
		case retry:
			tx.sleep()
			failures = 0
		default:
			failures++
			pause(failures)
		}
	}
}

// Do is Atomically for a transaction that returns nothing.
func Do(f func(tx *Tx)) { Atomically(func(tx *Tx) struct{} { f(tx); return struct{}{} }) }

type outcome int

const (
	done outcome = iota
	aborted
	retry
)

func attempt[T any](tx *Tx, f func(*Tx) T) (res T, out outcome) {
	defer func() {
		switch r := recover(); r.(type) {
		case nil:
		case abortSignal:
			out = aborted
		case retrySignal:
			out = retry
		default:
			panic(r) // the caller's own panic: nothing was written, so let it go on
		}
	}()
	res = f(tx)
	if !tx.commit() {
		return res, aborted
	}
	return res, done
}
