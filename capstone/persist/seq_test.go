package persist

import (
	"errors"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"slices"
	"testing"
)

// check verifies a sequence: sizes are the sums of what lies below, digits
// hold one to four items, nodes two or three, and every item of a level is a
// node that goes down exactly as many levels as the level is deep.
func (s Seq[T]) check() error {
	var item func(x any, level int) (int, error)
	item = func(x any, level int) (int, error) {
		n, ok := x.(*node)
		if level == 0 {
			if ok {
				return 0, fmt.Errorf("a node where an element belongs")
			}
			return 1, nil
		}
		if !ok {
			return 0, fmt.Errorf("an element at level %d", level)
		}
		if len(n.items) < 2 || len(n.items) > 3 {
			return 0, fmt.Errorf("a node of %d items", len(n.items))
		}
		sum := 0
		for _, y := range n.items {
			k, err := item(y, level-1)
			if err != nil {
				return 0, err
			}
			sum += k
		}
		if sum != n.size {
			return 0, fmt.Errorf("node size %d, items hold %d", n.size, sum)
		}
		return sum, nil
	}
	digit := func(d []any, level int) (int, error) {
		if len(d) < 1 || len(d) > 4 {
			return 0, fmt.Errorf("a digit of %d items", len(d))
		}
		sum := 0
		for _, x := range d {
			k, err := item(x, level)
			if err != nil {
				return 0, err
			}
			sum += k
		}
		return sum, nil
	}
	var walk func(t *tree, level int) error
	walk = func(t *tree, level int) error {
		if t == nil {
			return nil
		}
		if t.pre == nil {
			k, err := item(t.one, level)
			if err != nil {
				return err
			}
			if k != t.size {
				return fmt.Errorf("single of size %d holds %d", t.size, k)
			}
			return nil
		}
		a, err := digit(t.pre, level)
		if err != nil {
			return err
		}
		b, err := digit(t.suf, level)
		if err != nil {
			return err
		}
		if err := walk(t.mid, level+1); err != nil {
			return err
		}
		if a+t.mid.len()+b != t.size {
			return fmt.Errorf("deep of size %d holds %d", t.size, a+t.mid.len()+b)
		}
		return nil
	}
	return walk(s.root, 0)
}

func mustEqual(t *testing.T, s Seq[int], want []int) {
	t.Helper()
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	if got := s.Slice(); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if s.Len() != len(want) {
		t.Fatalf("len %d, want %d", s.Len(), len(want))
	}
	if len(want) > 0 {
		if f, _ := s.Front(); f != want[0] {
			t.Fatalf("front %d", f)
		}
		if b, _ := s.Back(); b != want[len(want)-1] {
			t.Fatalf("back %d", b)
		}
	}
}

func TestSeqEnds(t *testing.T) {
	var s Seq[int]
	if _, ok := s.Front(); ok {
		t.Fatal("front of empty")
	}
	if _, ok := s.Back(); ok {
		t.Fatal("back of empty")
	}
	if s.PopFront().Len() != 0 || s.PopBack().Len() != 0 {
		t.Fatal("pop of empty")
	}
	var want []int
	for i := 0; i < 200; i++ {
		if i%3 == 0 {
			s, want = s.PushFront(i), append([]int{i}, want...)
		} else {
			s, want = s.PushBack(i), append(want, i)
		}
		mustEqual(t, s, want)
	}
	for len(want) > 0 {
		if len(want)%2 == 0 {
			s, want = s.PopFront(), want[1:]
		} else {
			s, want = s.PopBack(), want[:len(want)-1]
		}
		mustEqual(t, s, want)
	}
}

func TestSeqAgainstModel(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	s, want := Seq[int]{}, []int{}
	type snap struct {
		s    Seq[int]
		want []int
	}
	var snaps []snap
	next := 0
	fresh := func(n int) []int {
		out := make([]int, n)
		for i := range out {
			next++
			out[i] = next
		}
		return out
	}
	for step := 0; step < 3000; step++ {
		switch op := r.IntN(11); op {
		case 0, 1:
			next++
			s, want = s.PushFront(next), append([]int{next}, want...)
		case 2, 3:
			next++
			s, want = s.PushBack(next), append(slices.Clone(want), next)
		case 4:
			s, want = s.PopFront(), slices.Clone(want[min(1, len(want)):])
		case 5:
			s, want = s.PopBack(), slices.Clone(want[:max(len(want)-1, 0)])
		case 6: // join
			xs := fresh(r.IntN(40))
			if r.IntN(2) == 0 {
				s, want = s.Concat(SeqOf(xs...)), append(slices.Clone(want), xs...)
			} else {
				s, want = SeqOf(xs...).Concat(s), append(xs, want...)
			}
		case 7: // cut
			i := r.IntN(len(want)+3) - 1
			l, rr := s.Split(i)
			i = min(max(i, 0), len(want))
			mustEqual(t, l, want[:i])
			mustEqual(t, rr, want[i:])
			if r.IntN(2) == 0 {
				s, want = l, slices.Clone(want[:i])
			} else {
				s, want = rr, slices.Clone(want[i:])
			}
		case 8:
			i := r.IntN(len(want) + 2)
			next++
			s = s.Insert(i, next)
			if i > len(want) {
				i = len(want)
			}
			want = slices.Insert(slices.Clone(want), i, next)
		case 9:
			i := r.IntN(len(want)+2) - 1
			s = s.Delete(i)
			if i >= 0 && i < len(want) {
				want = slices.Delete(slices.Clone(want), i, i+1)
			}
		case 10:
			i := r.IntN(len(want)+2) - 1
			next++
			s = s.Set(i, next)
			if i >= 0 && i < len(want) {
				want = slices.Clone(want)
				want[i] = next
			}
		}
		if len(want) > 600 { // keep the sequence of a size that the model can follow
			s, _ = s.Split(300)
			want = slices.Clone(want[:300])
		}
		mustEqual(t, s, want)
		if step%25 == 0 {
			snaps = append(snaps, snap{s, slices.Clone(want)})
			for _, i := range []int{0, len(want) / 2, len(want) - 1} {
				if i < 0 || i >= len(want) {
					continue
				}
				if v, ok := s.At(i); !ok || v != want[i] {
					t.Fatalf("At(%d) = %d %v, want %d", i, v, ok, want[i])
				}
			}
		}
	}
	for i, sn := range snaps {
		mustEqual(t, sn.s, sn.want)
		_ = i
	}
}

func TestSeqAt(t *testing.T) {
	// built in three ways, so that the elements are at different depths
	build := map[string]func(n int) Seq[int]{
		"back": func(n int) (s Seq[int]) {
			for i := 0; i < n; i++ {
				s = s.PushBack(i)
			}
			return
		},
		"front": func(n int) (s Seq[int]) {
			for i := n - 1; i >= 0; i-- {
				s = s.PushFront(i)
			}
			return
		},
		"joined": func(n int) Seq[int] {
			var s Seq[int]
			for i := 0; i < n; i += 7 {
				var part Seq[int]
				for j := i; j < min(i+7, n); j++ {
					part = part.PushBack(j)
				}
				s = s.Concat(part)
			}
			return s
		},
	}
	for name, mk := range build {
		for _, n := range []int{0, 1, 2, 3, 5, 8, 9, 20, 100, 1001} {
			s := mk(n)
			if err := s.check(); err != nil {
				t.Fatalf("%s %d: %v", name, n, err)
			}
			for i := 0; i < n; i++ {
				if v, ok := s.At(i); !ok || v != i {
					t.Fatalf("%s %d: At(%d) = %d %v", name, n, i, v, ok)
				}
			}
			if _, ok := s.At(n); ok {
				t.Fatal("At past the end")
			}
			if _, ok := s.At(-1); ok {
				t.Fatal("At before the start")
			}
		}
	}
}

// Every cut of every length, and the join of the parts.
func TestSeqSplitConcatAll(t *testing.T) {
	for n := 0; n <= 70; n++ {
		var s Seq[int]
		want := make([]int, n)
		for i := range want {
			want[i] = i
			s = s.PushBack(i)
		}
		for i := 0; i <= n; i++ {
			l, r := s.Split(i)
			mustEqual(t, l, want[:i])
			mustEqual(t, r, want[i:])
			mustEqual(t, l.Concat(r), want)
		}
		for m := 0; m <= 30; m += 3 { // joins of every pair of sizes
			var o Seq[int]
			ow := make([]int, m)
			for i := range ow {
				ow[i] = 1000 + i
				o = o.PushFront(1000 + m - 1 - i)
			}
			mustEqual(t, s.Concat(o), append(slices.Clone(want), ow...))
		}
	}
}

func TestSeqDepthAndCost(t *testing.T) {
	var s Seq[int]
	for i := 0; i < 100000; i++ {
		s = s.PushBack(i)
	}
	if st := s.Stats(); st.Levels > bits.Len(100000)+1 || st.Len != 100000 {
		t.Errorf("%+v", st)
	}
	// a push makes few nodes, and shares the rest
	before := allocs.Value("seq")
	s2 := s.PushBack(-1)
	if made := allocs.Value("seq") - before; made > 20 {
		t.Errorf("one push made %v nodes", made)
	}
	if shared, total := s2.Shared(s); total-shared > 20 || shared == 0 {
		t.Errorf("a push shares %d of %d", shared, total)
	}
	// a cut and a join also keep the middle
	l, r := s.Split(60000)
	joined := l.Concat(r)
	if joined.Len() != s.Len() {
		t.Fatal("rejoined sequence is another length")
	}
	if shared, total := l.Shared(s); total-shared > 120 {
		t.Errorf("the left part shares only %d of %d", shared, total)
	}
	for _, i := range []int{0, 1, 59999, 60000, 99999} {
		if v, _ := joined.At(i); v != i {
			t.Fatalf("At(%d) = %d", i, v)
		}
	}
	if err := joined.check(); err != nil {
		t.Fatal(err)
	}
}

// An interface that is nil is an element like another.
func TestSeqNilElements(t *testing.T) {
	s := SeqOf[error](nil, errors.New("x"), nil)
	s = s.PushFront(nil).PushBack(nil)
	if v, ok := s.At(0); !ok || v != nil {
		t.Fatal("nil element lost")
	}
	if v, ok := s.At(2); !ok || v == nil {
		t.Fatal("element lost")
	}
	n := 0
	for e := range s.All() {
		if e == nil {
			n++
		}
	}
	if n != 4 || s.Len() != 5 {
		t.Fatalf("%d nils in %d", n, s.Len())
	}
	if f, ok := s.Front(); !ok || f != nil {
		t.Fatal("front")
	}
	if b, ok := s.Back(); !ok || b != nil {
		t.Fatal("back")
	}
}

func TestSeqRangeStops(t *testing.T) {
	s := SeqOf(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15)
	var got []int
	s.Range(func(x int) bool { got = append(got, x); return x < 9 })
	if !slices.Equal(got, []int{1, 2, 3, 4, 5, 6, 7, 8, 9}) {
		t.Fatal(got)
	}
	got = nil
	for x := range s.All() {
		if x > 3 {
			break
		}
		got = append(got, x)
	}
	if !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatal(got)
	}
}

func FuzzSeq(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 0, 0})
	f.Add([]byte{6, 6, 6, 7, 7, 0, 1, 8, 9, 6})
	f.Fuzz(func(t *testing.T, ops []byte) {
		s, want := Seq[int]{}, []int{}
		var old []Seq[int]
		var oldWant [][]int
		for i, b := range ops {
			k := int(b >> 4)
			switch b & 7 {
			case 0:
				s, want = s.PushFront(i), append([]int{i}, want...)
			case 1:
				s, want = s.PushBack(i), append(slices.Clone(want), i)
			case 2:
				s, want = s.PopFront(), slices.Clone(want[min(1, len(want)):])
			case 3:
				s, want = s.PopBack(), slices.Clone(want[:max(len(want)-1, 0)])
			case 4:
				l, r := s.Split(k)
				k = min(k, len(want))
				mustEqual(t, l, want[:k])
				mustEqual(t, r, want[k:])
				s, want = r.Concat(l), append(slices.Clone(want[k:]), want[:k]...)
			case 5:
				s, want = s.Concat(s), append(slices.Clone(want), want...)
			case 6:
				s = s.Insert(k, i)
				want = slices.Insert(slices.Clone(want), min(k, len(want)), i)
			case 7:
				s = s.Delete(k)
				if k < len(want) {
					want = slices.Delete(slices.Clone(want), k, k+1)
				}
			}
			if len(want) > 400 {
				s, _ = s.Split(100)
				want = slices.Clone(want[:100])
			}
			mustEqual(t, s, want)
			old, oldWant = append(old, s), append(oldWant, slices.Clone(want))
		}
		for i := range old {
			mustEqual(t, old[i], oldWant[i])
		}
	})
}
