package lru

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestEvictsTheLeastRecentlyUsed(t *testing.T) {
	c := New[string, int](2)
	c.Put("a", 1)
	c.Put("b", 2)
	c.Get("a")    // so b is the older
	c.Put("c", 3) // and goes
	if _, ok := c.Get("b"); ok {
		t.Error("b stayed")
	}
	c.Put("a", 10) // writing is a use too
	c.Put("d", 4)
	if _, ok := c.Get("c"); ok {
		t.Error("c stayed")
	}
	if v, ok := c.Get("a"); !ok || v != 10 || c.Len() != 2 {
		t.Errorf("a = %d, %v; %d entries", v, ok, c.Len())
	}
}

func TestHoldsAtLeastOne(t *testing.T) {
	c := New[int, int](0)
	c.Put(1, 1)
	c.Put(2, 2)
	if v, ok := c.Get(2); !ok || v != 2 || c.Len() != 1 {
		t.Errorf("%d %v %d", v, ok, c.Len())
	}
}

func TestAgainstSlice(t *testing.T) {
	const capacity = 8
	rng := rand.New(rand.NewPCG(1, 2))
	c := New[int, int](capacity)
	var order []int // most recently used first
	values := map[int]int{}
	touch := func(key int) {
		order = slices.DeleteFunc(order, func(k int) bool { return k == key })
		order = slices.Insert(order, 0, key)
	}
	for i := range 10_000 {
		key := rng.IntN(20)
		if rng.IntN(2) == 0 {
			c.Put(key, i)
			touch(key)
			values[key] = i
			if len(order) > capacity {
				delete(values, order[capacity])
				order = order[:capacity]
			}
		} else {
			got, ok := c.Get(key)
			want, present := values[key]
			if ok != present || got != want {
				t.Fatalf("step %d, get %d: %d %v, want %d %v", i, key, got, ok, want, present)
			}
			if present {
				touch(key)
			}
		}
		if c.Len() != len(order) {
			t.Fatalf("step %d: %d entries, want %d", i, c.Len(), len(order))
		}
	}
}
