package kademlia

import (
	"fmt"
	"slices"
	"testing"
)

func network(t *testing.T, cfg Config, size int) *Cluster {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for range size {
		c.Add()
	}
	return c
}

// nearest is what a lookup should find, worked out with everything known.
func (c *Cluster) nearest(target ID, not int) []ID {
	var ids []ID
	for _, i := range c.Live() {
		if i != not {
			ids = append(ids, c.ID(i))
		}
	}
	sortByDistance(target, ids)
	return ids[:min(c.cfg.K, len(ids))]
}

func TestLookupFindsTheClosest(t *testing.T) {
	c := network(t, Config{Seed: 1}, 500)
	hops := 0
	for i := range 100 {
		target := Key(fmt.Sprint("t", i))
		f, err := c.FindNode(i, target)
		if err != nil {
			t.Fatal(err)
		}
		if want := c.nearest(target, i); !slices.Equal(f.Closest, want) {
			t.Fatalf("lookup %d found %v, the closest are %v", i, f.Closest, want)
		}
		hops += f.Hops
	}
	if mean := float64(hops) / 100; mean > 6 {
		t.Errorf("%.1f hops in a network of 500", mean)
	}
}

// The routing table takes its buckets in order of distance, which must agree
// with sorting everything.
func TestClosestContacts(t *testing.T) {
	c := network(t, Config{Seed: 9}, 300)
	n := c.nodes[0]
	all := n.table.closest(n.id, len(c.nodes))
	for i := range 500 {
		target := c.random()
		switch i % 3 {
		case 1:
			target = c.randomIn(n.id, i%buckets)
		case 2:
			target = n.id
		}
		sortByDistance(target, all)
		for _, want := range []int{1, 8, 30, len(all)} {
			if got := n.table.closest(target, want); !slices.Equal(got, all[:min(want, len(all))]) {
				t.Fatalf("the %d closest to %v: %v", want, target, got)
			}
		}
	}
}

func TestPutGet(t *testing.T) {
	c := network(t, Config{Seed: 2, K: 5}, 100)
	if c.Contacts(3) < 5 {
		t.Errorf("node 3 knows %d others", c.Contacts(3))
	}
	stored, err := c.Put(3, "a", []byte("one"))
	if err != nil || stored != 5 || c.Holders("a") != 5 {
		t.Fatalf("stored on %d, held by %d, %v", stored, c.Holders("a"), err)
	}
	for _, from := range c.Live() {
		f, err := c.Get(from, "a")
		if err != nil || !f.OK || string(f.Value) != "one" {
			t.Fatalf("node %d: %q %v %v", from, f.Value, f.OK, err)
		}
	}
	if f, _ := c.Get(7, "b"); f.OK {
		t.Errorf("found a value nobody put: %q", f.Value)
	}
	if _, err := c.Put(3, "a", []byte("two")); err != nil {
		t.Fatal(err)
	}
	c.Run(c.cfg.Cache + 1) // readers' copies of the old value run out
	if f, _ := c.Get(50, "a"); string(f.Value) != "two" {
		t.Errorf("after an overwrite: %q", f.Value)
	}
}

// A reader leaves a copy on its way, which later readers find sooner.
func TestCaching(t *testing.T) {
	c := network(t, Config{Seed: 3, K: 2, Alpha: 1}, 200)
	c.Put(0, "popular", []byte("v"))
	holding := func() (n int) {
		for _, node := range c.nodes {
			if _, ok := node.values[Key("popular")]; ok {
				n++
			}
		}
		return n
	}
	before := holding()
	for _, from := range c.Live() {
		c.Get(from, "popular")
	}
	c.Run(100)
	if holding() <= before || c.Holders("popular") > before {
		t.Errorf("%d copies before reading, %d after, %d of them real", before, holding(), c.Holders("popular"))
	}
}

// churn replaces every node, a few at a time, and returns how many of the
// values can still be read.
func churn(t *testing.T, republish int) int {
	const size, values = 60, 20
	c := network(t, Config{Seed: 4, Expire: 10_000_000, Republish: republish, Refresh: 2000}, size)
	for i := range values {
		if _, err := c.Put(0, fmt.Sprint("v", i), []byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
	}
	for old := 1; old < size; old++ { // the publisher stays, but renews only after the test
		c.Leave(old)
		c.Add()
		c.Run(500)
	}
	read := 0
	for i := range values {
		if f, _ := c.Get(c.Live()[size/2], fmt.Sprint("v", i)); f.OK && f.Value[0] == byte(i) {
			read++
		}
	}
	return read
}

func TestChurn(t *testing.T) {
	if got := churn(t, 2000); got != 20 {
		t.Errorf("%d of 20 values left with republishing", got)
	}
	if got := churn(t, -1); got > 10 {
		t.Errorf("%d of 20 values left without it, so the test shows nothing", got)
	}
}

func TestExpiry(t *testing.T) {
	c := network(t, Config{Seed: 5, Expire: 4000, Republish: 500}, 50)
	c.Put(1, "a", []byte("x"))
	c.Run(20000)
	if f, _ := c.Get(30, "a"); !f.OK {
		t.Fatal("lost while its publisher was up")
	}
	c.Leave(1)
	c.Run(20000)
	if f, _ := c.Get(30, "a"); f.OK || c.Holders("a") != 0 {
		t.Fatalf("still there, held by %d", c.Holders("a"))
	}
}

func TestLoss(t *testing.T) {
	c := network(t, Config{Seed: 6, Loss: 0.15}, 200)
	read := 0
	for i := range 50 {
		name := fmt.Sprint("v", i)
		c.Put(i, name, []byte("x"))
		if f, _ := c.Get(199-i, name); f.OK {
			read++
		}
	}
	if read != 50 || c.Stats().Lost == 0 {
		t.Errorf("%d of 50 read, %d messages lost", read, c.Stats().Lost)
	}
}

// A full bucket keeps an old contact that answers, and gives up one that does
// not.
func TestOldContactsAreKept(t *testing.T) {
	c := network(t, Config{Seed: 7, K: 2}, 1)
	n := c.nodes[0]
	var far []*node // all in the bucket of the other half of the space
	for len(far) < 4 {
		i := c.Add()
		if bucket(n.id, c.ID(i)) == buckets-1 {
			far = append(far, c.nodes[i])
		}
	}
	held := func() (ids []ID) {
		for _, x := range n.table.buckets[buckets-1] {
			ids = append(ids, x.id)
		}
		return ids
	}
	n.table = table{self: n.id, k: 2}
	for _, other := range far[:3] {
		n.observe(other.id)
	}
	c.Run(100)
	has := func(a, b *node) bool {
		got := held()
		return len(got) == 2 && slices.Contains(got, a.id) && slices.Contains(got, b.id)
	}
	if !has(far[0], far[1]) {
		t.Fatalf("with the oldest alive: %v", held())
	}
	far[1].up = false
	n.observe(far[0].id) // which leaves the silent one the oldest
	n.observe(far[3].id)
	c.Run(100)
	if !has(far[0], far[3]) {
		t.Fatalf("with the oldest gone: %v", held())
	}
}

func TestRandomInBucket(t *testing.T) {
	c := network(t, Config{Seed: 8}, 1)
	for b := range buckets {
		if got := bucket(c.ID(0), c.randomIn(c.ID(0), b)); got != b {
			t.Fatalf("asked for bucket %d, got %d", b, got)
		}
	}
}

func TestBadInput(t *testing.T) {
	for _, cfg := range []Config{{K: -1}, {Alpha: -1}, {Loss: 1}, {Expire: -1}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%+v was accepted", cfg)
		}
	}
	c := network(t, Config{}, 2)
	c.Leave(1)
	c.Leave(9)
	for _, i := range []int{-1, 1, 2} {
		if _, err := c.Put(i, "a", nil); err == nil {
			t.Errorf("node %d put", i)
		}
		if _, err := c.Get(i, "a"); err == nil {
			t.Errorf("node %d got", i)
		}
		if _, err := c.FindNode(i, ID{}); err == nil {
			t.Errorf("node %d looked", i)
		}
	}
	if (ID{0xab}).String() != "ab000000" {
		t.Error(ID{0xab})
	}
}
