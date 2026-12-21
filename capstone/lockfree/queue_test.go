package lockfree

import (
	"slices"
	"sync"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/lab"
)

func TestQueueIsFirstInFirstOut(t *testing.T) {
	q := NewQueue[int]()
	h := q.Join()
	defer h.Leave()
	if _, ok := h.Dequeue(); ok {
		t.Fatal("dequeued from an empty queue")
	}
	for i := range 5 {
		h.Enqueue(i)
	}
	var got []int
	for {
		v, ok := h.Dequeue()
		if !ok {
			break
		}
		got = append(got, v)
	}
	if !slices.Equal(got, []int{0, 1, 2, 3, 4}) {
		t.Error(got)
	}
	h.Enqueue(7) // after emptying, the queue still works
	if v, ok := h.Dequeue(); !ok || v != 7 {
		t.Error(v, ok)
	}
}

// Each consumer sees any one producer's values in the order it sent them, and
// together the consumers see every value exactly once.
func TestQueueKeepsEachProducersOrder(t *testing.T) {
	q := NewQueue[[2]int]()
	q.dom.threshold = 1
	const producers, consumers, each = 4, 4, 3000
	var pw, cw sync.WaitGroup
	for p := range producers {
		pw.Add(1)
		go func() {
			defer pw.Done()
			h := q.Join()
			defer h.Leave()
			for i := range each {
				h.Enqueue([2]int{p, i})
			}
		}()
	}
	seen := make([][][2]int, consumers)
	done := make(chan struct{})
	for c := range consumers {
		cw.Add(1)
		go func() {
			defer cw.Done()
			h := q.Join()
			defer h.Leave()
			for {
				v, ok := h.Dequeue()
				if ok {
					seen[c] = append(seen[c], v)
					continue
				}
				select {
				case <-done:
					if v, ok := h.Dequeue(); ok {
						seen[c] = append(seen[c], v)
						continue
					}
					return
				default:
				}
			}
		}()
	}
	pw.Wait()
	close(done)
	cw.Wait()

	count := make([]int, producers)
	for _, s := range seen {
		last := make([]int, producers)
		for i := range last {
			last[i] = -1
		}
		for _, v := range s {
			p, i := v[0], v[1]
			if i <= last[p] {
				t.Fatalf("producer %d: %d after %d", p, i, last[p])
			}
			last[p] = i
			count[p]++
		}
	}
	for p, n := range count {
		if n != each {
			t.Errorf("producer %d: %d values, want %d", p, n, each)
		}
	}
}

func TestQueueIsLinearizable(t *testing.T) {
	for round := range 150 {
		q := NewQueue[int]()
		q.dom.threshold = 1
		var rec recorder
		var wg sync.WaitGroup
		for w := range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h := q.Join()
				defer h.Leave()
				for i := range 4 {
					if (w+i)%2 == 0 {
						v := w*10 + i
						rec.do(w, "", seqOp{put: true, v: v}, func() any { h.Enqueue(v); return nil })
					} else {
						rec.do(w, "", seqOp{}, func() any { v, ok := h.Dequeue(); return seqOut{v, ok} })
					}
				}
			}()
		}
		wg.Wait()
		if bad, ok := lab.Check(seqModel(true), rec.ops); !ok {
			t.Fatalf("round %d is not linearizable: %v", round, bad)
		}
	}
}

// A queue is not a stack: the same history that a stack accepts must fail.
func TestCheckerTellsAQueueFromAStack(t *testing.T) {
	history := []lab.Op{
		{Client: 1, Input: seqOp{put: true, v: 1}, Call: 1, Return: 2},
		{Client: 1, Input: seqOp{put: true, v: 2}, Call: 3, Return: 4},
		{Client: 1, Input: seqOp{}, Output: seqOut{2, true}, Call: 5, Return: 6},
	}
	if _, ok := lab.Check(seqModel(false), history); !ok {
		t.Error("a stack should pop 2")
	}
	if _, ok := lab.Check(seqModel(true), history); ok {
		t.Error("a queue should not")
	}
}
