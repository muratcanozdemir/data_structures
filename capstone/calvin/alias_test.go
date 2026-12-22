package calvin

import (
	"errors"
	"testing"
)

// A procedure that changes the bytes it was given, and a caller that changes
// what it read or submitted, must not change the database.
func TestValuesAreNotShared(t *testing.T) {
	cfg := Config{Procs: map[string]Proc{
		"set": func(c *Ctx) error { c.Put("k", c.Args()); return nil },
		"scribble": func(c *Ctx) error {
			v, _ := c.Get("k")
			v[0] = '!'
			c.Args()[0] = '?'
			return errors.New("changed my mind")
		},
	}}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	do := func(txn Txn) {
		t.Helper()
		tk, err := c.Submit(0, txn)
		if err != nil {
			t.Fatal(err)
		}
		clear(txn.Args) // the caller's buffer is its own again
		if _, err := c.Wait(tk, 2000); err != nil {
			t.Fatal(err)
		}
		if err := c.Settle(2000); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string) {
		t.Helper()
		for r := range 3 {
			if v, _ := c.Get(r, "k"); string(v) != "v" {
				t.Fatalf("%s: replica %d holds %q, not %q", when, r, v, "v")
			}
		}
	}
	do(Txn{ID: "1", Proc: "set", Args: []byte("v"), Writes: []string{"k"}})
	want("after the caller reused its buffer")
	do(Txn{ID: "2", Proc: "scribble", Args: []byte("a"), Reads: []string{"k"}})
	want("after an aborted procedure wrote into what it read")
	v, _ := c.Get(0, "k")
	v[0] = '!'
	c.Data(1)["k"][0] = '!'
	want("after a reader wrote into what it was given")
	if got := string(c.Log(0)[1].Args); got != "a" {
		t.Fatalf("the log holds arguments %q, not %q", got, "a")
	}
}
