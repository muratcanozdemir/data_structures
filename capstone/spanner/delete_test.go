package spanner

import (
	"testing"
	"time"
)

// A deleted key is gone to the transaction that deleted it, and to those after
// it, while a snapshot from before still has it.
func TestDelete(t *testing.T) {
	c := newCluster(t)
	cx := ctx(t)
	db := c.db(2*time.Millisecond, 0, Options{})
	if _, err := db.Update(cx, func(tx *Txn) error { tx.Set("k", []byte("v")); return nil }); err != nil {
		t.Fatal(err)
	}
	before := db.ReadOnly(cx)
	if v, ok, err := before.Get("k"); err != nil || !ok || string(v) != "v" {
		t.Fatal(v, ok, err)
	}
	if _, err := db.Update(cx, func(tx *Txn) error {
		tx.Delete("k")
		if _, ok, err := tx.Get("k"); err != nil || ok {
			t.Errorf("the transaction still sees what it deleted (%v)", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.ReadOnly(cx).Get("k"); err != nil || ok {
		t.Fatalf("still there after the delete (%v)", err)
	}
	if _, ok, err := before.Get("k"); err != nil || !ok {
		t.Fatalf("the older snapshot lost it (%v)", err)
	}
}
