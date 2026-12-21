package stm

import (
	"runtime"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
)

// ANCHOR: commit

// commit makes the attempt's writes take effect, if nothing it read has changed.
// A transaction that wrote nothing has nothing to do: every read was checked
// against the snapshot, so what it saw was one state.
func (tx *Tx) commit() bool {
	if len(tx.writes) == 0 {
		commits.Inc("read")
		return true
	}
	// Lock what is to be written, in the order of the variables' numbers, so
	// that two commits that share variables cannot each hold what the other
	// wants. A lock that is held means a commit is in progress: give up.
	vars := make([]base, 0, len(tx.writes))
	for v := range tx.writes {
		vars = append(vars, v)
	}
	slices.SortFunc(vars, func(a, b base) int { return int(a.number()) - int(b.number()) })
	was := make([]uint64, 0, len(vars))
	for _, v := range vars {
		w := v.word()
		l := w.Load()
		if l&locked != 0 || !w.CompareAndSwap(l, l|locked) {
			for i, u := range vars[:len(was)] {
				u.word().Store(was[i])
			}
			aborts.Inc("lock")
			return false
		}
		was = append(was, l)
	}
	wv := clock.Add(1)
	// If the clock moved by one, it was this commit that moved it, and nobody
	// has committed since the snapshot, so there is nothing to check. Otherwise
	// every variable read must still be as of the snapshot, and not held.
	if wv != tx.rv+1 && !unsafe.commit {
		for r := range tx.reads {
			l := r.word().Load()
			_, ours := tx.writes[r]
			if l>>1 > tx.rv || (l&locked != 0 && !ours) {
				for i, u := range vars {
					u.word().Store(was[i])
				}
				aborts.Inc("validate")
				return false
			}
		}
	}
	for _, v := range vars {
		v.install(tx.writes[v])
	}
	for _, v := range vars {
		v.word().Store(wv << 1) // the new version, and the lock released
	}
	for _, v := range vars {
		v.wake()
	}
	commits.Inc("write")
	return true
}

// ANCHOR_END: commit

// pause is the wait after an attempt was abandoned: none at first, since the
// conflict is probably over, then longer and at random, so that transactions
// that fought do not fight again together.
func pause(failures int) {
	if failures < 3 {
		runtime.Gosched()
		return
	}
	time.Sleep(backoff.Delay(failures-2, time.Microsecond, time.Millisecond))
}

// ANCHOR: retry

// Retry abandons the attempt and waits until a variable the transaction has
// read changes, then runs it again. It is how a transaction waits for a
// condition: read what the condition needs, and Retry if it is false.
func Retry(tx *Tx) { panic(retrySignal{}) }

// waiter is a sleeping transaction: a channel that a commit sends on.
type waiter struct{ ch chan struct{} }

// sleep waits for a change to anything the attempt read. It first lists itself
// with every such variable, and only then looks at them again. A commit stamps
// the new version before it looks for sleepers, so a change is either seen by
// the second look or finds the sleeper listed: no change slips between.
func (tx *Tx) sleep() {
	if len(tx.reads) == 0 {
		panic("stm: Retry in a transaction that has read nothing would wait for ever")
	}
	w := &waiter{ch: make(chan struct{}, 1)}
	for r := range tx.reads {
		r.listen(w)
	}
	changed := false
	for r := range tx.reads {
		if l := r.word().Load(); l&locked != 0 || l>>1 > tx.rv {
			changed = true
			break
		}
	}
	if changed {
		waits.Inc("changed")
	} else {
		waits.Inc("slept")
		<-w.ch
	}
	for r := range tx.reads {
		r.forget(w)
	}
}

func (v *Var[T]) listen(w *waiter) {
	v.mu.Lock()
	v.nwait.Add(1)
	v.subs = append(v.subs, w)
	v.mu.Unlock()
}

func (v *Var[T]) forget(w *waiter) {
	v.mu.Lock()
	if i := slices.Index(v.subs, w); i >= 0 {
		v.subs = slices.Delete(v.subs, i, i+1)
		v.nwait.Add(-1)
	}
	v.mu.Unlock()
}

// wake lets every sleeper on the variable go and look again.
func (v *Var[T]) wake() {
	if v.nwait.Load() == 0 {
		return
	}
	v.mu.Lock()
	subs := v.subs
	v.subs = nil
	v.nwait.Add(-int32(len(subs)))
	v.mu.Unlock()
	for _, w := range subs {
		select {
		case w.ch <- struct{}{}:
		default:
		}
	}
}

// ANCHOR_END: retry

// ANCHOR: orelse

// OrElse runs a, and if a calls Retry, throws away what a wrote and runs b
// instead. If b retries too, the whole transaction does, and waits for a change
// to anything that either read. It is how a transaction takes the first of
// several things that may be ready.
func OrElse[T any](tx *Tx, a, b func(*Tx) T) T {
	saved := make(map[base]any, len(tx.writes))
	for k, v := range tx.writes {
		saved[k] = v
	}
	if res, ok := first(tx, a); ok {
		return res
	}
	tx.writes = saved
	return b(tx)
}

func first[T any](tx *Tx, a func(*Tx) T) (res T, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, is := r.(retrySignal); !is {
				panic(r)
			}
			ok = false
		}
	}()
	return a(tx), true
}

// ANCHOR_END: orelse
