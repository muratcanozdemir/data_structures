package kademlia

import "testing"

// A holder that missed a new value passes the old one on; it must not replace
// the newer one.
func TestAnOlderValueDoesNotReplaceANewer(t *testing.T) {
	n := &node{c: &Cluster{now: 10}, values: map[ID]entry{}}
	key := Key("name")
	n.keep(request{kind: store, key: key, value: []byte("new"), expires: 200})
	n.keep(request{kind: store, key: key, value: []byte("old"), expires: 100})
	if got := n.values[key]; string(got.value) != "new" || got.expires != 200 {
		t.Fatalf("holds %q until %d", got.value, got.expires)
	}
	n.keep(request{kind: store, key: key, value: []byte("newest"), expires: 201})
	if got := n.values[key]; string(got.value) != "newest" {
		t.Fatalf("a newer value was not taken: %q", got.value)
	}
	n.c.now = 300 // it has expired, so anything may take its place
	n.keep(request{kind: store, key: key, value: []byte("again"), expires: 150})
	if got := n.values[key]; string(got.value) != "again" {
		t.Fatalf("an expired value was kept: %q", got.value)
	}
}
