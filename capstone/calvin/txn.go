package calvin

import (
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
)

// Txn is a transaction as the log holds it. It names the procedure to run, and
// every key the procedure may touch: that is what lets the schedulers order
// their locks before anything runs.
type Txn struct {
	ID   string // chosen by the client; a second Txn with the same ID is ignored
	Proc string
	Args []byte
	// Reads and Writes are the keys the procedure may read, and write or
	// delete. A key it writes may be read too.
	Reads, Writes []string
}

// Proc is the code of a transaction. It must be deterministic: its writes and
// its result may depend only on its arguments and on what it reads through c,
// so no clock, no random numbers and no iteration over a map. Returning an
// error aborts the transaction, and discards its writes, on every partition.
type Proc func(c *Ctx) error

// Result is what a transaction came to.
type Result struct {
	Committed bool
	Value     []byte // what the procedure passed to Return
	Err       string // why it aborted
	// Restart is set when the procedure found that the keys its plan named are
	// not the keys it needs. Plan again and resubmit.
	Restart bool
}

var (
	// ErrRestart is returned by a planned transaction whose plan went stale.
	ErrRestart = errors.New("calvin: the plan is out of date")
	// ErrUndeclared is what a procedure gets for a key it did not declare.
	ErrUndeclared = errors.New("calvin: key not declared by the transaction")
)

type write struct {
	val []byte
	del bool
}

// Ctx is what a procedure sees of the database.
type Ctx struct {
	txn    *Txn
	values map[string]*[]byte // every declared key as read, nil if absent
	writes map[string]write
	ret    []byte
	err    error
}

// Args returns the transaction's arguments, the procedure's to change.
func (c *Ctx) Args() []byte { return slices.Clone(c.txn.Args) }

// Reads returns the keys the transaction declared it reads.
func (c *Ctx) Reads() []string { return c.txn.Reads }

// Writes returns the keys the transaction declared it writes.
func (c *Ctx) Writes() []string { return c.txn.Writes }

// Get reads a key, which the transaction must have declared. It sees what the
// transaction wrote earlier. The value is the procedure's to change: only Put
// changes the database.
func (c *Ctx) Get(key string) ([]byte, bool) {
	if w, ok := c.writes[key]; ok {
		return slices.Clone(w.val), !w.del
	}
	v, ok := c.values[key]
	if !ok {
		c.fail(fmt.Errorf("%w: read of %q", ErrUndeclared, key))
		return nil, false
	}
	if v == nil {
		return nil, false
	}
	return slices.Clone(*v), true
}

// Put writes a key, which the transaction must have declared as written.
func (c *Ctx) Put(key string, val []byte) {
	if !slices.Contains(c.txn.Writes, key) {
		c.fail(fmt.Errorf("%w: write of %q", ErrUndeclared, key))
		return
	}
	c.writes[key] = write{val: slices.Clone(val)}
}

// Delete removes a key, which the transaction must have declared as written.
func (c *Ctx) Delete(key string) {
	if !slices.Contains(c.txn.Writes, key) {
		c.fail(fmt.Errorf("%w: delete of %q", ErrUndeclared, key))
		return
	}
	c.writes[key] = write{del: true}
}

// Return sets the value the client gets back.
func (c *Ctx) Return(v []byte) { c.ret = slices.Clone(v) }

func (c *Ctx) fail(err error) {
	if c.err == nil {
		c.err = err
	}
}

// run executes proc against the values and returns the outcome and the writes
// that would be applied. A procedure that panics aborts, as it would anywhere.
func run(p Proc, t *Txn, values map[string]*[]byte) (res Result, writes map[string]write) {
	c := &Ctx{txn: t, values: values, writes: map[string]write{}}
	func() {
		defer func() {
			if r := recover(); r != nil {
				c.fail(fmt.Errorf("calvin: procedure panicked: %v", r))
			}
		}()
		if p == nil {
			c.fail(fmt.Errorf("calvin: no procedure %q", t.Proc))
			return
		}
		if err := p(c); err != nil {
			c.fail(err)
		}
	}()
	if c.err != nil {
		return Result{Err: c.err.Error(), Restart: errors.Is(c.err, ErrRestart)}, nil
	}
	return Result{Committed: true, Value: c.ret}, c.writes
}

// owner says which of n partitions holds a key.
func owner(key string, n int) int {
	h := fnv.New32a()
	h.Write([]byte(key))
	return int(h.Sum32() % uint32(n))
}
