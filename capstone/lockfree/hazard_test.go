package lockfree

import (
	"sync/atomic"
	"testing"
)

func TestRetiredNodeWaitsForTheAnnouncementToEnd(t *testing.T) {
	var d Domain[int]
	d.threshold = 1
	reader, writer := d.Join(), d.Join()
	p, q := new(int), new(int)

	reader.Set(0, p)
	writer.Retire(p)
	if len(writer.spare) != 0 || len(writer.retired) != 1 {
		t.Fatalf("freed while announced: spare %d, retired %d", len(writer.spare), len(writer.retired))
	}
	reader.Clear(0)
	writer.Retire(q)
	if len(writer.retired) != 0 || writer.Get() != p || writer.Get() != q {
		t.Error("both should be reusable, the older first")
	}
}

func TestLeavingHandsOnWhatIsStillAnnounced(t *testing.T) {
	var d Domain[int]
	d.threshold = 1
	reader, leaver := d.Join(), d.Join()
	p := new(int)
	reader.Set(1, p)
	leaver.Retire(p)
	leaver.Leave()
	if len(d.orphans) != 1 {
		t.Fatalf("orphans: %d", len(d.orphans))
	}

	reader.Clear(1)
	q := new(int)
	reader.Retire(q) // the next scan, by anyone, adopts the orphan
	if len(d.orphans) != 0 || len(reader.spare) != 2 {
		t.Errorf("orphans %d, spare %d", len(d.orphans), len(reader.spare))
	}
}

func TestLeftHandleIsReused(t *testing.T) {
	var d Domain[int]
	a := d.Join()
	a.Leave()
	if b := d.Join(); b != a || d.count.Load() != 1 {
		t.Error("a new handle was made")
	}
}

func TestProtectRepeatsUntilTheAnnouncementHolds(t *testing.T) {
	var d Domain[int]
	h := d.Join()
	p := new(int)
	var src struct{ Pointer atomic.Pointer[int] }
	src.Pointer.Store(p)
	if got := h.Protect(0, &src.Pointer); got != p || h.hp[0].Load() != p {
		t.Error("not announced")
	}
}
